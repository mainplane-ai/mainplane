package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"regexp"
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// An image of 4 MB, under the Messages API's limit but over the 5 MiB of
// base64 claude -p takes, goes re-encoded under it.
func TestClaudeCodeImageUnder5MiB(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1500, 900))
	r := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(r.Uint32())
	}
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if b.Len() <= 5<<20*3/4 || b.Len() > anthLimits.Bytes {
		t.Fatalf("test image is %d bytes", b.Len())
	}
	rec := statefile.Record{Header: statefile.Header{Kind: statefile.Message, ID: "m1", Type: "image/png"}, Body: b.Bytes()}
	body, _, err := claudeCode{}.Compile(Request{Model: "m", Context: []statefile.Record{rec}})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`"data":"([^"]*)"`).FindSubmatch(body)
	if m == nil || len(m[1]) > 5<<20 {
		t.Fatalf("image not sent under 5 MiB of base64: %v", m == nil)
	}
}

// A call by any form of a tool's name is ours: claude has no tools of its own.
func TestClaudeCodeToolNames(t *testing.T) {
	for _, n := range []string{"mcp__mainplane__run", "mainplane__run", "run"} {
		rec, ok, err := claudeBlock(json.RawMessage(fmt.Sprintf(`{"type":"tool_use","id":"t1","name":%q,"input":{}}`, n)))
		var c Call
		if err == nil {
			err = json.Unmarshal(rec.Body, &c)
		}
		if err != nil || !ok || rec.Kind != statefile.Call || c.Name != "run" {
			t.Fatalf("%s: ok %v, err %v, call %+v", n, ok, err, c)
		}
	}
}
