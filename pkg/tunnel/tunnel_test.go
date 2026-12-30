package tunnel

import (
	"testing"
	"testing/synctest"
	"time"
)

// TestDrops: only a row of Cloudflare's answers is a dropped tunnel, not one
// answer, answers far apart, or the errors of a network that is down.
func TestDrops(t *testing.T) {
	for _, c := range []struct {
		name, line string
		every      time.Duration
		n          int
		want       bool
	}{
		{"row", notFound, 30 * time.Second, 3, true},
		{"slow row", notFound, 86 * time.Second, 2, true},
		{"one", notFound, 0, 1, false},
		{"short row", notFound, 10 * time.Second, 3, false},
		{"far apart", notFound, 3 * time.Minute, 4, false},
		{"offline", "failed to dial to edge with quic: timeout", 30 * time.Second, 9, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var d drops
				for i := range c.n {
					if i > 0 {
						time.Sleep(c.every)
					}
					_, _ = d.Write([]byte("ERR Register tunnel error error=\"Unauthorized: " + c.line + "\"\n"))
				}
				if d.sure() != c.want {
					t.Errorf("sure is %v", !c.want)
				}
				time.Sleep(dropGap + time.Second)
				if d.sure() {
					t.Error("still sure after the answers ended")
				}
			})
		})
	}
}
