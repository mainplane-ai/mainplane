package worker

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"runtime"
	"testing"
)

// A job's result counts the lines its tail dropped: with the tail, every
// line of the output is accounted for once.
func TestJobTailCut(t *testing.T) {
	name, code := "bash", "for i in $(seq 1 12000); do echo line-$i; done"
	if runtime.GOOS == "windows" {
		name, code = "powershell", "1..12000 | % { \"line-$_\" }"
	}
	near, far := net.Pipe()
	defer func() { _ = near.Close() }()
	go func() {
		br := bufio.NewReader(far)
		for {
			if _, err := Decode(br); err != nil {
				return
			}
		}
	}()
	s := &server{Local: Local{Scratch: t.TempDir()}, conn: near}
	f, err := s.job(Frame{Header: Header{ID: "j1", Job: "j1", Session: "s1"}, Body: []byte(code)}, interps[name])
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(bytes.ReplaceAll(f.Body, []byte("\r"), nil)), []byte("\n"))
	if f.Cut == 0 || f.Cut+len(lines) != 12000 || string(lines[0]) != fmt.Sprintf("line-%d", f.Cut+1) || string(lines[len(lines)-1]) != "line-12000" {
		t.Fatalf("cut %d, %d lines kept, first %q", f.Cut, len(lines), lines[0])
	}
}
