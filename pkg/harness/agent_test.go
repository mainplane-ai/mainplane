package harness

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"

	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
	"github.com/mainplane-ai/mainplane/pkg/version"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// turn is what the test's model answers a step with: a run of code on w1 or
// on, or with no code the text "ok" and the turn's end. input is the prompt's
// size as the step reports it, ttl how long its prompt cache lasts.
type turn struct {
	code, on   string
	input, ttl int
}

// rig is a harness whose model is the test's and whose one worker, w1,
// keeps its files under dir.
type rig struct {
	t   *testing.T
	h   *Harness
	dir string

	mu      sync.Mutex
	steps   int
	step    func(body string) turn // the model, given the request
	events  []string               // what w1 was asked, in order
	stopped []string               // each call of h.Stopped
	started chan struct{}          // a run of "wait" began
	release chan struct{}          // closed to let it end
	writes  sync.WaitGroup         // w1's read loop, and the files it is writing under dir
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, dir: t.TempDir(), started: make(chan struct{}, 1), release: make(chan struct{})}
	r.step = func(string) turn { return turn{input: 10} }
	p := provider.Anthropic("", "k")
	p.Run = func(ctx context.Context, body []byte, cache *provider.Cache, emit func(statefile.Record), live provider.Live) (statefile.Header, error) {
		if err := ctx.Err(); err != nil {
			return statefile.Header{}, err
		}
		r.mu.Lock()
		r.steps++
		step := r.step
		r.mu.Unlock()
		tn := step(string(body))
		*cache = provider.Cache{TTL: tn.ttl}
		hdr := statefile.Header{Stop: "end_turn", Usage: &statefile.Usage{Input: tn.input}}
		if tn.code == "" {
			emit(statefile.Record{Header: statefile.Header{Kind: statefile.Text, Type: "text/plain"}, Body: []byte("ok")})
			return hdr, nil
		}
		hdr.Stop = "tool_use"
		emit(statefile.Record{Header: statefile.Header{Kind: statefile.Call, Type: "application/json"}, Body: fmt.Appendf(nil, `{"name":"run","arguments":{"worker":%q,"interpreter":"bash","code":%q}}`, cmp.Or(tn.on, "w1"), tn.code)})
		return hdr, nil
	}
	r.h = &Harness{
		Sessions:  statefile.Sessions{Dir: filepath.Join(r.dir, "sessions")},
		Providers: map[string][]Account{"fake": {{ID: "0000000a", Provider: p}}},
		Workers:   NewPool(func(string) worker.Desired { return worker.Desired{} }, func(string) string { return "" }),
		Prompt:    func() ([]string, error) { return nil, nil },
		Agents:    filepath.Join(r.dir, "agents"),
		Skill:     func(app string) (string, bool) { return "what " + app + " does", app != "nope" },
		Stopped: func(a api.Agent, st statefile.Status) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.stopped = append(r.stopped, a.Live()+" "+string(st))
		},
	}
	if err := os.MkdirAll(r.h.Sessions.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.h.LoadAgents(); err != nil {
		t.Fatal(err)
	}
	near, far := net.Pipe()
	// A log copy can outlive its test. The folder goes only once w1 reads
	// no more frames and has made the writes it took: Windows removes no
	// folder a file is still landing in.
	t.Cleanup(func() {
		_ = near.Close()
		r.writes.Wait()
	})
	r.writes.Go(func() { r.serve(far) })
	rem, err := Connect(near, func() (string, error) { return "w1", nil })
	if err != nil {
		t.Fatal(err)
	}
	r.h.Workers.Add(rem)
	return r
}

// serve is w1: a worker that writes the files it is sent under dir, and
// answers a run with "ran". A run of "wait" says it began and waits for
// release.
func (r *rig) serve(conn net.Conn) {
	var wmu sync.Mutex
	send := func(f worker.Frame) {
		wmu.Lock()
		defer wmu.Unlock()
		_ = worker.Encode(conn, f)
	}
	send(worker.Frame{Header: worker.Header{Kind: worker.Hello, OS: "linux", Interps: []string{"bash"}, Scratch: "/scratch", Version: version.V}})
	br := bufio.NewReader(conn)
	for {
		f, err := worker.Decode(br)
		if err != nil {
			return
		}
		if f.Kind == worker.Write {
			r.writes.Add(1)
		}
		go func() {
			if f.Kind == worker.Write {
				defer r.writes.Done()
			}
			reply := worker.Frame{Header: worker.Header{ID: f.ID, Kind: worker.Done}}
			event := f.Kind + " " + f.Session + f.Path
			switch f.Kind {
			case worker.Run:
				if string(f.Body) == "wait" {
					r.started <- struct{}{}
					<-r.release
				}
				send(worker.Frame{Header: worker.Header{ID: f.ID, Kind: worker.Output}, Body: []byte("ran\n")})
				reply.Kind = worker.Result
			case worker.Write:
				path := filepath.Join(r.dir, f.Path)
				_ = os.MkdirAll(filepath.Dir(path), 0o755)
				_ = os.WriteFile(path, f.Body, 0o644)
			case worker.Read:
				reply.Kind, reply.Body = worker.Error, []byte("no such file")
			case worker.Drives:
				return
			}
			r.mu.Lock()
			r.events = append(r.events, event)
			r.mu.Unlock()
			send(reply)
		}()
	}
}

func (r *rig) conf(limit, cold int, workers ...string) *api.AgentConfig {
	c := &api.AgentConfig{Conf: statefile.Conf{Model: "fake/m1", ContextLimit: limit, Workers: []statefile.Worker{}}, ColdLimit: cold}
	for _, w := range workers {
		c.Workers = append(c.Workers, statefile.Worker{Name: w})
	}
	return c
}

func (r *rig) create(c api.AgentCreate, via string) api.Agent {
	r.t.Helper()
	a, err := r.h.CreateAgent(context.Background(), c, via)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

// post is a message to the agent, and the session it landed on once that
// session's run has ended.
func (r *rig) post(id, text string) string {
	r.t.Helper()
	s, _, err := r.h.PostAgent(context.Background(), id, "test", "", []Part{{Type: "text/plain", Body: []byte(text)}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.settled(id)
	return s
}

// settled waits for the agent's live session to end its run closed.
func (r *rig) settled(id string) {
	r.t.Helper()
	r.until(func() bool {
		i, err := r.h.AgentInfo(id)
		return err == nil && i.Status == statefile.StatusClosed
	})
}

func (r *rig) until(ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatal("timed out waiting")
		}
	}
}

func (r *rig) chain(session string) []statefile.Record {
	r.t.Helper()
	chain, err := r.h.Sessions.Load(session)
	if err != nil {
		r.t.Fatal(err)
	}
	return chain
}

// bodies is the body of each record of the kind, and for a system record of
// the source, in the session.
func (r *rig) bodies(session string, kind statefile.Kind, source string) []string {
	var out []string
	for _, rec := range r.chain(session) {
		if rec.Kind == kind && rec.Source == source {
			out = append(out, string(rec.Body))
		}
	}
	return out
}

func (r *rig) sessions(id string) []string {
	r.t.Helper()
	a, err := r.h.Agent(id)
	if err != nil {
		r.t.Fatal(err)
	}
	return a.Sessions
}

// create-1trip, create-2trip and via-start.
func TestCreateAgent(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Name: "one", Config: r.conf(1000, 0), Apps: []string{"schedule", "message", "message"}}, "web")
	var onDisk api.Agent
	b, err := os.ReadFile(filepath.Join(r.h.Agents, a.ID+".json"))
	if err != nil || json.Unmarshal(b, &onDisk) != nil {
		t.Fatalf("agent file: %v", err)
	}
	if len(onDisk.Sessions) != 1 || onDisk.Via != "web" || !slices.Equal(onDisk.Apps, []string{"message", "schedule"}) {
		t.Fatalf("agent file: %s", b)
	}
	info, err := r.h.AgentInfo(a.ID)
	if err != nil || info.Status != statefile.StatusClosed || info.CurrentSession != onDisk.Sessions[0] || r.steps != 0 {
		t.Fatalf("info: %+v %v, %d model calls", info, err, r.steps)
	}
	chain := r.chain(a.Sessions[0])
	if chain[0].Kind != statefile.Start || chain[0].Via != "agent:"+a.ID {
		t.Fatalf("record 1: %+v", chain[0].Header)
	}
	if notes := r.bodies(a.Sessions[0], statefile.System, "apps"); len(notes) != 1 || !strings.Contains(notes[0], "message: what message does\nschedule: what schedule does\n") || !strings.Contains(notes[0], a.ID) {
		t.Fatalf("apps note: %q", notes)
	}
	if _, err := r.h.CreateAgent(context.Background(), api.AgentCreate{Config: r.conf(1000, 0), Apps: []string{"nope"}}, "web"); err == nil {
		t.Fatal("an agent was made with an app the harness does not have")
	}
	if _, err := r.h.CreateAgent(context.Background(), api.AgentCreate{}, "web"); err == nil {
		t.Fatal("an agent was made with no config and no session")
	}

	// a plain session, then an agent that adopts it
	s1, err := r.h.Create(context.Background(), api.Create{Model: "fake/m1", ContextLimit: 777, Workers: []statefile.Worker{{Name: "w1"}}}, "tui")
	if err != nil {
		t.Fatal(err)
	}
	chain = r.chain(s1)
	if chain[0].Via != "tui" {
		t.Fatalf("record 1: %+v", chain[0].Header)
	}
	built, _ := statefile.Build(chain)
	if slices.ContainsFunc(built, func(rec statefile.Record) bool { return rec.Kind == statefile.Start }) {
		t.Fatal("Build sends the start record to the model")
	}
	if _, ok := r.h.Holder(s1); ok {
		t.Fatal("a plain session has an agent")
	}
	two := r.create(api.AgentCreate{Session: s1, Apps: []string{"message"}}, "desktop")
	if !slices.Equal(two.Sessions, []string{s1}) || two.Config.Model != "fake/m1" || two.Config.ContextLimit != 777 || len(two.Config.Workers) != 1 || two.Config.Tools != "default" {
		t.Fatalf("adopted: %+v", two)
	}
	if notes := r.bodies(s1, statefile.System, "apps"); len(notes) != 1 || !strings.Contains(notes[0], two.ID) {
		t.Fatalf("apps note: %q", notes)
	}
	if h, ok := r.h.Holder(s1); !ok || h.ID != two.ID {
		t.Fatalf("holder: %+v", h)
	}
	if _, err := r.h.CreateAgent(context.Background(), api.AgentCreate{Session: s1}, "desktop"); err == nil || !strings.Contains(err.Error(), two.ID) {
		t.Fatalf("a second agent took the session: %v", err)
	}
	if r.steps != 0 {
		t.Fatalf("%d model calls", r.steps)
	}

	// memory is the files: a harness that starts over has the same agents
	r.h.agents, r.h.live = nil, nil
	if err := r.h.LoadAgents(); err != nil {
		t.Fatal(err)
	}
	if h, ok := r.h.Holder(s1); !ok || h.ID != two.ID || len(r.h.ListAgents(func(api.Agent) bool { return true })) != 2 {
		t.Fatalf("after a reload: %+v", h)
	}

	// one that adopts with a config of its own limit gives the session that limit
	s2, err := r.h.Create(context.Background(), api.Create{Model: "fake/m1", ContextLimit: 777, Workers: []statefile.Worker{{Name: "w1"}}}, "tui")
	if err != nil {
		t.Fatal(err)
	}
	r.create(api.AgentCreate{Session: s2, Config: r.conf(999, 0, "w1")}, "desktop")
	if conf, _ := config(r.chain(s2)); conf.ContextLimit != 999 {
		t.Fatalf("an adopted session kept limit %d", conf.ContextLimit)
	}
}

// Every session of an agent starts with its instructions: the one it is made
// with, one it adopts, and each one after a rollover. A change is told to the
// live session without a step, unless the agent made it, and makes no session.
func TestInstructions(t *testing.T) {
	r := newRig(t)
	told := func(session string) []string { return r.bodies(session, statefile.System, "instructions") }
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0), Instructions: "You review PRs."}, "web")
	s1 := a.Sessions[0]
	if got := told(s1); !slices.Equal(got, []string{instructionsHead + "You review PRs."}) {
		t.Fatalf("instructions of s1: %q", got)
	}
	built, _ := statefile.Build(r.chain(s1))
	if system, _ := provider.Split(built); !strings.Contains(string(system[len(system)-1].Body), "You review PRs.") {
		t.Fatal("the instructions are not in the system prompt")
	}
	plain := r.create(api.AgentCreate{Config: r.conf(1000, 0)}, "web")
	if got := told(plain.Sessions[0]); len(got) != 0 {
		t.Fatalf("an agent with no instructions was told %q", got)
	}
	big := strings.Repeat("x", MaxInstructions+1)
	if _, err := r.h.CreateAgent(context.Background(), api.AgentCreate{Config: r.conf(1000, 0), Instructions: big}, "web"); err == nil {
		t.Fatal("an agent was made with instructions over the limit")
	}
	s, err := r.h.Create(context.Background(), api.Create{Model: "fake/m1", ContextLimit: 777}, "tui")
	if err != nil {
		t.Fatal(err)
	}
	r.create(api.AgentCreate{Session: s, Instructions: "adopted"}, "tui")
	if got := told(s); !slices.Equal(got, []string{instructionsHead + "adopted"}) {
		t.Fatalf("instructions of an adopted session: %q", got)
	}

	set := func(via, text string) {
		t.Helper()
		if err := r.h.SetAgentInstructions(a.ID, via, text); err != nil {
			t.Fatal(err)
		}
	}
	set("web", "You review PRs of repo X.")
	set("agent:"+a.ID, "I review PRs of repo X and Y.")
	chain := r.chain(s1)
	if got := told(s1); len(got) != 2 || got[1] != instructionsHead+"You review PRs of repo X." || chain[len(chain)-1].Via != "web" || r.steps != 0 {
		t.Fatalf("instructions of s1 after the changes: %q, %d model calls", got, r.steps)
	}
	if err := r.h.SetAgentInstructions(a.ID, "web", big); err == nil {
		t.Fatal("instructions over the limit were taken")
	}
	if err := r.h.SetAgentInstructions(a.ID, "web", "\xff"); err == nil {
		t.Fatal("instructions that are not UTF-8 were taken")
	}
	if got := r.sessions(a.ID); len(got) != 1 {
		t.Fatalf("a change of instructions made a session: %v", got)
	}

	// a rollover: the next session starts with what the agent holds now
	c := r.conf(1000, 0)
	c.Model = "fake/m2"
	if err := r.h.SetAgentConfig(a.ID, "web", *c); err != nil {
		t.Fatal(err)
	}
	s2 := r.post(a.ID, "go")
	if got := told(s2); s2 == s1 || !slices.Equal(got, []string{instructionsHead + "I review PRs of repo X and Y."}) {
		t.Fatalf("instructions of s2: %q", got)
	}
	set("web", "")
	if got := told(s2); len(got) != 2 || got[1] != instructionsHead+"none" {
		t.Fatalf("instructions of s2 once removed: %q", got)
	}
	c.Model = "fake/m1"
	if err := r.h.SetAgentConfig(a.ID, "web", *c); err != nil {
		t.Fatal(err)
	}
	if s3 := r.post(a.ID, "go on"); s3 == s2 || len(told(s3)) != 0 {
		t.Fatalf("s3 %s was told instructions the agent no longer has: %q", s3, told(s3))
	}
}

// lazy-config, warm-fastpath and warm-vs-cold: what an idle agent's next
// post lands on.
func TestWarmFastPath(t *testing.T) {
	r := newRig(t)
	r.step = func(string) turn { return turn{input: 140_000, ttl: 300} }
	a := r.create(api.AgentCreate{Config: r.conf(250_000, 100_000, "w1"), Apps: []string{"message"}}, "web")
	s1 := a.Sessions[0]
	if got := r.post(a.ID, "one"); got != s1 {
		t.Fatalf("first post landed on %s", got)
	}

	// warm-fastpath: workers and apps change the live session in place
	c := r.conf(250_000, 100_000, "w1", "w2")
	if err := r.h.SetAgentConfig(a.ID, "web", *c); err != nil {
		t.Fatal(err)
	}
	if err := r.h.SetAgentApps(a.ID, "web", []string{"message", "schedule"}); err != nil {
		t.Fatal(err)
	}
	conf, _ := config(r.chain(s1))
	if len(conf.Workers) != 2 || conf.Workers[1].Name != "w2" {
		t.Fatalf("workers of the live session: %+v", conf.Workers)
	}
	if notes := r.bodies(s1, statefile.System, "apps"); len(notes) != 2 || !strings.Contains(notes[1], "schedule: ") {
		t.Fatalf("apps notes: %q", notes)
	}
	if err := r.h.SetAgentApps(a.ID, "web", []string{"nope"}); err == nil {
		t.Fatal("an agent took an app the harness does not have")
	}

	// a new context limit too: the model is told it, the start line keeps the first
	var body string
	r.step = func(b string) turn { body = b; return turn{input: 140_000, ttl: 300} }
	if err := r.h.SetAgentConfig(a.ID, "web", *r.conf(400_000, 100_000, "w1", "w2")); err != nil {
		t.Fatal(err)
	}
	if got := r.post(a.ID, "two"); got != s1 || !strings.Contains(body, "Context limit 250000.") || !strings.Contains(body, "Context limit changed to 400000.") {
		t.Fatalf("after a raise the post landed on %s: %s", got, body)
	}
	if got := r.post(a.ID, "three"); got != s1 || len(r.bodies(s1, statefile.System, "limit")) != 1 {
		t.Fatalf("a limit the model was told was told again: %q", r.bodies(s1, statefile.System, "limit"))
	}
	// under what is used, the next post goes on in a new session
	if err := r.h.SetAgentConfig(a.ID, "web", *r.conf(130_000, 100_000, "w1", "w2")); err != nil {
		t.Fatal(err)
	}
	if got := r.post(a.ID, "four"); got == s1 {
		t.Fatalf("a limit under the context used kept the session %s", got)
	}
}

func TestIdleRollover(t *testing.T) {
	r := newRig(t)
	ttl := 300
	r.step = func(string) turn { return turn{input: 140_000, ttl: ttl} }
	a := r.create(api.AgentCreate{Config: r.conf(250_000, 100_000, "w1"), Apps: []string{"message"}}, "web")
	s1 := a.Sessions[0]
	if got := r.post(a.ID, "one"); got != s1 {
		t.Fatalf("first post landed on %s", got)
	}

	// warm-vs-cold: 140k of 250k, cold limit 100k. Warm, the post stays.
	ttl = 1
	if got := r.post(a.ID, "two"); got != s1 || len(r.sessions(a.ID)) != 1 {
		t.Fatalf("a post on a warm cache landed on %s: %v", got, r.sessions(a.ID))
	}
	// Cold, it goes to a new session, which is told of the old one.
	time.Sleep(1100 * time.Millisecond)
	s2 := r.post(a.ID, "three")
	if got := r.sessions(a.ID); s2 == s1 || !slices.Equal(got, []string{s1, s2}) {
		t.Fatalf("a post on a cold cache landed on %s: %v", s2, got)
	}
	if got := r.bodies(s1, statefile.System, "continue"); !slices.Equal(got, []string{s2}) {
		t.Fatalf("continue of s1: %q", got)
	}
	if statefile.Derive(r.chain(s1)) != statefile.StatusClosed {
		t.Fatal("the session left behind is not closed")
	}
	if got := r.bodies(s2, statefile.System, "continue"); len(got) != 1 || !strings.Contains(got[0], "/logs/"+s1+".log") || !strings.Contains(got[0], "cold limit") {
		t.Fatalf("continue of s2: %q", got)
	}
	if got := r.bodies(s2, statefile.System, "apps"); len(got) != 1 || !strings.Contains(got[0], "message: ") {
		t.Fatalf("apps of s2: %q", got)
	}
	if got := r.bodies(s2, statefile.Message, ""); !slices.Equal(got, []string{"three"}) {
		t.Fatalf("messages of s2: %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(r.dir, "scratch", "logs", s1+".log")); err != nil || !strings.Contains(string(b), "two") {
		t.Fatalf("log of s1 on the worker: %v", err)
	}
	if conf, _ := config(r.chain(s2)); len(conf.Workers) != 1 || r.chain(s2)[0].Via != "agent:"+a.ID {
		t.Fatalf("s2: %+v", conf)
	}

	// lazy-config: an edit makes no session; the next post does
	ttl = 300
	c := r.conf(250_000, 100_000, "w1")
	c.Model = "fake/m2"
	for range 3 {
		if err := r.h.SetAgentConfig(a.ID, "web", *c); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.sessions(a.ID); len(got) != 2 {
		t.Fatalf("an edit made a session: %v", got)
	}
	s3 := r.post(a.ID, "four")
	if conf, _ := config(r.chain(s3)); s3 == s2 || conf.Model != "fake/m2" || len(r.sessions(a.ID)) != 3 {
		t.Fatalf("after a model change the post landed on %s: %+v", s3, conf)
	}
	if got := r.bodies(s3, statefile.System, "continue"); len(got) != 1 || !strings.Contains(got[0], "config changed") || !strings.Contains(got[0], s1+", "+s2) {
		t.Fatalf("continue of s3: %q", got)
	}
}

// At context_limit a post rolls over even on a warm cache, and a post the
// live session already holds never moves.
func TestLimitRollover(t *testing.T) {
	r := newRig(t)
	r.step = func(string) turn { return turn{input: 140_000, ttl: 300} }
	a := r.create(api.AgentCreate{Config: r.conf(140_000, 100_000, "w1")}, "web")
	s1 := a.Sessions[0]
	if got := r.post(a.ID, "one"); got != s1 {
		t.Fatalf("first post landed on %s", got)
	}
	if s2 := r.post(a.ID, "two"); s2 == s1 || len(r.sessions(a.ID)) != 2 {
		t.Fatalf("at the limit the post landed on %s", s2)
	}
	// a post the live session already holds never moves
	n := len(r.sessions(a.ID))
	for range 2 {
		if _, _, err := r.h.PostAgent(context.Background(), a.ID, "test", "key-1", []Part{{Type: "text/plain", Body: []byte("six")}}); err != nil {
			t.Fatal(err)
		}
		r.settled(a.ID)
	}
	if got := r.sessions(a.ID); len(got) != n+1 || len(r.bodies(got[n], statefile.Message, "")) != 1 {
		t.Fatalf("a repeated post: %v", got)
	}
}

// An agent's usage is the sum over its sessions, the earlier ones from the
// index and not from their files; a deleted session's share goes with it.
func TestAgentUsage(t *testing.T) {
	r := newRig(t)
	r.step = func(string) turn { return turn{input: 140_000} }
	a := r.create(api.AgentCreate{Config: r.conf(140_000, 0, "w1")}, "web")
	s1 := r.post(a.ID, "one")
	s2 := r.post(a.ID, "two")
	s3 := r.post(a.ID, "three")
	if s1 == s2 || s2 == s3 {
		t.Fatalf("no rollover: %s %s %s", s1, s2, s3)
	}
	// Windows renames no file that anything still has open, so a move is
	// tried until it holds.
	move := func(from, to string) {
		t.Helper()
		r.until(func() bool { return os.Rename(from, to) == nil })
	}
	usage := func() int {
		t.Helper()
		i, err := r.h.AgentInfo(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		return i.Usage.Input
	}
	if got := usage(); got != 420_000 {
		t.Fatalf("usage over three sessions: %d", got)
	}
	if i, err := r.h.Info(s3); err != nil || i.Usage.Input != 140_000 {
		t.Fatalf("the live session's own usage: %v %v", i.Usage, err)
	}
	// with its file out of the way an earlier session still counts: nothing read it
	move(r.h.Sessions.Path(s1), r.h.Sessions.Path(s1)+".away")
	if got := usage(); got != 420_000 {
		t.Fatalf("usage with an earlier session's file away: %d", got)
	}
	if list := r.h.ListAgents(func(api.Agent) bool { return true }); len(list) != 1 || list[0].Usage.Input != 420_000 {
		t.Fatalf("list: %+v", list)
	}
	move(r.h.Sessions.Path(s1)+".away", r.h.Sessions.Path(s1))
	// a write to an earlier session is read again
	if _, err := r.h.Post(context.Background(), s2, "test", "", []Part{{Type: "text/plain", Body: []byte("more")}}); err != nil {
		t.Fatal(err)
	}
	r.until(func() bool { return usage() == 560_000 })
	r.until(func() bool { i, err := r.h.Info(s2); return err == nil && i.Status == statefile.StatusClosed })
	// a touched session whose file does not read counts as it last read, and
	// is read again once it does
	r.h.touch(s2)
	move(r.h.Sessions.Path(s2), r.h.Sessions.Path(s2)+".away")
	if got := usage(); got != 560_000 {
		t.Fatalf("usage with a touched session's file away: %d", got)
	}
	move(r.h.Sessions.Path(s1), r.h.Sessions.Path(s2))
	if got := usage(); got != 420_000 {
		t.Fatalf("usage with the file back, as another: %d", got)
	}
	move(r.h.Sessions.Path(s2), r.h.Sessions.Path(s1))
	move(r.h.Sessions.Path(s2)+".away", r.h.Sessions.Path(s2))
	r.h.touch(s2)
	if err := r.h.Delete(context.Background(), s1, "test"); err != nil {
		t.Fatal(err)
	}
	if got := usage(); got != 420_000 {
		t.Fatalf("usage after an earlier session was deleted: %d", got)
	}
}

// A change of only the workers reaches a live session that is stepping: the
// step under way keeps its workers, the next one is told of the new ones,
// and no session is made.
func TestWorkersMidStep(t *testing.T) {
	r := newRig(t)
	var second string
	r.step = func(body string) turn {
		if strings.Contains(body, "start") && !strings.Contains(body, "tool_result") {
			return turn{code: "wait", input: 1000}
		}
		second = body
		return turn{input: 1000}
	}
	a := r.create(api.AgentCreate{Config: r.conf(1001, 0, "w1")}, "web")
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started
	if err := r.h.SetAgentConfig(a.ID, "phone", *r.conf(1001, 0, "w1", "away")); err != nil {
		t.Fatal(err)
	}
	close(r.release)
	r.settled(a.ID)
	chain := r.chain(a.Sessions[0])
	conf, _ := config(chain)
	if got := r.sessions(a.ID); len(got) != 1 || len(conf.Workers) != 2 {
		t.Fatalf("sessions %v, workers %v", got, conf.Workers)
	}
	if !strings.Contains(second, "Workers (changed)") || !strings.Contains(second, "worker away") {
		t.Fatalf("the step after the change was not told of the workers: %s", second)
	}
}

// A worker that left the harness is no reason to wait or fail: a step just
// after a restart waits for none of the agent's workers that are gone, the
// model reads that it is gone, and a call to it says so. One only offline is
// still not connected. The configs keep its name.
func TestGoneWorker(t *testing.T) {
	r := newRig(t)
	r.h.Exists = func(name string) bool { return name != "gone" }
	r.h.rejoined = time.Now().Add(time.Hour)
	var mu sync.Mutex
	var bodies []string
	r.step = func(body string) turn {
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, body)
		if len(bodies) == 1 {
			return turn{code: "ls", on: "gone", input: 1000}
		}
		return turn{input: 1000}
	}
	a := r.create(api.AgentCreate{Config: r.conf(100_000, 0, "w1", "gone")}, "web")
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	r.settled(a.ID)
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || !strings.Contains(bodies[0], "worker gone: "+goneWorker) || !strings.Contains(bodies[1], "error: worker gone is "+goneWorker) {
		t.Fatalf("the model was not told the worker is gone: %v", bodies)
	}
	if got := r.h.workers(r.conf(1, 0, "away").Workers); got != "worker away: not connected\n" {
		t.Fatalf("an offline worker: %q", got)
	}
	if conf, _ := config(r.chain(a.Sessions[0])); !slices.Equal(conf.Workers, r.conf(1, 0, "w1", "gone").Workers) {
		t.Fatalf("workers %v", conf.Workers)
	}
}

// A prompt that shrinks across an update is the new harness's own build of
// the context, not a cut: the calls run and the session goes on.
func TestShrinkAcrossUpdate(t *testing.T) {
	r := newRig(t)
	old := version.V
	t.Cleanup(func() { version.V = old })
	version.V = "v-old"
	r.step = func(body string) turn {
		if !strings.Contains(body, "tool_result") {
			return turn{code: "wait", input: 1000}
		}
		return turn{input: 900}
	}
	a := r.create(api.AgentCreate{Config: r.conf(100000, 0, "w1")}, "web")
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started
	version.V = "v-new"
	close(r.release)
	r.settled(a.ID)
}

// A shutdown mid-call cuts the call and leaves the session open, not failed,
// so the next harness steps it again.
func TestShutdownMidCall(t *testing.T) {
	r := newRig(t)
	r.step = func(string) turn { return turn{code: "wait", input: 10} }
	id, err := r.h.Create(context.Background(), api.Create{Model: "fake/m1", ContextLimit: 1000, Workers: []statefile.Worker{{Name: "w1"}}}, "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := r.h.Post(ctx, id, "test", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started
	cancel()
	close(r.release)
	r.until(func() bool {
		i, err := r.h.Info(id)
		return err == nil && i.Status != statefile.StatusStepping
	})
	if st := statefile.Derive(r.chain(id)); st != statefile.StatusOpen || !slices.Contains(r.bodies(id, statefile.Result, ""), "stopped, effect unknown") {
		t.Fatalf("status %s, results %q after a shutdown", st, r.bodies(id, statefile.Result, ""))
	}
}

// A session that needs a step when the harness starts is told of the restart
// and the update, and steps once its workers are back.
func TestResumeAfterUpdate(t *testing.T) {
	r := newRig(t)
	old := version.V
	t.Cleanup(func() { version.V = old })
	version.V = "v-old"
	a := r.create(api.AgentCreate{Config: r.conf(100000, 0, "w1", "late")}, "web")
	s := r.post(a.ID, "hi")
	version.V = "v-new"
	var body string
	r.step = func(b string) turn {
		body = b
		return turn{input: 10}
	}
	if err := r.h.note(r.h.session(s), s, statefile.Record{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain", Via: "test"}, Body: []byte("again")}); err != nil {
		t.Fatal(err)
	}
	if err := r.h.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	r.mu.Lock()
	steps := r.steps
	r.mu.Unlock()
	if steps != 1 {
		t.Fatalf("stepped %d times before worker late was back", steps)
	}
	near, far := net.Pipe()
	t.Cleanup(func() { _ = near.Close() })
	r.writes.Go(func() { r.serve(far) })
	rem, err := Connect(near, func() (string, error) { return "late", nil })
	if err != nil {
		t.Fatal(err)
	}
	r.h.Workers.Add(rem)
	r.settled(a.ID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.steps != 2 || !strings.Contains(body, "for the update v-old -> v-new") || !strings.Contains(body, "worker late: linux") {
		t.Fatalf("steps %d, body %s", r.steps, body)
	}
}

// A restart loop gives a session that needs a step one note, even with a
// message after it, and a restart after a step that saw it one more.
func TestResumeLoop(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Config: r.conf(100000, 0, "w1")}, "web")
	s := r.post(a.ID, "hi")
	in, hold := make(chan struct{}), make(chan struct{})
	r.mu.Lock()
	r.step = func(string) turn {
		in <- struct{}{}
		<-hold
		return turn{input: 10}
	}
	r.mu.Unlock()
	if err := r.h.note(r.h.session(s), s, statefile.Record{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain", Via: "test"}, Body: []byte("again")}); err != nil {
		t.Fatal(err)
	}
	notes := func() (n int) {
		for _, b := range r.bodies(s, statefile.System, "harness") {
			if strings.HasPrefix(b, restarted) {
				n++
			}
		}
		return n
	}
	resume := func() {
		if err := r.h.Resume(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	resume()
	<-in // the step holds in the provider: it wrote nothing, as if the harness died there
	resume()
	if err := r.h.note(r.h.session(s), s, statefile.Record{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain", Via: "test"}, Body: []byte("meanwhile")}); err != nil {
		t.Fatal(err)
	}
	resume()
	if n := notes(); n != 1 {
		t.Fatalf("%d restart notes after a restart loop", n)
	}
	r.mu.Lock()
	r.step = func(string) turn { return turn{input: 10} }
	r.mu.Unlock()
	close(hold)
	r.settled(a.ID)
	if err := r.h.note(r.h.session(s), s, statefile.Record{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain", Via: "test"}, Body: []byte("more")}); err != nil {
		t.Fatal(err)
	}
	resume()
	r.settled(a.ID)
	if n := notes(); n != 2 {
		t.Fatalf("%d restart notes after a step and a restart", n)
	}
}

// An agent is stepping all through a handoff: the next session is live
// before it is kicked, while the one before is still in the step that hands
// the task off.
func TestHandoffStepping(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0, "w1")}, "web")
	next, seen := make(chan struct{}), make(chan struct{})
	r.step = func(body string) turn {
		if strings.Contains(body, "hit its limit mid-task") {
			close(next)
			<-seen // the next session's run does not end under the read below
			return turn{input: 100}
		}
		return turn{code: "wait", input: 1500}
	}
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started
	close(r.release)
	for end, stepped := time.Now().Add(10*time.Second), false; !stepped && !t.Failed(); {
		select {
		case <-next:
			stepped = true
		default:
		}
		if i, err := r.h.AgentInfo(a.ID); err != nil || i.Status != statefile.StatusStepping || time.Now().After(end) {
			t.Errorf("mid-handoff: status %s on session %s: %v", i.Status, i.CurrentSession, err)
		}
	}
	close(seen)
	r.settled(a.ID)
	// a later run of the session before, as from a post to it, is not the agent's
	s1 := r.h.session(a.Sessions[0])
	r.until(func() bool { return !r.h.Working(a) })
	r.h.mu.Lock()
	s1.running = true
	r.h.mu.Unlock()
	if i, err := r.h.AgentInfo(a.ID); err != nil || i.Status != statefile.StatusClosed {
		t.Errorf("the session before runs alone: the agent's status %s: %v", i.Status, err)
	}
	r.h.mu.Lock()
	s1.running = false
	r.h.mu.Unlock()
}

// midrun-limit: a session that passes its limit between tool calls hands
// the task to the next one, whose first step finds the log on the worker.
func TestMidRunRollover(t *testing.T) {
	r := newRig(t)
	var atS2 string // the log of s1 on the worker when s2 first stepped
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0, "w1", "away")}, "web")
	s1 := a.Sessions[0]
	log := filepath.Join(r.dir, "scratch", "logs", s1+".log")
	r.step = func(body string) turn {
		if strings.Contains(body, "hit its limit mid-task") {
			b, _ := os.ReadFile(log)
			atS2 = string(b)
			return turn{input: 100}
		}
		return turn{code: "wait", input: 1500}
	}
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started // the tool call is running: a post now is one no step has seen
	if s, _, err := r.h.PostAgent(context.Background(), a.ID, "phone", "", []Part{{Type: "text/plain", Body: []byte("also this")}}); err != nil || s != s1 {
		t.Fatalf("a post mid-step landed on %s: %v", s, err)
	}
	close(r.release)
	r.until(func() bool { return len(r.sessions(a.ID)) == 2 })
	r.settled(a.ID)
	s2 := r.sessions(a.ID)[1]

	chain := r.chain(s1)
	tip := chain[len(chain)-3:]
	if tip[0].Kind != statefile.Result || tip[1].Kind != statefile.System || tip[1].Source != "continue" || string(tip[1].Body) != s2 || tip[2].Kind != statefile.Error || !strings.Contains(string(tip[2].Body), "context 1500 exceeds limit 1000") {
		t.Fatalf("tip of s1: %v", tip)
	}
	if statefile.Derive(chain) != statefile.StatusFailed {
		t.Fatal("s1 would step again after a restart")
	}
	// s2 can close before the run of s1 ends. The workers change adds a record
	// to s1, and the copy that run ends with would rightly write it.
	s := r.h.session(s1)
	r.h.mu.Lock()
	run := s.done
	r.h.mu.Unlock()
	<-run
	if _, err := r.h.SetWorkers(s1, "test", []statefile.Worker{{Name: "w1"}}); err != nil || statefile.Derive(r.chain(s1)) != statefile.StatusFailed {
		t.Fatalf("a workers change opened failed s1: %v", err)
	}
	if !strings.Contains(atS2, `"source":"continue"`) || !strings.Contains(atS2, "exceeds limit") || !strings.Contains(atS2, "also this") {
		t.Fatalf("the log of s1 was not whole on the worker when s2 stepped: %d bytes", len(atS2))
	}
	msgs := r.chain(s2)
	msgs = slices.DeleteFunc(msgs, func(rec statefile.Record) bool { return rec.Kind != statefile.Message })
	if len(msgs) != 2 || string(msgs[0].Body) != "also this" || msgs[0].Via != "phone" || msgs[1].Via != "rollover" || !strings.Contains(string(msgs[1].Body), "/logs/"+s1+".log") {
		t.Fatalf("messages of s2: %v", msgs)
	}
	if got := r.bodies(s2, statefile.System, "continue"); len(got) != 1 || !strings.Contains(got[0], s1) {
		t.Fatalf("continue of s2: %q", got)
	}
	if _, ok := r.h.Holder(s1); ok {
		t.Fatal("s1 still holds the agent's key")
	}
	r.until(func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.stopped) > 0 })
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Equal(r.stopped, []string{s2 + " closed"}) {
		t.Fatalf("stops told: %v", r.stopped)
	}
	kill, write := slices.Index(r.events, "kill "+s1), slices.Index(r.events, "write /scratch/logs/"+s1+".log")
	if kill < 0 || write < kill {
		t.Fatalf("worker: %v", r.events)
	}
	// the end of s1's run does not write w1 the log it has, though a worker that is away has none
	if slices.Contains(r.events[write+1:], r.events[write]) {
		t.Fatalf("the log of s1 was written twice: %v", r.events)
	}
	if r.steps != 2 {
		t.Fatalf("%d model calls, want 2", r.steps)
	}
}

// A delete of an agent mid-step returns with its run over: no later step,
// queued kick or not, and no stop told of an agent that is gone.
func TestDeleteAgent(t *testing.T) {
	r := newRig(t)
	t.Cleanup(func() { close(r.release) })
	r.step = func(string) turn { return turn{code: "wait", input: 10} }
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0, "w1")}, "web")
	s1 := a.Sessions[0]
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started
	r.h.Kick(context.Background(), s1) // one more pass is owed when this run ends
	s := r.h.session(s1)
	r.h.mu.Lock()
	run := s.done
	r.h.mu.Unlock()
	if err := r.h.DeleteAgent(context.Background(), a.ID, "web"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-run:
	default:
		t.Fatal("the delete returned while the agent's session was still running")
	}
	time.Sleep(50 * time.Millisecond) // the kick the delete ends with finds a stopped session
	r.mu.Lock()
	steps, stopped := r.steps, slices.Clone(r.stopped)
	r.mu.Unlock()
	if steps != 1 || len(stopped) != 0 {
		t.Fatalf("after the delete: %d model calls, stops told %v", steps, stopped)
	}
	if _, ok := r.h.Holder(s1); ok {
		t.Fatal("a deleted agent's session still holds its key")
	}
	if _, err := r.h.Agent(a.ID); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("the agent after its delete: %v", err)
	}
	if st := statefile.Derive(r.chain(s1)); st == statefile.StatusOpen {
		t.Fatalf("the session of a deleted agent is %s: a restart would step it", st)
	}
}

// A job's end, or any post of no person, on a session its agent has moved on
// from is a note there: it wakes nothing. On the live session it steps.
func TestOldSessionNote(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0)}, "web")
	s1 := r.post(a.ID, "one")
	c := r.conf(1000, 0)
	c.Model = "fake/m2"
	if err := r.h.SetAgentConfig(a.ID, "web", *c); err != nil {
		t.Fatal(err)
	}
	s2 := r.post(a.ID, "two")
	r.mu.Lock()
	steps := r.steps
	r.mu.Unlock()
	for range 2 { // the key holds it to one
		if _, err := r.h.Post(context.Background(), s1, "job", "c1", []Part{{Type: "text/plain", Body: []byte("[job c1 exited 0]")}}); err != nil {
			t.Fatal(err)
		}
	}
	old := r.h.session(s1)
	r.h.mu.Lock()
	stepped := old.running // a kick sets it before it returns
	r.h.mu.Unlock()
	if got := r.bodies(s1, statefile.System, "job"); stepped || !slices.Equal(got, []string{"[job c1 exited 0]"}) || statefile.Derive(r.chain(s1)) != statefile.StatusClosed {
		t.Fatalf("job end on the old session: stepped %v, notes %q", stepped, got)
	}
	if _, err := r.h.Post(context.Background(), s2, "job", "c2", []Part{{Type: "text/plain", Body: []byte("[job c2 exited 0]")}}); err != nil {
		t.Fatal(err)
	}
	r.settled(a.ID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.steps != steps+1 {
		t.Fatalf("job end on the live session: %d model calls, want %d", r.steps, steps+1)
	}
}

// TestSessionVia: a session's Info says who made it, which is how a list of
// sessions tells an agent's from a plain one.
func TestSessionVia(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0)}, "web")
	if info, err := r.h.Info(a.Live()); err != nil || info.Via != AgentVia+a.ID {
		t.Fatalf("an agent's session: via %q %v", info.Via, err)
	}
	id, err := r.h.Create(context.Background(), api.Create{Model: r.conf(1000, 0).Model, ContextLimit: 1000}, "tui")
	if err != nil {
		t.Fatal(err)
	}
	infos, err := r.h.List()
	if err != nil || len(infos) != 2 {
		t.Fatalf("list: %+v %v", infos, err)
	}
	for _, info := range infos {
		if want := map[string]string{id: "tui", a.Live(): AgentVia + a.ID}[info.ID]; info.Via != want {
			t.Fatalf("session %s: via %q, want %q", info.ID, info.Via, want)
		}
	}
	// ?plain=1 leaves the agent's out before the limit, though it is the newest
	time.Sleep(2 * time.Millisecond) // a record's time is in whole milliseconds
	r.post(a.ID, "newer")
	srv := httptest.NewServer(Handler(context.Background(), r.h))
	defer srv.Close()
	for q, want := range map[string]string{"?limit=1": a.Live(), "?limit=1&plain=1": id} {
		resp, err := http.Get(srv.URL + "/sessions" + q)
		if err != nil {
			t.Fatal(err)
		}
		var got []api.Info
		err = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if err != nil || len(got) != 1 || got[0].ID != want {
			t.Fatalf("GET /sessions%s: %+v %v, want %s", q, got, err, want)
		}
	}
}

// A copy of an agent's session is its maker's, so a list of plain sessions
// holds it: record 1 says who made the copy, the rest is the source's.
func TestCopyVia(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0)}, "web")
	r.post(a.ID, "one")
	src := r.chain(a.Live())
	first := slices.IndexFunc(src, func(rec statefile.Record) bool { return rec.Kind == statefile.Message })
	for _, n := range []int{first + 1, len(src) + 1} {
		id, err := r.h.Create(context.Background(), api.Create{From: a.Live(), N: n}, "tui")
		if err != nil {
			t.Fatal(err)
		}
		got := r.chain(id)
		if info, err := r.h.Info(id); err != nil || info.Via != "tui" || got[0].Via != "tui" {
			t.Fatalf("copy to %d: via %q, record 1 %q, %v", n, info.Via, got[0].Via, err)
		}
		got[0].Via = src[0].Via
		if !reflect.DeepEqual(got, src[:n-1]) {
			t.Fatalf("copy to %d: %d records differ from the source's first %d", n, len(got), n-1)
		}
	}
	if via := r.chain(a.Live())[0].Via; via != AgentVia+a.ID {
		t.Fatalf("the source after its copies: via %q", via)
	}
}

// A post's parts can come one post each, and a post over the bound says the bound.
func TestAgentPostParts(t *testing.T) {
	r := newRig(t)
	srv := httptest.NewServer(Handler(context.Background(), r.h))
	defer srv.Close()
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0)}, "web")
	post := func(code int, query, ctype, body string) string {
		t.Helper()
		resp, err := http.Post(srv.URL+"/agents/"+a.ID+"/records?via=web"+query, ctype, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != code {
			t.Fatalf("post%s: %d %s, want %d", query, resp.StatusCode, b, code)
		}
		return string(b)
	}
	// A part that more parts follow waits for them: the session wakes once, at the last.
	post(200, "&more=1", "text/plain", "a photo")
	if info, _ := r.h.AgentInfo(a.ID); info.Status == statefile.StatusStepping || len(r.bodies(a.Live(), statefile.Step, "")) != 0 {
		t.Fatalf("a post that more follow woke the session: %+v", info)
	}
	post(200, "", "text/plain", "the text")
	r.settled(a.ID)
	if n := len(r.bodies(a.Live(), statefile.Step, "")); n != 1 {
		t.Fatalf("steps after the last part: %d, want 1", n)
	}
	var mp strings.Builder
	mw := multipart.NewWriter(&mp)
	pw, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"image/jpeg"}})
	_, _ = pw.Write(make([]byte, MaxPost))
	_ = mw.Close()
	for ctype, body := range map[string]string{"text/plain": strings.Repeat("x", MaxPost+1), mw.FormDataContentType(): mp.String()} {
		if got := post(http.StatusRequestEntityTooLarge, "", ctype, body); !strings.Contains(got, "8 MiB") {
			t.Fatalf("%s over the bound: %s", ctype, got)
		}
	}
}

// The /agents routes.
func TestAgentRoutes(t *testing.T) {
	r := newRig(t)
	srv := httptest.NewServer(Handler(context.Background(), r.h))
	defer srv.Close()
	do := func(code int, method, path, body string) string {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != code {
			t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, b, code)
		}
		return string(b)
	}
	conf, _ := json.Marshal(r.conf(1000, 0))
	var made struct{ ID, Session string }
	if err := json.Unmarshal([]byte(do(200, "POST", "/agents?via=web", `{"name":"boss","apps":["message"],"config":`+string(conf)+`}`)), &made); err != nil || made.ID == "" || made.Session == "" {
		t.Fatalf("create: %+v %v", made, err)
	}
	do(400, "POST", "/agents?via=web", `{"name":"no config"}`)
	time.Sleep(2 * time.Millisecond) // a record's time is to the millisecond, and the list is newest first
	sub := r.create(api.AgentCreate{Config: r.conf(1000, 0)}, "agent:"+made.ID)

	var info api.AgentInfo
	if err := json.Unmarshal([]byte(do(200, "GET", "/agents/"+made.ID, "")), &info); err != nil || info.Status != statefile.StatusClosed || info.CurrentSession != made.Session || info.Name != "boss" || info.Via != "web" || !slices.Equal(info.Sessions, []string{made.Session}) || info.Updated.IsZero() {
		t.Fatalf("get: %+v %v", info, err)
	}
	ids := func(query string) []string {
		t.Helper()
		var infos []api.AgentInfo
		if err := json.Unmarshal([]byte(do(200, "GET", "/agents"+query, "")), &infos); err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, i := range infos {
			out = append(out, i.ID)
		}
		return out
	}
	if got := ids(""); !slices.Equal(got, []string{sub.ID, made.ID}) {
		t.Fatalf("list: %v", got)
	}
	if got := ids("?via=agent:" + made.ID); !slices.Equal(got, []string{sub.ID}) {
		t.Fatalf("list by via: %v", got)
	}
	if got := ids("?status=stepping"); len(got) != 0 {
		t.Fatalf("list by status: %v", got)
	}
	if got := ids("?limit=1"); !slices.Equal(got, []string{sub.ID}) {
		t.Fatalf("list with a limit: %v", got)
	}
	if got := ids("?after=" + sub.ID); !slices.Equal(got, []string{made.ID}) {
		t.Fatalf("list after: %v", got)
	}

	var posted struct {
		Session string
		N       int
	}
	if err := json.Unmarshal([]byte(do(200, "POST", "/agents/"+made.ID+"/records?via=web", "hello")), &posted); err != nil || posted.Session != made.Session || posted.N == 0 {
		t.Fatalf("post: %+v %v", posted, err)
	}
	r.settled(made.ID)
	do(400, "POST", "/agents/"+made.ID+"/records", "no via")
	do(204, "PUT", "/agents/"+made.ID+"/name?via=web", "chief")
	do(204, "PUT", "/agents/"+made.ID+"/apps?via=phone", `[]`)
	if got := do(200, "GET", "/agents/"+made.ID, ""); !strings.Contains(got, `"apps":[]`) {
		t.Fatalf("an agent with no apps: %s", got)
	}
	chain := r.chain(made.Session)
	if i := slices.IndexFunc(chain, func(rec statefile.Record) bool { return rec.Source == "apps" && rec.Via == "phone" }); i < 0 || !strings.HasSuffix(string(chain[i].Body), "none\n") {
		t.Fatalf("no apps record says who took the apps away: %v", r.bodies(made.Session, statefile.System, "apps"))
	}
	do(204, "PUT", "/agents/"+made.ID+"/apps?via=web", `["schedule"]`)
	do(400, "PUT", "/agents/"+made.ID+"/apps?via=web", `["nope"]`)
	do(204, "PUT", "/agents/"+made.ID+"/config?via=web", string(conf))
	do(400, "PUT", "/agents/"+made.ID+"/config?via=web", `{"model":"none/x","context_limit":5}`)
	do(204, "PUT", "/agents/"+made.ID+"/instructions?via=web", "Keep the\nbuild green.")
	do(400, "PUT", "/agents/"+made.ID+"/instructions?via=web", strings.Repeat("x", MaxInstructions+1))
	do(400, "PUT", "/agents/"+made.ID+"/instructions", "no via")
	if got := do(200, "GET", "/agents/"+made.ID, ""); !strings.Contains(got, `"instructions":"Keep the\nbuild green."`) {
		t.Fatalf("an agent with instructions: %s", got)
	}
	do(204, "POST", "/agents/"+made.ID+"/stop?via=web", "")
	if got := do(200, "POST", "/agents/"+made.ID+"/retry", ""); !strings.Contains(got, `"status":"stepping"`) {
		t.Fatalf("retry: %s", got)
	}
	if a, _ := r.h.Agent(made.ID); a.Name != "chief" || !slices.Equal(a.Apps, []string{"schedule"}) {
		t.Fatalf("after the edits: %+v", a)
	}
	for _, c := range [][3]string{{"GET", "", ""}, {"POST", "/records?via=web", "x"}, {"POST", "/stop?via=web", ""}, {"POST", "/retry", ""}, {"PUT", "/name?via=web", "x"}, {"PUT", "/config?via=web", string(conf)}, {"PUT", "/apps?via=web", "[]"}, {"PUT", "/instructions?via=web", "x"}} {
		do(404, c[0], "/agents/00000000"+c[1], c[2])
	}
	do(404, "DELETE", "/agents/00000000?via=web", "")
	do(204, "DELETE", "/agents/"+made.ID+"?via=web", "")
	do(404, "GET", "/agents/"+made.ID, "")
	if _, err := os.Stat(filepath.Join(r.h.Agents, made.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("the agent's file: %v", err)
	}
	if _, ok := r.h.Holder(made.Session); ok {
		t.Fatal("a deleted agent's session still holds its key")
	}
	do(200, "GET", "/sessions/"+made.Session, "") // the session's file stays
}

// An agent's live session is not deleted from under it; the sessions it has
// left are, and so is the live one once the agent is gone.
func TestDeleteLiveSession(t *testing.T) {
	r := newRig(t)
	t.Cleanup(func() { close(r.release) })
	ctx := context.Background()
	del := func(id string) (int, string) {
		w := httptest.NewRecorder()
		Handler(ctx, r.h).ServeHTTP(w, httptest.NewRequest("DELETE", "/sessions/"+id+"?via=test", nil))
		return w.Code, w.Body.String()
	}
	a := r.create(api.AgentCreate{Config: r.conf(1000, 0, "w1")}, "web")
	s1 := a.Sessions[0]
	before := len(r.chain(s1))
	if code, body := del(s1); code != http.StatusConflict || !strings.Contains(body, "agent "+a.ID) {
		t.Fatalf("delete of the live session: %d %s", code, body)
	}
	if after := len(r.chain(s1)); after != before {
		t.Fatalf("the refused delete wrote %d records to the session", after-before)
	}
	c := r.conf(1000, 0, "w1")
	c.Params = map[string]json.RawMessage{"temperature": json.RawMessage("0.5")}
	if err := r.h.SetAgentConfig(a.ID, "web", *c); err != nil {
		t.Fatal(err)
	}
	s2 := r.post(a.ID, "go on")
	if s2 == s1 {
		t.Fatal("no rollover")
	}
	if code, body := del(s1); code != http.StatusNoContent {
		t.Fatalf("delete of a session the agent left: %d %s", code, body)
	}
	if code, _ := del(s2); code != http.StatusConflict {
		t.Fatalf("delete of the new live session: %d", code)
	}
	// an adopted session is its agent's live one too, until the agent goes
	plain, err := r.h.Create(ctx, api.Create{Model: "fake/m1", ContextLimit: 1000}, "web")
	if err != nil {
		t.Fatal(err)
	}
	b := r.create(api.AgentCreate{Session: plain}, "web")
	if code, _ := del(plain); code != http.StatusConflict {
		t.Fatalf("delete of an adopted session: %d", code)
	}
	if err := r.h.DeleteAgent(ctx, b.ID, "web"); err != nil {
		t.Fatal(err)
	}
	if code, body := del(plain); code != http.StatusNoContent {
		t.Fatalf("delete after the agent's: %d %s", code, body)
	}
}

// A delete and an adoption of one session exclude each other: the delete
// never stops a session and then finds it an agent's.
func TestDeleteExcludesAdopt(t *testing.T) {
	r := newRig(t)
	t.Cleanup(func() { close(r.release) })
	ctx := context.Background()
	stepping, hold := make(chan struct{}), make(chan struct{})
	r.mu.Lock()
	r.step = func(string) turn { // a step that outlasts its stop, so the delete waits
		close(stepping)
		<-hold
		return turn{input: 10}
	}
	r.mu.Unlock()
	id, err := r.h.Create(ctx, api.Create{Model: "fake/m1", ContextLimit: 1000}, "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.Post(ctx, id, "test", "", []Part{{Type: "text/plain", Body: []byte("go")}}); err != nil {
		t.Fatal(err)
	}
	<-stepping
	deleted := make(chan error, 1)
	go func() { deleted <- r.h.Delete(ctx, id, "test") }()
	s := r.h.session(id)
	r.until(func() bool {
		r.h.mu.Lock()
		defer r.h.mu.Unlock()
		return s.deleting
	})
	if a, err := r.h.CreateAgent(ctx, api.AgentCreate{Session: id}, "web"); err == nil {
		t.Fatalf("agent %s adopted a session that is being deleted", a.ID)
	}
	close(hold)
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.Sessions.Load(id); err == nil {
		t.Fatal("the session is still there")
	}
	if agents := r.h.ListAgents(func(api.Agent) bool { return true }); len(agents) != 0 {
		t.Fatalf("agents: %v", agents)
	}
}

// An id a caller made up reaches no file and keeps no lock.
func TestMadeUpIDs(t *testing.T) {
	r := newRig(t)
	t.Cleanup(func() { close(r.release) })
	ctx := context.Background()
	for _, s := range []string{"../agents/x", "..", "a/b", "ABCDEFGH", strings.Repeat("a", 300)} {
		if _, err := r.h.CreateAgent(ctx, api.AgentCreate{Session: s}, "web"); err == nil || !strings.Contains(err.Error(), "bad session id") {
			t.Fatalf("adopting %q: %v", s, err)
		}
	}
	for _, id := range []string{"00000000", "../x", ""} {
		if _, _, err := r.h.PostAgent(ctx, id, "agent:x", "", []Part{{Type: "text/plain", Body: []byte("hi")}}); !errors.Is(err, ErrNoAgent) {
			t.Fatalf("post to %q: %v", id, err)
		}
		if err := r.h.DeleteAgent(ctx, id, "web"); !errors.Is(err, ErrNoAgent) {
			t.Fatalf("delete of %q: %v", id, err)
		}
	}
	r.h.amu.Lock()
	n := len(r.h.alocks)
	r.h.amu.Unlock()
	if entries, _ := os.ReadDir(r.h.Agents); n != 0 || len(entries) != 0 {
		t.Fatalf("%d locks and %d files for agents that are not", n, len(entries))
	}
}

// An agent that asks to continue goes on in a new session as soon as its
// turn ends, not before: the handoff is the new session's first message,
// and the old session ends as at a rollover.
func TestContinueAgent(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Config: r.conf(100_000, 0, "w1")}, "web")
	s1 := a.Sessions[0]
	if err := r.h.ContinueAgent(s1, "early"); err == nil {
		t.Fatal("a continue with no turn running was taken")
	}
	r.step = func(string) turn {
		if r.steps == 1 { // under r.mu: the first step runs the call, the next ends the turn, the third is s2's
			return turn{code: "wait", input: 100}
		}
		return turn{input: 100}
	}
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started
	if err := r.h.ContinueAgent(s1, "the handoff"); err != nil {
		t.Fatal(err)
	}
	if got := r.sessions(a.ID); len(got) != 1 {
		t.Fatalf("continued before the turn ended: %v", got)
	}
	close(r.release)
	r.until(func() bool { return len(r.sessions(a.ID)) == 2 })
	r.settled(a.ID)
	s2 := r.sessions(a.ID)[1]
	chain := r.chain(s1)
	if tip := chain[len(chain)-1]; tip.Kind != statefile.Error || !strings.Contains(string(tip.Body), "the agent asked to continue") || chain[len(chain)-4].Kind != statefile.Text {
		t.Fatalf("tip of s1: %v", chain[len(chain)-3:])
	}
	msgs := slices.DeleteFunc(r.chain(s2), func(rec statefile.Record) bool { return rec.Kind != statefile.Message })
	if len(msgs) != 1 || string(msgs[0].Body) != "the handoff" || msgs[0].Via != "rollover" {
		t.Fatalf("messages of s2: %v", msgs)
	}
	if got := r.bodies(s2, statefile.System, "continue"); len(got) != 1 || !strings.Contains(got[0], "the agent asked to continue") || !strings.Contains(got[0], s1+".log") {
		t.Fatalf("continue of s2: %q", got)
	}
	if r.steps != 3 {
		t.Fatalf("%d model calls, want 3", r.steps)
	}
}

// The next session of a rollover runs on the context the old one was kicked
// with, so a harness that stops cuts its step too, and Resume steps it again.
func TestContinueAgentStops(t *testing.T) {
	r := newRig(t)
	a := r.create(api.AgentCreate{Config: r.conf(100_000, 0, "w1")}, "web")
	r.step = func(string) turn {
		if r.steps == 1 {
			return turn{code: "wait", input: 100}
		}
		return turn{input: 100}
	}
	p := &r.h.Providers["fake"][0]
	run, n := p.Run, 0
	stepping, cut := make(chan struct{}), make(chan bool, 1)
	p.Run = func(ctx context.Context, body []byte, cache *provider.Cache, emit func(statefile.Record), live provider.Live) (statefile.Header, error) {
		if n++; n == 3 { // the next session's first step
			close(stepping)
			select {
			case <-ctx.Done():
				cut <- true
			case <-time.After(10 * time.Second):
				cut <- false
			}
			return statefile.Header{}, context.Cause(ctx)
		}
		return run(ctx, body, cache, emit, live)
	}
	ctx, stop := context.WithCancel(context.Background())
	if _, _, err := r.h.PostAgent(ctx, a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	<-r.started
	if err := r.h.ContinueAgent(a.Sessions[0], "the handoff"); err != nil {
		t.Fatal(err)
	}
	close(r.release)
	select {
	case <-stepping:
	case <-time.After(10 * time.Second):
		t.Fatal("the next session did not step")
	}
	stop()
	if !<-cut {
		t.Fatal("the next session's step outlived the harness")
	}
}

// A peer that sends no hello is dropped after helloTimeout, not held.
func TestConnectHelloTimeout(t *testing.T) {
	defer func(d time.Duration) { helloTimeout = d }(helloTimeout)
	helloTimeout = 50 * time.Millisecond
	near, far := net.Pipe()
	defer func() { _ = far.Close() }()
	_, err := Connect(near, func() (string, error) { t.Fatal("admit without a hello"); return "", nil })
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("err %v, want a deadline", err)
	}
}

// A provider that gives up ends the step with an error record after its notes
// of the attempts tried again, which belong to no step.
func TestProviderGaveUp(t *testing.T) {
	r := newRig(t)
	p := &r.h.Providers["fake"][0]
	p.Run = func(ctx context.Context, body []byte, cache *provider.Cache, emit func(statefile.Record), live provider.Live) (statefile.Header, error) {
		emit(statefile.Record{Header: statefile.Header{Kind: statefile.System, Type: "text/plain", Source: "provider"}, Body: []byte("fake: no answer for 1m0s; retry 2 of 6")})
		return statefile.Header{}, errors.New("fake: no answer for 1m0s (gave up after 5m30s, attempt 5 of 6)")
	}
	a := r.create(api.AgentCreate{Config: r.conf(100_000, 0, "w1")}, "web")
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
		t.Fatal(err)
	}
	s := r.sessions(a.ID)[0]
	r.until(func() bool { c := r.chain(s); return c[len(c)-1].Kind == statefile.Error })
	c := r.chain(s)
	note, last := c[len(c)-2], c[len(c)-1]
	if note.Kind != statefile.System || note.Source != "provider" || note.Step != "" || !strings.HasSuffix(string(last.Body), "(gave up after 5m30s, attempt 5 of 6)") {
		t.Fatalf("%+v %q, %+v %q", note.Header, note.Body, last.Header, last.Body)
	}
}

// An agent whose provider is removed says so in its session, and its log still
// reaches the worker. One at its limit does not say that it continues.
func TestProviderRemoved(t *testing.T) {
	for input, want := range map[int]string{
		10:   `unknown provider "fake"`,
		1500: `context 1500 exceeds limit 1000; the next session cannot start: unknown provider "fake"`,
	} {
		r := newRig(t)
		r.step = func(string) turn {
			r.h.SetProviders(nil)
			return turn{code: "x", input: input}
		}
		a := r.create(api.AgentCreate{Config: r.conf(1000, 0, "w1")}, "web")
		if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("start")}}); err != nil {
			t.Fatal(err)
		}
		r.until(func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.stopped) > 0 })
		s := r.sessions(a.ID)
		chain := r.chain(s[0])
		if tip := chain[len(chain)-1]; len(s) != 1 || tip.Kind != statefile.Error || !strings.HasPrefix(string(tip.Body), want) || len(r.bodies(s[0], statefile.System, "continue")) != 0 {
			t.Fatalf("sessions %v, tip %+v %q", s, tip.Header, tip.Body)
		}
		if b, err := os.ReadFile(filepath.Join(r.dir, "scratch", "logs", s[0]+".log")); err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("log on the worker: %v\n%s", err, b)
		}
	}
}

// A call to an offline worker says since when it is offline, when the harness
// saw it disconnect, and only that it is not connected when it did not.
func TestOfflineSince(t *testing.T) {
	r := newRig(t)
	conf := statefile.Conf{Workers: []statefile.Worker{{Name: "away"}}}
	call := statefile.Record{Header: statefile.Header{Kind: statefile.Call, ID: "c1"}, Body: []byte(`{"name":"run","arguments":{"worker":"away","code":"ls"}}`)}
	if got := string(r.h.execute(context.Background(), "s", conf, call).Body); got != "error: worker away is not connected" {
		t.Fatalf("never connected: %q", got)
	}
	lost := time.Now().Add(-12 * time.Minute)
	r.h.Workers.lost["away"] = lost
	want := "error: worker away is not connected (offline since " + lost.UTC().Format(time.RFC3339) + ", 12m"
	if got := string(r.h.execute(context.Background(), "s", conf, call).Body); !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "s ago)") {
		t.Fatalf("got %q, want %q...s ago)", got, want)
	}
}

// TestAccount runs an agent on the account it names, in one order and another,
// then with the account gone. An agent and a session from v0.6 name none: they
// go on, in the same session, on the first.
func TestAccount(t *testing.T) {
	r := newRig(t)
	ran := ""
	account := func(id string) Account {
		p := r.h.Providers["fake"][0].Provider
		p.Run = func(context.Context, []byte, *provider.Cache, func(statefile.Record), provider.Live) (statefile.Header, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			ran += id
			return statefile.Header{Stop: "end_turn", Usage: &statefile.Usage{Input: 10}}, nil
		}
		return Account{ID: id, Provider: p}
	}
	one, two := account("00000001"), account("00000002")
	order := func(as ...Account) { r.h.SetProviders(map[string][]Account{"fake": as}) }
	order(one, two)
	c := r.conf(100_000, 0)
	a := r.create(api.AgentCreate{Config: c}, "web")
	if _, err := r.h.setConf(a.Live(), "web", func(c *statefile.Conf) { c.Account = "" }); err != nil {
		t.Fatal(err)
	}
	a.Config.Account = ""
	if err := errors.Join(r.h.save(a), r.h.LoadAgents()); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.h.Agent(a.ID); got.Config.Account != one.ID {
		t.Fatalf("account %q", got.Config.Account)
	}
	if s := r.post(a.ID, "hi"); s != a.Live() {
		t.Fatal("the v0.6 session did not go on")
	}
	order(two, one)
	if err := r.h.SetAgentConfig(a.ID, "web", *c); err != nil { // names no account: the agent keeps its own
		t.Fatal(err)
	}
	s := r.post(a.ID, "hi")
	order(two)
	if _, _, err := r.h.PostAgent(context.Background(), a.ID, "web", "", []Part{{Type: "text/plain", Body: []byte("hi")}}); err != nil {
		t.Fatal(err)
	}
	r.until(func() bool { return strings.Contains(Ending(r.chain(s)), "was removed") })
	r.mu.Lock()
	defer r.mu.Unlock()
	if ran != one.ID+one.ID {
		t.Fatalf("ran %s", ran)
	}
}

// TestUsage asks for the account named, for the first with none, and for one
// whose vendor gives no usage.
func TestUsage(t *testing.T) {
	account := func(id string) Account {
		return Account{ID: id, Provider: provider.Provider{Usage: func(context.Context) (api.PlanUsage, error) {
			return api.PlanUsage{Plan: id, Windows: []api.UsageWindow{{Name: "week"}}}, nil
		}}}
	}
	h := &Harness{Providers: map[string][]Account{"p": {account("00000001"), account("00000002")}, "key": {{ID: "00000003"}}}}
	for path, want := range map[string]string{
		"p/usage?account=00000002": `{"plan":"00000002","windows":[{"name":"week"}]}`,
		"p/usage":                  `{"plan":"00000001","windows":[{"name":"week"}]}`,
		"key/usage":                `{"windows":[]}`,
		"p/usage?account=00000009": "the account 00000009",
		"none/usage":               `unknown provider "none"`,
	} {
		w := httptest.NewRecorder()
		Handler(t.Context(), h).ServeHTTP(w, httptest.NewRequest("GET", "/providers/"+path, nil))
		if got := w.Body.String(); !strings.HasPrefix(got, want) || (w.Code == 200) != strings.HasPrefix(want, "{") {
			t.Errorf("%s: %d %s", path, w.Code, got)
		}
	}
}
