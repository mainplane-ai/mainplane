package nfsrelay

import (
	"cmp"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	dialWait = 5 * time.Second

	// A connection is ended when the server acknowledges nothing of what it is
	// sent for this long, and the client connects again. The server's lease is
	// 20 s, but an outage longer than that keeps locks no one else asks for.
	deadAfter = 30 * time.Second
)

// Dial connects to a drive's server from the first free port of ports.
func Dial(server netip.AddrPort, ports []int) (net.Conn, error) {
	err := error(unix.EADDRINUSE)
	for _, p := range ports {
		if !errors.Is(err, unix.EADDRINUSE) && !errors.Is(err, unix.EADDRNOTAVAIL) {
			break
		}
		d := net.Dialer{
			Timeout: dialWait, LocalAddr: &net.TCPAddr{Port: p},
			KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 10 * time.Second, Interval: 5 * time.Second, Count: 3},
			Control: func(_, _ string, c syscall.RawConn) error {
				var err error
				cerr := c.Control(func(fd uintptr) {
					err = errors.Join(unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1),
						unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_RXT_CONNDROPTIME, int(deadAfter/time.Second)))
				})
				return cmp.Or(cerr, err)
			},
		}
		var c net.Conn
		if c, err = d.Dial("tcp", server.String()); err != nil {
			continue
		}
		_ = c.(*net.TCPConn).SetLinger(0) // the port is free again at once
		if c.RemoteAddr() == nil {
			// macOS can call a connection made that is not, while the last one
			// from this port ends.
			_ = c.Close()
			return nil, unix.ENOTCONN
		}
		return &conn{TCPConn: c.(*net.TCPConn)}, nil
	}
	return nil, err
}

type conn struct {
	*net.TCPConn
	lost int64 // bytes, when line last looked
}

// line notes the round trip as the kernel knows it, and how much was sent
// again or came out of order since it last looked.
func (c *conn) line(s *stats) {
	raw, _ := c.SyscallConn() // no error for one that Dial made
	_ = raw.Control(func(fd uintptr) {
		if i, err := unix.GetsockoptTCPConnectionInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_CONNECTION_INFO); err == nil {
			s.note("line", int64(i.Srtt))
			lost := int64(i.Txretransmitbytes + i.Rxoutoforderbytes)
			s.note("line lost B", lost-c.lost)
			c.lost = lost
		}
	})
}
