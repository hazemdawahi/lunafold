package fakes

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type acpTestMsg map[string]json.RawMessage

type acpTestClient struct {
	t   *testing.T
	p   *Process
	out chan acpTestMsg
	id  int
}

func newACPTestClient(t *testing.T, p *Process) *acpTestClient {
	c := &acpTestClient{t: t, p: p, out: make(chan acpTestMsg, 1024)}
	go func() {
		r := bufio.NewReader(p.Stdout())
		for {
			line, err := r.ReadBytes('\n')
			var m acpTestMsg
			if len(line) > 0 && json.Unmarshal(line, &m) == nil {
				c.out <- m
			}
			if err != nil {
				close(c.out)
				return
			}
		}
	}()
	return c
}

func (c *acpTestClient) write(v any) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	if _, err := c.p.Stdin().Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *acpTestClient) request(method string, params any) int {
	c.id++
	c.write(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	return c.id
}

func (c *acpTestClient) next() acpTestMsg {
	c.t.Helper()
	select {
	case m, ok := <-c.out:
		if !ok {
			c.t.Fatal("agent closed stdout")
		}
		return m
	case <-time.After(5 * time.Second):
		c.t.Fatal("timeout waiting for the agent")
	}
	return nil
}

// until reads up to the response to id and returns it with the messages before it.
func (c *acpTestClient) until(id int) (acpTestMsg, []acpTestMsg) {
	c.t.Helper()
	var before []acpTestMsg
	for {
		m := c.next()
		if m["method"] == nil && string(m["id"]) == strconv.Itoa(id) {
			return m, before
		}
		before = append(before, m)
	}
}

func (c *acpTestClient) call(method string, params any) json.RawMessage {
	c.t.Helper()
	resp, _ := c.until(c.request(method, params))
	if resp["error"] != nil {
		c.t.Fatalf("%s: %s", method, resp["error"])
	}
	return resp["result"]
}

func (c *acpTestClient) errorCode(method string, params any) int {
	c.t.Helper()
	resp, _ := c.until(c.request(method, params))
	var e struct{ Code int }
	_ = json.Unmarshal(resp["error"], &e)
	return e.Code
}

func prompt(sid, text string) map[string]any {
	return map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": text}}}
}

func updates(msgs []acpTestMsg) []map[string]any {
	var out []map[string]any
	for _, m := range msgs {
		if string(m["method"]) == `"session/update"` {
			var p struct{ Update map[string]any }
			_ = json.Unmarshal(m["params"], &p)
			out = append(out, p.Update)
		}
	}
	return out
}

func stopReason(t *testing.T, resp acpTestMsg) string {
	t.Helper()
	var r struct{ StopReason string }
	if err := json.Unmarshal(resp["result"], &r); err != nil {
		t.Fatalf("no result: %s", resp["error"])
	}
	return r.StopReason
}

func TestACPAgent(t *testing.T) {
	p := NewProcess(7)
	agent := NewACPAgent(p)
	c := newACPTestClient(t, p)

	var init struct {
		ProtocolVersion   int
		AgentCapabilities struct{ LoadSession bool }
	}
	_ = json.Unmarshal(c.call("initialize", contract.NewAcpInitializeParams("test")), &init)
	if init.ProtocolVersion != contract.AcpProtocolVersion || !init.AgentCapabilities.LoadSession {
		t.Fatalf("initialize: %+v", init)
	}
	dir := t.TempDir()
	var created struct{ SessionId string }
	_ = json.Unmarshal(c.call("session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}), &created)
	sid := created.SessionId
	if sid == "" {
		t.Fatal("no session id")
	}

	// Script: echo, tool, write, plan, title.
	resp, before := c.until(c.request("session/prompt", prompt(sid,
		"ignored line\nfake:echo hi there\nfake:tool Read {\"file_path\":\"/x/a.go\"}\nfake:write sub/a.txt data\nfake:plan one;two\nfake:title T")))
	if got := stopReason(t, resp); got != "end_turn" {
		t.Fatalf("stopReason %q", got)
	}
	var text strings.Builder
	kinds := map[string]int{}
	for _, u := range updates(before) {
		kinds[u["sessionUpdate"].(string)]++
		if u["sessionUpdate"] == "agent_message_chunk" {
			text.WriteString(u["content"].(map[string]any)["text"].(string))
		}
		if u["sessionUpdate"] == "tool_call" && u["kind"] == "read" && u["title"] != "Read /x/a.go" {
			t.Fatalf("tool title %v", u["title"])
		}
		if u["sessionUpdate"] == "session_info_update" && u["title"] != "T" {
			t.Fatalf("title %v", u["title"])
		}
	}
	if text.String() != "hi there" || kinds["tool_call"] != 3 || kinds["tool_call_update"] != 3 || kinds["plan"] != 1 ||
		kinds["session_info_update"] != 1 {
		t.Fatalf("updates: %q %v", text.String(), kinds)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "sub", "a.txt")); err != nil || string(b) != "data" {
		t.Fatalf("fake:write: %q %v", b, err)
	}

	// Permission: the client answers the request; the outcome is recorded.
	id := c.request("session/prompt", prompt(sid, "fake:permission"))
	var req acpTestMsg
	for req == nil {
		if m := c.next(); string(m["method"]) == `"session/request_permission"` {
			req = m
		}
	}
	var perm struct {
		Options []struct{ OptionId, Kind string }
	}
	_ = json.Unmarshal(req["params"], &perm)
	if len(perm.Options) != 3 || perm.Options[0].OptionId != "allow-once" || perm.Options[2].Kind != "reject_once" {
		t.Fatalf("options %+v", perm.Options)
	}
	c.write(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{
		"outcome": map[string]any{"outcome": "selected", "optionId": "allow-once"}}})
	resp, before = c.until(id)
	us := updates(before)
	if stopReason(t, resp) != "end_turn" || len(us) == 0 || us[len(us)-1]["status"] != "completed" || len(agent.Answers()) != 1 {
		t.Fatalf("permission: %v %v", us, agent.Answers())
	}

	// Elicitation (form) echoes the answer.
	id = c.request("session/prompt", prompt(sid, `fake:elicit {"type":"object","properties":{"name":{"type":"string"}}}`))
	for req = nil; req == nil; {
		if m := c.next(); string(m["method"]) == `"elicitation/create"` {
			req = m
		}
	}
	c.write(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{"action": "accept", "content": map[string]any{"name": "x"}}})
	_, before = c.until(id)
	if us = updates(before); len(us) != 1 || !strings.Contains(us[0]["content"].(map[string]any)["text"].(string), `"accept"`) {
		t.Fatalf("elicit: %v", us)
	}

	// Cancel ends a running turn.
	id = c.request("session/prompt", prompt(sid, "fake:sleep 10000\nfake:echo never"))
	time.Sleep(20 * time.Millisecond)
	c.write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
	resp, before = c.until(id)
	if stopReason(t, resp) != "cancelled" || len(updates(before)) != 0 {
		t.Fatalf("cancel: %v", before)
	}

	// Modes, resume, list, close, unknown methods.
	c.call("session/set_mode", map[string]any{"sessionId": sid, "modeId": "plan"})
	if code := c.errorCode("session/set_mode", map[string]any{"sessionId": sid, "modeId": "nope"}); code != -32602 {
		t.Fatalf("set_mode code %d", code)
	}
	if code := c.errorCode("session/resume", map[string]any{"sessionId": "missing", "cwd": dir, "mcpServers": []any{}}); code != -32002 {
		t.Fatalf("resume code %d", code)
	}
	agent.AddSession("old", dir)
	c.call("session/resume", map[string]any{"sessionId": "old", "cwd": dir, "mcpServers": []any{}})
	var list struct{ Sessions []struct{ SessionId string } }
	_ = json.Unmarshal(c.call("session/list", map[string]any{"cwd": dir}), &list)
	if len(list.Sessions) != 2 {
		t.Fatalf("list %+v", list)
	}
	c.call("session/close", map[string]any{"sessionId": "old"})
	if code := c.errorCode("session/prompt", prompt("old", "fake:echo x")); code != -32002 {
		t.Fatalf("prompt after close code %d", code)
	}
	if code := c.errorCode("fs/read_text_file", map[string]any{}); code != -32601 {
		t.Fatalf("unknown method code %d", code)
	}

	// Crash ends the process with agent_crashed.
	c.request("session/prompt", prompt(sid, "fake:crash"))
	var ce *contract.Error
	if err := p.Wait(); !errors.As(err, &ce) || ce.Code != contract.CodeAgentCrashed {
		t.Fatalf("crash: %v", err)
	}
	got := strings.Join(agent.Received(), ",")
	if !strings.HasPrefix(got, "initialize,session/new,session/prompt") || !strings.Contains(got, "session/cancel") {
		t.Fatalf("received %s", got)
	}
}

func TestACPAgentStdinClose(t *testing.T) {
	p := NewProcess(8)
	NewACPAgent(p)
	newACPTestClient(t, p)
	_ = p.Stdin().Close()
	if err := p.Wait(); err != nil {
		t.Fatalf("exit %v", err)
	}
}
