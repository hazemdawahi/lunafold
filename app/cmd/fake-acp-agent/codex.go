package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Codex behind codex-acp (agents.md §8.11). It has the JSON-RPC code of the other fake and nothing else of it. What it answers,
// writes and locks is what Codex 0.171.0 and codex-acp 2.16.1 did in runs with a scripted model, and codex_test.go runs the
// same cases against it and, every night, against the published programs. Names and formats stand here once more on
// purpose: taken from the adapter, a wrong one would pass twice.
//
// The commands of a prompt are the fake: lines of its last text block, so a conversation handed over in front of it is read
// and not run. Beside those of §6:
//
//	fake:run <command>     a shell command; a Stop lets it run on
//	fake:leave <command>   the same, and the reply goes on at once: a dev server
//	fake:think <text>      reasoning
//	fake:retry             the connection to the model breaks once
//	fake:fail <status> <text>   the model refuses the request; 401 is a sign-in that no longer works
//
// It is signed in when auth.json is there, or a key with the request to use it, or a model provider of the home's own.
// <CODEX_HOME>/fake.json changes the rest (codexOptions): a machine passes no variable of a test on to its agent.

// codexOptions are what a test sets in fake.json.
type codexOptions struct {
	Version   string // the version it says it is
	Mode      string // the mode that a new session starts in
	Legacy    bool   // it writes the older form of a session file
	NoSandbox bool   // its sandbox does not start
}

type codex struct {
	*agent
	codexOptions
	home   string
	client string                // the program its session files name as their maker
	source string                // and where that ran; "" is codex-acp
	chats  map[string]*codexChat // read's goroutine only
	life   context.Context       // done when the process ends, and with it what still runs
	die    context.CancelFunc
	rest   sync.WaitGroup // commands: they can outlive a reply
}

// codexChat is a session that this process has open.
type codexChat struct {
	*session
	codexPolicy        // of the next turn; read's goroutine only
	ran         string // the sandbox of the last prompt's turn, or of the file
	c           *codex
	path        string     // of its file; "" when Codex knows the session and its file is gone
	lock        *os.File   // held until the process or the session ends
	legacy      bool       // its file has the older form
	busy        sync.Mutex // one turn at a time: a goal starts them by itself

	mu   sync.Mutex
	file *os.File // nil until something is written. It stays open: Codex does not see a file that replaces it
	next int      // the number of the next line
}

// codexPolicy is what a turn runs with. Its line in the file holds these, not the mode.
type codexPolicy struct{ approval, reviewer, sandbox string }

type codexMode struct {
	id, name string
	codexPolicy
}

var codexModes = []codexMode{
	{"read-only", "Read-only", codexPolicy{"on-request", "user", "read-only"}},
	{"workspace-write", "Workspace access", codexPolicy{"on-request", "user", "workspace-write"}},
	{"agent", "Auto review", codexPolicy{"on-request", "auto_review", "workspace-write"}},
	{"agent-full-access", "Full access", codexPolicy{"never", "user", "danger-full-access"}},
}

// reported is the mode that codex-acp names: it goes by the sandbox, so a session that never asks can be "workspace-write".
func (p codexPolicy) reported() string {
	for _, m := range codexModes {
		if m.sandbox == p.sandbox && (m.sandbox != "workspace-write" || m.reviewer == p.reviewer) {
			return m.id
		}
	}
	return "agent"
}

// codexPolicyOf is what a mode sets; ok is false for a mode that Codex does not have.
func codexPolicyOf(mode string) (p codexPolicy, ok bool) {
	i := slices.IndexFunc(codexModes, func(m codexMode) bool { return m.id == mode })
	if i < 0 {
		return p, false
	}
	return codexModes[i].codexPolicy, true
}

func runCodex(args []string) int {
	c := &codex{home: os.Getenv("CODEX_HOME"), chats: map[string]*codexChat{}}
	if c.home == "" {
		c.home = filepath.Join(os.Getenv("HOME"), ".codex")
	}
	var err error
	if c.codexOptions, err = codexOptionsOf(c.home); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(args) > 0 {
		return c.command(args)
	}
	c.life, c.die = context.WithCancel(context.Background())
	answers, w := io.Pipe()
	c.agent = newAgent(answers, os.Stdout, os.Getenv)
	go c.read(os.Stdin, w)
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() {
		<-term
		if c.silent() {
			os.Exit(143)
		}
		w.Close() // as when its input closes
	}()
	code := c.serve()
	c.die()
	c.rest.Wait()
	for _, s := range c.chats {
		c.close(s)
	}
	return code
}

// codexOptionsOf are the options in a home's fake.json, and the defaults of the others.
func codexOptionsOf(home string) (o codexOptions, err error) {
	if raw, no := os.ReadFile(filepath.Join(home, "fake.json")); no == nil {
		if err = json.Unmarshal(raw, &o); err != nil {
			return o, fmt.Errorf("fake.json: %w", err)
		}
	}
	o.Version, o.Mode = cmp.Or(o.Version, "0.171.0"), cmp.Or(o.Mode, "agent")
	return o, nil
}

// command is what `codex <args>` does in a shell.
func (c *codex) command(args []string) int {
	switch {
	case slices.Equal(args, []string{"--version"}):
		fmt.Println("codex-cli " + c.Version)
		return 0
	case slices.Equal(args, []string{"login", "status"}): // on stderr, and it shows a part of a key
		var auth struct {
			Mode string `json:"auth_mode"`
			Key  string `json:"OPENAI_API_KEY"`
		}
		raw, err := os.ReadFile(filepath.Join(c.home, "auth.json"))
		switch {
		case err != nil:
			fmt.Fprintln(os.Stderr, "Not logged in")
			return 1
		case json.Unmarshal(raw, &auth) != nil:
			fmt.Fprintln(os.Stderr, "Error checking login status: expected value at line 1 column 1")
			return 1
		case auth.Mode == "apikey":
			fmt.Fprintf(os.Stderr, "API key configured - %.8s***%s\nAuthentication is checked when you send a request.\n", auth.Key, auth.Key[max(0, len(auth.Key)-5):])
		default:
			fmt.Fprintln(os.Stderr, "Logged in using ChatGPT")
		}
		return 0
	case args[0] == "sandbox" && slices.Index(args, "--") > 0 && args[len(args)-1] != "--": // -P <profile> may stand before the --
		if c.NoSandbox {
			fmt.Fprintln(os.Stderr, "bwrap: No permissions to create a new namespace, likely because the kernel does not allow non-privileged user namespaces.")
			return 1
		}
		run := args[slices.Index(args, "--")+1:]
		cmd := exec.Command(run[0], run[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); cmd.ProcessState == nil {
			fmt.Fprintln(os.Stderr, err)
			return 101
		}
		return cmd.ProcessState.ExitCode()
	}
	fmt.Fprintf(os.Stderr, "error: unrecognized arguments %q\n", args)
	return 2
}

// codexError is an error with the data that codex-acp puts into it.
type codexError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// codexInternal is how Codex's own errors come over ACP v1: the text that matters is in the details.
func codexInternal(details string) *codexError {
	return &codexError{codeInternalError, "Internal error", map[string]any{"details": details}}
}

type codexParams struct {
	SessionID  string  `json:"sessionId"`
	Cwd        *string `json:"cwd"`
	ModeID     string  `json:"modeId"`
	Title      string  `json:"title"`
	ClientInfo struct{ Name string }
	Prompt     []codexBlock `json:"prompt"`
}

type codexBlock struct{ Type, Text, Data, MimeType string }

// read takes the client's messages. The answers to the agent's own questions go on to the JSON-RPC code of the other fake.
func (c *codex) read(in io.Reader, answers *io.PipeWriter) {
	defer answers.Close()
	r := bufio.NewReaderSize(in, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		var m rpcMessage
		if json.Unmarshal(line, &m) != nil || m.Method == "" {
			_, _ = answers.Write(line)
		} else if !c.silent() {
			c.take(m)
		}
		if err != nil {
			return
		}
	}
}

// silent is true after fake:hang.
func (c *codex) silent() bool {
	c.agent.mu.Lock()
	defer c.agent.mu.Unlock()
	return c.hung
}

func (c *codex) take(m rpcMessage) {
	var p codexParams
	_ = json.Unmarshal(m.Params, &p)
	switch {
	case m.Method == "session/cancel":
		c.cancelTurn(p.SessionID)
	case len(m.ID) == 0:
	case m.Method == "session/prompt":
		if err := c.prompt(m.ID, p); err != nil {
			c.answer(m.ID, nil, err)
		}
	default:
		res, err := c.call(m.Method, p)
		c.answer(m.ID, res, err)
		if s := c.chats[p.SessionID]; err == nil && (m.Method == "session/new" || m.Method == "session/resume") {
			if s == nil { // a new one: its id is in the answer
				s = c.chats[res.(map[string]any)["sessionId"].(string)]
			}
			c.notify(s.id, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": codexCommands})
		}
	}
}

func (c *codex) answer(id json.RawMessage, result any, err *codexError) {
	if err == nil {
		c.send(rpcOut{JSONRPC: "2.0", ID: id, Result: result})
		return
	}
	raw, _ := contract.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": err})
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, _ = c.out.Write(append(raw, '\n'))
}

var codexCommands = func() (out []map[string]any) {
	for _, name := range []string{"plan", "mcp", "skills", "status", "review", "review-branch", "review-commit", "compact", "goal", "rename", "logout"} {
		out = append(out, map[string]any{"name": name, "description": "Codex's " + name, "input": nil})
	}
	return out
}()

func (c *codex) call(method string, p codexParams) (any, *codexError) {
	if p.Cwd != nil && !filepath.IsAbs(*p.Cwd) {
		return nil, &codexError{codeInvalidParams, "Invalid params: cwd must be an absolute path", nil}
	}
	switch method {
	case "initialize":
		c.client = p.ClientInfo.Name
		has := map[string]any{}
		return map[string]any{"protocolVersion": contract.AcpProtocolVersion,
			"agentInfo": map[string]any{"name": "@agentclientprotocol/codex-acp", "title": "Codex", "version": "2.16.1"},
			"agentCapabilities": map[string]any{"promptCapabilities": map[string]any{"image": true, "embeddedContext": true},
				"sessionCapabilities": map[string]any{"resume": has, "close": has, "title": has}}}, nil
	case "session/new", "session/resume":
		if p.Cwd == nil {
			return nil, &codexError{codeInvalidParams, "Invalid params", nil}
		}
		if !c.signedIn() {
			return nil, &codexError{-32000, "Authentication required", nil}
		}
		if method == "session/new" {
			return c.start(*p.Cwd)
		}
		return c.resume(p.SessionID, *p.Cwd)
	}
	s := c.chats[p.SessionID]
	if s == nil {
		return nil, codexUnknown(p.SessionID)
	}
	switch method {
	case "session/set_mode":
		policy, ok := codexPolicyOf(p.ModeID)
		if !ok {
			return nil, &codexError{codeInvalidParams, "Invalid params", nil}
		}
		s.codexPolicy = policy
		c.notify(s.id, map[string]any{"sessionUpdate": "config_option_update", "configOptions": []map[string]any{
			{"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": p.ModeID}}})
		return map[string]any{}, nil
	case "session/set_title":
		c.name(s, p.Title)
		return map[string]any{"title": p.Title}, nil
	case "session/close":
		c.cancelTurn(s.id)
		s.busy.Lock() // its end is in the file first
		defer s.busy.Unlock()
		c.close(s)
		return map[string]any{}, nil
	}
	return nil, &codexError{codeMethodNotFound, `"Method not found": ` + method, map[string]any{"method": method}}
}

func codexUnknown(id string) *codexError {
	return &codexError{codeNotFound, "Session " + id + " not found", map[string]any{"sessionId": id}}
}

func (c *codex) signedIn() bool {
	auth := filepath.Join(c.home, "auth.json")
	if key := os.Getenv("CODEX_API_KEY"); key != "" && strings.Contains(os.Getenv("DEFAULT_AUTH_REQUEST"), `"api-key"`) {
		raw, _ := contract.Marshal(map[string]any{"auth_mode": "apikey", "OPENAI_API_KEY": key})
		_ = os.WriteFile(auth, raw, 0o600) // codex-acp stores the key it gets, over what is there
	}
	conf, _ := os.ReadFile(filepath.Join(c.home, "config.toml"))
	return exists(auth) || bytes.Contains(conf, []byte("\nmodel_provider = "))
}

// known is a file with the place where Codex saw the session's file last. Codex has that in its database, and once it is there it
// looks nowhere else.
func (c *codex) known(id string) string { return filepath.Join(c.home, "fake-state", id) }

func (c *codex) start(cwd string) (any, *codexError) {
	now := time.Now() // the name has the local time
	id := uuidV7(now)
	policy, _ := codexPolicyOf(c.Mode)
	s := &codexChat{c: c, session: &session{id: id, cwd: cwd, live: true}, codexPolicy: policy, ran: policy.sandbox, legacy: c.Legacy,
		path: filepath.Join(c.home, "sessions", now.Format("2006/01/02"), "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")}
	if err := c.open(s); err != nil {
		return nil, err
	}
	return map[string]any{"sessionId": id, "modes": s.modes()}, nil
}

// uuidV7 is an id that holds its time.
func uuidV7(t time.Time) string {
	ms := fmt.Sprintf("%012x", t.UnixMilli())
	return ms[:8] + "-" + ms[8:] + "-7" + uuidV4()[15:]
}

func (s *codexChat) modes() map[string]any {
	list := []map[string]any{}
	for _, m := range codexModes {
		list = append(list, map[string]any{"id": m.id, "name": m.name})
	}
	return map[string]any{"currentModeId": s.reported(), "availableModes": list}
}

func (c *codex) resume(id, cwd string) (any, *codexError) {
	if s := c.chats[id]; s != nil {
		return map[string]any{"modes": s.modes()}, nil
	}
	if !sessionIDRe.MatchString(id) {
		return nil, codexInternal("invalid session id: " + id)
	}
	path := ""
	if raw, err := os.ReadFile(c.known(id)); err == nil {
		path = string(raw)
	} else if found, _ := filepath.Glob(filepath.Join(c.home, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl")); len(found) > 0 {
		path = found[0]
	} else {
		return nil, codexInternal("no rollout found for thread id " + id)
	}
	policy, _ := codexPolicyOf("agent")
	s := &codexChat{c: c, session: &session{id: id, cwd: cwd, live: true}, codexPolicy: policy, path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		s.path = "" // the resume says OK, and the prompt fails
	}
	if err := c.open(s); err != nil {
		return nil, err
	}
	if s.path == "" {
		return map[string]any{"modes": s.modes()}, nil
	}
	s.legacy = true
	for line := range bytes.Lines(raw) {
		var l struct {
			Ordinal *int
			Type    string
			Payload struct {
				Approval string                `json:"approval_policy"`
				Reviewer string                `json:"approvals_reviewer"`
				Sandbox  struct{ Type string } `json:"sandbox_policy"`
			}
		}
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if l.Ordinal != nil {
			s.legacy, s.next = false, *l.Ordinal+1
		}
		if p := l.Payload; l.Type == "turn_context" {
			s.codexPolicy, s.ran = codexPolicy{p.Approval, p.Reviewer, p.Sandbox.Type}, p.Sandbox.Type
		}
	}
	if s.file, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644); err != nil {
		return nil, codexInternal(err.Error())
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		_, _ = s.file.WriteString("\n") // half a line stays, with an end
	}
	return map[string]any{"modes": s.modes()}, nil
}

// open takes the session's lock, as every Codex does: first the one for all sessions, shared, for at most 30 s, tried every 50 ms.
// The first time in a process it tries that one alone, and then clears up the lock files that nobody holds.
func (c *codex) open(s *codexChat) *codexError {
	dir := filepath.Join(c.home, "thread-writer-locks")
	all, err := lockFile(dir, ".coordination.lock")
	if err != nil {
		return codexInternal(err.Error())
	}
	defer all.Close()
	alone := false
	if len(c.chats) == 0 {
		alone, _ = tryLock(all, true)
	}
	for end := time.Now().Add(30 * time.Second); !alone; time.Sleep(50 * time.Millisecond) {
		if ok, _ := tryLock(all, false); ok {
			break
		}
		if time.Now().After(end) {
			return codexInternal("timed out waiting for the thread writer coordination lock")
		}
	}
	if alone {
		stale, _ := filepath.Glob(filepath.Join(dir, "????????-*.lock"))
		for _, path := range stale {
			if f, err := os.OpenFile(path, os.O_RDWR, 0); err == nil {
				free, _ := tryLock(f, true)
				f.Close()
				if free {
					_ = os.Remove(path)
				}
			}
		}
	}
	lock, err := lockFile(dir, s.id+".lock")
	if err != nil {
		return codexInternal(err.Error())
	}
	if ok, _ := tryLock(lock, true); !ok {
		lock.Close()
		return &codexError{-32600, "Invalid request: This Codex session is in use by another Codex client (the Codex app, the CLI or an IDE extension). Close the session there or quit that client, then try again.",
			map[string]any{"reason": "thread_active_writer", "threadId": s.id, "details": "thread " + s.id + " already has an active writer"}}
	}
	s.lock = lock
	c.chats[s.id] = s
	c.agent.mu.Lock()
	c.sessions[s.id] = s.session
	c.agent.mu.Unlock()
	if s.path != "" {
		_ = os.MkdirAll(filepath.Dir(c.known(s.id)), 0o755)
		_ = os.WriteFile(c.known(s.id), []byte(s.path), 0o644)
	}
	return nil
}

func lockFile(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE, 0o644)
}

// close lets go of a session. It deletes the lock file only when it can have the lock for all sessions at once.
func (c *codex) close(s *codexChat) {
	delete(c.chats, s.id)
	if s.file != nil {
		s.file.Close()
	} else if s.path != "" {
		_ = os.Remove(c.known(s.id)) // it never had a file
	}
	name := s.lock.Name()
	all, err := lockFile(filepath.Dir(name), ".coordination.lock")
	if err != nil {
		s.lock.Close()
		return
	}
	defer all.Close()
	alone, _ := tryLock(all, true)
	s.lock.Close()
	if alone {
		_ = os.Remove(name)
	}
}

// write adds a line to the session's file. The first one makes the file.
func (s *codexChat) write(typ string, payload any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		_ = os.MkdirAll(filepath.Dir(s.path), 0o755)
		f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fake codex: %v\n", err)
			return
		}
		s.file = f
		history := "paginated"
		if s.legacy {
			history = "legacy"
		}
		s.line("session_meta", map[string]any{"session_id": s.id, "id": s.id, "timestamp": now(), "cwd": s.cwd, "runtime_workspace_roots": []string{s.cwd},
			"originator": s.c.client, "cli_version": s.c.Version, "source": cmp.Or(s.c.source, "vscode"), "model_provider": "openai",
			"base_instructions": map[string]any{"text": strings.Repeat("You are Codex. ", 1200)}, "history_mode": history, "git": map[string]any{}})
	}
	if typ != "" {
		s.line(typ, payload)
	}
}

// line writes one line. Only the newer form has numbers.
func (s *codexChat) line(typ string, payload any) {
	l := struct {
		Timestamp string `json:"timestamp"`
		Ordinal   *int   `json:"ordinal,omitempty"`
		Type      string `json:"type"`
		Payload   any    `json:"payload"`
	}{now(), nil, typ, payload}
	if n := s.next; !s.legacy {
		l.Ordinal, s.next = &n, n+1
	}
	raw, err := contract.Marshal(l)
	if err == nil {
		_, err = s.file.Write(append(raw, '\n'))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake codex: %v\n", err)
	}
}

// name gives the session a title. That alone saves a session that has no prompt yet.
func (c *codex) name(s *codexChat, title string) {
	s.write("", nil)
	raw, _ := contract.Marshal(map[string]string{"id": s.id, "thread_name": title, "updated_at": now()})
	if f, err := os.OpenFile(filepath.Join(c.home, "session_index.jsonl"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644); err == nil {
		_, _ = f.Write(append(raw, '\n'))
		f.Close()
	}
	c.notify(s.id, map[string]any{"sessionUpdate": "session_info_update", "title": title})
}

func (c *codex) prompt(id json.RawMessage, p codexParams) *codexError {
	s := c.chats[p.SessionID]
	if s == nil {
		return codexUnknown(p.SessionID)
	}
	if s.path == "" {
		return codexInternal("thread not found: " + s.id)
	}
	c.agent.mu.Lock()
	defer c.agent.mu.Unlock()
	if s.cancel != nil {
		return codexInternal("a turn is already running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	policy := s.codexPolicy
	c.turns.Add(1)
	go func() {
		defer c.turns.Done()
		s.busy.Lock()
		defer s.busy.Unlock()
		stop, err, answered := c.reply(ctx, s, policy, p.Prompt)
		cancel()
		c.agent.mu.Lock()
		s.cancel = nil
		c.agent.mu.Unlock()
		if answered {
			c.answer(id, map[string]any{"stopReason": stop, "usage": map[string]any{"totalTokens": 105, "inputTokens": 100, "outputTokens": 5}}, err)
		}
	}()
	return nil
}

// reply runs a prompt. answered is false after a crash and a hang.
func (c *codex) reply(ctx context.Context, s *codexChat, policy codexPolicy, blocks []codexBlock) (stop string, err *codexError, answered bool) {
	if len(blocks) > 0 && blocks[0].Type == "text" {
		// a command of codex-acp: a slash with JavaScript's white space around it, in any case
		text := strings.TrimFunc(blocks[0].Text, jsSpace)
		if rest, ok := strings.CutPrefix(text, "/"); ok {
			name, arg := strings.TrimFunc(rest, jsSpace), ""
			if i := strings.IndexFunc(name, jsSpace); i >= 0 {
				name, arg = name[:i], strings.TrimFunc(name[i:], jsSpace)
			}
			if name = strings.ToLower(name); c.own(ctx, s, policy, name, arg) {
				return "end_turn", nil, true
			}
			if name == "review" || name == "review-branch" || name == "review-commit" {
				// codex-acp sends no mode with a review: it runs in the sandbox of the prompt before, and never asks
				policy = codexPolicy{"never", "user", s.ran}
			}
		}
	}
	s.ran = policy.sandbox
	t := s.begin(ctx, policy)
	t.prompt(blocks)
	last := ""
	for _, b := range blocks {
		if b.Type == "text" {
			last = b.Text
		}
	}
	for line := range strings.Lines(last) {
		if step, ok := strings.CutPrefix(strings.TrimSpace(line), "fake:"); ok {
			name, arg, _ := strings.Cut(step, " ")
			if !t.step(name, arg) {
				return "", nil, false
			}
			if t.over() {
				break
			}
		}
	}
	if !t.spoke && !t.over() {
		t.say([]string{"Done."}, 0)
	}
	return t.finish(), t.failed, true
}

func jsSpace(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) }

// own answers the commands of codex-acp itself. What they say has no id and is in no file.
func (c *codex) own(ctx context.Context, s *codexChat, policy codexPolicy, name, arg string) bool {
	say := ""
	switch name {
	case "status":
		say = "**Model:** gpt-6-luna  \n**Directory:** " + s.cwd
	case "skills":
		say = "No skills configured."
	case "mcp":
		say = "No MCP servers configured."
	case "plan":
	case "rename":
		c.name(s, arg)
	case "logout":
		_ = os.Remove(filepath.Join(c.home, "auth.json"))
		say = "Logged out from Codex account."
	case "compact":
		t := s.begin(ctx, policy)
		t.compact(0)
		t.finish()
	case "goal": // it is saved, and with goals off nothing comes of it
		s.write("event_msg", map[string]any{"type": "thread_goal_updated", "threadId": s.id, "goal": map[string]any{"objective": arg, "status": "active"}})
	default:
		return false
	}
	if say != "" {
		c.notify(s.id, map[string]any{"sessionUpdate": "agent_message_chunk", "content": codexText(say)})
	}
	return true
}

func codexText(text string) map[string]any { return map[string]any{"type": "text", "text": text} }

// codexTurn is one reply.
type codexTurn struct {
	*codexChat
	codexPolicy
	ctx    context.Context
	turn   string // its id
	began  time.Time
	spoke  bool        // it has said or done something
	last   string      // its last message
	no     bool        // the owner said no: that ends the reply
	failed *codexError // the model refused the request
}

// over: nothing more of the reply runs.
func (t *codexTurn) over() bool { return t.ctx.Err() != nil || t.no || t.failed != nil }

func (t *codexTurn) live(u map[string]any) { t.c.notify(t.id, u) }

func (t *codexTurn) status(kind string, flags ...string) {
	status := map[string]any{"type": kind}
	if kind == "active" {
		status["activeFlags"] = append([]string{}, flags...)
	}
	t.live(map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"codex": map[string]any{"threadStatus": status}}})
}

func (t *codexTurn) event(kind string, fields map[string]any) {
	fields["type"] = kind
	t.write("event_msg", fields)
}

// history writes a line of the model's own history.
func (t *codexTurn) history(kind string, fields map[string]any) {
	fields["type"] = kind
	t.write("response_item", fields)
}

func (s *codexChat) begin(ctx context.Context, policy codexPolicy) *codexTurn {
	t := &codexTurn{codexChat: s, codexPolicy: policy, ctx: ctx, turn: uuidV7(time.Now()), began: time.Now()}
	t.status("active")
	t.event("task_started", map[string]any{"turn_id": t.turn, "root_turn_id": t.turn, "started_at": t.began.Unix()})
	t.history("message", map[string]any{"id": randomID("msg_"), "role": "user", "content": []map[string]any{
		{"type": "input_text", "text": "<environment_context>\n  <cwd>" + s.cwd + "</cwd>\n</environment_context>"}}})
	t.write("world_state", map[string]any{"full": true, "state": map[string]any{}})
	t.write("turn_context", map[string]any{"turn_id": t.turn, "cwd": s.cwd, "approval_policy": t.approval, "approvals_reviewer": t.reviewer,
		"model": "gpt-6-luna", "sandbox_policy": map[string]any{"type": t.sandbox, "network_access": false}})
	return t
}

func (t *codexTurn) prompt(blocks []codexBlock) {
	var sent, parts []map[string]any
	for _, b := range blocks {
		if b.Type == "image" {
			url := "data:" + b.MimeType + ";base64," + b.Data
			sent = append(sent, map[string]any{"type": "input_image", "image_url": url})
			parts = append(parts, map[string]any{"type": "image", "image_url": url})
			continue
		}
		sent = append(sent, map[string]any{"type": "input_text", "text": b.Text})
		parts = append(parts, map[string]any{"type": "text", "text": b.Text, "text_elements": []any{}})
	}
	t.history("message", map[string]any{"id": "msg_" + uuidV7(time.Now()), "role": "user", "content": sent})
	t.item(map[string]any{"type": "UserMessage", "id": uuidV7(time.Now()), "content": parts})
}

// finish writes the end of the reply, and returns how it ended.
func (t *codexTurn) finish() (stop string) {
	ended := map[string]any{"turn_id": t.turn, "root_turn_id": t.turn, "started_at": t.began.Unix(), "completed_at": time.Now().Unix(), "duration_ms": time.Since(t.began).Milliseconds()}
	t.event("token_count", map[string]any{"info": map[string]any{}, "rate_limits": nil})
	switch {
	case t.failed != nil:
		ended["last_agent_message"], ended["error"] = nil, map[string]any{"message": t.last, "codex_error_info": "other"}
		t.event("task_complete", ended)
	case t.over():
		stop = "cancelled"
		t.history("message", map[string]any{"id": "msg_" + uuidV7(time.Now()), "role": "developer", "content": []map[string]any{
			{"type": "input_text", "text": "<turn_aborted>\nThe previous turn was interrupted on purpose.\n</turn_aborted>"}}})
		ended["reason"] = "interrupted"
		t.event("turn_aborted", ended)
	default:
		stop = "end_turn"
		ended["last_agent_message"] = t.last
		t.event("task_complete", ended)
	}
	t.live(map[string]any{"sessionUpdate": "usage_update", "used": 105, "size": 258400})
	t.status("idle")
	return stop
}

// item writes a finished item. The older form has an event of its own for most kinds, and nothing for a command.
func (t *codexTurn) item(it map[string]any) {
	if !t.legacy {
		ms := time.Now().UnixMilli()
		t.event("item_completed", map[string]any{"thread_id": t.id, "turn_id": t.turn, "item": it, "started_at_ms": ms, "completed_at_ms": ms})
		return
	}
	switch it["type"] {
	case "UserMessage":
		texts, images := []string{}, []any{}
		for _, part := range it["content"].([]map[string]any) {
			if part["type"] == "image" {
				images = append(images, part["image_url"])
			} else {
				texts = append(texts, part["text"].(string))
			}
		}
		t.event("user_message", map[string]any{"message": strings.Join(texts, ""), "images": images, "local_images": []any{}, "text_elements": []any{}})
	case "AgentMessage":
		t.event("agent_message", map[string]any{"message": t.last, "phase": nil, "memory_citation": nil})
	case "Reasoning":
		t.event("agent_reasoning", map[string]any{"text": it["summary_text"].([]string)[0]})
	case "FileChange":
		t.event("patch_apply_end", map[string]any{"call_id": it["id"], "turn_id": t.turn, "stdout": it["stdout"], "stderr": it["stderr"], "success": it["status"] == "completed",
			"changes": it["changes"], "status": it["status"]})
	case "McpToolCall":
		t.event("mcp_tool_call_end", map[string]any{"call_id": it["id"], "turn_id": t.turn, "invocation": map[string]any{"server": it["server"], "tool": it["tool"], "arguments": it["arguments"]},
			"duration": map[string]any{"secs": 0, "nanos": 0}, "result": map[string]any{"Ok": it["result"]}})
	case "ContextCompaction":
		t.event("context_compacted", map[string]any{})
	case "Plan": // an item there too
		t.event("item_completed", map[string]any{"thread_id": t.id, "turn_id": t.turn, "item": it})
	}
}

// say sends a message piece by piece. It is in the file once it is whole: of one that was cut there is nothing.
func (t *codexTurn) say(pieces []string, ms int) {
	id, text := randomID("msg_"), strings.Join(pieces, "")
	t.spoke = true
	for i, piece := range pieces {
		if t.ctx.Err() != nil || i > 0 && ms > 0 && !sleep(t.ctx, ms) {
			return
		}
		t.live(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": id, "content": codexText(piece)})
	}
	t.last = text
	t.item(map[string]any{"type": "AgentMessage", "id": id, "content": []map[string]any{{"type": "Text", "text": text}}})
	t.history("message", map[string]any{"id": id, "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": text}}})
}

// step runs one fake: line; false: the reply is never answered.
func (t *codexTurn) step(name, arg string) bool {
	first, rest, _ := strings.Cut(arg, " ")
	switch name {
	case "echo":
		t.say(strings.SplitAfter(arg, " "), 0)
	case "stream":
		n, _ := strconv.Atoi(first)
		ms, _ := strconv.Atoi(rest)
		pieces := []string{}
		for i := range n {
			pieces = append(pieces, fmt.Sprintf("chunk %d ", i+1))
		}
		t.say(pieces, ms)
	case "think":
		id := randomID("rs_")
		t.live(map[string]any{"sessionUpdate": "agent_thought_chunk", "messageId": id, "content": codexText(arg)})
		t.item(map[string]any{"type": "Reasoning", "id": id, "summary_text": []string{arg}, "raw_content": []any{}})
		t.history("reasoning", map[string]any{"id": id, "summary": []map[string]any{{"type": "summary_text", "text": arg}}, "content": nil})
	case "context":
		raw, _ := contract.Marshal(t.said())
		t.say(strings.SplitAfter("context "+string(raw), " "), 0)
	case "plan": // a proposed plan is one text, and it comes whole
		id, lines := uuidV7(time.Now()), []string{}
		for i, entry := range strings.Split(arg, ";") {
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, strings.TrimSpace(entry)))
		}
		text := strings.Join(lines, "\n")
		t.spoke = true
		t.live(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": id, "content": codexText(text)})
		t.item(map[string]any{"type": "Plan", "id": id, "text": text})
	case "run", "leave":
		t.shell(arg, nil, false, name == "leave")
	case "read":
		t.shell("cat "+arg, map[string]any{"type": "read", "cmd": "cat " + arg, "name": filepath.Base(arg), "path": arg}, false, false)
	case "ls":
		var path any
		if arg != "" {
			path = arg
		}
		script := strings.TrimSpace("ls -1A " + arg)
		t.shell(script, map[string]any{"type": "list_files", "cmd": script, "path": path}, false, false)
	case "rm":
		script := "rm -rf " + arg
		if slices.ContainsFunc(strings.Fields(arg), func(p string) bool { return !filepath.IsLocal(filepath.FromSlash(p)) }) {
			script = "echo path is outside the working directory; false" // a test deletes nothing of ours by mistake
		}
		t.shell(script, nil, t.sandbox == "read-only", false) // there the sandbox refuses it, and the model asks
	case "permission":
		t.shell("echo fake", nil, true, false)
	case "write":
		t.patch(first, rest)
	case "tool":
		t.tool(first, parseInput(rest))
	case "elicit":
		res, _ := t.c.request(t.ctx, "elicitation/create", map[string]any{"sessionId": t.id, "toolCallId": randomID("call_"), "mode": "form",
			"message": "Codex needs your input to continue.", "requestedSchema": json.RawMessage(arg)})
		t.say([]string{"elicitation: " + string(res)}, 0)
	case "compact":
		ms, _ := strconv.Atoi(arg)
		t.compact(ms)
	case "title":
		t.c.name(t.codexChat, arg)
	case "sleep":
		ms, _ := strconv.Atoi(arg)
		sleep(t.ctx, ms)
	case "retry":
		t.live(map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"codex": map[string]any{"error": map[string]any{
			"message": "Reconnecting... 1/5", "codexErrorInfo": map[string]any{"responseStreamDisconnected": map[string]any{"httpStatusCode": nil}},
			"additionalDetails": "stream disconnected before completion", "turnId": t.turn, "willRetry": true}}}})
	case "fail":
		t.last = rest
		t.failed = &codexError{codeInternalError, "Internal error", map[string]any{"message": "Codex turn failed.", "codexErrorInfo": "other"}}
		if first == "401" {
			t.failed = &codexError{-32000, "Authentication required", nil}
			break
		}
		t.live(map[string]any{"sessionUpdate": "agent_message_chunk", "content": codexText(rest + "\n\n")})
	case "truncate":
		n, _ := strconv.Atoi(arg)
		t.truncate(n)
	case "crash":
		t.c.exit <- 1
		return false
	case "hang":
		t.c.agent.mu.Lock()
		t.c.hung = true
		t.c.agent.mu.Unlock()
		return false
	default:
		t.say([]string{"unknown fake command: " + name}, 0)
	}
	return true
}

// ask puts a question to the owner. Codex's third answer ends the reply, and so does a Stop.
func (t *codexTurn) ask(call map[string]any, always string) bool {
	if t.approval == "never" || t.reviewer != "user" { // nobody is asked, or a model is
		return true
	}
	call["status"] = "pending"
	t.status("active", "waitingOnApproval")
	res, _ := t.c.request(t.ctx, "session/request_permission", map[string]any{"sessionId": t.id, "toolCall": call, "options": []map[string]any{
		{"optionId": "allow_once", "name": "Yes, proceed", "kind": "allow_once"},
		{"optionId": always, "name": "Yes, and don't ask again", "kind": "allow_always"},
		{"optionId": "cancel", "name": "No, and tell Codex what to do differently", "kind": "reject_once"}}})
	t.status("active")
	var answer struct{ Outcome struct{ OptionID string } }
	_ = json.Unmarshal(res, &answer)
	t.no = answer.Outcome.OptionID != "allow_once" && answer.Outcome.OptionID != always
	return !t.no
}

// shellCall is the live start of a command, and what Codex makes of its text. reads is that for one that only reads or lists, nil for
// any other.
func (t *codexTurn) shellCall(id, script string, input, reads map[string]any) (call, parsed map[string]any) {
	if reads == nil {
		return map[string]any{"name": "exec_command", "kind": "execute", "title": script, "status": "in_progress", "rawInput": input,
			"content": []map[string]any{{"type": "terminal", "terminalId": id}},
			"_meta":   map[string]any{"terminal_info": map[string]any{"cwd": t.cwd, "terminal_id": id}}}, map[string]any{"type": "unknown", "cmd": script}
	}
	call = map[string]any{"name": "exec_command", "kind": "read", "title": "List files", "status": "in_progress"}
	if path, _ := reads["path"].(string); path != "" && reads["type"] == "read" { // a file with its whole path, a folder as it was typed
		path = filepath.Join(t.cwd, path)
		call["title"], call["locations"] = "Read file '"+path+"'", []map[string]any{{"path": path}}
	} else if path != "" {
		call["title"] = "List files in '" + path + "'"
	}
	return call, reads
}

// shell runs a command. A Stop lets it run on, and its line comes when it has ended: after turn_aborted, or after replies that came
// later when the reply left it running (leave).
func (t *codexTurn) shell(script string, reads map[string]any, ask, leave bool) {
	t.spoke = true
	id := randomID("call_")
	send := func(kind string, u map[string]any) {
		u["sessionUpdate"], u["toolCallId"] = kind, id
		t.live(u)
	}
	ended := func(status string, code any) {
		send("tool_call_update", map[string]any{"status": status, "_meta": map[string]any{"terminal_exit": map[string]any{"exit_code": code, "signal": nil, "terminal_id": id}}})
	}
	output := func(text string) {
		t.history("function_call_output", map[string]any{"id": randomID("fco_"), "call_id": id, "output": "Wall time: 0.1 seconds\n" + text})
	}
	args, _ := contract.Marshal(map[string]any{"cmd": script})
	t.history("function_call", map[string]any{"id": randomID("fc_"), "call_id": id, "name": "exec_command", "arguments": string(args)})
	input := map[string]any{"command": "/bin/sh -c '" + strings.ReplaceAll(script, "'", `'\''`) + "'", "cwd": t.cwd}
	call, parsed := t.shellCall(id, script, input, reads)
	send("tool_call", call)
	it := map[string]any{"type": "CommandExecution", "id": id, "command": []string{"/bin/sh", "-c", script}, "cwd": codexAddress(t.cwd), "parsed_cmd": []any{parsed},
		"source": "unified_exec_startup"}
	if ask && !t.ask(map[string]any{"toolCallId": id, "title": script, "kind": "execute", "rawInput": input}, "accept_execpolicy_amendment") {
		ended("failed", nil)
		if t.c.Version >= "0.178" { // before, the file had nothing of it
			it["source"], it["status"] = "agent", "declined"
			t.item(it)
		}
		output("aborted by user")
		return
	}
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = t.cwd
	ownGroup(cmd)
	written := &codexOutput{live: func(piece string) {
		send("tool_call_update", map[string]any{"_meta": map[string]any{"terminal_output_delta": map[string]any{"data": piece, "terminal_id": id}}})
	}}
	cmd.Stdout, cmd.Stderr = written, written
	if err := cmd.Start(); err != nil {
		ended("failed", nil)
		output(err.Error())
		return
	}
	done := make(chan int, 1) // its exit status, once its line is in the file
	t.c.rest.Add(1)
	go func() {
		defer t.c.rest.Done()
		exited := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(exited)
		}()
		status, code := "failed", -1
		select {
		case <-exited:
			if code = cmd.ProcessState.ExitCode(); code == 0 {
				status = "completed"
			}
		case <-t.c.life.Done(): // Codex ends, and its commands with it
			killGroup(cmd)
			<-exited
		}
		it["status"], it["process_id"], it["aggregated_output"], it["exit_code"] = status, strconv.Itoa(cmd.Process.Pid), written.text(), code
		t.item(it)
		ended(status, code)
		done <- code
	}()
	if leave {
		sleep(t.ctx, 100)
		output(fmt.Sprintf("Process running with session ID %d\nOutput:\n%s", cmd.Process.Pid, written.text()))
		return
	}
	select {
	case code := <-done:
		output(fmt.Sprintf("Process exited with code %d\nOutput:\n%s", code, written.text()))
	case <-t.ctx.Done():
		output("aborted by user")
	}
}

// codexAddress is how Codex writes a command's folder: a space or an ü in it is %20 or %C3%BC, and a bracket stays.
func codexAddress(path string) string {
	var b strings.Builder
	for _, ch := range []byte(filepath.ToSlash(path)) {
		if ch >= 0x80 || strings.IndexByte(" \"#%<>?\\`{}", ch) >= 0 || ch < ' ' {
			fmt.Fprintf(&b, "%%%02X", ch)
		} else {
			b.WriteByte(ch)
		}
	}
	return "file://" + b.String()
}

// codexOutput is what a command has written so far.
type codexOutput struct {
	mu   sync.Mutex
	all  []byte
	live func(piece string)
}

func (o *codexOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	o.all = append(o.all, p...)
	o.mu.Unlock()
	o.live(string(p))
	return len(p), nil
}

func (o *codexOutput) text() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.all)
}

// patch writes a file, a line of text. In Read-only it asks before each edit, else before one outside the folder. After a "No"
// there is no live end of the call, and nothing of it in the file.
func (t *codexTurn) patch(rel, text string) {
	t.spoke = true
	id, path := randomID("call_"), filepath.Join(t.cwd, filepath.FromSlash(rel))
	where := []map[string]any{{"path": path}}
	t.history("custom_tool_call", map[string]any{"id": randomID("ct_"), "call_id": id, "name": "apply_patch", "input": "*** Begin Patch\n*** Add File: " + rel + "\n+" + text + "\n*** End Patch\n"})
	output := func(text string) {
		t.history("custom_tool_call_output", map[string]any{"id": randomID("ctco_"), "call_id": id, "output": text})
	}
	t.live(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": "edit", "title": "Editing files", "status": "in_progress", "locations": where,
		"content": []map[string]any{{"type": "diff", "oldText": nil, "newText": text + "\n", "path": path, "_meta": map[string]any{"kind": "add"}}}})
	if (t.sandbox == "read-only" || !filepath.IsLocal(filepath.FromSlash(rel))) &&
		!t.ask(map[string]any{"toolCallId": id, "title": "Edit files", "kind": "edit", "locations": where}, "allow_for_session") {
		output("aborted by user after 0.1s")
		return
	}
	it := map[string]any{"type": "FileChange", "id": id, "changes": map[string]any{path: map[string]any{"type": "add", "content": text + "\n"}}, "status": "completed",
		"stdout": "Success. Updated the following files:\nA " + rel + "\n", "stderr": ""}
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		err = os.WriteFile(path, []byte(text+"\n"), 0o644)
	}
	code := 0
	if err != nil {
		code, it["status"], it["stdout"], it["stderr"] = 1, "failed", "", err.Error()
	}
	t.item(it)
	t.live(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": it["status"]})
	output(fmt.Sprintf("Exit code: %d\nWall time: 0.1 seconds\nOutput:\n%s%s", code, it["stdout"], it["stderr"]))
}

// tool is a call of a server "fake" that always says ok.
func (t *codexTurn) tool(name string, args map[string]any) {
	t.spoke = true
	id := randomID("call_")
	said := map[string]any{"content": []map[string]any{codexText("ok")}, "isError": false}
	input := map[string]any{"server": "fake", "tool": name, "arguments": args}
	raw, _ := contract.Marshal(args)
	t.history("function_call", map[string]any{"id": randomID("fc_"), "call_id": id, "name": name, "namespace": "mcp__fake", "arguments": string(raw)})
	t.live(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": "execute", "title": "fake: " + name, "status": "in_progress", "rawInput": input,
		"_meta": map[string]any{"is_mcp_tool_call": true}})
	t.item(map[string]any{"type": "McpToolCall", "id": id, "server": "fake", "tool": name, "arguments": args, "status": "completed", "result": said})
	t.live(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed", "rawOutput": map[string]any{"result": said, "error": nil}})
	t.history("function_call_output", map[string]any{"id": randomID("fco_"), "call_id": id, "output": "ok"})
}

// compact leaves only what the owner said in the model's history. The file keeps the lines before it, and no summary that can be
// read. One that was cut is in no file.
func (t *codexTurn) compact(ms int) {
	t.spoke = true
	id := uuidV7(time.Now())
	t.live(map[string]any{"sessionUpdate": "compaction_update", "compactionId": id, "status": "in_progress"})
	if ms > 0 && !sleep(t.ctx, ms) {
		return
	}
	kept := []map[string]any{}
	for _, m := range t.said() {
		if m["who"] == "user" {
			kept = append(kept, map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": m["text"]}}})
		}
	}
	t.write("compacted", map[string]any{"message": "", "replacement_history": kept})
	t.item(map[string]any{"type": "ContextCompaction", "id": id})
	t.live(map[string]any{"sessionUpdate": "compaction_update", "compactionId": id, "status": "completed"})
}

// said is what the model gets: who said what, oldest first.
func (s *codexChat) said() []map[string]string {
	type entry struct {
		Type, Role, Output string
		Content            []struct{ Text string }
	}
	raw, _ := os.ReadFile(s.path)
	out := []map[string]string{}
	add := func(e entry) {
		text := e.Output
		for _, part := range e.Content {
			text += part.Text
		}
		switch {
		case e.Type == "message" && e.Role != "developer" && !strings.HasPrefix(text, "<environment_context>"):
			out = append(out, map[string]string{"who": e.Role, "text": text})
		case strings.HasSuffix(e.Type, "_call_output"):
			out = append(out, map[string]string{"who": "tool", "text": text})
		}
	}
	for line := range bytes.Lines(raw) {
		var l struct {
			Type    string
			Payload struct {
				entry
				Kept []entry `json:"replacement_history"`
			}
		}
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		switch l.Type {
		case "response_item":
			add(l.Payload.entry)
		case "compacted":
			out = out[:0]
			for _, e := range l.Payload.Kept {
				add(e)
			}
		}
	}
	return out
}

// truncate removes the last n lines of the file.
func (s *codexChat) truncate(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := os.ReadFile(s.path)
	for ; n > 0 && len(raw) > 0; n-- {
		raw = raw[:bytes.LastIndexByte(raw[:len(raw)-1], '\n')+1]
	}
	if err := os.Truncate(s.path, int64(len(raw))); err != nil {
		fmt.Fprintf(os.Stderr, "fake codex: %v\n", err)
	}
}
