package server

import (
	"context"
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

func TestPasted(t *testing.T) {
	for _, c := range []struct {
		text, want string
		ok         bool
	}{
		{" abc\n #state1 \n", "abc#state1", true},
		{"http://localhost:1/callback?code=abc&state=state1", "http://localhost:1/callback?code=abc&state=state1", true},
		{"abc", "abc", false},
		{"abc#stat", "abc#stat", false},
		{"abc#state0", "abc#state0", false},
	} {
		if got, ok := pasted(c.text, "https://claude.ai/authorize?code=true&state=state1"); got != c.want || ok != c.ok {
			t.Errorf("%q: %q, %v", c.text, got, ok)
		}
	}
}

// TestLogin starts a login twice, which is one login, and ends it with a
// refused code: its state has no program output, and the next start is new.
func TestLogin(t *testing.T) {
	n := 0
	provider.Logins["test"] = func(ctx context.Context, _, _ string, show func(provider.Prompt), paste <-chan string) error {
		n++
		show(provider.Prompt{URL: fmt.Sprintf("https://x/?state=s%d", n)})
		select {
		case text := <-paste:
			return errors.New("program output: " + text)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer delete(provider.Logins, "test")
	ls := &logins{ctx: t.Context(), path: filepath.Join(t.TempDir(), "config.json"), m: map[string]*login{}}
	if err := os.WriteFile(ls.path, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	call := func(h http.HandlerFunc, body, want string) {
		t.Helper()
		r, w := httptest.NewRequest("POST", "/", strings.NewReader(body)), httptest.NewRecorder()
		r.SetPathValue("name", "p")
		if h(w, r); !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), "output") {
			t.Fatalf("%s: %s, want %s", body, w.Body, want)
		}
	}
	call(ls.start, `{"shape":"test"}`, "state=s1")
	call(ls.start, `{"shape":"test"}`, "state=s1")
	call(ls.paste, `{"code":"abc#s0"}`, "earlier sign-in")
	call(ls.paste, `{"code":"abc#s1"}`, "")
	<-ls.m["p"].done
	call(ls.get, "", "The sign-in ended")
	if left, err := os.ReadDir(accountDir(filepath.Dir(ls.path), "p", "")); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	call(ls.start, `{"shape":"test","account":"new"}`, "state=s2")
	call(ls.start, `{"shape":"test"}`, "state=s3") // another account ends the one before
}
