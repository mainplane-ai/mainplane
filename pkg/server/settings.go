package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/mainplane-ai/mainplane/pkg/release"
	"github.com/mainplane-ai/mainplane/pkg/version"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// DataSharing is the answer to data sharing permission: which, when, through
// which connector, and to which words.
type DataSharing struct {
	Share bool      `json:"share"`
	At    time.Time `json:"at,omitzero"`
	Via   string    `json:"via,omitempty"`
	Text  string    `json:"text,omitempty"`
}

type settings struct {
	Version     *versions    `json:"version,omitempty"`
	DataSharing *DataSharing `json:"data_sharing,omitempty"`
	Prompt      *Prompt      `json:"prompt,omitempty"`
}

// Prompt is the lines new sessions get after the system prompt's mechanics,
// and whether they are the release's default. Set, default drops the
// config's own lines for the default.
type Prompt struct {
	Lines   []string `json:"lines"`
	Default bool     `json:"default,omitempty"`
}

type versions struct {
	Current string    `json:"current"`
	Latest  string    `json:"latest,omitempty"`
	Notes   string    `json:"notes,omitempty"` // the changelog's sections above current, when latest is not current
	Update  *updating `json:"update,omitempty"`
}

// updating is the update this harness last started: running while Error is
// empty. A success restarts the harness, which then has none.
type updating struct {
	Version string `json:"version"`
	Error   string `json:"error,omitempty"`
}

// An update downloads one binary and restarts the harness. The download ends
// itself when it stalls; this bounds a worker that never answers.
const updateTime = time.Hour

// The default prompt is about 3 KiB; a user's may be a few times that.
const maxSettings = 64 << 10

// doNotTrack is DO_NOT_TRACK set to anything but 0 or false.
func doNotTrack() bool {
	v := os.Getenv("DO_NOT_TRACK")
	return v != "" && v != "0" && v != "false"
}

func (a *machine) settings(w http.ResponseWriter, r *http.Request) {
	c, err := loadConfig(a.path)
	if err != nil {
		fail(w, err)
		return
	}
	vs := versions{Current: version.V, Update: a.upd.Load()}
	if u := vs.Update; u != nil && u.Error == "" {
		vs.Latest = u.Version // a page follows the update with this call: no fetches beside its download
	} else {
		vs.Latest, vs.Notes = latest()
	}
	u := c.DataSharing
	if doNotTrack() {
		u = &DataSharing{Via: "DO_NOT_TRACK"}
	}
	reply(w, settings{&vs, u, &Prompt{c.prompt(), c.Prompt == nil}})
}

// latest is the latest release and its notes, when it is not this one. They
// are optional: wait for them no longer than a connector waits. latest comes
// first, so slow notes do not hide it.
func latest() (l, n string) {
	deadline := time.After(5 * time.Second)
	lc, nc := make(chan string, 1), make(chan string, 1)
	go func() {
		l, _ := release.Latest()
		l = offer(l, version.V)
		lc <- l
		if l == "" || l == version.V {
			return
		}
		changes, err := release.Get(l, "CHANGELOG.md") // signed, as for the update itself
		if err != nil {
			log.Printf("server: release notes of %s: %v", l, err)
		}
		nc <- notes(string(changes), version.V)
	}()
	select {
	case l = <-lc:
	case <-deadline:
	}
	if l != "" && l != version.V {
		select {
		case n = <-nc:
		case <-deadline:
		}
	}
	return l, n
}

// offer is release l when it is newer than cur, else cur: a candidate can be
// ahead of the latest release, and a local build is never behind. A failed
// check gives none.
func offer(l, cur string) string {
	if !semver.IsValid(l) {
		return ""
	}
	if !semver.IsValid(cur) || semver.Compare(l, cur) <= 0 {
		return cur
	}
	return l
}

func (a *machine) setSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		settings
		Version string `json:"version"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxSettings))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		fail(w, fmt.Errorf(`the body is {"data_sharing":{"share","via","text"}}, {"prompt":{"lines"}}, {"prompt":{"default":true}} or {"version"}: %w`, err))
		return
	}
	if u := in.DataSharing; u != nil {
		if u.Share && doNotTrack() {
			http.Error(w, "DO_NOT_TRACK is set", http.StatusConflict)
			return
		}
		u.At = time.Now().UTC()
		if err := a.save(func(c *Config) { c.DataSharing = u }); err != nil {
			fail(w, err)
			return
		}
	}
	if p := in.Prompt; p != nil {
		if err := checkPrompt(*p); err != nil {
			fail(w, err)
			return
		}
		if err := a.save(func(c *Config) { c.Prompt = p.Lines }); err != nil {
			fail(w, err)
			return
		}
	}
	if in.Version != "" {
		// not 502, which a connector reads as the proxy losing the harness
		// to its restart
		if err := a.update(in.Version); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// the update outlives this request, which a quick tunnel cuts at
		// about 100 s: GET /settings has how it goes
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkPrompt takes lines, one line each, or the default with none.
func checkPrompt(p Prompt) error {
	if p.Default != (p.Lines == nil) {
		return errors.New(`a prompt is {"lines":[...]} or {"default":true}`)
	}
	for _, l := range p.Lines {
		if strings.ContainsAny(l, "\r\n") {
			return fmt.Errorf("prompt line %q has a line break: give each line its own string", l)
		}
	}
	return nil
}

// update starts the admin worker, which runs as root on this machine, making
// the harness release v.
func (a *machine) update(v string) error {
	r, ok := a.pool.Get(worker.Admin)
	if !ok {
		return errors.New("the admin worker is not connected: update on the server's machine with mainplane-server update")
	}
	if v == version.V {
		return fmt.Errorf("the server is %s", v) // which the update leaves running, so it never ends
	}
	u := a.upd.Load()
	if u != nil && u.Error == "" || !a.upd.CompareAndSwap(u, &updating{Version: v}) {
		return errors.New("an update is running")
	}
	log.Printf("server: update to %s", v)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateTime)
		defer cancel()
		if err := r.Update(ctx, "mainplane-server", v); err != nil {
			log.Printf("server: update to %s: %v", v, err)
			a.upd.Store(&updating{v, err.Error()})
		}
	}()
	return nil
}

// save changes the config at path with fn.
func (a *machine) save(fn func(*Config)) error {
	keyMu.Lock()
	defer keyMu.Unlock()
	c, err := Load(a.path)
	if err != nil {
		return err
	}
	fn(&c)
	return saveConfig(a.path, c)
}
