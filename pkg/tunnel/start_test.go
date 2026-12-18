//go:build linux || windows

package tunnel

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// TestStartDiesWithHarness kills a stand-in harness that started a child
// with start. The child holds the stand-in's stdout, so the pipe ends only
// when the child is gone too.
func TestStartDiesWithHarness(t *testing.T) {
	self := func(role string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestStartDiesWithHarness$")
		cmd.Env = append(os.Environ(), "TUNNEL_TEST="+role)
		return cmd
	}
	switch os.Getenv("TUNNEL_TEST") {
	case "harness":
		runtime.LockOSThread()
		child := self("child")
		child.Stdout = os.Stdout
		if err := start(child); err != nil {
			t.Fatal(err)
		}
		_, _ = os.Stdout.WriteString("started\n")
		time.Sleep(time.Minute)
		return
	case "child":
		time.Sleep(time.Minute)
		return
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	h := self("harness")
	h.Stdout = w
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	b := bufio.NewReader(r)
	if line, err := b.ReadString('\n'); line != "started\n" {
		t.Fatalf("harness said %q: %v", line, err)
	}
	_ = h.Process.Kill()
	_ = h.Wait()
	gone := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, b); close(gone) }()
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the child outlived the harness")
	}
}
