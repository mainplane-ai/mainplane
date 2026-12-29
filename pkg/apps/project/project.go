// Package project is the built-in app that keeps projects: a name, the one
// orchestrator agent a person talks to, a status with a line for a sidebar,
// and a store of files that is the project's dashboard. A project's agents
// are its orchestrator and every agent made under it, found by who made
// whom; the harness itself knows nothing of projects.
package project

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/catalog"
	"github.com/mainplane-ai/mainplane/pkg/harness"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// Skill is what an agent reads before it uses the app. start is the first
// message of a project's orchestrator, and dashboard the page a new project's
// store starts with.
var (
	//go:embed skill.md
	Skill string
	//go:embed start.md
	start string
	//go:embed dashboard.html
	dashboard []byte
)

// The three states of a project: the user should look, it waits on something
// outside, nothing needs the user.
const (
	Open    = "open"
	Waiting = "waiting"
	Closed  = "closed"
)

const (
	// via is who posts a project's first message.
	via = "app:project"
	// settingUp is the line of a project until its orchestrator sets one.
	settingUp = "setting up"
	// index is the file of the store that is the dashboard's page.
	index = "index.html"
	// maxLine bounds a status line: one line of a sidebar.
	maxLine = 100
	// maxMonogram bounds a project's custom avatar letters: one or two fit a circle.
	maxMonogram = 2
	// maxFile bounds one file of a store, so a write is held in memory.
	maxFile = 8 << 20
	// depth bounds the walk from an agent up to who made it. Nothing makes a
	// loop, since an agent is made after its maker; a file edited by hand could.
	depth = 64
	// catalogAge is how long a fetched catalog is used before it is fetched again.
	catalogAge = time.Hour
	// modelsAge is how long the models are used before the providers are
	// asked again: a sheet of the interface opens on them, and a provider
	// added to the harness should show within the minute.
	modelsAge = time.Minute
	// modelsWait is how long one provider has to list its models: a local
	// server answers in less, and one that is down must not hold the others.
	modelsWait = 2 * time.Second
	// inline is the size up to which a file comes with the list that asks
	// for bodies: a dashboard's data is many small files, and each read
	// apart is a round trip. A picture never does: hundreds of thumbnails
	// are megabytes, which the page would wait for at every change.
	inline = 16 << 10
	// Sandbox is the policy each file of a store is served with: an origin
	// of its own, and no network.
	Sandbox = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:"
	// changed is the note an orchestrator reads when someone else set its
	// project's status. It is a system record: it wakes nobody.
	changed = "%s set the status of project %q to %s, with the line %q. This is a note, not a message: nobody waits for an answer to it."
	renamed = "%s renamed project %q to %q. This is a note, not a message: nobody waits for an answer to it."
)

// Dashboard is the policy a dashboard is shown under. Its origin is its own,
// so it reads no key of the interface, and it cannot move the page around
// it. The rest is a web page's: code of its own, eval for the libraries that
// build their code, what https serves, links that open beside it, and the
// design system's files at ds, sources such as "https://example.com/web/ds/".
// A frame inside it is under the same sandbox: its origin is its own again,
// and it reaches the interface no more than the dashboard does.
func Dashboard(ds string) string {
	return "sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' https: " + ds + "; style-src 'unsafe-inline' https: " + ds + "; font-src https: data: " + ds + "; img-src https: data: blob:; media-src https: data: blob:; connect-src https: wss:; frame-src https: data: blob:; child-src https: data: blob:"
}

// maxStore bounds a project's whole store: a page and a thousand cards with
// a screenshot each, and no more, so the stores cannot fill the harness's
// disk. A test lowers it.
var maxStore int64 = 256 << 20

// required are the apps every orchestrator has, whatever a create asks for.
var required = []string{"continue", "message", "orchestrate", "project", "schedule"}

// Colors are the avatar palette tokens of the design system (pkg/design/tokens.json).
var Colors = []string{"slate", "sky", "indigo", "sage", "ochre", "terracotta", "rose", "plum"}

// A file's name is path segments of letters, digits, dot, dash and underscore.
var fileName = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

var first = template.Must(template.New("start").Parse(start))

// Project is <id>.json in the app's directory. Its files are in <id>/.
// Counter goes up at every write to the store, so a reader knows to list it again.
type Project struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Orchestrator string    `json:"orchestrator"`
	Status       string    `json:"status"`
	Line         string    `json:"line"`
	Color        string    `json:"color,omitempty"`
	Monogram     string    `json:"monogram,omitempty"`
	Updated      time.Time `json:"updated"`
	Counter      int       `json:"counter"`
}

// Model is a preset of the catalog whose provider the harness serves: a full
// config for an agent but its workers.
type Model struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Provider string            `json:"provider"` // the provider's name, a section of the picker; Custom for one the catalog lacks
	Config   statefile.Conf    `json:"config"`
	Settings []catalog.Setting `json:"settings,omitempty"` // such as effort, as the TUI's /config offers them
}

// File is one file of a store as a list shows it.
type File struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Body     []byte    `json:"body,omitempty"` // base64, of a small data file when the list is asked for bodies
}

// App is the handler of the routes a session's key reaches, and the projects.
type App struct {
	http.Handler
	Catalog func(context.Context) (catalog.Catalog, error) // the published catalog; a test sets its own
	// Unschedule and Unwatch end what would wake a stopped project's agent: its timers, and its maker's wish to hear of its stop.
	Unschedule, Unwatch func(agent string) error

	ctx context.Context
	h   *harness.Harness
	dir string

	mu       sync.Mutex // the projects and every write to a store
	projects map[string]Project

	cmu      sync.Mutex
	cat      catalog.Catalog
	catAt    time.Time
	listed   []Model
	listedAt time.Time
	served   []api.ProviderInfo  // what listed was made for
	ids      map[string][]string // the last list each custom provider gave
}

// New loads the projects in dir and is the app. An agent of a project
// reaches, with its session's key:
//
//	GET    /                the agent's project                            -> Project
//	PUT    /status          {"status","line"}                              -> Project
//	PUT    /name            {"name"}; only the orchestrator                -> Project
//	GET    /models          -> [Model]
//	GET    /conversation    ?before=<session>.<n>; the user and the            -> text
//	                        orchestrator, newest 10,000 tokens
//	GET    /files/          ?prefix=                                       -> [File]
//	GET    /files/{name}    -> the file
//	PUT    /files/{name}    the file as the body                           -> 204
//	DELETE /files/{name}    -> 204
func New(ctx context.Context, h *harness.Harness, dir string) (*App, error) {
	a := &App{Catalog: catalog.Fetch, ctx: ctx, h: h, dir: dir, projects: map[string]Project{}, ids: map[string][]string{}}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		var p Project
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err == nil {
			err = json.Unmarshal(b, &p)
		}
		if err == nil && p.ID != id {
			err = fmt.Errorf("it holds project %q", p.ID)
		}
		if err != nil {
			return nil, fmt.Errorf("project: %s: %w", e.Name(), err)
		}
		a.projects[id] = p
	}
	mux := http.NewServeMux()
	// mine is a route for the project the calling agent is in.
	mine := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, p Project, agent string) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			agent := r.Header.Get("X-Mainplane-Agent")
			p, ok := a.of(agent)
			if !ok {
				http.Error(w, "agent "+agent+" is in no project: a project's agents are its orchestrator and the agents made under it", http.StatusNotFound)
				return
			}
			answer(w, fn(w, r, p, agent))
		})
	}
	mine("GET /{$}", func(w http.ResponseWriter, r *http.Request, p Project, _ string) error { return reply(w, p) })
	mine("PUT /status", func(w http.ResponseWriter, r *http.Request, p Project, agent string) error {
		return a.status(w, r, p.ID, "Agent "+agent, harness.AgentVia+agent, agent)
	})
	mine("PUT /name", func(w http.ResponseWriter, r *http.Request, p Project, agent string) error {
		if agent != p.Orchestrator {
			http.Error(w, "only the orchestrator "+p.Orchestrator+" renames project "+p.ID, http.StatusForbidden)
			return nil
		}
		return a.rename(w, r, p.ID, "Agent "+agent, harness.AgentVia+agent, agent)
	})
	mux.HandleFunc("GET /models", a.models)
	mine("GET /conversation", func(w http.ResponseWriter, r *http.Request, p Project, _ string) error {
		return a.conversation(w, r, p)
	})
	mine("GET /files/{name...}", func(w http.ResponseWriter, r *http.Request, p Project, _ string) error { return a.get(w, r, p.ID) })
	mine("PUT /files/{name...}", func(w http.ResponseWriter, r *http.Request, p Project, _ string) error { return a.put(w, r, p.ID) })
	mine("DELETE /files/{name...}", func(w http.ResponseWriter, r *http.Request, p Project, _ string) error {
		return a.write(w, p.ID, r.PathValue("name"), nil)
	})
	a.Handler = mux
	return a, nil
}

// Routes adds what a full key may ask about projects:
//
//	POST   /projects                  {"name","note","config","apps"}; ?via= who makes it.   -> Project
//	                                  makes the orchestrator agent from config with apps
//	                                  and the ones every orchestrator has, saves the project
//	                                  open, and posts the orchestrator its first message.
//	                                  What config leaves out comes from its model's preset
//	GET    /projects                  -> [Project and "working": an agent of it is stepping]
//	GET    /projects/{id}/agents      -> [Member]: the orchestrator, then the agents under it
//	PUT    /projects/{id}/status      {"status","line"}; ?via= required. the orchestrator    -> Project
//	                                  reads a note of it at its next step, and is not woken
//	PUT    /projects/{id}/name        {"name"}; ?via= required. the orchestrator reads a note of it -> Project
//	PUT    /projects/{id}/avatar      {"color","monogram"}; empty resets each to its default -> Project
//	GET    /projects/{id}/usage       -> Usage: cost and tokens, by agent and by model
//	DELETE /projects/{id}             ?via= required. ?agents=1 deletes its agents too       -> 204
//	POST   /projects/{id}/stop        ?via= required. stops every agent of it, ends their    -> 204
//	                                  timers and stop notices: only a post wakes one again
//	GET    /projects/{id}/files/      ?prefix= ?bodies=1 for those of the small data files too   -> [File]
//	GET    /projects/{id}/files/{name} -> the file
//	PUT    /projects/{id}/files/{name} the file, whole                                       -> 204
//	DELETE /projects/{id}/files/{name}                                                       -> 204
//	GET    /models                    -> [Model]
//	GET    /catalog/providers         -> [Offer]: the providers to connect
func (a *App) Routes(mux *http.ServeMux) {
	handle := func(pattern string, fn func(w http.ResponseWriter, r *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { answer(w, fn(w, r)) })
	}
	// one is a route on a project there is.
	one := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, p Project) error) {
		handle(pattern, func(w http.ResponseWriter, r *http.Request) error {
			a.mu.Lock()
			p, ok := a.projects[r.PathValue("id")]
			a.mu.Unlock()
			if !ok {
				return fmt.Errorf("%w: no project %q", fs.ErrNotExist, r.PathValue("id"))
			}
			return fn(w, r, p)
		})
	}
	handle("POST /projects", a.create)
	handle("GET /projects", a.list)
	mux.HandleFunc("GET /models", a.models)
	handle("GET /catalog/providers", a.offers)
	one("GET /projects/{id}/agents", func(w http.ResponseWriter, r *http.Request, p Project) error {
		return reply(w, a.agents(p))
	})
	one("PUT /projects/{id}/status", func(w http.ResponseWriter, r *http.Request, p Project) error {
		via := r.URL.Query().Get("via")
		if via == "" {
			return errors.New("?via= names who is acting")
		}
		return a.status(w, r, p.ID, "The user", via, "")
	})
	one("PUT /projects/{id}/name", func(w http.ResponseWriter, r *http.Request, p Project) error {
		via := r.URL.Query().Get("via")
		if via == "" {
			return errors.New("?via= names who is acting")
		}
		return a.rename(w, r, p.ID, "The user", via, "")
	})
	one("GET /projects/{id}/usage", a.usage)
	one("PUT /projects/{id}/avatar", func(w http.ResponseWriter, r *http.Request, p Project) error {
		return a.avatar(w, r, p.ID)
	})
	one("DELETE /projects/{id}", a.remove)
	one("POST /projects/{id}/stop", a.stop)
	one("GET /projects/{id}/files/{name...}", func(w http.ResponseWriter, r *http.Request, p Project) error { return a.get(w, r, p.ID) })
	one("PUT /projects/{id}/files/{name...}", func(w http.ResponseWriter, r *http.Request, p Project) error { return a.put(w, r, p.ID) })
	one("DELETE /projects/{id}/files/{name...}", func(w http.ResponseWriter, r *http.Request, p Project) error {
		return a.write(w, p.ID, r.PathValue("name"), nil)
	})
}

// answer is a route's error in the harness's words: 404 for what is not
// there, 413 for what does not fit, else the caller's to fix.
func answer(w http.ResponseWriter, err error) {
	var big *http.MaxBytesError
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, harness.ErrNoAgent):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.As(err, &big), errors.Is(err, errFull):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

func reply(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(v)
}

// save writes the project's file whole, as a temporary file renamed over
// it, then makes memory agree. The caller holds mu.
func (a *App) save(p Project) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(a.dir, p.ID+".json")
	if err := os.WriteFile(file+".tmp", b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(file+".tmp", file); err != nil {
		return err
	}
	a.projects[p.ID] = p
	return nil
}

// of is the project an agent is in: the one it orchestrates, or the one of
// the agent that made it, and so on up.
func (a *App) of(agent string) (Project, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for range depth {
		for _, p := range a.projects {
			if p.Orchestrator == agent {
				return p, true
			}
		}
		made, err := a.h.Agent(agent)
		maker, ok := strings.CutPrefix(made.Via, harness.AgentVia)
		if err != nil || !ok {
			break
		}
		agent = maker
	}
	return Project{}, false
}

// members is every agent by the project it is in, the orchestrator first.
func (a *App) members() map[string][]api.Agent {
	all := a.h.AllAgents()
	slices.SortFunc(all, func(x, y api.Agent) int { return x.Created.Compare(y.Created) })
	out := map[string][]api.Agent{}
	for _, g := range all {
		if p, ok := a.of(g.ID); ok {
			out[p.ID] = append(out[p.ID], g)
		}
	}
	return out
}

// Member is an agent as a list of a project's agents shows it: not its
// config or instructions, which are most of an AgentInfo's bytes.
type Member struct {
	ID       string           `json:"id"`
	Name     string           `json:"name,omitempty"`
	Model    string           `json:"model"`
	Status   statefile.Status `json:"status"`
	Updated  time.Time        `json:"updated"`
	Sessions []string         `json:"sessions"`
}

func (a *App) agents(p Project) []Member {
	out := []Member{}
	for _, g := range a.members()[p.ID] {
		if i, err := a.h.AgentInfo(g.ID); err == nil {
			out = append(out, Member{i.ID, i.Name, i.Config.Model, i.Status, i.Updated, i.Sessions})
		}
	}
	return out
}

func (a *App) list(w http.ResponseWriter, r *http.Request) error {
	type listed struct {
		Project
		Working bool `json:"working"`
	}
	members := a.members()
	a.mu.Lock()
	out := make([]listed, 0, len(a.projects))
	for _, p := range a.projects {
		out = append(out, listed{p, slices.ContainsFunc(members[p.ID], a.h.Working)})
	}
	a.mu.Unlock()
	slices.SortFunc(out, func(x, y listed) int { return y.Updated.Compare(x.Updated) })
	return reply(w, out)
}

func (a *App) create(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name   string           `json:"name"`
		Note   string           `json:"note"`
		Config *api.AgentConfig `json:"config"`
		Apps   []string         `json:"apps"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, harness.MaxPost)).Decode(&in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Name) == "" || in.Config == nil {
		return errors.New(`the body is {"name","note","config","apps"}: a project has a name, and a config for its orchestrator`)
	}
	// What the config leaves out comes from its model's preset, as an
	// orchestrate create fills it: a config may name only its model.
	if c := in.Config; c.ContextLimit == 0 || c.Tools == "" || c.Input == nil || c.Params == nil {
		p, ok, err := a.Preset(r.Context(), c.Model)
		if err != nil {
			return err
		}
		if ok {
			c.ContextLimit, c.Tools, c.Preset = cmp.Or(c.ContextLimit, p.ContextLimit), cmp.Or(c.Tools, p.Tools), cmp.Or(c.Preset, p.Preset)
			if c.Input == nil {
				c.Input = p.Input
			}
			if c.Params == nil {
				c.Params = p.Params
			}
		}
	}
	by := r.URL.Query().Get("via")
	var text bytes.Buffer
	if err := first.Execute(&text, map[string]any{"Name": in.Name, "Note": in.Note, "Models": a.connected(r.Context())}); err != nil {
		return err
	}
	g, err := a.h.CreateAgent(a.ctx, api.AgentCreate{Name: in.Name, Config: in.Config, Apps: append(in.Apps, required...)}, by)
	if err != nil {
		return err
	}
	p := Project{ID: statefile.NewID(), Name: in.Name, Orchestrator: g.ID, Status: Open, Line: settingUp, Updated: time.Now().UTC().Truncate(time.Millisecond)}
	a.mu.Lock()
	err = os.MkdirAll(filepath.Join(a.dir, p.ID), 0o755)
	if err == nil {
		err = os.WriteFile(filepath.Join(a.dir, p.ID, index), dashboard, 0o644)
	}
	if err == nil {
		err = a.save(p)
	}
	a.mu.Unlock()
	if err == nil {
		_, _, err = a.h.PostAgent(a.ctx, g.ID, via, "", []harness.Part{{Type: "text/plain", Body: text.Bytes()}})
	}
	if err != nil {
		// The caller is told the create failed and may try again: nothing of
		// this try stays.
		if undo := errors.Join(a.drop(p.ID), a.h.DeleteAgent(a.ctx, g.ID, by), a.h.Delete(a.ctx, g.Sessions[0], by)); undo != nil {
			log.Printf("project: undoing the create of %s: %v", p.ID, undo)
		}
		return err
	}
	return reply(w, p)
}

// drop removes the project's store, then its file, then the project: one
// that could not all be removed is still there to remove again.
func (a *App) drop(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(a.dir, id)); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(a.dir, id+".json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	delete(a.projects, id)
	return nil
}

func (a *App) remove(w http.ResponseWriter, r *http.Request, p Project) error {
	by := r.URL.Query().Get("via")
	if by == "" {
		return errors.New("?via= names who is acting")
	}
	if r.URL.Query().Get("agents") == "1" {
		// The last made first, and the project last: when one fails the rest
		// are still found by who made them, and the delete can be asked again.
		// Then again, for the agents the orchestrator made meanwhile, until
		// there are none: a deleted agent makes no more.
		for members := a.members()[p.ID]; len(members) > 0; members = a.members()[p.ID] {
			for _, g := range slices.Backward(members) {
				if err := a.h.DeleteAgent(r.Context(), g.ID, by); err != nil && !errors.Is(err, harness.ErrNoAgent) {
					return err
				}
			}
		}
	}
	if err := a.drop(p.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// stop is the emergency stop of a project. First nothing is left to wake its
// agents (timers, and the notice to a maker that its agent stopped), then each
// stops, the last made first and the orchestrator last. Then again for the
// agents made meanwhile, and for those whose live session rolled over to a new
// one, until there are none.
func (a *App) stop(w http.ResponseWriter, r *http.Request, p Project) error {
	by := r.URL.Query().Get("via")
	if by == "" {
		return errors.New("?via= names who is acting")
	}
	done := map[string]bool{}
	for {
		members := slices.DeleteFunc(a.members()[p.ID], func(g api.Agent) bool { return done[g.Live()] })
		if len(members) == 0 {
			break
		}
		for _, g := range members {
			if err := errors.Join(a.Unschedule(g.ID), a.Unwatch(g.ID)); err != nil {
				return err
			}
		}
		for _, g := range slices.Backward(members) {
			if err := a.h.StopAgent(r.Context(), g, by); err != nil {
				return err
			}
			done[g.Live()] = true
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// status sets the project's status and line. When someone other than the
// orchestrator did, the orchestrator's live session gets a note of it, which
// does not wake it. who is the setter as the note names it, by its via,
// agent its id when it is an agent.
func (a *App) status(w http.ResponseWriter, r *http.Request, id, who, by, agent string) error {
	var in struct{ Status, Line string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, harness.MaxPost)).Decode(&in); err != nil {
		return err
	}
	if !slices.Contains([]string{Open, Waiting, Closed}, in.Status) {
		return fmt.Errorf("status %q: it is %s (the user should look), %s (on something outside) or %s (nothing needs the user)", in.Status, Open, Waiting, Closed)
	}
	if in.Line = strings.TrimSpace(in.Line); utf8.RuneCountInString(in.Line) > maxLine || strings.ContainsAny(in.Line, "\r\n") {
		return fmt.Errorf("line: one line of at most %d characters, as a sidebar shows it under the project's name", maxLine)
	}
	a.mu.Lock()
	p, ok := a.projects[id]
	var err error
	if !ok {
		err = fmt.Errorf("%w: no project %q", fs.ErrNotExist, id)
	} else {
		p.Status, p.Line, p.Updated = in.Status, in.Line, time.Now().UTC().Truncate(time.Millisecond)
		err = a.save(p)
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if agent != p.Orchestrator {
		if err := a.h.NoteAgent(p.Orchestrator, by, "project", fmt.Sprintf(changed, who, p.Name, p.Status, p.Line)); err != nil && !errors.Is(err, harness.ErrNoAgent) {
			return err
		}
	}
	return reply(w, p)
}

// rename names the project. Its orchestrator keeps its own name: a connector
// renames it too if it wants them alike. When someone other than the
// orchestrator did, the orchestrator reads a note of it. who, by and agent
// are as for status.
func (a *App) rename(w http.ResponseWriter, r *http.Request, id, who, by, agent string) error {
	var in struct{ Name string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, harness.MaxPost)).Decode(&in); err != nil {
		return err
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" {
		return errors.New("a name is required")
	} else if err := harness.CheckName(in.Name); err != nil {
		return err
	}
	a.mu.Lock()
	cur, ok := a.projects[id]
	var err error
	old := ""
	if !ok {
		err = fmt.Errorf("%w: no project %q", fs.ErrNotExist, id)
	} else {
		old, cur.Name = cur.Name, in.Name
		err = a.save(cur)
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if agent != cur.Orchestrator {
		if err := a.h.NoteAgent(cur.Orchestrator, by, "project", fmt.Sprintf(renamed, who, old, cur.Name)); err != nil && !errors.Is(err, harness.ErrNoAgent) {
			return err
		}
	}
	return reply(w, cur)
}

// avatar sets the project's color token and monogram. Either may be empty to
// return to the default chosen from the project's id and name.
func (a *App) avatar(w http.ResponseWriter, r *http.Request, id string) error {
	var in struct{ Color, Monogram string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, harness.MaxPost)).Decode(&in); err != nil {
		return err
	}
	if in.Color != "" && !slices.Contains(Colors, in.Color) {
		return fmt.Errorf("color %q: it is one of %s, or empty for the default", in.Color, strings.Join(Colors, ", "))
	}
	if strings.ContainsAny(in.Monogram, "\r\n") {
		return fmt.Errorf("monogram: at most %d characters on one line", maxMonogram)
	}
	in.Monogram = strings.TrimSpace(in.Monogram)
	if utf8.RuneCountInString(in.Monogram) > maxMonogram {
		return fmt.Errorf("monogram: at most %d characters on one line", maxMonogram)
	}
	a.mu.Lock()
	p, ok := a.projects[id]
	var err error
	if !ok {
		err = fmt.Errorf("%w: no project %q", fs.ErrNotExist, id)
	} else {
		p.Color, p.Monogram = in.Color, in.Monogram
		err = a.save(p)
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	return reply(w, p)
}

// get serves one file of the project's store, or with no name the list of
// the files whose names start with ?prefix=.
func (a *App) get(w http.ResponseWriter, r *http.Request, id string) error {
	name, root := r.PathValue("name"), filepath.Join(a.dir, id)
	if name == "" {
		files, err := list(root, r.URL.Query().Get("prefix"), r.URL.Query().Has("bodies"))
		if err != nil {
			return err
		}
		return reply(w, files)
	}
	if !fileName.MatchString(name) || !fs.ValidPath(name) {
		return fmt.Errorf("%w: no file %q", fs.ErrNotExist, name)
	}
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Errorf("%w: no file %q", fs.ErrNotExist, name)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return fmt.Errorf("%w: no file %q", fs.ErrNotExist, name)
	}
	w.Header().Set("Content-Security-Policy", Sandbox)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache") // asked again each time, and answered 304 when it is the same
	// With v, the version a list showed, it is kept: another version is another URL. Kept for the key that read it.
	if r.URL.Query().Has("v") {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Header().Add("Vary", "Authorization")
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
	return nil
}

// list is the files under root whose names start with prefix, by name, and
// with bodies what is in the small ones that are not pictures.
func list(root, prefix string, bodies bool) ([]File, error) {
	out := []File{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if name := filepath.ToSlash(rel); strings.HasPrefix(name, prefix) && fileName.MatchString(name) { // a write under way has a name no file has
			i, err := d.Info()
			if err != nil {
				return err
			}
			f := File{Name: name, Size: i.Size(), Modified: i.ModTime().UTC()}
			if bodies && f.Size <= inline && !strings.HasPrefix(mime.TypeByExtension(filepath.Ext(name)), "image/") {
				if f.Body, err = os.ReadFile(p); err != nil {
					return err
				}
			}
			out = append(out, f)
		}
		return nil
	})
	return out, err
}

func (a *App) put(w http.ResponseWriter, r *http.Request, id string) error {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFile))
	if err != nil {
		return fmt.Errorf("a file of the store is at most %d MiB: %w", maxFile>>20, err)
	}
	return a.write(w, id, r.PathValue("name"), b)
}

// errFull is a write the project's store has no room for.
var errFull = fmt.Errorf("the project's store holds at most %d MiB: delete files, or keep large ones on a worker and link to them", maxStore>>20)

// write puts body in the store under name, whole or not at all, or with no
// body removes the file. One write at a time, so the store's size is checked
// against what is there.
func (a *App) write(w http.ResponseWriter, id, name string, body []byte) error {
	if !fileName.MatchString(name) || !fs.ValidPath(name) {
		return fmt.Errorf("file name %q: path segments of letters, digits, dot, dash and underscore, such as cards/0001.json", name)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.projects[id]
	if !ok {
		return fmt.Errorf("%w: no project %q", fs.ErrNotExist, id)
	}
	root := filepath.Join(a.dir, id)
	file := filepath.Join(root, filepath.FromSlash(name))
	if body == nil {
		if st, err := os.Stat(file); err != nil || st.IsDir() {
			return fmt.Errorf("%w: no file %q", fs.ErrNotExist, name)
		}
	} else {
		files, err := list(root, "", false)
		if err != nil {
			return err
		}
		size := int64(len(body))
		for _, f := range files {
			if f.Name != name {
				size += f.Size
			}
		}
		if size > maxStore {
			return errFull
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file+"~", body, 0o644); err != nil {
			return err
		}
	}
	// The count goes up before the file changes: a write that then fails
	// costs a reader one list, and no change is ever left uncounted.
	p.Counter++
	if err := a.save(p); err != nil {
		_ = os.Remove(file + "~") // there is none when the write is a delete
		return err
	}
	if body == nil {
		if err := os.Remove(file); err != nil {
			return err
		}
	} else if err := os.Rename(file+"~", file); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// presets is the models an agent of this harness can run on: the catalog's
// presets whose provider the harness serves, in the catalog's order, then
// what the server of each provider the catalog does not have lists itself,
// such as a local one. The catalog is fetched at most once in catalogAge;
// when a fetch fails the one before it is used. The servers are asked at
// once, and one that does not answer in modelsWait adds the list it gave
// last, so one slow answer does not empty the models. The answer is used
// for modelsAge.
func (a *App) presets(ctx context.Context) ([]Model, error) {
	a.cmu.Lock()
	defer a.cmu.Unlock()
	served, err := a.h.ProviderInfos()
	if err != nil {
		return nil, err
	}
	// A provider connected or disconnected shows at once.
	if a.listed != nil && time.Since(a.listedAt) < modelsAge && slices.Equal(served, a.served) {
		return a.listed, nil
	}
	if err := a.fetch(ctx); err != nil {
		return nil, err
	}
	out := []Model{}
	for _, id := range a.cat.Groups[catalog.SelfHosted] {
		if p := a.cat.Presets[id]; slices.ContainsFunc(served, func(s api.ProviderInfo) bool { return s.Name == p.Provider }) {
			out = append(out, Model{id, p.Name, a.cat.Providers[p.Provider].Name, statefile.Conf{Model: p.Provider + "/" + p.Model, Tools: p.Tools, ContextLimit: p.ContextLimit, Input: p.Input, Params: p.Params, Preset: id}, p.Settings})
		}
	}
	ctx, cancel := context.WithTimeout(ctx, modelsWait)
	defer cancel()
	lists := make([][]string, len(served))
	var wg sync.WaitGroup
	for i, s := range served {
		if _, known := a.cat.Providers[s.Name]; known || s.Shape != "openai-chat" {
			continue
		}
		last := a.ids[s.Name]
		wg.Go(func() {
			ids, err := a.h.Models(ctx, s.Name)
			if err != nil {
				log.Printf("project: the models of %s: %v", s.Name, err)
				ids = last
			}
			lists[i] = ids
		})
	}
	wg.Wait()
	for i, s := range served {
		a.ids[s.Name] = lists[i]
		for _, id := range lists[i] {
			model := s.Name + "/" + id
			out = append(out, Model{model, id, "Custom", statefile.Conf{Model: model, Tools: "default", ContextLimit: cmp.Or(s.ContextLimit, catalog.CustomLimit), Input: []string{}}, nil})
		}
	}
	a.listed, a.listedAt, a.served = out, time.Now(), served
	return out, nil
}

// fetch makes a.cat the catalog, fetched at most once in catalogAge; when a
// fetch fails the one before it is used. The caller holds cmu.
func (a *App) fetch(ctx context.Context) error {
	if time.Since(a.catAt) <= catalogAge {
		return nil
	}
	c, err := a.Catalog(ctx)
	if err != nil && a.catAt.IsZero() {
		return fmt.Errorf("catalog: %w", err)
	}
	if err == nil {
		a.cat, a.catAt = c, time.Now()
	}
	return nil
}

// Usage is what a project's agents have used: in USD at the catalog's list
// price of each session's model today, and in tokens. A session's model is
// priced, on a subscription (its use counts against a plan, not per token),
// or has no price, such as a local model. Cost is of the priced ones. Plan and
// List are of the ones on a subscription, and never part of Cost. A deleted
// session is not counted.
type Usage struct {
	Cost   float64         `json:"cost"`
	Plan   float64         `json:"plan"`
	List   float64         `json:"list"`
	Tokens statefile.Usage `json:"tokens"`
	Since  time.Time       `json:"since,omitzero"` // its oldest session's start
	Agents []Spend         `json:"agents"`         // the orchestrator, then the agents under it
	Models []Spend         `json:"models"`         // most cost first, then most plan, then most tokens
}

// Spend is one agent's or one model's part. Billing is "tokens",
// "subscription" or "none"; an agent's is "tokens" when any of its sessions
// is priced, else "subscription" when any is on one.
type Spend struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Provider string          `json:"provider,omitempty"` // a model's
	Billing  string          `json:"billing"`
	Cost     float64         `json:"cost"`
	Plan     float64         `json:"plan"` // an estimate of what a subscription's use takes up of its plan's fee; 0 when the catalog has none
	List     float64         `json:"list"` // what the use in Plan costs on the API
	Tokens   statefile.Usage `json:"tokens"`
}

// plans are the shapes of the providers a subscription pays for.
var plans = []string{"chatgpt", "claude-code", "xai-oauth"}

func (a *App) usage(w http.ResponseWriter, r *http.Request, p Project) error {
	a.cmu.Lock()
	err := a.fetch(r.Context())
	cat := a.cat
	a.cmu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway) // as models does
		return nil
	}
	infos, err := a.h.List()
	if err != nil {
		return err
	}
	byID := map[string]api.Info{}
	for _, i := range infos {
		byID[i.ID] = i
	}
	add := func(s *Spend, x Spend) {
		s.Cost += x.Cost
		s.Plan += x.Plan
		s.List += x.List
		s.Tokens.Add(x.Tokens)
		if s.Billing != "tokens" && x.Billing != "none" {
			s.Billing = x.Billing
		}
	}
	out := Usage{Agents: []Spend{}, Models: []Spend{}}
	total := Spend{}
	models := map[string]*Spend{}
	for _, g := range a.members()[p.ID] {
		ag := Spend{ID: g.ID, Name: cmp.Or(g.Name, g.ID), Billing: "none"}
		for _, id := range g.Sessions {
			i, ok := byID[id]
			if !ok {
				continue
			}
			if out.Since.IsZero() || i.Created.Before(out.Since) {
				out.Since = i.Created
			}
			prov, _, _ := strings.Cut(i.Config.Model, "/")
			spent := price(cat, i)
			m := models[i.Config.Model]
			if m == nil {
				m = &Spend{ID: i.Config.Model, Name: spent.Name, Provider: cmp.Or(cat.Providers[prov].Name, prov), Billing: "none"}
				models[i.Config.Model] = m
			}
			add(m, spent)
			add(&ag, spent)
			add(&total, spent)
		}
		out.Agents = append(out.Agents, ag)
	}
	out.Cost, out.Plan, out.List, out.Tokens = total.Cost, total.Plan, total.List, total.Tokens
	for _, m := range models {
		out.Models = append(out.Models, *m)
	}
	sum := func(u statefile.Usage) int { return u.Input + u.Output + u.CacheRead + u.CacheWrite }
	slices.SortFunc(out.Models, func(x, y Spend) int {
		return cmp.Or(cmp.Compare(y.Cost, x.Cost), cmp.Compare(y.Plan, x.Plan), cmp.Compare(sum(y.Tokens), sum(x.Tokens)), strings.Compare(x.ID, y.ID))
	})
	return reply(w, out)
}

// price is what a session used of its model, at the catalog's prices.
func price(cat catalog.Catalog, i api.Info) Spend {
	c := i.Config
	prov, name, _ := strings.Cut(c.Model, "/")
	s := Spend{Name: name, Billing: "none", Tokens: i.Usage}
	// a config's preset only names it: it prices the session only when it is of the session's model
	pr, priced := cat.Presets[c.Preset]
	if !priced || pr.Provider+"/"+pr.Model != c.Model {
		pr, priced = cat.Presets[c.Model]
	}
	if priced {
		s.Name = pr.Name
	}
	switch {
	case slices.Contains(plans, cat.Providers[prov].Shape):
		s.Billing, s.Plan, s.List = "subscription", pr.PlanCost.Of(i.Usage, i.Long), pr.ListCost.Of(i.Usage, i.Long)
	case priced && pr.Cost.Rates != catalog.Rates{}:
		s.Billing, s.Cost = "tokens", pr.Cost.Of(i.Usage, i.Long)
	}
	return s
}

func (a *App) models(w http.ResponseWriter, r *http.Request) {
	ms, err := a.presets(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	_ = reply(w, ms)
}

// Offer is a catalog provider the user can connect, as Settings offers it:
// a group once, under its section. Keyed is each provider its key or
// sign-in is set on. SignIn is a subscription's sign-in in place of a key.
type Offer struct {
	ID      string                      `json:"id"`
	Name    string                      `json:"name"`
	Section string                      `json:"section"`
	SignIn  bool                        `json:"sign_in,omitempty"`
	Keyed   map[string]catalog.Provider `json:"keyed"`
}

// offers is the catalog's providers to connect, in the terminal app's order.
func (a *App) offers(w http.ResponseWriter, r *http.Request) error {
	a.cmu.Lock()
	err := a.fetch(r.Context())
	cat := a.cat
	a.cmu.Unlock()
	if err != nil {
		return err
	}
	out := []Offer{}
	for _, o := range cat.Offered() {
		p := cat.Providers[o.ID]
		keyed := map[string]catalog.Provider{}
		for _, k := range cat.Keyed(o.ID) {
			keyed[k] = cat.Providers[k]
		}
		out = append(out, Offer{o.ID, p.Name, o.Section, slices.Contains(plans, p.Shape), keyed})
	}
	return reply(w, out)
}

// Preset is the config the models list has for model, a "provider/model":
// what a config that names only its model is filled from. False when the
// harness serves no such model.
func (a *App) Preset(ctx context.Context, model string) (statefile.Conf, bool, error) {
	ms, err := a.presets(ctx)
	if err != nil {
		return statefile.Conf{}, false, err
	}
	i := slices.IndexFunc(ms, func(m Model) bool { return m.Config.Model == model })
	if i < 0 {
		return statefile.Conf{}, false, nil
	}
	return ms[i].Config, true, nil
}

// connected is the models as the first message lists them.
func (a *App) connected(ctx context.Context) string {
	ms, err := a.presets(ctx)
	if err != nil || len(ms) == 0 {
		return "unknown; ask the user"
	}
	ids := make([]string, len(ms))
	for i, m := range ms {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ")
}
