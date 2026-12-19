package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
	"github.com/mainplane-ai/mainplane/pkg/version"
)

// session is what the harness holds in memory about one session: a cache of
// the file, never the other way round. Every open, append, and close of the
// session's file happens under mu. A step holds the file open for its whole
// run, so a message posted mid-step appends to the same handle and returns at
// once.
type session struct {
	id      string
	mu      sync.Mutex
	f       *statefile.File // the file, while a step holds it
	changed chan struct{}   // closed and replaced on every append, and when a runner ends
	retry   bool            // a run asked to step past a failed tip
	carry   string          // the agent asked to continue: the next session's first message, once this turn ends
	stopped string          // who asked for the stop, while one is in flight
	logs    sync.Mutex      // held by copyLogs from Load to the last Write, so an older copy never lands last
	copied  map[string]int  // under logs: for each worker, the n of the tip its copy ends at
	exports atomic.Int64    // copyLogs calls asked for; a waiting one leaves to a newer one
	conn    provider.Conn   // the provider's socket, kept from step to step within a run

	// under Harness.mu
	running  bool               // a runner goroutine is stepping this session
	kicked   bool               // a kick arrived while running: look again before stopping
	cancel   context.CancelFunc // ends the running step
	base     context.Context    // what the runner was kicked with, which lives as long as the harness
	done     chan struct{}      // closed when the runner goroutine ends
	deleting bool               // no kick starts or continues a runner, no agent adopts the session
	handoff  bool               // the run is handing its task to the agent's next session, until it ends
}

func (h *Harness) session(id string) *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.s == nil {
		h.s = map[string]*session{}
	}
	s, ok := h.s[id]
	if !ok {
		s = &session{id: id, changed: make(chan struct{})}
		h.s[id] = s
	}
	return s
}

// hold opens the file for a step.
func (s *session) hold(sessions statefile.Sessions, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := sessions.Open(id)
	if err != nil {
		return err
	}
	s.f = f
	return nil
}

func (s *session) release() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.f.Close()
	s.f = nil
	return err
}

// write appends one record to f, wakes every waiter, and marks the session
// for the index. The caller holds s.mu.
func (h *Harness) write(s *session, f *statefile.File, r statefile.Record) (int, error) {
	if err := f.Append(r); err != nil {
		return 0, err
	}
	close(s.changed)
	s.changed = make(chan struct{})
	h.touch(s.id)
	return f.N(), nil
}

// append writes one record to the file a step holds.
func (h *Harness) append(s *session, r statefile.Record) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return h.write(s, s.f, r)
}

// Part is one body of a post: its content type and bytes.
type Part struct {
	Type string
	Body []byte
}

// Post appends one message record per part under one lock and kicks the
// session once, so a text and an image reach the model as one turn. The
// append is the acknowledgement: a closed session starts stepping on it, a
// stepping one sees it at its next context build. Returns the last n. A post
// with a key appends only the parts the file does not hold with that key, so
// a connector that lost the reply posts again and the post ends whole, once.
func (h *Harness) Post(ctx context.Context, id, via, key string, parts []Part) (int, error) {
	return h.post(ctx, id, via, key, parts, true)
}

// post is Post that kicks the session only with kick: a post that more parts
// of the same message follow leaves them all for one turn.
func (h *Harness) post(ctx context.Context, id, via, key string, parts []Part, kick bool) (int, error) {
	s := h.session(id)
	kind, source := statefile.Message, ""
	n, err := func() (int, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, live := h.Holder(id) // under the lock a rollover's continue note takes, after it moves the agent
		quiet := !live && !Person(via)
		var done, n int
		if key != "" || quiet {
			chain, err := h.Sessions.Load(id)
			if err != nil {
				return 0, err
			}
			// A session its agent has moved on from, or lost, takes what no
			// person posts, such as a job's end, as a note that wakes nothing.
			if quiet && slices.ContainsFunc(chain, func(r statefile.Record) bool { return r.Kind == statefile.System && r.Source == "apps" }) {
				kind, source, kick = statefile.System, via, false
			}
			done, n = holds(chain, key)
		}
		if done >= len(parts) {
			return n, nil
		}
		f := s.f
		if f == nil {
			var err error
			if f, err = h.Sessions.Open(id); err != nil {
				return 0, err
			}
			defer func() { _ = f.Close() }()
		}
		for _, p := range parts[done:] {
			var err error
			if n, err = h.write(s, f, statefile.Record{Header: statefile.Header{Kind: kind, Type: p.Type, Via: via, Source: source, IdempotencyKey: key}, Body: p.Body}); err != nil {
				return 0, err
			}
		}
		return n, nil
	}()
	if err != nil {
		return 0, err
	}
	if kick {
		h.Kick(ctx, id)
	}
	return n, nil
}

// holds is how many messages and notes the file holds with key, and the n of
// the last one.
func holds(chain []statefile.Record, key string) (done, n int) {
	for _, r := range chain {
		if (r.Kind == statefile.Message || r.Kind == statefile.System) && r.IdempotencyKey == key && key != "" {
			done, n = done+1, r.N
		}
	}
	return done, n
}

// SetWorkers appends a config record that is the newest one with these
// workers, under the lock a post takes. Nothing else in the config changes. A
// step running keeps the config it started with; the next step lists the new
// workers to the model as a change.
func (h *Harness) SetWorkers(id, via string, workers []statefile.Worker) (int, error) {
	return h.setConf(id, via, func(c *statefile.Conf) { c.Workers = workers })
}

// setConf appends a config record: the session's config as change leaves it.
// The model reads what changed at the next step, so nothing wakes.
func (h *Harness) setConf(id, via string, change func(*statefile.Conf)) (int, error) {
	s := h.session(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	chain, err := h.Sessions.Load(id)
	if err != nil {
		return 0, err
	}
	conf, err := config(chain)
	if err != nil {
		return 0, err
	}
	change(&conf)
	if conf.Workers == nil {
		conf.Workers = []statefile.Worker{}
	}
	body, err := json.Marshal(conf)
	if err != nil {
		return 0, err
	}
	f := s.f
	if f == nil {
		if f, err = h.Sessions.Open(id); err != nil {
			return 0, err
		}
		defer func() { _ = f.Close() }()
	}
	return h.write(s, f, statefile.Record{Header: statefile.Header{Kind: statefile.Config, Type: "application/json", Via: via}, Body: body})
}

// MaxName bounds a session's name: a title a list shows on one line.
const MaxName = 100

// CheckName checks a name of an agent or project.
func CheckName(n string) error {
	if len(n) > MaxName || !utf8.ValidString(n) || strings.ContainsFunc(n, newline) {
		return fmt.Errorf("a name is one line of at most %d bytes of UTF-8", MaxName)
	}
	return nil
}

// newline is any rune that breaks or controls a line, U+2028 and U+2029 too.
func newline(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) }

func name(via, n string) statefile.Record {
	return statefile.Record{Header: statefile.Header{Kind: statefile.Name, Type: "text/plain", Via: via}, Body: []byte(n)}
}

// SetName appends a name record under the lock a post takes. An empty name
// removes the session's name. The model never sees it and status is unchanged.
func (h *Harness) SetName(id, via, n string) (int, error) {
	if err := CheckName(n); err != nil {
		return 0, err
	}
	s := h.session(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.f
	if f == nil {
		var err error
		if f, err = h.Sessions.Open(id); err != nil {
			return 0, err
		}
		defer func() { _ = f.Close() }()
	}
	return h.write(s, f, name(via, n))
}

// Delete stops the session, then removes its file for good. Append-only is
// of records: none is ever changed, and a session goes whole. It waits for
// the stopped step to end, so no step writes to a file that is gone; under
// the lock a post takes, so no post does. Copies keep their own files,
// workers their logs.
func (h *Harness) Delete(ctx context.Context, id, via string) error {
	// An agent always has its live session: asked once no agent can adopt
	// the session and before the stop, so a refusal leaves it as it was.
	s := h.session(id)
	release, err := h.halt(ctx, s, via, func() error {
		if a, ok := h.Holder(id); ok {
			return fmt.Errorf("%w: session %s is the live session of agent %s: delete the agent, or let it roll over to a new session", ErrLive, id, a.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer release()
	h.mu.Lock()
	s.mu.Lock()
	h.mu.Unlock()
	if err = os.Remove(h.Sessions.Path(id)); err == nil {
		h.lockIndex()
		delete(h.index, id)
		delete(h.dirty, id)
		h.gone[id] = true
		h.imu.Unlock()
		close(s.changed) // long polls end, and read that it is gone
		s.changed = make(chan struct{})
	}
	s.mu.Unlock() // before h.mu: the order is h.mu then s.mu, never the reverse
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no session %s", id)
	} else if err != nil {
		return err
	}
	h.mu.Lock()
	delete(h.s, id)
	h.mu.Unlock()
	log.Printf("session %s: deleted by %s", id, via)
	return nil
}

// halt stops the session and waits for its runner to end. Until the func it
// returns is called no kick starts another and no agent adopts the session,
// so the caller finds it still. ok, when given, is asked once that holds and
// before the stop: its error ends the halt with the session as it was.
func (h *Harness) halt(ctx context.Context, s *session, via string, ok func() error) (func(), error) {
	h.mu.Lock()
	if s.deleting {
		h.mu.Unlock()
		return nil, fmt.Errorf("session %s is already being deleted", s.id)
	}
	s.deleting = true
	h.mu.Unlock()
	release := func() {
		h.mu.Lock()
		s.deleting = false
		h.mu.Unlock()
	}
	if ok != nil {
		if err := ok(); err != nil {
			release()
			return nil, err
		}
	}
	if err := h.Stop(ctx, s.id, via); err != nil {
		log.Printf("session %s: stop before delete: %v", s.id, err) // a broken file still goes
	}
	h.mu.Lock()
	done := s.done
	h.mu.Unlock()
	if done != nil { // closed after the runner's last write, which is later than running going false
		select {
		case <-done:
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		}
	}
	return release, nil
}

// Kick steps a session in the background until it is not open. A kick during
// a run makes the runner look once more before it stops, so a message that
// lands as a run ends is not left waiting. Each pass gets its own context so
// a stop ends one pass and not the next. A pass that ends closed or failed
// copies the file to the session's workers.
func (h *Harness) Kick(ctx context.Context, id string) {
	s := h.session(id)
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.deleting {
		return
	}
	if s.running {
		s.kicked = true
		return
	}
	s.running, s.done = true, make(chan struct{})
	done := s.done
	rctx, cancel := context.WithCancel(ctx)
	s.cancel, s.base = cancel, ctx
	go func() {
		for {
			st, err := h.Run(rctx, id)
			cancel()
			s.conn.Close()
			if err != nil {
				log.Printf("session %s: %v", id, err)
			} else {
				log.Printf("session %s: %s", id, st)
			}
			s.mu.Lock()
			s.stopped = ""
			s.mu.Unlock()
			h.mu.Lock()
			s.handoff = false
			if !s.kicked || s.deleting {
				s.running, s.cancel, s.kicked, s.base = false, nil, false, nil
				h.mu.Unlock()
				h.touch(id)
				s.mu.Lock()
				close(s.changed) // a long poll that waits for the agent to stop ends
				s.changed = make(chan struct{})
				s.mu.Unlock()
				if st == statefile.StatusClosed || st == statefile.StatusFailed {
					h.copyLogs(ctx, s)
					if a, ok := h.Holder(id); ok && h.Stopped != nil {
						h.Stopped(a, st)
					}
				}
				close(done)
				return
			}
			s.kicked = false
			rctx, cancel = context.WithCancel(ctx)
			s.cancel = cancel
			h.mu.Unlock()
		}
	}()
}

// Retry steps a failed session from its tip: after a stop it continues, after
// exhausted provider retries it tries again, past the limit it gets the same
// error again. Nothing is cleared.
func (h *Harness) Retry(ctx context.Context, id string) {
	s := h.session(id)
	s.mu.Lock()
	s.retry = true
	s.mu.Unlock()
	h.Kick(ctx, id)
}

func (s *session) takeRetry() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.retry
	s.retry = false
	return r
}

func (s *session) stoppedBy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// Stop ends everything the session is doing. A running step is cut now: the
// provider stream is cut, every call in flight is answered "stopped, effect
// unknown", a call of a recorded step not yet started is answered "not run",
// and the last record is an error naming via; a session not stepping gets a
// system record from stop instead. Either way every environment and job the
// session has on its connected workers is killed.
func (h *Harness) Stop(ctx context.Context, id, via string) error {
	s := h.session(id)
	h.mu.Lock()
	running := s.running
	if running {
		s.mu.Lock()
		s.stopped = via
		s.mu.Unlock()
		s.cancel()
	}
	h.mu.Unlock()
	chain, err := h.Sessions.Load(id)
	if err != nil {
		return err
	}
	if !running {
		if err := h.note(s, id, system("stop", fmt.Sprintf(idleStop, via))); err != nil {
			return err
		}
	}
	h.killAll(ctx, id, chain)
	return nil
}

// note appends recs whether or not a step holds the file, as a post does.
func (h *Harness) note(s *session, id string, recs ...statefile.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.f
	if f == nil {
		var err error
		if f, err = h.Sessions.Open(id); err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
	}
	for _, r := range recs {
		if _, err := h.write(s, f, r); err != nil {
			return err
		}
	}
	return nil
}

// killAll ends the session's environments on every connected worker any of
// its configs lists, so a worker taken out of the session loses what the
// session started there too.
func (h *Harness) killAll(ctx context.Context, id string, chain []statefile.Record) {
	seen := map[string]bool{}
	for _, r := range chain {
		if r.Kind != statefile.Config {
			continue
		}
		var conf statefile.Conf
		if err := json.Unmarshal(r.Body, &conf); err != nil {
			log.Printf("session %s: config record %d: %v", id, r.N, err)
			continue
		}
		for _, w := range conf.Workers {
			if rem, ok := h.Workers.Get(w.Name); ok && !seen[w.Name] {
				seen[w.Name] = true
				kill(ctx, rem, id)
			}
		}
	}
}

// restarted begins the note of a restart.
const restarted = "The harness restarted at "

// restart is the newest restart note after the last step, which no step has
// seen, or "".
func restart(chain []statefile.Record) string {
	for i := len(chain) - 1; i >= 0 && chain[i].Kind != statefile.Step; i-- {
		if r := chain[i]; r.Kind == statefile.System && r.Source == "harness" && strings.HasPrefix(string(r.Body), restarted) {
			return string(r.Body)
		}
	}
	return ""
}

// Resume kicks every session that needs a step, and tells each session of
// its lost jobs. The index of sessions is rebuilt on start from one read
// of every file the restart cache does not prove unchanged: LoadAgents, which
// comes first, loads the cache. A failed session
// waits for a run or a message. A file that does not read is logged and left
// out, not a reason to stay down. Each session it kicks gets a note of the
// restart, and of the update when its last step was by another version,
// unless a note since its last step already says so: a restart loop adds one
// note, not one per start. Its steps wait a while for its workers to dial
// back in.
func (h *Harness) Resume(ctx context.Context) error {
	now := time.Now()
	h.rejoined = now.Add(rejoin)
	h.cmu.Lock()
	ids, err := h.refresh(h.entries)
	entries := h.entries
	h.cmu.Unlock()
	if err != nil {
		return err
	}
	h.lockIndex()
	for id, e := range entries {
		h.index[id] = e.Info
	}
	h.imu.Unlock()
	for _, id := range ids {
		e, ok := entries[id]
		if !ok || e.Info.Status != statefile.StatusOpen && e.Info.Status != statefile.StatusInterrupted {
			continue
		}
		update := ""
		if e.Harness != "" && e.Harness != version.V {
			update = fmt.Sprintf(" for the update %s -> %s", e.Harness, version.V)
		}
		tail := update + ". Steps and calls in flight were cut."
		if !strings.HasSuffix(e.Restart, tail) {
			if err := h.note(h.session(id), id, system("harness", restarted+now.UTC().Format(time.RFC3339)+tail)); err != nil {
				log.Printf("session %s: %v", id, err)
			}
		}
		h.Kick(ctx, id)
	}
	go func() {
		for _, id := range ids {
			for _, r := range entries[id].Jobs {
				n := system("job", fmt.Sprintf("[%s: the server restarted, so it lost contact. It may or may not still be running: check the pid and the log, whose last line is [exit N] once it ended]", r.Body))
				n.IdempotencyKey = r.For
				if err := h.note(h.session(id), id, n); err != nil {
					log.Printf("session %s: job %s: %v", id, r.For, err)
				}
			}
		}
		t := time.NewTicker(cacheEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.SaveCache()
			}
		}
	}()
	return nil
}

// lost is the results of the jobs a harness before this one started and
// never heard the end of: their calls ended with that harness, so no message
// will come. Resume gives each a system record from job, keyed by its call's
// id, which opens nothing: a restart must not wake every session that once
// started a server.
func lost(chain []statefile.Record) []statefile.Record {
	background, told := map[string]bool{}, map[string]bool{}
	for _, r := range chain {
		var c provider.Call
		var a args
		switch {
		case r.Kind == statefile.Message && r.Via == "job" || r.Kind == statefile.System && r.Source == "job":
			told[r.IdempotencyKey] = true
		case r.Kind == statefile.Call && json.Unmarshal(r.Body, &c) == nil && c.Name == "run" && json.Unmarshal(c.Arguments, &a) == nil:
			background[r.ID] = a.Background
		case r.Kind == statefile.Error && r.Via != "" || r.Kind == statefile.System && r.Source == "stop":
			clear(background) // a stop killed every job before it
		}
	}
	var jobs []statefile.Record
	for _, r := range chain {
		if r.Kind == statefile.Result && background[r.For] && !told[r.For] && strings.HasPrefix(string(r.Body), "started job ") {
			jobs = append(jobs, r)
		}
	}
	return jobs
}

// status is the file's word, or stepping while a runner holds the session.
func (h *Harness) status(id string, chain []statefile.Record) statefile.Status {
	s := h.session(id)
	h.mu.Lock()
	running := s.running
	h.mu.Unlock()
	if running {
		return statefile.StatusStepping
	}
	return statefile.Derive(chain)
}

// handing is whether a run of the session is handing its task to the
// agent's next session.
func (h *Harness) handing(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.s[id]
	return ok && s.handoff
}

// Changed is a channel closed at the session's next append, or when its
// runner ends.
func (h *Harness) Changed(id string) <-chan struct{} {
	s := h.session(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}
