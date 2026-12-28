package worker

import (
	"log"
	"net"
	"net/netip"
	"sync"

	"github.com/mainplane-ai/mainplane/pkg/mesh"
	"github.com/mainplane-ai/mainplane/pkg/nfsrelay"
)

// relays has an nfsrelay for each server of this Mac's drives. Mounts know
// nothing of it: their connections are caught on the mesh.
var relays struct {
	sync.Mutex
	by    map[netip.AddrPort]*nfsrelay.Relay
	ended bool
}

// relay carries the drives through relays from now on. After a panic in one
// they go straight to their servers until the worker starts again.
func relay(m *mesh.Mesh) {
	relays.by = map[netip.AddrPort]*nfsrelay.Relay{}
	var stop func()
	ready := make(chan struct{})
	stop, err := m.Catch(mesh.Catch{Port: 2049, Low: nfsrelay.HighPort, High: 1024, Serve: func(c net.Conn, to netip.AddrPort) {
		relays.Lock()
		r := relays.by[to]
		if r == nil && !relays.ended {
			r = nfsrelay.New(func(ports []int) (net.Conn, error) { return nfsrelay.Dial(to, ports) })
			relays.by[to] = r
			go func() {
				<-r.Broken()
				<-ready
				log.Print("nfs relay: broken; the drives go straight to their servers")
				stop()
			}()
		}
		relays.Unlock()
		if r == nil {
			_ = c.Close()
			return
		}
		r.Serve(c)
	}})
	if err != nil {
		log.Printf("nfs relay: %v", err)
	}
	close(ready)
}

// endRelays is for before the worker ends or becomes a new release: the
// kernel does not send again what a relay has acknowledged, so a call without
// its reply would hang until the kernel's next lease renewal.
func endRelays() {
	relays.Lock()
	relays.ended = true
	relays.Unlock()
	var wg sync.WaitGroup
	for _, r := range relays.by {
		wg.Go(r.Close)
	}
	wg.Wait()
}
