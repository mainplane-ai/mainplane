// Package harness steps a session: load the file, build the context, call the
// provider, append what comes back, execute the calls, repeat until the model
// stops calling tools.
package harness

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"

	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
	"github.com/mainplane-ai/mainplane/pkg/version"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// halted is the body of a stop's error record, with who stopped it. The model
// reads it only when a retry or a new message steps the session again; a
// retry adds resume as a message, so the model goes on rather than stopping.
// abnormal is the error after a step with no call that the model did not end
// itself: without it the session would close on a cut-off, refused, or
// filtered reply, or on thinking alone. cut is the error after a step whose
// prompt the provider shortened: a local server past its context window drops
// the start of the prompt, the system prompt and the tools with it, and
// answers as if nothing happened.
const (
	halted   = "The session was stopped during the last step by %s. Running calls were cancelled. Every job and environment of the session on a connected worker was killed; a worker that was not connected keeps its jobs."
	idleStop = "The session was stopped by %s while it was not stepping. Every job and environment of the session on a connected worker was killed; a worker that was not connected keeps its jobs."
	abnormal = "The last step ended with stop %q (%d output tokens) and no call, so its reply may be cut short, refused, or missing. If the stop is the output token limit, raise the provider's output token limit in params. Retry to continue."
	cut      = "The last step's prompt was %d tokens, fewer than the %d of the step before, though it held all of that step and its results. The provider cut the context, as a local model server does past its context window, so the model may have lost the system prompt and the tools. The step's calls were not run. Raise the server's context window, or go on in a new session with a context limit under it. Retry to continue as it is."
	resume   = "Continue"
	refusal  = "The provider's safety filter refused the model's last reply (stop %q); any calls in it ran. A retry sends the same context and is likely refused again: use /continue to carry the work into a new session."
)

// rejoin is how long after a restart a step waits for its session's workers:
// they dial back in on their own, which took about 3.5 minutes after an update.
const rejoin = 5 * time.Minute

// ErrOldClient answers a client from before accounts, whose change would
// land on an account its user did not pick.
var ErrOldClient = errors.New("Update this app: accounts need v0.7") //nolint:staticcheck // a sentence for the user

// Account is one account of a provider: the provider as built with its key
// or sign-in.
type Account struct {
	ID, Name string
	provider.Provider
}

type Harness struct {
	Sessions  statefile.Sessions
	Providers map[string][]Account // by name, never empty, the first is the default; read and replaced under pmu once the harness runs
	Workers   *Pool
	Remove    func(name string) error                // the coordinator's: the worker leaves the mesh for good
	Exists    func(name string) bool                 // the coordinator's: a worker of this name is on the mesh, connected or not
	Rename    func(old, name string) error           // the coordinator's: the worker takes another name
	Prompt    func() ([]string, error)               // the config's prompt lines, read once per new session
	Agents    string                                 // the directory of agents/<id>.json
	Skill     func(app string) (string, bool)        // line 1 of an app's skill, if the harness has the app
	Stopped   func(a api.Agent, st statefile.Status) // an agent's live session ended a run closed or failed; a rollover is not one

	pmu sync.RWMutex
	mu  sync.Mutex
	s   map[string]*session

	imu   sync.Mutex
	index map[string]api.Info
	dirty map[string]bool
	gone  map[string]bool // deleted; ids are never reused

	cmu        sync.Mutex           // held by the one writer of the restart cache
	entries    map[string]entry     // what the restart cache holds, under cmu
	agentFiles map[string]agentFile // and of agents/

	amu    sync.Mutex
	agents map[string]api.Agent   // a cache of the agents' files
	live   map[string]string      // live session -> its agent
	alocks map[string]*sync.Mutex // an agent's lock: one post or change at a time

	rejoined time.Time // set by Resume: until then a step waits for its session's workers
}

// provider splits a config's provider/model string and finds the provider
// with the config's account, or its first for a config that names none.
// The model part is what the provider is asked for; an openrouter-style id
// with its own slash survives, because only the first is cut. The model part
// is not checked: the provider rejects one it does not know at the first step.
func (h *Harness) provider(conf statefile.Conf) (Account, string, error) {
	name, m, ok := strings.Cut(conf.Model, "/")
	if !ok || name == "" || m == "" {
		return Account{}, "", fmt.Errorf("model %q is not provider/model", conf.Model)
	}
	ps := h.providers()
	as, ok := ps[name]
	if !ok {
		return Account{}, "", fmt.Errorf("unknown provider %q; this harness has: %s", name, strings.Join(slices.Sorted(maps.Keys(ps)), ", "))
	}
	if conf.Account == "" {
		return as[0], m, nil
	}
	i := slices.IndexFunc(as, func(a Account) bool { return a.ID == conf.Account })
	if i < 0 {
		return Account{}, "", fmt.Errorf("the account %s of provider %q was removed: pick the model again to go on with another account", conf.Account, name)
	}
	return as[i], m, nil
}

// First is the id of the first account of the provider of a provider/model,
// or empty when the harness does not serve the provider.
func (h *Harness) First(model string) string {
	p, _, _ := h.provider(statefile.Conf{Model: model})
	return p.ID
}

// SetProviders replaces the providers: a session's next step uses the new
// ones, a step running keeps its own.
func (h *Harness) SetProviders(ps map[string][]Account) {
	h.pmu.Lock()
	defer h.pmu.Unlock()
	h.Providers = ps
}

func (h *Harness) providers() map[string][]Account {
	h.pmu.RLock()
	defer h.pmu.RUnlock()
	return h.Providers
}

func system(source, body string) statefile.Record {
	return statefile.Record{Header: statefile.Header{Kind: statefile.System, Type: "text/plain", Source: source}, Body: []byte(body)}
}

// Create makes a session and returns its id. A fresh one starts with the
// system prompt, ending in the config's prompt lines as they are now, the
// AGENTS.md scan, and the worker list, so all three reach the provider as
// system text ahead of the first message. A copy is byte for byte but for
// who made it, and gets nothing appended but a result for each call still
// open at its cut. It does not step until a message or retry comes.
func (h *Harness) Create(ctx context.Context, c api.Create, via string) (string, error) {
	id := statefile.NewID()
	if c.From != "" {
		if c.Model != "" || c.Account != "" || c.ContextLimit != 0 || c.Workers != nil || c.Tools != "" || c.Input != nil || c.Params != nil || c.Preset != "" || c.Name != "" {
			return "", fmt.Errorf("a copy takes no config and no name")
		}
		if err := h.copy(c.From, id, via, c.N); err != nil {
			return "", err
		}
		return id, nil
	}
	return id, h.create(ctx, id, c, via)
}

// valid is the provider and model of a config a session can start from, with
// its defaults filled in, or why it cannot.
func (h *Harness) valid(conf statefile.Conf) (statefile.Conf, string, error) {
	p, model, err := h.provider(conf)
	if err != nil {
		return conf, "", err
	}
	conf.Account = p.ID
	if conf.ContextLimit <= 0 {
		return conf, "", fmt.Errorf("context_limit must be set")
	}
	for _, t := range conf.Input {
		if !p.Envelope.Accepts(t) {
			return conf, "", fmt.Errorf("%s does not take %s as input", p.Envelope.Name(), t)
		}
	}
	for k := range conf.Params {
		if p.Envelope.Owns(k) {
			return conf, "", fmt.Errorf("%s builds %s from the session, a param cannot set it", p.Envelope.Name(), k)
		}
	}
	if conf.Tools == "" {
		conf.Tools = "default"
	}
	if Tools(conf.Tools, nil) == nil {
		return conf, "", fmt.Errorf("unknown tools %q; sets: default, patch", conf.Tools)
	}
	if conf.Workers == nil {
		conf.Workers = []statefile.Worker{}
	}
	return conf, model, nil
}

// create makes the fresh session id.
func (h *Harness) create(ctx context.Context, id string, c api.Create, via string) error {
	conf, model, err := h.valid(statefile.Conf{Model: c.Model, Account: c.Account, Tools: c.Tools, Workers: c.Workers, ContextLimit: c.ContextLimit, Input: c.Input, Params: c.Params, Preset: c.Preset})
	if err != nil {
		return err
	}
	if err := CheckName(c.Name); err != nil {
		return err
	}
	if c.Name != "" && via == "" {
		return errors.New("a name needs ?via= naming who is acting")
	}
	body, err := json.Marshal(conf)
	if err != nil {
		return err
	}
	prompt, err := h.Prompt()
	if err != nil {
		return err
	}
	f, err := h.Sessions.Start(id, via, body)
	if err != nil {
		return err
	}
	if err := f.Append(system("harness", System(model, prompt))); err != nil {
		return err
	}
	if err := f.Append(system("agents", h.scan(ctx, id, conf))); err != nil {
		return err
	}
	if err := f.Append(system("workers", workersFirst+h.workers(conf.Workers))); err != nil {
		return err
	}
	if c.Name != "" {
		if err := f.Append(name(via, c.Name)); err != nil {
			return err
		}
	}
	h.touch(id)
	return f.Close()
}

// copy copies session from up to record n as id, made by via, and answers
// each call the cut leaves open.
func (h *Harness) copy(from, id, via string, n int) error {
	open, err := h.cut(from, n)
	if err != nil {
		return err
	}
	if err := h.Sessions.Copy(from, id, via, n); err != nil {
		return err
	}
	defer h.touch(id)
	f, err := h.Sessions.Open(id)
	if err != nil {
		return err
	}
	for _, r := range open {
		if err := f.Append(result(r.ID, "session was forked before this call returned")); err != nil {
			_ = f.Close()
			return err
		}
	}
	return f.Close()
}

// cut refuses a copy a provider would reject: the cut must fall before a
// message record or at the tip, so no step is split. A tip cut needs the last
// step record written and no error after it; the calls it leaves without a
// result are returned, for the copy to answer.
func (h *Harness) cut(from string, n int) ([]statefile.Record, error) {
	if !statefile.ValidID(from) {
		return nil, fmt.Errorf("bad session id %q", from)
	}
	chain, err := h.Sessions.Load(from)
	if err != nil {
		return nil, err
	}
	if n <= 2 {
		return nil, fmt.Errorf("n must keep start and config")
	}
	if n <= len(chain) {
		if chain[n-1].Kind != statefile.Message {
			return nil, fmt.Errorf("record %d is a %s, a cut must fall before a message or at the tip", n, chain[n-1].Kind)
		}
		if len(statefile.Waiting(chain[:n-1])) > 0 {
			return nil, fmt.Errorf("record %d was posted mid-step, a cut there leaves a call without its result", n)
		}
		return nil, nil
	}
	if n != len(chain)+1 {
		return nil, fmt.Errorf("session %s has %d records", from, len(chain))
	}
	for i := len(chain) - 1; i >= 0 && chain[i].Kind != statefile.Step; i-- {
		if k := chain[i].Kind; k == statefile.Text || k == statefile.Thinking || k == statefile.Call {
			return nil, fmt.Errorf("session %s is streaming a step, a cut at the tip needs its step record", from)
		}
		if chain[i].Kind == statefile.Error {
			return nil, fmt.Errorf("session %s is failed, a cut at the tip needs no error after the last step", from)
		}
	}
	return statefile.Waiting(chain), nil
}

func config(chain []statefile.Record) (statefile.Conf, error) {
	var conf statefile.Conf
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].Kind == statefile.Config {
			return conf, json.Unmarshal(chain[i].Body, &conf)
		}
	}
	return conf, fmt.Errorf("no config record")
}

// The worker list's lead line says whether it is the first or a change.
const (
	workersFirst   = "Workers:\n"
	workersChanged = "Workers (changed):\n"
)

// limitChanged tells the model a new context limit. The start line keeps the
// first one, so the prompt before it stays the same bytes.
const limitChanged = "Context limit changed to %d."

// startLimit is the context limit of the session's first config record.
func startLimit(chain []statefile.Record) int {
	for _, r := range chain {
		if r.Kind == statefile.Config {
			var c statefile.Conf
			_ = json.Unmarshal(r.Body, &c)
			return c.ContextLimit
		}
	}
	return 0
}

// workers is the session's worker list as the model reads it: what each named
// worker is right now and the drives it mounts, each it also serves marked,
// or that it is not connected or gone.
func (h *Harness) workers(workers []statefile.Worker) string {
	var b strings.Builder
	for _, w := range workers {
		if h.left(w.Name) {
			fmt.Fprintf(&b, "worker %s: %s\n", w.Name, goneWorker)
		} else if r, ok := h.Workers.Get(w.Name); ok {
			fmt.Fprintf(&b, "worker %s: %s, %s, scratch %s\n", w.Name, r.OS, strings.Join(r.Interps, " "), r.Scratch)
			ds := r.Drives()
			for _, d := range ds {
				if d.Serve {
					continue
				}
				fmt.Fprintf(&b, "  drive %v", d)
				if slices.ContainsFunc(ds, func(s worker.Drive) bool { return s.Serve && s.State == worker.Serving && s.Name == d.Name }) {
					b.WriteString(", served from this worker")
				}
				b.WriteString("\n")
			}
		} else {
			fmt.Fprintf(&b, "worker %s: not connected\n", w.Name)
		}
	}
	return b.String()
}

// goneWorker says a worker of the session left the server for good, not
// just for now.
const goneWorker = "gone, it left this server or was removed"

// left is whether the worker named name left the mesh or was removed, so no
// step waits for it and the model is told. A worker that is only offline is
// not gone. Sessions and agents that name it keep the name.
func (h *Harness) left(name string) bool {
	return h.Exists != nil && !h.Exists(name)
}

// Step runs one cycle and returns the status after it. A failed session is
// stepped only when a run asked for it; every step spends the ask, so a run
// on a closed session does not carry over to a later failure. Interrupted sessions get a result for
// every orphan call and become open; the next cycle steps. Past the context
// limit nothing is called: the session's environments are killed, the error
// says so, and the session is failed. A
// retry of a failed session adds resume as a message from retry. The worker
// list enters as a system record whenever it differs from the last one the
// model saw, and so does a context limit other than the one it was last told.
func (h *Harness) Step(ctx context.Context, id string) (status statefile.Status, err error) {
	chain, err := h.Sessions.Load(id)
	if err != nil {
		return "", err
	}
	s := h.session(id)
	status = statefile.Derive(chain)
	if retry := s.takeRetry(); status == statefile.StatusClosed || status == statefile.StatusFailed && !retry {
		return status, nil
	}
	if err := s.hold(h.Sessions, id); err != nil {
		return "", err
	}
	defer func() {
		if cerr := s.release(); err == nil {
			err = cerr
		}
	}()
	if status == statefile.StatusInterrupted {
		for _, c := range statefile.Waiting(chain) {
			if _, err := h.append(s, result(c.ID, "interrupted, effect unknown")); err != nil {
				return "", err
			}
		}
		return statefile.StatusOpen, nil
	}
	conf, err := config(chain)
	if err != nil {
		return "", err
	}
	// An agent's live session answers to the agent's config: past its limit,
	// or under a config no longer the agent's, the agent goes on in a new one.
	changed := false
	if a, ok := h.Holder(id); ok {
		changed = !h.same(conf, a.Config.Conf)
	}
	why := ""
	if p := statefile.ContextUsed(chain); p > conf.ContextLimit {
		why = fmt.Sprintf("context %d exceeds limit %d", p, conf.ContextLimit)
	} else if changed {
		why = "the agent's config changed"
	}
	if why != "" {
		h.killAll(ctx, id, chain)
		return h.handoff(ctx, s, why, fmt.Sprintf(carry, id, why, id))
	}
	var add []statefile.Record
	if status == statefile.StatusFailed {
		add = append(add, statefile.Record{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain", Via: "retry"}, Body: []byte(resume)})
	}
	h.await(ctx, conf.Workers)
	if list := h.workers(conf.Workers); list != strings.TrimPrefix(strings.TrimPrefix(last(chain, "workers"), workersFirst), workersChanged) {
		add = append(add, system("workers", workersChanged+list))
	}
	if note := fmt.Sprintf(limitChanged, conf.ContextLimit); note != cmp.Or(last(chain, "limit"), fmt.Sprintf(limitChanged, startLimit(chain))) {
		add = append(add, system("limit", note))
	}
	for _, r := range add {
		if _, err := h.append(s, r); err != nil {
			return "", err
		}
	}
	if len(add) > 0 {
		if chain, err = h.Sessions.Load(id); err != nil {
			return "", err
		}
	}
	st, err := h.step(ctx, s, id, conf, chain)
	return h.carryOn(ctx, s, chain, st, err)
}

// await waits until every worker not gone is connected, the restart's wait
// is over, or ctx ends.
func (h *Harness) await(ctx context.Context, workers []statefile.Worker) {
	for time.Now().Before(h.rejoined) && slices.ContainsFunc(workers, func(w statefile.Worker) bool { _, ok := h.Workers.Get(w.Name); return !h.left(w.Name) && !ok }) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// carryOn is a step's status, unless the agent asked to continue and the
// step ended the turn: then the session hands off. A turn that ends without
// its last step drops the ask, which was for that turn.
func (h *Harness) carryOn(ctx context.Context, s *session, chain []statefile.Record, st statefile.Status, err error) (statefile.Status, error) {
	if err != nil || st == statefile.StatusFailed {
		s.takeCarry()
	}
	if err != nil || st != statefile.StatusClosed {
		return st, err
	}
	if text := s.takeCarry(); text != "" {
		h.killAll(ctx, s.id, chain)
		return h.handoff(ctx, s, asked, text)
	}
	return st, nil
}

// rebuilt explains a refusal this harness can see coming: it no longer
// compiles the last step's context to the bytes that step sent, so the
// provider gets a prefix it never saw, and a thinking signature or the like
// bound to the old one fails. A new version that changes what is sent ends
// the sessions an older one built. Empty when the bytes match.
func rebuilt(p provider.Provider, model string, conf statefile.Conf, chain []statefile.Record) string {
	var last statefile.Record
	for _, r := range chain {
		if r.Kind == statefile.Step {
			last = r
		}
	}
	if last.Upto == 0 {
		return ""
	}
	records, _ := statefile.Build(chain[:last.Upto])
	records = clock(records, chain[0].Time, startLimit(chain), conf.Input, p.Envelope.Name())
	body, _, err := p.Envelope.Compile(provider.Request{Model: model, Key: chain[0].ID, Tools: Tools(conf.Tools, conf.Input), Context: records, Params: conf.Params})
	if err != nil || fmt.Sprintf("sha256:%x", sha256.Sum256(body)) == last.Request {
		return ""
	}
	return fmt.Sprintf("\n\nThis session was built by harness %s. This harness (%s) builds the same records into a different request, so the provider sees a different conversation. A session from an incompatible harness version cannot go on. Use /continue to carry it into a new session.", last.Harness, version.V)
}

// rethought is the output of each step in chain that thought and whose
// prompt was past read, the cached tokens of the step after. A vendor builds
// the rest of the prompt anew and may drop or shorten that thinking, as
// OpenAI and Anthropic do on a cache miss, so a prompt may shrink by it.
func rethought(chain []statefile.Record, read int) int {
	n, thought := 0, ""
	for _, r := range chain {
		switch r.Kind {
		case statefile.Thinking:
			thought = r.Step
		case statefile.Step:
			if thought == r.ID && r.Usage != nil && r.Usage.Prompt() >= read {
				n += r.Usage.Output
			}
			thought = ""
		case statefile.Start, statefile.Config, statefile.System, statefile.Message, statefile.Text, statefile.Call, statefile.Result, statefile.Error, statefile.Name:
		}
	}
	return n
}

func errorRecord(via, text string) statefile.Record {
	return statefile.Record{Header: statefile.Header{Kind: statefile.Error, Type: "text/plain", Via: via}, Body: []byte(text)}
}

// Ending says in a few words why a run ended in its error record: a
// refusal, a stop and by whom, or the error cut to about 100 characters,
// with no full stop at the end. A run that ended without one is empty.
func Ending(chain []statefile.Record) string {
	if len(chain) == 0 || chain[len(chain)-1].Kind != statefile.Error {
		return ""
	}
	r := chain[len(chain)-1]
	why := strings.TrimRight(strings.Join(strings.Fields(string(r.Body)), " "), ".")
	switch {
	case r.Via != "":
		return "a stop by " + r.Via
	case strings.HasPrefix(why, strings.SplitN(refusal, " (", 2)[0]):
		return "a refusal"
	case len([]rune(why)) > 100:
		why = string([]rune(why)[:100]) + "..."
	}
	return "an error: " + why
}

// stepOf is the step a streamed record belongs to: a provider's note of a
// failed attempt is no block of it.
func stepOf(r statefile.Record, step string) string {
	if r.Kind == statefile.System {
		return ""
	}
	return step
}

// step is one provider call: blocks as they stream, the step record, then a
// result for every call. A stop cancels ctx: the stream ends without a step
// record, every call not yet answered gets a stopped result, and the last
// record is an error naming who stopped it.
func (h *Harness) step(ctx context.Context, s *session, id string, conf statefile.Conf, chain []statefile.Record) (statefile.Status, error) {
	p, model, err := h.provider(conf)
	if err != nil { // removed since the session was made
		_, err := h.append(s, errorRecord("", err.Error()))
		return statefile.StatusFailed, err
	}
	records, upto := statefile.Build(chain)
	records = clock(records, chain[0].Time, startLimit(chain), conf.Input, p.Envelope.Name())
	// floor is the last step when calls followed it: this step's prompt holds
	// all of that one's and the results, so a smaller one was cut. After a
	// turn the model ended, a vendor may drop its thinking, and a prompt may
	// shrink.
	var last, floor statefile.Header
	for _, r := range chain {
		switch r.Kind {
		case statefile.Step:
			last, floor = r.Header, statefile.Header{}
		case statefile.Result:
			floor = last
		case statefile.Start, statefile.Config, statefile.System, statefile.Message, statefile.Text, statefile.Thinking, statefile.Call, statefile.Error, statefile.Name:
		}
	}
	stepID := statefile.NewID()
	var calls []statefile.Record
	var appendErr error
	req := provider.Request{Model: model, Key: chain[0].ID, Tools: Tools(conf.Tools, conf.Input), Context: records, Params: conf.Params}
	hdr, err := p.Step(ctx, &s.conn, req, func(r statefile.Record) {
		r.Step = stepOf(r, stepID)
		if r.ID == "" {
			r.ID = statefile.NewID()
		}
		if r.Kind == statefile.Call {
			calls = append(calls, r)
		}
		if appendErr == nil {
			_, appendErr = h.append(s, r)
		}
	})
	if appendErr != nil {
		return "", appendErr
	}
	if err != nil {
		switch via := s.stoppedBy(); {
		case via != "":
			_, err := h.append(s, errorRecord(via, fmt.Sprintf(halted, via)))
			return statefile.StatusFailed, err
		case ctx.Err() != nil: // the harness is shutting down: the session stays open for Resume
			return "", err
		}
		_, err := h.append(s, errorRecord("", err.Error()+rebuilt(p.Provider, model, conf, chain)))
		return statefile.StatusFailed, err
	}
	hdr.Kind, hdr.ID, hdr.Upto, hdr.Harness = statefile.Step, stepID, upto, version.V
	if _, err := h.append(s, statefile.Record{Header: hdr}); err != nil {
		return "", err
	}
	// the same model and harness only: a copy may go on with another model,
	// which counts tokens its own way, and a new harness builds another prompt
	short := hdr.Provider == floor.Provider && hdr.Model == floor.Model && hdr.Harness == floor.Harness && hdr.Usage.Prompt() > 0 && hdr.Usage.Prompt() < floor.Usage.Prompt()-rethought(chain, hdr.Usage.CacheRead)
	for _, c := range calls {
		r := result(c.ID, "not run")
		if ctx.Err() == nil && !short {
			r = h.execute(ctx, id, conf, c)
			if ctx.Err() != nil {
				r = result(c.ID, "stopped, effect unknown")
			}
		}
		if _, err := h.append(s, r); err != nil {
			return "", err
		}
	}
	if via := s.stoppedBy(); via != "" {
		_, err := h.append(s, errorRecord(via, fmt.Sprintf(halted, via)))
		return statefile.StatusFailed, err
	}
	if short {
		_, err := h.append(s, errorRecord("", fmt.Sprintf(cut, hdr.Usage.Prompt(), floor.Usage.Prompt())))
		return statefile.StatusFailed, err
	}
	switch {
	case provider.Refused(hdr):
		return h.refused(ctx, s, chain, hdr.Stop)
	case len(calls) == 0 && !provider.Normal(hdr):
		_, err := h.append(s, errorRecord("", fmt.Sprintf(abnormal, hdr.Stop, hdr.Usage.Output)))
		return statefile.StatusFailed, err
	case len(calls) == 0:
		return statefile.StatusClosed, nil
	}
	return statefile.StatusOpen, nil
}

// refused ends a session whose last reply a safety filter stopped. An agent
// goes on in a new session with the same config, told to work around it,
// unless this session continues a refused one and no turn of it has ended.
func (h *Harness) refused(ctx context.Context, s *session, chain []statefile.Record, stop string) (statefile.Status, error) {
	again := strings.Contains(last(chain, "continue"), refusedWhy) && !slices.ContainsFunc(chain, func(r statefile.Record) bool { return r.Kind == statefile.Step && provider.Normal(r.Header) })
	if _, ok := h.Holder(s.id); !ok || again {
		_, err := h.append(s, errorRecord("", fmt.Sprintf(refusal, stop)))
		return statefile.StatusFailed, err
	}
	h.killAll(ctx, s.id, chain)
	return h.handoff(ctx, s, refusedWhy, fmt.Sprintf(refusedCarry, s.id, s.id))
}

// clock gives the model time and context from the file alone, never the
// clock, so the same file builds the same bytes and the cached prefix holds.
// The session line follows the system prompt and never changes; the system
// prompt says what the notes mean. Each result ends with its time since start
// and the prompt size of the step that made its call, fixed once the result
// is written.
func clock(ctx []statefile.Record, start time.Time, limit int, input []string, envelope string) []statefile.Record {
	used := 0
	for i, r := range ctx {
		if r.Kind == statefile.Step {
			used = r.Usage.Prompt()
		}
		if r.Kind == statefile.Result {
			ctx[i].Note = fmt.Sprintf("time %s context %d", r.Time.Sub(start).Round(time.Second), used)
		}
		// The openai envelope takes audio for all its models, but only some
		// models take it: the session's input says whether this one does. The
		// stub is the one the envelope sent before it took audio, so older
		// sessions build the same bytes.
		if envelope == "openai" && r.Kind == statefile.Message && strings.HasPrefix(r.Type, "audio/") && !slices.Contains(input, r.Type) {
			ctx[i].Type, ctx[i].Body = "text/plain", fmt.Appendf(nil, "[file not sent: %s does not take %s. It is record %s, %d bytes; read it with a tool.]", envelope, r.Type, r.ID, len(r.Body))
		}
	}
	media := "none, read returns every file as text"
	if len(input) > 0 {
		media = strings.Join(input, ", ") + ", read returns every other file as text"
	}
	line := fmt.Sprintf("Session started %s. Context limit %d. Media input: %s", start.Format(time.RFC3339), limit, media)
	return slices.Insert(ctx, 1, system("session", line))
}

// last is the body of the newest system record from source, or empty.
func last(chain []statefile.Record, source string) string {
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].Kind == statefile.System && chain[i].Source == source {
			return string(chain[i].Body)
		}
	}
	return ""
}

// Run steps until the session is not open.
func (h *Harness) Run(ctx context.Context, id string) (statefile.Status, error) {
	for {
		st, err := h.Step(ctx, id)
		if err != nil || st != statefile.StatusOpen {
			return st, err
		}
	}
}

// job starts a background run and answers its call at once. The job's exit
// comes later as a message from job, keyed by the call's id so it is posted
// once, and opens the session. A lost connection is a system record from job
// instead: it opens nothing and reaches the model with the next turn, since a
// server that lives until its machine restarts would otherwise wake a session
// with nothing left to do. Neither the job nor its end ends with the step that
// started it.
func (h *Harness) job(ctx context.Context, id, call string, w Worker, a args) statefile.Record {
	if a.Timeout != 0 {
		return result(call, "error: a background run has no timeout; cancel it by its pid")
	}
	step := ctx // a stop cancels it
	if step.Err() != nil {
		return result(call, "error: stopped before the job started")
	}
	ctx = context.WithoutCancel(ctx)
	start, ready := time.Now(), make(chan struct{}) // done reads pid and path once Job set them
	var pid int
	var path string
	pid, path, err := w.Job(ctx, id, a.Interpreter, a.Code, call, func(o Output, err error) {
		<-ready
		if err != nil {
			r := system("job", fmt.Sprintf("[job %s on %s: %v. It may or may not still be running: check pid %d and the log %s, whose last line is [exit N] once it ended]", call, a.Worker, err, pid, path))
			r.IdempotencyKey = call
			if err := h.note(h.session(id), id, r); err != nil {
				log.Printf("session %s: job %s: %v", id, call, err)
			}
			return
		}
		tail, cut := clip(o.Body, true)
		text := fmt.Sprintf("[job %s on %s exited %d after %s. Log: %s]\n", call, a.Worker, o.Exit, time.Since(start).Round(time.Second), o.Full)
		if cut += o.Cut; cut > 0 {
			text += fmt.Sprintf("[%d lines cut, whole output at %s]\n", cut, o.Full)
		}
		text += string(tail)
		if _, err := h.Post(ctx, id, "job", call, []Part{{Type: "text/plain", Body: []byte(text)}}); err != nil {
			log.Printf("session %s: job %s: %v", id, call, err)
		}
	})
	close(ready)
	if err != nil {
		return result(call, "error: "+err.Error())
	}
	if step.Err() != nil { // a stop's kill may have reached the worker before the job registered
		if err := w.Kill(ctx, id); err != nil {
			log.Printf("session %s: kill after stop: %v", id, err)
		}
	}
	return result(call, fmt.Sprintf("started job %s on %s, pid %d, log %s", call, a.Worker, pid, path))
}

func result(call, text string) statefile.Record {
	return statefile.Record{Header: statefile.Header{Kind: statefile.Result, For: call, Type: "text/plain"}, Body: []byte(text)}
}

// execute routes a call to the worker its arguments name. The session reaches
// only the workers its config lists.
func (h *Harness) execute(ctx context.Context, id string, conf statefile.Conf, call statefile.Record) statefile.Record {
	var c provider.Call
	if err := json.Unmarshal(call.Body, &c); err != nil {
		return result(call.ID, "error: "+err.Error())
	}
	var a args
	if err := json.Unmarshal(c.Arguments, &a); err != nil {
		return result(call.ID, "error: "+err.Error())
	}
	if a.Worker == "" {
		return result(call.ID, "error: the worker argument is missing: name one of the session's workers")
	}
	if a.Worker == worker.Harness { // a model may take the mesh's name for the machine
		return result(call.ID, "error: harness is the server's address on the mesh, not a worker; the worker on the server's machine is "+worker.Admin)
	}
	if !slices.ContainsFunc(conf.Workers, func(w statefile.Worker) bool { return w.Name == a.Worker }) {
		return result(call.ID, "error: unknown worker "+a.Worker)
	}
	if h.left(a.Worker) {
		return result(call.ID, "error: worker "+a.Worker+" is "+goneWorker)
	}
	w, ok := h.Workers.Get(a.Worker)
	if !ok {
		msg := "error: worker " + a.Worker + " is not connected"
		if t, ok := h.Workers.Lost(a.Worker); ok {
			msg += fmt.Sprintf(" (offline since %s, %s ago)", t.UTC().Format(time.RFC3339), time.Since(t).Round(time.Second))
		}
		return result(call.ID, msg)
	}
	if c.Name == "run" && a.Background {
		return h.job(ctx, id, call.ID, w, a)
	}
	r, dropped := execute(ctx, w, id, c.Name, a, conf.Input)
	r = finish(c.Name, a, r, dropped)
	r.Kind, r.For = statefile.Result, call.ID
	return r
}
