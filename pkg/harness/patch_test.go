package harness

import (
	"context"
	"io/fs"
	"testing"
)

type fileWorker struct {
	Worker
	files map[string]string
}

func (f fileWorker) Read(_ context.Context, path string) ([]byte, error) {
	s, ok := f.files[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(s), nil
}

func (f fileWorker) Write(_ context.Context, path string, data []byte) error {
	f.files[path] = string(data)
	return nil
}

// Sections for one path apply in order, each on the result of the one before, as codex does.
func TestApplyPatchSamePath(t *testing.T) {
	w := fileWorker{files: map[string]string{"a.txt": "one\ntwo\nthree\n"}}
	patch := "*** Begin Patch\n*** Update File: a.txt\n-one\n+ONE\n*** Update File: a.txt\n-three\n+THREE\n" +
		"*** Add File: b.txt\n+x\n*** Update File: b.txt\n-x\n+y\n*** End Patch"
	if err := applyPatch(context.Background(), w, patch); err != nil {
		t.Fatal(err)
	}
	if got := w.files["a.txt"]; got != "ONE\ntwo\nTHREE\n" {
		t.Fatalf("a.txt = %q", got)
	}
	if got := w.files["b.txt"]; got != "y\n" {
		t.Fatalf("b.txt = %q", got)
	}
}
