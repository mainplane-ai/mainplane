package harness

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/version"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// Announce tells every client and worker that the harness restarts to become
// release to, before it does. An empty to takes the notice back, as after a
// failed download. A long poll ends at once, so each client holds the notice
// before the harness goes.
func (h *Harness) Announce(to string) {
	var u *api.Updating
	if to != "" {
		u = &api.Updating{From: version.V, To: to, Since: time.Now().UTC()}
	}
	h.umu.Lock()
	h.updating = u
	if h.announced != nil {
		close(h.announced)
	}
	h.announced = make(chan struct{})
	h.umu.Unlock()
	h.Workers.announce(u)
}

// Announced is closed at the next Announce.
func (h *Harness) Announced() <-chan struct{} {
	h.umu.Lock()
	defer h.umu.Unlock()
	if h.announced == nil {
		h.announced = make(chan struct{})
	}
	return h.announced
}

// Mark puts the release, and the notice while it holds, in w's headers.
func (h *Harness) Mark(w http.ResponseWriter) {
	w.Header().Set(api.VersionHeader, version.V)
	h.umu.Lock()
	u := h.updating
	h.umu.Unlock()
	if u == nil {
		w.Header().Del(api.UpdatingHeader)
		return
	}
	b, _ := json.Marshal(u)
	w.Header().Set(api.UpdatingHeader, string(b))
}

// announce sends each connected worker the notice; nil, an empty body, takes
// it back.
func (p *Pool) announce(u *api.Updating) {
	var b []byte
	if u != nil {
		b, _ = json.Marshal(u)
	}
	p.mu.Lock()
	rs := make([]*Remote, 0, len(p.m))
	for _, r := range p.m {
		rs = append(rs, r)
	}
	p.mu.Unlock()
	for _, r := range rs {
		r.wmu.Lock()
		_ = r.send(worker.Frame{Header: worker.Header{Kind: worker.Updating}, Body: b}) // a failed send is the connection gone; serve sees it
		r.wmu.Unlock()
	}
}
