package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
	"github.com/mainplane-ai/mainplane/pkg/version"
)

// used is u's plan and windows, a window with no number as a dash.
func used(u api.PlanUsage) string {
	s := u.Plan
	for _, w := range u.Windows {
		n := "-"
		if w.Percent != nil {
			n = fmt.Sprint(*w.Percent)
		}
		s += fmt.Sprintf(" %s:%s", w.Name, n)
		if !w.Resets.IsZero() {
			s += "@" + w.Resets.Format("15")
		}
	}
	return s
}

// A step that fails at the limit, as claude 2.1.307 says it, gives its
// reading: it is the one that says when to come back.
func TestClaudeUsageAtLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	reset := time.Now().Add(time.Hour).Unix()
	bin := filepath.Join(dir, "programs", "claude-"+claudeVersion, "claude")
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		bin: fmt.Sprintf(`#!/bin/sh
cat >/dev/null
echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","unifiedWindows":{"five_hour":{"utilization":1,"resetsAt":%d},"seven_day":{"utilization":0.29,"resetsAt":%d}}}}'
echo '{"type":"result","subtype":"success","is_error":true,"result":"You have hit your session limit"}'
exit 1
`, reset, reset),
		filepath.Join(dir, ".claude.json"): `{"oauthAccount":{"planDisplayName":"Ultra"}}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p := ClaudeCode(dir, filepath.Join(dir, "programs"))
	msg := statefile.Record{Header: statefile.Header{Kind: statefile.Message, ID: "m1", Type: "text/plain"}, Body: []byte("a")}
	_, err := p.Step(t.Context(), nil, Request{Model: "m", Context: []statefile.Record{msg}}, func(statefile.Record) {})
	if err == nil || !strings.Contains(err.Error(), "session limit") {
		t.Fatal(err)
	}
	at := time.Unix(reset, 0).UTC().Format("15")
	if u, err := p.Usage(t.Context()); err != nil || used(u) != "Ultra 5h:100@"+at+" week:29@"+at {
		t.Fatalf("%s, %v", used(u), err)
	}
}

// Of steps in parallel the last sent one's limits stay, whatever the order
// they end in. A window past its reset, and one claude gave no number, have
// none.
func TestClaudeUsageOrder(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if err := os.WriteFile(filepath.Join(dir, claudeCreds), []byte(`{"claudeAiOauth":{"subscriptionType":"max"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		if u, err := claudeUsage(dir); err != nil || used(u) != want {
			t.Fatalf("got %q, want %q, %v", used(u), want, err)
		}
	}
	keep := func(sent time.Time, windows string) {
		t.Helper()
		if err := keepLimits(dir, sent, json.RawMessage(`{"unifiedWindows":`+windows+`}`)); err != nil {
			t.Fatal(err)
		}
	}
	check("Max")
	later := now.Add(time.Hour)
	at := later.UTC().Format("15")
	keep(now, fmt.Sprintf(`{"seven_day":{"utilization":0.2,"resetsAt":%d}}`, later.Unix()))
	keep(now.Add(-time.Minute), fmt.Sprintf(`{"seven_day":{"utilization":0.9,"resetsAt":%d}}`, later.Unix()))
	check("Max week:20@" + at)
	keep(now.Add(time.Second), fmt.Sprintf(`{"five_hour":{"utilization":0.9,"resetsAt":%d},"seven_day":{"resetsAt":%d}}`, now.Unix()-1, later.Unix()))
	check("Max 5h:- week:-@" + at)
	if err := dropLimits(dir); err != nil {
		t.Fatal(err)
	}
	check("Max")
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// OpenCode Go and xAI are asked once for views that open together, under our
// own name. A 0 they say is 0, and a percent they leave out is not.
func TestFetchedUsage(t *testing.T) {
	dir := t.TempDir()
	if err := xaiSave(dir, xaiCreds{}, tokenResponse{AccessToken: "k", RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	defer func() { http.DefaultClient.Transport = nil }()
	usage := Shapes["anthropic"](Config{URL: goPlanURL + "/anthropic", Key: "k"}).Usage
	for _, c := range []struct {
		usage             func(context.Context) (api.PlanUsage, error)
		url, reply, want  string
		status, wantAsked int
	}{
		{usage, "https://opencode.ai/inference/go/v1/usage", `no Go`, "", 403, 2},
		{usage, "https://opencode.ai/inference/go/v1/usage", `{"usage":{"monthly":{"percent":6,"resetsAt":"2027-01-23T07:00:00.000Z"},"rolling":{"percent":0,"resetsAt":"2027-01-01T03:00:00.000Z"}}}`, " 5h:0@03 month:6@07", 200, 1},
		{XAIOAuth("", dir).Usage, grokUsageURL, `{"config":{"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","end":"2027-01-06T05:54:00Z"}}}`, " week:-@05", 200, 1},
		{XAIOAuth("", dir).Usage, grokUsageURL, `{"config":{"creditUsagePercent":99.7,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","end":"2027-01-06T05:54:00Z"}}}`, " week:99@05", 200, 1},
	} {
		asked := 0
		http.DefaultClient.Transport = trip(func(r *http.Request) (*http.Response, error) {
			asked++
			if r.URL.String() != c.url || r.Header.Get("Authorization") != "Bearer k" || r.UserAgent() != "mainplane/"+version.V {
				t.Errorf("asked %s as %q", r.URL, r.UserAgent())
			}
			return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader(c.reply))}, nil
		})
		for range 2 {
			if u, err := c.usage(t.Context()); (err == nil) != (c.status == 200) || used(u) != c.want {
				t.Errorf("%s: got %q, %v", c.want, used(u), err)
			}
		}
		if asked != c.wantAsked {
			t.Errorf("%s: asked %d times", c.want, asked)
		}
	}
}
