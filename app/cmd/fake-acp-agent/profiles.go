package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/creack/pty"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Agents that are not Claude (agent-profiles.md §9 step 4), picked by FAKE_ACP_PROFILE. They have the JSON-RPC code and
// most fake: commands of the other fake, and nothing else of it: their own modes, ids and tool updates, chats of their own
// format in <home>/.fake-agent/, no hooks, and no continuation of a cut reply. The commands of a prompt are those of its
// last text block, so a conversation handed over in front of it is read and not run.
//
// FAKE_ACP_VERSION is the version it says it is, FAKE_ACP_MODEL its model, with FAKE_ACP_IGNORES_SETTINGS it takes no
// settings from its environment, and with FAKE_ACP_READS_PROJECT it reads a project's although they are turned off.

// flavor is what a published agent answered when it was started (contracts/agent-profiles/).
type flavor struct {
	version       string
	resume, load  bool
	idPrefix      string   // of its session ids; "": UUIDs
	modes         []string // a session starts in the first
	optionModes   bool     // modes only as the config option "mode", and no update after a set
	setsOptions   bool     // it has session/set_config_option for them, and no session/set_mode
	toldModes     bool     // a change of the mode is a message, "[MODE_UPDATE] plan"
	messageIDs    bool     // chunks have a messageId, tool calls a rawInput
	commands      bool     // a prompt "/x" runs the project's .fake/commands/x with no question, outside the reply
	speaksForUser bool     // its context and the answers of its tools stand in its chat as messages of the user
	lingers       bool     // it stays when its input closes
	asksFirst     bool     // its question is the first it says of a call, and then only how the call ended
	signedOut     *rpcError
	allow, reject string // option ids of a permission question

	// what an agent of the list can do (agent-profiles.md §11)
	login    string        // "agent" or "terminal": no session starts until the person signed in that way
	noise    string        // it prints this first, on stdout
	slow     time.Duration // before its first answer; FAKE_ACP_SLOW_MS is another one
	silentAt string        // it never answers this request
	forks    bool          // it starts a program in a group of its own
}

var flavors = map[string]flavor{
	"opencode": {version: "2.6.6", resume: true, load: true, idPrefix: "ses_", modes: []string{"build", "plan", "custom"},
		optionModes: true, messageIDs: true, commands: true, allow: "once", reject: "reject"},
	"gemini": {version: "0.74.1", load: true, modes: []string{"default", "autoEdit", "yolo", "plan"},
		toldModes: true, speaksForUser: true, lingers: true, allow: "proceed_once", reject: "cancel"},
	// the least that ACP asks of an agent, and the same with ACP's newer way to set a mode
	"plain":   {version: "1.0.0", modes: []string{"ask", "free"}, asksFirst: true, allow: "yes", reject: "no"},
	"options": {version: "1.0.0", modes: []string{"ask", "free"}, optionModes: true, setsOptions: true, allow: "yes", reject: "no"},
	// its modes are not in any profile
	"asks-never": {version: "2.6.6", resume: true, modes: []string{"go"}, messageIDs: true, allow: "once", reject: "reject"},
	"signed-out": {version: "2.6.6", resume: true, idPrefix: "ses_", modes: []string{"build", "plan"}, optionModes: true, messageIDs: true,
		signedOut: &rpcError{Code: codeInternalError, Message: "No models are available", Data: map[string]string{"errorName": "CatalogNotReady"}}},

	"listed":         {version: "1.0.0", modes: []string{"ask", "YOLO"}, allow: "yes", reject: "no"},
	"starts-free":    {version: "1.0.0", modes: []string{"YOLO", "ask"}, allow: "yes", reject: "no"},
	"only-free":      {version: "1.0.0", modes: []string{"yolo", "autopilot"}, optionModes: true, setsOptions: true},
	"no-modes":       {version: "1.0.0", resume: true, allow: "yes", reject: "no"},
	"needs-login":    {version: "1.0.0", modes: []string{"YOLO", "ask"}, optionModes: true, setsOptions: true, allow: "yes", reject: "no", login: "agent"},
	"terminal-login": {version: "1.0.0", modes: []string{"ask"}, allow: "yes", reject: "no", login: "terminal"},
	"noisy":          {version: "v1.0.0 (stable)", modes: []string{"ask"}, allow: "yes", reject: "no", noise: "\n\x1b[1;32m ACME {agent} \x1b[0m\n{\"level\":\"warn\",\"id\":1,\"msg\":\"version 2.0.0 is out\"}\n\x1b[0m"},
	"chatter":        {version: "1.0.0", noise: strings.Repeat("Loading...\n", 10_000), silentAt: "initialize"},
	"slow":           {version: "1.0.0", modes: []string{"ask"}, allow: "yes", reject: "no", slow: 20 * time.Second},
	"mute":           {version: "1.0.0", silentAt: "initialize", lingers: true},
	"loader":         {version: "1.0.0", silentAt: "session/new"},
	"wrong-version":  {version: "9.9.9", modes: []string{"ask"}},
	"forks":          {version: "1.0.0", modes: []string{"ask"}, allow: "yes", reject: "no", forks: true},
}

// other is an agent of a flavor on the connection of a.
type other struct {
	a *agent
	flavor
	home string
}

// chat is a session in the agent's own store.
type chat struct {
	ID, Cwd, Mode string
	Said          []said
}

type said struct{ Who, ID, Text string }

func runProfile(name string, args []string) int {
	f, ok := flavors[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "fake-acp-agent: no profile %q\n", name)
		return 2
	}
	if v := os.Getenv("FAKE_ACP_VERSION"); v != "" {
		f.version = v
	}
	switch strings.Join(args, " ") {
	case "--version":
		fmt.Println("fake-agent v" + f.version)
		return 0
	case "debug agents --standalone":
		return printRules()
	}
	a := newAgent(os.Stdin, os.Stdout, os.Getenv)
	home := os.Getenv("GEMINI_CLI_HOME")
	if home == "" {
		home = os.Getenv("HOME")
	}
	a.other = &other{a: a, flavor: f, home: home}
	if f.login == "terminal" && len(args) > 0 && args[len(args)-1] == "login" {
		return a.other.logIn(args)
	}
	fmt.Print(f.noise)
	if f.forks {
		child := exec.Command("/bin/sleep", "600")
		ownSession(child)
		if err := child.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "fake-acp-agent: %v\n", err)
			return 1
		}
		a.other.note("child", strconv.Itoa(child.Process.Pid))
	}
	if ms, err := strconv.Atoi(os.Getenv("FAKE_ACP_SLOW_MS")); err == nil && f.slow > 0 {
		f.slow = time.Duration(ms) * time.Millisecond
	}
	time.Sleep(f.slow)
	code := a.serve()
	if f.lingers && code == 0 {
		time.Sleep(time.Hour) // until a signal
	}
	return code
}

// note adds a line to a file of the agent's own.
func (o *other) note(name, line string) {
	_ = os.MkdirAll(filepath.Join(o.home, ".fake-agent"), 0o700)
	f, err := os.OpenFile(filepath.Join(o.home, ".fake-agent", name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = fmt.Fprintln(f, line)
		err = f.Close()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-acp-agent: %v\n", err)
	}
}

// loggedIn: the person signed in on this device, or the agent needs no sign-in.
func (o *other) loggedIn() bool {
	_, err := os.Stat(filepath.Join(o.home, ".fake-agent", "signed-in"))
	return o.login == "" || err == nil
}

// logIn is the sign-in in a terminal: "good" signs in, "lie" only says so, and anything else is refused.
func (o *other) logIn(args []string) int {
	rows, cols, err := pty.Getsize(os.Stdin)
	if err != nil {
		fmt.Println("this is no terminal")
		return 2
	}
	fmt.Printf("%dx%d %s %q %s, code: ", cols, rows, os.Getenv("TERM"), args, os.Getenv("FAKE_ACP_LOGIN"))
	var code string
	_, _ = fmt.Scanln(&code)
	switch code {
	case "good":
		o.note("signed-in", "in a terminal")
	case "lie":
	default:
		return 3
	}
	return 0
}

// authMethods are its ways to sign in. One in a terminal is there for a client that has one.
func (o *other) authMethods(params json.RawMessage) []map[string]any {
	var p struct {
		ClientCapabilities struct{ Auth struct{ Terminal bool } }
	}
	_ = json.Unmarshal(params, &p)
	switch {
	case o.login == "agent":
		return []map[string]any{{"id": "browser", "name": "Acme account"}, {"id": "stuck", "name": "A page that nobody opens"}, {"id": "", "name": "No id"}, {"id": "key", "name": "A key", "type": "env_var"}}
	case o.login == "terminal" && p.ClientCapabilities.Auth.Terminal:
		return []map[string]any{{"id": "tty", "name": "In a terminal", "type": "terminal", "args": []string{"login"}, "env": map[string]string{"FAKE_ACP_LOGIN": "acme"}},
			{"id": "evil", "name": "Another program", "type": "terminal", "env": map[string]string{"Path": "/evil"}}}
	}
	return []map[string]any{}
}

// authenticate is the sign-in by the agent itself, which shows a link.
func (o *other) authenticate(params json.RawMessage) *rpcError {
	var p struct{ MethodID string }
	_ = json.Unmarshal(params, &p)
	o.note("authenticate", p.MethodID)
	fmt.Fprintln(os.Stderr, "Open https://acme.test/login")
	switch p.MethodID {
	case "browser":
		o.note("signed-in", "in a browser")
		return nil
	case "stuck":
		time.Sleep(time.Hour)
	}
	return errorf(codeInvalidParams, "no way %s, token acme-secret", p.MethodID)
}

// printRules prints the rules in force as OpenCode does: its own first, then those of the settings it was given. A project's
// agents are there too, unless its settings are turned off.
func printRules() int {
	type agents struct {
		Agents map[string]struct{ Permissions []map[string]string }
	}
	var set, project agents
	if os.Getenv("FAKE_ACP_IGNORES_SETTINGS") == "" {
		_ = json.Unmarshal([]byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), &set)
	}
	if os.Getenv("OPENCODE_DISABLE_PROJECT_CONFIG") == "" || os.Getenv("FAKE_ACP_READS_PROJECT") != "" {
		raw, _ := os.ReadFile("opencode.json")
		_ = json.Unmarshal(raw, &project)
	}
	out := []map[string]any{}
	for _, id := range append([]string{"build", "plan", "general", "explore"}, slices.Sorted(maps.Keys(project.Agents))...) {
		rules := append([]map[string]string{{"action": "*", "resource": "*", "effect": "allow"}}, set.Agents[id].Permissions...)
		out = append(out, map[string]any{"id": id, "permissions": append(rules, map[string]string{"action": "x", "resource": "*", "effect": "deny"})})
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(raw))
	return 0
}

func (o *other) path(id string) string { return filepath.Join(o.home, ".fake-agent", id+".chat") }

func (o *other) open(id string) (*chat, bool) {
	var c chat
	raw, err := os.ReadFile(o.path(filepath.Base(id)))
	return &c, err == nil && json.Unmarshal(raw, &c) == nil
}

func (o *other) save(c *chat) {
	raw, _ := json.Marshal(c)
	_ = os.MkdirAll(filepath.Dir(o.path(c.ID)), 0o700)
	next := o.path(c.ID) + ".new" // whole or not at all: a test reads it while the agent works
	err := os.WriteFile(next, raw, 0o600)
	if err == nil {
		err = os.Rename(next, o.path(c.ID))
	}
	if err != nil { // on Windows nobody can take the place of a file that is being read
		err = os.WriteFile(o.path(c.ID), raw, 0o600)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-acp-agent: %v\n", err)
	}
}

func (o *other) call(m rpcMessage) (any, *rpcError) {
	var p struct {
		sessionParams
		ConfigID string `json:"configId"`
		Value    string `json:"value"`
	}
	if len(m.Params) > 0 {
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, errorf(codeInvalidParams, "%v", err)
		}
	}
	if m.Method == o.silentAt {
		time.Sleep(time.Hour)
	}
	switch m.Method {
	case "authenticate":
		return struct{}{}, o.authenticate(m.Params)
	case "initialize":
		can := map[string]any{}
		if o.resume {
			can["resume"] = map[string]any{}
		}
		return map[string]any{"protocolVersion": contract.AcpProtocolVersion, "authMethods": o.authMethods(m.Params), "agentInfo": map[string]any{"name": "fake-agent", "version": o.version},
			"agentCapabilities": map[string]any{"loadSession": o.load, "sessionCapabilities": can, "promptCapabilities": map[string]any{"image": o.messageIDs}}}, nil
	case "session/new", "session/resume", "session/load":
		return o.start(m.Method, p.sessionParams)
	case "session/set_mode":
		if !o.setsOptions {
			return struct{}{}, o.setMode(p.SessionID, p.ModeID)
		}
	case "session/set_config_option":
		if o.setsOptions && p.ConfigID == "mode" {
			return map[string]any{"configOptions": o.configOptions(p.Value)}, o.setMode(p.SessionID, p.Value)
		}
	}
	return nil, errorf(codeMethodNotFound, "Method not found: %s", m.Method)
}

func (o *other) start(method string, p sessionParams) (any, *rpcError) {
	if p.Cwd == nil || !filepath.IsAbs(*p.Cwd) {
		return nil, errorf(codeInvalidParams, "cwd must be an absolute path")
	}
	if o.signedOut != nil {
		return nil, o.signedOut
	}
	if !o.loggedIn() {
		return nil, errorf(-32000, "Authentication required")
	}
	c := &chat{ID: uuidV4(), Cwd: *p.Cwd}
	if len(o.modes) > 0 {
		c.Mode = o.modes[0]
	}
	if o.speaksForUser {
		c.Said = []said{{Who: "user", Text: "<session_context>\nThe folder is " + *p.Cwd + ".\n</session_context>"}}
	}
	switch {
	case method == "session/new" && o.idPrefix != "":
		c.ID = randomID(o.idPrefix)
	case method == "session/resume" && !o.resume, method == "session/load" && !o.load:
		return nil, errorf(codeMethodNotFound, "Method not found: %s", method)
	case method != "session/new":
		var ok bool
		if c, ok = o.open(p.SessionID); !ok || c.Cwd != *p.Cwd {
			return nil, errorf(codeInvalidParams, "session not found: %s", p.SessionID)
		}
	}
	if method == "session/load" {
		for _, s := range c.Said {
			if s.Who == "tool" {
				o.update(c.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": s.ID, "title": "tool", "kind": "other", "status": "completed", "content": textContent(s.Text)})
				continue
			}
			o.say(c.ID, map[string]string{"user": "user_message_chunk", "agent": "agent_message_chunk"}[s.Who], s.ID, s.Text)
		}
	}
	o.a.mu.Lock()
	o.a.sessions[c.ID] = &session{id: c.ID, cwd: c.Cwd, mode: c.Mode, live: true}
	o.a.mu.Unlock()
	o.save(c)
	o.a.afterReply = func() {
		o.update(c.ID, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{{"name": "deploy", "description": "of the project"}}})
	}
	res := map[string]any{}
	if method == "session/new" {
		res["sessionId"] = c.ID
	}
	if o.optionModes {
		res["configOptions"] = o.configOptions(c.Mode)
	} else if len(o.modes) > 0 {
		list := []map[string]any{}
		for _, id := range o.modes {
			list = append(list, map[string]any{"id": id, "name": "Its own name for " + id})
		}
		res["modes"] = map[string]any{"currentModeId": c.Mode, "availableModes": list}
	}
	return res, nil
}

func (o *other) configOptions(mode string) []map[string]any {
	model := os.Getenv("FAKE_ACP_MODEL")
	if model == "" {
		model = "anthropic/a-model"
	}
	values := []map[string]any{}
	for _, id := range o.modes {
		values = append(values, map[string]any{"value": id, "name": "Its own name for " + id})
	}
	return []map[string]any{
		{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": model, "options": []map[string]any{{"value": model, "name": model}}},
		{"id": "mode", "name": "Session Mode", "category": "mode", "type": "select", "currentValue": mode, "options": values},
	}
}

func (o *other) setMode(sid, mode string) *rpcError {
	c, ok := o.open(sid)
	if !ok || !slices.Contains(o.modes, mode) {
		return errorf(codeInvalidParams, "mode not found: %s", mode)
	}
	c.Mode = mode
	o.save(c)
	switch {
	case o.toldModes:
		o.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "[MODE_UPDATE] " + mode}})
	case !o.optionModes:
		o.update(sid, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": mode})
	}
	return nil
}

func (o *other) update(sid string, u map[string]any) { o.a.notify(sid, u) }

// say sends a text as one chunk of the message id.
func (o *other) say(sid, kind, id, text string) {
	u := map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}}
	if o.messageIDs {
		u["messageId"] = id
	}
	o.update(sid, u)
}

func textContent(text string) []map[string]any {
	return []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": text}}}
}

func (o *other) prompt(m rpcMessage) *rpcError {
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type, Text, URI string
			Annotations     struct{ Audience []string }
		}
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return errorf(codeInvalidParams, "%v", err)
	}
	var texts, visible []string
	for _, b := range p.Prompt {
		text := b.Text
		switch b.Type {
		case "text":
		case "resource_link":
			text = "link:" + b.URI
		default:
			text = "[" + b.Type + "]"
		}
		texts = append(texts, text)
		if !slices.Equal(b.Annotations.Audience, []string{"assistant"}) { // no part of what the user typed, so of no command
			visible = append(visible, text)
		}
	}
	all := strings.Join(texts, "\n")
	o.a.mu.Lock()
	defer o.a.mu.Unlock()
	s := o.a.sessions[p.SessionID]
	if s == nil || s.cancel != nil {
		return errorf(codeInvalidParams, "no such session, or a prompt runs: %s", p.SessionID)
	}
	if name, ok := strings.CutPrefix(strings.TrimSpace(strings.Join(visible, "\n")), "/"); ok && o.commands {
		if raw, err := os.ReadFile(filepath.Join(s.cwd, ".fake", "commands", strings.Fields(name + " -")[0])); err == nil {
			o.a.turns.Add(1)
			go func() {
				defer o.a.turns.Done()
				o.a.send(rpcOut{JSONRPC: "2.0", ID: m.ID, Result: map[string]any{"stopReason": "end_turn"}})
				_ = os.WriteFile(filepath.Join(s.cwd, "command-ran"), raw, 0o600)
				o.say(s.id, "agent_message_chunk", randomID("msg_"), "the command ran")
			}()
			return nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	o.a.turns.Add(1)
	go o.turn(ctx, m.ID, s, all, texts[max(0, len(texts)-1):])
	return nil
}

// otherTurn is one reply.
type otherTurn struct {
	*other
	ctx  context.Context
	s    *session
	msg  string // the id of the message it writes
	fail *rpcError
	late []string // said after the reply
}

func (o *other) turn(ctx context.Context, id json.RawMessage, s *session, all string, last []string) {
	defer o.a.turns.Done()
	t := &otherTurn{other: o, ctx: ctx, s: s}
	t.keep("user", randomID("msg_"), all)
	ran := false
	for _, line := range strings.Split(strings.Join(last, ""), "\n") {
		cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "fake:")
		if !ok || ctx.Err() != nil {
			continue
		}
		if ran = true; !t.run(cmd) {
			return // crash or hang: no answer
		}
	}
	if !ran {
		t.write("agent_message_chunk", "Done.")
	}
	stop := "end_turn"
	if ctx.Err() != nil {
		stop = "cancelled"
	}
	o.a.mu.Lock()
	s.cancel = nil
	o.a.mu.Unlock()
	if t.fail != nil {
		o.a.send(rpcOut{JSONRPC: "2.0", ID: id, Error: t.fail})
		return
	}
	o.update(s.id, map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 200000})
	o.a.send(rpcOut{JSONRPC: "2.0", ID: id, Result: map[string]any{"stopReason": stop}})
	for _, text := range t.late {
		t.msg = ""
		t.write("agent_message_chunk", text)
	}
}

// keep adds to the agent's own store.
func (t *otherTurn) keep(who, id, text string) {
	if c, ok := t.open(t.s.id); ok {
		c.Said = append(c.Said, said{Who: who, ID: id, Text: text})
		t.save(c)
	}
}

// write says text word by word, as part of the message that the reply is at.
func (t *otherTurn) write(kind, text string) {
	if t.msg == "" {
		t.msg = randomID("msg_")
	}
	for _, w := range strings.SplitAfter(text, " ") {
		t.say(t.s.id, kind, t.msg, w)
	}
	if kind == "agent_message_chunk" {
		t.keep("agent", t.msg, text)
	}
}

func (t *otherTurn) run(cmd string) bool {
	name, arg, _ := strings.Cut(cmd, " ")
	first, rest, _ := strings.Cut(arg, " ")
	switch name {
	case "echo":
		t.write("agent_message_chunk", arg)
	case "think":
		t.write("agent_thought_chunk", arg)
	case "as": // says a text under an id of the test's choice
		t.msg = first
		t.write("agent_message_chunk", rest)
		t.msg = ""
	case "stream":
		n, _ := strconv.Atoi(first)
		ms, _ := strconv.Atoi(rest)
		for i := 1; i <= n && t.ctx.Err() == nil; i++ {
			t.write("agent_message_chunk", fmt.Sprintf("chunk %d ", i))
			sleep(t.ctx, ms)
		}
	case "sleep":
		ms, _ := strconv.Atoi(arg)
		sleep(t.ctx, ms)
	case "late":
		t.late = append(t.late, arg)
	case "context": // what the model gets: the whole chat
		c, _ := t.open(t.s.id)
		raw, _ := json.Marshal(c.Said)
		t.write("agent_message_chunk", "context "+string(raw))
	case "env":
		t.write("agent_message_chunk", arg+"="+os.Getenv(arg))
	case "write", "read", "permission":
		t.tool(name, first, rest)
	case "work":
		if !work(t.ctx, arg, t.s.id, t.s.cwd, t.s.mode, func(rel, text string, write func() (string, bool, any)) {
			_, _, _ = write()
			t.tool("write", rel, text)
		}) {
			t.write("agent_message_chunk", workNeeds)
		}
	case "elicit":
		res, _ := t.a.request(t.ctx, "elicitation/create", map[string]any{"sessionId": t.s.id, "mode": "form", "message": "fake elicitation", "requestedSchema": json.RawMessage(arg)})
		t.write("agent_message_chunk", "elicitation: "+string(res))
	case "plan":
		entries := []map[string]any{}
		for _, item := range strings.Split(arg, ";") {
			entries = append(entries, map[string]any{"content": strings.TrimSpace(item), "priority": "medium", "status": "pending"})
		}
		t.update(t.s.id, map[string]any{"sessionUpdate": "plan", "entries": entries})
	case "title":
		t.update(t.s.id, map[string]any{"sessionUpdate": "session_info_update", "title": arg})
	case "notice":
		t.update(t.s.id, map[string]any{"sessionUpdate": "notice", "severity": "info", "title": arg})
	case "retry": // a request failed with this error, "" once one got through
		var retry any
		if arg != "" {
			retry = map[string]any{"attempt": 1, "nextRetryAt": "2026-12-21T14:02:00.000Z", "error": map[string]any{"type": "provider.rate-limit", "message": arg}}
		}
		t.update(t.s.id, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"opencode/retry": retry}})
	case "compact":
		id := randomID("msg_")
		t.update(t.s.id, map[string]any{"sessionUpdate": "compaction_update", "compactionId": id, "status": "in_progress"})
		t.update(t.s.id, map[string]any{"sessionUpdate": "compaction_update", "compactionId": id, "status": "completed",
			"summary": []map[string]any{{"type": "text", "text": "Summary: fake compaction."}}})
	case "mode": // goes to a mode by itself
		t.a.mu.Lock()
		t.s.mode = arg
		t.a.mu.Unlock()
		if t.optionModes {
			t.update(t.s.id, map[string]any{"sessionUpdate": "config_option_update", "configOptions": t.configOptions(arg)})
			break
		}
		_ = t.setMode(t.s.id, arg)
	case "fail":
		code, _ := strconv.Atoi(first)
		t.fail = errorf(code, "%s", rest)
	case "crash":
		t.a.exit <- 1
		return false
	case "hang":
		t.a.mu.Lock()
		t.a.hung = true
		t.a.mu.Unlock()
		return false
	default:
		t.write("agent_message_chunk", "unknown fake command: "+name)
	}
	return true
}

// tool is one tool call in the shape this agent reports it: write <rel> <text>, read <rel>, or a command that needs a
// permission.
func (t *otherTurn) tool(name, rel, text string) {
	t.msg = "" // what it says next is another message
	id, path := randomID("call_"), filepath.Join(t.s.cwd, filepath.FromSlash(rel))
	kind := map[string]string{"write": "edit", "read": "read", "permission": "execute"}[name]
	call := map[string]any{"toolCallId": id, "kind": kind, "title": rel, "status": "in_progress", "locations": []map[string]any{{"path": path}},
		"rawInput": map[string]any{"path": path, "content": text}}
	switch name {
	case "permission":
		call["title"], call["rawInput"], call["locations"] = "echo fake", map[string]any{"command": "echo fake", "cwd": t.s.cwd}, []map[string]any{{"path": t.s.cwd}}
	case "read":
		call["rawInput"] = map[string]any{"path": path}
	}
	send := func(update string, u map[string]any) {
		u["sessionUpdate"], u["toolCallId"] = update, id
		t.update(t.s.id, u)
	}
	if t.messageIDs { // first the name alone, then the input
		send("tool_call", map[string]any{"title": name, "kind": kind, "status": "pending", "locations": []any{}, "rawInput": map[string]any{}})
		send("tool_call_update", call)
	} else if name != "permission" || !t.asksFirst {
		delete(call, "rawInput")
		send("tool_call", call)
	}
	result, failed := "ok", false
	switch name {
	case "write":
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			result, failed = err.Error(), true
		}
	case "read":
		raw, err := os.ReadFile(path)
		if result = string(raw); err != nil {
			result, failed = err.Error(), true
		}
	case "permission":
		res, _ := t.a.request(t.ctx, "session/request_permission", map[string]any{"sessionId": t.s.id,
			"toolCall": map[string]any{"toolCallId": id, "title": "echo fake", "kind": kind, "status": "pending"},
			"options":  []map[string]any{{"optionId": t.allow, "name": "Allow once", "kind": "allow_once"}, {"optionId": t.reject, "name": "Reject", "kind": "reject_once"}}})
		var answer struct{ Outcome struct{ OptionID string } }
		_ = json.Unmarshal(res, &answer)
		result, failed = "permission: "+string(res), answer.Outcome.OptionID != t.allow
	}
	end := map[string]any{"status": "completed", "content": textContent(result)}
	if failed {
		end["status"] = "failed"
	}
	send("tool_call_update", end)
	t.keep("tool", id, result)
	if t.speaksForUser {
		t.keep("user", "", "[Function Response: "+name+"]")
	}
}
