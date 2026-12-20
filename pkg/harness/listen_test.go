package harness

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/version"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// A worker that dies with no FIN and dials again ends the calls on its old
// connection, which would otherwise wait for a reply that never comes.
func TestAddEndsReplacedCalls(t *testing.T) {
	p := NewPool(func(string) worker.Desired { return worker.Desired{} }, func(string) string { return "" })
	dial := func() *Remote {
		near, far := net.Pipe()
		t.Cleanup(func() { _ = far.Close() })
		go func() {
			_ = worker.Encode(far, worker.Frame{Header: worker.Header{Kind: worker.Hello, OS: "linux", Version: version.V}})
			_, _ = io.Copy(io.Discard, far) // takes every frame and answers none
		}()
		r, err := Connect(near, func() (string, error) { return "w", nil })
		if err != nil {
			t.Fatal(err)
		}
		p.Add(r)
		return r
	}
	old := dial()
	ended := make(chan error, 1)
	go func() {
		_, err := old.Run(context.Background(), "s", "bash", "sleep 1", 30)
		ended <- err
	}()
	time.Sleep(50 * time.Millisecond)
	dial()
	select {
	case err := <-ended:
		if err == nil || err.Error() != "worker connection lost" {
			t.Fatalf("err %v, want worker connection lost", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call on the replaced connection still waits")
	}
}
