package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// A provider that takes the request and never answers fails the step once
// budget has passed, with a note for each attempt tried again, and no
// attempt starts after it.
func TestRetryBudget(t *testing.T) {
	i, b := idle, budget
	t.Cleanup(func() { idle, budget = i, b })
	idle, budget = 100*time.Millisecond, 3*time.Second
	var calls atomic.Int32
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-done
	}))
	defer srv.Close()
	defer close(done)
	p := OpenAIChat(srv.URL, "")
	var notes []string
	_, err := p.Step(context.Background(), &Conn{}, Request{Model: "m", Context: []statefile.Record{{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain"}, Body: []byte("hi")}}}, func(r statefile.Record) {
		if r.Kind != statefile.System || r.Source != "provider" {
			t.Fatalf("emitted %+v", r.Header)
		}
		notes = append(notes, string(r.Body))
	})
	// attempts at 0 s and about 2.5 s; the next would start past 3 s
	if err == nil || !strings.Contains(err.Error(), "no answer for 100ms (gave up after ") || !strings.HasSuffix(err.Error(), ", attempt 2 of 6)") || calls.Load() != 2 {
		t.Fatalf("%v, %d calls", err, calls.Load())
	}
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "openai-chat: no answer for 100ms; retry 2 of 6 in ") {
		t.Fatalf("%q", notes)
	}
}

// A Retry-After is waited up to afterCap, and only the hosts that send
// headers at once wait answer for them.
func TestRetryWaits(t *testing.T) {
	if d := backoff(0, &httpError{code: 429, after: time.Hour}); d != afterCap {
		t.Fatal(d)
	}
	if d := backoff(0, &httpError{code: 529, after: 5 * time.Second}); d != 5*time.Second {
		t.Fatal(d)
	}
	if d := backoff(0, errors.New("eof")); d < retryBase || d > retryBase*5/4 {
		t.Fatal(d)
	}
	for url, want := range map[string]time.Duration{
		"https://api.anthropic.com/v1/messages":              answer,
		"wss://api.openai.com/v1/responses":                  answer,
		"https://generativelanguage.googleapis.com/v1beta/x": idle,
		"http://localhost:11434/v1/chat/completions":         idle,
		"https://api.anthropic.com.example.org/v1/messages":  idle,
	} {
		if got := wait(url); got != want {
			t.Errorf("%s: %s", url, got)
		}
	}
}
