// Package release is how a binary becomes another release's. Every file comes
// from dl.mainplane.ai and counts only when its hash is in a SHA256SUMS the
// release key signed. A caller names a version, never a place or bytes, so
// whoever picks the version, a harness for its workers or a person for the
// harness, cannot make root run a binary we did not release. The key is
// ML-DSA-65 (FIPS 204), a signature built to resist forgery by a quantum
// computer, and a binary trusts only the key it was built with, so it ships
// long before one exists. The private half is the RELEASE_SIGNING_MLDSA_KEY secret that
// release.yml signs SHA256SUMS with (see ./sign). A download may take as long
// as it needs, but fails once no bytes arrive for a minute.
package release

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
	DL = "https://dl.mainplane.ai/" // every release's files, install scripts included, under its version
	// script is the latest release's install script for Linux and macOS; with
	// .ps1, for Windows.
	script = "https://mainplane.ai/install"
)

// Key is the release key's ML-DSA-65 public half, base64.
const Key = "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"

// InstallLines run the latest install script with args: on Linux and macOS,
// then on Windows.
func InstallLines(args string) (unix, windows string) {
	return "curl -fsSL " + script + " | sh -s -- " + args, "& ([scriptblock]::Create((irm " + script + ".ps1))) " + args
}

// Latest is the newest stable release, which release.yml writes on stable
// tags only.
func Latest() (string, error) {
	b, err := fetch("latest")
	return string(bytes.TrimSpace(b)), err
}

// Get is file of release v, checked against v's signed SHA256SUMS.
func Get(v, file string) ([]byte, error) {
	sums, err := signed(v)
	if err != nil {
		return nil, err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == file {
			want = f[0]
		}
	}
	if want == "" {
		return nil, fmt.Errorf("release %s has no %s", v, file)
	}
	b, err := fetch(v + "/" + file)
	if err != nil {
		return nil, err
	}
	if got := sha256.Sum256(b); hex.EncodeToString(got[:]) != want {
		return nil, fmt.Errorf("release %s: %s does not match SHA256SUMS", v, file)
	}
	return b, nil
}

// sums holds each release's SHA256SUMS once its signature checks out. A
// release's files never change, so an update fetches them once, not once for
// its changelog and again for its binary. Those Gets come one after another;
// two at once would each fetch and check, which costs time, not trust.
var sums sync.Map

// signed is release v's SHA256SUMS, signed by the release key.
func signed(v string) ([]byte, error) {
	if b, ok := sums.Load(v); ok {
		return b.([]byte), nil
	}
	b, err := fetch(v + "/SHA256SUMS")
	if err != nil {
		return nil, err
	}
	sig, err := fetch(v + "/SHA256SUMS.mldsa.sig")
	if err != nil {
		return nil, err
	}
	k, _ := base64.StdEncoding.DecodeString(Key)
	pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), k)
	if err != nil {
		return nil, err
	}
	if err := mldsa.Verify(pk, b, sig, nil); err != nil {
		return nil, fmt.Errorf("release %s: SHA256SUMS is not signed by the release key", v)
	}
	sums.Store(v, b)
	return b, nil
}

// Install puts release v's build of cmd for this machine at path. The new
// binary must say it is v. The old one moves aside: see Aside.
func Install(path, cmd, v string) error {
	name := cmd + "-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	b, err := Get(v, name)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", b, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(path+".new", 0o755); err != nil {
		return err
	}
	if err := says(path+".new", v, name); err != nil {
		return err
	}
	old, err := Aside(path)
	if err != nil {
		return err
	}
	if err := os.Rename(path+".new", path); err != nil {
		return errors.Join(err, os.Rename(old, path))
	}
	return nil
}

// InstallApp puts release v's macOS app bundle for this machine at app: the
// zip of its Contents unpacked beside it, then renamed over the old bundle,
// which goes. A binary still running from the old one keeps running.
func InstallApp(app, v string) error {
	name := "mainplane-darwin-" + runtime.GOARCH + ".app.zip"
	b, err := Get(v, name)
	if err != nil {
		return err
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return fmt.Errorf("release %s: %s: %w", v, name, err)
	}
	if err := errors.Join(os.RemoveAll(app+".new"), os.RemoveAll(app+".old")); err != nil {
		return err
	}
	for _, f := range z.File {
		if err := unzip(f, app+".new"); err != nil {
			return fmt.Errorf("release %s: %s: %w", v, name, err)
		}
	}
	// MkdirAll's modes are narrowed by root's umask, and every user runs the
	// bundle.
	if err := filepath.WalkDir(app+".new", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		return os.Chmod(p, 0o755)
	}); err != nil {
		return err
	}
	if err := says(filepath.Join(app+".new", "Contents", "MacOS", "mainplane"), v, name); err != nil {
		return err
	}
	if err := os.Rename(app, app+".old"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(app+".new", app); err != nil {
		return errors.Join(err, os.Rename(app+".old", app))
	}
	return os.RemoveAll(app + ".old")
}

// unzip writes f under dir with its mode, set apart from the write, which
// root's umask would narrow. InstallApp sets the modes of the directories.
func unzip(f *zip.File, dir string) error {
	if !filepath.IsLocal(f.Name) {
		return fmt.Errorf("%s is outside the bundle", f.Name)
	}
	p := filepath.Join(dir, f.Name)
	if f.FileInfo().IsDir() {
		return os.MkdirAll(p, 0o755)
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	b, err := io.ReadAll(r)
	if err := errors.Join(err, r.Close(), os.MkdirAll(filepath.Dir(p), 0o755)); err != nil {
		return err
	}
	if err := os.WriteFile(p, b, f.Mode().Perm()); err != nil {
		return err
	}
	return os.Chmod(p, f.Mode().Perm())
}

// says checks that the binary at path runs and says it is v.
func says(path, v, name string) error {
	out, err := exec.Command(path, "version").Output()
	if err != nil {
		return fmt.Errorf("release %s: %s does not run: %w", v, name, err)
	}
	if got := string(bytes.TrimSpace(out)); got != v {
		return fmt.Errorf("release %s: %s says it is %s", v, name, got)
	}
	return nil
}

// Aside renames path to a name of its own beside it and returns that name, so
// a new binary can take path. Windows renames a running binary but will not
// replace or delete it, and a TUI may run any old binary for days, so each
// gets a new name and the asides from before go only once nothing runs them.
// Elsewhere a rename replaces a running binary, so path stays where it is: on
// macOS each aside would be one more path client row in Privacy settings.
func Aside(path string) (string, error) {
	for _, f := range Asides(path) {
		_ = os.Remove(f) // one still running stays for a later Aside
	}
	if runtime.GOOS != "windows" {
		return path, nil
	}
	old := fmt.Sprintf("%s.old-%d", path, time.Now().UnixNano())
	return old, os.Rename(path, old)
}

// Asides are the old binaries Aside left beside path, and the .old that
// releases before it left. A directory that cannot be read has none: Aside's
// rename and uninstall's removals then fail on it by name.
func Asides(path string) []string {
	dir, base := filepath.Dir(path), filepath.Base(path)
	es, _ := os.ReadDir(dir)
	var m []string
	for _, e := range es {
		if n := e.Name(); n == base+".old" || strings.HasPrefix(n, base+".old-") {
			m = append(m, filepath.Join(dir, n))
		}
	}
	return m
}

// stall is how long fetch waits for the response or its next bytes. A slow
// link still finishes; a dead one fails.
var stall = time.Minute

func fetch(path string) ([]byte, error) {
	url := DL + path
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	t := time.AfterFunc(stall, func() { cancel(fmt.Errorf("%s: no data for %s", url, stall)) })
	defer t.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.Join(err, context.Cause(ctx))
	}
	t.Reset(stall) // the headers are bytes too
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	var b bytes.Buffer
	for p := make([]byte, 32<<10); ; {
		n, err := resp.Body.Read(p)
		b.Write(p[:n])
		t.Reset(stall)
		if err == io.EOF {
			return b.Bytes(), nil
		}
		if err != nil {
			return nil, errors.Join(err, context.Cause(ctx))
		}
	}
}
