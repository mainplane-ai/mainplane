package provider

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// chatLimits are the tightest of the vendors seen behind Chat Completions:
// Claude's sizes as anthLimits, which are under the OpenAI patch limit and
// past what Gemini uses, Bedrock's documented 3.75 MB, Anthropic's 100 images,
// and OpenRouter's 30 MB of base64 images a request.
var chatLimits = Limits{Side: 2576, Pixels: 3_700_000, Bytes: 3_750_000, Count: 100, Request: 15_000_000}

// OpenAIChat is the Chat Completions envelope for OpenAI-compatible endpoints.
// Thinking is reasoning_content, the field DeepSeek, Kimi, GLM and MiMo stream
// and want back in a tool loop. OpenRouter and OpenCode Go stream it as
// reasoning instead and read either field back, so it replays as
// reasoning_content everywhere; a server without it sends none. Mistral's own
// API streams thinking as a thinking chunk in content, refuses
// reasoning_content (422), and asks for the chunk back, so there it replays as
// one. OpenRouter
// also streams reasoning_details, which hold the upstream's signed or
// encrypted reasoning (Claude, GPT, Gemini). Where a step has them they are
// its thinking record, a JSON array, replayed as reasoning_details.
func OpenAIChat(url, key string) Provider {
	return Provider{
		URL:      base(url, openaiURL) + "/chat/completions",
		Key:      key,
		Envelope: openaiChat{moonshot: base(url, "") == moonshotURL, mistral: base(url, "") == mistralURL, keyed: slices.Contains(KeyedURLs, base(url, openaiURL))},
		Headers:  bearer,
	}
}

// openaiChat is the Chat Completions envelope. moonshot is Moonshot's own
// API, the one endpoint known to take Kimi K3's prompt_cache_options: other
// vendors that serve kimi-k3 are untested with it. mistral is Mistral's own
// API, whose messages hold thinking as a chunk of content. keyed sends
// prompt_cache_key.
type openaiChat struct{ moonshot, mistral, keyed bool }

const (
	moonshotURL = "https://api.moonshot.ai/v1"
	mistralURL  = "https://api.mistral.ai/v1"
)

// KeyedURLs are OpenAI's own API and the catalog's openai-chat providers, the
// endpoints known to take prompt_cache_key. A gateway may refuse the field:
// LiteLLM by default answers 400 to it for Claude and Gemini. The catalog's
// build fails on an openai-chat provider that is not here.
var KeyedURLs = []string{
	openaiURL, moonshotURL, mistralURL,
	"https://api.deepseek.com",
	"https://api.z.ai/api/paas/v4",
	"https://api.xiaomimimo.com/v1",
	"https://openrouter.ai/api/v1",
	"https://opencode.ai/inference/go/openai/v1",
}

func (openaiChat) Name() string { return "openai-chat" }

func (openaiChat) Accepts(typ string) bool { return slices.Contains(images, typ) }

func (openaiChat) Owns(field string) bool {
	return slices.Contains([]string{"model", "stream", "stream_options", "prompt_cache_key", "prompt_cache_options", "prompt_cache_retention", "cache_control", "messages", "tools"}, field)
}

// Most vendors behind Chat Completions cache by themselves, and the model id
// says which take more, measured:
//   - Claude (through OpenRouter) caches only what cache_control marks, as
//     the anthropic envelope marks it, for anthCacheTTL from the request start.
//   - Qwen caches what cache_control marks for 5 minutes, at 1.25x a write
//     and 0.1x a read, against 0.2x for an implicit read that may miss.
//   - Kimi K3 on Moonshot's own API takes prompt_cache_options: 1 hour at 2x
//     a write instead of 5 minutes at 1x, which replayed over a month of real
//     sessions cost 4% less.
//
// Both clocks run from the response end, and a read restarts them.
//
// Gemini through OpenRouter is left implicit: with marks, a growing session
// read nothing on most steps.
//
// Mistral caches by itself and evicts by load, so its TTL is the measured
// edge of likely reads, from the response end, per model. 16 rounds over
// 2026-11-05/06, one fresh 7-10k prefix per wait, prompt_cache_key set:
//   - mistral-small-2603: 14/16 read at 60 s, 3/16 at 180 s, none past 300 s.
//   - mistral-medium-2604: 15-16/16 to 300 s, 14/16 at 600 s, 12/16 at
//     1200 s; in US daytime reads stopped at 300-600 s, at night they lasted
//     past 1 h.
//   - mistral-large-4: 15/16 at 300 s, 5/16 at 600 s (night only), none
//     past 900 s.
//
// Without prompt_cache_key a medium prefix read nothing in daytime.
const (
	qwenCacheTTL = 300
	kimiCacheTTL = 3600 // kimiOptions' 1h
)

func mistralTTL(model string) int {
	switch {
	case strings.HasPrefix(model, "mistral-small"):
		return 60
	case strings.HasPrefix(model, "mistral-medium"):
		return 600
	}
	return 300
}

var (
	qwenMark    = &anthCache{Type: "ephemeral"}
	kimiOptions = &struct {
		Mode string `json:"mode"`
		TTL  string `json:"ttl"`
	}{"implicit", "1h"}
)

type chatReq struct {
	Model         string            `json:"model"`
	Stream        bool              `json:"stream"`
	StreamOptions chatStreamOptions `json:"stream_options"`
	CacheKey      string            `json:"prompt_cache_key,omitempty"`
	CacheOptions  any               `json:"prompt_cache_options,omitempty"`
	Messages      []chatMsg         `json:"messages"`
	Tools         []chatTool        `json:"tools,omitempty"`
}

type chatStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatTool struct {
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// chatMsg content is a string for system, assistant, and tool messages and
// []chatPart for user messages and for Mistral's assistant messages with
// thinking.
type chatMsg struct {
	Role       string            `json:"role"`
	Content    any               `json:"content,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`
	ToolCalls  []chatToolCall    `json:"tool_calls,omitempty"`
	Reasoning  string            `json:"reasoning_content,omitempty"`
	Details    []json.RawMessage `json:"reasoning_details,omitempty"`
}

type chatPart struct {
	Type         string        `json:"type"`
	Text         string        `json:"text,omitempty"`
	Thinking     []chatPart    `json:"thinking,omitempty"` // Mistral: the text parts of a thinking chunk
	ImageURL     *chatImageURL `json:"image_url,omitempty"`
	CacheControl *anthCache    `json:"cache_control,omitempty"`
}

type chatImageURL struct {
	URL string `json:"url"`
}

type chatToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function chatCallBody `json:"function"`
}

type chatCallBody struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (e openaiChat) Compile(req Request) ([]byte, Cache, error) {
	system, rest := Split(req.Context)
	rest = fit(e, rest, chatLimits)
	body := chatReq{Model: req.Model, Stream: true, StreamOptions: chatStreamOptions{IncludeUsage: true}, Messages: []chatMsg{}}
	if e.keyed {
		body.CacheKey = req.Key // routes to the prefix the server caches itself
	}
	var cache Cache
	var mark *anthCache
	switch {
	case claude(req.Model):
		mark, cache = ephemeral, Cache{TTL: anthCacheTTL, Anchor: "start"}
	case strings.Contains(req.Model, "qwen"):
		mark, cache = qwenMark, Cache{TTL: qwenCacheTTL, Anchor: "end"}
	case e.moonshot && strings.HasPrefix(req.Model, "kimi-k3"):
		body.CacheOptions = kimiOptions
		cache = Cache{TTL: kimiCacheTTL, Anchor: "end", Marks: []string{req.Context[len(req.Context)-1].ID}}
	case e.mistral:
		cache = Cache{TTL: mistralTTL(req.Model), Anchor: "end", Likely: true, Marks: []string{req.Context[len(req.Context)-1].ID}}
	}
	if len(system) > 0 {
		m := chatMsg{Role: "system", Content: systemText(system)}
		if mark != nil {
			m.Content = []chatPart{{Type: "text", Text: systemText(system), CacheControl: mark}}
			cache.Marks = append(cache.Marks, system[len(system)-1].ID)
		}
		body.Messages = append(body.Messages, m)
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, chatTool{Type: "function", Function: chatFunction{t.Name, t.Description, t.Schema}})
	}
	turns := Turns(rest)
	marked := userMarks(turns)
	for i, t := range turns {
		if !t.Assistant {
			msgs := chatUser(t.Records)
			if mark != nil && slices.Contains(marked, i) {
				chatMark(&msgs[len(msgs)-1], mark)
				cache.Marks = append(cache.Marks, chatLast(t.Records).ID)
			}
			body.Messages = append(body.Messages, msgs...)
			continue
		}
		m, err := e.assistant(t.Records)
		if err != nil {
			return nil, Cache{}, err
		}
		body.Messages = append(body.Messages, m)
	}
	b, err := encode(body, req.Params)
	return b, cache, err
}

// chatMark puts mark on the last part of m, whose string content becomes one
// text part: cache_control goes only on a part.
func chatMark(m *chatMsg, mark *anthCache) {
	if text, ok := m.Content.(string); ok {
		m.Content = []chatPart{{Type: "text", Text: text}}
	}
	parts := m.Content.([]chatPart)
	parts[len(parts)-1].CacheControl = mark
}

// chatLast is the record that ends chatUser's last message: the source of the
// user message's last part if it has parts, else the last result.
func chatLast(recs []statefile.Record) statefile.Record {
	var last statefile.Record
	for _, r := range slices.Backward(recs) {
		switch {
		case r.Kind == statefile.Message || r.Kind == statefile.System || r.Kind == statefile.Error,
			r.Kind == statefile.Result && slices.Contains(images, r.Type):
			return r
		case r.Kind == statefile.Result && last.ID == "":
			last = r
		}
	}
	return last
}

// chatUser emits one tool message per result, then one user message holding
// image results and every text record of the turn.
func chatUser(recs []statefile.Record) []chatMsg {
	var msgs []chatMsg
	var parts []chatPart
	for _, r := range recs {
		switch r.Kind {
		case statefile.Result:
			m := chatMsg{Role: "tool", ToolCallID: r.For, Content: noted(string(r.Body), r.Note)}
			if slices.Contains(images, r.Type) {
				m.Content = noted("(see attached image)", r.Note)
				parts = append(parts, chatPart{Type: "image_url", ImageURL: &chatImageURL{URL: imageURL(r)}})
			}
			msgs = append(msgs, m)
		case statefile.Message, statefile.System, statefile.Error:
			if slices.Contains(images, r.Type) {
				parts = append(parts, chatPart{Type: "image_url", ImageURL: &chatImageURL{URL: imageURL(r)}})
			} else {
				parts = append(parts, chatPart{Type: "text", Text: string(r.Body)})
			}
		case statefile.Start, statefile.Config, statefile.Name, statefile.Text, statefile.Thinking, statefile.Call, statefile.Step:
		}
	}
	if len(parts) > 0 {
		msgs = append(msgs, chatMsg{Role: "user", Content: parts})
	}
	return msgs
}

func (e openaiChat) assistant(recs []statefile.Record) (chatMsg, error) {
	m := chatMsg{Role: "assistant"}
	var text, reasoning []string
	for _, r := range recs {
		switch r.Kind {
		case statefile.Text:
			text = append(text, string(r.Body))
		case statefile.Thinking:
			if r.Provider != e.Name() {
				continue
			}
			if r.Type != "application/json" {
				reasoning = append(reasoning, string(r.Body))
				continue
			}
			var d []json.RawMessage
			if err := json.Unmarshal(r.Body, &d); err != nil {
				return m, fmt.Errorf("thinking %s: %w", r.ID, err)
			}
			m.Details = append(m.Details, d...)
		case statefile.Call:
			var c Call
			if err := json.Unmarshal(r.Body, &c); err != nil {
				return m, fmt.Errorf("call %s: %w", r.ID, err)
			}
			m.ToolCalls = append(m.ToolCalls, chatToolCall{ID: r.ID, Type: "function", Function: chatCallBody{c.Name, string(c.Arguments)}})
		case statefile.Start, statefile.Config, statefile.Name, statefile.System, statefile.Message,
			statefile.Step, statefile.Result, statefile.Error:
		}
	}
	if len(text) > 0 {
		m.Content = strings.Join(text, "")
	}
	m.Reasoning = strings.Join(reasoning, "")
	if e.mistral && m.Reasoning != "" {
		parts := []chatPart{{Type: "thinking", Thinking: []chatPart{{Type: "text", Text: m.Reasoning}}}}
		if len(text) > 0 {
			parts = append(parts, chatPart{Type: "text", Text: strings.Join(text, "")})
		}
		m.Content, m.Reasoning = parts, ""
	}
	return m, nil
}

type chatChunk struct {
	Provider string `json:"provider"` // OpenRouter: the upstream endpoint
	Choices  []struct {
		Delta struct {
			Content   chatContent                  `json:"content"`
			Reasoning string                       `json:"reasoning_content"`
			Alias     string                       `json:"reasoning"`         // OpenRouter, OpenCode Go
			Details   []map[string]json.RawMessage `json:"reasoning_details"` // OpenRouter
			ToolCalls []chatCallDelta              `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		CacheHitTokens      int `json:"prompt_cache_hit_tokens"` // DeepSeek's name for cached_tokens
		PromptTokensDetails struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`          // Kimi, OpenRouter
			CacheCreation    int `json:"cache_creation_input_tokens"` // Qwen
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// chatContent is a delta's content: a string, or Mistral's list of chunks,
// text and thinking, a thinking chunk a list of text parts.
type chatContent struct{ text, thinking string }

func (c *chatContent) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '[' {
		return json.Unmarshal(b, &c.text)
	}
	var parts []chatPart
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}
	for _, p := range parts {
		switch p.Type {
		case "text":
			c.text += p.Text
		case "thinking":
			for _, t := range p.Thinking {
				if t.Type != "text" {
					return fmt.Errorf("openai-chat: thinking chunk part type %q", t.Type)
				}
				c.thinking += t.Text
			}
		default:
			return fmt.Errorf("openai-chat: content chunk type %q", p.Type)
		}
	}
	return nil
}

type chatCallDelta struct {
	Index    int          `json:"index"`
	ID       string       `json:"id"`
	Function chatCallBody `json:"function"`
}

// Stream accumulates reasoning, text and tool call deltas by index and emits
// them when the stream ends, in that order: Chat Completions marks no block
// boundaries.
func (e openaiChat) Stream(resp io.Reader, cache *Cache, emit func(statefile.Record), live Live) (statefile.Header, error) {
	var reasoning, text strings.Builder
	var details []*detail
	var calls []*chatToolCall
	var usage statefile.Usage
	var stop string
	var done bool
	err := Events(resp, func(_, data string) error {
		if data == "[DONE]" {
			done = true
			return nil
		}
		var c chatChunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return err
		}
		if c.Error != nil {
			return fmt.Errorf("openai-chat: %s", c.Error.Message)
		}
		cache.Upstream = cmp.Or(c.Provider, cache.Upstream)
		if c.Usage != nil {
			u := c.Usage
			read := max(u.PromptTokensDetails.CachedTokens, u.CacheHitTokens)
			write := max(u.PromptTokensDetails.CacheWriteTokens, u.PromptTokensDetails.CacheCreation)
			usage = statefile.Usage{
				Input:      u.PromptTokens - read - write,
				Output:     u.CompletionTokens,
				CacheRead:  read,
				CacheWrite: write,
			}
		}
		if len(c.Choices) == 0 {
			return nil
		}
		if f := c.Choices[0].FinishReason; f != "" {
			stop = f
		}
		d := c.Choices[0].Delta
		reasoning.WriteString(cmp.Or(d.Reasoning, d.Alias)) // a server that sends both sends the same text
		var err error
		if details, err = addDetails(details, d.Details); err != nil {
			return err
		}
		reasoning.WriteString(d.Content.thinking)
		text.WriteString(d.Content.text)
		if live.Delta != nil {
			live.Delta(d.Content.text)
		}
		if calls, err = addCalls(calls, d.ToolCalls); err != nil {
			return fmt.Errorf("%w: %.200s", err, data)
		}
		return nil
	})
	if err == nil && !done {
		err = fmt.Errorf("openai-chat: stream ended before [DONE]")
	}
	if err != nil {
		return statefile.Header{}, err
	}
	if cache.Marks != nil && !e.mistral { // Mistral counts no writes
		cache.settle(usage, stop)
	}
	if r, ok, err := chatThinking(details, reasoning.String()); err != nil {
		return statefile.Header{}, err
	} else if ok {
		emit(r)
	}
	if text.Len() > 0 {
		emit(statefile.Record{Header: statefile.Header{Kind: statefile.Text, Type: "text/plain"}, Body: []byte(text.String())})
	}
	for _, c := range calls {
		r, err := callRecord(c.ID, c.Function.Name, c.Function.Arguments)
		if err != nil {
			return statefile.Header{}, err
		}
		emit(r)
	}
	return statefile.Header{Usage: &usage, Stop: stop}, nil
}

// chatThinking is a step's thinking record: its reasoning_details if it has
// them, else its reasoning text.
func chatThinking(details []*detail, reasoning string) (statefile.Record, bool, error) {
	r := statefile.Record{Header: statefile.Header{Kind: statefile.Thinking, Type: "text/plain"}, Body: []byte(reasoning)}
	if len(details) == 0 {
		return r, reasoning != "", nil
	}
	body, err := marshal(details)
	r.Type, r.Body = "application/json", body
	return r, err == nil, err
}

// detail is one reasoning_details entry: its fields as first streamed, and
// the fields a stream sends in pieces, appended.
type detail struct {
	fields map[string]json.RawMessage
	pieces map[string]*strings.Builder
}

// Text and summary entries stream in pieces; an encrypted entry comes whole.
var (
	detailPieced = []string{`"reasoning.text"`, `"reasoning.summary"`} // the type, as raw JSON
	detailText   = []string{"text", "summary", "signature"}
)

func (d *detail) MarshalJSON() ([]byte, error) {
	for k, b := range d.pieces {
		v, err := marshal(b.String())
		if err != nil {
			return nil, err
		}
		d.fields[k] = v
	}
	return marshal(d.fields)
}

// addDetails merges streamed reasoning_details entries into the list.
// OpenRouter says only to concatenate the chunks in order. A text or summary
// entry with the type and index of the last one continues it, as OpenRouter's
// SDK merges them: its text fields append, its other fields fill those the
// last one lacks. Any other entry is a new one. Gemini sends a text entry and
// then an encrypted one under the same index, so type and index both decide.
func addDetails(all []*detail, ds []map[string]json.RawMessage) ([]*detail, error) {
	for _, d := range ds {
		if n := len(all); n == 0 || !slices.Contains(detailPieced, string(d["type"])) ||
			!bytes.Equal(all[n-1].fields["type"], d["type"]) || !bytes.Equal(all[n-1].fields["index"], d["index"]) {
			all = append(all, &detail{fields: map[string]json.RawMessage{}, pieces: map[string]*strings.Builder{}})
		}
		last := all[len(all)-1]
		for k, v := range d {
			if old, ok := last.fields[k]; !ok || string(old) == "null" {
				last.fields[k] = v
			}
			if !slices.Contains(detailText, k) || string(v) == "null" {
				continue
			}
			var piece string
			if err := json.Unmarshal(v, &piece); err != nil {
				return nil, fmt.Errorf("openai-chat: reasoning_details %s: %w", k, err)
			}
			if last.pieces[k] == nil {
				last.pieces[k] = &strings.Builder{}
			}
			last.pieces[k].WriteString(piece)
		}
	}
	return all, nil
}

// addCalls appends tool call deltas to the calls by index. Servers stream the
// calls in order, so a new index is the next call.
func addCalls(calls []*chatToolCall, ds []chatCallDelta) ([]*chatToolCall, error) {
	for _, d := range ds {
		if d.Index < 0 || d.Index > len(calls) {
			return nil, fmt.Errorf("openai-chat: tool call index %d out of order", d.Index)
		}
		if d.Index == len(calls) {
			calls = append(calls, &chatToolCall{})
		}
		c := calls[d.Index]
		c.ID += d.ID
		c.Function.Name += d.Function.Name
		c.Function.Arguments += d.Function.Arguments
	}
	return calls, nil
}
