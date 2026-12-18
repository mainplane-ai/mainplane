package worker

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A command that reads stdin gets none of the code: the run ends, and the
// code after it runs.
func TestRunStdin(t *testing.T) {
	names, code := []string{"bash"}, "cat; echo ok\ncat <<'EOF'\nit's\nEOF"
	if runtime.GOOS == "windows" {
		names, code = []string{"pwsh", "powershell"}, "findstr x; 'ok'; \"it's\""
	}
	for _, name := range names {
		e, err := start(interps[name], nil, "s1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		var out strings.Builder
		exit, alive, err := e.run(ctx, code, "mp-done-1", func(b []byte) error { out.Write(b); return nil })
		cancel()
		e.kill()
		if got := strings.ReplaceAll(out.String(), "\r", ""); err != nil || !alive || exit != 0 || got != "ok\nit's\n" {
			t.Fatalf("%s: exit %d, alive %v, err %v, output %q", name, exit, alive, err, got)
		}
	}
}
