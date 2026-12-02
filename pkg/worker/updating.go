package worker

import (
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/version"
)

// A failed update is shown this long after the harness came back: long
// enough for whoever looks next, short enough not to stay as noise.
const failedShown = time.Hour

// held is the harness's last word that it restarts for an update, which
// mainplane status shows while the harness is away. A harness that comes
// back on this worker's release, the one it left, did not update: that shows
// for failedShown. One on another release has this worker update and
// restart, which ends the notice with the process.
type held struct {
	mu     sync.Mutex
	u      *Notice
	failed time.Time // when the harness came back on the old release
}

// set keeps the notice in b; an empty b takes it back.
func (n *held) set(b []byte) {
	var u *Notice
	if len(b) > 0 {
		u = &Notice{}
		if err := json.Unmarshal(b, u); err != nil {
			log.Printf("updating notice %q: %v", b, err)
			return
		}
	}
	n.mu.Lock()
	n.u, n.failed = u, time.Time{}
	n.mu.Unlock()
}

// back is the harness taking this worker again.
func (n *held) back() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.u == nil || !n.failed.IsZero() {
		return
	}
	if n.u.To == version.V || version.V == "dev" { // a local build stays connected across releases: it cannot tell
		n.u = nil
		return
	}
	n.failed = time.Now()
}

// text is a failed update's line for mainplane status, none when there is none.
func (n *held) text(now time.Time) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.u != nil && !n.failed.IsZero() && now.Sub(n.failed) < failedShown {
		return n.u.Failed() + "\n"
	}
	return ""
}

// away is the notice's line while the harness restarts for an update it
// announced, none otherwise.
func (n *held) away() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.u == nil || !n.failed.IsZero() {
		return ""
	}
	return n.u.Line(time.Now())
}
