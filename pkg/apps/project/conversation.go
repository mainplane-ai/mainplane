package project

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mainplane-ai/mainplane/pkg/harness"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// talk is how many bytes of the conversation one read returns: about
// 10,000 tokens, enough for the user's recent asks and the answers to them.
const talk = 40_000

// said is one block of the conversation: a person's message, or the
// orchestrator's text in a turn a person opened. at is <session>.<n>.
type said struct{ at, head, body string }

// conversation is GET /conversation: what the user and the orchestrator said
// to each other, across the orchestrator's sessions, oldest first, as plain
// text. A turn is a person's when a person's message opened it or came in
// it; the text of turns that agents, apps or jobs opened is left out. The
// newest blocks that fit in talk are given whole, the newest one cut at its
// start when it alone is larger. ?before=<session>.<n> gives the blocks
// before that one, which the first line names when some were left out.
func (a *App) conversation(w http.ResponseWriter, r *http.Request, p Project) error {
	g, err := a.h.Agent(p.Orchestrator)
	if err != nil {
		return err
	}
	before, end := r.URL.Query().Get("before"), len(g.Sessions)
	if before != "" {
		id, _, _ := strings.Cut(before, ".")
		end = slices.Index(g.Sessions, id) + 1
	}
	// Read the sessions newest first, and only as far back as the blocks
	// need: until some are left out, or none are left. A session deleted
	// through /sessions has no blocks.
	var all []said
	chains, from, found := make([][]statefile.Record, end), 0, before == ""
	for k := end - 1; k >= 0 && from == 0; k-- {
		if chains[k], err = a.h.Sessions.Load(g.Sessions[k]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		all = blocks(g.Sessions[k:end], chains[k:], k == 0)
		if before != "" {
			i := slices.IndexFunc(all, func(s said) bool { return s.at == before })
			if found = i >= 0; !found {
				continue
			}
			all = all[:i]
		}
		from = fit(all)
	}
	if !found {
		return fmt.Errorf("%w: no block %q: ?before= takes the <session>.<n> an [earlier: ...] line names", fs.ErrNotExist, before)
	}
	var out strings.Builder
	if from > 0 {
		fmt.Fprintf(&out, "[earlier: mainplane app project GET \"/conversation?before=%s\"]\n", all[from].at)
	}
	for _, s := range all[from:] {
		fmt.Fprintf(&out, "%s\n%s\n", s.head, s.body)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, err = w.Write([]byte(out.String()))
	return err
}

// fit is the index of the oldest block given: the newest blocks that fit in
// talk, or the newest one alone, cut at its start, when it is larger.
func fit(all []said) int {
	from, size := len(all), 0
	for from > 0 && size+len(all[from-1].head)+len(all[from-1].body)+2 <= talk {
		from--
		size += len(all[from].head) + len(all[from].body) + 2
	}
	if from == len(all) && from > 0 { // the newest alone is larger: its end
		from--
		b := all[from].body[len(all[from].body)-(talk-len(all[from].head)-8):]
		for len(b) > 0 && !utf8.RuneStart(b[0]) {
			b = b[1:]
		}
		all[from].body = "[...] " + b
	}
	return from
}

// blocks is the conversation in the sessions ids (chains, nil when deleted),
// oldest first. A turn can go on across a handoff, so the state a session
// starts in is known only for the agent's first session (known). Otherwise
// the blocks start at the first turn opened after a turn ended: from there
// the state no longer depends on the earlier sessions.
func blocks(ids []string, chains [][]statefile.Record, known bool) []said {
	var all []said
	user, ended, calls := false, known, false
	for k, chain := range chains {
		// A handoff (a continue record, then the error that ends the session)
		// moved the messages no step of the session saw to the next one.
		moved, n := len(chain)+1, len(chain)
		if last := statefile.LastStep(chain); last != nil && n > 1 && chain[n-1].Kind == statefile.Error && chain[n-2].Kind == statefile.System && chain[n-2].Source == "continue" {
			moved = last.Upto
		}
		for _, rec := range chain {
			if rec.Kind == statefile.Message && rec.N > moved {
				continue
			}
			// add is called only for a block: a session is read again for
			// each older one, so the other records must cost little.
			add := func(who string) {
				all = append(all, said{fmt.Sprintf("%s.%d", ids[k], rec.N), fmt.Sprintf("--- %s %s", rec.Time.UTC().Format("2006-01-02 15:04"), who), body(rec)})
			}
			switch rec.Kind {
			case statefile.Call:
				calls = true
			case statefile.Step:
				ended, calls = !calls, false
			case statefile.Message:
				known = known || ended
				if harness.Person(rec.Via) {
					user = true
					if known {
						add("user (" + rec.Via + ")")
					}
				} else if ended {
					user = false
				}
				ended = false
			case statefile.Text:
				if user && known {
					add("orchestrator")
				}
			case statefile.Start, statefile.Config, statefile.System, statefile.Thinking, statefile.Result, statefile.Error, statefile.Name:
			}
		}
	}
	return all
}

// body is a record's text, or for a part that is not text its type and size.
func body(r statefile.Record) string {
	if strings.HasPrefix(r.Type, "text/") {
		return strings.TrimRight(string(r.Body), "\n")
	}
	return fmt.Sprintf("[%s, %d bytes]", r.Type, len(r.Body))
}
