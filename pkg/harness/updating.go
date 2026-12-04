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

// Marked is next with the release, and the notice while it holds, in the
// headers of each answer as it is written: an answer begun before an
// announcement and written after carries it.
func (h *Harness) Marked(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(&marked{ResponseWriter: w, h: h}, r) })
}

type marked struct {
	http.ResponseWriter
	h       *Harness
	written bool
}

func (m *marked) WriteHeader(code int) {
	if !m.written {
		m.written = true
		m.h.mark(m.ResponseWriter)
	}
	m.ResponseWriter.WriteHeader(code)
}

func (m *marked) Write(b []byte) (int, error) {
	if !m.written {
		m.WriteHeader(http.StatusOK)
	}
	return m.ResponseWriter.Write(b)
}

func (m *marked) Flush() {
	if !m.written {
		m.WriteHeader(http.StatusOK)
	}
	if f, ok := m.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (m *marked) Unwrap() http.ResponseWriter { return m.ResponseWriter }

// mark puts the release, and the notice while it holds, in w's headers.
func (h *Harness) mark(w http.ResponseWriter) {
	w.Header().Set(api.VersionHeader, version.V)
	h.umu.Lock()
	u := h.updating
	h.umu.Unlock()
	if u == nil {
		return
	}
	b, _ := json.Marshal(u)
	w.Header().Set(api.UpdatingHeader, string(b))
}

// announce sends each connected worker the notice, and keeps it for each
// that connects after; nil, an empty body, takes it back. A stalled worker
// delays only its own.
func (p *Pool) announce(u *api.Updating) {
	var b []byte
	if u != nil {
		b, _ = json.Marshal(u)
	}
	p.mu.Lock()
	p.notice = b
	rs := make([]*Remote, 0, len(p.m))
	for _, r := range p.m {
		rs = append(rs, r)
	}
	p.mu.Unlock()
	for _, r := range rs {
		go r.announce(p)
	}
}

// announce sends the worker the notice in force when its turn to write
// comes, so the last frame it gets is the newest notice, whatever order
// the goroutines of successive notices run in.
func (r *Remote) announce(p *Pool) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	p.mu.Lock()
	b := p.notice
	p.mu.Unlock()
	_ = r.send(worker.Frame{Header: worker.Header{Kind: worker.Updating}, Body: b}) // a failed send is the connection gone; serve sees it
}
