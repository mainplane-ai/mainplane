package apps

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/apps/project"
	"github.com/mainplane-ai/mainplane/pkg/apps/schedule"
	"github.com/mainplane-ai/mainplane/pkg/auth"
	"github.com/mainplane-ai/mainplane/pkg/catalog"
	"github.com/mainplane-ai/mainplane/pkg/harness"
	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// TestMain is also the daemon app of the tests: the manager runs this
// binary with a proxy secret, and it serves what it was given, or with a
// mode is a daemon of the tree tests.
func TestMain(m *testing.M) {
	if os.Getenv("MAINPLANE_PROXY_SECRET") != "" {
		if len(os.Args) > 1 {
			treeDaemon(os.Args[1])
			return
		}
		serveDaemon()
		return
	}
	os.Exit(m.Run())
}

// serveDaemon answers /env with its environment and the caller the harness
// named, and /post/<agent> and /list by calling the harness with its key.
func serveDaemon() {
	call := func(w http.ResponseWriter, method, path string) {
		req, _ := http.NewRequest(method, os.Getenv("MAINPLANE_URL")+path, strings.NewReader("from the app"))
		req.Header.Set("Authorization", "Bearer "+os.Getenv("MAINPLANE_APP_KEY"))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}
	_ = http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get(proxyHeader) != os.Getenv("MAINPLANE_PROXY_SECRET"):
			http.Error(w, "not the harness", http.StatusForbidden)
		case r.URL.Path == "/env":
			_ = json.NewEncoder(w).Encode(map[string]string{"agent": r.Header.Get(agentHeader), "key": os.Getenv("MAINPLANE_APP_KEY"), "K": os.Getenv("K"), "data": os.Getenv("DATA_DIR"), "environ": strings.Join(os.Environ(), "\n")})
		case strings.HasPrefix(r.URL.Path, "/post/"):
			call(w, http.MethodPost, "/agents/"+strings.TrimPrefix(r.URL.Path, "/post/")+"/records?via=spoofed")
		case r.URL.Path == "/list":
			call(w, http.MethodGet, "/agents")
		case r.URL.Path == "/sessions":
			call(w, http.MethodGet, "/sessions")
		}
	}))
}

type rig struct {
	t   *testing.T
	h   *harness.Harness
	m   *Manager
	k   ed25519.PrivateKey
	dir string
	url string
}

// newRig is a harness with a model that answers "ok" to every step, its
// apps, and the front door on a loopback port. The full key is "full".
func newRig(t *testing.T) *rig {
	t.Setenv("PROVIDER_KEY", "never an app's")
	t.Setenv("LANG", "C.UTF-8") // a daemon's on Unix, set here or not
	// The folder is made before the manager, so at the end the daemons have
	// ended before their folders go: Windows removes none in use.
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	_, k, _ := ed25519.GenerateKey(nil)
	p := provider.Anthropic("", "k")
	p.Run = func(ctx context.Context, body []byte, cache *provider.Cache, emit func(statefile.Record), live provider.Live) (statefile.Header, error) {
		emit(statefile.Record{Header: statefile.Header{Kind: statefile.Text, Type: "text/plain"}, Body: []byte("ok")})
		return statefile.Header{Stop: "end_turn", Usage: &statefile.Usage{Input: 10}}, nil
	}
	h := &harness.Harness{
		Sessions:  statefile.Sessions{Dir: filepath.Join(dir, "sessions")},
		Providers: map[string][]harness.Account{"fake": {{ID: "0000000a", Provider: p}}},
		Workers:   harness.NewPool(func(string) worker.Desired { return worker.Desired{} }, func(string) string { return "" }),
		Prompt:    func() ([]string, error) { return nil, nil },
		Agents:    filepath.Join(dir, "agents"),
	}
	if err := os.MkdirAll(h.Sessions.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := h.LoadAgents(); err != nil {
		t.Fatal(err)
	}
	var front http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { front.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	m, err := New(ctx, h, dir, k, "hk", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	routes := http.NewServeMux()
	routes.Handle("/", harness.Handler(ctx, h))
	routes.HandleFunc("GET /web/ds/", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ds "+r.URL.Path) }) // as the server mounts web's
	m.Routes(routes)
	front = m.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer full" {
			http.Error(w, "api key refused", http.StatusUnauthorized)
			return
		}
		routes.ServeHTTP(w, r)
	}), routes)
	return &rig{t, h, m, k, dir, srv.URL}
}

// project is a new project, its orchestrator's first step over.
func (r *rig) project() project.Project {
	r.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": "Kimi evals", "note": "compare kimi", "config": conf("w1"), "apps": []string{"message"}})
	var p project.Project
	if err := json.Unmarshal([]byte(r.want(200, "full", "POST", "/projects?via=web", string(body))), &p); err != nil || p.Status != project.Open || p.Line == "" {
		r.t.Fatalf("create: %+v %v", p, err)
	}
	r.settled(p.Orchestrator)
	return p
}

// under is an agent that the agent of key makes, with the apps to make more.
func (r *rig) under(key string) api.Agent {
	r.t.Helper()
	time.Sleep(2 * time.Millisecond) // an agent's time is to the millisecond, and a project lists its agents oldest first
	var v struct{ ID string }
	_ = json.Unmarshal([]byte(r.want(200, key, "POST", "/apps/orchestrate/agents", `{"apps":["orchestrate","project"]}`)), &v)
	a, err := r.h.Agent(v.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

func conf(workers ...string) *api.AgentConfig {
	c := &api.AgentConfig{Conf: statefile.Conf{Model: "fake/m1", ContextLimit: 1000, Workers: []statefile.Worker{}}}
	for _, w := range workers {
		c.Workers = append(c.Workers, statefile.Worker{Name: w})
	}
	return c
}

func (r *rig) agent(c *api.AgentConfig, apps ...string) api.Agent {
	r.t.Helper()
	a, err := r.h.CreateAgent(context.Background(), api.AgentCreate{Config: c, Apps: apps}, "test")
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

// key is the session key a worker of the agent's live session holds.
func (r *rig) key(a api.Agent) string {
	return auth.Sign(r.k, auth.Session, "hk", a.Sessions[len(a.Sessions)-1])
}

// do is one request with a bearer key: the status and the body.
func (r *rig) do(key, method, path, body string, header ...string) (int, string) {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.url+path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// want fails unless the request answers code.
func (r *rig) want(code int, key, method, path, body string, header ...string) string {
	r.t.Helper()
	got, text := r.do(key, method, path, body, header...)
	if got != code {
		r.t.Fatalf("%s %s: %d %s, want %d", method, path, got, text, code)
	}
	return text
}

// vias is the via of each message in the agent's live session.
func (r *rig) vias(id string) []string {
	r.t.Helper()
	a, err := r.h.Agent(id)
	if err != nil {
		r.t.Fatal(err)
	}
	chain, err := r.h.Sessions.Load(a.Sessions[len(a.Sessions)-1])
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, rec := range chain {
		if rec.Kind == statefile.Message {
			out = append(out, rec.Via)
		}
	}
	return out
}

// told is the body of each message via app:orchestrate in the agent's live
// session.
func (r *rig) told(id string) []string {
	r.t.Helper()
	a, err := r.h.Agent(id)
	if err != nil {
		r.t.Fatal(err)
	}
	chain, err := r.h.Sessions.Load(a.Live())
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, rec := range chain {
		if rec.Via == "app:orchestrate" {
			out = append(out, string(rec.Body))
		}
	}
	return out
}

// failOn is p, but a step whose request has word fails.
func failOn(p provider.Provider, word string) provider.Provider {
	run := p.Run
	p.Run = func(ctx context.Context, body []byte, cache *provider.Cache, emit func(statefile.Record), live provider.Live) (statefile.Header, error) {
		if !strings.Contains(string(body), word) {
			return run(ctx, body, cache, emit, live)
		}
		return statefile.Header{}, errors.New("overloaded " + strings.Repeat("x", 200))
	}
	return p
}

// settled waits for the agent's live session to end its run.
func (r *rig) settled(id string) {
	r.t.Helper()
	r.until(func() bool {
		i, err := r.h.AgentInfo(id)
		return err == nil && i.Status == statefile.StatusClosed
	})
}

func (r *rig) until(ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatal("timed out waiting")
		}
	}
}

// install writes an app's folder.
func (r *rig) install(name string, spec Spec) {
	r.t.Helper()
	dir := filepath.Join(r.dir, "apps", name)
	b, _ := json.Marshal(spec)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "skill.md"), []byte("# "+name+": a test app.\nmore\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "app.json"), b, 0o644)
}

// skey-revoke: a session's key reaches its agent's apps while the session is
// live and the agent has the app, and nothing else ever.
func TestSessionKeyRevokes(t *testing.T) {
	r := newRig(t)
	a := r.agent(conf(), "message", "schedule")
	k1 := r.key(a)
	if got := r.want(200, k1, "GET", "/skills", ""); !strings.Contains(got, `"schedule"`) || strings.Contains(got, "orchestrate") {
		t.Fatalf("skills: %s", got)
	}
	if got := r.want(200, k1, "GET", "/skills/schedule", ""); got != schedule.Skill {
		t.Fatalf("skill: %s", got)
	}
	r.want(200, k1, "GET", "/apps/schedule", "")
	r.want(403, k1, "GET", "/skills/orchestrate", "")
	r.want(403, k1, "GET", "/apps/orchestrate", "")
	r.want(403, k1, "GET", "/sessions", "")
	r.want(403, k1, "GET", "/agents/"+a.ID, "")
	r.want(403, k1, "PUT", "/secrets/K", "v")
	if got := r.want(200, k1, "GET", "/web/ds/1/mainplane.css", ""); got != "ds /web/ds/1/mainplane.css" {
		t.Fatalf("ds: %s", got)
	}
	r.want(200, "full", "GET", "/web/ds/1/mainplane.css", "")
	r.want(403, k1, "POST", "/web/ds/1/x", "")
	r.want(403, k1, "GET", "/web/abc/app.js", "")
	r.want(403, k1, "GET", "/web/ds/../../sessions", "") // the mux redirects to /sessions, which the key does not reach
	r.want(401, k1+"x", "GET", "/skills", "")
	r.want(401, "", "GET", "/skills", "")
	plain, err := r.h.Create(context.Background(), api.Create{Model: "fake/m1", ContextLimit: 1000}, "tui")
	if err != nil {
		t.Fatal(err)
	}
	r.want(403, auth.Sign(r.k, auth.Session, "hk", plain), "GET", "/skills", "")

	// the app is taken away
	r.want(204, "full", "PUT", "/agents/"+a.ID+"/apps?via=test", `["message"]`)
	r.want(403, k1, "GET", "/apps/schedule", "")
	r.want(403, k1, "GET", "/skills/schedule", "")
	r.want(200, k1, "GET", "/skills/message", "")

	// the agent moves on
	c := conf()
	c.Model, c.Account = "fake/m2", "0000000a"
	b, _ := json.Marshal(c)
	r.want(204, "full", "PUT", "/agents/"+a.ID+"/config?via=test", string(b))
	r.want(200, k1, "GET", "/skills/message", "") // an edit alone moves nothing
	r.want(200, "full", "POST", "/agents/"+a.ID+"/records?via=test", "go on", "Content-Type", "text/plain")
	r.want(403, k1, "GET", "/skills/message", "")
	r.want(403, k1, "POST", "/apps/message", `{"to":"`+a.ID+`","text":"x"}`)
	a, _ = r.h.Agent(a.ID)
	if len(a.Sessions) != 2 {
		t.Fatalf("sessions: %v", a.Sessions)
	}
	r.want(200, r.key(a), "GET", "/skills/message", "")
}

// secret-iso, the proxy, and webhooks: an app gets the secrets it names and
// the harness's word on who calls, and an outside caller gets one door.
func TestProxySecretsWebhooks(t *testing.T) {
	r := newRig(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"path": req.URL.Path, "query": req.URL.RawQuery, "h": req.Header})
	}))
	defer up.Close()
	r.install("prox", Spec{URL: up.URL + "/base", Secrets: []string{"K"}, Headers: map[string]string{"X-Api-Key": "$K"}})
	r.install("bare", Spec{URL: up.URL, Headers: map[string]string{"X-Api-Key": "$K"}, Webhooks: true})
	r.install("text", Spec{})
	a := r.agent(conf(), "prox", "bare", "text")
	key := r.key(a)
	seen := func(body string) (path string, h http.Header) {
		var v struct {
			Path string
			H    http.Header
		}
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return v.Path, v.H
	}

	if got := r.want(503, key, "GET", "/apps/prox/x", ""); !strings.Contains(got, "K") {
		t.Fatalf("missing secret not named: %s", got)
	}
	if got := r.want(200, "full", "GET", "/apps", ""); !strings.Contains(got, `"status":"missing_secrets"`) || !strings.Contains(got, `"kind":"built-in"`) {
		t.Fatalf("apps: %s", got)
	}
	const value = `s3cret=with "quotes"`
	for _, blank := range []string{"", " \n"} {
		r.want(400, "full", "PUT", "/secrets/K", blank)
	}
	if got := r.want(200, "full", "GET", "/secrets", ""); strings.TrimSpace(got) != `[]` {
		t.Fatalf("a secret with no value was kept: %s", got)
	}
	r.want(204, "full", "PUT", "/secrets/K", value)
	if got := r.want(200, "full", "GET", "/secrets", ""); strings.TrimSpace(got) != `["K"]` {
		t.Fatalf("secrets: %s", got)
	}
	if fi, err := os.Stat(filepath.Join(r.dir, ".secrets")); err != nil || fi.Mode().Perm() != 0o600 && runtime.GOOS != "windows" { // Windows has no such mode: the folder's ACL is what guards the file
		t.Fatalf(".secrets: %v %v", fi, err)
	}
	path, h := seen(r.want(200, key, "POST", "/apps/prox/echo?q=1", "{}", "X-Mainplane-Agent", "forged", "X-Mainplane-Proxy-Secret", "forged"))
	if path != "/base/echo" || h.Get("X-Api-Key") != value || h.Get(agentHeader) != a.ID || h.Get(sessHeader) != a.Sessions[0] || h.Get("Authorization") != "" || h.Get(proxyHeader) != "" {
		t.Fatalf("proxied: %s %v", path, h)
	}
	if _, h := seen(r.want(200, key, "GET", "/apps/bare", "")); h.Get("X-Api-Key") != "" {
		t.Fatalf("an app that names no secret got one: %v", h)
	}
	r.want(404, key, "GET", "/apps/text/x", "")
	if got := r.want(200, key, "GET", "/skills", ""); !strings.Contains(got, `{"name":"text","description":"a test app."}`) {
		t.Fatalf("skills: %s", got)
	}

	path, h = seen(r.want(200, "", "POST", "/webhooks/bare/events", "{}", "X-Mainplane-Agent", "forged", "Authorization", "Basic sender"))
	if path != "/webhooks/events" || h.Get(agentHeader) != "" || h.Get("Authorization") != "Basic sender" { // the sender's word to the app goes through
		t.Fatalf("webhook: %s %v", path, h)
	}
	r.want(404, "", "POST", "/webhooks/prox/events", "{}")
	r.want(404, "", "GET", "/webhooks/bare/events", "")

	r.want(204, "full", "DELETE", "/secrets/K", "")
	r.want(503, key, "GET", "/apps/prox/x", "")
}

// run daemons and akey-scope: a daemon gets its port, its secrets and no
// more; its own key only with entitlements, and that key reaches only the
// agents that have the app, under the app's name.
func TestDaemonAndAppKey(t *testing.T) {
	r := newRig(t)
	r.install("d0", Spec{Run: []string{os.Args[0]}})
	r.install("d1", Spec{Run: []string{os.Args[0]}, Secrets: []string{"K"}, Entitlements: []string{"post", "list"}})
	a, b := r.agent(conf(), "d0", "d1"), r.agent(conf(), "d0")
	key := r.key(a)
	env := func(app string) map[string]string {
		var v map[string]string
		if err := json.Unmarshal([]byte(r.want(200, key, "GET", "/apps/"+app+"/env", "")), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	r.want(503, key, "GET", "/apps/d0/env", "") // installed after the harness started: not yet run
	r.want(204, "full", "POST", "/apps/d0/start", "")
	e0 := env("d0")
	if e0["key"] != "" || e0["K"] != "" || e0["agent"] != a.ID || e0["data"] != filepath.Join(r.dir, "app-data", "d0") || strings.Contains(e0["environ"], "PROVIDER_KEY") {
		t.Fatalf("d0: %v", e0)
	}
	// of the harness's environment a daemon has the names in inherit that are set, and no other
	for _, n := range inherit {
		if v, ok := os.LookupEnv(n); ok && !strings.Contains("\n"+e0["environ"]+"\n", "\n"+n+"="+v+"\n") {
			t.Fatalf("d0 has no %s=%s: %s", n, v, e0["environ"])
		}
	}
	for line := range strings.SplitSeq(e0["environ"], "\n") {
		n, _, _ := strings.Cut(line, "=")
		if !slices.Contains(inherit, strings.ToUpper(n)) && !slices.Contains([]string{"PORT", "DATA_DIR", "MAINPLANE_URL", "MAINPLANE_PROXY_SECRET"}, n) {
			t.Fatalf("d0 has %s", line)
		}
	}
	r.want(401, key, "GET", "/apps/d0/list", "") // no entitlement, so no key at all

	r.want(503, key, "GET", "/apps/d1/env", "")
	r.want(204, "full", "PUT", "/secrets/K", "v1") // starts the app that waited for it
	e := env("d1")
	if name, ok := auth.Signed(r.k, auth.App, e["key"]); !ok || name != "d1" || e["K"] != "v1" {
		t.Fatalf("d1: %v", e)
	}
	r.want(200, key, "POST", "/apps/d1/post/"+a.ID, "")
	if got := r.vias(a.ID); !slices.Equal(got, []string{"app:d1"}) {
		t.Fatalf("vias: %v", got)
	}
	r.want(403, key, "POST", "/apps/d1/post/"+b.ID, "")
	r.want(404, key, "POST", "/apps/d1/post/00000000", "")
	if got := r.want(200, key, "GET", "/apps/d1/list", ""); !strings.Contains(got, a.ID) || strings.Contains(got, b.ID) {
		t.Fatalf("list: %s", got)
	}
	r.want(403, key, "GET", "/apps/d1/sessions", "")
	r.want(204, "full", "PUT", "/agents/"+a.ID+"/apps?via=test", `["d0"]`)
	r.want(403, e["key"], "POST", "/agents/"+a.ID+"/records", "x", "Content-Type", "text/plain")

	// the port takes nothing that is not the harness
	r.m.mu.Lock()
	port := r.m.daemons["d1"].port
	r.m.mu.Unlock()
	resp, err := http.Get(fmt.Sprintf("http://%s/env", net.JoinHostPort("127.0.0.1", fmt.Sprint(port))))
	if err != nil || resp.StatusCode != 403 {
		t.Fatalf("direct: %v %v", resp, err)
	}
	r.want(204, "full", "POST", "/apps/d0/stop", "")
	if got := r.want(200, "full", "GET", "/apps", ""); !strings.Contains(got, `"name":"d0","description":"a test app.","kind":"daemon","status":"stopped"`) || !strings.Contains(got, `"kind":"daemon","status":"running","entitlements":["post","list"]`) {
		t.Fatalf("apps: %s", got)
	}
	r.want(503, r.key(b), "GET", "/apps/d0/env", "")
	r.want(400, "full", "POST", "/apps/message/start", "")
}

// orchestrate and message: an agent the caller creates is the caller's,
// within what the caller has; nothing wakes the caller unless it asked.
func TestOrchestrateAndMessage(t *testing.T) {
	r := newRig(t)
	a := r.agent(conf("w1"), "orchestrate", "message")
	other := r.agent(conf("w1"), "orchestrate")
	key := r.key(a)
	create := func(body string) string {
		var v struct{ ID, Session string }
		if err := json.Unmarshal([]byte(r.want(200, key, "POST", "/apps/orchestrate/agents", body)), &v); err != nil || v.ID == "" || v.Session == "" {
			t.Fatalf("create: %v %v", v, err)
		}
		return v.ID
	}
	c := create(`{"name":"child","apps":["message"],"instructions":"You fix PR 88.","message":"the task"}`)
	child, err := r.h.Agent(c)
	if err != nil || child.Via != "agent:"+a.ID || !slices.Equal(child.Apps, []string{"message"}) || child.Config.Workers[0].Name != "w1" || child.Instructions != "You fix PR 88." || child.Config.ColdLimit != 100_000 {
		t.Fatalf("child: %+v %v", child, err)
	}
	r.settled(c)
	if got := r.vias(c); !slices.Equal(got, []string{"agent:" + a.ID}) {
		t.Fatalf("child vias: %v", got)
	}
	two, _ := json.Marshal(map[string]any{"config": conf("w1", "w2")})
	r.want(403, key, "POST", "/apps/orchestrate/agents", string(two))
	r.want(403, key, "POST", "/apps/orchestrate/agents", `{"apps":["schedule"]}`)
	r.want(403, r.key(child), "POST", "/apps/orchestrate/agents", `{}`) // a leaf has no orchestrate

	// the child's own message app reaches the parent, who needs none to receive
	r.want(204, r.key(child), "POST", "/apps/message", `{"to":"`+other.ID+`","text":"done"}`)
	r.want(404, r.key(child), "POST", "/apps/message", `{"to":"00000000","text":"done"}`)
	r.settled(other.ID)
	if got := r.vias(other.ID); !slices.Equal(got, []string{"agent:" + c}) {
		t.Fatalf("other vias: %v", got)
	}

	// a key is its sender's: the same one from two agents is two messages, and a repeat of one is none
	for _, k := range []string{key, r.key(child), r.key(child)} {
		r.want(204, k, "POST", "/apps/message", `{"to":"`+other.ID+`","text":"keyed"}`, "Idempotency-Key", "k1")
		r.settled(other.ID)
	}
	if got := r.vias(other.ID); !slices.Equal(got, []string{"agent:" + c, "agent:" + a.ID, "agent:" + c}) {
		t.Fatalf("other vias after keyed posts: %v", got)
	}

	cold := conf("w1")
	cold.ColdLimit = 900_000
	own, _ := json.Marshal(cold)
	n := create(`{"notify_on_stop":true,"message":"task two","config":` + string(own) + `}`)
	made, _ := r.h.Agent(n)
	if caller, _ := r.h.Agent(a.ID); made.Config.ColdLimit != 900_000 || caller.Config.ColdLimit != 0 { // a limit asked for stays, and the default is not written into the caller
		t.Fatalf("cold limits: the child's %d, the caller's %d", made.Config.ColdLimit, caller.Config.ColdLimit)
	}
	r.until(func() bool { return slices.Contains(r.vias(a.ID), "app:orchestrate") })
	r.settled(a.ID)
	r.want(204, key, "POST", "/apps/message", `{"to":"`+n+`","text":"more"}`)
	r.until(func() bool { return len(r.vias(a.ID)) == 2 }) // the parent is told after the stop shows
	r.settled(n)
	r.settled(a.ID)
	if got := r.vias(a.ID); !slices.Equal(got, []string{"app:orchestrate", "app:orchestrate"}) { // at each stop, and nothing for the silent child
		t.Fatalf("parent vias: %v", got)
	}

	if got := r.want(200, key, "GET", "/apps/orchestrate/agents", ""); !strings.Contains(got, c) || !strings.Contains(got, n) || strings.Contains(got, other.ID) {
		t.Fatalf("list: %s", got)
	}
}

// The orchestrate routes are the harness's /agents routes for the agents
// the caller created: the same bodies, codes and replies, the caller as the
// via, 404 for an agent that is not the caller's, 403 for more than it has.
func TestOrchestrateRoutes(t *testing.T) {
	r := newRig(t)
	a := r.agent(conf("w1"), "orchestrate", "message")
	other := r.agent(conf("w1"), "orchestrate")
	key, u := r.key(a), "/apps/orchestrate/agents"
	var made struct{ ID, Session string }
	if err := json.Unmarshal([]byte(r.want(200, key, "POST", u, `{"name":"child","apps":["message"],"message":"the task"}`)), &made); err != nil {
		t.Fatal(err)
	}
	c := u + "/" + made.ID
	r.settled(made.ID)
	r.want(400, key, "POST", u, `{"session":"`+made.Session+`"}`) // it adopts no session

	// reads: the harness's replies, and its filters on the list
	var info api.AgentInfo
	if err := json.Unmarshal([]byte(r.want(200, key, "GET", c, "")), &info); err != nil || info.ID != made.ID || info.Status != statefile.StatusClosed || info.CurrentSession != made.Session {
		t.Fatalf("get: %+v %v", info, err)
	}
	var infos []api.AgentInfo
	if err := json.Unmarshal([]byte(r.want(200, key, "GET", u+"?via=test&status=closed&limit=5", "")), &infos); err != nil || len(infos) != 1 || infos[0].ID != made.ID {
		t.Fatalf("list: %+v %v", infos, err) // the via is the caller, whatever the query says
	}
	if got := r.want(200, key, "GET", u+"?status=stepping", ""); strings.TrimSpace(got) != "[]" {
		t.Fatalf("list of stepping: %s", got)
	}
	if got := r.want(200, key, "GET", c+"/records", ""); !strings.Contains(got, "the task") || !strings.Contains(got, `"kind":"start"`) {
		t.Fatalf("records: %s", got)
	}
	if got := r.want(200, key, "GET", c+"/records?after=1&session="+made.Session, ""); !strings.Contains(got, "the task") || strings.Contains(got, `"kind":"start"`) {
		t.Fatalf("records after 1: %s", got)
	}
	r.want(400, key, "GET", c+"/records?session="+a.Sessions[0], "") // not a session of that agent
	r.want(400, key, "GET", c+"/records?after=999", "")

	// changes: one route each, as the harness has them
	r.want(204, key, "PUT", c+"/name", "renamed")
	r.want(204, key, "PUT", c+"/apps", `[]`)
	one, _ := json.Marshal(conf())
	r.want(204, key, "PUT", c+"/config", string(one))
	r.want(204, key, "PUT", c+"/instructions", "Review, do not merge.")
	child, err := r.h.Agent(made.ID)
	if err != nil || child.Name != "renamed" || len(child.Apps) != 0 || len(child.Config.Workers) != 0 || child.Instructions != "Review, do not merge." {
		t.Fatalf("after the changes: %+v %v", child, err)
	}
	if got := r.want(200, key, "GET", c+"/records", ""); !strings.Contains(got, `"via":"agent:`+a.ID+`","source":"instructions"`) {
		t.Fatalf("the child was not told its new instructions: %s", got)
	}

	// of itself an agent changes its instructions and nothing else, and is
	// not told what it wrote
	self := u + "/" + a.ID
	r.want(204, key, "PUT", self+"/instructions", "I run the release.")
	if me, _ := r.h.Agent(a.ID); me.Instructions != "I run the release." {
		t.Fatalf("own instructions: %+v", me)
	}
	if chain, _ := r.h.Sessions.Load(a.Sessions[0]); slices.ContainsFunc(chain, func(rec statefile.Record) bool { return rec.Source == "instructions" }) {
		t.Fatal("an agent was told the instructions it wrote")
	}
	r.want(400, key, "PUT", self+"/instructions", strings.Repeat("x", harness.MaxInstructions+1))
	for _, q := range [][3]string{{"GET", "", ""}, {"PUT", "/name", "x"}, {"PUT", "/config", string(one)}, {"PUT", "/apps", `[]`}, {"POST", "/stop", ""}, {"DELETE", "", ""}} {
		r.want(404, key, q[0], self+q[1], q[2])
	}
	if got := r.want(200, key, "GET", c+"/records", ""); strings.Count(got, `"via":"agent:`+a.ID+`"`) < 3 { // the message, and a record for a change or more
		t.Fatalf("the changes are not the caller's: %s", got)
	}
	two, _ := json.Marshal(conf("w1", "w2"))
	r.want(403, key, "PUT", c+"/config", string(two))
	r.want(403, key, "PUT", c+"/apps", `["schedule"]`)
	r.want(400, key, "PUT", c+"/apps", `{"apps":[]}`)
	r.want(400, key, "PUT", c+"/notify_on_stop", `"yes"`)

	// notify_on_stop: on, every stop tells the caller, and how a run that
	// failed ended; off, none does
	r.want(204, key, "PUT", c+"/notify_on_stop", `true`)
	r.want(204, key, "PUT", c+"/notify_on_stop", `false`)
	r.want(204, key, "POST", c+"/stop", "")
	r.want(204, key, "PUT", c+"/notify_on_stop", `true`)
	post := func(text string, want int) {
		t.Helper()
		if _, _, err := r.h.PostAgent(context.Background(), made.ID, "test", "", []harness.Part{{Type: "text/plain", Body: []byte(text)}}); err != nil {
			t.Fatal(err)
		}
		r.until(func() bool { return len(r.told(a.ID)) == want })
		r.settled(a.ID)
	}
	post("more", 1)
	ok := r.h.Providers
	r.h.SetProviders(map[string][]harness.Account{"fake": {{ID: "0000000a", Provider: failOn(ok["fake"][0].Provider, "fails here")}}})
	post("fails here", 2)
	r.h.SetProviders(ok)
	got := r.told(a.ID)
	live, _ := r.h.Agent(made.ID)
	head := "Agent " + made.ID + " (renamed), which you created, stopped: its session " + live.Live()
	if got[0] != head+" is closed." || got[1] != head+" is failed, after an error: overloaded "+strings.Repeat("x", 89)+"..." {
		t.Fatalf("notices: %q", got)
	}
	r.want(204, key, "PUT", c+"/notify_on_stop", `false`)
	if _, _, err := r.h.PostAgent(context.Background(), made.ID, "test", "", []harness.Part{{Type: "text/plain", Body: []byte("quiet")}}); err != nil {
		t.Fatal(err)
	}
	r.settled(made.ID)
	r.settled(a.ID)
	if got := r.vias(a.ID); !slices.Equal(got, []string{"app:orchestrate", "app:orchestrate"}) {
		t.Fatalf("parent vias: %v", got)
	}

	// an agent that is not the caller's is not there, on every route
	routes := [][3]string{{"GET", "", ""}, {"GET", "/records", ""}, {"PUT", "/name", "x"}, {"PUT", "/config", string(one)}, {"PUT", "/apps", `[]`}, {"PUT", "/instructions", "x"}, {"PUT", "/notify_on_stop", `true`}, {"POST", "/stop", ""}, {"DELETE", "", ""}}
	for _, q := range routes {
		r.want(404, r.key(other), q[0], c+q[1], q[2])
		r.want(404, key, q[0], u+"/"+other.ID+q[1], q[2])
	}
	r.want(204, key, "DELETE", c, "")
	r.want(404, key, "GET", c, "")
	r.want(404, key, "DELETE", c, "")
}

// A create that fails after its agent was made leaves no agent, no session
// and no watch: the caller was told no, and may try again.
func TestCreateUndone(t *testing.T) {
	r := newRig(t)
	a := r.agent(conf("w1"), "orchestrate")
	key := r.key(a)
	all := func(api.Agent) bool { return true }
	block := filepath.Join(r.dir, "app-data", "orchestrate", "watches.json.tmp") // the watch cannot be written
	if err := os.Mkdir(block, 0o755); err != nil {
		t.Fatal(err)
	}
	sessions := func() int {
		names, err := os.ReadDir(r.h.Sessions.Dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(names)
	}
	before := sessions()
	if code, got := r.do(key, "POST", "/apps/orchestrate/agents", `{"notify_on_stop":true,"message":"the task"}`); code == 200 {
		t.Fatalf("a create whose watch was not kept: %s", got)
	}
	if got := r.want(200, key, "GET", "/apps/orchestrate/agents", ""); strings.TrimSpace(got) != `[]` {
		t.Fatalf("children after a failed create: %s", got)
	}
	if n := len(r.h.ListAgents(all)); n != 1 || sessions() != before {
		t.Fatalf("after a failed create: %d agents, %d sessions, want 1 and %d", n, sessions(), before)
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	r.want(200, key, "POST", "/apps/orchestrate/agents", `{"notify_on_stop":true,"message":"the task"}`)
	if n := len(r.h.ListAgents(all)); n != 2 {
		t.Fatalf("after the next try: %d agents", n)
	}
	r.until(func() bool { return slices.Contains(r.vias(a.ID), "app:orchestrate") })
	r.settled(a.ID)
}

// schedule: a timer fires as a message from the app, and the timers are
// there after a restart.
func TestSchedule(t *testing.T) {
	r := newRig(t)
	a, b := r.agent(conf(), "schedule"), r.agent(conf(), "schedule")
	key := r.key(a)
	r.want(200, key, "POST", "/apps/schedule", `{"in":"30ms","text":"wake"}`)
	r.until(func() bool { return slices.Contains(r.vias(a.ID), "app:schedule") })
	r.want(200, key, "POST", "/apps/schedule", `{"in":"1h","text":"later"}`)
	var cron schedule.Timer
	if err := json.Unmarshal([]byte(r.want(200, key, "POST", "/apps/schedule", `{"cron":"*/5 * * * *","text":"often"}`)), &cron); err != nil || cron.Next.Minute()%5 != 0 {
		t.Fatalf("cron: %+v %v", cron, err)
	}
	r.want(400, key, "POST", "/apps/schedule", `{"in":"1h","cron":"* * * * *","text":"both"}`)
	r.want(400, key, "POST", "/apps/schedule", `{"cron":"61 * * * *","text":"bad"}`)
	r.want(200, r.key(b), "POST", "/apps/schedule", `{"at":"2999-01-01T00:00:00Z","text":"b's"}`)
	r.want(404, r.key(b), "DELETE", "/apps/schedule/"+cron.ID, "")

	// a harness that starts again reads the same timers, and fires what came due
	due, _ := json.Marshal([]schedule.Timer{{ID: "due", Agent: b.ID, Text: "missed", Next: time.Now().Add(-time.Hour)}, {ID: "gone", Agent: "00000000", Text: "x", Next: time.Now().Add(-time.Hour)}})
	dir := filepath.Join(r.dir, "restart")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "timers.json"), due, 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := schedule.New(ctx, r.h, dir); err != nil {
		t.Fatal(err)
	}
	r.until(func() bool { return slices.Contains(r.vias(b.ID), "app:schedule") })
	r.until(func() bool {
		left, _ := os.ReadFile(filepath.Join(dir, "timers.json"))
		return strings.TrimSpace(string(left)) == "[]"
	})
	again, err := schedule.New(ctx, r.h, filepath.Join(r.dir, "app-data", "schedule"))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set(agentHeader, a.ID)
	again.ServeHTTP(w, req)
	if got := w.Body.String(); !strings.Contains(got, "later") || !strings.Contains(got, "often") || strings.Contains(got, "b's") || strings.Contains(got, "wake") {
		t.Fatalf("timers after restart: %s", got)
	}
	// a change the file did not take is not in memory either
	block := filepath.Join(r.dir, "app-data", "schedule", "timers.json.tmp")
	if err := os.Mkdir(block, 0o755); err != nil {
		t.Fatal(err)
	}
	r.want(500, key, "POST", "/apps/schedule", `{"in":"1h","text":"refused"}`)
	r.want(500, key, "DELETE", "/apps/schedule/"+cron.ID, "")
	if got := r.want(200, key, "GET", "/apps/schedule", ""); strings.Contains(got, "refused") || !strings.Contains(got, "often") {
		t.Fatalf("timers after two failed saves: %s", got)
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	r.want(204, key, "DELETE", "/apps/schedule/"+cron.ID, "")
	if got := r.want(200, key, "GET", "/apps/schedule", ""); strings.Contains(got, "often") {
		t.Fatalf("deleted timer listed: %s", got)
	}
}

// A secret cannot take the name of a variable the harness sets for a daemon,
// and an app.json cannot name one or set a header the harness speaks in.
// An app.json that could only fail at its first call, or whose entitlement
// would do nothing, is refused when it is read.
func TestSpecRefused(t *testing.T) {
	r := newRig(t)
	for _, u := range []string{"example.com", "example.com:8080/v1", "ftp://example.com", "http://", "https:///path", "/local", "http://[::1", "file:///etc/passwd"} {
		r.install("p", Spec{URL: u})
		if got := r.want(404, "full", "GET", "/skills/p", ""); !strings.Contains(got, "url") {
			t.Fatalf("app.json with url %s: %s", u, got)
		}
	}
	for _, e := range []string{"Post", "admin", "", "post,list"} {
		r.install("p", Spec{URL: "https://example.com", Entitlements: []string{"post", e}})
		if got := r.want(404, "full", "GET", "/skills/p", ""); !strings.Contains(got, "entitlement") {
			t.Fatalf("app.json with entitlement %q: %s", e, got)
		}
	}
	for _, u := range []string{"https://example.com", "http://127.0.0.1:8080/v1?k=1", "HTTP://[::1]:9"} {
		r.install("p", Spec{URL: u, Entitlements: []string{"post", "list"}})
		r.want(200, "full", "GET", "/skills/p", "")
	}
}

func TestReservedNames(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"PORT", "DATA_DIR", "PATH", "HOME", "Path", "MAINPLANE_URL", "MAINPLANE_PROXY_SECRET", "mainplane_app_key"} {
		if got := r.want(400, "full", "PUT", "/secrets/"+n, "v"); !strings.Contains(got, n) {
			t.Fatalf("%s: %s", n, got)
		}
		r.install("d", Spec{Run: []string{os.Args[0]}, Secrets: []string{"K", n}})
		if got := r.want(404, "full", "GET", "/skills/d", ""); !strings.Contains(got, "secret "+n) {
			t.Fatalf("app.json with secret %s: %s", n, got)
		}
		r.want(400, "full", "POST", "/apps/d/start", "")
	}
	if got := r.want(200, "full", "GET", "/secrets", ""); strings.TrimSpace(got) != "[]" {
		t.Fatalf("secrets: %s", got)
	}
	r.want(204, "full", "PUT", "/secrets/PORTS", "v") // only the names themselves
	// one written before the rule can still be removed
	if err := os.WriteFile(filepath.Join(r.dir, ".secrets"), []byte(`{"PORT":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.want(204, "full", "DELETE", "/secrets/PORT", "")

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, req.Header.Get(agentHeader)+" "+req.URL.RawQuery)
	}))
	defer up.Close()
	for _, k := range []string{"X-Mainplane-Agent", "x-mainplane-session", "X-MAINPLANE-ANYTHING"} {
		r.install("forge", Spec{URL: up.URL, Headers: map[string]string{k: "another"}})
		if got := r.want(404, "full", "GET", "/skills/forge", ""); !strings.Contains(got, "header "+k) {
			t.Fatalf("app.json with header %s: %s", k, got)
		}
	}
	// a base URL's query stays when the call has one of its own
	r.install("forge", Spec{URL: up.URL + "?base=1", Headers: map[string]string{"X-Other": "fine"}})
	a := r.agent(conf(), "forge")
	if got := r.want(200, r.key(a), "GET", "/apps/forge/x?own=2", ""); got != a.ID+" base=1&own=2" {
		t.Fatalf("forwarded: %s", got)
	}
}

// project: a create makes the orchestrator and posts its first message; an
// agent is in the project of whoever made it; a status set by anyone but
// the orchestrator leaves it a note and wakes nobody; the store holds files
// for the project's agents and a full key reads them.
func TestProject(t *testing.T) {
	r := newRig(t)
	r.m.project.Catalog = func(context.Context) (catalog.Catalog, error) {
		return catalog.Catalog{
			Presets: map[string]catalog.Preset{"fake/m1": {Name: "M1", Provider: "fake", Model: "m1", ContextLimit: 1000}, "gone/m2": {Provider: "gone", Model: "m2"}},
			Groups:  map[string][]string{"self-hosted-all": {"gone/m2", "fake/m1"}},
		}, nil
	}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[{"id":"own:1b"}]}`)) }))
	t.Cleanup(local.Close)
	r.h.SetProviders(map[string][]harness.Account{"fake": r.h.Providers["fake"], "local": {{ID: "0000000b", Provider: provider.OpenAIChat(local.URL+"/v1", "")}}})
	if got := r.want(200, "full", "GET", "/models", ""); !strings.Contains(got, `"id":"fake/m1"`) || strings.Contains(got, "gone") || !strings.Contains(got, `"id":"local/own:1b"`) || !strings.Contains(got, `"context_limit":30000`) {
		t.Fatalf("models: %s", got)
	}
	r.want(400, "full", "POST", "/projects", `{"name":" ","config":{"model":"fake/m1","context_limit":1000,"workers":[]}}`)
	p := r.project()
	orch, err := r.h.Agent(p.Orchestrator)
	if err != nil || orch.Via != "web" || orch.Name != "Kimi evals" || !slices.Equal(orch.Apps, []string{"continue", "message", "orchestrate", "project", "schedule"}) {
		t.Fatalf("orchestrator: %+v %v", orch, err)
	}
	r.settled(orch.ID)
	if got := r.vias(orch.ID); !slices.Equal(got, []string{"app:project"}) {
		t.Fatalf("orchestrator vias: %v", got)
	}
	chain, _ := r.h.Sessions.Load(orch.Sessions[0])
	if i := slices.IndexFunc(chain, func(rec statefile.Record) bool { return rec.Kind == statefile.Message }); !strings.Contains(string(chain[i].Body), `"Kimi evals"`) || !strings.Contains(string(chain[i].Body), "compare kimi") || !strings.Contains(string(chain[i].Body), "fake/m1") {
		t.Fatalf("first message: %s", chain[i].Body)
	}

	// membership: the orchestrator, an agent it made, an agent that one made; nobody else
	okey := r.key(orch)
	child := r.under(okey)
	grand := r.under(r.key(child))
	outsider := r.agent(conf("w1"), "project")
	for _, a := range []api.Agent{orch, child, grand} {
		if got := r.want(200, r.key(a), "GET", "/apps/project/", ""); !strings.Contains(got, `"id":"`+p.ID+`"`) {
			t.Fatalf("project of %s: %s", a.ID, got)
		}
	}
	r.want(404, r.key(outsider), "GET", "/apps/project/", "")
	r.want(404, r.key(outsider), "PUT", "/apps/project/files/x", "x")
	var members []project.Member
	_ = json.Unmarshal([]byte(r.want(200, "full", "GET", "/projects/"+p.ID+"/agents", "")), &members)
	if len(members) != 3 || members[0].ID != orch.ID || members[1].ID != child.ID || members[2].ID != grand.ID {
		t.Fatalf("members: %+v", members)
	}

	// status: the orchestrator's own leaves no note; the user's and a subagent's leave one each, and no step follows
	notes := func() (out []string) {
		chain, err := r.h.Sessions.Load(orch.Sessions[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range chain {
			if rec.Kind == statefile.System && rec.Source == "project" {
				out = append(out, rec.Via+": "+string(rec.Body))
			}
		}
		return out
	}
	steps := func() int {
		chain, _ := r.h.Sessions.Load(orch.Sessions[0])
		return len(slices.DeleteFunc(chain, func(rec statefile.Record) bool { return rec.Kind != statefile.Step }))
	}
	before := steps()
	r.want(200, okey, "PUT", "/apps/project/status", `{"status":"waiting","line":"on the cert"}`)
	if got := notes(); len(got) != 0 {
		t.Fatalf("notes after the orchestrator's own status: %v", got)
	}
	r.want(400, "full", "PUT", "/projects/"+p.ID+"/status", `{"status":"closed","line":"done"}`) // no via
	r.want(400, "full", "PUT", "/projects/"+p.ID+"/status?via=web", `{"status":"done","line":""}`)
	r.want(400, "full", "PUT", "/projects/"+p.ID+"/status?via=web", `{"status":"open","line":"`+strings.Repeat("x", 101)+`"}`)
	r.want(404, "full", "PUT", "/projects/00000000/status?via=web", `{"status":"open","line":""}`)
	r.want(200, "full", "PUT", "/projects/"+p.ID+"/status?via=web", `{"status":"closed","line":"done"}`)
	r.want(200, r.key(child), "PUT", "/apps/project/status", `{"status":"open","line":"results"}`)
	got := notes()
	if len(got) != 2 || !strings.HasPrefix(got[0], "web: The user set") || !strings.Contains(got[0], "closed") || !strings.HasPrefix(got[1], "agent:"+child.ID+": Agent "+child.ID) {
		t.Fatalf("notes: %v", got)
	}
	time.Sleep(50 * time.Millisecond)
	if i, _ := r.h.AgentInfo(orch.ID); steps() != before || i.Status != statefile.StatusClosed {
		t.Fatalf("a note woke the orchestrator: %d steps, were %d, status %s", steps(), before, i.Status)
	}
	var list []struct {
		project.Project
		Working bool
	}
	_ = json.Unmarshal([]byte(r.want(200, "full", "GET", "/projects", "")), &list)
	if len(list) != 1 || list[0].Status != project.Open || list[0].Line != "results" || list[0].Working {
		t.Fatalf("list: %+v", list)
	}

	testAvatarRename(t, r, p.ID, list[0].Updated, notes)
}

// testAvatarRename: a valid color and monogram persist without bumping updated or notifying the
// orchestrator; a rename changes the name and leaves the orchestrator a note.
func testAvatarRename(t *testing.T, r *rig, id string, updated time.Time, notes func() []string) {
	r.want(400, "full", "PUT", "/projects/"+id+"/avatar", `{"color":"neon","monogram":"MW"}`)
	r.want(400, "full", "PUT", "/projects/"+id+"/avatar", `{"color":"sky","monogram":"ABC"}`)
	r.want(400, "full", "PUT", "/projects/"+id+"/avatar", "{\"color\":\"sky\",\"monogram\":\"A\\n\"}")
	r.want(404, "full", "PUT", "/projects/00000000/avatar", `{"color":"sky","monogram":"MW"}`)
	var av project.Project
	_ = json.Unmarshal([]byte(r.want(200, "full", "PUT", "/projects/"+id+"/avatar", `{"color":"sky","monogram":" MW "}`)), &av)
	if av.Color != "sky" || av.Monogram != "MW" || !av.Updated.Equal(updated) {
		t.Fatalf("avatar set: %+v", av)
	}
	if len(notes()) != 2 {
		t.Fatalf("avatar left a note: %v", notes())
	}
	// rename: the name changes and the orchestrator reads a note of it
	r.want(400, "full", "PUT", "/projects/"+id+"/name?via=web", `{"name":"  "}`)
	r.want(400, "full", "PUT", "/projects/"+id+"/name", `{"name":"Bakery"}`)
	var rn project.Project
	_ = json.Unmarshal([]byte(r.want(200, "full", "PUT", "/projects/"+id+"/name?via=web", `{"name":" Bakery "}`)), &rn)
	if rn.Name != "Bakery" || len(notes()) != 3 {
		t.Fatalf("rename: %+v, notes %v", rn, notes())
	}
	// clearing returns to defaults and omits empty fields
	if got := r.want(200, "full", "PUT", "/projects/"+id+"/avatar", `{"color":"","monogram":""}`); strings.Contains(got, `"color"`) || strings.Contains(got, `"monogram"`) {
		t.Fatalf("avatar reset kept fields: %s", got)
	}
}

// store: a project's agents write its files by name and a full key reads
// them; a delete takes the store, and the agents only when asked.
func TestProjectStore(t *testing.T) {
	r := newRig(t)
	p := r.project()
	orchestrator := func(p project.Project) api.Agent {
		a, err := r.h.Agent(p.Orchestrator)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	okey := r.key(orchestrator(p))
	// store: the starter page, then files by name
	files := "/projects/" + p.ID + "/files/"
	if got := r.want(200, "full", "GET", files, ""); !strings.Contains(got, `"name":"index.html"`) {
		t.Fatalf("starter store: %s", got)
	}
	ckey := r.key(r.under(okey))
	r.want(204, ckey, "PUT", "/apps/project/files/cards/0001.json", `{"n":1}`)
	r.want(204, ckey, "PUT", "/apps/project/files/cards/0002.json", `{"n":2}`)
	r.want(204, ckey, "PUT", "/apps/project/files/other.txt", "o")
	for _, bad := range []string{"a b", "x.json~", "x/", "a:b"} {
		r.want(400, ckey, "PUT", "/apps/project/files/"+strings.ReplaceAll(bad, " ", "%20"), "x")
	}
	var listed []project.File
	_ = json.Unmarshal([]byte(r.want(200, ckey, "GET", "/apps/project/files/?prefix=cards/", "")), &listed)
	if len(listed) != 2 || listed[0].Name != "cards/0001.json" || listed[1].Size != 7 {
		t.Fatalf("list by prefix: %+v", listed)
	}
	if got := r.want(200, okey, "GET", "/apps/project/files/cards/0002.json", ""); got != `{"n":2}` {
		t.Fatalf("read: %s", got)
	}
	r.want(204, ckey, "PUT", "/apps/project/files/cards/0002.png", "png")
	listed = nil
	_ = json.Unmarshal([]byte(r.want(200, "full", "GET", files+"?prefix=cards/0002&bodies=1", "")), &listed)
	if len(listed) != 2 || string(listed[0].Body) != `{"n":2}` || listed[1].Body != nil {
		t.Fatalf("a list with bodies has the data's and no picture's: %+v", listed)
	}
	req, _ := http.NewRequest("GET", r.url+files+"index.html?v=1", nil)
	req.Header.Set("Authorization", "Bearer full")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if csp := resp.Header.Get("Content-Security-Policy"); resp.StatusCode != 200 || !strings.HasPrefix(csp, "sandbox allow-scripts; default-src 'none'") {
		t.Fatalf("page: %d, policy %q", resp.StatusCode, csp)
	}
	if kept := resp.Header.Get("Cache-Control"); !strings.Contains(kept, "immutable") || !slices.Contains(resp.Header.Values("Vary"), "Authorization") {
		t.Fatalf("a version of a file: kept %q, for %q", kept, resp.Header.Values("Vary"))
	}
	r.want(204, ckey, "DELETE", "/apps/project/files/cards/0001.json", "")
	r.want(404, ckey, "DELETE", "/apps/project/files/cards/0001.json", "")
	r.want(404, "full", "GET", files+"cards/0001.json", "")
	r.want(204, "full", "PUT", files+"state/seen.json", `{"n":3}`) // the interface writes what a dashboard asks
	r.want(204, "full", "DELETE", files+"state/seen.json", "")
	_ = json.Unmarshal([]byte(r.want(200, okey, "GET", "/apps/project/", "")), &p)
	if p.Counter != 7 {
		t.Fatalf("counter: %d, want 7 writes", p.Counter)
	}

	// delete: without ?agents=1 the agents stay and are in no project; with it they go
	r.want(400, "full", "DELETE", "/projects/"+p.ID, "")
	r.want(204, "full", "DELETE", "/projects/"+p.ID+"?via=web", "")
	r.want(404, okey, "GET", "/apps/project/", "")
	if _, err := os.Stat(filepath.Join(r.dir, "app-data", "project", p.ID)); !os.IsNotExist(err) {
		t.Fatalf("the store stays: %v", err)
	}
	if _, err := r.h.Agent(p.Orchestrator); err != nil {
		t.Fatal(err)
	}
	p = r.project()
	r.under(r.key(orchestrator(p)))
	r.want(204, "full", "DELETE", "/projects/"+p.ID+"?via=web&agents=1", "")
	if all := r.h.AllAgents(); len(all) != 2 {
		t.Fatalf("agents after a delete with its agents: %d, want the two of the first project", len(all))
	}
	if got := r.want(200, "full", "GET", "/projects", ""); strings.TrimSpace(got) != "[]" {
		t.Fatalf("projects after the deletes: %s", got)
	}
}

// conversation: what people said to the orchestrator and its text in their
// turns, newest last, paged from the newest back by bytes.
func TestConversation(t *testing.T) {
	r := newRig(t)
	p := r.project()
	orch, _ := r.h.Agent(p.Orchestrator)
	child := r.under(r.key(orch))
	post := func(via, text string) {
		if _, _, err := r.h.PostAgent(context.Background(), orch.ID, via, "", []harness.Part{{Type: "text/plain", Body: []byte(text)}}); err != nil {
			t.Fatal(err)
		}
		r.settled(orch.ID)
	}
	get := func(path string) string {
		// the times are to the minute: take them out
		return regexp.MustCompile(`--- \S+ \S+ `).ReplaceAllString(r.want(200, r.key(child), "GET", "/apps/project/conversation"+path, ""), "--- ")
	}
	post("web", "hello")
	post("app:schedule", "tick")
	if got := get(""); got != "--- user (web)\nhello\n--- orchestrator\nok\n" {
		t.Fatalf("conversation: %q", got)
	}
	big := strings.Repeat("x", 50_000)
	post("tui", big)
	got := get("")
	earlier := regexp.MustCompile(`^\[earlier: mainplane app project GET "/conversation\?before=(\S+)"\]\n`).FindStringSubmatch(got)
	if earlier == nil || !strings.HasSuffix(got, "\n--- orchestrator\nok\n") || strings.Contains(got, "user") {
		t.Fatalf("over the budget: %.200q", got)
	}
	got = get("?before=" + earlier[1])
	cut := regexp.MustCompile(`^\[earlier: mainplane app project GET "/conversation\?before=(\S+)"\]\n--- user \(tui\)\n\[\.\.\.\] x+\n$`).FindStringSubmatch(got)
	if n := len(got) - len(strings.SplitAfter(got, "\n")[0]); cut == nil || n > 40_000 || n < 39_900 { // the budget is the blocks', less the times taken out
		t.Fatalf("one block over the budget: %d bytes, %.200q", len(got), got)
	}
	if got := get("?before=" + cut[1]); got != "--- user (web)\nhello\n--- orchestrator\nok\n" {
		t.Fatalf("the first page: %q", got)
	}
	r.want(404, r.key(child), "GET", "/apps/project/conversation?before=nope.1", "")
}

// A create's config that names only its model takes the rest from the
// model's preset and the workers from the caller.
func TestCreateFromPreset(t *testing.T) {
	r := newRig(t)
	r.m.project.Catalog = func(context.Context) (catalog.Catalog, error) {
		return catalog.Catalog{
			Presets: map[string]catalog.Preset{"fake/m1": {Name: "M1", Provider: "fake", Model: "m1", ContextLimit: 250_000, Tools: "patch", Input: []string{"image/png"}}},
			Groups:  map[string][]string{"self-hosted-all": {"fake/m1"}},
		}, nil
	}
	a := r.agent(conf("w1"), "orchestrate")
	var v struct{ ID string }
	_ = json.Unmarshal([]byte(r.want(200, r.key(a), "POST", "/apps/orchestrate/agents", `{"config":{"model":"fake/m1"}}`)), &v)
	made, err := r.h.Agent(v.ID)
	if c := made.Config; err != nil || c.ContextLimit != 250_000 || c.Tools != "patch" || !slices.Equal(c.Input, []string{"image/png"}) || c.Preset != "fake/m1" || len(c.Workers) != 1 || c.ColdLimit != 100_000 {
		t.Fatalf("made: %+v %v", made.Config, err)
	}
	_ = json.Unmarshal([]byte(r.want(200, r.key(a), "POST", "/apps/orchestrate/agents", `{"config":{"model":"fake/m1","context_limit":5000,"workers":[]}}`)), &v)
	if made, _ = r.h.Agent(v.ID); made.Config.ContextLimit != 5000 || len(made.Config.Workers) != 0 || made.Config.Tools != "patch" {
		t.Fatalf("what a config sets stays: %+v", made.Config)
	}
	// A PUT of a config fills in what it leaves out the same way.
	r.want(204, r.key(a), "PUT", "/apps/orchestrate/agents/"+v.ID+"/config", `{"model":"fake/m1"}`)
	if made, _ = r.h.Agent(v.ID); made.Config.ContextLimit != 250_000 || made.Config.Tools != "patch" || !slices.Equal(made.Config.Input, []string{"image/png"}) || made.Config.Preset != "fake/m1" || len(made.Config.Workers) != 1 {
		t.Fatalf("put: %+v", made.Config)
	}
}

// continue: a body is required, and outside a running turn it is refused.
func TestContinueApp(t *testing.T) {
	r := newRig(t)
	a := r.agent(conf("w1"), "continue")
	r.want(400, r.key(a), "POST", "/apps/continue/", " ")
	r.want(400, r.key(a), "POST", "/apps/continue/", strings.Repeat("x", 16<<10+1))
	r.want(409, r.key(a), "POST", "/apps/continue/", "the handoff")
}

// A project's stop stops every agent of it, the orchestrator too, and ends
// what would wake them again: their timers and the notice of a stop.
func TestProjectStop(t *testing.T) {
	r := newRig(t)
	p := r.project()
	orch, _ := r.h.Agent(p.Orchestrator)
	var v struct{ ID string }
	_ = json.Unmarshal([]byte(r.want(200, r.key(orch), "POST", "/apps/orchestrate/agents", `{"apps":["schedule"],"notify_on_stop":true}`)), &v)
	child, _ := r.h.Agent(v.ID)
	for _, a := range []api.Agent{orch, child} {
		r.want(200, r.key(a), "POST", "/apps/schedule", `{"in":"1h","text":"wake"}`)
	}
	watches := filepath.Join(r.dir, "app-data", "orchestrate", "watches.json")
	if b, _ := os.ReadFile(watches); !strings.Contains(string(b), child.ID) {
		t.Fatalf("no watch to drop: %s", b)
	}
	r.want(400, "full", "POST", "/projects/"+p.ID+"/stop", "")
	r.want(204, "full", "POST", "/projects/"+p.ID+"/stop?via=web", "")
	for _, a := range []api.Agent{orch, child} {
		if got := r.want(200, r.key(a), "GET", "/apps/schedule", ""); strings.TrimSpace(got) != "[]" {
			t.Fatalf("timers of %s after the stop: %s", a.ID, got)
		}
		chain, err := r.h.Sessions.Load(a.Sessions[len(a.Sessions)-1])
		if err != nil || chain[len(chain)-1].Source != "stop" {
			t.Fatalf("%s not stopped: %v", a.ID, err)
		}
	}
	if b, _ := os.ReadFile(watches); strings.Contains(string(b), child.ID) {
		t.Fatalf("watch kept: %s", b)
	}
	r.want(404, "full", "POST", "/projects/00000000/stop?via=web", "")
}

// An agent deleted from the middle of a project leaves the agents it made
// to its maker, so they stay in the project and its stop reaches them.
func TestDeleteMiddleAgent(t *testing.T) {
	r := newRig(t)
	p := r.project()
	orch, _ := r.h.Agent(p.Orchestrator)
	var mid, kid struct{ ID string }
	_ = json.Unmarshal([]byte(r.want(200, r.key(orch), "POST", "/apps/orchestrate/agents", `{"apps":["orchestrate","project"]}`)), &mid)
	m, _ := r.h.Agent(mid.ID)
	_ = json.Unmarshal([]byte(r.want(200, r.key(m), "POST", "/apps/orchestrate/agents", `{"apps":["project"]}`)), &kid)
	r.want(204, r.key(orch), "DELETE", "/apps/orchestrate/agents/"+mid.ID, "")
	k, _ := r.h.Agent(kid.ID)
	if k.Via != "agent:"+orch.ID {
		t.Fatalf("via %q after its maker's delete", k.Via)
	}
	r.want(200, r.key(k), "GET", "/apps/project/", "")
	r.want(204, "full", "POST", "/projects/"+p.ID+"/stop?via=web", "")
	if chain, err := r.h.Sessions.Load(k.Sessions[0]); err != nil || chain[len(chain)-1].Source != "stop" {
		t.Fatalf("%s not stopped: %v", k.ID, err)
	}
}
