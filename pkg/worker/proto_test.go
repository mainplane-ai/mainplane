package worker

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

// A header line of any real size decodes; one past maxHeader is refused.
func TestDecodeHeaderLimit(t *testing.T) {
	var b bytes.Buffer
	big := Frame{Header: Header{Kind: Status, Drives: []Drive{{Name: "d", Error: strings.Repeat("x", 100<<10)}}}, Body: []byte("b")}
	if err := Encode(&b, big); err != nil {
		t.Fatal(err)
	}
	f, err := Decode(bufio.NewReader(&b))
	if err != nil || len(f.Drives) != 1 || len(f.Drives[0].Error) != 100<<10 || string(f.Body) != "b" {
		t.Fatalf("big header: %v", err)
	}
	r := bufio.NewReader(strings.NewReader(`{"kind":"hello","os":"` + strings.Repeat("x", maxHeader) + "\"}\n\n"))
	if _, err := Decode(r); err == nil || !strings.Contains(err.Error(), "over") {
		t.Fatalf("header past maxHeader: %v", err)
	}
}
