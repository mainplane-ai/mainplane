package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/auth"
	"github.com/mainplane-ai/mainplane/pkg/mesh"
	"github.com/mainplane-ai/mainplane/pkg/pointer"
	"github.com/mainplane-ai/mainplane/pkg/release"
	"github.com/mainplane-ai/mainplane/pkg/tunnel"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// A started harness listens within a second; one that has not after this
// failed, and its log says why. Its tunnel takes longer: the first start
// downloads cloudflared, about 50 MB.
const (
	startWait  = 10 * time.Second
	tunnelWait = 3 * time.Minute
	// Cloudflare mostly gives a quick tunnel its URL in seconds. When it has
	// not after this, the user hears why install still waits.
	slowWait = time.Minute
	// Behind the user's own proxy nothing has to start: the URL answers at
	// once, or a part the user set up is wrong.
	urlWait = 20 * time.Second
)

// tunnelFailed, in Dir, is why the harness's tunnel last stopped it or did not
// start while it tries again. Install and Move remove it before they start the
// harness, and Reached fails with it at once.
const tunnelFailed = "tunnel-failed.txt"

// Dir is the installed harness's, and Conf the config it runs from. Admin
// serves the sessions drive from Dir on Linux.
var (
	Dir  = pointer.Dir
	Conf = filepath.Join(Dir, pointer.Config)
)

// adminAgents is admin's root AGENTS.md, which install writes in its scratch
// when none is there: what only the worker on the harness's machine can do.
// Every session with admin reads it whole. Conf, then logs.
const adminAgents = `# Admin:
- This worker is called admin, a reserved name for workers
- The worker is on the machine that runs mainplane-server, the Mainplane server
- Because you have access to admin and are reading this, you are acting as a Mainplane admin agent
- You have full access to the config of mainplane-server, secrets, rules, and access to all connected workers
- You must be careful and responsible with these permissions
- If the user wants agents without admin access, their sessions should not include the admin worker
- The mainplane CLI here is logged in to this server with a full API key. mainplane --help lists every verb
- You can change this session's workers: mainplane workers <session id> <name>..., the whole list, admin included
- Server config: %s. Providers, links and drives apply when it is saved. It holds the provider keys: never print it whole
- Server logs: %s
- Remember that the mainplane-server and worker are open source and the code can be referenced
`

// envProviders are the providers Default takes from the environment, by the
// variables each provider's own tools read. Their names, shapes and urls are
// the catalog's, in pkg/catalog/build/source.json: install runs before any
// network is sure.
var envProviders = map[string]Provider{
	"anthropic":  {Shape: "anthropic", Accounts: []Account{{ID: accountID("anthropic"), Key: "$ANTHROPIC_API_KEY"}}},
	"openai":     {Shape: "openai", Accounts: []Account{{ID: accountID("openai"), Key: "$OPENAI_API_KEY"}}},
	"google":     {Shape: "google", Accounts: []Account{{ID: accountID("google"), Key: "$GEMINI_API_KEY"}}},
	"bedrock":    {Shape: "bedrock", Accounts: []Account{{ID: accountID("bedrock"), Key: "$AWS_BEARER_TOKEN_BEDROCK"}}, Region: "$AWS_REGION"},
	"openrouter": {Shape: "openai-chat", Accounts: []Account{{ID: accountID("openrouter"), Key: "$OPENROUTER_API_KEY"}}, URL: "https://openrouter.ai/api/v1"},
}

// Default is the config install writes when given none and none is
// installed: the tunnel carries workers and connectors to port 8080 on
// loopback, and every provider whose key is set in this environment serves.
// With none set, keys go in the config after install.
func Default() Config {
	c := Config{Version: configVersion, HTTP: "127.0.0.1:8080", Providers: map[string]Provider{}}
	for name, p := range envProviders {
		if os.ExpandEnv(p.Accounts[0].Key) != "" {
			c.Providers[name] = p
		}
	}
	return c
}

// Expand fills provider values in from this process's environment, which a
// service will not have, and refuses a provider the harness does not know.
func (c *Config) Expand() error {
	for name, p := range c.Providers {
		p.Accounts = slices.Clone(p.Accounts)
		values := []*string{&p.URL, &p.Region}
		for i := range p.Accounts {
			values = append(values, &p.Accounts[i].Key)
		}
		for _, s := range values {
			if *s != "" && os.ExpandEnv(*s) == "" {
				return fmt.Errorf("provider %s: %s is empty; set it or put the value in the config. sudo drops the environment, and install asks for root itself", name, *s)
			}
			*s = os.ExpandEnv(*s)
		}
		c.Providers[name] = p
	}
	_, err := providers("", c.Providers)
	return err
}

// Install makes this machine run the harness at every boot, from a copy of an
// expanded c at Conf, or with keep from the config already there, as it is
// but for c's URL, which c becomes, and makes it the worker admin. It returns while the tunnel
// starts: the tokens it prints name no URL, and Reached waits for one. Dir is
// root's and the operator's alone: the config holds the keys, and admin runs
// code as the operator so that it may read and edit them.
func Install(c *Config, keep bool) (err error) {
	defer func() { // a server that runs on, or starts again, still reads Dir
		if err != nil {
			err = errors.Join(err, handBack())
		}
	}()
	if err := prepare(); err != nil {
		return err
	}
	_, err = os.Stat(Conf)
	b, _ := os.ReadFile(Conf) // none, or a broken one, is not old
	// stopped first: a v0.6 one that runs would write back a config with no keys
	if _, old, _ := Migrate(b); old {
		if err := stop(); err != nil {
			return err
		}
		if err := migrate(Conf); err != nil {
			return err
		}
	}
	write := !keep || err != nil
	if !write {
		if write, err = kept(c); err != nil {
			return err
		}
	} else if doNotTrack() {
		c.DataSharing = &DataSharing{Via: "DO_NOT_TRACK"}
	}
	if write {
		b, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(Conf, b, 0o600); err != nil {
			return err
		}
	}
	k, err := Key(Dir)
	if err != nil {
		return err
	}
	// before start, so it is the operator's, and before the lines that name it are printed
	if err := network(Dir, k, !c.NoPointer); err != nil {
		return err
	}
	// Root writes the auth table after start gives Dir to the operator. A file
	// root made then would be root's and the harness could not read it, so it
	// is made now. O_EXCL never writes through a link.
	f, err := os.OpenFile(Auth(Dir).Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.WriteString("{}")
		err = errors.Join(err, f.Close())
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := place(); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(Dir, tunnelFailed)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := start(); err != nil {
		return err
	}
	if err := answers(c.HTTP); err != nil {
		return err
	}
	if c.NoAdmin { // an admin worker an earlier install made goes
		return dropAdmin(pointer.Encode(k))
	}
	if err := admin(k); err != nil {
		return err
	}
	return agents()
}

// kept makes c the installed config, but for what c adds to it, and says
// whether that changed it. A URL given to install replaces how the kept
// config is reached. A flag given to install is added, never taken away.
func kept(c *Config) (bool, error) {
	given := *c
	var err error
	if *c, err = Load(Conf); err != nil {
		return false, err
	}
	if given.URL != "" {
		c.URL, c.Tunnel = given.URL, nil
	}
	changed := given.URL != "" || given.NoPointer && !c.NoPointer || given.NoAdmin && !c.NoAdmin
	c.NoPointer, c.NoAdmin = c.NoPointer || given.NoPointer, c.NoAdmin || given.NoAdmin
	return changed, nil
}

// writeAgents writes adminAgents at path unless something is there: a file is
// the user's to edit and stays as it is, and a link, even a dangling one, is
// never written through, since install runs as root. It reports whether it
// wrote.
func writeAgents(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = fmt.Fprintf(f, adminAgents, Conf, logs)
	return true, errors.Join(err, f.Close())
}

// admin makes this machine the worker admin of the harness with k, through
// the CLI the install line put beside this binary, which the worker install
// places as the machine's only one. A machine already a worker of this
// harness stays as it is. admin's token is in no line anyone sees. Its output
// is shown only when it fails.
func admin(k ed25519.PrivateKey) error {
	harness := pointer.Encode(k)
	if h, _, err := mesh.Joined(); err == nil && h == harness {
		return nil
	}
	n, err := LoadNetwork(Dir)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cli := filepath.Join(filepath.Dir(exe), "mainplane"+filepath.Ext(exe))
	if out, err := exec.Command(cli, "install", auth.Token(auth.Join, harness, adminSecret(k, n.Code))).CombinedOutput(); err != nil {
		return fmt.Errorf("the admin worker: %w: %s", err, out)
	}
	return nil
}

// dropAdmin uninstalls the worker on this machine if its join token is for
// harness. The token is on disk, so this holds while the worker is down or
// still starting, when it cannot say which harness it joined.
func dropAdmin(harness string) error {
	token, _, err := worker.Installed()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the worker on this machine: %w", err)
	}
	join, _, err := auth.Unpin(token)
	if err != nil {
		return fmt.Errorf("the worker on this machine: %w", err)
	}
	h, _, err := auth.Parse(auth.Join, join)
	if err != nil {
		return fmt.Errorf("the worker on this machine: %w", err)
	}
	if h == harness {
		return uninstallAdmin()
	}
	return nil
}

// uninstallAdmin removes the worker admin, and the CLI with it, which goes
// with the harness it was installed with.
func uninstallAdmin() error {
	if _, err := os.Stat(worker.Bin); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return run(worker.Bin, "uninstall")
}

// run is one command; its output is the error when it fails.
func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, out)
	}
	return nil
}

// Move makes the installed harness reached at url, behind the user's own
// proxy, or through t, or through a quick tunnel when both are none, restarts
// it, and returns its URL once workers can reach it there. Workers follow
// through the pointer. slow is Reached's.
func Move(url string, t *Tunnel, slow func()) (string, error) {
	c, err := Load(Conf)
	if err != nil {
		return "", fmt.Errorf("no installed server: %w", err)
	}
	c.URL, c.Tunnel = url, t
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(Conf, b, 0o600); err != nil {
		return "", err
	}
	if err := os.Remove(filepath.Join(Dir, tunnelFailed)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := restart(); err != nil {
		return "", err
	}
	k, err := Key(Dir)
	if err != nil {
		return "", err
	}
	return Reached(pointer.Encode(k), url, c.NoPointer, slow)
}

// Reached waits until workers can reach the harness with key where they find
// it, at url when the user's own proxy carries it, and returns that URL. With
// noPointer they find it where it says it is on loopback. A tunnel that stops
// the harness fails it at once. While the harness has no URL, as when
// Cloudflare is slow to publish a quick tunnel's name, it waits on for up to
// tunnel.NameWait, and calls slow once.
func Reached(key, url string, noPointer bool, slow func()) (string, error) {
	wait := tunnelWait
	if url != "" {
		wait = urlWait
	}
	start, slow := time.Now(), sync.OnceFunc(slow)
	for end := start.Add(wait); ; time.Sleep(time.Second) {
		if b, err := os.ReadFile(filepath.Join(Dir, tunnelFailed)); err == nil {
			return "", fmt.Errorf("the server could not start its tunnel, and tries again: %s", b)
		}
		u, err := url, error(nil)
		if noPointer {
			if u == "" {
				if u, err = pointer.Self(context.Background(), key); err == nil && u == "" {
					err = errors.New("its tunnel is starting")
				}
			}
			if err == nil {
				u, err = reach(context.Background(), key, u)
			}
		} else if u, err = reach(context.Background(), key, ""); err == nil && url != "" && u != url {
			err = fmt.Errorf("the pointer names %s, not yet %s", u, url)
		}
		if err == nil {
			return u, nil
		}
		if d := time.Since(start); url == "" && d > slowWait && d < tunnel.NameWait && starts(key) {
			slow()
			end = time.Now().Add(tunnelWait)
		}
		if time.Now().After(end) {
			return "", fmt.Errorf("workers cannot reach the server after %s: %w", time.Since(start).Round(time.Second), err)
		}
	}
}

// starts is whether the harness with key runs but has no URL yet.
func starts(key string) bool {
	u, err := pointer.Self(context.Background(), key)
	return err == nil && u == ""
}

// reach is the URL a worker finds the harness with key at, url when its token
// is pinned to one, else the pointer's, once the harness proves its key there
// and passes the WebSocket upgrade, as a worker needs.
func reach(ctx context.Context, key, url string) (string, error) {
	u, err := url, error(nil)
	if u == "" {
		u, err = pointer.Find(ctx, key, "")
	} else {
		err = pointer.Prove(ctx, key, u)
	}
	if err == nil {
		err = upgrades(ctx, u)
	}
	return u, err
}

// upgrades is nil when u passes a WebSocket upgrade through to the relay:
// workers reach the relay and the coordinator only through one.
func upgrades(ctx context.Context, u string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/derp", nil)
	if err != nil {
		return err
	}
	for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==", "Sec-WebSocket-Protocol": "derp"} {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("%s/derp answered %s to a WebSocket upgrade: the proxy must pass upgrades through, which workers need", u, resp.Status)
	}
	return nil
}

// answers waits for the harness to answer at addr as only it does: 401 to a
// request with no api key. Another program on the port is an error at once.
func answers(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	url := "http://" + net.JoinHostPort(host, port) + "/"
	client := http.Client{Timeout: time.Second}
	for end := time.Now().Add(startWait); ; time.Sleep(200 * time.Millisecond) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				return fmt.Errorf("%s answered %s, which the server never does: another program has port %s", url, resp.Status, port)
			}
			return nil
		}
		if time.Now().After(end) {
			if err := taken(addr); err != nil {
				return err
			}
			return fmt.Errorf("the server service started but did not answer at %s in %s; its log says why", url, startWait)
		}
	}
}

// taken says which program holds addr's port when the harness cannot listen
// there, so install fails naming it rather than with a harness that never
// answers. The port on every address is tried too: macOS lets root, who
// installs, listen on 127.0.0.1 over another user's program on all addresses,
// though it refuses the harness, which runs as the operator.
func taken(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	for _, a := range []string{addr, ":" + port} {
		ln, err := net.Listen("tcp", a)
		if err != nil {
			return fmt.Errorf("the server cannot listen on %s: %w%s; stop the program on port %s, or set \"http\" in %s to a free loopback port and install again", addr, err, holder(port), port, Conf)
		}
		if err := ln.Close(); err != nil {
			return err
		}
	}
	return nil
}

// holder is " by <command> (pid <pid>)" for the program listening on port,
// where lsof is there to say, else empty.
func holder(port string) string {
	out, _ := exec.Command("lsof", "-nP", "-iTCP:"+port, "-sTCP:LISTEN", "-Fpc").Output()
	var pid, cmd string
	for _, l := range strings.Split(string(out), "\n") {
		switch {
		case pid == "" && strings.HasPrefix(l, "p"):
			pid = l[1:]
		case cmd == "" && strings.HasPrefix(l, "c"):
			cmd = l[1:]
		}
	}
	if pid == "" {
		return ""
	}
	return fmt.Sprintf(" by %s (pid %s)", cmd, pid)
}

// place copies this binary to bin through a new file and renames. The old one
// moves aside first: see release.Aside. Installing from bin leaves it. The
// mode is set apart from the write, which the installer's umask would narrow.
func place() error {
	exe, err := os.Executable()
	if err != nil || exe == bin {
		return err
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(bin+".new", b, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(bin+".new", 0o755); err != nil {
		return err
	}
	old, err := release.Aside(bin)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(bin+".new", bin); err != nil {
		return errors.Join(err, os.Rename(old, bin))
	}
	return nil
}
