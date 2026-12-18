package harness

import (
	"slices"
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

func TestDedupe(t *testing.T) {
	workers := []statefile.Worker{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}, {Name: "e"}, {Name: "f"}}
	out := []part{
		{read: "x\ny\n"},
		{read: "x\r\ny\n"},
		{read: "z\n"},
		{read: "error: no such file\n"},
		{read: "error: no such file\n"},
		{},
	}
	dedupe(out, workers)
	var got []string
	for _, s := range out {
		got = append(got, s.read)
	}
	want := []string{"x\ny\n", "same as worker a\n", "z\n", "error: no such file\n", "error: no such file\n", ""}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
