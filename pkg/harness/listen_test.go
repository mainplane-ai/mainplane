package harness

import (
	"bufio"
	"context"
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
	// dial connects a worker that takes every frame and answers none, and
	// closes ran when it gets a run.
	dial := func(ran chan struct{}) *Remote {
		near, far := net.Pipe()
		t.Cleanup(func() { _ = far.Close() })
		go func() {
			_ = worker.Encode(far, worker.Frame{Header: worker.Header{Kind: worker.Hello, OS: "linux", Version: version.V}})
			br := bufio.NewReader(far)
			for {
				f, err := worker.Decode(br)
				if err != nil {
					return
				}
				if f.Kind == worker.Run && ran != nil {
					close(ran)
					ran = nil
				}
			}
		}()
		r, err := Connect(near, func() (string, error) { return "w", nil })
		if err != nil {
			t.Fatal(err)
		}
		p.Add(r)
		return r
	}
	ran, ended := make(chan struct{}), make(chan error, 1)
	old := dial(ran)
	go func() {
		_, err := old.Run(context.Background(), "s", "bash", "sleep 1", 30)
		ended <- err
	}()
	<-ran
	dial(nil)
	select {
	case err := <-ended:
		if err == nil || err.Error() != "worker connection lost" {
			t.Fatalf("err %v, want worker connection lost", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call on the replaced connection still waits")
	}
}
