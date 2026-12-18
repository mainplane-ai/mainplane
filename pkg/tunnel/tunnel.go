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
	// does after about 10 minutes without a connection: it retries "Tunnel
	// not found" forever. Its name, gone then too, is checked this often.
	nameCheck = time.Minute
	// A new quick tunnel's name resolves seconds after Cloudflare makes it,
	// but a resolver asked before then keeps the miss for up to 60s, the
	// trycloudflare.com negative TTL.
	nameWait = 90 * time.Second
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
// file, with the hostname Cloudflare gave it, which cloudflared ignores.
type credentials struct {
	AccountTag   string
	TunnelSecret []byte
	TunnelID     string
	Hostname     string
}

// Quick runs a quick tunnel to origin until ctx ends, and calls up with its
// URL each time cloudflared starts. dir keeps cloudflared and the tunnel's
// credentials, so a restart comes back at the same URL while Cloudflare keeps
// the tunnel, about 10 minutes after its last connection. It calls failed
// with why a tunnel did not start, and tries again later.
func Quick(ctx context.Context, dir, origin string, up func(url string), failed func(error)) error {
	bin, conf, err := prepare(ctx, dir)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "tunnel.json")
	for wait := restartWait; ; {
		c, fresh, err := quick(ctx, file)
		ok := false
		if err == nil {
			ok, err = named(ctx, c.Hostname, fresh)
		}
		switch {
		case ctx.Err() != nil:
		case err != nil:
			failed(err)
		case ok:
			up("https://" + c.Hostname)
			wait = restartWait
			err = watched(ctx, c.Hostname, func(ctx context.Context) error {
				return run(ctx, bin, conf, origin, nil, "--credentials-file", file, c.TunnelID)
			})
		case fresh:
			err = errors.Join(fmt.Errorf("new tunnel %s does not resolve after %s", c.Hostname, nameWait), os.Remove(file))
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
		if err := pause(ctx, run(ctx, bin, conf, origin, []string{"TUNNEL_TOKEN=" + token}), restartWait); err != nil {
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
// ctx ends, with env added and args after run. It returns once cloudflared
// has exited.
func run(ctx context.Context, bin, conf, origin string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, append([]string{"tunnel", "--config", conf, "--loglevel", "warn", "--url", origin, "run"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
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

// watched is run of a quick tunnel named host, stopped when host stops
// resolving, so the loop around it gets a new tunnel. A failed lookup, as
// while the network is down, stops nothing.
func watched(ctx context.Context, host string, run func(context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(nameCheck):
			}
			if ok, err := named(ctx, host, false); err == nil && !ok {
				cancel(fmt.Errorf("%s stopped resolving: Cloudflare dropped the tunnel", host))
				return
			}
		}
	}()
	err := run(ctx)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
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

// named is whether host resolves: at once for a saved tunnel's name, which
// goes when Cloudflare drops the tunnel, and within nameWait for a fresh one.
// It asks Cloudflare's resolver over HTTPS, so this machine's resolver never
// caches a miss for a name about to exist. A lookup that fails, as SERVFAIL
// does, is an error, not a missing name.
func named(ctx context.Context, host string, fresh bool) (bool, error) {
	client := http.Client{Timeout: 10 * time.Second}
	for end := time.Now().Add(nameWait); ; {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, dohAPI+host, nil)
		if err != nil {
			return false, err
		}
		req.Header.Set("Accept", "application/dns-json")
		resp, err := client.Do(req)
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
		if len(r.Answer) > 0 || !fresh || time.Now().After(end) {
			return len(r.Answer) > 0, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// quick is the tunnel saved in file, or a new one from Cloudflare, saved, and
// whether it is new.
func quick(ctx context.Context, file string) (credentials, bool, error) {
	var c credentials
	b, err := os.ReadFile(file)
	if err == nil {
		return c, false, json.Unmarshal(b, &c)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return c, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, quickAPI, nil)
	if err != nil {
		return c, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return c, false, err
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
		return c, false, fmt.Errorf("%s answered %s: %s", quickAPI, resp.Status, b)
	}
	c = credentials{AccountTag: r.Result.AccountTag, TunnelSecret: r.Result.Secret, TunnelID: r.Result.ID, Hostname: r.Result.Hostname}
	if b, err = json.Marshal(c); err != nil {
		return c, false, err
	}
	return c, true, os.WriteFile(file, b, 0o600)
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
