package mesh

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/tailscale/wireguard-go/conn"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/waiter"
	"tailscale.com/net/packet"
	"tailscale.com/net/tstun"
	"tailscale.com/types/ipproto"
	"tailscale.com/wgengine/filter"
	"tailscale.com/wgengine/netstack/gro"
)

const (
	catchQueue   = 1024      // packets to the kernel; TCP sends again what finds it full
	catchPending = 16        // handshakes at a time
	catchGSO     = 1<<16 - 1 // packets this large are split and merged at the TUN in one go
)

// Catch says which connections of this machine to its peers end in this
// process: those to Port from a local port in [Low, High).
type Catch struct {
	Port, Low, High uint16
	// Serve has each connection and the address it was made to.
	Serve func(c net.Conn, to netip.AddrPort)
}

// catcher is a TCP stack beside this machine's kernel. The kernel's packets
// for the connections it caught go to it in place of the peer, and it answers
// as the peer.
type catcher struct {
	Catch
	ipstack *stack.Stack
	link    nic
}

// nic is the catcher's link, with larger packets than a channel.Endpoint's.
type nic struct{ *channel.Endpoint }

func (nic) GSOMaxSize() uint32 { return catchGSO }

// DeliverNetworkPacket takes the kernel's packets once GRO has merged them.
func (n nic) DeliverNetworkPacket(proto tcpip.NetworkProtocolNumber, p *stack.PacketBuffer) {
	n.InjectInbound(proto, p)
}

func (nic) DeliverLinkPacket(tcpip.NetworkProtocolNumber, *stack.PacketBuffer) {}

// catching holds the catcher, nil for none. It is the TUN's from the start,
// since the TUN's hooks cannot change once it runs.
type catching struct{ atomic.Pointer[catcher] }

func (c *catching) hook(w *tstun.Wrapper) {
	w.PreFilterPacketOutboundToWireGuardNetstackIntercept = c.outbound
}

// Catch starts to catch. It is called once. A connection that was open
// before is reset, so its owner connects again and is caught. After stop all
// go to the peer, which resets the caught ones.
func (m *Mesh) Catch(c Catch) (stop func(), err error) {
	k := &catcher{Catch: c, link: nic{channel.New(catchQueue, header.IPv6MinimumMTU, "")}}
	k.link.SupportedGSOKind = stack.HostGSOSupported
	k.link.LinkEPCapabilities = stack.CapabilityRXChecksumOffload // GRO has checked it
	k.ipstack = stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	sack, recovery := tcpip.TCPSACKEnabled(true), tcpip.TCPRecovery(0) // gVisor acknowledges late with RACK
	for _, e := range []tcpip.Error{
		k.ipstack.SetTransportProtocolOption(tcp.ProtocolNumber, &sack),
		k.ipstack.SetTransportProtocolOption(tcp.ProtocolNumber, &recovery),
		k.ipstack.CreateNIC(1, k.link),
		k.ipstack.SetPromiscuousMode(1, true), // it takes packets for every peer
		k.ipstack.SetSpoofing(1, true),        // and answers as each
	} {
		if e != nil {
			return nil, fmt.Errorf("mesh: catch: %v", e)
		}
	}
	k.ipstack.SetRouteTable([]tcpip.Route{{Destination: header.IPv6EmptySubnet, NIC: 1}})
	k.ipstack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(k.ipstack, 0, catchPending, k.accept).HandlePacket)
	m.catching.Store(k)
	go k.answer(m.tun)
	go k.knock(m)
	return func() {
		if m.catching.CompareAndSwap(k, nil) {
			k.ipstack.Destroy()
		}
	}, nil
}

// knock ends the connections the kernel has from before this process, such as
// those the last one served until it was killed: a call that one acknowledged
// is not sent again, and would wait. An open connection answers a segment out
// of nowhere with an ACK (RFC 9293 3.10.7.4), which the stack resets.
func (k *catcher) knock(m *Mesh) {
	done := map[netip.Addr]bool{}
	for m.catching.Load() == k {
		changed, self := m.Changed(), m.router.address()
		var again <-chan time.Time
		if nm := m.lb.NetMapWithPeers(); nm == nil || !self.IsValid() {
			again = time.After(100 * time.Millisecond)
		} else {
			for _, p := range nm.Peers {
				if p.Addresses().Len() == 0 || done[p.Addresses().At(0).Addr()] {
					continue
				}
				a := p.Addresses().At(0).Addr()
				done[a] = true
				for port := k.Low; port < k.High; port++ {
					if err := m.tun.InjectInboundCopy(stray(netip.AddrPortFrom(a, k.Port), netip.AddrPortFrom(self, port))); err != nil {
						log.Printf("mesh: catch: %v", err)
						return
					}
				}
			}
		}
		select {
		case <-changed:
		case <-again:
		}
	}
}

// stray is an empty TCP segment of no connection.
func stray(from, to netip.AddrPort) []byte {
	src, dst := tcpip.AddrFrom16(from.Addr().As16()), tcpip.AddrFrom16(to.Addr().As16())
	b := make([]byte, header.IPv6MinimumSize+header.TCPMinimumSize)
	header.IPv6(b).Encode(&header.IPv6Fields{PayloadLength: header.TCPMinimumSize, TransportProtocol: tcp.ProtocolNumber, HopLimit: 64, SrcAddr: src, DstAddr: dst})
	h := header.TCP(b[header.IPv6MinimumSize:])
	h.Encode(&header.TCPFields{SrcPort: from.Port(), DstPort: to.Port(), DataOffset: header.TCPMinimumSize, Flags: header.TCPFlagAck})
	h.SetChecksum(^checksum.Checksum(h, header.PseudoHeaderChecksum(tcp.ProtocolNumber, src, dst, header.TCPMinimumSize)))
	return b
}

// address is this node's on the TUN, zero while it has none.
func (r *osRouter) address() netip.Addr {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addr.Addr()
}

// accept ends the handshake of a caught connection and serves it.
func (k *catcher) accept(r *tcp.ForwarderRequest) {
	id := r.ID()
	var wq waiter.Queue
	ep, err := r.CreateEndpoint(&wq)
	r.Complete(err != nil)
	if err != nil {
		log.Printf("mesh: catch: %v", err)
		return
	}
	k.Serve(gonet.NewTCPConn(&wq, ep), netip.AddrPortFrom(netip.AddrFrom16(id.LocalAddress.As16()), id.LocalPort))
}

// answer gives the kernel the stack's packets until the stack is gone.
func (k *catcher) answer(tun *tstun.Wrapper) {
	bufs, sizes := make([][]byte, conn.IdealBatchSize), make([]int, conn.IdealBatchSize)
	for i := range bufs {
		bufs[i] = make([]byte, tstun.PacketStartOffset+header.IPv6MinimumMTU)
	}
	bufs[0] = make([]byte, tstun.PacketStartOffset+catchGSO)
	for {
		p := k.link.ReadContext(context.Background())
		if p == nil {
			return
		}
		// The kernel's packets pass the fragmenter before they come here: the
		// SYN-ACK keeps them small enough to go through it whole.
		if h := header.TCP(p.TransportHeader().Slice()); h.Flags()&header.TCPFlagSyn != 0 {
			clampMSS(h)
		}
		if err := tun.InjectInboundPacketBuffer(p, bufs, sizes); err != nil {
			log.Printf("mesh: catch: %v", err)
		}
	}
}

// outbound is the TUN's hook on each packet from the kernel to a peer.
func (c *catching) outbound(p *packet.Parsed, _ *tstun.Wrapper, g *gro.GRO) (filter.Response, *gro.GRO) {
	k := c.Load()
	if k == nil || p.IPVersion != 6 || p.IPProto != ipproto.TCP || p.Dst.Port() != k.Port || p.Src.Port() < k.Low || p.Src.Port() >= k.High {
		return filter.Accept, g
	}
	if g == nil {
		g = gro.NewGRO() // the TUN flushes it after the last packet it has
		g.SetDispatcher(k.link)
	}
	g.Enqueue(p)
	return filter.DropSilently, g
}
