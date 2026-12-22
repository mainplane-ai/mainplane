package provider

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// sse is a stream of data events.
func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: " + e + "\n\n")
	}
	return b.String()
}

// frame is one AWS event-stream event with a string :event-type header.
func frame(typ, payload string) []byte {
	var h bytes.Buffer
	for _, kv := range [][2]string{{":message-type", "event"}, {":event-type", typ}} {
		h.WriteByte(byte(len(kv[0])))
		h.WriteString(kv[0])
		h.WriteByte(7)
		_ = binary.Write(&h, binary.BigEndian, uint16(len(kv[1])))
		h.WriteString(kv[1])
	}
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(16+h.Len()+len(payload)))
	_ = binary.Write(&b, binary.BigEndian, uint32(h.Len()))
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()))
	b.Write(h.Bytes())
	b.WriteString(payload)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()))
	return b.Bytes()
}

func claudeLines(events ...string) string { return strings.Join(events, "\n") + "\n" }

const helPiece = `{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hel"}},"session_id":"s","uuid":"e6"}`

// Claude Code starts a reply that broke off over, as a new stream or as one
// whole message. After a piece is out that fails the step; before one, and
// for a caller without Delta, it does not.
func TestDeltaClaudeAgain(t *testing.T) {
	start := func(id string) string {
		return `{"type":"stream_event","event":{"type":"message_start","message":{"id":"` + id + `"}}}`
	}
	whole := `{"type":"assistant","message":{"id":"msg_2","content":[{"type":"text","text":"Hello"}]},"uuid":"u"}`
	result := `{"type":"result","subtype":"success","stop_reason":"end_turn","usage":{}}`
	for name, c := range map[string]struct {
		body   string
		silent bool
		want   error
		text   string
	}{
		"stream":         {body: claudeLines(start("msg_1"), helPiece, start("msg_2"), helPiece, whole, result), want: errAgain},
		"whole":          {body: claudeLines(start("msg_1"), helPiece, whole, result), want: errAgain},
		"before a piece": {body: claudeLines(start("msg_1"), start("msg_2"), helPiece, whole, result), text: "Hello"},
		"no delta":       {body: claudeLines(start("msg_1"), helPiece, whole, result), silent: true, text: "Hello"},
	} {
		live := Live{Delta: func(string) {}}
		if c.silent {
			live.Delta = nil
		}
		var text string
		_, err := claudeCode{}.Stream(strings.NewReader(c.body), &Cache{}, func(r statefile.Record) { text += string(r.Body) }, live)
		if !errors.Is(err, c.want) || text != c.text {
			t.Errorf("%s: err %v, text %q", name, err, text)
		}
	}
}

// Every stream parser passes reply text to delta piece by piece, and no
// thinking or call arguments; the text record is the pieces joined. Only the
// Responses stream calls Created, at response.created.
func TestDelta(t *testing.T) {
	bed := bytes.Join([][]byte{
		frame("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"hmm"}}}`),
		frame("contentBlockStop", `{"contentBlockIndex":0}`),
		frame("contentBlockDelta", `{"contentBlockIndex":1,"delta":{"text":"Hel"}}`),
		frame("contentBlockDelta", `{"contentBlockIndex":1,"delta":{"text":"lo"}}`),
		frame("contentBlockStop", `{"contentBlockIndex":1}`),
		frame("contentBlockStart", `{"contentBlockIndex":2,"start":{"toolUse":{"toolUseId":"c1","name":"run"}}}`),
		frame("contentBlockDelta", `{"contentBlockIndex":2,"delta":{"toolUse":{"input":"{\"x\":1}"}}}`),
		frame("contentBlockStop", `{"contentBlockIndex":2}`),
		frame("messageStop", `{"stopReason":"tool_use"}`),
		frame("metadata", `{"usage":{"inputTokens":1,"outputTokens":1}}`),
	}, nil)
	for name, c := range map[string]struct {
		e    Envelope
		body string
	}{
		"openai": {openai{}, sse(
			`{"type":"response.created","response":{"id":"r"}}`,
			`{"type":"response.reasoning_summary_text.delta","delta":"hmm"}`,
			`{"type":"response.output_text.delta","delta":"Hel"}`,
			`{"type":"response.output_text.delta","delta":"lo"}`,
			`{"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"Hello"}]}}`,
			`{"type":"response.function_call_arguments.delta","delta":"{\"x\""}`,
			`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"run","arguments":"{\"x\":1}"}}`,
		) + completed},
		"anthropic": {anthropic{}, sse(
			`{"type":"message_start","message":{"usage":{"input_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hel"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"c1","name":"run"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"x\":1}"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":1}}`,
			`{"type":"message_stop"}`,
		)},
		"bedrock": {bedrock{}, string(bed)},
		"gemini": {gemini{}, sse(
			`{"candidates":[{"content":{"parts":[{"text":"hmm","thought":true}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"Hel"}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"lo"},{"functionCall":{"id":"c1","name":"run","args":{"x":1}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1}}`,
		)},
		"openai-chat": {openaiChat{}, sse(
			`{"choices":[{"delta":{"reasoning_content":"hmm"}}]}`,
			`{"choices":[{"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo","tool_calls":[{"index":0,"id":"c1","function":{"name":"run","arguments":"{\"x\":1}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
			`[DONE]`,
		)},
		// Recorded from Claude Code 2.1.307 with --include-partial-messages, cut short.
		"claude-code": {claudeCode{}, claudeLines(
			`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_1","role":"assistant","content":[],"usage":{"input_tokens":1}}},"session_id":"s","uuid":"e1"}`,
			`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}},"session_id":"s","uuid":"e2"}`,
			`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm","estimated_tokens":50}},"session_id":"s","uuid":"e3"}`,
			`{"type":"assistant","message":{"id":"msg_1","model":"m","content":[{"type":"thinking","thinking":"hmm","signature":"x"}]},"session_id":"s","uuid":"u1"}`,
			`{"type":"stream_event","event":{"type":"content_block_stop","index":0},"session_id":"s","uuid":"e4"}`,
			`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}},"session_id":"s","uuid":"e5"}`,
			helPiece,
			`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}},"session_id":"s","uuid":"e7"}`,
			`{"type":"assistant","message":{"id":"msg_1","model":"m","content":[{"type":"text","text":"Hello"}]},"session_id":"s","uuid":"u2"}`,
			`{"type":"stream_event","event":{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"x\":1}"}},"session_id":"s","uuid":"e8"}`,
			`{"type":"assistant","message":{"id":"msg_1","model":"m","content":[{"type":"tool_use","id":"c1","name":"mcp__mainplane__run","input":{"x":1}}]},"session_id":"s","uuid":"u3"}`,
			`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":1}},"session_id":"s","uuid":"e9"}`,
			`{"type":"result","subtype":"success","is_error":false,"stop_reason":"tool_use","session_id":"s","usage":{"input_tokens":1,"output_tokens":1}}`,
		)},
	} {
		var got []string
		var text string
		var emitted bool
		created := 0
		_, err := c.e.Stream(strings.NewReader(c.body), &Cache{}, func(r statefile.Record) {
			if r.Kind == statefile.Text {
				text += string(r.Body)
			}
		}, Live{Delta: func(s string) { got = append(got, s) }, Created: func() { created++ }}.pieces(&emitted))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Join(got, "|") != "Hel|lo" || text != "Hello" || !emitted {
			t.Errorf("%s: pieces %q, text %q", name, got, text)
		}
		if want := map[bool]int{true: 1}[name == "openai"]; created != want {
			t.Errorf("%s: created %d times, want %d", name, created, want)
		}
	}
}

// A step with Delta and Created set streams the pieces; one that fails after a piece
// is not retried, since the caller has shown that text.
func TestDeltaStep(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(sse(`{"type":"response.created","response":{"id":"r"}}`, `{"type":"response.output_text.delta","delta":"Hi"}`)))
	}))
	defer srv.Close()
	p := OpenAI(srv.URL, "k")
	p.Socket = false
	var got []string
	created := 0
	_, err := p.Step(context.Background(), &Conn{}, Request{Model: "m", Context: []statefile.Record{{Header: statefile.Header{Kind: statefile.Message, Type: "text/plain"}, Body: []byte("hi")}}, Delta: func(s string) { got = append(got, s) }, Created: func() { created++ }}, func(statefile.Record) {})
	if err == nil || calls != 1 || strings.Join(got, "") != "Hi" || created != 1 {
		t.Fatalf("err %v, calls %d, pieces %q, created %d", err, calls, got, created)
	}
}
