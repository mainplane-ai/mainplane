// Package coordinator is the harness's side of the Tailscale coordination
// protocol: ts2021, Noise inside a WebSocket at /ts2021, the one upgrade the
// tunnel passes. A worker registers with its join secret and gets an address
// in the project's /48 and a name. The harness's own node registers the same
// way, on loopback, with a secret only this process holds. Then each node
// long-polls a map of the nodes it may reach and of the relay. The nodes are
// in nodes.json in the harness's directory.
//
// The protocol handling is copied from headscale's hscontrol (see LICENSE)
// and trimmed to register, map, keepalive, deltas and ephemeral expiry: no
// database, CLI, OIDC, policy language, DNS, routes, SSH or Taildrop.
package coordinator

import (
	"context"
	crand "crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/auth"
	"github.com/mainplane-ai/mainplane/pkg/mesh"
	"github.com/mainplane-ai/mainplane/pkg/worker"
	"golang.org/x/net/http2"
	"tailscale.com/control/controlhttp/controlhttpserver"
	"tailscale.com/envknob"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/types/ipproto"
	"tailscale.com/types/key"
	"tailscale.com/util/zstdframe"
)

const (
	// The tunnel closes a response idle for about 100s. Headscale's 50s plus
	// up to 9s of jitter stays under 60s.
	keepAlive = 50 * time.Second
	jitter    = 9 * time.Second

	// Headscale's limit: no register or map request comes near it, and the
	// Noise handshake takes any machine key, so everything behind it is open.
	bodyLimit = 1 << 20

	// The protocol needs a user and a relay region; a project has one of each.
	user   = tailcfg.UserID(1)
	region = 900

	// A self-hosted harness has one project, and nothing names it yet.
	// Workers read it from the map's Domain for their long names,
	// <worker>--<project>.mainplane.net.
	project = "home"

	// An ephemeral node goes this long after its last map poll ends. It is
	// over twice the longest gap a live worker has between polls, a harness
	// moving to a new quick URL (80s measured), and short enough that a fleet
	// that finished is gone within minutes.
	idle = 3 * time.Minute

	// With no frame from a node for this long, the coordinator pings it, and
	// a node that does not answer in 15s is gone. Only a closed connection
	// ends a poll otherwise, and the tunnel keeps its side of a dead
	// worker's open.
	pingIdle = time.Minute

	// The whole of file sharing between a drive's client and its server:
	// NFSv4 for Linux and macOS, SMB3 for Windows, one TCP port each. NFSv4.2
	// calls the client back on the client's own connection, and the macOS
	// mount asks for no calls back.
	nfsPort = 2049
	smbPort = 445
)

type node struct {
	ID      tailcfg.NodeID    `json:"id"`
	Name    string            `json:"name"`
	Machine key.MachinePublic `json:"machine"`
	Key     key.NodePublic    `json:"key"`

	// An ephemeral node goes idle after its last poll. A removed one stays,
	// so its keys cannot join again, but no node sees it and it sees none.
	Ephemeral bool `json:"ephemeral,omitempty"`
	Removed   bool `json:"removed,omitempty"`

	// From map requests. They are kept, as headscale does, because a node
	// that reconnects after a restart sends only what changed, and peers
	// need its disco key and home relay to reach it until then.
	Disco     key.DiscoPublic   `json:"disco"`
	Endpoints []netip.AddrPort  `json:"endpoints"`
	Hostinfo  *tailcfg.Hostinfo `json:"hostinfo"`

	capVer  tailcfg.CapabilityVersion
	streams int       // open map polls
	quiet   time.Time // when the last poll ended
	ver     uint64    // bumped on each change a peer must see
}

type state struct {
	Next  tailcfg.NodeID `json:"next"`
	Nodes []*node        `json:"nodes"`
}

// Coordinator holds the nodes of one project.
type Coordinator struct {
	key    key.MachinePrivate
	secret []byte // the harness key, which SMB passwords derive from
	file   string
	join   func(secret, addr string) (string, error)
	self   string // the harness's own node registers with it; never on disk

	// Gone hangs up on the worker named name once its node left or expired:
	// a node that logged out sends no FIN after, and the harness would hold
	// its connection for minutes. Set before Handle.
	Gone func(name string)

	mu     sync.Mutex
	st     state
	host   string             // the front door's, where the relay is
	local  netip.AddrPort     // the harness's listener, where admin's relay is
	links  map[[2]string]bool // worker pairs that reach each other on every port, by name, the lesser first
	drives map[string]Drive   // by name
	ver    uint64
	wakes  map[chan struct{}]bool // one per map poll
}

// New loads the Noise key and the nodes from dir, made there the first time.
// secret is the harness key. join checks a join secret sent from addr and
// returns the name it gives the node: worker.Admin, a one-time join token's,
// which no node may hold, or none. local is the harness's listener on
// loopback, ip:port, where admin reaches the relay. Each
// ephemeral node loaded has idle from now to poll again.
func New(dir string, secret []byte, local string, join func(secret, addr string) (string, error)) (*Coordinator, error) {
	l, err := netip.ParseAddrPort(local)
	if err != nil {
		return nil, err
	}
	k, err := noiseKey(filepath.Join(dir, "noise.key"))
	if err != nil {
		return nil, err
	}
	c := &Coordinator{key: k, secret: secret, file: filepath.Join(dir, "nodes.json"), local: l, join: join, self: crand.Text(), st: state{Next: 1}, wakes: map[chan struct{}]bool{}}
	b, err := os.ReadFile(c.file)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &c.st); err != nil {
		return nil, err
	}
	for _, n := range c.st.Nodes {
		c.expire(n)
	}
	return c, nil
}

// noiseKey is the coordinator's machine key kept in file. Whoever has it can
// stand in for the coordinator, so only its owner may read it.
func noiseKey(file string) (key.MachinePrivate, error) {
	k := key.NewMachine()
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		b, _ = k.MarshalText()
		return k, os.WriteFile(file, b, 0o600)
	}
	if err != nil {
		return k, err
	}
	return k, k.UnmarshalText(b)
}

// Public is the Noise key workers fetch at /key. The harness key vouches for
// it in /id, because TLS ends at the tunnel.
func (c *Coordinator) Public() key.MachinePublic { return c.key.Public() }

// Relay puts the relay at the host of the harness's URL u in every node's map
// but admin's, which has it on loopback.
func (c *Coordinator) Relay(u string) {
	pu, err := url.Parse(u)
	if err != nil {
		log.Printf("coordinator: relay at %q: %v", u, err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.host = pu.Hostname()
	c.wake()
}

// Listen puts the harness on its own mesh as a node in userspace, no TUN and
// no root, with its keys in dir so its address holds across restarts. It
// registers at control, this coordinator on loopback, so it needs neither the
// tunnel nor a proof, with the secret only this process holds, and is named
// worker.Harness. There is a listener for each port on the node's address,
// which only nodes the coordinator gave keys to can reach. It all closes when
// ctx ends.
func (c *Coordinator) Listen(ctx context.Context, dir, control string, ports ...int) ([]net.Listener, error) {
	// The node reaches the relay through the tunnel as every node does, and
	// Cloudflare answers 400 to the native upgrade.
	envknob.Setenv("TS_DEBUG_DERP_WS_CLIENT", "1")
	// A worker's keepalive holds its connection; these end one whose worker
	// vanished in about a minute, not in netstack's two hours.
	envknob.Setenv("TS_NETSTACK_KEEPALIVE_IDLE", "15s")
	envknob.Setenv("TS_NETSTACK_KEEPALIVE_INTERVAL", "5s")
	logf := func(format string, a ...any) {
		if !strings.Contains(format, "[v") { // tailscale's verbose levels
			log.Printf("mesh: "+format, a...)
		}
	}
	// A netstack node has no routes to loop through: dial by the host's, so a
	// URL on the host's own tailnet reaches the relay.
	netns.SetEnabled(false)
	s := &tsnet.Server{Dir: dir, Hostname: worker.Harness, ControlURL: control, AuthKey: c.self, Logf: logf, UserLogf: logf}
	st, err := s.Up(ctx)
	go func() {
		<-ctx.Done()
		_ = s.Close()
	}()
	if err != nil {
		return nil, err
	}
	var ls []net.Listener
	for _, p := range ports {
		l, err := s.Listen("tcp", fmt.Sprintf(":%d", p))
		if err != nil {
			return nil, err
		}
		ls = append(ls, l)
	}
	log.Printf("coordinator: the server is %v on the mesh, ports %v", st.TailscaleIPs, ports)
	return ls, nil
}

// Known is whether k is a registered node's. The relay admits no other.
func (c *Coordinator) Known(k key.NodePublic) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.byKey(k)
	return n != nil && !n.Removed
}

// Node is the name of the registered node at address a.
func (c *Coordinator) Node(a netip.Addr) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.st.Nodes, func(n *node) bool { return address(n.ID) == a && !n.Removed })
	if i < 0 {
		return "", false
	}
	return c.st.Nodes[i].Name, true
}

// Has is whether a worker named name is on the mesh, connected or not. One
// that left or was removed is not.
func (c *Coordinator) Has(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byName(name) != nil
}

// Remove takes the worker named name off the mesh for good. Its poll ends
// and peers drop it at once. Its next poll finds it no longer authorized,
// which its worker takes as the word to leave. Its keys stay refused; the
// same machine joins again only with new keys, as a new install makes.
func (c *Coordinator) Remove(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.byName(name)
	if n == nil || name == worker.Harness {
		return fmt.Errorf("no worker %q on the mesh", name)
	}
	n.Removed = true
	c.changed(n)
	log.Printf("coordinator: %s removed", n.Name)
	return c.save()
}

// Rename gives the worker named old the name name, with its keys and
// address. Links, drives and sessions name workers, so they follow the name,
// not the machine, and none of them is changed. A drive's server is refused:
// its mounts would hang. The name is held until the node leaves: a machine
// that logs out and joins again takes its hostname.
func (c *Coordinator) Rename(old, name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.byName(old)
	if n == nil || old == worker.Harness || old == worker.Admin {
		return fmt.Errorf("no worker %q to rename", old)
	}
	if err := Name(name); err != nil {
		return err
	}
	if c.byName(name) != nil {
		return fmt.Errorf("worker %q exists: mainplane worker remove %s first", name, name)
	}
	for _, d := range slices.Sorted(maps.Keys(c.drives)) {
		if c.drives[d].Server == old {
			return fmt.Errorf("worker %s serves drive %s: name another server for it in the config first", old, d)
		}
	}
	n.Name = name
	c.changed(n)
	log.Printf("coordinator: %s renamed %s", old, name)
	return c.save()
}

// expire marks n quiet from now, and deletes it, when ephemeral, once it has
// been idle with no poll, unless it was removed, which keeps its keys
// refused. The caller holds mu, or is alone.
func (c *Coordinator) expire(n *node) {
	n.quiet = time.Now()
	if !n.Ephemeral {
		return
	}
	time.AfterFunc(idle, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if n.Removed || n.streams > 0 || time.Since(n.quiet) < idle || !slices.Contains(c.st.Nodes, n) {
			return
		}
		c.st.Nodes = slices.DeleteFunc(c.st.Nodes, func(p *node) bool { return p == n })
		c.wake()
		if err := c.save(); err != nil {
			log.Printf("coordinator: %v", err)
		}
		log.Printf("coordinator: %s expired, no map poll for %s", n.Name, idle)
		go c.Gone(n.Name)
	})
}

// Handle serves the Noise key at /key and the protocol at /ts2021 on mux.
func (c *Coordinator) Handle(mux *http.ServeMux) {
	mux.HandleFunc("GET /key", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tailcfg.OverTLSPublicKeyResponse{PublicKey: c.key.Public()})
	})
	mux.HandleFunc("/ts2021", c.upgrade)
}

// upgrade is headscale's NoiseUpgradeHandler: HTTP/2 over the Noise
// connection, with register and map.
func (c *Coordinator) upgrade(w http.ResponseWriter, r *http.Request) {
	addr := auth.Addr(r)
	conn, err := controlhttpserver.AcceptHTTP(r.Context(), w, r, c.key, nil)
	if err != nil {
		log.Printf("coordinator: %s: %v", addr, err)
		return
	}
	defer func() { _ = conn.Close() }()
	machine := conn.Peer()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /machine/register", func(w http.ResponseWriter, r *http.Request) {
		var req tailcfg.RegisterRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.register(machine, addr, req))
	})
	mux.HandleFunc("POST /machine/map", func(w http.ResponseWriter, r *http.Request) {
		c.serveMap(w, r, machine)
	})
	// x/net v0.60.0 deprecates this for net/http's own HTTP/2, a move that is
	// its own change: this is every worker's control connection.
	(&http2.Server{ReadIdleTimeout: pingIdle}).ServeConn(conn, &http2.ServeConnOpts{Context: r.Context(), BaseConfig: &http.Server{Handler: http.MaxBytesHandler(mux, bodyLimit)}}) //nolint:staticcheck
}

// register is headscale's handleRegister for pre-auth keys, where the key is
// the join secret. A node key already registered to the machine needs none.
func (c *Coordinator) register(machine key.MachinePublic, addr string, req tailcfg.RegisterRequest) tailcfg.RegisterResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.byKey(req.NodeKey)
	if n != nil && n.Machine != machine {
		return tailcfg.RegisterResponse{Error: "node key registered to another machine"}
	}
	// A past expiry is a logout, and a node that leaves is gone.
	if !req.Expiry.IsZero() && req.Expiry.Before(time.Now()) {
		if n != nil {
			c.st.Nodes = slices.DeleteFunc(c.st.Nodes, func(p *node) bool { return p == n })
			c.wake()
			if err := c.save(); err != nil {
				return tailcfg.RegisterResponse{Error: err.Error()}
			}
			log.Printf("coordinator: %s left", n.Name)
			go c.Gone(n.Name)
		}
		return tailcfg.RegisterResponse{NodeKeyExpired: true}
	}
	if n == nil {
		var secret string
		if req.Auth != nil {
			secret = req.Auth.AuthKey
		}
		var err error
		if n, err = c.admit(machine, secret, addr, req.Ephemeral, req.Hostinfo); err != nil {
			return tailcfg.RegisterResponse{Error: err.Error()}
		}
		n.Key, n.Hostinfo = req.NodeKey, req.Hostinfo
		c.changed(n)
		if err := c.save(); err != nil {
			return tailcfg.RegisterResponse{Error: err.Error()}
		}
		log.Printf("coordinator: %s joined as %s from %s, ephemeral %v", n.Name, address(n.ID), addr, n.Ephemeral)
	}
	return tailcfg.RegisterResponse{
		MachineAuthorized: !n.Removed,
		User:              tailcfg.User{ID: user, DisplayName: "mainplane"},
		Login:             tailcfg.Login{ID: tailcfg.LoginID(user), LoginName: "mainplane", DisplayName: "mainplane"},
	}
}

// admit is the node machine registers a new node key as, with secret from
// addr, ephemeral if it asks to be. A machine keeps its address and name. A
// new harness node or admin takes its reserved name from the node that had
// it, as when the harness's node lost its keys or admin was installed again.
// The caller holds mu.
func (c *Coordinator) admit(machine key.MachinePublic, secret, addr string, ephemeral bool, hi *tailcfg.Hostinfo) (*node, error) {
	reserved := worker.Harness
	if subtle.ConstantTimeCompare([]byte(secret), []byte(c.self)) != 1 {
		var err error
		if reserved, err = c.join(secret, addr); err != nil {
			return nil, err
		}
	}
	if n := c.byMachine(machine); n != nil {
		return n, nil
	}
	name := reserved
	switch {
	case name == "":
		name = c.name(hi)
	case name != worker.Harness && name != worker.Admin && c.byName(name) != nil:
		return nil, fmt.Errorf("worker %s exists, so its join token is spent and refused: mainplane worker remove %s, then a new token", name, name)
	}
	// The node that had the harness's or admin's name gives it up, and the
	// new node takes its address too, so a drive mounted from a server that
	// was installed again still reaches it. Any other name is free (see name).
	gives := func(p *node) bool { return (reserved == worker.Harness || reserved == worker.Admin) && p.Name == name }
	n := &node{ID: c.st.Next, Name: name, Machine: machine, Ephemeral: ephemeral}
	if i := slices.IndexFunc(c.st.Nodes, gives); i >= 0 {
		n.ID = c.st.Nodes[i].ID
	} else {
		c.st.Next++
	}
	c.st.Nodes = slices.DeleteFunc(c.st.Nodes, gives)
	c.st.Nodes = append(c.st.Nodes, n)
	c.expire(n)
	return n, nil
}

// serveMap is headscale's PollNetMapHandler. A poll gets the whole map, then
// what changes, then a keepalive when nothing has for a while. A request
// that does not poll only updates the node.
func (c *Coordinator) serveMap(w http.ResponseWriter, r *http.Request, machine key.MachinePublic) {
	var req tailcfg.MapRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	n := c.byKey(req.NodeKey)
	if n == nil || n.Machine != machine {
		c.mu.Unlock()
		http.Error(w, "node not found", http.StatusNotFound)
		return
	}
	c.update(n, req)
	if !req.Stream {
		c.mu.Unlock()
		return
	}
	wake := make(chan struct{}, 1)
	c.wakes[wake] = true
	n.streams++
	c.changed(n)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.wakes, wake)
		if n.streams--; n.streams == 0 {
			c.expire(n)
		}
		c.changed(n)
		c.mu.Unlock()
	}()

	sent, host := map[tailcfg.NodeID]uint64{}, ""
	var rules []tailcfg.FilterRule
	ka := keepAlive + rand.N(jitter)
	tick := time.NewTicker(ka)
	defer tick.Stop()
	for full := true; ; full = false {
		c.mu.Lock()
		resp, ok := c.delta(n, sent, &host, &rules, full)
		c.mu.Unlock()
		if !ok {
			return
		}
		if resp != nil {
			if err := write(w, req.Compress, resp); err != nil {
				return
			}
			tick.Reset(ka)
		}
		select {
		case <-r.Context().Done():
			return
		case <-wake:
		case <-tick.C:
			if err := write(w, req.Compress, &tailcfg.MapResponse{KeepAlive: true}); err != nil {
				return
			}
		}
	}
}

// update takes what a map request says about n. Peers see a new disco key,
// endpoints or home relay; the rest they do not need.
func (c *Coordinator) update(n *node, req tailcfg.MapRequest) {
	moved := false
	if !req.DiscoKey.IsZero() && req.DiscoKey != n.Disco {
		n.Disco, moved = req.DiscoKey, true
	}
	if req.Endpoints != nil && !slices.Equal(req.Endpoints, n.Endpoints) {
		n.Endpoints, moved = req.Endpoints, true
	}
	if hi := req.Hostinfo; hi != nil {
		// A client sends NetInfo only when it changed.
		if hi = hi.Clone(); hi.NetInfo == nil && n.Hostinfo != nil {
			hi.NetInfo = n.Hostinfo.NetInfo
		}
		moved = moved || home(hi) != home(n.Hostinfo)
		n.Hostinfo = hi
	}
	n.capVer = req.Version
	if moved {
		c.changed(n)
		if err := c.save(); err != nil {
			log.Printf("coordinator: %v", err)
		}
	}
}

// delta is what n has not seen: itself and every peer it sees whose version
// differs from sent, peers gone from its sight since, and, each in the full
// map and when it changed, the relay map (from host) and the packet filter
// (from rules). It is nil when there is nothing, and not ok once n itself is
// gone, or removed since the full map, which told it so.
func (c *Coordinator) delta(n *node, sent map[tailcfg.NodeID]uint64, host *string, rules *[]tailcfg.FilterRule, full bool) (*tailcfg.MapResponse, bool) {
	if !slices.Contains(c.st.Nodes, n) || n.Removed && !full {
		return nil, false
	}
	r := &tailcfg.MapResponse{}
	live := map[tailcfg.NodeID]bool{n.ID: true}
	if v, ok := sent[n.ID]; full || !ok || v != n.ver {
		sent[n.ID] = n.ver
		r.Node = tail(n)
	}
	if full {
		r.Domain = project
		r.UserProfiles = []tailcfg.UserProfile{{ID: user, LoginName: "mainplane", DisplayName: "mainplane"}}
	}
	if full || c.host != *host {
		*host = c.host
		r.DERPMap = c.relayMap(n)
	}
	peers, filter := c.access(n)
	if full || !reflect.DeepEqual(filter, *rules) {
		*rules = filter
		// By name, not in PacketFilter: that one cannot carry an empty list.
		r.PacketFilters = map[string][]tailcfg.FilterRule{"base": filter}
	}
	for _, p := range peers {
		live[p.ID] = true
		if v, ok := sent[p.ID]; ok && v == p.ver {
			continue
		}
		sent[p.ID] = p.ver
		if full {
			r.Peers = append(r.Peers, tail(p))
		} else {
			r.PeersChanged = append(r.PeersChanged, tail(p))
		}
	}
	for id := range sent {
		if !live[id] {
			r.PeersRemoved = append(r.PeersRemoved, id)
			delete(sent, id)
		}
	}
	if !full && r.Node == nil && r.DERPMap == nil && r.PacketFilters == nil && r.PeersChanged == nil && r.PeersRemoved == nil {
		return nil, true
	}
	return r, true
}

// access is the whole access rule for n: the peers in its map, and the packet
// filter of who may open what on it. WireGuard takes packets only from peers
// in the map, at both ends. A linked peer opens every port. A client of a
// drive n serves opens its file-sharing port, and the server of a drive n
// mounts opens nothing: it is in the map for its replies, which the filter
// passes. The filter is never nil.
func (c *Coordinator) access(n *node) ([]*node, []tailcfg.FilterRule) {
	clients, servers := map[*node]bool{}, map[*node]bool{}
	for name, d := range c.drives {
		s, err := c.check(name, d)
		if err != nil {
			continue
		}
		for _, p := range c.st.Nodes {
			if on(d, p) {
				clients[p] = clients[p] || s == n
				servers[s] = servers[s] || p == n
			}
		}
	}
	var peers []*node
	var all, nfs, smb []string
	for _, p := range c.st.Nodes {
		a := address(p.ID).String()
		switch {
		case p == n:
			continue
		case c.linked(n, p):
			all = append(all, a)
		case clients[p] && windows(p):
			smb = append(smb, a)
		case clients[p]:
			nfs = append(nfs, a)
		case !servers[p]:
			continue
		}
		peers = append(peers, p)
	}
	filter := []tailcfg.FilterRule{}
	open := func(from []string, ports tailcfg.PortRange, protos ...int) {
		if len(from) > 0 {
			filter = append(filter, tailcfg.FilterRule{SrcIPs: from, DstPorts: []tailcfg.NetPortRange{{IP: "*", Ports: ports}}, IPProto: protos})
		}
	}
	open(all, tailcfg.PortRangeAny)
	open(nfs, tailcfg.PortRange{First: nfsPort, Last: nfsPort}, int(ipproto.TCP))
	open(smb, tailcfg.PortRange{First: smbPort, Last: smbPort}, int(ipproto.TCP))
	return peers, filter
}

// linked is whether a and b reach each other on every port. The harness is
// linked with every node, two workers only by the config; a link to "*" is to
// every persistent worker. A removed node is linked with none.
func (c *Coordinator) linked(a, b *node) bool {
	switch {
	case a.Removed || b.Removed:
		return false
	case a.Name == worker.Harness || b.Name == worker.Harness:
		return true
	}
	return c.links[pair(a.Name, b.Name)] || c.links[pair(a.Name, everyone)] && !b.Ephemeral || c.links[pair(b.Name, everyone)] && !a.Ephemeral
}

// Link makes each pair of workers, by name, reach each other on every port,
// and no others, and wakes every map poll to send the change. A pair with "*"
// links its worker with every persistent worker.
func (c *Coordinator) Link(pairs [][2]string) {
	links := map[[2]string]bool{}
	for _, p := range pairs {
		links[pair(p[0], p[1])] = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.links = links
	c.wake()
}

func pair(a, b string) [2]string { return [2]string{min(a, b), max(a, b)} }

// tail is headscale's TailNode, trimmed: one address, no routes, no caps. A
// removed node is no longer authorized.
func tail(n *node) *tailcfg.Node {
	a := netip.PrefixFrom(address(n.ID), 128)
	online := n.streams > 0
	return &tailcfg.Node{
		ID:                n.ID,
		StableID:          tailcfg.StableNodeID(strconv.FormatInt(int64(n.ID), 10)),
		Name:              n.Name,
		User:              user,
		Key:               n.Key,
		Machine:           n.Machine,
		DiscoKey:          n.Disco,
		Addresses:         []netip.Prefix{a},
		AllowedIPs:        []netip.Prefix{a},
		Endpoints:         n.Endpoints,
		HomeDERP:          home(n.Hostinfo),
		Hostinfo:          n.Hostinfo.View(),
		Cap:               n.capVer,
		MachineAuthorized: !n.Removed,
		Online:            &online,
	}
}

// relayMap has the harness's relay first, because a WebSocket client dials
// the first node of a region, then two public STUN servers on different IPs,
// because telling a hard NAT needs two. Before the tunnel is up the map is
// empty, since the client would dial a STUN server as the relay: a node with
// an empty map still reports its endpoints, so nodes on loopback or a LAN
// find a direct path without the tunnel. Admin
// runs on the harness's machine, so it has the relay at the harness's own
// listener on loopback: no trip out to the front door and back, and the
// relay holds while the tunnel is down. So has the harness's own node: its
// relay is in this process, and a restarted harness is on it at once.
func (c *Coordinator) relayMap(n *node) *tailcfg.DERPMap {
	var nodes []*tailcfg.DERPNode
	if n.Name == worker.Admin || n.Name == worker.Harness {
		nodes = append(nodes, &tailcfg.DERPNode{Name: "harness", RegionID: region, HostName: c.local.Addr().String(), DERPPort: int(c.local.Port()), STUNPort: -1})
	} else if c.host != "" {
		nodes = append(nodes, &tailcfg.DERPNode{Name: "harness", RegionID: region, HostName: c.host, DERPPort: 443, STUNPort: -1})
	} else {
		return &tailcfg.DERPMap{}
	}
	nodes = append(nodes,
		&tailcfg.DERPNode{Name: "stun-cloudflare", RegionID: region, HostName: "stun.cloudflare.com", STUNPort: 3478, STUNOnly: true},
		&tailcfg.DERPNode{Name: "stun-google", RegionID: region, HostName: "stun.l.google.com", STUNPort: 19302, STUNOnly: true},
	)
	return &tailcfg.DERPMap{Regions: map[int]*tailcfg.DERPRegion{region: {RegionID: region, RegionCode: "harness", RegionName: "harness", Nodes: nodes}}}
}

// write is headscale's writeMapResponse: JSON, zstd framed when the client
// asks, behind its little-endian length.
func write(w http.ResponseWriter, compress string, r *tailcfg.MapResponse) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if compress == "zstd" {
		b = zstdframe.AppendEncode(nil, b, zstdframe.FastestCompression)
	}
	if _, err := w.Write(append(binary.LittleEndian.AppendUint32(nil, uint32(len(b))), b...)); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

// name is the hostname's first label in lower case letters, digits and
// single dashes, made unique with -2, -3 among nodes not removed, online or
// not: links, drives and sessions name a worker, so a machine that joins with
// new keys takes a name only once the operator removed the node that had it.
// No name has "--", the separator of long names, none is "xn", because a
// label starting "xn--" is punycode, and none is the harness's or admin's.
func (c *Coordinator) name(hi *tailcfg.Hostinfo) string {
	var h string
	if hi != nil {
		h, _, _ = strings.Cut(strings.ToLower(hi.Hostname), ".")
	}
	base := label(h)
	if base == "" {
		base = "worker"
	}
	name := base
	for i := 2; name == "xn" || name == worker.Harness || name == worker.Admin || c.byName(name) != nil; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	if name != base && base != worker.Harness && base != worker.Admin && c.byName(base) != nil {
		log.Printf("coordinator: worker %s exists, so this machine joins as %s. If %s is this machine with lost keys: mainplane worker remove %s, then mainplane worker rename %s %s", base, name, base, base, name, base)
	}
	return name
}

// Name is why name cannot be a worker's that an operator gives, or nil.
func Name(name string) error {
	if name == "" || label(name) != name || name == "xn" || name == worker.Harness || name == worker.Admin {
		return fmt.Errorf("%q is not a worker name: lower case letters, digits and single dashes, not xn, %s or %s", name, worker.Harness, worker.Admin)
	}
	return nil
}

// label is h with every run of characters other than lower case letters and
// digits made one dash, and none at either end.
func label(h string) string {
	var b []byte
	for _, r := range h {
		switch {
		case 'a' <= r && r <= 'z' || '0' <= r && r <= '9':
			b = append(b, byte(r))
		case len(b) > 0 && b[len(b)-1] != '-':
			b = append(b, '-')
		}
	}
	return strings.TrimSuffix(string(b), "-")
}

func address(id tailcfg.NodeID) netip.Addr {
	a := mesh.Prefix.Addr().As16()
	binary.BigEndian.PutUint64(a[8:], uint64(id))
	return netip.AddrFrom16(a)
}

func home(hi *tailcfg.Hostinfo) int {
	if hi == nil || hi.NetInfo == nil {
		return 0
	}
	return hi.NetInfo.PreferredDERP
}

// changed gives n a new version, so every poll sends it again.
func (c *Coordinator) changed(n *node) {
	c.ver++
	n.ver = c.ver
	c.wake()
}

func (c *Coordinator) wake() {
	for ch := range c.wakes {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (c *Coordinator) byKey(k key.NodePublic) *node {
	i := slices.IndexFunc(c.st.Nodes, func(n *node) bool { return n.Key == k })
	if i < 0 {
		return nil
	}
	return c.st.Nodes[i]
}

// byName is the node named name that is not removed.
func (c *Coordinator) byName(name string) *node {
	i := slices.IndexFunc(c.st.Nodes, func(n *node) bool { return n.Name == name && !n.Removed })
	if i < 0 {
		return nil
	}
	return c.st.Nodes[i]
}

func (c *Coordinator) byMachine(k key.MachinePublic) *node {
	i := slices.IndexFunc(c.st.Nodes, func(n *node) bool { return n.Machine == k })
	if i < 0 {
		return nil
	}
	return c.st.Nodes[i]
}

func (c *Coordinator) save() error {
	b, err := json.MarshalIndent(c.st, "", "  ")
	if err != nil {
		return err
	}
	// A node's endpoints change often, so a crash mid-write must leave the
	// last registry whole.
	if err := os.WriteFile(c.file+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(c.file+".tmp", c.file)
}
