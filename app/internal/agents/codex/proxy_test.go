package codex

import (
	"encoding/json"
	"strings"
	"testing"
)

func testProcPrompt(texts ...string) (blocks []json.RawMessage) {
	for _, text := range texts {
		raw, _ := json.Marshal(map[string]string{"type": "text", "text": text})
		blocks = append(blocks, raw)
	}
	return blocks
}

// A command is what codex-acp, which is JavaScript, reads as one: in any case, with JavaScript's spaces around the slash.
func TestProxyCommand(t *testing.T) {
	for text, want := range map[string]string{
		"/logout": "logout", " /LOGOUT ": "logout", "/ logout": "logout", "/\n\tLogout\u2028now": "logout",
		"\u00a0/logout": "logout", "\uFEFF/logout\uFEFF": "logout", "\u3000/\uFEFFgoal x": "goal", "/goal": "goal",
		"/logouts": "logouts", "/": "", "": "", "logout": "", "please /logout": "", "\u0085/logout": "", "/logout\u0085x": "logout\u0085x",
		"//logout": "/logout", "/$skill": "$skill",
	} {
		if got := proxyCommand(testProcPrompt(text)); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	image := json.RawMessage(`{"type":"image","data":"","mimeType":"image/png"}`)
	if got := proxyCommand(append([]json.RawMessage{image}, testProcPrompt("/logout")...)); got != "" {
		t.Errorf("behind a picture: %q", got)
	}
	if got := proxyCommand(nil); got != "" {
		t.Errorf("no prompt: %q", got)
	}
}

func TestProxyTitle(t *testing.T) {
	agents := json.RawMessage(`{"type":"text","text":"for the agent","annotations":{"audience":["assistant"]}}`)
	both := json.RawMessage(`{"type":"text","text":"for both","annotations":{"audience":["user","assistant"]}}`)
	long := strings.Repeat("ü", 100)
	for _, c := range []struct {
		prompt []json.RawMessage
		want   string
	}{
		{testProcPrompt("fix the tests\nplease"), "fix the tests"},
		{testProcPrompt("\r\n  fix it \r\nplease"), "fix it"},
		{testProcPrompt(" ", "second"), "second"},
		{append([]json.RawMessage{agents}, testProcPrompt("the owner's")...), "the owner's"},
		{[]json.RawMessage{both}, "for both"},
		{[]json.RawMessage{agents}, ""},
		{testProcPrompt(long), long[:2*80]},
		{nil, ""},
	} {
		if got := proxyTitle(c.prompt); got != c.want {
			t.Errorf("%s: %q, want %q", c.prompt, got, c.want)
		}
	}
}

func TestProxyTail(t *testing.T) {
	for _, c := range []struct {
		text string
		n    int
		want string
	}{{"abc", 3, "abc"}, {"abcd", 3, "bcd"}, {"aüb", 2, "b"}, {"aüb", 3, "üb"}, {"", 3, ""}} {
		if got := proxyTail(c.text, c.n); got != c.want {
			t.Errorf("%q %d: %q, want %q", c.text, c.n, got, c.want)
		}
	}
}

func TestProxyPlainError(t *testing.T) {
	for _, c := range []struct {
		code       int
		text, data string
		wantCode   int
		want       string
	}{
		{-32603, "Internal error", `{"details":"no rollout found for thread id 0190"}`, -32002, "no rollout found for thread id 0190"},
		{-32603, "Internal error", `{"details":"thread not found: 0190"}`, -32002, "thread not found: 0190"},
		{-32603, "Internal error", `{"details":"session 0190 is archived. Run codex unarchive 0190"}`, -32603, "session 0190 is archived. Run codex unarchive 0190"},
		{-32603, "Internal error", `{"message":"Codex turn failed.","codexErrorInfo":"other"}`, -32603, "Codex turn failed."},
		{-32603, "Internal error", ``, -32603, "Internal error"},
		{-32600, "Invalid request: This Codex session is in use", `{"reason":"thread_active_writer","details":"thread 0190 already has an active writer"}`, -32600, "Invalid request: This Codex session is in use"},
		{-32000, "Authentication required", ``, -32000, "Authentication required"},
	} {
		got := proxyPlainError(proxyMessage{ID: json.RawMessage("7"), Error: &proxyError{Code: c.code, Message: c.text, Data: json.RawMessage(c.data)}})
		if got.Error.Code != c.wantCode || got.Error.Message != c.want || string(got.Error.Data) != c.data || string(got.ID) != "7" {
			t.Errorf("%d %s %s: %+v", c.code, c.text, c.data, got.Error)
		}
	}
	line := []byte(`{"id":7,"result":{}}`)
	if got := proxyPlainError(proxyMessage{Line: line}); string(got.Bytes()) != string(line) {
		t.Errorf("a good answer became %s", got.Bytes())
	}
}
