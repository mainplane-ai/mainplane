package worker

import (
	"errors"
	"log"
	"net"
	"net/netip"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/mesh"
)

// Redial waits grow from a blink, so a harness restart costs no visible time,
// to five seconds: a harness is restarted often while it is developed, and a
// worker that takes a minute to come back reads as a failure. A dial a second
// against a dead harness costs nothing. A dial waits longer than the longest
// wait: a first connect over a relayed path can take seconds.
// A keepalive probe every 5s idle meets a restarted harness's reset within
// seconds; a harness that is gone takes the OS's count of probes.
const (
	redialMin   = 200 * time.Millisecond
	redialMax   = 5 * time.Second
	dialTimeout = 10 * time.Second
	keepAlive   = 5 * time.Second
)

// Default is the interpreters of each OS: its shell, the default, then js,
// which every worker has. Windows lists pwsh, then powershell (Windows
// PowerShell 5.1), which every Windows has.
var Default = map[string][]string{"windows": {"pwsh", "powershell", "js"}, "linux": {"bash", "js"}, "darwin": {"bash", "js"}}

// Dial makes this machine a worker of the harness on m: dial the harness's
// node at the address the last map gives it, serve until the connection
// ends, dial again, until the harness removes this worker. WireGuard proved
// both ends, so the hello carries no secret. A connection that ends within
// the longest wait, as a refused hello does, keeps the backoff; only one that
// held resets it. The js folder is readied beside it. The drives outlive
// every connection, and go with the mesh; Dial returns them at once, for a
// Windows service told to drop them.
func Dial(m *mesh.Mesh, l Local) *drives {
	go startJS(l)
	ds, err := newDrives(l.Operator)
	if err != nil {
		log.Fatal(err)
	}
	m.Report(ds.text)
	go dial(m, l, ds)
	return ds
}

func dial(m *mesh.Mesh, l Local, ds *drives) {
	wait, d := redialMin, net.Dialer{Timeout: dialTimeout, KeepAlive: keepAlive}
	for {
		err := errors.New("no server in the mesh map yet")
		if a, ok := m.Peer(Harness); ok {
			var conn net.Conn
			at := netip.AddrPortFrom(a, Port).String()
			if conn, err = d.Dial("tcp", at); err == nil {
				log.Printf("connected to the server at %s as %s", at, l.Name)
				start, done := time.Now(), make(chan struct{})
				go hangUp(m, conn, done)
				err = Serve(conn, l, ds)
				close(done)
				_ = conn.Close()
				if time.Since(start) > redialMax {
					wait = redialMin
				}
			}
			// The connection is lost, maybe with the route or rule to the
			// harness: systemd-networkd removes rules it did not make. With
			// them gone a dial fails as unreachable, or times out by a
			// default route.
			if err := m.Reroute(); err != nil {
				log.Printf("mesh: reroute: %v", err)
			}
		}
		log.Printf("%v, redial in %s", err, wait)
		select {
		case <-m.Removed():
			log.Print("removed from the mesh: no redial, its drives go")
			ds.drop()
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, redialMax)
	}
}

// node is what hangUp reads of the mesh.
type node interface {
	Self() netip.Addr
	Keys(name string) string
	Changed() <-chan struct{}
}

// hangUp closes conn once a map says the harness's node started again or
// this node's address is no longer the one conn is from, until done. A
// harness that stops sends no FIN, and its successor's reset comes only with
// a keepalive, seconds later. A harness that lost this node registers it
// again at a new address, and Linux and macOS keep a connection from the old
// one open for minutes: its keepalives go nowhere and no reset comes back.
func hangUp(m node, conn net.Conn, done <-chan struct{}) {
	from := conn.LocalAddr().(*net.TCPAddr).AddrPort().Addr()
	changed, keys := m.Changed(), m.Keys(Harness)
	for {
		select {
		case <-done:
			return
		case <-changed:
		}
		changed = m.Changed()
		if a := m.Self(); a.IsValid() && a != from {
			log.Printf("this node moved from %s to %s: hanging up", from, a)
			_ = conn.Close()
			return
		}
		if k := m.Keys(Harness); k != "" && k != keys {
			log.Print("the harness started again: hanging up")
			_ = conn.Close()
			return
		}
	}
}
