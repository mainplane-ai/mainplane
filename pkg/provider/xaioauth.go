package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
)

// X Subscription (Grok) usage through xAI's device sign-in with the Grok
// CLI's public client, as xAI wrote it for pi (earendil-works/pi #6651).
// Requests are the openai envelope's at xAI's API, with the login's access
// token as the key; they count against the plan's weekly pool.
const (
	xaiURL    = "https://api.x.ai/v1"
	xaiClient = "b1a00492-073a-47ea-816f-4c329264a828"
	// api:access is the grant to infer; without it every request is a 403.
	xaiScopes   = "openid profile email offline_access grok-cli:access api:access"
	xaiReferrer = "mainplane" // xAI attributes the sign-in to the app that names itself here
	xaiCredFile = "xai.json"
)

// xaiAuth, xaiTick (the unit of the poll interval) and xaiSlow are vars for tests.
var (
	xaiAuth = "https://auth.x.ai"
	xaiTick = time.Second
	xaiSlow = 5 * time.Second // RFC 8628 3.5: slow_down adds 5 seconds
)

type xaiCreds struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Scope        string    `json:"scope"`
	Expires      time.Time `json:"expires"`
}

func XAIOAuth(url, dir string) Provider {
	return Provider{
		URL:      base(url, xaiURL) + "/responses",
		Envelope: respCache[xaiURL],
		Headers:  bearer,
		Token:    func(ctx context.Context, stale string) (string, error) { return xaiToken(ctx, dir, stale) },
		Usage:    fetched(func(ctx context.Context) ([]api.UsageWindow, error) { return grokUsage(ctx, dir) }),
	}
}

// xaiToken is chatgptToken for xAI: refreshes are single-flight, as a refresh
// rotates the refresh token, and one refused asks for a new sign-in.
func xaiToken(ctx context.Context, dir, stale string) (string, error) {
	refreshMu.Lock()
	defer refreshMu.Unlock()
	var c xaiCreds
	b, err := os.ReadFile(filepath.Join(dir, xaiCredFile))
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if errors.Is(err, fs.ErrNotExist) || err == nil && c.RefreshToken == "" {
		return "", configError{fmt.Errorf("xai-oauth: not signed in: mainplane signin %s", filepath.Base(filepath.Dir(dir)))}
	}
	if err != nil {
		return "", configError{err}
	}
	if time.Until(c.Expires) > refreshEarly && c.AccessToken != stale {
		return c.AccessToken, nil
	}
	var t tokenResponse
	err = xaiPost(ctx, "/oauth2/token", neturl.Values{"grant_type": {"refresh_token"}, "client_id": {xaiClient}, "refresh_token": {c.RefreshToken}}, &t)
	if errors.As(err, new(*httpError)) && !transient(err) {
		return "", configError{fmt.Errorf("%w\nThe xAI sign-in is no longer valid. Sign in again: mainplane signin %s, or /providers in the TUI", err, filepath.Base(filepath.Dir(dir)))}
	}
	if err != nil {
		return "", err
	}
	return t.AccessToken, xaiSave(dir, c, t)
}

// xaiLogin is the device flow (RFC 8628): the user opens the link, confirms
// the code, and the login polls until xAI answers.
func xaiLogin(ctx context.Context, dir, _ string, show func(Prompt), _ <-chan string) error {
	var d struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		URI        string `json:"verification_uri"`
		Complete   string `json:"verification_uri_complete"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
	}
	if err := xaiPost(ctx, "/oauth2/device/code", neturl.Values{"client_id": {xaiClient}, "scope": {xaiScopes}, "referrer": {xaiReferrer}}, &d); err != nil {
		return err
	}
	show(Prompt{Text: "Open this link, sign in with the X or Grok account that has the plan, and confirm the code.", URL: cmp.Or(d.Complete, d.URI), Code: d.UserCode})
	wait := time.Duration(cmp.Or(d.Interval, 5)) * xaiTick
	end := time.Now().Add(time.Duration(cmp.Or(d.ExpiresIn, 600)) * xaiTick)
	for {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
		var t tokenResponse
		err := xaiPost(ctx, "/oauth2/token", neturl.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "client_id": {xaiClient}, "device_code": {d.DeviceCode}}, &t)
		switch code := oauthCode(err); {
		case err == nil && !slices.Contains(strings.Fields(t.Scope), "api:access"):
			return fmt.Errorf("%w No api:access in scope %q", LoginError("X did not give access to your plan. Sign in with the X or Grok account that has the plan."), t.Scope)
		case err == nil:
			refreshMu.Lock() // a step may be refreshing the old sign-in
			defer refreshMu.Unlock()
			return xaiSave(dir, xaiCreds{}, t)
		case code == "slow_down":
			wait += xaiSlow
		case code == "expired_token" || code == "authorization_pending" && time.Now().After(end):
			return errors.New("xai-oauth: the code expired before it was confirmed: sign in again")
		case code == "access_denied" || code == "authorization_denied":
			return errors.New("xai-oauth: the sign-in was denied")
		case code != "authorization_pending":
			return err // xAI's own words, as invalid_grant "Access denied" for an account it does not serve
		}
	}
}

// oauthCode is the OAuth error code of a token endpoint's refusal.
func oauthCode(err error) string {
	var e *httpError
	var b struct{ Error string }
	if errors.As(err, &e) {
		_ = json.Unmarshal(e.body, &b)
	}
	return b.Error
}

// xaiSave saves a token response over c. A refresh that returns no refresh
// token keeps the old one. The file is replaced whole, as saveCreds does.
func xaiSave(dir string, c xaiCreds, t tokenResponse) error {
	if t.AccessToken == "" || cmp.Or(t.RefreshToken, c.RefreshToken) == "" {
		return errors.New("xai-oauth: no access or refresh token in xAI's response")
	}
	c.AccessToken, c.RefreshToken, c.Scope = t.AccessToken, cmp.Or(t.RefreshToken, c.RefreshToken), cmp.Or(t.Scope, c.Scope)
	c.Expires = time.Now().Add(time.Duration(cmp.Or(t.ExpiresIn, 3600)) * time.Second)
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, xaiCredFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, xaiCredFile))
}

// xaiPost calls an auth endpoint. A refusal is an httpError, so a 400 such
// as invalid_grant is not retried and a 5xx is.
func xaiPost(ctx context.Context, path string, form neturl.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, tokenTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, xaiAuth+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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
		return &httpError{name: "xai-oauth " + path, status: resp.Status, code: resp.StatusCode, body: b, after: retryAfter(resp.Header)}
	}
	return json.Unmarshal(b, out)
}
