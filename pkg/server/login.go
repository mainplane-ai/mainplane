package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/harness"
	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// A person signs in within minutes; a login left open past this is
// abandoned. The start call waits for the first prompt this long.
const (
	loginTime  = 15 * time.Minute
	promptTime = 30 * time.Second
)

// logins runs provider logins, one at a time per provider name: a start
// while one is pending for the same account joins it, so a code copied before
// the page was reloaded still works, and one for another account ends it. On
// success the provider joins the config at path, with its shape and no key,
// and is served at once.
type logins struct {
	ctx   context.Context
	path  string
	serve func(map[string][]harness.Account)
	mu    sync.Mutex
	m     map[string]*login
}

type login struct {
	account string // its id, or newAccount
	mu      sync.Mutex
	st      provider.LoginState
	shown   chan struct{} // closed at the first prompt or the end
	done    chan struct{} // closed at the end
	paste   chan string
	cancel  context.CancelFunc
}

func (l *login) view() provider.LoginState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st
}

// start is POST /providers/{name}/login with {"shape","url","account"}: a
// provider the config has keeps its own unless the body names them. It replies
// with the first prompt.
func (ls *logins) start(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var in change
	if err := json.NewDecoder(io.LimitReader(r.Body, maxKey)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		fail(w, fmt.Errorf("the body is {\"shape\",\"url\",\"account\"}: %w", err))
		return
	}
	if name != filepath.Base(name) || !filepath.IsLocal(name) {
		fail(w, fmt.Errorf("provider %q: a name is one path element", name))
		return
	}
	c, err := loadConfig(ls.path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if in.Shape == "" {
		in.Shape = c.Providers[name].Shape
	}
	run, ok := provider.Logins[in.Shape]
	if !ok {
		fail(w, fmt.Errorf("provider %s: shape %q has no login; it takes a key: mainplane key", name, in.Shape))
		return
	}
	id := c.Providers[name].accountFor(name, in.Account)
	if !statefile.ValidID(id) {
		fail(w, fmt.Errorf("bad account id %q", id))
		return
	}
	if in.Account != newAccount {
		in.Account = id
	}
	dir := accountDir(filepath.Dir(ls.path), name, id)
	ls.mu.Lock()
	if l := ls.m[name]; l != nil && l.view().State == "pending" {
		if l.account == in.Account {
			ls.mu.Unlock()
			l.reply(w)
			return
		}
		l.cancel()
		<-l.done
	}
	ctx, cancel := context.WithTimeout(ls.ctx, loginTime)
	l := &login{account: in.Account, st: provider.LoginState{State: "pending"}, shown: make(chan struct{}), done: make(chan struct{}), paste: make(chan string), cancel: cancel}
	ls.m[name] = l
	ls.mu.Unlock()
	var once sync.Once
	shown := func() { once.Do(func() { close(l.shown) }) }
	go func() {
		defer cancel()
		err := os.MkdirAll(dir, 0o700)
		if err == nil {
			err = run(ctx, dir, programsDir(filepath.Dir(ls.path)), func(p provider.Prompt) {
				l.mu.Lock()
				l.st.Prompt = p
				l.mu.Unlock()
				shown()
			}, l.paste)
		}
		if err == nil {
			err = saveProvider(ls.path, name, change{Provider: Provider{Shape: in.Shape, URL: in.URL}, Account: id}, ls.serve)
		}
		// a failed first sign-in leaves no folder; one the config has may hold a good one
		if now, e := loadConfig(ls.path); err != nil && e == nil && now.Providers[name].account(id) < 0 {
			err = errors.Join(err, os.RemoveAll(dir))
		}
		l.mu.Lock()
		l.st.State = "done"
		if err != nil {
			l.st.State, l.st.Error = "failed", loginSays(err)
			log.Printf("server: provider %s: sign-in: %q", name, urlQuery.ReplaceAllString(errors.Join(err, ctx.Err()).Error(), "?..."))
		}
		l.mu.Unlock()
		close(l.done)
		shown()
	}()
	l.reply(w)
}

// urlQuery is where a login's URLs have its codes and state.
var urlQuery = regexp.MustCompile(`\?[^\s"]+`)

// loginSays is a login's failure in words for the person.
func loginSays(err error) string {
	if says := provider.LoginError(""); errors.As(err, &says) {
		return string(says)
	}
	if errors.As(err, new(*url.Error)) {
		return "The server could not reach the sign-in service. Check its internet connection and try again."
	}
	return "The sign-in ended before it was complete. Try again. If it fails again, the server's log has the reason."
}

// reply is the login's first prompt, or its end.
func (l *login) reply(w http.ResponseWriter) {
	select {
	case <-l.shown:
	case <-time.After(promptTime):
	}
	reply(w, l.view())
}

// stop cancels the login of name, if one runs, and waits for its end, so it
// cannot save the provider after a Disconnect.
func (ls *logins) stop(name string) {
	ls.mu.Lock()
	l := ls.m[name]
	delete(ls.m, name)
	ls.mu.Unlock()
	if l != nil {
		l.cancel()
		<-l.done
	}
}

// paste is POST /providers/{name}/login/code with {"code"}: what the prompt
// asked the user to paste.
func (ls *logins) paste(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxKey)).Decode(&in); err != nil || in.Code == "" {
		fail(w, errors.New(`the body is {"code"}`))
		return
	}
	l := ls.find(w, r)
	if l == nil {
		return
	}
	text, ok := pasted(in.Code, l.view().URL)
	if !ok {
		http.Error(w, "That is incomplete or from an earlier sign-in. Open the link again and copy all of it.", http.StatusBadRequest)
		return
	}
	select {
	case l.paste <- text:
	case <-l.done: // its state says how
	case <-time.After(promptTime):
		http.Error(w, "The sign-in is busy. Try again in a moment.", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pasted is text without the spaces and line breaks that copying adds. A whole
// paste has the state of the login's own link, as claude's code#state and an
// address do. claude does not check it: it would wait without a word on a code
// with no state, and fail on one of another login.
func pasted(text, link string) (string, bool) {
	text = strings.Join(strings.Fields(text), "")
	u, err := url.Parse(link)
	return text, err == nil && strings.Contains(text, u.Query().Get("state"))
}

// get is GET /providers/{name}/login: the login's state and prompt.
func (ls *logins) get(w http.ResponseWriter, r *http.Request) {
	if l := ls.find(w, r); l != nil {
		reply(w, l.view())
	}
}

func (ls *logins) find(w http.ResponseWriter, r *http.Request) *login {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	l := ls.m[r.PathValue("name")]
	if l == nil {
		http.Error(w, "This sign-in has ended. Start it again.", http.StatusNotFound)
	}
	return l
}

func fail(w http.ResponseWriter, err error) { http.Error(w, err.Error(), http.StatusBadRequest) }

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
