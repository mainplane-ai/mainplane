package worker

import (
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// fakeNode is a mesh whose map the test changes.
type fakeNode struct {
	mu      sync.Mutex
	self    netip.Addr
	keys    string
	changed chan struct{}
	read    chan struct{} // closed when hangUp first reads the keys
}

func (f *fakeNode) Self() netip.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.self
}

func (f *fakeNode) Keys(string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.read:
	default:
		close(f.read)
	}
	return f.keys
}

func (f *fakeNode) Changed() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changed
}

// set changes the map, as a new one from the coordinator does.
func (f *fakeNode) set(self netip.Addr, keys string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.self, f.keys = self, keys
	close(f.changed)
	f.changed = make(chan struct{})
}

// hangUp closes the connection at the map that says the harness started
// again or this node moved, and at no other map; done ends it with the
// connection open.
func TestHangUp(t *testing.T) {
	moved := netip.MustParseAddr("fd7c:9a2e:4b10::9")
	for _, c := range []struct {
		name    string
		self    netip.Addr // in the second map; the first is unchanged
		keys    string
		hangsUp bool
	}{
		{"harness started again", netip.Addr{}, "node disco2", true},
		{"node moved", moved, "node disco1", true},
		{"harness not in the map", netip.Addr{}, "", false},
		{"nothing of ours changed", netip.Addr{}, "node disco1", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ln.Close() }()
			conn, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			from := conn.LocalAddr().(*net.TCPAddr).AddrPort().Addr()
			m := &fakeNode{self: from, keys: "node disco1", changed: make(chan struct{}), read: make(chan struct{})}
			done, ended := make(chan struct{}), make(chan struct{})
			go func() { hangUp(m, conn, done); close(ended) }()
			<-m.read
			m.set(from, "node disco1") // a map with nothing of ours in it
			self := from
			if c.self.IsValid() {
				self = c.self
			}
			m.set(self, c.keys)
			if !c.hangsUp {
				select {
				case <-ended:
					t.Fatal("hung up")
				case <-time.After(100 * time.Millisecond):
				}
				close(done)
			}
			select {
			case <-ended:
			case <-time.After(5 * time.Second):
				t.Fatal("still waiting")
			}
			if _, err := conn.Write([]byte("x")); (err != nil) != c.hangsUp {
				t.Fatalf("write after: %v, want closed %v", err, c.hangsUp)
			}
		})
	}
}
