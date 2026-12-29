// Package server assembles the roles a mainplane-server process runs. Today
// that is one role, harness.
package server

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"

	"golang.org/x/net/http/httpguts"

	"github.com/mainplane-ai/mainplane/pkg/apps"
	"github.com/mainplane-ai/mainplane/pkg/auth"
	"github.com/mainplane-ai/mainplane/pkg/coordinator"
	"github.com/mainplane-ai/mainplane/pkg/harness"
	"github.com/mainplane-ai/mainplane/pkg/pointer"
	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/relay"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
	"github.com/mainplane-ai/mainplane/pkg/tunnel"
	"github.com/mainplane-ai/mainplane/pkg/web"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// The pointer drops a record 30 days after its last publish; a daily one
// keeps it while the URL holds. A failed publish is the pointer or the
// network down, and a minute is soon enough for workers that wait on it.
const (
	republish    = 24 * time.Hour
	publishRetry = time.Minute
)

// A person who saves the config sees it applied within this.
const reread = 2 * time.Second

// A provider body, a key and a URL, is far shorter than this.
const maxKey = 4 << 10

// Config is the self-hosted config file. Provider values are expanded from
// the environment, so a key can be "$ANTHROPIC_API_KEY". The directory it is
// in is the harness's: the harness key, the auth table, the mesh and the
// tunnel are there, and sessions in sessions/ under it, the one directory a
// drive may ever share.
type Config struct {
	HTTP        string                       `json:"http"`             // loopback address the tunnel or the user's proxy carries connectors and workers to
	URL         string                       `json:"url,omitempty"`    // the harness URL, which the user's own proxy carries to HTTP: no tunnel
	Tunnel      *Tunnel                      `json:"tunnel,omitempty"` // the user's own; none, and no URL, is a quick tunnel
	Providers   map[string]Provider          `json:"providers"`
	Links       [][2]string                  `json:"links,omitempty"`        // pairs of workers, by name, that reach each other on the mesh
	Drives      map[string]coordinator.Drive `json:"drives,omitempty"`       // by name: each one's server and workers
	DataSharing *DataSharing                 `json:"data_sharing,omitempty"` // whether the user has opted in to data sharing; none: not asked yet
	NoPointer   bool                         `json:"no_pointer,omitempty"`   // tokens carry the harness URL and nothing goes to pointer.mainplane.ai: workers join again when the URL changes
	NoAdmin     bool                         `json:"no_admin,omitempty"`     // install makes this machine no worker: no agent can reach the config and keys
	Prompt      []string                     `json:"prompt,omitzero"`        // the system prompt's lines after its mechanics; none: the release's default, [] is no lines
}

// prompt is the config's prompt lines, or the release's default when it has
// none, so an unedited config gets each release's.
func (c Config) prompt() []string {
	if c.Prompt == nil {
		return harness.DefaultPolicyPrompt
	}
	return c.Prompt
}

// Tunnel is a tunnel the user made in Cloudflare, which routes URL to it and
// it to HTTP.
type Tunnel struct {
	URL   string `json:"url"`
	Token string `json:"token"` // the tunnel's, as Cloudflare shows it
}

// DefaultKey names the api key every install makes anew, so the first
// connector needs no second command.
const DefaultKey = "default"

// Auth is the auth table of the harness in dir.
func Auth(dir string) auth.Store { return auth.Store{Path: filepath.Join(dir, "auth.json")} }

// Key is the harness key every token carries, made on first use.
func Key(dir string) (ed25519.PrivateKey, error) {
	return pointer.Key(filepath.Join(dir, "harness.key"))
}

// Provider is one the config names. Its name is free, and the catalog's ids
// are the names connectors know; its shape picks the code.
type Provider struct {
	Shape   string `json:"shape"`
	Key     string `json:"key,omitempty"`     // none for a shape that logs in
	URL     string `json:"url,omitempty"`     // the base url its SDK takes; none is the vendor's own
	Region  string `json:"region,omitempty"`  // bedrock
	Session string `json:"session,omitempty"` // the header the session's routing key goes in, for a server that routes its cache on one
	// ContextLimit is a session's on a model the catalog does not have: under
	// the window a local server loads its models with
	ContextLimit int `json:"context_limit,omitempty"`
}

// providerDir is the directory of provider name's own state, such as a
// login's tokens, in the harness's dir.
func providerDir(dir, name string) string { return filepath.Join(dir, "providers", name) }

// programsDir is the directory of the programs providers run, in the
// harness's dir. A Disconnect leaves it.
func programsDir(dir string) string { return filepath.Join(dir, "programs") }

func Load(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(b, &c)
	c.named()
	return c, err
}

// saveConfig writes c over the config at path through a file beside it, so a
// read or a crash meets the old config or the new one, never half of one.
// Only the running harness calls it, under keyMu: the new file is its user's,
// as the old one was.
func saveConfig(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	// synced before the rename, so a power loss never leaves an empty config
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// named gives a provider with no shape its name as its shape, as each had in
// v0.5.3, so a config from then still loads.
func (c Config) named() {
	for name, p := range c.Providers {
		p.Shape = cmp.Or(p.Shape, name)
		c.Providers[name] = p
	}
}

// providers builds the config's providers. Each has a directory of its own
// under dir, where a login keeps what it needs.
func providers(dir string, cfg map[string]Provider) (map[string]provider.Provider, error) {
	out := map[string]provider.Provider{}
	for name, p := range cfg {
		build, ok := provider.Shapes[p.Shape]
		if !ok {
			return nil, fmt.Errorf("provider %s: unknown shape %q; shapes: %s", name, p.Shape, strings.Join(slices.Sorted(maps.Keys(provider.Shapes)), ", "))
		}
		if p.Shape == "bedrock" && os.ExpandEnv(p.Region) == "" && os.ExpandEnv(p.URL) == "" {
			return nil, fmt.Errorf("provider %s: a bedrock provider needs region or url", name)
		}
		if p.ContextLimit < 0 {
			return nil, fmt.Errorf("provider %s: context_limit %d is under 0", name, p.ContextLimit)
		}
		if p.Session != "" && !httpguts.ValidHeaderFieldName(p.Session) {
			return nil, fmt.Errorf("provider %s: session %q is not a header name", name, p.Session)
		}
		pp := build(provider.Config{Key: os.ExpandEnv(p.Key), URL: os.ExpandEnv(p.URL), Region: os.ExpandEnv(p.Region), Dir: providerDir(dir, name), Programs: programsDir(dir)})
		pp.Session = cmp.Or(p.Session, pp.Session)
		pp.ContextLimit = p.ContextLimit
		out[name] = pp
	}
	return out, nil
}

// Harness runs the harness role on one loopback port, behind the user's own
// proxy, the user's own tunnel or a quick one, until ctx ends or the listener,
// the mesh node or the tunnel fails: /id proves the harness key to anyone before they send a
// secret, /ts2021 coordinates the mesh, /derp relays between its nodes,
// connectors call every other route with an api key, every session that was
// open on start resumes. The harness joins its own mesh, and workers dial it
// there. The pointer and the relay map follow the harness URL. The config
// at path is read again when it changes: providers, links and drives apply
// at once.
func Harness(ctx context.Context, path string) error {
	c, err := startConfig(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	ps, err := providers(dir, c.Providers)
	if err != nil {
		return err
	}
	sessions := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		return err
	}
	k, err := Key(dir)
	if err != nil {
		return err
	}
	if err := network(dir, k, !c.NoPointer); err != nil {
		return err
	}
	store := Auth(dir)
	t, err := store.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	limit := &auth.Limit{}
	code := func() (string, error) {
		n, err := LoadNetwork(dir)
		return n.Code, err
	}
	join := func(secret, addr string) (string, error) {
		if err := limit.Wait(addr); err != nil {
			return "", err
		}
		c, err := code()
		if err != nil {
			return "", err
		}
		switch name, ok, err := store.Take(auth.Join, secret); {
		case hmac.Equal([]byte(secret), []byte(adminSecret(k, c))):
			return worker.Admin, nil
		case hmac.Equal([]byte(secret), []byte(auth.Secret(k, c))):
			return "", nil
		case ok || err != nil:
			return name, err
		}
		limit.Refused(addr)
		return "", errors.New("join secret refused: install again with the network name and the device code")
	}
	coord, err := coordinator.New(dir, k, c.HTTP, join)
	if err != nil {
		return err
	}
	pool := harness.NewPool(coord.Desired, func(session string) string { return auth.Sign(k, auth.Session, pointer.Encode(k), session) })
	coord.Gone = pool.Drop
	coord.Link(c.Links)
	setDrives(coord, pool, c.Drives)
	prompt := func() ([]string, error) {
		c, err := loadConfig(path)
		return c.prompt(), err
	}
	h := &harness.Harness{Sessions: statefile.Sessions{Dir: sessions}, Providers: ps, Workers: pool, Remove: coord.Remove, Exists: coord.Has, Rename: coord.Rename, Prompt: prompt, Agents: filepath.Join(dir, "agents")}
	go watch(ctx, path, func(c Config) error {
		ps, err := providers(dir, c.Providers)
		if err == nil {
			h.SetProviders(ps)
			coord.Link(c.Links)
			setDrives(coord, pool, c.Drives)
		}
		return err
	})
	var at atomic.Value
	at.Store("")
	urls := make(chan string, 1)
	if !c.NoPointer {
		go publish(ctx, dir, k, urls)
	}
	mux := http.NewServeMux()
	mux.Handle("/id", pointer.ID(k, func() string { return at.Load().(string) }, coord.Public().String()))
	mux.Handle("POST "+api.JoinPath, auth.JoinHandler(k, pointer.Encode(k), code, limit))
	coord.Handle(mux)
	derp := relay.New()
	derp.SetVerifyClientFunc(coord.Known)
	relay.Handle(mux, derp)
	routes := http.NewServeMux()
	routes.Handle("/", harness.Handler(ctx, h))
	routes.HandleFunc("PUT "+api.ProviderPath, noContent(func(r *http.Request) error {
		return setProvider(path, r.PathValue("name"), r.Body, h.SetProviders)
	}))
	logins := &logins{ctx: ctx, path: path, serve: h.SetProviders, m: map[string]*login{}}
	routes.HandleFunc("DELETE "+api.ProviderPath, noContent(func(r *http.Request) error {
		logins.stop(r.PathValue("name"))
		return removeProvider(path, r.PathValue("name"), h.SetProviders)
	}))
	routes.HandleFunc("POST "+api.ProviderLoginPath, logins.start)
	routes.HandleFunc("POST "+api.ProviderLoginCodePath, logins.paste)
	routes.HandleFunc("GET "+api.ProviderLoginPath, logins.get)
	a := &machine{dir: dir, path: path, k: k, noPointer: c.NoPointer, at: func() string { return at.Load().(string) }, coord: coord, pool: pool}
	a.handle(routes)
	go ship(ctx, dir, path)
	// The port is taken before the apps start: a daemon that calls
	// $MAINPLANE_URL as it starts waits for Serve, and is not refused.
	ln, err := net.Listen("tcp", c.HTTP)
	if err != nil {
		return fmt.Errorf("%w (\"http\" in %s)", err, path)
	}
	am, err := apps.New(ctx, h, dir, k, pointer.Encode(k), "http://"+c.HTTP)
	if err != nil {
		return err
	}
	defer am.Close()
	am.Routes(routes)
	handler := am.Handler(store.Bearer(limit, routes), routes)
	ui := web.Handler(handler)
	mux.Handle("/", ui)
	routes.Handle("GET "+api.DSPath, ui) // for keys on the mesh listener, which has no ui in front
	srv := &http.Server{Addr: c.HTTP, Handler: mux}
	if c.URL != "" {
		srv.Handler = proxied(mux)
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
		_ = derp.Close()
	}()
	if err := h.Resume(ctx); err != nil {
		return err
	}
	defer h.SaveCache() // so the next start reads only what changes from here
	log.Printf("server: http on %s, sessions in %s, %d api keys", c.HTTP, sessions, len(t[auth.Key]))
	errs := make(chan error, 4)
	go func() { errs <- srv.Serve(ln) }()
	go func() {
		ls, err := coord.Listen(ctx, filepath.Join(dir, "mesh"), "http://"+c.HTTP, worker.Port, worker.APIPort)
		if err != nil {
			errs <- err
			return
		}
		// The CLI on a worker, over the mesh: no tunnel, so no CF-Connecting-IP
		// to trust; the limit counts the node's address.
		go func() {
			errs <- http.Serve(ls[1], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.Header.Del("CF-Connecting-IP")
				handler.ServeHTTP(w, r)
			}))
		}()
		errs <- pool.Serve(ls[0], coord.Node)
	}()
	up := func(url string) {
		log.Printf("server: reached at %s", url)
		_ = os.Remove(filepath.Join(dir, tunnelFailed)) // GET / shows it only until the tunnel is up
		at.Store(url)
		go a.prove(ctx, url)
		coord.Relay(url)
		select {
		case <-urls:
		default:
		}
		urls <- url
	}
	// for Reached, which a service's log does not reach
	failed := func(err error) { _ = os.WriteFile(filepath.Join(dir, tunnelFailed), []byte(err.Error()), 0o600) }
	tunneled := make(chan struct{})
	go func() {
		defer close(tunneled)
		err := reached(ctx, c, dir, up, failed)
		if ctx.Err() == nil {
			failed(err)
		}
		errs <- err
	}()
	if err = <-errs; ctx.Err() != nil {
		err = nil
	}
	cancel()
	<-tunneled // so cloudflared has exited, not left running
	return err
}

// way is why c gives the harness no one way in, if it does not.
func (c Config) way() error {
	if host, _, _ := net.SplitHostPort(c.HTTP); !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("http %q: the server listens on loopback only, such as 127.0.0.1:8080; the tunnel or your proxy is the one way in", c.HTTP)
	}
	if u, err := url.Parse(c.URL); c.URL != "" && (c.Tunnel != nil || err != nil || u.Hostname() == "" || c.URL != "https://"+u.Hostname()) {
		return fmt.Errorf("url %q: https://<host>, with no port or path, that your proxy carries to http, and no tunnel beside it", c.URL)
	}
	return nil
}

// reached carries the harness URL to the harness until ctx ends, and calls up
// with the URL each time it is: the user's own proxy does at once, a tunnel
// each time cloudflared starts, and failed with why a quick tunnel did not.
func reached(ctx context.Context, c Config, dir string, up func(url string), failed func(error)) error {
	switch {
	case c.URL != "":
		up(c.URL)
		<-ctx.Done()
		return ctx.Err()
	case c.Tunnel != nil:
		return tunnel.Own(ctx, dir, c.Tunnel.URL, c.Tunnel.Token, "http://"+c.HTTP, up)
	}
	return tunnel.Quick(ctx, dir, "http://"+c.HTTP, up, failed)
}

// proxied is h behind the user's own proxy, not cloudflared, so a client may
// send any CF-Connecting-IP: the proxy's own X-Forwarded-For hop, the last,
// is the client.
func proxied(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("CF-Connecting-IP")
		if f := r.Header.Values("X-Forwarded-For"); len(f) > 0 {
			hops := strings.Split(f[len(f)-1], ",")
			r.Header.Set("CF-Connecting-IP", strings.TrimSpace(hops[len(hops)-1]))
		}
		h.ServeHTTP(w, r)
	})
}

// keyMu keeps two config writes at once, of providers or drives, from
// writing over each other, and keeps reads apart from them: Windows fails a
// rename over a file that is open.
var keyMu sync.RWMutex

// loadConfig is Load for a reader in the running harness.
func loadConfig(path string) (Config, error) {
	keyMu.RLock()
	defer keyMu.RUnlock()
	return Load(path)
}

// setProvider makes the body, a Provider, the provider name in the config at
// path: the fields it sets replace the ones there, so a key alone renews the
// key of a provider the config has. A provider with a url of its own, such as
// a local server, may have no key, and a key goes only to the url it came
// with: a body with a url and no key leaves the provider none. It serves the
// providers it makes at once: the README runs mainplane new right after
// mainplane key, sooner than the watch rereads.
func setProvider(path, name string, body io.Reader, serve func(map[string]provider.Provider)) error {
	b, err := io.ReadAll(io.LimitReader(body, maxKey+1))
	if err != nil {
		return err
	}
	var in Provider
	if len(b) > maxKey || json.Unmarshal(b, &in) != nil {
		return fmt.Errorf("the body is a provider of at most %d bytes: {\"shape\",\"key\",\"url\",\"region\",\"session\"}", maxKey)
	}
	in.Key = strings.TrimSpace(in.Key)
	if in.Key == "" && os.ExpandEnv(in.URL) == "" || strings.ContainsAny(in.Key, "\r\n") {
		return errors.New("a key is one line; only a provider with a url takes none")
	}
	return saveProvider(path, name, in, serve)
}

// saveProvider writes in over the provider name in the config at path, each
// field in sets, and the key with a url, and serves the providers. The lock holds the write and serve
// in one order.
func saveProvider(path, name string, in Provider, serve func(map[string]provider.Provider)) error {
	keyMu.Lock()
	defer keyMu.Unlock()
	c, err := Load(path)
	if err != nil {
		return err
	}
	if c.Providers == nil {
		c.Providers = map[string]Provider{}
	}
	p := c.Providers[name]
	if in.URL != "" {
		p.Key = "" // the key there was for the url there
	}
	for _, f := range [][2]*string{{&p.Shape, &in.Shape}, {&p.Key, &in.Key}, {&p.URL, &in.URL}, {&p.Region, &in.Region}, {&p.Session, &in.Session}} {
		if *f[1] != "" {
			*f[0] = *f[1]
		}
	}
	p.ContextLimit = cmp.Or(in.ContextLimit, p.ContextLimit)
	c.Providers[name] = p
	ps, err := providers(filepath.Dir(path), c.Providers)
	if err != nil {
		return err
	}
	if err := saveConfig(path, c); err != nil {
		return err
	}
	serve(ps)
	return nil
}

// noContent answers 204 when do succeeds and 400 with its error when not.
func noContent(do func(*http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := do(r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// removeProvider takes the provider name out of the config at path and
// serves the rest. A session on it fails at its next step. A sign-in's dir,
// where its tokens are, goes with it: Disconnect signs out.
func removeProvider(path, name string, serve func(map[string]provider.Provider)) error {
	keyMu.Lock()
	defer keyMu.Unlock()
	c, err := Load(path)
	if err != nil {
		return err
	}
	p, ok := c.Providers[name]
	if !ok || name != filepath.Base(name) || !filepath.IsLocal(name) {
		return fmt.Errorf("no provider %q", name)
	}
	delete(c.Providers, name)
	ps, err := providers(filepath.Dir(path), c.Providers)
	if err != nil {
		return err
	}
	if provider.Logins[p.Shape] != nil {
		if err := os.RemoveAll(providerDir(filepath.Dir(path), name)); err != nil {
			return err
		}
	}
	if err := saveConfig(path, c); err != nil {
		return err
	}
	serve(ps)
	return nil
}

// linked is why the config's drives cannot be served on its links, or nil.
func (c Config) linked() error {
	if l := coordinator.Unlinked(c.Links, c.Drives); len(l) > 0 {
		return fmt.Errorf("a drive's server and its workers must be linked: add %v to links", l)
	}
	return nil
}

// startConfig is the config at path as the harness starts on it. Each link
// its drives need and do not have is added to the file, and the log says
// so: a config from before drives needed links has them after its first
// start.
func startConfig(path string) (Config, error) {
	c, err := Load(path)
	if err != nil {
		return c, err
	}
	if err := c.way(); err != nil {
		return c, err
	}
	l := coordinator.Unlinked(c.Links, c.Drives)
	if len(l) == 0 {
		return c, nil
	}
	log.Printf("server: config: the drives need links; added %v", l)
	c.Links = append(c.Links, l...)
	keyMu.Lock()
	defer keyMu.Unlock()
	return c, saveConfig(path, c)
}

// setDrives applies the drives and sends each worker its own. A drive that
// cannot be served is a config error in the log; the others are served.
func setDrives(coord *coordinator.Coordinator, pool *harness.Pool, ds map[string]coordinator.Drive) {
	for _, err := range coord.SetDrives(ds) {
		log.Printf("server: config: %v", err)
	}
	pool.Resend()
}

// publish puts each URL from urls on the pointer, with the network name in
// dir, again daily so neither expires, and a minute after a failure.
func publish(ctx context.Context, dir string, k ed25519.PrivateKey, urls <-chan string) {
	url, wait := "", republish
	for {
		select {
		case <-ctx.Done():
			return
		case url = <-urls:
		case <-time.After(wait):
		}
		wait = republish
		n, err := LoadNetwork(dir)
		if err == nil {
			err = pointer.Claim(ctx, k, n.Name)
		}
		if err == nil {
			err = pointer.Publish(ctx, k, url)
		}
		if err != nil {
			log.Printf("server: %v; again in %s", err, publishRetry)
			wait = publishRetry
		}
	}
}

// watch applies the config at path each time it changes, and logs one it
// cannot apply: the harness keeps what it had.
func watch(ctx context.Context, path string, apply func(Config) error) {
	var mod time.Time
	if fi, err := os.Stat(path); err == nil {
		mod = fi.ModTime()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(reread):
		}
		fi, err := os.Stat(path)
		if err != nil || fi.ModTime().Equal(mod) {
			continue
		}
		mod = fi.ModTime()
		c, err := loadConfig(path)
		if err == nil {
			err = c.linked()
		}
		if err == nil {
			err = apply(c)
		}
		if err != nil {
			log.Printf("server: %s: %v; the config before it holds", path, err)
			continue
		}
		log.Printf("server: %s applied: %d providers, %d links, %d drives; any other change applies at the next start", path, len(c.Providers), len(c.Links), len(c.Drives))
	}
}
