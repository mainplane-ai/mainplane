// Package tunnel is a self-hosted harness's front door: a cloudflared child
// that carries one public HTTPS URL to the harness's loopback port, so the
// harness opens no inbound port and needs no domain.
package tunnel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// version is the cloudflared release every harness runs. A bump is a PR
	// that changes it and every sum in assets.
	version  = "2026.12.2"
	releases = "https://github.com/cloudflare/cloudflared/releases/download/"
	quickAPI = "https://api.trycloudflare.com/tunnel"
	dohAPI   = "https://cloudflare-dns.com/dns-query?type=A&name="
	// cloudflared rides out network loss on its own and exits only when it
	// cannot go on. Starting again at once would spin.
	restartWait = 5 * time.Second
	// A quick tunnel that fails to start waits twice as long as the one
	// before, up to this: trycloudflare.com refuses new tunnels to an address
	// that asks too often (429), and a name may not resolve for a while.
	maxWait = 10 * time.Minute
	// cloudflared does not exit when Cloudflare drops a quick tunnel, as it
	// does after about 10 minutes without a connection: it retries forever.
	// Its log and the tunnel's name, which can outlive the tunnel by 20
	// minutes, are checked this often.
	nameCheck = time.Minute
	// notFound is what this version of cloudflared logs for a dropped tunnel,
	// and not for a network that is down. Check it at a bump.
	notFound = "Tunnel not found"
	// A tunnel is dropped when it is not found for dropTime, in answers at
	// most dropGap apart: cloudflared's retries were up to 86s apart.
	dropTime = time.Minute
	dropGap  = 2 * time.Minute
	// Cloudflare does not drop a tunnel this new, so it is kept whatever the
	// log says: a new one every few minutes would meet the 429 limit.
	minAge = 10 * time.Minute
	// NameWait is how long a new quick tunnel is kept while its name does not
	// resolve. Cloudflare mostly publishes the name in seconds, but at times
	// takes 2 to 13 minutes. A new tunnel would start that wait again, and
	// count against the 429 limit.
	NameWait = 30 * time.Minute
	// A name not published yet is looked up this often.
	nameRetry = 5 * time.Second
)

// assets are the release file for each platform and the sha256 of the
// cloudflared binary in it: GitHub states it for a bare binary, and for a
// .tgz it is the sum of the file in it. Cloudflare ships no Windows arm64
// build; the amd64 one runs there under emulation.
var assets = map[string][2]string{
	"linux/amd64":   {"cloudflared-linux-amd64", "758796d8fdea3c095a6899865e50a7a80b99d12d63a6e0e881ac14dcb1da51c2"},
	"linux/arm64":   {"cloudflared-linux-arm64", "4dcab96c353485a9b7f3919c2762f2875560553469460c821a696b6f16e2d947"},
	"darwin/amd64":  {"cloudflared-darwin-amd64.tgz", "9baf2bba0c2d8e7cf4e78e7a452cd69a045d4c02d4b46e2267d2bb8e5230bbe7"},
	"darwin/arm64":  {"cloudflared-darwin-arm64.tgz", "fc141a98e7ea45a691b9c5b72fde614b1e5f17bf4ae3e499084a8da6d6595082"},
	"windows/amd64": {"cloudflared-windows-amd64.exe", "6957105acaf646bd45a85f651057bde93738a7124dc41d6324f8abfe530a7264"},
	"windows/arm64": {"cloudflared-windows-amd64.exe", "6957105acaf646bd45a85f651057bde93738a7124dc41d6324f8abfe530a7264"},
}

// credentials is a quick tunnel as cloudflared reads it from a credentials
// file, with what cloudflared ignores: the hostname Cloudflare gave it, and
// when it was made, until that name has resolved for a while.
type credentials struct {
	AccountTag   string
	TunnelSecret []byte
	TunnelID     string
	Hostname     string
	Pending      time.Time `json:",omitzero"`
}

// Quick runs a quick tunnel to origin until ctx ends, and calls up with its
// URL each time cloudflared starts, for a new tunnel once its name resolves.
// dir keeps cloudflared and the tunnel's credentials, so a restart comes back
// at the same URL while Cloudflare keeps the tunnel, about 10 minutes after
// its last connection. It calls failed with why a tunnel did not start, and
// tries again later.
func Quick(ctx context.Context, dir, origin string, up func(url string), failed func(error)) error {
	bin, conf, err := prepare(ctx, dir)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "tunnel.json")
	for wait := restartWait; ; {
		c, err := quick(ctx, file)
		ok := false
		if err == nil {
			ok, err = named(ctx, c.Hostname)
		}
		resolves := func() {
			ok, wait = true, restartWait
			up("https://" + c.Hostname)
		}
		switch {
		case ctx.Err() != nil:
		case err != nil:
			failed(err)
		case ok || time.Since(c.Pending) < NameWait:
			if ok {
				resolves()
			} else {
				log.Printf("tunnel: Cloudflare has not published %s yet; waiting", c.Hostname)
			}
			var d drops
			err = watched(ctx, c, file, ok, resolves, &d, func(ctx context.Context) error {
				return run(ctx, bin, conf, origin, &d, nil, "--credentials-file", file, c.TunnelID)
			})
		case !c.Pending.IsZero():
			err = errors.Join(fmt.Errorf("no DNS name for %s after %s: Cloudflare did not publish it", c.Hostname, NameWait), os.Remove(file))
			failed(err)
		default:
			err = errors.Join(fmt.Errorf("%s does not resolve: Cloudflare dropped the tunnel", c.Hostname), os.Remove(file))
		}
		if err := pause(ctx, err, wait); err != nil {
			return err
		}
		if !ok {
			wait = min(2*wait, maxWait)
		}
	}
}

// Own runs the user's own tunnel, by the token Cloudflare gave for it, until
// ctx ends, and calls up with url each time cloudflared starts. The user
// routes url to the tunnel and the tunnel to origin in Cloudflare.
func Own(ctx context.Context, dir, url, token, origin string, up func(url string)) error {
	bin, conf, err := prepare(ctx, dir)
	if err != nil {
		return err
	}
	for {
		up(url)
		// in the environment, since any local user can read a command line
		if err := pause(ctx, run(ctx, bin, conf, origin, os.Stderr, []string{"TUNNEL_TOKEN=" + token}), restartWait); err != nil {
			return err
		}
	}
}

// prepare fetches cloudflared into dir and writes its config there: bin and
// conf. cloudflared also reads a config at its default paths, where a user's
// own tunnel may route every host elsewhere. Its own file keeps that out.
func prepare(ctx context.Context, dir string) (bin, conf string, err error) {
	if bin, err = fetch(ctx, dir); err != nil {
		return "", "", err
	}
	conf = filepath.Join(dir, "cloudflared.yml")
	return bin, conf, os.WriteFile(conf, []byte("no-autoupdate: true\n"), 0o644)
}

// run is cloudflared at bin carrying a tunnel to origin until it exits or
// ctx ends, with its log to stderr, env added and args after run. It returns
// once cloudflared has exited.
func run(ctx context.Context, bin, conf, origin string, stderr io.Writer, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, append([]string{"tunnel", "--config", conf, "--loglevel", "warn", "--url", origin, "run"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stderr, stderr
	// On Linux the kernel kills cloudflared when the thread that started it
	// ends, so that thread stays this goroutine's until cloudflared exits.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := start(cmd)
	if err == nil {
		err = cmd.Wait()
	}
	if err != nil {
		return fmt.Errorf("cloudflared: %w", err)
	}
	return errors.New("cloudflared exited")
}

// drops passes cloudflared's log to stderr, and notes since when it says
// notFound.
type drops struct {
	mu          sync.Mutex
	first, last time.Time
}

func (d *drops) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(notFound)) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if time.Since(d.last) > dropGap {
			d.first = time.Now()
		}
		d.last = time.Now()
	}
	return os.Stderr.Write(p)
}

// sure is whether the log says so for long enough, and still does.
func (d *drops) sure() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last.Sub(d.first) >= dropTime && time.Since(d.last) <= dropGap
}

// watched is run of the quick tunnel c, saved in file, whose name resolves if
// ok. It calls resolves when the name of a new one does, and stops run when
// that takes longer than NameWait, the name stops resolving, or d is sure that
// Cloudflare dropped the tunnel, so the loop around it gets a new one. A failed
// lookup, as while the network is down, stops nothing.
func watched(ctx context.Context, c credentials, file string, ok bool, resolves func(), d *drops, run func(context.Context) error) error {
	saved, err := os.Stat(file)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	exited := make(chan error, 1)
	go func() { exited <- run(ctx) }()
	for {
		wait := nameCheck
		if !ok {
			wait = nameRetry
		}
		select {
		case err := <-exited:
			return err
		case <-time.After(wait):
		}
		if d.sure() && time.Since(saved.ModTime()) > minAge {
			cancel()
			<-exited
			return errors.Join(fmt.Errorf("%s is gone: Cloudflare dropped the tunnel", c.Hostname), os.Remove(file))
		}
		switch found, err := named(ctx, c.Hostname); {
		case err != nil:
		case !found && time.Since(c.Pending) > NameWait:
			cancel()
			<-exited
			return fmt.Errorf("%s does not resolve", c.Hostname)
		case found && !ok:
			ok = true
			resolves()
		case found && !c.Pending.IsZero():
			// only now, nameCheck later: some of Cloudflare's resolvers still
			// answer with the miss they kept in the first minute
			c.Pending = time.Time{}
			if err := c.save(file); err != nil {
				log.Printf("tunnel: %v", err)
			}
		}
	}
}

// pause logs why the tunnel stopped and waits, unless ctx ends first; then it
// is ctx's error.
func pause(ctx context.Context, err error, wait time.Duration) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	log.Printf("tunnel: %v; again in %s", err, wait)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// named is whether host resolves: a new tunnel's name does once Cloudflare
// publishes it, until Cloudflare drops the tunnel. It asks Cloudflare's
// resolver over HTTPS, so this machine's resolver never caches a miss for a
// name about to exist; Cloudflare's own keeps one for up to 60s. A lookup that
// fails, as SERVFAIL does, is an error, not a missing name.
func named(ctx context.Context, host string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dohAPI+host, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return false, err
	}
	var r struct {
		Status int // an RCODE: 0 NOERROR, 3 NXDOMAIN
		Answer []json.RawMessage
	}
	err = json.NewDecoder(resp.Body).Decode(&r)
	_ = resp.Body.Close()
	if err != nil {
		return false, fmt.Errorf("%s%s: %s: %w", dohAPI, host, resp.Status, err)
	}
	if r.Status != 0 && r.Status != 3 {
		return false, fmt.Errorf("%s%s: rcode %d", dohAPI, host, r.Status)
	}
	return len(r.Answer) > 0, nil
}

// save writes c to file, for cloudflared and the next start.
func (c credentials) save(file string) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(file, b, 0o600)
}

// quick is the tunnel saved in file, or a new one from Cloudflare, saved.
func quick(ctx context.Context, file string) (credentials, error) {
	var c credentials
	b, err := os.ReadFile(file)
	if err == nil {
		return c, json.Unmarshal(b, &c)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, quickAPI, nil)
	if err != nil {
		return c, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return c, err
	}
	defer func() { _ = resp.Body.Close() }()
	var r struct {
		Result struct {
			ID         string `json:"id"`
			Hostname   string `json:"hostname"`
			AccountTag string `json:"account_tag"`
			Secret     []byte `json:"secret"`
		} `json:"result"`
	}
	b, _ = io.ReadAll(resp.Body)
	if err := json.Unmarshal(b, &r); err != nil || r.Result.ID == "" || r.Result.Hostname == "" {
		return c, fmt.Errorf("%s answered %s: %s", quickAPI, resp.Status, b)
	}
	c = credentials{AccountTag: r.Result.AccountTag, TunnelSecret: r.Result.Secret, TunnelID: r.Result.ID, Hostname: r.Result.Hostname, Pending: time.Now()}
	return c, c.save(file)
}

// fetch is the path of this platform's cloudflared in dir, checked against
// its sum at every start, and downloaded when it is missing or differs.
func fetch(ctx context.Context, dir string) (string, error) {
	a, ok := assets[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return "", fmt.Errorf("no cloudflared for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	bin := filepath.Join(dir, "cloudflared-"+version)
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if b, err := os.ReadFile(bin); err == nil {
		if sum(b) == a[1] {
			return bin, nil
		}
		log.Printf("tunnel: %s does not match its sha256", bin)
	}
	url := releases + version + "/" + a[0]
	log.Printf("tunnel: downloading %s", url)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(a[0], ".tgz") {
		if b, err = untar(b); err != nil {
			return "", fmt.Errorf("%s: %s: %w", url, resp.Status, err)
		}
	}
	if s := sum(b); s != a[1] {
		return "", fmt.Errorf("%s: %s, cloudflared sha256 %s, not %s", url, resp.Status, s, a[1])
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(bin+".new", b, 0o755); err != nil {
		return "", err
	}
	return bin, os.Rename(bin+".new", bin)
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// untar is the cloudflared file in a gzipped tar.
func untar(b []byte) ([]byte, error) {
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	t := tar.NewReader(z)
	for {
		h, err := t.Next()
		if err != nil {
			return nil, fmt.Errorf("no cloudflared in the archive: %w", err)
		}
		if filepath.Base(h.Name) == "cloudflared" {
			return io.ReadAll(t)
		}
	}
}
