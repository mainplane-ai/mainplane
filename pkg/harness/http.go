package harness

import (
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// MaxPost bounds one post: a paragraph and a screenshot, typed or pasted by a
// person. A file goes to a worker, not into the state file.
const MaxPost = 8 << 20

// Handler is the harness's HTTP surface: ten verbs on a session, ten on an
// agent, two reads of the environment, and removing a worker. Records go out
// in the state file's own bytes, one after another.
//
//	GET  /sessions                    ?status= ?limit= ?after=<id> ?plain=1        -> [Info], newest updated first
//	                                  an Info's via is who made the session,
//	                                  a copy's who made the copy: agent:<id>
//	                                  for a session of an agent, which
//	                                  ?plain=1 leaves out
//	POST /sessions                    Create body; ?via= required with a name      -> {"id"}
//	GET  /sessions/{id}               -> Info
//	GET  /sessions/{id}/records       ?after=N  ?wait=30s to long poll             -> records
//	POST /sessions/{id}/records       one body, or multipart; ?via= required,      -> {"n"}
//	                                  who is posting. one message record per
//	                                  part, each with its Content-Type. With
//	                                  an Idempotency-Key header, a repost
//	                                  appends only the parts not yet held
//	                                  under that key and returns the post's n.
//	                                  ?more=1: more parts of this message
//	                                  follow; the session wakes at the post
//	                                  without it and takes them as one turn
//	POST /sessions/{id}/retry         step from the tip, whatever it is            -> {"status"}
//	POST /sessions/{id}/stop          ?via= required. cut a running step, write    -> 204; the records
//	                                  it down; kill its environments and jobs        say what happened
//	PUT  /sessions/{id}/workers       [{"name"}]; ?via= required. a config record  -> {"n"}
//	                                  with these workers; the next step sees them
//	PUT  /sessions/{id}/name          the name as text; ?via= required. a name     -> {"n"}
//	                                  record; empty removes the name
//	DELETE /sessions/{id}             ?via= required. the file is gone for good;   -> 204
//	                                  a running step is stopped first.
//	                                  409 for an agent's live session
//	GET  /agents                      ?via= ?status= ?limit= ?after=<id>           -> [AgentInfo], newest updated first
//	POST /agents                      AgentCreate body; ?via= who makes it         -> {"id","session"}
//	GET  /agents/{id}                 -> AgentInfo. usage is the sum over the agent's
//	                                  sessions; the rest is its live session's
//	GET  /agents/{id}/records         as a session's, of the live session or of    -> records; the live
//	                                  ?session=. ?wait= also ends when the status     session and the status
//	                                  is not ?status=: a chat follows with this one   in Mainplane-Session
//	                                  call. ?tail=n is the last n of them             and Mainplane-Status
//	POST /agents/{id}/records         as a session's; lands on the live session,   -> {"session","n"}
//	                                  or on a new one when that one should not go on
//	POST /agents/{id}/retry           retry the live session                       -> {"status"}
//	POST /agents/{id}/stop            ?via= required. stop the live session        -> 204
//	PUT  /agents/{id}/name            the name as text; ?via= required             -> 204
//	PUT  /agents/{id}/config          AgentConfig; ?via= required. no new session  -> 204
//	                                  until a post finds the live one cannot go on
//	PUT  /agents/{id}/apps            ["app"]; ?via= required                      -> 204
//	PUT  /agents/{id}/instructions    the text, at most 4 KiB; ?via= required.     -> 204
//	                                  every session of the agent starts with it;
//	                                  empty removes it. no new session
//	DELETE /agents/{id}               ?via= required. the live session is stopped; -> 204
//	                                  the sessions' files stay
//	GET  /workers                     -> connected workers' hellos, and refused
//	                                     ones with the reason
//	DELETE /workers/{name}            the worker leaves the mesh for good; its     -> 204
//	                                  device code still joins new machines
//	PUT  /workers/{name}/name         the new name as text. links, drives and      -> 204
//	                                  sessions keep naming the old one
//	GET  /providers                   -> [{"name","shape","url"}]: what this harness
//	                                     serves as name/model; no secrets
//	GET  /providers/{name}/usage      ?account=<id>, the first without. what the
//	                                     account has used of its plan; no windows
//	                                     where the vendor gives none
//
// ctx outlives every request: it is what steps run under.
func Handler(ctx context.Context, h *Harness) http.Handler {
	mux := http.NewServeMux()
	// handle refuses an {id} that is not one of ours before it becomes a path.
	handle := func(pattern string, fn http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if id := r.PathValue("id"); !statefile.ValidID(id) {
				fail(w, fmt.Errorf("bad session id %q", id))
				return
			}
			fn(w, r)
		})
	}
	mux.HandleFunc("GET "+api.WorkersPath, func(w http.ResponseWriter, r *http.Request) {
		reply(w, h.Workers.List())
	})
	mux.HandleFunc("DELETE "+api.WorkerPath, func(w http.ResponseWriter, r *http.Request) {
		if err := h.Remove(r.PathValue("name")); err != nil {
			fail(w, err)
			return
		}
		h.Workers.Drop(r.PathValue("name"))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT "+api.WorkerNamePath, h.serveRename)
	mux.HandleFunc("GET "+api.ProvidersPath, func(w http.ResponseWriter, r *http.Request) {
		out, err := h.ProviderInfos()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})
	mux.HandleFunc("GET "+api.ProviderModelsPath, func(w http.ResponseWriter, r *http.Request) {
		ids, err := h.Models(r.Context(), r.PathValue("name"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, ids)
	})
	mux.HandleFunc("GET "+api.ProviderUsagePath, h.serveUsage)
	mux.HandleFunc("GET "+api.SessionsPath, func(w http.ResponseWriter, r *http.Request) {
		infos, err := h.List()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, page(infos, r.URL.Query()))
	})
	mux.HandleFunc("POST "+api.SessionsPath, func(w http.ResponseWriter, r *http.Request) {
		var c api.Create
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			fail(w, err)
			return
		}
		id, err := h.Create(ctx, c, r.URL.Query().Get("via"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]string{"id": id})
	})
	handle("GET "+api.SessionPath, func(w http.ResponseWriter, r *http.Request) {
		info, err := h.Info(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, info)
	})
	handle("GET "+api.SessionRecordsPath, h.serveRecords)
	handle("POST "+api.SessionRecordsPath, func(w http.ResponseWriter, r *http.Request) {
		via, err := via(r)
		if err != nil {
			fail(w, err)
			return
		}
		parts, err := parts(r.Header.Get("Content-Type"), http.MaxBytesReader(w, r.Body, MaxPost))
		if err != nil {
			fail(w, err)
			return
		}
		n, err := h.post(ctx, r.PathValue("id"), via, r.Header.Get("Idempotency-Key"), parts, r.URL.Query().Get("more") != "1")
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]int{"n": n})
	})
	handle("POST "+api.SessionRetryPath, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, err := h.Info(id); err != nil {
			fail(w, err)
			return
		}
		h.Retry(ctx, id)
		reply(w, map[string]statefile.Status{"status": statefile.StatusStepping})
	})
	handle("POST "+api.SessionStopPath, func(w http.ResponseWriter, r *http.Request) {
		via, err := via(r)
		if err != nil {
			fail(w, err)
			return
		}
		if err := h.Stop(ctx, r.PathValue("id"), via); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handle("DELETE "+api.SessionPath, h.serveDelete)
	handle("PUT "+api.SessionWorkersPath, h.serveWorkers)
	handle("PUT "+api.SessionNamePath, h.serveName)
	h.agentRoutes(ctx, mux, handle)
	return mux
}

// agentRoutes are the twelve verbs on an agent.
func (h *Harness) agentRoutes(ctx context.Context, mux *http.ServeMux, handle func(string, http.HandlerFunc)) {
	mux.HandleFunc("GET "+api.AgentsPath, h.serveAgents)
	mux.HandleFunc("POST "+api.AgentsPath, func(w http.ResponseWriter, r *http.Request) { h.serveAgentCreate(ctx, w, r) })
	handle("GET "+api.AgentRecordsPath, h.serveAgentRecords)
	handle("POST "+api.AgentRecordsPath, func(w http.ResponseWriter, r *http.Request) { h.serveAgentPost(ctx, w, r) })
	handle("GET "+api.AgentPath, func(w http.ResponseWriter, r *http.Request) {
		info, err := h.AgentInfo(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, info)
	})
	handle("POST "+api.AgentRetryPath, func(w http.ResponseWriter, r *http.Request) {
		a, err := h.Agent(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		h.Retry(ctx, a.Live())
		reply(w, map[string]statefile.Status{"status": statefile.StatusStepping})
	})
	// act is a change to an agent that says who made it and answers nothing.
	act := func(pattern string, fn func(r *http.Request, id, via string) error) {
		handle(pattern, func(w http.ResponseWriter, r *http.Request) {
			via, err := via(r)
			if err == nil {
				r.Body = http.MaxBytesReader(w, r.Body, MaxPost)
				err = fn(r, r.PathValue("id"), via)
			}
			if err != nil {
				fail(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	act("POST "+api.AgentStopPath, func(r *http.Request, id, via string) error {
		a, err := h.Agent(id)
		if err != nil {
			return err
		}
		return h.StopAgent(ctx, a, via)
	})
	act("DELETE "+api.AgentPath, func(r *http.Request, id, via string) error { return h.DeleteAgent(r.Context(), id, via) })
	act("PUT "+api.AgentNamePath, func(r *http.Request, id, via string) error {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return err
		}
		return h.SetAgentName(id, via, string(b))
	})
	act("PUT "+api.AgentConfigPath, func(r *http.Request, id, via string) error {
		var c api.AgentConfig
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			return err
		}
		return h.SetAgentConfig(id, via, c)
	})
	act("PUT "+api.AgentAppsPath, func(r *http.Request, id, via string) error {
		var apps []string
		if err := json.NewDecoder(r.Body).Decode(&apps); err != nil {
			return err
		}
		return h.SetAgentApps(id, via, apps)
	})
	act("PUT "+api.AgentInstructionsPath, func(r *http.Request, id, via string) error {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return err
		}
		return h.SetAgentInstructions(id, via, string(b))
	})
}

func (h *Harness) serveAgents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	infos := h.ListAgents(func(a api.Agent) bool { return q.Get("via") == "" || a.Via == q.Get("via") })
	infos = slices.DeleteFunc(infos, func(i api.AgentInfo) bool { return q.Get("status") != "" && string(i.Status) != q.Get("status") })
	if i := slices.IndexFunc(infos, func(i api.AgentInfo) bool { return i.ID == q.Get("after") }); i >= 0 {
		infos = infos[i+1:]
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n >= 0 && n < len(infos) {
		infos = infos[:n]
	}
	reply(w, infos)
}

func (h *Harness) serveAgentCreate(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var c api.AgentCreate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxPost)).Decode(&c); err != nil {
		fail(w, err)
		return
	}
	a, err := h.CreateAgent(ctx, c, r.URL.Query().Get("via"))
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]string{"id": a.ID, "session": a.Live()})
}

func (h *Harness) serveAgentPost(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	via, err := via(r)
	if err != nil {
		fail(w, err)
		return
	}
	parts, err := parts(r.Header.Get("Content-Type"), http.MaxBytesReader(w, r.Body, MaxPost))
	if err != nil {
		fail(w, err)
		return
	}
	s, n, err := h.postAgent(ctx, r.PathValue("id"), via, r.Header.Get("Idempotency-Key"), parts, r.URL.Query().Get("more") != "1")
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]any{"session": s, "n": n})
}

// fail answers a request the harness refuses: an agent no file has is not
// found, an agent's live session is not deleted, a body over its bound is
// too large (and logged: it is a person's post the harness never saw), the
// rest is the caller's to fix.
func fail(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	var big *http.MaxBytesError
	switch {
	case errors.As(err, &big):
		limit := fmt.Sprintf("%d bytes", big.Limit)
		if big.Limit%(1<<20) == 0 {
			limit = fmt.Sprintf("%d MiB", big.Limit>>20)
		}
		code, err = http.StatusRequestEntityTooLarge, fmt.Errorf("the request body is over the limit of %s", limit)
		log.Printf("refused a request: %v", err)
	case errors.Is(err, ErrNoAgent):
		code = http.StatusNotFound
	case errors.Is(err, ErrLive):
		code = http.StatusConflict
	}
	http.Error(w, err.Error(), code)
}

// minLabeled is the shortest key a label shows the end of: four characters
// of a shorter one, such as a local server's, would be much of it.
const minLabeled = 16

// ProviderInfos is every provider the harness serves now, by name.
func (h *Harness) ProviderInfos() ([]api.ProviderInfo, error) {
	ps := h.providers()
	out := []api.ProviderInfo{}
	for _, name := range slices.Sorted(maps.Keys(ps)) {
		p := ps[name][0]
		u, err := url.Parse(p.URL)
		if err != nil {
			return nil, err
		}
		u.User, u.RawQuery = nil, "" // where a URL may carry a secret
		info := api.ProviderInfo{Name: name, Shape: p.Envelope.Name(), URL: u.String(), ContextLimit: p.ContextLimit}
		for _, a := range ps[name] {
			i := api.AccountInfo{ID: a.ID, Name: a.Name}
			if a.Email != nil {
				i.Label = a.Email()
			} else if n := len(a.Key); n >= minLabeled {
				i.Label = "Key ending " + a.Key[n-4:]
			}
			if a.Ends != nil {
				i.SignInEnds = a.Ends()
			}
			info.Accounts = append(info.Accounts, i)
		}
		out = append(out, info)
	}
	return out, nil
}

// Models is the model ids an openai-chat provider's server lists at
// GET /models, such as a local server's: the catalog has none of them.
func (h *Harness) Models(ctx context.Context, name string) ([]string, error) {
	p, _, err := h.provider(statefile.Conf{Model: name + "/models"})
	if err != nil || p.Envelope.Name() != "openai-chat" {
		return nil, errors.New("only an openai-chat provider lists its models")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u, err := url.Parse(p.URL)
	if err != nil {
		return nil, err
	}
	u.Path = strings.TrimSuffix(u.Path, "/chat/completions") + "/models"
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, err
	}
	p.Headers(req, p.Key)
	res, err := http.DefaultClient.Do(req)
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // without the url, whose query may hold a key
	}
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", u.Path, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", u.Path, res.Status)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&list); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, m := range list.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// serveUsage replies with what an account has used of its plan.
func (h *Harness) serveUsage(w http.ResponseWriter, r *http.Request) {
	p, _, err := h.provider(statefile.Conf{Model: r.PathValue("name") + "/usage", Account: r.URL.Query().Get("account")})
	u := api.PlanUsage{Windows: []api.UsageWindow{}}
	if err == nil && p.Usage != nil {
		u, err = p.Usage(r.Context())
	}
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, u)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// via is who acts. The record carries it, so no one guesses it.
func via(r *http.Request) (string, error) {
	if v := r.URL.Query().Get("via"); v != "" {
		return v, nil
	}
	return "", errors.New("?via= names who is acting")
}

// serveWorkers makes a JSON list of {"name"} the session's workers.
func (h *Harness) serveWorkers(w http.ResponseWriter, r *http.Request) {
	via, err := via(r)
	if err != nil {
		fail(w, err)
		return
	}
	var workers []statefile.Worker
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxPost)).Decode(&workers); err != nil {
		fail(w, err)
		return
	}
	n, err := h.SetWorkers(r.PathValue("id"), via, workers)
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]int{"n": n})
}

func (h *Harness) serveDelete(w http.ResponseWriter, r *http.Request) {
	via, err := via(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := h.Delete(r.Context(), r.PathValue("id"), via); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// serveRename hangs up on the worker it renamed, which dials again under
// its new name.
func (h *Harness) serveRename(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxPost))
	if err != nil {
		fail(w, err)
		return
	}
	if err := h.Rename(r.PathValue("name"), string(b)); err != nil {
		fail(w, err)
		return
	}
	h.Workers.Drop(r.PathValue("name"))
	w.WriteHeader(http.StatusNoContent)
}

// serveName makes the text body the session's name.
func (h *Harness) serveName(w http.ResponseWriter, r *http.Request) {
	via, err := via(r)
	if err != nil {
		fail(w, err)
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxName+1))
	if err != nil {
		fail(w, err)
		return
	}
	n, err := h.SetName(r.PathValue("id"), via, string(b))
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]int{"n": n})
}

// page filters a list by ?status and ?plain, skips through the entry named
// by ?after, and cuts it to ?limit. Empty means no filter, no skip, no cut.
// The filters come before the cut, so a page of plain sessions is full
// however many sessions of agents are newer.
func page(infos []api.Info, q url.Values) []api.Info {
	status, after := q.Get("status"), q.Get("after")
	if status != "" {
		infos = slices.DeleteFunc(infos, func(i api.Info) bool { return string(i.Status) != status })
	}
	if q.Get("plain") == "1" {
		infos = slices.DeleteFunc(infos, func(i api.Info) bool { return strings.HasPrefix(i.Via, AgentVia) })
	}
	if after != "" {
		if i := slices.IndexFunc(infos, func(i api.Info) bool { return i.ID == after }); i >= 0 {
			infos = infos[i+1:]
		}
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n >= 0 && n < len(infos) {
		infos = infos[:n]
	}
	return infos
}

// parts reads a post body as one part, or as each part of a multipart body.
// Every part states its content type: the record's Type is the client's word,
// never a guess.
func parts(ctype string, body io.Reader) ([]Part, error) {
	mt, params, err := mime.ParseMediaType(ctype)
	if err != nil {
		return nil, fmt.Errorf("content type: %w", err)
	}
	if !strings.HasPrefix(mt, "multipart/") {
		b, err := io.ReadAll(body)
		return []Part{{Type: ctype, Body: b}}, err
	}
	var out []Part
	mr := multipart.NewReader(body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			if len(out) == 0 {
				return nil, fmt.Errorf("multipart body has no parts")
			}
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if p.Header.Get("Content-Type") == "" {
			return nil, fmt.Errorf("part %d has no content type", len(out)+1)
		}
		b, err := io.ReadAll(p)
		if err != nil {
			return nil, err
		}
		out = append(out, Part{Type: p.Header.Get("Content-Type"), Body: b})
	}
}

// serveRecords writes the records after ?after, long polling for ?wait when
// there are none, as pageOf cuts them. The change channel is taken before the
// read, so an append between read and wait is not missed.
func (h *Harness) serveRecords(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	changed := h.Changed(id)
	recs, err := h.records(id, after)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if wait, _ := time.ParseDuration(r.URL.Query().Get("wait")); len(recs) == 0 && wait > 0 {
		select {
		case <-changed:
		case <-time.After(wait):
		case <-r.Context().Done():
		}
		if recs, err = h.records(id, after); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	writeRecords(w, r, pageOf(recs, r.URL.Query()))
}

// pageOf is the records a reader asks for: those before record ?before, the
// last ?tail of them, and with ?bodies=text no body but text and JSON. A chat
// on a phone reads a big session a page at a time, without its screenshots.
func pageOf(recs []statefile.Record, q url.Values) []statefile.Record {
	if before, _ := strconv.Atoi(q.Get("before")); before > 0 {
		recs = slices.DeleteFunc(slices.Clone(recs), func(r statefile.Record) bool { return r.N >= before })
	}
	if tail, _ := strconv.Atoi(q.Get("tail")); tail > 0 && len(recs) > tail {
		recs = recs[len(recs)-tail:]
	}
	if q.Get("bodies") != "text" {
		return recs
	}
	out := make([]statefile.Record, len(recs))
	for i, r := range recs {
		if t, _, _ := mime.ParseMediaType(r.Type); !strings.HasPrefix(t, "text/") && !strings.HasSuffix(t, "json") {
			r.Body = nil
		}
		out[i] = r
	}
	return out
}

// serveAgentRecords is serveRecords for an agent's live session, or for
// ?session= of its sessions, with the live session and the agent's status in
// headers: a caller follows an agent with this one call. A wait also ends
// when the status is not ?status=, the one the caller has.
func (h *Harness) serveAgentRecords(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a, err := h.Agent(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	session := cmp.Or(q.Get("session"), a.Live())
	if !slices.Contains(a.Sessions, session) {
		fail(w, fmt.Errorf("agent %s has no session %q", a.ID, session))
		return
	}
	after, _ := strconv.Atoi(q.Get("after"))
	wait, _ := time.ParseDuration(q.Get("wait"))
	for until := time.After(wait); ; {
		changed := h.Changed(session)
		recs, err := h.records(session, after)
		if err != nil {
			fail(w, err)
			return
		}
		info, err := h.AgentInfo(a.ID)
		if err != nil {
			fail(w, err)
			return
		}
		// Asked for the live session, which moved on while it was read: the records are of the new one, as the header says.
		if q.Get("session") == "" && info.CurrentSession != session {
			session, after = info.CurrentSession, 0 // a cursor of the old session means nothing in the new one
			continue
		}
		if len(recs) == 0 && info.CurrentSession == session && string(info.Status) == q.Get("status") {
			select {
			case <-changed:
				continue
			case <-until:
			case <-r.Context().Done():
			}
		}
		w.Header().Set("Mainplane-Session", info.CurrentSession)
		w.Header().Set("Mainplane-Status", string(info.Status))
		writeRecords(w, r, pageOf(recs, q))
		return
	}
}

// writeRecords is the body of an answer of records, compressed for a caller
// that takes it: a session is mostly text, and a smaller body is fewer
// round trips on a slow start.
func writeRecords(w http.ResponseWriter, r *http.Request, recs []statefile.Record) {
	w.Header().Set("Content-Type", "application/x-mainplane-records")
	w.Header().Add("Vary", "Accept-Encoding")
	var out io.Writer = w
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		defer func() { _ = z.Close() }()
		out = z
	}
	for _, rec := range recs {
		b, err := statefile.Encode(rec)
		if err != nil {
			return
		}
		_, _ = out.Write(b)
	}
}

// records is the file after record n. Records are numbered from 1 with no
// gaps, so n is an offset; past the tip it is a cursor from some other file.
func (h *Harness) records(id string, after int) ([]statefile.Record, error) {
	chain, err := h.Sessions.Load(id)
	if err != nil {
		return nil, err
	}
	if after > len(chain) {
		return nil, fmt.Errorf("after %d, session has %d records", after, len(chain))
	}
	return chain[max(after, 0):], nil
}
