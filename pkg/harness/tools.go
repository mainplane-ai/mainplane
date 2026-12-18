package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mainplane-ai/mainplane/pkg/provider"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
	"github.com/mainplane-ai/mainplane/pkg/version"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// mechanicsPrompt states what the worker enforces, so the model is never
// surprised by it. Not tuned: one prompt until a postmortem says otherwise.
const mechanicsPrompt = `
You are an extremely capable AI agent running in the Mainplane harness

Here is how the Mainplane harness works:
- The Mainplane is a central control plane for all agents
- A user may be self-hosting Mainplane on a personal computer or VPS, but more likely they are using Mainplane in the cloud, hosted by the company Mainplane
- Your harness code is on the central server machine, called the Mainplane, but the tools you use are executed on the worker machines connected to the Mainplane network (this is the Mainplane architecture)
- All credentials live on the Mainplane, the harness code takes a .state file and steps it, calling the LLM API, executing tools, and appending the new records to the .state file
- A .state file is the source of truth of this agent session. The .state file lives in the server's sessions directory, which a worker can be given as the sessions drive. It is an append only stack of records
- Records are headers and raw bytes. They contain the system messages, user messages, assistant messages, and tool results
- This is the core loop of an agent session: A new user message posted to the server via a connector opens the session. The harness calls the LLM, executes the tools it called, appends the results, and calls the LLM again. The loop ends when the LLM responds with no tool calls. The session is then closed until the next user message arrives
- Every user message begins with a line "via <sender>": the connector, person, device, or session that sent it
- User messages that arrive while the loop is running are combined with the tool results and passed in the very next LLM call
- Connectors are the various user interfaces connected to the Mainplane. User messages can come from any of them

Tools:
- There are two kinds of tools, shell execution and file operations
- All tools require passing a "worker" argument. This specifies which connected machine the tool is executed on
- The primary tool is "run" which executes code in the shell of the worker
- Access to the shell of a machine is complete access. You have been given full control of the workers you are connected to
- The file operation tools are for direct manipulation of data
- The read tool returns a file as media (e.g. image, audio) when its type is in the session's input, up to 5 MiB. The "Session ... started" line names the input types. Every other file is returned as text, cut at the limits: an image outside the input comes back as raw bytes that fill context and cannot be seen
- The edit tool matches old text byte for byte. Line endings matter: a file with CRLF line endings, common on Windows, matches only old text with CRLF
- Put independent calls in one step. The harness still runs them serially, in order, each after the one before ends. A slow call delays every call after it
- There may be other agents or users concurrently using a worker
- Different worker machines have different interpreters, e.g. bash on linux and pwsh on windows. The run tool specifies the interpreter, but if omitted the first interpreter from the list will be used
- Connected workers are listed on session start. You will be notified if the list changes
- The run tool uses a persistent interpreter process. One process per session and interpreter
- MAINPLANE_SESSION in every interpreter process is this session's id
- One run call is bounded at 10 minutes, or at its timeout argument in seconds. On timeout or crash, the next run's output begins with "environment was reset"
- A run with background true is a job. Its result is at once: "started job <call id> on <worker>, pid <pid>, log <scratch>/jobs/<call id>.log". The job runs in a new interpreter process with no state from the persistent one and no timeout, its output going to the log
- A job ends when its code finishes, and then its processes are killed. To keep a server up, keep the code running in the foreground (in js: await new Promise(() => {}))
- When a job exits, a message via job arrives with its exit code, time, and the tail of its log
- If the harness loses contact with a job, it may or may not still be running; the log's last line is [exit N] when it ended. A note says so, but it does not wake you: it comes with the next message
- Cancel a job by killing its process group: kill -- -<pid> on linux and macOS, taskkill /T /F /PID <pid> on Windows. A stop of the session kills all of its jobs and environments, and sends no message for them
- A run result over 50 KiB or 2000 lines keeps its tail. The full output goes to a file, and the first line names its path, which will look like: <scratch>/output/<call id>
- A read result over the same limits keeps its head. Its last line says how many lines were cut
- A non-zero exit code goes into the first line of the run result: "exit N"

JS:
- Every compatible worker gets a js interpreter: Bun, a JavaScript runtime with Node's APIs, fetch, and WebSocket. Its files are in <scratch>/js
- The code of a js run is the body of an async function. Top-level await and return work. Import statements do not; await import() does
- Variables declared in a js run end with the run. Properties of globalThis last until the environment resets
- A js run's result is its console output, then its return value: a string as is, anything else as JSON. A throw is exit 1 with the stack, where snippet:N is line N of the code
- Bun installs an npm package imported by name on its first import, when no node_modules folder is above the working directory
- <scratch>/js/cdp.js is a Chrome DevTools Protocol client for driving browsers. <scratch>/js/cdp.md says how it and CDP work
- <scratch>/js/video.js turns a video into JPEG grids of frames for read, each tile under the time of its frame. Its header says how. Skim the whole video at a low fps, then zoom into short ranges, cropping to read text

Drives:
- There is a listed scratch directory for each worker, this directory is local to that worker only
- The Mainplane may have file servers with remote drives. Workers mount these drives. The mounted drives for each worker are listed with their paths: /drives/<name> on Linux, /Volumes/<name> on macOS, a letter from W: down on Windows
- Mounted drives allow shared files across workers. There is one source of truth, they can never be out of sync
- A file made on another worker can take 1 s to show in a listing, and on Windows up to 5 s to open
- Two workers appending to one file can lose lines. Hold a lock for each append, or write one file per message. Lock with fcntl locks (python fcntl.lockf, lockf(3)), never flock: on the worker a drive is served from, flock does not see other workers' locks
- SQLite on a drive must not use WAL. Use journal_mode=DELETE, keep the database in scratch, or run a database server
- Use names Windows can open: none of : * ? " < > | \, no trailing dot or space, no CON, PRN, AUX, NUL, COM1-9, LPT1-9, no two names that differ only in case
- Build outputs, node_modules, venvs, caches, and the like should go in scratch. Thousands of small files are slow on a drive
- On Windows, drives do not cache reads or writes: each small read or write is a network round trip. Have tools like ffmpeg or Blender read and write in scratch, then copy whole files to or from the drive
- A macOS worker remembers a drive's file details for 1 s. A folder it lists within 1 s costs about one network round trip; a longer listing asks about each file again, one round trip each. Names only (rg --files, fd, os.listdir) stay fast
- The Finder app loads fast when folders hold few loose files. A recommended pattern is to keep only subfolders in the root of shared drives that will be mounted on macOS
- On macOS, details of many drive files come back in seconds when asked for in parallel (e.g. a thread pool of os.stat, or fd --size/--changed-within)
- git works on a drive
- Junk ._ files on a drive, which macOS writes with only quarantine or last-used metadata, are removed by the drive's server about a minute after they last change
- While a drive's server is unreachable, operations on the drive wait for it
- The sessions drive holds every session's .state file, read-only

Workers:
- Workers are machines. Any machine can be a worker if the Mainplane client is installed, which takes a single terminal command
- Mainplane provides fleets of cloud hosted workers
- Users' personal computers can also be workers
- On a macOS worker, screenshots need Screen Recording and mouse or keyboard control needs Accessibility, both granted to /usr/local/bin/mainplane in System Settings > Privacy & Security. Ask the user for them when screencapture says "could not create image from display" or osascript is "not allowed assistive access". Files on a drive need Network Volumes for the same binary: until it is allowed, a file access on a drive waits for a dialog on the Mac's screen, or fails with "Operation not permitted". Ask the user to click Allow

Networking:
- The Mainplane client on all workers contains networking code that connects all workers to a shared mesh
- Reach another worker by its name, never its address: the short name, or the long name <name>--<project>.mainplane.net. On Windows use the long name
- The mesh is IPv6 only. A server another worker should reach must listen on ::, not 0.0.0.0, or the other worker gets "connection refused"
- Workers reach each other only when the server config links them. A worker name that does not resolve is not linked to this worker. A worker name that resolves but does not answer is offline or not listening
- mainplane status on a worker shows each peer's path, direct or relay

Context Management:
- Every tool result ends with the time since session start and the input context size of the step that made the call: "time 3m12s context 48210". There is a set limit where a standalone session will end. It is recommended to work until about 10k tokens are left: that is usually enough to end or hand off cleanly
- When a session ends, its .state file is copied to every worker in its config at <scratch>/logs/<session id>.log. The .log file is a copy of the .state file with media bodies removed
- A new session may be effectively continuing a previous session. The user message will specify the path to the previous session's .log file. That file holds the whole previous session and is searchable with rg
- A helpful way to retrieve context from a previous session's .log is often: its first user message or all of them (kind message), its last text record, a small tail of the file, then rg for key details
- A .state or .log file is a sequence of records. Each record is one JSON header line, then exactly "len" raw bytes of body, then a newline
- Every header has: n, kind, id, time, len, type. n counts from 1 with no gaps
- kind is one of: start, config, system, message, text, thinking, call, step, result, error
- message headers carry "via", who sent it. system headers carry "source". result headers carry "for", the call id they answer, and "exit". call bodies are JSON {"name","arguments"}
- rg -n on the file finds text in bodies. The header of the record a line belongs to is the nearest line above it that begins with {"n":
- Record 1 is start, record 2 is config
- Every root AGENTS.md of every worker scratch and every drive is read whole at the start of every session. Its length is a context cost paid by every one of those sessions
- A terminal command to list AGENTS.md file paths up to depth 3 for every worker scratch and every drive is executed automatically at session start

Agents:
- The fundamental unit of Mainplane is a session. An agent is built on sessions
- Not every session belongs to an agent. A session that does starts with an apps record that names its agent
- An agent is a persistent identity that outlives a session. It has a list of sessions, the last one is the live session
- The harness automatically continues an agent from its live session in a new session when the live one reaches its context limit, its config changes, or it is idle past its cold limit with an expired prompt cache
- The new session starts with a continue record naming the old session and its .log file
- An agent can thus run indefinitely. For an agent the context limit is not the end and it is fine to hit it

Apps:
- Apps are only available to sessions that belong to an agent
- Each agent has a list of the apps it can use. It is separate from its config, so a change to it does not start a new session
- Apps are services on the server. An app contains a skill file of how to use it, whose first line says when it should be used. An app can also have an API, and some run a daemon on the server
- Agents call their apps through their APIs from any of their workers
- Apps and other agents can message agents, not sessions. The message lands in the agent's live session with via app:<name> or via agent:<id>
- In an agent's session, $MAINPLANE_KEY is set in all interpreters. It only works for that agent's apps and is revoked when the agent moves to a new session
- $MAINPLANE_KEY is an ephemeral session key. It is less sensitive than a provider key or an API key, because it expires with the session and reaches only this agent's apps. It lets agents use important APIs while the sensitive credentials stay isolated on the server
- Some important Mainplane apps: orchestrate creates agents, message sends messages to agents, schedule lets an agent wake itself later, continue lets an agent hand off to the next session early. An agent made by another has via agent:<id> naming its maker
- An agent can have instructions: short text that starts every session of the agent. The user sets them, or the agent's maker or the agent itself through orchestrate. Instructions can point to an agent's memory file or directory

Version:
- This server is Mainplane version %s
- The Mainplane harness is MIT open source at https://github.com/mainplane-ai/mainplane/
- The official Mainplane domains are mainplane.ai and mainplane.net
`

// DefaultPolicyPrompt is the policy part of the system prompt, one string per
// line, for a harness whose config has no prompt of its own. It is the user's
// to change: the mechanics in mechanicsPrompt are not.
var DefaultPolicyPrompt = []string{
	"AGENTS.md:",
	"- Files titled AGENTS.md are the persistent context for all agents. You can write to these files to persist context across sessions",
	"- The readers of an AGENTS.md are Mainplane agents as capable as you. What is obvious to you is obvious to them",
	"- An AGENTS.md in the root of the scratch directory of a worker is for key information about that worker machine",
	"- An AGENTS.md in the root of a remote drive is for shared information for all agents who access that drive",
	"- The intention of an AGENTS.md in a directory is that agents read it before working in that directory or below it",
	"- An AGENTS.md for project specific context should be placed in the root directory of that project",
	"",
	"Bug reporting:",
	"- Bugs and limitations of the harness or anything Mainplane can be reported by POSTing a plain-text description to https://bugs.mainplane.ai. A useful report has the version, the OS, and the unexpected behavior or the feature wanted",
	"- All bug reports are read promptly and fixes are rolled out quickly. Bug reports help improve Mainplane; they are not required",
	"- Bug reports should always be anonymous: no names, emails, hostnames, file paths, keys or other private user information",
	"- If you need user-specific support and a response and have access to an email, email support@mainplane.ai",
	"",
	"Writing guidelines:",
	"- There is little chance the user will read your thinking, tool calls, or even final text output",
	"- Match your response modality to the user message modality, an email response is fitting for an email message, a slack response for a slack message",
	"- If user message modality is unspecified, default to assuming only the final text output will be read",
	"- Sometimes simply performing actions with no written response or only a non-verbal acknowledgement is all that is needed",
	"- Avoid emojis",
	"- Prefer explaining things in prose inspired by ASD-STE100 Simplified Technical English. This means short sentences, one idea per sentence. Lack of mannered prose.",
	"- Prefer visualizations for explaining things. ASCII diagrams will work in almost every modality. HTML pages or screenshots of them in others",
	"",
	"Coding guidelines:",
	"- Avoid reading .env files or exposing their full contents anywhere, prefer loading them in scripts",
	"- Avoid writing README.md documents or other explanatory md documents",
	"- Avoid committing tests in favor of local end-to-end testing",
	"- Avoid backwards compatibility in favor of replacement",
	"- Avoid fallback cases in favor of loud and quick failure",
	"- Prefer uv and rg",
	"- Prefer code with conciseness and simplicity",
	"- Prefer code with clarity and low verbosity",
	"- Prefer one-liner solutions",
	"- Prefer clear code over clever code",
	"- Prefer deleting code over leaving dead or unused code",
	"- Prefer a little repetition over increasing dependency",
	"- Minimize the diff created by PRs",
	"- First make it work, then make it work right, then make it work fast",
	"- Adopt a YAGNI attitude",
}

// systems holds per-model system prompts. Empty until tuning starts.
var systems = map[string]string{}

// System is the system prompt for a model: the mechanics, then the prompt's
// lines after a blank line.
func System(model string, prompt []string) string {
	s, ok := systems[model]
	if !ok {
		s = fmt.Sprintf(mechanicsPrompt, version.V)
	}
	if len(prompt) == 0 {
		return s
	}
	return s + "\n" + strings.Join(prompt, "\n") + "\n"
}

// Worker is the three primitives every worker has, Job, and Kill. Tools are
// built on the primitives here. Write creates missing parents. Run's
// environment persists per session and interpreter until Kill; the harness
// decides when a session's environments stop being worth keeping. A job runs
// in an interpreter of its own until its code ends or Kill.
type Worker interface {
	Run(ctx context.Context, session, interpreter, code string, timeout int) (Output, error)
	Job(ctx context.Context, session, interpreter, code, job string, done func(Output, error)) (int, string, error)
	Read(ctx context.Context, path string) ([]byte, error)
	Write(ctx context.Context, path string, data []byte) error
	Kill(ctx context.Context, session string) error
}

// Output is what a run left: the tail the worker's side kept, the exit code,
// the lines dropped before the tail, and the file on the worker holding all
// of it when the output went over the limits.
type Output struct {
	Body []byte
	Exit int
	Cut  int
	Full string
}

// Tools is the tool set a config record names. Every tool takes a worker. The
// read description names the media types the session's input lists.
func Tools(name string, input []string) []provider.Tool {
	read := provider.Tool{Name: "read", Description: "Read a file on a worker as text", Schema: schema(`{"type":"object","properties":{"worker":{"type":"string"},"path":{"type":"string"}},"required":["worker","path"]}`)}
	if len(input) > 0 {
		read.Description = "Read a file on a worker. A file of type " + strings.Join(input, ", ") + " is returned as media, any other file as text"
	}
	return map[string][]provider.Tool{"default": {run, read, write, edit}, "patch": {run, read, patch}}[name]
}

func schema(s string) json.RawMessage { return json.RawMessage(s) }

var (
	run   = provider.Tool{Name: "run", Description: "Execute code on a worker in the specified interpreter", Schema: schema(fmt.Sprintf(`{"type":"object","properties":{"worker":{"type":"string"},"code":{"type":"string"},"interpreter":{"type":"string"},"timeout":{"type":"integer","description":"seconds, default %d"},"background":{"type":"boolean","description":"run as a job; its exit arrives later as a message"}},"required":["worker","code"]}`, int(runTimeout.Seconds())))}
	write = provider.Tool{Name: "write", Description: "Write a file on a worker", Schema: schema(`{"type":"object","properties":{"worker":{"type":"string"},"path":{"type":"string"},"content":{"type":"string"}},"required":["worker","path","content"]}`)}
	edit  = provider.Tool{Name: "edit", Description: "Edit a file with replacement on a worker", Schema: schema(`{"type":"object","properties":{"worker":{"type":"string"},"path":{"type":"string"},"old":{"type":"string"},"new":{"type":"string"}},"required":["worker","path","old","new"]}`)}
	patch = provider.Tool{Name: "patch", Description: "Apply a patch in the apply_patch format on a worker", Schema: schema(`{"type":"object","properties":{"worker":{"type":"string"},"input":{"type":"string"}},"required":["worker","input"]}`)}
)

type args struct {
	Worker, Code, Interpreter, Path, Content, Old, New, Input string
	Timeout                                                   int
	Background                                                bool
}

// maxMedia bounds a file read as media, as a sanity cap on the state file.
// Each envelope fits images to its vendor's limits when it builds a request.
const maxMedia = 5 << 20

// execute runs one tool on a worker. A failure is a result the model reads.
// A run's result also reports the lines the worker's side already dropped from
// its output; the file holding the whole is in the header. A read of a file
// whose sniffed type is in input is media; every other file is text.
func execute(ctx context.Context, w Worker, session, tool string, a args, input []string) (statefile.Record, int) {
	r := statefile.Record{Header: statefile.Header{Type: "text/plain"}}
	ok := func(body string) (statefile.Record, int) { r.Body = []byte(body); return r, 0 }
	fail := func(err error) (statefile.Record, int) { return ok("error: " + err.Error()) }
	switch tool {
	case "run":
		if a.Timeout < 0 || a.Timeout > int(maxTimeout.Seconds()) {
			return fail(fmt.Errorf("timeout is %d, it must be 1 to %d seconds", a.Timeout, int(maxTimeout.Seconds())))
		}
		o, err := w.Run(ctx, session, a.Interpreter, a.Code, a.Timeout)
		if err != nil {
			return fail(err)
		}
		r.Exit, r.FullOutput = &o.Exit, o.Full
		r.Body = o.Body
		return r, o.Cut
	case "read":
		b, err := w.Read(ctx, a.Path)
		if err != nil {
			return fail(err)
		}
		if t := http.DetectContentType(b); slices.Contains(input, t) {
			if len(b) > maxMedia {
				return fail(fmt.Errorf("%s is %d bytes of %s, over the %d byte media limit", a.Path, len(b), t, maxMedia))
			}
			r.Type, r.Body = t, b
			return r, 0
		}
		return ok(string(b))
	case "write":
		if err := w.Write(ctx, a.Path, []byte(a.Content)); err != nil {
			return fail(err)
		}
		return ok("ok")
	case "edit":
		b, err := w.Read(ctx, a.Path)
		if err != nil {
			return fail(err)
		}
		if n := bytes.Count(b, []byte(a.Old)); n != 1 {
			return fail(fmt.Errorf("old matches %d times, need exactly 1", n))
		}
		if err := w.Write(ctx, a.Path, bytes.Replace(b, []byte(a.Old), []byte(a.New), 1)); err != nil {
			return fail(err)
		}
		return ok("ok")
	case "patch":
		if err := applyPatch(ctx, w, a.Input); err != nil {
			return fail(err)
		}
		return ok("ok")
	}
	return fail(fmt.Errorf("unknown tool %s", tool))
}

// clip keeps the head, or the tail, of b within the limits and reports the
// lines cut. A single line over the byte limit is cut mid-line.
func clip(b []byte, tail bool) ([]byte, int) {
	lines := bytes.Split(bytes.TrimSuffix(b, []byte("\n")), []byte("\n"))
	if len(lines) <= worker.MaxLines && len(b) <= worker.MaxBytes {
		return b, 0
	}
	if tail {
		slices.Reverse(lines)
	}
	n, size := 0, 0
	for n < len(lines) && n < worker.MaxLines && size+len(lines[n])+1 <= worker.MaxBytes {
		size += len(lines[n]) + 1
		n++
	}
	if n == 0 {
		if tail {
			return b[len(b)-worker.MaxBytes:], len(lines)
		}
		return b[:worker.MaxBytes], len(lines)
	}
	kept := lines[:n]
	if tail {
		slices.Reverse(kept)
	}
	return bytes.Join(kept, []byte("\n")), len(lines) - n
}

// finish cuts a result over the limits and names where the whole is: a read's
// own file, or the file the worker spilled a run to. Run keeps its tail,
// where the error is; the rest keep their head. A non-zero exit is prefixed
// last, so the cut cannot take it. Media is whole or not at all.
func finish(tool string, a args, r statefile.Record, dropped int) statefile.Record {
	if r.Type != "text/plain" {
		return r
	}
	kept, cut := clip(r.Body, tool == "run")
	if cut += dropped; cut > 0 {
		if tool == "read" {
			r.FullOutput = a.Path
		}
		r.Truncated = true
		note := fmt.Sprintf("[%d lines cut, whole output at %s]", cut, r.FullOutput)
		if tool == "run" {
			r.Body = append([]byte(note+"\n"), kept...)
		} else {
			r.Body = append(kept, []byte("\n"+note)...)
		}
	}
	if r.Exit != nil && *r.Exit != 0 {
		r.Body = append(fmt.Appendf(nil, "exit %d\n", *r.Exit), r.Body...)
	}
	return r
}
