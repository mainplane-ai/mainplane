package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/provider"
)

// TestLoginJoin starts a login twice: the second start has the first's link,
// a wrong paste leaves it open, and once it failed a start makes a new one.
func TestLoginJoin(t *testing.T) {
	n := 0
	provider.Logins["test"] = func(ctx context.Context, _ string, show func(provider.Prompt), paste <-chan string) error {
		n++
		show(provider.Prompt{URL: fmt.Sprintf("https://x/?state=%d", n), Paste: true, Check: func(text string) (string, string) {
			if text == "wrong" {
				return "", "That is wrong."
			}
			return text, ""
		}})
		select {
		case text := <-paste:
			return errors.New("program output: " + text)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer delete(provider.Logins, "test")
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	ls := &logins{ctx: t.Context(), path: path, m: map[string]*login{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{name}", ls.start)
	mux.HandleFunc("GET /{name}", ls.get)
	mux.HandleFunc("POST /{name}/code", ls.paste)
	call := func(method, path, body string) (int, string, provider.LoginState) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var st provider.LoginState
		_ = json.Unmarshal(w.Body.Bytes(), &st)
		return w.Code, strings.TrimSpace(w.Body.String()), st
	}
	const start = `{"shape":"test"}`
	_, _, a := call("POST", "/p", start)
	_, _, b := call("POST", "/p", start)
	if a.State != "pending" || a.URL == "" || a.URL != b.URL {
		t.Fatalf("starts: %+v, then %+v", a, b)
	}
	if code, body, _ := call("POST", "/p/code", `{"code":"wrong"}`); code != http.StatusBadRequest || body != "That is wrong." {
		t.Fatalf("wrong paste: %d %s", code, body)
	}
	if _, _, st := call("GET", "/p", ""); st.State != "pending" {
		t.Fatalf("after a wrong paste: %+v", st)
	}
	if code, body, _ := call("POST", "/p/code", `{"code":"refused"}`); code != http.StatusNoContent {
		t.Fatalf("paste: %d %s", code, body)
	}
	<-ls.m["p"].done
	if _, _, st := call("GET", "/p", ""); st.State != "failed" || strings.Contains(st.Error, "program output") {
		t.Fatalf("after a refusal: %+v", st)
	}
	if _, _, c := call("POST", "/p", start); c.State != "pending" || c.URL == a.URL {
		t.Fatalf("start after a refusal: %+v", c)
	}
	ls.stop("p")
}

func TestLoggable(t *testing.T) {
	err := errors.New("claude: visit: https://claude.com/authorize?code=true&state=SECRET\nGet \"http://localhost:1/callback?code=SECRET\": refused")
	if got := loggable(err); got != `claude: visit: https://claude.com/authorize?... Get "http://localhost:1/callback?...": refused` {
		t.Fatal(got)
	}
}
