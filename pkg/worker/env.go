package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// An output chunk is one frame; 32 KiB keeps frame count low without holding
// much of a fast producer back.
const chunk = 32 << 10

// An interpreter is a program that reads code on stdin. wrap, if set, turns
// the code into what is sent. done is the line the worker appends after the
// code: it prints the mark and the exit code of what ran before, so the
// worker knows where the output ends. pwsh's $? is a bool, so its exit is 0
// or 1; the text of the failure is in the output. bash is a login shell: the
// worker is a service with the service manager's bare PATH, and the
// operator's profile is where their tools are. The code's commands get an
// empty stdin, not the rest of the code: a command that reads stdin, such as
// ssh without -n, would read the code and the done line and wait to the
// timeout. js is in js.go; its child processes get a pipe of their own.
type interp struct {
	argv []string
	wrap func(string) string
	done string
}

var interps = map[string]interp{
	"bash":       {[]string{"bash", "-l"}, bashWrap, `echo "%s $?"`},
	"pwsh":       {[]string{"pwsh", "-NoProfile", "-NonInteractive", "-Command", "-"}, pwshWrap, `"%s $(if($? -and $mainplaneOk){0}else{1})"`},
	"powershell": {[]string{"powershell", "-NoProfile", "-NonInteractive", "-Command", "-"}, pwshWrap, `"%s $(if($? -and $mainplaneOk){0}else{1})"`},
}

// bashWrap evals the code as one quoted word with stdin from /dev/null. eval
// runs it command by command in the shell, as if it came on stdin, and a
// syntax error fails the run with 2 rather than end the shell.
func bashWrap(code string) string {
	return "eval '" + strings.ReplaceAll(code, "'", `'\''`) + "' </dev/null"
}

// pwshWrap sends the code as one line of base64 that pwsh decodes as UTF-8
// and dot-sources as one script block. `-Command -` reads stdin in the OEM
// code page, which garbles non-ASCII, and parses it line by line, which drops
// blank lines in here-strings and waits forever on an unclosed block. A
// script block keeps variables in the session's scope, and a parse error
// fails the run. $? after the block is false only if it threw, so the
// block's last line keeps its own $?. Output is set to UTF-8, which native
// programs also follow. On Windows, once per process, the standard input that
// native programs inherit is set to NUL; pwsh keeps reading the code from its
// own handle. Elsewhere it stays the code pipe.
func pwshWrap(code string) string {
	nul := ""
	if runtime.GOOS == "windows" {
		nul = pwshNul
	}
	return "[Console]::OutputEncoding = $OutputEncoding = [Text.UTF8Encoding]::new(); $mainplaneOk = $true; " + nul + ". ([ScriptBlock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString([]byte(code+"\n$mainplaneOk = $?")) + "'))))"
}

const pwshNul = `if (!('Mainplane.Nul' -as [type])) { Add-Type -Name Nul -Namespace Mainplane -MemberDefinition '[DllImport("kernel32.dll")] static extern bool SetStdHandle(int n, IntPtr h); [DllImport("kernel32.dll", CharSet = CharSet.Unicode)] static extern IntPtr CreateFileW(string f, uint a, uint s, IntPtr sa, uint c, uint fl, IntPtr t); [DllImport("kernel32.dll")] static extern bool SetHandleInformation(IntPtr h, uint m, uint f); public static void In() { var h = CreateFileW("NUL", 0x80000000, 3, IntPtr.Zero, 3, 0, IntPtr.Zero); SetHandleInformation(h, 1, 1); SetStdHandle(-10, h); }'; [Mainplane.Nul]::In() }; `

// env is one running interpreter. Variables, cwd, and background jobs persist
// between runs. It lives until its process ends or the harness sends kill.
type env struct {
	it   interp
	cmd  *exec.Cmd
	in   io.WriteCloser
	pipe io.Closer // our end of the output pipe
	out  *bufio.Reader
	mu   sync.Mutex // one run at a time
	reap sync.Once
}

// Beside the session's id it holds the key and URL that reach the apps of
// the session's agent on the harness.
func start(it interp, op *user.User, session, key, url string) (*env, error) {
	cmd := exec.Command(it.argv[0], it.argv[1:]...)
	if err := prepare(cmd, op); err != nil {
		return nil, err
	}
	// A drive's files are its owner's whoever wrote them, and git refuses a
	// repository another user owns; this trusts every one without touching
	// the operator's gitconfig.
	cmd.Env = append(cmd.Env, "MAINPLANE_SESSION="+session, "MAINPLANE_KEY="+key, "MAINPLANE_URL="+url, "NO_COLOR=1", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &env{it: it, cmd: cmd, in: in, pipe: out, out: bufio.NewReader(out)}, nil
}

// kill ends the interpreter and everything it started, then closes our end of
// the pipe so a run blocked reading returns even if some child kept the write
// end open. The tree kill is best effort; the interpreter's own death is not.
func (e *env) kill() {
	killTree(e.cmd.Process)
	_ = e.cmd.Process.Kill()
	_ = e.pipe.Close()
	go e.wait()
}

// wait reaps the process. kill and run both call it, and only the first waits.
func (e *env) wait() { e.reap.Do(func() { _ = e.cmd.Wait() }) }

// run feeds code and the done line, emits output until the mark, and returns
// the exit code. If the process ends first, alive is false and exit is the
// process's. If ctx ends first, the process is killed and ctx's error returned.
func (e *env) run(ctx context.Context, code, mark string, emit func([]byte) error) (exit int, alive bool, err error) {
	stop := context.AfterFunc(ctx, e.kill)
	defer stop()
	if e.it.wrap != nil {
		code = e.it.wrap(code)
	}
	if _, err := fmt.Fprintf(e.in, "%s\n%s\n", code, fmt.Sprintf(e.it.done, mark)); err != nil {
		e.wait()
		return e.cmd.ProcessState.ExitCode(), false, nil
	}
	var buf, line []byte
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		err := emit(buf)
		buf = nil
		return err
	}
	sentinel := []byte(mark + " ")
	for {
		piece, rerr := e.out.ReadSlice('\n')
		line = append(line, piece...)
		if errors.Is(rerr, bufio.ErrBufferFull) {
			// A line longer than the reader's buffer goes on as it comes, all
			// but its end, where the sentinel and an exit code may be.
			n := max(len(line)-len(sentinel)-20, 0)
			buf = append(buf, line[:n]...)
			line = append(line[:0], line[n:]...)
			rerr = nil
		} else {
			// the sentinel may share a line with output that had no newline
			if i := bytes.Index(line, sentinel); i >= 0 {
				if n, err := strconv.Atoi(strings.TrimSpace(string(line[i+len(sentinel):]))); err == nil {
					buf = append(buf, line[:i]...)
					return n, true, flush()
				}
			}
			buf = append(buf, line...)
			line = line[:0]
		}
		if len(buf) >= chunk || rerr != nil {
			if err := flush(); err != nil {
				return 0, true, err
			}
		}
		if rerr != nil {
			e.wait()
			if ctx.Err() != nil {
				return 0, false, ctx.Err()
			}
			return e.cmd.ProcessState.ExitCode(), false, nil
		}
	}
}
