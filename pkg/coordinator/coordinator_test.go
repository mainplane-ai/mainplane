package coordinator

import (
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// TestRelayMapFirstNodeRelays checks that a region's first node, the one a
// WebSocket client dials, is never a STUN server, before the tunnel is up
// and after.
func TestRelayMapFirstNodeRelays(t *testing.T) {
	c := &Coordinator{}
	for _, host := range []string{"", "a.trycloudflare.com"} {
		c.host = host
		for _, name := range []string{worker.Harness, worker.Admin, "w"} {
			for _, r := range c.relayMap(&node{Name: name}).Regions {
				if len(r.Nodes) == 0 || r.Nodes[0].STUNOnly {
					t.Errorf("host %q, node %s: region %d starts with no relay", host, name, r.RegionID)
				}
			}
		}
	}
}
