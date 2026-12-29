package provider

import (
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"testing"
)

// TestClaudePasted has what people paste around the code, and the pastes that
// claude would refuse with only a status, or wait on without a word.
func TestClaudePasted(t *testing.T) {
	const page = "https://platform.claude.com/oauth/code/callback"
	cb, _ := neturl.Parse("http://localhost:4000/callback")
	for text, want := range map[string]string{
		"abc#state1":     "abc#state1",
		" abc#state1 \n": "abc#state1",
		"abc #state1":    "abc#state1",
		"abc\n#state1":   "abc#state1",
		"Authentication Code\nabc#state1\nCopy Code": "abc#state1",
		"abc#stat":                      "abc#state1", // the state is cut, the code is whole
		page + "?code=abc&state=state1": "abc#state1",
		"http://localhost:4000/callback?code=a&state=state1": "http://localhost:4000/callback?code=a&state=state1",
		"abc":                           "whole code",
		"abc#":                          "whole code",
		"hello there":                   "whole code",
		"abc#state0":                    "earlier sign-in",
		page + "?code=abc&state=state0": "earlier sign-in",
		"http://localhost:4000/callback?code=a&state=old1": "earlier sign-in",
	} {
		got, says := claudePasted(text, "state1", cb)
		if got != want && (says == "" || !strings.Contains(says, want)) || (got == "") == (says == "") {
			t.Errorf("%q: %q, %q, want %q", text, got, says, want)
		}
	}
}

func TestChatGPTPasted(t *testing.T) {
	for text, want := range map[string]string{
		callback + "?code=c&state=s":                   callback + "?code=c&state=s",
		" 127.0.0.1:1455/auth/callback?code=c&state=s": callback + "?code=c&state=s",
		callback + "?error=access_denied&state=s":      callback + "?error=access_denied&state=s",
		callback:                    "whole address",
		"c":                         "whole address",
		callback + "?code=c":        "earlier sign-in",
		callback + "?code=c&state=": "earlier sign-in",
	} {
		got, says := chatgptPasted(text, "s")
		if got != want && (says == "" || !strings.Contains(says, want)) || (got == "") == (says == "") {
			t.Errorf("%q: %q, %q, want %q", text, got, says, want)
		}
	}
}

// TestLoginSays has claude's real ends after a paste (2.1.307) and the
// failures of the other logins.
func TestLoginSays(t *testing.T) {
	claude := func(end string) error {
		return claudeRefused(fmt.Errorf("claude auth login: exit status 1: Opening browser to sign in…\n%shttps://claude.com/cai/oauth/authorize?code=true&state=x\nPaste code here if prompted > Login failed: %s\n", visit, end))
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{claude("Request failed with status code 400"), "did not accept that code"},
		{claude("Request failed with status code 403"), "The sign-in failed."},
		{claude("Request failed with status code 429"), sayService},
		{claude("Request failed with status code 500"), sayService},
		{claude("connect ECONNREFUSED 127.0.0.1:443"), sayNetwork},
		{claude("timeout of 30000ms exceeded"), sayNetwork},
		{claude("something new"), "The sign-in failed."},
		{&neturl.Error{Op: "Post", URL: "https://auth.x.ai", Err: errors.New("no such host")}, sayNetwork},
		{&httpError{code: 503, body: []byte("<html>")}, sayService},
		{&httpError{code: 400, body: []byte(`{"error":"x"}`)}, "The sign-in failed."},
	} {
		if says := LoginSays(c.err); !strings.HasPrefix(says, c.want) && !strings.Contains(says, c.want) || strings.ContainsAny(says, "<{\n") || strings.Contains(says, "http") {
			t.Errorf("%v: %q, want %q", c.err, says, c.want)
		}
	}
}
