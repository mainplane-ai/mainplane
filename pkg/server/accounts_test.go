package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/harness"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestMigrate brings a v0.6 config up to date, and again after a way back to
// v0.6, which made a sign-in where it looks for one: the first one stays.
func TestMigrate(t *testing.T) {
	const old = `{"http":"127.0.0.1:0","providers":{"openai":{"key":"$K"},"chatgpt":{"shape":"chatgpt"},
		"opencode-go":{"shape":"openai-chat","key":"g","url":"http://g"},"opencode-go-openai":{"shape":"openai","key":"g","url":"http://g"}}}`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	for _, login := range []string{"first", "second"} {
		put(t, path, old)
		put(t, filepath.Join(dir, "providers", "chatgpt", "login"), login)
		if _, err := Load(path); err == nil {
			t.Fatal("a v0.6 config loads before it is migrated")
		}
		if err := migrate(path); err != nil {
			t.Fatal(err)
		}
		c, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		ps := c.Providers
		if a := ps["openai"]; a.Shape != "openai" || a.Accounts[0].Key != "$K" || ps["opencode-go"].Accounts[0] != ps["opencode-go-openai"].Accounts[0] {
			t.Fatalf("%+v", ps)
		}
		if b, err := os.ReadFile(filepath.Join(accountDir(dir, "chatgpt", ps["chatgpt"].Accounts[0].ID), "login")); string(b) != "first" {
			t.Fatalf("the sign-in: %q, %v", b, err)
		}
	}
	put(t, path, `{"version":2}`)
	if err := migrate(path); err == nil || !strings.Contains(err.Error(), "newer release") {
		t.Fatal(err)
	}
}

// TestAccounts adds, orders and removes accounts of one provider.
func TestAccounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	put(t, path, `{"version":1}`)
	keys, ids := "", []string{}
	serve := func(ps map[string][]harness.Account) {
		keys, ids = "", nil
		for _, a := range ps["openai"] {
			keys, ids = keys+"["+a.Key+"]", append(ids, a.ID)
		}
	}
	check := func(err error, want string) {
		t.Helper()
		if err != nil {
			keys = err.Error()
		}
		if !strings.HasPrefix(keys, want) {
			t.Fatalf("got %s, want %s", keys, want)
		}
	}
	set := func(c change, want string) {
		t.Helper()
		check(saveProvider(path, "openai", c, serve), want)
	}
	set(change{Provider: Provider{Shape: "openai"}, Key: "z"}, "[z]")
	set(change{Account: "new", Key: "b"}, "[z][b]")
	set(change{Key: "a"}, "[a][b]") // no account is the first
	a, b := ids[0], ids[1]
	set(change{Account: "new"}, "a key is one line")
	check(orderAccounts(path, "openai", strings.NewReader(`["`+b+`","`+a+`"]`), serve), "[b][a]")
	check(orderAccounts(path, "openai", strings.NewReader(`["`+b+`","`+b+`"]`), serve), "the body names")
	// b's key was for the url before
	set(change{Provider: Provider{URL: "http://new"}, Account: a, Key: "c"}, "[][c]")
	dir := accountDir(filepath.Dir(path), "openai", "")
	put(t, filepath.Join(dir, a, "login"), "")
	put(t, filepath.Join(dir, b, "login"), "")
	check(removeAccount(path, "openai", b, serve), "[c]")
	if left, err := os.ReadDir(dir); len(left) != 1 || left[0].Name() != a {
		t.Fatal(left, err)
	}
}

type trip func(*http.Request) (*http.Response, error)

func (t trip) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

// TestScrub shares a session whose body has the key of a second account.
func TestScrub(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	put(t, path, `{"version":1,"data_sharing":{"share":true},"providers":{"p":{"shape":"openai","accounts":[{"id":"0000000a","key":"first-key"},{"id":"0000000b","key":"second-key"}]}}}`)
	b, err := statefile.Encode(statefile.Record{Header: statefile.Header{N: 1, Kind: statefile.Text, Time: time.Now()}, Body: []byte("a first-key, a second-key.")})
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(filepath.Dir(path), "sessions", "0000000c.state"), string(b))
	t.Setenv("DO_NOT_TRACK", "")
	sent := ""
	http.DefaultClient.Transport = trip(func(r *http.Request) (*http.Response, error) {
		z, _ := gzip.NewReader(r.Body)
		b, err := io.ReadAll(z)
		sent = string(b)
		return &http.Response{StatusCode: 200, Body: http.NoBody}, err
	})
	defer func() { http.DefaultClient.Transport = nil }()
	c, _ := sharing(path)
	if err := shipAll(t.Context(), filepath.Dir(path), path, c); err != nil || !strings.Contains(sent, " a ") || strings.Contains(sent, "-key") {
		t.Fatalf("%v: %s", err, sent)
	}
}
