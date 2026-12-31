package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/version"
)

// What an account has used of its plan. OpenCode Go and xAI are asked when
// someone looks. Claude has no address for it that a program other than
// Claude Code may call: claude says it in each step, and the last one's is
// kept in the account's dir.
const (
	goPlanURL = "https://opencode.ai/inference/go" // of all three of its shapes
	// The Grok CLI's own backend, not documented; it takes our sign-in under
	// our own name.
	grokUsageURL = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	usageFresh   = time.Minute // so views that open together ask the vendor once
	usageTime    = 10 * time.Second
	limitsFile   = "usage.json"
)

// fetched is a Usage that asks the vendor with read and keeps the answer for
// usageFresh. A new key or sign-in builds a new Provider, which has none.
func fetched(read func(context.Context) ([]api.UsageWindow, error)) func(context.Context) (api.PlanUsage, error) {
	var mu sync.Mutex
	var last api.PlanUsage
	return func(ctx context.Context) (api.PlanUsage, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(last.At) < usageFresh {
			return last, nil
		}
		ctx, cancel := context.WithTimeout(ctx, usageTime)
		defer cancel()
		at := time.Now().UTC()
		ws, err := read(ctx)
		if err != nil {
			return api.PlanUsage{}, err
		}
		last = api.PlanUsage{At: at, Windows: ws}
		return last, nil
	}
}

// getUsage reads the JSON at url into out.
func getUsage(ctx context.Context, url, key string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "mainplane/"+version.V)
	bearer(req, key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return &httpError{name: "usage", status: resp.Status, code: resp.StatusCode, body: b}
	}
	return json.Unmarshal(b, out)
}

// window is a window whose vendor says it is used percent, nil for not said.
func window(name string, percent *float64, resets time.Time) api.UsageWindow {
	w := api.UsageWindow{Name: name, Resets: resets}
	if percent != nil {
		n := min(100, int(*percent+1e-6)) // 0.29 * 100 is a little under 29
		w.Percent = &n
	}
	return w
}

// goPlan is p with its Usage if c is OpenCode Go's.
func goPlan(c Config, p Provider) Provider {
	if strings.HasPrefix(c.URL, goPlanURL+"/") {
		p.Usage = fetched(func(ctx context.Context) ([]api.UsageWindow, error) { return goUsage(ctx, c.Key) })
	}
	return p
}

func goUsage(ctx context.Context, key string) ([]api.UsageWindow, error) {
	var r struct {
		Usage map[string]struct {
			Percent *float64  `json:"percent"`
			Resets  time.Time `json:"resetsAt"`
		} `json:"usage"`
	}
	if err := getUsage(ctx, goPlanURL+"/v1/usage", key, &r); err != nil {
		return nil, err
	}
	ws := []api.UsageWindow{}
	for _, n := range [][2]string{{"rolling", "5h"}, {"weekly", "week"}, {"monthly", "month"}} {
		if w, ok := r.Usage[n[0]]; ok {
			ws = append(ws, window(n[1], w.Percent, w.Resets))
		}
	}
	return ws, nil
}

// grokUsage is the plan's weekly pool. xAI left the percent out on the first
// day of a week and gave 2.0 the day after, so it may leave out a 0. Nothing
// it documents says so, and a percent left out stays not known.
func grokUsage(ctx context.Context, dir string) ([]api.UsageWindow, error) {
	key, err := xaiToken(ctx, dir, "")
	if err != nil {
		return nil, err
	}
	var r struct {
		Config struct {
			Percent *float64 `json:"creditUsagePercent"`
			Period  struct {
				Type string    `json:"type"`
				End  time.Time `json:"end"`
			} `json:"currentPeriod"`
		} `json:"config"`
	}
	if err := getUsage(ctx, grokUsageURL, key, &r); err != nil {
		return nil, err
	}
	if t := r.Config.Period.Type; t != "USAGE_PERIOD_TYPE_WEEKLY" {
		return nil, fmt.Errorf("xai-oauth: usage of a period %q, not a week", t)
	}
	return []api.UsageWindow{window("week", r.Config.Percent, r.Config.Period.End)}, nil
}

// limitsMu guards every limitsFile: steps of one account run in parallel.
var limitsMu sync.Mutex

func readLimits(dir string) (api.PlanUsage, error) {
	u := api.PlanUsage{Windows: []api.UsageWindow{}}
	b, err := os.ReadFile(filepath.Join(dir, limitsFile))
	if errors.Is(err, fs.ErrNotExist) { // no step yet
		return u, nil
	}
	if err != nil {
		return u, err
	}
	return u, json.Unmarshal(b, &u)
}

// keepLimits keeps the limits claude gave a step sent at sent, unless a step
// sent later has given its own: the vendor counts on in between, and an
// upgrade lowers the percent.
func keepLimits(dir string, sent time.Time, info json.RawMessage) error {
	var r struct {
		Windows map[string]struct {
			Used   *float64 `json:"utilization"` // of 1
			Resets int64    `json:"resetsAt"`    // Unix seconds
		} `json:"unifiedWindows"`
	}
	if err := json.Unmarshal(info, &r); err != nil {
		return fmt.Errorf("%w: %.200s", err, info)
	}
	u := api.PlanUsage{At: sent}
	for _, n := range [][2]string{{"five_hour", "5h"}, {"seven_day", "week"}, {"seven_day_overage_included", "fable_week"}} {
		w, ok := r.Windows[n[0]]
		if !ok {
			continue
		}
		if w.Used != nil {
			*w.Used *= 100
		}
		u.Windows = append(u.Windows, window(n[1], w.Used, time.Unix(w.Resets, 0).UTC()))
	}
	if u.Windows == nil {
		return nil
	}
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	limitsMu.Lock()
	defer limitsMu.Unlock()
	if had, err := readLimits(dir); err == nil && had.At.After(sent) { // one cut short by a crash is replaced
		return nil
	}
	return os.WriteFile(filepath.Join(dir, limitsFile), b, 0o600)
}

func dropLimits(dir string) error {
	limitsMu.Lock()
	defer limitsMu.Unlock()
	return os.RemoveAll(filepath.Join(dir, limitsFile)) // no error where there is none
}

// claudeUsage is the last limits claude gave, and the plan. Past its reset a
// window has begun anew, and what it is at is not known.
func claudeUsage(dir string) (api.PlanUsage, error) {
	limitsMu.Lock()
	defer limitsMu.Unlock()
	u, err := readLimits(dir)
	for i, w := range u.Windows {
		if time.Now().After(w.Resets) {
			u.Windows[i] = api.UsageWindow{Name: w.Name}
		}
	}
	_, u.Plan = claudeAccount(dir)
	return u, err
}
