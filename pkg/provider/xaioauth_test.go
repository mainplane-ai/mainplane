package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// mockXAIAuth serves the device and token endpoints; token answers each poll
// or refresh in turn, the last one again. It counts the token calls and keeps
// the refresh tokens sent.
func mockXAIAuth(t *testing.T, token ...string) (*atomic.Int32, *[]string) {
	a, tick, slow := xaiAuth, xaiTick, xaiSlow
	t.Cleanup(func() { xaiAuth, xaiTick, xaiSlow = a, tick, slow })
	var n atomic.Int32
	var mu sync.Mutex
	var sent []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.URL.Path == "/oauth2/device/code" {
			if r.Form.Get("client_id") != xaiClient || r.Form.Get("referrer") != "mainplane" || !strings.Contains(r.Form.Get("scope"), "api:access") {
				t.Errorf("device form %v", r.Form)
			}
			_, _ = w.Write([]byte(`{"device_code":"d","user_code":"ABCD-1234","verification_uri":"https://x/d","verification_uri_complete":"https://x/d?code=ABCD-1234","expires_in":600,"interval":1}`))
			return
		}
		switch g := r.Form.Get("grant_type"); {
		case r.URL.Path != "/oauth2/token" || r.Form.Get("client_id") != xaiClient:
			t.Errorf("%s %v", r.URL.Path, r.Form)
		case g == "refresh_token":
			mu.Lock()
			sent = append(sent, r.Form.Get("refresh_token"))
			mu.Unlock()
		case g != "urn:ietf:params:oauth:grant-type:device_code" || r.Form.Get("device_code") != "d":
			t.Errorf("token form %v", r.Form)
		}
		b := token[min(int(n.Add(1)), len(token))-1]
		if strings.HasPrefix(b, "{\"error\"") {
			http.Error(w, b, http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(b))
	}))
	t.Cleanup(s.Close)
	xaiAuth, xaiTick, xaiSlow = s.URL, time.Millisecond, time.Millisecond
	return &n, &sent
}

const xaiGranted = `{"access_token":"a1","refresh_token":"r1","expires_in":900,"scope":"openid offline_access grok-cli:access api:access"}`

func TestXAILogin(t *testing.T) {
	for _, c := range []struct {
		name  string
		token []string
		want  string // in the error; "" is a sign-in
	}{
		{"pending then slow_down", []string{`{"error":"authorization_pending"}`, `{"error":"slow_down"}`, xaiGranted}, ""},
		{"denied", []string{`{"error":"authorization_pending"}`, `{"error":"access_denied"}`}, "denied"},
		{"expired", []string{`{"error":"expired_token"}`}, "expired"},
		{"refused account", []string{`{"error":"invalid_grant","error_description":"Access denied"}`}, "Access denied"},
		{"no tokens", []string{`{"scope":"api:access"}`}, "no access or refresh token"},
		{"no api:access", []string{`{"access_token":"a","refresh_token":"r","scope":"openid"}`}, "api:access"},
	} {
		t.Run(c.name, func(t *testing.T) {
			polls, _ := mockXAIAuth(t, c.token...)
			dir := t.TempDir()
			var shown Prompt
			err := xaiLogin(context.Background(), dir, "", func(p Prompt) { shown = p }, nil)
			if shown.Code != "ABCD-1234" || shown.URL != "https://x/d?code=ABCD-1234" {
				t.Fatalf("prompt %+v", shown)
			}
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("want %q, got %v", c.want, err)
				}
				return
			}
			if err != nil || polls.Load() != 3 {
				t.Fatalf("%v after %d polls", err, polls.Load())
			}
			fi, err := os.Stat(filepath.Join(dir, xaiCredFile))
			if err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
				t.Fatalf("creds file %v %v", fi, err)
			}
			if k, err := xaiToken(context.Background(), dir, ""); k != "a1" || err != nil {
				t.Fatalf("%q %v", k, err)
			}
		})
	}
}

// Concurrent refreshes are one; a refresh that returns no refresh token keeps
// the rotated one; a refused refresh asks for a new sign-in.
func TestXAIRefresh(t *testing.T) {
	n, sent := mockXAIAuth(t, `{"access_token":"a2","refresh_token":"r2","expires_in":3600}`, `{"access_token":"a3","expires_in":3600}`, `{"error":"invalid_grant"}`)
	dir := t.TempDir()
	if err := xaiSave(dir, xaiCreds{RefreshToken: "r1"}, tokenResponse{AccessToken: "a1", ExpiresIn: 60}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if k, err := xaiToken(context.Background(), dir, ""); k != "a2" || err != nil {
				t.Errorf("%q %v", k, err)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("%d refreshes", n.Load())
	}
	if k, err := xaiToken(context.Background(), dir, "a2"); k != "a3" || err != nil {
		t.Fatalf("%q %v", k, err)
	}
	var c xaiCreds
	b, _ := os.ReadFile(filepath.Join(dir, xaiCredFile))
	if json.Unmarshal(b, &c) != nil || c.RefreshToken != "r2" || strings.Join(*sent, ",") != "r1,r2" {
		t.Fatalf("creds %+v, refresh tokens sent %v", c, *sent)
	}
	_, err := xaiToken(context.Background(), dir, "a3")
	if !errors.As(err, new(configError)) || !strings.Contains(err.Error(), "mainplane signin "+filepath.Base(filepath.Dir(dir))) {
		t.Fatal(err)
	}
}

// Requests carry the token and encrypted reasoning; a 403 is xAI's own text,
// not retried.
func TestXAIRequest(t *testing.T) {
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer a1" || !strings.Contains(string(b), `"reasoning.encrypted_content"`) {
			t.Errorf("%s %s %s", r.URL.Path, r.Header.Get("Authorization"), b)
		}
		if calls.Load() == 1 {
			_, _ = w.Write([]byte(`data: {"type":"response.completed","response":{"id":"r","status":"completed","usage":{"input_tokens":1,"output_tokens":1,"cost_in_usd_ticks":2500}}}` + "\n\n"))
			return
		}
		http.Error(w, `{"code":"forbidden","error":"weekly usage limit reached for this plan"}`, http.StatusForbidden)
	}))
	defer api.Close()
	dir := t.TempDir()
	if err := xaiSave(dir, xaiCreds{RefreshToken: "r1"}, tokenResponse{AccessToken: "a1"}); err != nil {
		t.Fatal(err)
	}
	p := XAIOAuth(api.URL, dir)
	req := Request{Model: "grok-4.7", Context: []statefile.Record{{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain"}, Body: []byte("hi")}}}
	h, err := p.Step(context.Background(), &Conn{}, req, func(statefile.Record) {})
	if err != nil || string(h.Usage.Vendor) != `{"cost_in_usd_ticks":2500}` {
		t.Fatalf("%v %+v", err, h.Usage)
	}
	_, err = p.Step(context.Background(), &Conn{}, req, func(statefile.Record) {})
	if err == nil || !strings.Contains(err.Error(), "weekly usage limit reached for this plan") || calls.Load() != 2 {
		t.Fatalf("%v after %d calls", err, calls.Load())
	}
}
