package provider

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// The claude-code shape runs the user's Claude subscription through the
// unmodified claude binary, with the user's own login (docs/providers.md,
// Claude subscription): one claude -p per step, which makes one request with
// its own login. The harness keeps the loop. The context goes in as
// stream-json frames, the tools as an MCP server that runs nothing, and a
// PreToolUse hook stops claude at the first tool call, so the call comes back
// to the harness unrun. The harness never uses the login: claude keeps it in
// the provider's dir, its CLAUDE_CONFIG_DIR, and the harness reads there only
// when it ends (claudeEnds), whose it is and its plan (claudeAccount).
//
// The request hash covers what the harness hands claude (model, effort,
// system prompt, tools, frames), not the wire bytes: claude adds its own
// system blocks and reminders, places its own cache marks, and names the
// tools mcp__mainplane__<name>.
//
// claude places its own cache marks. Its date reminder, with a mark, goes
// after the message that queries, so a replayed context would miss the cache
// from the first user turn on. So claude keeps its transcript in dir, a cache
// of the context and never its source: a step whose context up to its last
// assistant turn is exactly what a step before sent and got (same model,
// system prompt, tools and frames) resumes that step's transcript at that
// turn and sends only what came after it. Any other context is replayed whole,
// and so is one whose turn claude does not find in the transcript.

// claudeVersion is the release the frame replay and the hook stop were tested
// on. Neither is a documented contract, so a new version is tested before the
// pin moves. The integrity values are npm's dist.integrity for
// @anthropic-ai/claude-code-<platform> at this version.
const claudeVersion = "2.1.307"

var claudeIntegrity = map[string]string{
	"darwin-arm64": "sha512-bBNAygs3y8j4jkwmBoq9PyYNHaYj4KsJ5Ca2dtj8CGeUAiFsTCOzzwNMbXHhMAhAkg7m0jXUo2S1YDQmYh1gUw==",
	"darwin-x64":   "sha512-sq02aE963Lywd7Wh2JPB7S/1pqlZ4c2dNJqKaFQR7p6BOIppsRoSbnUjFdfIQnTj7VvtUFRlKfJwLgaSS7KC8A==",
	"linux-arm64":  "sha512-llr4hI7rHHdCWeCgtl/QYIMIA/mpxcEauCqPQfyp83xUPvbSHDpccpglbrlChmgO52Qw8bQsAk27xylBwS7hHw==",
	"linux-x64":    "sha512-5KroAXOTbVYtrV86imf8ktsfVY2UgUrC6ws/FMblu+ny14kjFLxDBi2nHweJtUwSajA8yiLfOlNkwaKNbici8A==",
	"win32-arm64":  "sha512-lUNn2RMZQdbtiCkZbgieeTv71r85VTBwZ5f8jXMX5f9D9Iyhi4/k91Rtb7Pijtyy7EFDmvb4q8j4S1U3kxyjCQ==",
	"win32-x64":    "sha512-vCDHtsyHXelsub8+o6zvuvLiwfyuLqVrr0waO2mMGRsKaVpDVAfquMJLs5Odqx9W0HI6I6Cl3EeGBcg3GWNMiw==",
}

// claude names an MCP tool mcp__<server>__<tool>. The model at times drops
// the mcp__, or both prefixes, and calls <server>__<tool> or <tool>. claude
// answers such a call "no such tool" itself, without the hook, and stops at
// --max-turns. claude has no tools of its own (--tools ""), so the call is
// still ours, and resuming at its turn leaves claude's answer out.
const (
	claudeMCP    = "mcp__"
	claudeServer = "mainplane__"
	claudePrefix = claudeMCP + claudeServer
)

// claudeCreds is the file claude keeps the login in.
const claudeCreds = ".credentials.json"

// claudeEnv keeps the step to one request with nothing of the machine's in
// it: no update, telemetry or memory, no CLAUDE.md, no compaction (an extra
// request; the harness owns the context limit), no token budget reminder, no
// other model and no retry after a refusal (the harness owns what follows
// one). A description past claude's default cut would change our tools.
// --strict-mcp-config keeps the account's claude.ai connectors out, but claude
// still asks for their list unless they are off here too.
//
// Without compaction claude refuses, with no request, a prompt within 23k
// tokens of the window it believes the model has, and for a model newer than
// itself it believes in 200k. So it is told 1M, the largest window of any
// Claude model, which it takes for every model when compaction is off: the
// session's context limit ends a session first, and the API refuses what a
// model cannot take.
var claudeEnv = []string{
	"DISABLE_AUTOUPDATER=1",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	"DISABLE_TELEMETRY=1",
	"DO_NOT_TRACK=1",
	"ENABLE_CLAUDEAI_MCP_SERVERS=false",
	"CLAUDE_CODE_DISABLE_CLAUDE_MDS=1",
	"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
	"DISABLE_AUTO_COMPACT=1",
	"DISABLE_COMPACT=1",
	"CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000",
	"CLAUDE_CODE_TOTAL_TOKENS_REMINDER=off",
	"CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=100000",
	"CLAUDE_CODE_NO_MODEL_FALLBACK=1",
	"CLAUDE_CODE_DISABLE_REFUSAL_RETRY=1",
}

// stopHook is the PreToolUse answer: deny the call and end claude's turn, so
// no tool runs and no second request goes out.
const stopHook = `{"continue":false,"stopReason":"mainplane runs tools","hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"mainplane runs tools"}}`

// noTurn is claude's error, before any request, for a --resume-session-at that
// is not in the transcript as it loads it. claude streams such uuids: it drops
// a turn of only thinking on load, and it makes up a uuid per block for a
// reply that came whole, as after its fallback from a failed stream.
const noTurn = "No message found with message.uuid of: "

// errAgain fails a step whose reply claude starts over, streaming or not,
// after a piece of it went to Request.Delta: the caller would get text twice.
var errAgain = errors.New("claude-code: the reply broke off after some of its text was out, and Claude Code started it over")

func ClaudeCode(dir, programs string) Provider {
	return Provider{
		Envelope: claudeCode{},
		Ends:     func() time.Time { return claudeEnds(dir) },
		Email:    func() string { email, _ := claudeAccount(dir); return email },
		Usage:    func(context.Context) (api.PlanUsage, error) { return claudeUsage(dir) },
		Run: func(ctx context.Context, body []byte, cache *Cache, emit func(statefile.Record), live Live) (statefile.Header, error) {
			sent := time.Now().UTC()
			live.Limits = func(info json.RawMessage) {
				if err := keepLimits(dir, sent, info); err != nil {
					log.Printf("claude-code: usage: %v", err) // the step is good without it
				}
			}
			return runClaude(ctx, dir, programs, body, cache, emit, live)
		},
	}
}

// claudeAccount is the email and the plan of the login in dir, as claude
// itself names the plan, each empty for not known.
func claudeAccount(dir string) (email, plan string) {
	var c struct {
		Account struct {
			Email string `json:"emailAddress"`
			Plan  string `json:"planDisplayName"`
		} `json:"oauthAccount"`
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".claude.json")) // none before the sign-in
	_ = json.Unmarshal(b, &c)
	if c.Account.Plan != "" {
		return c.Account.Email, c.Account.Plan
	}
	var l struct {
		Login struct {
			Plan string `json:"subscriptionType"` // max, pro, team or enterprise
		} `json:"claudeAiOauth"`
	}
	b, _ = os.ReadFile(filepath.Join(dir, claudeCreds))
	_ = json.Unmarshal(b, &l)
	if p := l.Login.Plan; p != "" {
		plan = strings.ToUpper(p[:1]) + p[1:]
	}
	return c.Account.Email, plan
}

type claudeCode struct{}

func (claudeCode) Name() string { return "claude-code" }

func (claudeCode) Accepts(typ string) bool { return typ == pdf || slices.Contains(images, typ) }

// Owns all but effort: claude builds the request and takes no other field.
func (claudeCode) Owns(field string) bool { return field != "effort" }

type ccReq struct {
	Model  string    `json:"model"`
	Effort string    `json:"effort,omitempty"`
	System string    `json:"system"`
	Tools  []mcpTool `json:"tools"`
	Frames []ccFrame `json:"frames"`
}

type mcpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ccFrame is one stream-json input line. A user frame with shouldQuery false
// joins the conversation without a request; only the last one queries.
type ccFrame struct {
	Type        string  `json:"type"`
	Message     anthMsg `json:"message"`
	Parent      *string `json:"parent_tool_use_id"`
	ShouldQuery *bool   `json:"shouldQuery,omitempty"`
}

// ccLimits are anthLimits but for one image: claude -p itself rejects an image
// over 5 MiB of base64 (its default maxBase64Size) before it sends.
var ccLimits = Limits{Side: 2576, Pixels: 3_700_000, Bytes: 5 << 20 * 3 / 4, Count: 100, Request: 80_000_000}

// Compile's cache is claude's own: it places the marks and, on a
// subscription, writes for 1 hour from the request start.
func (e claudeCode) Compile(req Request) ([]byte, Cache, error) {
	system, rest := Split(req.Context)
	rest = fit(e, rest, ccLimits)
	body := ccReq{Model: req.Model, System: systemText(system), Tools: []mcpTool{}}
	if v, ok := req.Params["effort"]; ok {
		if err := json.Unmarshal(v, &body.Effort); err != nil {
			return nil, Cache{}, fmt.Errorf("claude-code: effort is a string: %s", v)
		}
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, mcpTool{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	turns := Turns(rest)
	no := false
	for i, t := range turns {
		if t.Assistant {
			f, err := ccAssistant(t.Records)
			if err != nil {
				return nil, Cache{}, err
			}
			body.Frames = append(body.Frames, f)
			continue
		}
		f := ccFrame{Type: "user", Message: anthMsg{Role: "user", Content: anthUser(t.Records)}}
		if i < len(turns)-1 {
			f.ShouldQuery = &no
		}
		body.Frames = append(body.Frames, f)
	}
	cache := Cache{TTL: 3600, Anchor: "start"}
	if len(req.Context) > 0 {
		cache.Marks = []string{req.Context[len(req.Context)-1].ID}
	}
	b, err := marshal(body)
	return b, cache, err
}

// ccAssistant is the frame of an assistant turn, with claude's tool names.
func ccAssistant(recs []statefile.Record) (ccFrame, error) {
	content, err := anthAssistant(claudeCode{}.Name(), recs)
	for j, c := range content {
		if b, ok := c.(anthBlock); ok && b.Type == "tool_use" {
			b.Name = claudePrefix + b.Name
			content[j] = b
		}
	}
	return ccFrame{Type: "assistant", Message: anthMsg{Role: "assistant", Content: content}}, err
}

// ccTurn is where a step's turn ends in claude's transcript: the session and
// the uuid of its last assistant message, and whether claude exits 1 on a good
// step: --max-turns or a refusal ended it.
type ccTurn struct {
	Session string `json:"session"`
	UUID    string `json:"uuid"`
	exit1   bool
}

// turnKey names a context that ends with an assistant turn: the hash of the
// request without what claude does not keep in the transcript, effort and
// which frame queried.
func turnKey(req ccReq, frames []ccFrame) (string, error) {
	req.Effort, req.Frames = "", slices.Clone(frames)
	for i := range req.Frames {
		req.Frames[i].ShouldQuery = nil
	}
	// Through any and back, so key order is the same whether the frames
	// came from records or from the request body.
	b, err := marshal(req)
	if err != nil {
		return "", err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	if b, err = marshal(v); err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// resumable is the turn to resume for frames and the frames after it, if a
// step before ended at exactly this context and claude still has its
// transcript. It claims the turn: another step from the same context, as in a
// second fork of the session, replays instead of resuming a transcript this
// step removes. A failed step gives the claim back with release.
func resumable(dir string, req ccReq) (turn ccTurn, rest []ccFrame, key string, err error) {
	k := len(req.Frames) - 1
	for k >= 0 && req.Frames[k].Type != "assistant" {
		k--
	}
	if k < 0 {
		return ccTurn{}, req.Frames, "", nil
	}
	if key, err = turnKey(req, req.Frames[:k+1]); err != nil {
		return ccTurn{}, nil, "", err
	}
	b, err := os.ReadFile(filepath.Join(dir, "turns", key))
	if errors.Is(err, fs.ErrNotExist) {
		return ccTurn{}, req.Frames, "", nil
	}
	if err != nil {
		return ccTurn{}, nil, "", err
	}
	if err := json.Unmarshal(b, &turn); err != nil {
		return ccTurn{}, nil, "", err
	}
	if t, _ := filepath.Glob(transcript(dir, turn.Session)); len(t) == 0 {
		return ccTurn{}, req.Frames, "", nil
	}
	if err := os.Remove(filepath.Join(dir, "turns", key)); errors.Is(err, fs.ErrNotExist) {
		return ccTurn{}, req.Frames, "", nil
	} else if err != nil {
		return ccTurn{}, nil, "", err
	}
	return turn, req.Frames[k+1:], key, nil
}

// release gives back the claim on a turn.
func release(dir string, turn ccTurn, key string) error {
	b, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "turns", key), b, 0o600)
}

// transcript is the glob of a session's transcript: claude keeps it under a
// directory named after its working directory.
func transcript(dir, session string) string {
	return filepath.Join(dir, "projects", "*", session+".jsonl")
}

// keepTurn notes where this step's turn ends, for the next step to resume,
// and drops the transcript it resumed: claude forked it into this one.
func keepTurn(dir string, req ccReq, recs []statefile.Record, end ccTurn, resumed ccTurn) error {
	f, err := ccAssistant(recs)
	if err != nil {
		return err
	}
	next, err := turnKey(req, append(slices.Clone(req.Frames), f))
	if err != nil {
		return err
	}
	b, err := json.Marshal(end)
	if err != nil {
		return err
	}
	turns := filepath.Join(dir, "turns")
	if err := os.MkdirAll(turns, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(turns, next), b, 0o600); err != nil {
		return err
	}
	if resumed.Session == "" {
		return nil
	}
	return dropTranscript(dir, resumed)
}

func dropTranscript(dir string, turn ccTurn) error {
	old, _ := filepath.Glob(transcript(dir, turn.Session))
	for _, p := range old {
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	return nil
}

// runClaude is one step: claude installed, the inert MCP server and the hook
// on a loopback port, the frames replayed, the stream read to its result.
func runClaude(ctx context.Context, dir, programs string, body []byte, cache *Cache, emit func(statefile.Record), live Live) (_ statefile.Header, err error) {
	var req ccReq
	if err := json.Unmarshal(body, &req); err != nil {
		return statefile.Header{}, err
	}
	bin, err := installClaude(ctx, dir, programs)
	if err != nil {
		return statefile.Header{}, err
	}
	resumed, frames, key, err := resumable(dir, req)
	if err != nil {
		return statefile.Header{}, err
	}
	defer func() {
		if err != nil && key != "" {
			err = errors.Join(err, release(dir, resumed, key))
		}
	}()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return statefile.Header{}, err
	}
	defer func() { _ = ln.Close() }()
	go func() { _ = http.Serve(ln, inert(req.Tools)) }()
	base := "http://" + ln.Addr().String()
	// claude puts its working directory in the request, so it stays the same
	// across steps for the cache.
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return statefile.Header{}, err
	}
	sys, err := os.CreateTemp(dir, "system-*.txt")
	if err != nil {
		return statefile.Header{}, err
	}
	defer func() { _ = os.Remove(sys.Name()) }()
	_, err = sys.WriteString(req.System)
	if cerr := sys.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return statefile.Header{}, err
	}
	mcp := fmt.Sprintf(`{"mcpServers":{"mainplane":{"type":"http","url":%q}}}`, base+"/mcp")
	settings := fmt.Sprintf(`{"hooks":{"PreToolUse":[{"matcher":"%s.*","hooks":[{"type":"http","url":%q,"onFailure":"block"}]}]}}`, claudePrefix, base+"/hook")
	args := []string{
		"-p", "--model", req.Model, "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--system-prompt-file", sys.Name(), "--tools", "", "--strict-mcp-config", "--mcp-config", mcp, "--settings", settings,
		"--allowedTools", claudePrefix + "*", "--setting-sources", "", "--disable-slash-commands", "--max-turns", "1",
	}
	args = append(args, claudeOptions(req, resumed, live)...)
	run, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	cmd := exec.CommandContext(run, bin, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = work, claudeEnviron(dir), 5*time.Second
	var stderr tail
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return statefile.Header{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return statefile.Header{}, err
	}
	if err := cmd.Start(); err != nil {
		return statefile.Header{}, err
	}
	timer := time.AfterFunc(idle, func() { cancel(fmt.Errorf("claude-code: no output for %s", idle)) })
	defer timer.Stop()
	out := bufio.NewReader(idleReader{stdout, timer})
	var recs []statefile.Record
	h, end, err := replay(stdin, out, frames, cache, func(r statefile.Record) { recs = append(recs, r); emit(r) }, live)
	if err != nil {
		cancel(err)
	}
	werr := cmd.Wait()
	if cause := context.Cause(run); cause != nil && !errors.Is(cause, err) {
		return statefile.Header{}, cause
	}
	if err != nil && key != "" && strings.Contains(stderr.String(), noTurn+resumed.UUID) {
		key = "" // not given back, so this step and every later one replays the context whole
		if err := dropTranscript(dir, resumed); err != nil {
			return statefile.Header{}, err
		}
		return runClaude(ctx, dir, programs, body, cache, emit, live)
	}
	var exit *exec.ExitError
	if err == nil && werr != nil && (!end.exit1 || !errors.As(werr, &exit) || exit.ExitCode() != 1) {
		err = werr
	}
	if err != nil && stderr.b.Len() > 0 {
		err = fmt.Errorf("%w\nclaude stderr: %s", err, stderr.b.Bytes())
	}
	if err != nil {
		return statefile.Header{}, err
	}
	return h, keepTurn(dir, req, recs, end, resumed)
}

// claudeOptions are the flags only some steps have.
func claudeOptions(req ccReq, resumed ccTurn, live Live) []string {
	var args []string
	if resumed.Session != "" {
		args = append(args, "--resume", resumed.Session, "--resume-session-at", resumed.UUID, "--fork-session")
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	if live.Delta != nil {
		args = append(args, "--include-partial-messages")
	}
	return args
}

// replay sends the frames one by one, waiting for claude to take each
// shouldQuery false frame before the next, or they merge into the query;
// then it reads the step.
func replay(stdin io.WriteCloser, out *bufio.Reader, frames []ccFrame, cache *Cache, emit func(statefile.Record), live Live) (statefile.Header, ccTurn, error) {
	for _, f := range frames {
		b, err := marshal(f)
		if err != nil {
			return statefile.Header{}, ccTurn{}, err
		}
		if _, err := stdin.Write(append(b, '\n')); err != nil {
			return statefile.Header{}, ccTurn{}, err
		}
		if f.ShouldQuery == nil {
			continue
		}
		for {
			line, err := out.ReadBytes('\n')
			if err != nil {
				return statefile.Header{}, ccTurn{}, fmt.Errorf("claude-code: replay: %w", err)
			}
			var e ccEvent
			if json.Unmarshal(line, &e) == nil && e.Type == "result" {
				if e.IsError {
					return statefile.Header{}, ccTurn{}, fmt.Errorf("claude-code: replay: %s", line)
				}
				break
			}
		}
	}
	if err := stdin.Close(); err != nil {
		return statefile.Header{}, ccTurn{}, err
	}
	return claudeStream(out, cache, emit, live)
}

type ccEvent struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype"`
	UUID    string          `json:"uuid"`
	Session string          `json:"session_id"`
	IsError bool            `json:"is_error"`
	Result  string          `json:"result"`
	Stop    string          `json:"stop_reason"`
	Usage   json.RawMessage `json:"usage"`
	Message json.RawMessage `json:"message"`
	Event   anthEvent       `json:"event"`
	Limits  json.RawMessage `json:"rate_limit_info"`
}

// Stream reads claude's stream-json: an assistant event per finished block,
// then the result with the request's usage. Blocks are kept as claude gave
// them. With --include-partial-messages the API's own events come too, as
// stream_event; only the pieces of reply text are read from them.
func (claudeCode) Stream(resp io.Reader, cache *Cache, emit func(statefile.Record), live Live) (statefile.Header, error) {
	h, _, err := claudeStream(resp, cache, emit, live)
	return h, err
}

// claudeReply is the message that streams and whether a piece of it is out.
type claudeReply struct {
	id    string
	piece bool
}

// message fails if claude goes on to another message after a piece is out.
func (r *claudeReply) message(id string) error {
	if r.piece && id != r.id {
		return errAgain
	}
	r.id = id
	return nil
}

func (r *claudeReply) event(v anthEvent, live Live) error {
	if v.Type == "message_start" {
		return r.message(v.Message.ID)
	}
	if live.Delta != nil && v.Delta != nil && v.Delta.Type == "text_delta" {
		live.Delta(v.Delta.Text)
	}
	return nil
}

func (r *claudeReply) assistant(e ccEvent, end *ccTurn, cache *Cache, emit func(statefile.Record)) error {
	var m struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	}
	if json.Unmarshal(e.Message, &m) == nil && m.Model == "<synthetic>" { // claude's own error text, not the model's
		return nil
	}
	if err := r.message(m.ID); err != nil {
		return err
	}
	end.UUID = e.UUID
	return claudeMessage(e.Message, cache, emit)
}

// claudeStream is Stream and where the turn ends in claude's transcript.
func claudeStream(resp io.Reader, cache *Cache, emit func(statefile.Record), live Live) (statefile.Header, ccTurn, error) {
	var end ccTurn
	var reply claudeReply
	live = live.pieces(&reply.piece)
	r := bufio.NewReader(resp)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) == 0 {
			if err != nil {
				return statefile.Header{}, ccTurn{}, fmt.Errorf("claude-code: stream ended before its result: %w", err)
			}
			continue
		}
		var e ccEvent
		if err := json.Unmarshal(line, &e); err != nil {
			return statefile.Header{}, ccTurn{}, fmt.Errorf("claude-code: %w: %.200s", err, line)
		}
		switch e.Type {
		case "stream_event":
			if err := reply.event(e.Event, live); err != nil {
				return statefile.Header{}, ccTurn{}, err
			}
		case "rate_limit_event": // before the result, also of a step that a limit fails
			if live.Limits != nil {
				live.Limits(e.Limits)
			}
		case "assistant":
			if err := reply.assistant(e, &end, cache, emit); err != nil {
				return statefile.Header{}, ccTurn{}, err
			}
		case "result":
			// A call without mcp__ ends at --max-turns, not at the hook,
			// and claude exits 1. So it does on a refusal, a step the harness ends.
			end.exit1 = e.Subtype == "error_max_turns" && e.Stop == "tool_use" || e.Stop == "refusal"
			if e.IsError && !end.exit1 {
				return statefile.Header{}, ccTurn{}, claudeError(e)
			}
			var usage statefile.Usage
			if err := anthApply(e.Usage, &usage); err != nil {
				return statefile.Header{}, ccTurn{}, fmt.Errorf("claude-code: %w", err)
			}
			cache.settle(usage, e.Stop)
			end.Session = e.Session
			return statefile.Header{Usage: &usage, Stop: e.Stop}, end, nil
		}
	}
}

// claudeError is the error of a result that is one. An error claude words as
// the API's has the subtype success and the error as the result's text. Its
// refusal of a prompt past the window is one, and no retry mends it: the
// context only grows.
func claudeError(e ccEvent) error {
	s := "claude-code: " + e.Result
	if e.Subtype != "success" {
		s = fmt.Sprintf("claude-code: %s: %s", e.Subtype, e.Result)
	}
	if e.Result == "Prompt is too long" {
		s += "\nThe context is past what Claude takes for this model, so this session cannot go on. Use /continue to carry it into a new one."
	}
	return errors.New(s)
}

// claudeMessage emits the blocks of an assistant event's message and adds
// what it says of the cache: the TTL of its writes and the server's reason
// for a miss.
func claudeMessage(msg json.RawMessage, cache *Cache, emit func(statefile.Record)) error {
	var m struct {
		Content     []json.RawMessage `json:"content"`
		Usage       anthUsage         `json:"usage"`
		Diagnostics *struct {
			Miss json.RawMessage `json:"cache_miss_reason"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return fmt.Errorf("claude-code: %w: %.200s", err, msg)
	}
	if c := m.Usage.CacheCreation; c != nil && c.Ephemeral1h == 0 && c.Ephemeral5m > 0 {
		cache.TTL = 300 // claude writes for 5 minutes on an account that spends usage credits
	}
	if d := m.Diagnostics; d != nil && string(d.Miss) != "null" {
		cache.Miss = d.Miss
	}
	for _, raw := range m.Content {
		rec, ok, err := claudeBlock(raw)
		if err != nil {
			return err
		}
		if ok {
			emit(rec)
		}
	}
	return nil
}

// claudeBlock is the record for one content block.
func claudeBlock(raw json.RawMessage) (statefile.Record, bool, error) {
	var b struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return statefile.Record{}, false, err
	}
	switch b.Type {
	case "text":
		if b.Text == "" {
			return statefile.Record{}, false, nil
		}
		return statefile.Record{Header: statefile.Header{Kind: statefile.Text, Type: "text/plain"}, Body: []byte(b.Text)}, true, nil
	case "thinking", "redacted_thinking":
		return statefile.Record{Header: statefile.Header{Kind: statefile.Thinking, Type: "application/json", Provider: "claude-code"}, Body: raw}, true, nil
	case "tool_use":
		name := strings.TrimPrefix(strings.TrimPrefix(b.Name, claudeMCP), claudeServer)
		r, err := callRecord(b.ID, name, string(b.Input))
		return r, err == nil, err
	}
	return statefile.Record{}, false, fmt.Errorf("claude-code: unknown block %.200s", raw)
}

// inert serves the tools as an MCP server (streamable HTTP, JSON answers)
// whose calls never run, and the PreToolUse hook that keeps claude from
// calling it.
func inert(tools []mcpTool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, stopHook)
	})
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.ID == nil { // a notification
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch in.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": in.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "mainplane", "version": claudeVersion}}
		case "tools/list":
			result = map[string]any{"tools": tools}
		case "tools/call":
			result = map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": "mainplane runs tools"}}}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": in.ID, "result": result})
	})
	return mux
}

// claudeEnviron is the harness's environment without any Anthropic or Claude
// setting, which could swap the login for an API key or another config, plus
// the provider's config dir and claudeEnv.
func claudeEnviron(dir string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if k := strings.ToUpper(kv); !strings.HasPrefix(k, "ANTHROPIC_") && !strings.HasPrefix(k, "CLAUDE_") {
			env = append(env, kv)
		}
	}
	return append(append(env, "CLAUDE_CONFIG_DIR="+dir), claudeEnv...)
}

// tail keeps the last bytes claude wrote to stderr for the error.
type tail struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b.Write(p)
	if over := t.b.Len() - 4096; over > 0 {
		t.b.Next(over)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
}

// visit starts the line claude auth login prints its second URL on.
const visit = "If the browser didn't open, visit: "

var installMu sync.Mutex

// installClaude puts the pinned claude in programs the first time a step
// needs it, from npm, checked against its integrity, and returns its path. A
// harness up to v0.6.16 had it in dir: that one is moved.
func installClaude(ctx context.Context, dir, programs string) (string, error) {
	npm := func(s string) string { return cmp.Or(map[string]string{"windows": "win32", "amd64": "x64"}[s], s) }
	platform := npm(runtime.GOOS) + "-" + npm(runtime.GOARCH)
	want, ok := claudeIntegrity[platform]
	if !ok {
		return "", fmt.Errorf("claude-code: Claude Code has no build for %s", platform)
	}
	exe := "claude"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	bin := filepath.Join(programs, "claude-"+claudeVersion, exe)
	installMu.Lock()
	defer installMu.Unlock()
	if _, err := os.Stat(bin); err == nil {
		return bin, nil
	}
	_ = os.RemoveAll(programs) // it holds only claude, and this harness runs only this version
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		return "", err
	}
	if err := os.Rename(filepath.Join(dir, "claude-"+claudeVersion, exe), bin); err == nil {
		return bin, nil
	}
	url := fmt.Sprintf("https://registry.npmjs.org/@anthropic-ai/claude-code-%s/-/claude-code-%s-%s.tgz", platform, platform, claudeVersion)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("claude-code: %s: %s", url, resp.Status)
	}
	tgz, err := os.CreateTemp(programs, "claude-*.tgz")
	if err != nil {
		return "", err
	}
	defer func() { _ = tgz.Close(); _ = os.Remove(tgz.Name()) }()
	sum := sha512.New()
	if _, err := io.Copy(io.MultiWriter(tgz, sum), resp.Body); err != nil {
		return "", err
	}
	if got := "sha512-" + base64.StdEncoding.EncodeToString(sum.Sum(nil)); got != want {
		return "", fmt.Errorf("claude-code: %s has integrity %s, want %s", url, got, want)
	}
	if _, err := tgz.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	zr, err := gzip.NewReader(tgz)
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("claude-code: %s has no package/%s", url, exe)
		}
		if err != nil {
			return "", err
		}
		if h.Name == "package/"+exe {
			break
		}
	}
	part := bin + ".part"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o700)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, tr)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return bin, os.Rename(part, bin)
}

// claudeLogin is Anthropic's own sign-in: claude auth login, with the
// provider's dir as its config dir. It opens a URL that redirects to its
// callback on localhost with $BROWSER, here a script that keeps it in a
// file, and prints a second URL, for a browser on another machine, whose
// sign-in ends on Anthropic's page with a code to copy; it reads that code
// on stdin. The person opens the second URL and pastes the code. A pasted
// localhost address, of the first URL, is handed to claude's callback.
// claude keeps the login in dir; the harness sees only the code, which
// works once.
func claudeLogin(ctx context.Context, dir, programs string, show func(Prompt), paste <-chan string) error {
	bin, err := installClaude(ctx, dir, programs)
	if err != nil {
		return err
	}
	script, body := filepath.Join(dir, "browser.sh"), "#!/bin/sh\nprintf '%s' \"$1\" > \"$0.url\"\n"
	if runtime.GOOS == "windows" {
		script, body = filepath.Join(dir, "browser.cmd"), "@echo %1> \"%~f0.url\"\r\n" // %1 keeps cmd's quotes, which the reader trims
	}
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		return err
	}
	_ = os.Remove(script + ".url")
	cmd := exec.CommandContext(ctx, bin, "auth", "login", "--claudeai")
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, append(claudeEnviron(dir), "BROWSER="+script), 5*time.Second
	stdin, err := cmd.StdinPipe() // open: at its end claude would stop waiting for a code
	if err != nil {
		return err
	}
	var out tail
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var opened []byte
	for len(opened) == 0 || !strings.Contains(out.String(), visit) {
		select {
		case err := <-done:
			return fmt.Errorf("claude auth login ended before it opened its URL: %w: %s", err, out.b.Bytes())
		case <-time.After(100 * time.Millisecond):
		}
		opened, _ = os.ReadFile(script + ".url")
	}
	u, err := neturl.Parse(strings.Trim(strings.TrimSpace(string(opened)), `"`))
	if err != nil {
		return err
	}
	cb, err := neturl.Parse(u.Query().Get("redirect_uri"))
	if err != nil {
		return err
	}
	manual, _, _ := strings.Cut(strings.SplitAfterN(out.String(), visit, 2)[1], "\n")
	show(Prompt{Text: "Visit this URL in a browser and sign in to Claude. Then copy the code it shows and paste it here.", URL: strings.TrimSpace(manual), Paste: true})
	for {
		select {
		case text := <-paste:
			if !strings.HasPrefix(text, "http") {
				if _, err := io.WriteString(stdin, text+"\n"); err != nil {
					return err
				}
				continue
			}
			if err := claudeCallback(ctx, cb, text); err != nil {
				return err
			}
		case err := <-done:
			if err == nil {
				return dropLimits(dir) // of the account that was signed in before
			}
			err = fmt.Errorf("claude auth login: %w: %s", err, out.b.Bytes())
			if strings.Contains(out.String(), "status code 400") { // a code that is wrong, used or too old
				err = fmt.Errorf("%w %w", LoginError("Claude did not accept that code. Sign in again and paste the new code."), err)
			}
			return err
		}
	}
}

// claudeEnds is when the login in dir ends, by the file claude keeps it in:
// the date the sign-in gave, about four weeks on, which no use and no renewal
// moves. When Anthropic refuses the login before that, claude empties its
// tokens in the file and keeps the date, so the login ended when the file was
// written. No error text tells this: claude has the same 401 for an expired
// access token when only its renewal failed, which the next step mends. It is
// zero with no such file: a harness run by hand in a Mac's desktop session has
// claude keep the login in the Keychain. An installed one, a daemon, has the file.
func claudeEnds(dir string) time.Time {
	path := filepath.Join(dir, claudeCreds)
	var file struct {
		Login *struct {
			Access  string `json:"accessToken"`
			Refresh string `json:"refreshToken"`
			Ends    int64  `json:"refreshTokenExpiresAt"` // Unix milliseconds
		} `json:"claudeAiOauth"`
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &file) != nil || file.Login == nil {
		return time.Time{}
	}
	if file.Login.Access == "" && file.Login.Refresh == "" {
		if st, err := os.Stat(path); err == nil {
			return st.ModTime().UTC()
		}
	}
	if file.Login.Ends == 0 {
		return time.Time{}
	}
	return time.UnixMilli(file.Login.Ends).UTC()
}

// claudeCallback hands claude's callback the address the browser landed on,
// as the browser would have.
func claudeCallback(ctx context.Context, cb *neturl.URL, pasted string) error {
	u, err := neturl.Parse(strings.TrimSpace(pasted))
	if err != nil || u.Host != cb.Host || u.Path != cb.Path || u.Query().Get("code") == "" {
		return fmt.Errorf("claude: the pasted text is not the address %s?code=...: start again", cb)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return err
	}
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("claude: its callback: %w", err)
	}
	if err := r.Body.Close(); err != nil || r.StatusCode < 400 {
		return err
	}
	return fmt.Errorf("claude: its callback answered %s", r.Status)
}
