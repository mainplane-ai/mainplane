package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// TestClaudeEnds reads the files claude writes: a login, one Anthropic refused
// before its date, one with no date, and none, as with the macOS Keychain.
func TestClaudeEnds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".credentials.json")
	wrote := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	if got := claudeEnds(dir); !got.IsZero() {
		t.Errorf("no file: %s", got)
	}
	for file, want := range map[string]time.Time{
		`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r","refreshTokenExpiresAt":1800736230883}}`: time.UnixMilli(1800736230883),
		`{"claudeAiOauth":{"accessToken":"","refreshToken":"","refreshTokenExpiresAt":1800736348814}}`:   wrote,
		`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`:                                       {},
		`{}`: {},
		``:   {},
	} {
		if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, wrote, wrote); err != nil {
			t.Fatal(err)
		}
		if got := claudeEnds(dir); !got.Equal(want) {
			t.Errorf("%s: %s, want %s", file, got, want)
		}
	}
}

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

const fakeClaude = `#!/bin/sh
cat >/dev/null
case "$*" in *--resume*)
	echo '%s' >&2
	echo '{"type":"result","subtype":"error_during_execution","is_error":true}'
	exit 1
esac
case "$*" in *--include-partial-messages*)
	echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"p"}}}'
esac
echo '{"type":"assistant","uuid":"u2","message":{"content":[{"type":"text","text":"d"}]}}'
echo '{"type":"result","subtype":"success","session_id":"s2","stop_reason":"end_turn","usage":{}}'
`

// A turn claude does not find in its transcript is replayed whole in the same
// step and not kept; after any other error it is kept for the next try. claude
// streams pieces only to a caller with Delta.
func TestClaudeCodeResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	text := func(role, s string) ccFrame {
		return ccFrame{Type: role, Message: anthMsg{Role: role, Content: []any{anthBlock{Type: "text", Text: s}}}}
	}
	req := ccReq{Model: "m", Tools: []mcpTool{}, Frames: []ccFrame{text("user", "a"), text("assistant", "b"), text("user", "c")}}
	body, err := marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	key, err := turnKey(req, req.Frames[:2])
	if err != nil {
		t.Fatal(err)
	}
	var pieces string
	delta := func(s string) { pieces += s }
	for _, c := range []struct {
		stderr  string
		replays bool
		live    Live
		pieces  string
	}{{noTurn + "u1", true, Live{}, ""}, {noTurn + "u1", true, Live{Delta: delta}, "p"}, {"overloaded", false, Live{Delta: delta}, ""}} {
		stderr, replays := c.stderr, c.replays
		pieces = ""
		dir := t.TempDir()
		turn, old := filepath.Join(dir, "turns", key), filepath.Join(dir, "projects", "p", "s1.jsonl")
		for p, b := range map[string]string{
			filepath.Join(dir, "programs", "claude-"+claudeVersion, "claude"): fmt.Sprintf(fakeClaude, stderr),
			turn: `{"session":"s1","uuid":"u1"}`,
			old:  "",
		} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(b), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		var got strings.Builder
		_, err := runClaude(context.Background(), dir, filepath.Join(dir, "programs"), body, &Cache{}, func(r statefile.Record) { got.Write(r.Body) }, c.live)
		_, noTurnFile := os.Stat(turn)
		_, noTranscript := os.Stat(old)
		if (err == nil) != replays || (got.String() == "d") != replays || (noTurnFile != nil) != replays || (noTranscript != nil) != replays || pieces != c.pieces {
			t.Fatalf("%s: err %v, got %q, pieces %q, turn %v, transcript %v", stderr, err, got.String(), pieces, noTurnFile, noTranscript)
		}
	}
}
