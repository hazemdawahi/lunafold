//go:build unix

package realjob

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// step is one answer of the stand-in model: a call of the agent's tool, or without one the words that end the reply.
type step struct {
	tool string
	args map[string]any
	say  string
	or   *step // takes its place where the agent does not offer the tool
}

// model stands in for an agent's model on 127.0.0.1. It speaks the four formats that agents use, answers each request of a
// conversation with the next step of its plan, and keeps what it was sent. It costs nothing and needs no network.
type model struct {
	*httptest.Server

	mu    sync.Mutex
	plan  []step
	calls int
	got   []string // the requests of a conversation: those that offer tools
}

func newModel(t *testing.T) *model {
	m := &model{}
	m.Server = httptest.NewServer(m)
	t.Cleanup(m.Close)
	return m
}

// Will sets the answers to the next requests. After the last one, and to a request without tools, it says "ok".
func (m *model) Will(plan ...step) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plan, m.got = plan, nil
}

// Got reports whether a request since Will held this text.
func (m *model) Got(text string) bool {
	quoted, _ := json.Marshal(text)
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Contains(strings.Join(m.got, "\n"), strings.Trim(string(quoted), `"`))
}

// last is the last request of the conversation.
func (m *model) last() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{""}, m.got...)[len(m.got)]
}

func (m *model) next(body []byte) (s step, id string) {
	var req struct{ Tools []json.RawMessage }
	_ = json.Unmarshal(body, &req)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	id, s = fmt.Sprintf("call_%d", m.calls), step{say: "ok"}
	if len(req.Tools) == 0 {
		return s, id // a title, or another question beside the conversation
	}
	m.got = append(m.got, string(body))
	if len(m.plan) > 0 {
		s, m.plan = m.plan[0], m.plan[1:]
		if s.or != nil && !strings.Contains(string(body), `"name":"`+s.tool+`"`) {
			s = *s.or
		}
	}
	return s, id
}

type object = map[string]any

func (m *model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct{ Stream bool }
	_ = json.Unmarshal(body, &req)
	answer := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	event := func(name string, v any) {
		w.Header().Set("Content-Type", "text/event-stream")
		raw, _ := json.Marshal(v)
		if name != "" {
			fmt.Fprintf(w, "event: %s\n", name)
		}
		fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	switch p := r.URL.Path; {
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/chat/completions"):
		s, id := m.next(body)
		m.chat(s, id, req.Stream, answer, event)
		if req.Stream {
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/responses"):
		s, id := m.next(body)
		m.responses(s, id, req.Stream, answer, event)
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/messages"):
		s, id := m.next(body)
		m.messages(s, id, req.Stream, answer, event)
	case strings.HasSuffix(p, ":countTokens"):
		answer(object{"totalTokens": 5})
	case strings.HasSuffix(p, "/count_tokens"):
		answer(object{"input_tokens": 5})
	case strings.HasSuffix(p, "enerateContent"): // generateContent and streamGenerateContent
		s, _ := m.next(body)
		part := object{"text": s.say}
		if s.tool != "" {
			part = object{"functionCall": object{"name": s.tool, "args": s.args}}
		}
		out := object{
			"candidates":    []any{object{"content": object{"role": "model", "parts": []any{part}}, "finishReason": "STOP", "index": 0}},
			"usageMetadata": object{"promptTokenCount": 5, "candidatesTokenCount": 2, "totalTokenCount": 7},
		}
		if strings.HasSuffix(p, ":streamGenerateContent") {
			event("", out)
		} else {
			answer(out)
		}
	case strings.HasSuffix(p, "/models"):
		answer(object{"object": "list", "data": []any{object{"id": "stand-in", "object": "model"}}})
	default:
		http.NotFound(w, r)
	}
}

func (s step) json() string { raw, _ := json.Marshal(s.args); return string(raw) }

// chat is OpenAI's Chat Completions.
func (*model) chat(s step, id string, stream bool, answer func(any), event func(string, any)) {
	message, finish := object{"role": "assistant", "content": s.say}, "stop"
	if s.tool != "" {
		message = object{"role": "assistant", "content": nil, "tool_calls": []any{object{"index": 0, "id": id, "type": "function", "function": object{"name": s.tool, "arguments": s.json()}}}}
		finish = "tool_calls"
	}
	usage := object{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7}
	if !stream {
		answer(object{"id": id, "object": "chat.completion", "created": 1, "model": "stand-in", "usage": usage, "choices": []any{object{"index": 0, "message": message, "finish_reason": finish}}})
		return
	}
	chunk := func(choices []any, usage any) {
		event("", object{"id": id, "object": "chat.completion.chunk", "created": 1, "model": "stand-in", "choices": choices, "usage": usage})
	}
	chunk([]any{object{"index": 0, "delta": message, "finish_reason": nil}}, nil)
	chunk([]any{object{"index": 0, "delta": object{}, "finish_reason": finish}}, nil)
	chunk([]any{}, usage)
}

// responses is OpenAI's Responses.
func (*model) responses(s step, id string, stream bool, answer func(any), event func(string, any)) {
	item := object{"type": "message", "id": "msg_" + id, "role": "assistant", "status": "completed", "content": []any{object{"type": "output_text", "text": s.say, "annotations": []any{}}}}
	if s.tool != "" {
		item = object{"type": "function_call", "id": "fc_" + id, "call_id": id, "name": s.tool, "arguments": s.json(), "status": "completed"}
	}
	whole := func(status string, output ...any) object {
		return object{"id": "resp_" + id, "object": "response", "created_at": 1, "status": status, "model": "stand-in", "output": append([]any{}, output...),
			"usage": object{"input_tokens": 5, "input_tokens_details": object{"cached_tokens": 0}, "output_tokens": 2, "output_tokens_details": object{"reasoning_tokens": 0}, "total_tokens": 7}}
	}
	if !stream {
		answer(whole("completed", item))
		return
	}
	n := 0
	send := func(name string, more object) {
		more["type"], more["sequence_number"] = name, n
		n++
		event(name, more)
	}
	open := object{}
	for k, v := range item {
		open[k] = v
	}
	open["status"] = "in_progress"
	send("response.created", object{"response": whole("in_progress")})
	if s.tool != "" {
		open["arguments"] = ""
		send("response.output_item.added", object{"output_index": 0, "item": open})
		send("response.function_call_arguments.delta", object{"output_index": 0, "item_id": item["id"], "delta": s.json()})
		send("response.function_call_arguments.done", object{"output_index": 0, "item_id": item["id"], "name": s.tool, "arguments": s.json()})
	} else {
		open["content"] = []any{}
		send("response.output_item.added", object{"output_index": 0, "item": open})
		send("response.content_part.added", object{"output_index": 0, "content_index": 0, "item_id": item["id"], "part": object{"type": "output_text", "text": "", "annotations": []any{}}})
		send("response.output_text.delta", object{"output_index": 0, "content_index": 0, "item_id": item["id"], "delta": s.say})
		send("response.output_text.done", object{"output_index": 0, "content_index": 0, "item_id": item["id"], "text": s.say})
		send("response.content_part.done", object{"output_index": 0, "content_index": 0, "item_id": item["id"], "part": item["content"].([]any)[0]})
	}
	send("response.output_item.done", object{"output_index": 0, "item": item})
	send("response.completed", object{"response": whole("completed", item)})
}

// messages is Anthropic's Messages.
func (*model) messages(s step, id string, stream bool, answer func(any), event func(string, any)) {
	block, stop := object{"type": "text", "text": s.say}, "end_turn"
	if s.tool != "" {
		block, stop = object{"type": "tool_use", "id": "toolu_" + id, "name": s.tool, "input": s.args}, "tool_use"
	}
	whole := object{"id": "msg_" + id, "type": "message", "role": "assistant", "model": "stand-in", "content": []any{block}, "stop_reason": stop, "stop_sequence": nil, "usage": object{"input_tokens": 5, "output_tokens": 2}}
	if !stream {
		answer(whole)
		return
	}
	first, delta := object{"type": "text", "text": ""}, object{"type": "text_delta", "text": s.say}
	if s.tool != "" {
		first = object{"type": "tool_use", "id": block["id"], "name": s.tool, "input": object{}}
		delta = object{"type": "input_json_delta", "partial_json": s.json()}
	}
	whole["content"], whole["stop_reason"] = []any{}, nil
	for _, e := range []object{
		{"type": "message_start", "message": whole},
		{"type": "content_block_start", "index": 0, "content_block": first},
		{"type": "content_block_delta", "index": 0, "delta": delta},
		{"type": "content_block_stop", "index": 0},
		{"type": "message_delta", "delta": object{"stop_reason": stop, "stop_sequence": nil}, "usage": object{"output_tokens": 2}},
		{"type": "message_stop"},
	} {
		event(e["type"].(string), e)
	}
}

// Each format carries a tool call and then words, streaming, and a question beside the conversation takes no step.
func TestStandInModel(t *testing.T) {
	m := newModel(t)
	post := func(path, body string) string {
		res, err := http.Post(m.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Errorf("%s: %s %s", path, res.Status, res.Header.Get("Content-Type"))
		}
		return string(raw)
	}
	for path, call := range map[string]string{
		"/v1/chat/completions":                   `"arguments":"{\"path\":\"a.txt\"}"`,
		"/v1/responses":                          `"delta":"{\"path\":\"a.txt\"}"`,
		"/v1/messages":                           `"partial_json":"{\"path\":\"a.txt\"}"`,
		"/v1beta/models/x:streamGenerateContent": `"functionCall":{"args":{"path":"a.txt"},"name":"read"}`,
	} {
		m.Will(step{tool: "read", args: object{"path": "a.txt"}}, step{say: "It is empty."})
		if got := post(path, `{"stream":true,"messages":[]}`); !strings.Contains(got, "ok") {
			t.Errorf("%s without tools: %s", path, got)
		}
		if got := post(path, `{"stream":true,"tools":[{}],"x":"Fix \"it\"."}`); !strings.Contains(got, call) {
			t.Errorf("%s, the call: %s", path, got)
		}
		if got := post(path, `{"stream":true,"tools":[{}]}`); !strings.Contains(got, "It is empty.") {
			t.Errorf("%s, the words: %s", path, got)
		}
		if !m.Got(`Fix "it".`) || m.Got("Fix that") {
			t.Errorf("%s: it does not know what it was sent", path)
		}
	}
}
