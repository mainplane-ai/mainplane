package coordinator

import (
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// TestRelayMapFirstNodeRelays checks that a region's first node, the one a
// WebSocket client dials, is never a STUN server, and that only admin and the
// harness's own node have a relay region before the tunnel is up.
func TestRelayMapFirstNodeRelays(t *testing.T) {
	c := &Coordinator{}
	for _, host := range []string{"", "a.trycloudflare.com"} {
		c.host = host
		for _, name := range []string{worker.Harness, worker.Admin, "w"} {
			regions := c.relayMap(&node{Name: name}).Regions
			want := 1
			if host == "" && name != worker.Admin && name != worker.Harness {
				want = 0
			}
			if len(regions) != want {
				t.Errorf("host %q, node %s: %d regions, want %d", host, name, len(regions), want)
			}
			for _, r := range regions {
				if len(r.Nodes) == 0 || r.Nodes[0].STUNOnly {
					t.Errorf("host %q, node %s: region %d starts with no relay", host, name, r.RegionID)
				}
			}
		}
	}
}
