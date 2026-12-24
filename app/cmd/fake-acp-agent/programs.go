package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Commands that really start programs (agents.md §6): fake:run, fake:mcp, and fake:limit, which cuts a reply while they run.
// What the shell gets and what the model reads are Claude Code's own words, recorded with the real program and a script in
// the place of its model.

// programs are what the agent has started, and how it was told to start them. agent.mu guards them.
type programs struct {
	options claudeOptions
	started []*program
	servers map[string]*toolServer
}

// claudeOptions is `_meta.claudeCode.options` of a session (agents.md §2.4), as far as it is about programs.
type claudeOptions struct {
	Settings struct {
		Env map[string]string `json:"env"`
	} `json:"settings"`
	McpServers map[string]struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	} `json:"mcpServers"`
}

// takeOptions keeps the options of a session that is opened. Lunafold starts a process for each session, so one set is enough.
func (a *agent) takeOptions(params json.RawMessage) error {
	var p struct {
		Meta struct {
			ClaudeCode struct {
				Options *claudeOptions `json:"options"`
			} `json:"claudeCode"`
		} `json:"_meta"`
	}
	err := json.Unmarshal(params, &p)
	if o := p.Meta.ClaudeCode.Options; o != nil {
		a.mu.Lock()
		a.options = *o
		a.mu.Unlock()
	}
	return err
}

// surroundings are the options, and the environment of what the agent starts: its own, Claude Code's marks, then the settings.
// The last one of a name counts.
func (a *agent) surroundings(sid string) (claudeOptions, []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	env := append(os.Environ(), "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID="+sid)
	for k, v := range a.options.Settings.Env {
		env = append(env, k+"="+v)
	}
	return a.options, env
}

func lookup(env []string, name string) (value string) {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

const shellPrefix = "CLAUDE_CODE_SHELL_PREFIX"

// ---------------------------------------------------------------------------------------------
// The shell line
// ---------------------------------------------------------------------------------------------

// shellSettings stand between the snapshot and the command in the lines of Claude Code 2.1.327, word for word. Other versions
// say something else there; around it their lines have the same form up to 2.1.354, on Linux and on a Mac.
const shellSettings = `{ \builtin shopt -u extglob || \builtin setopt NO_EXTENDED_GLOB NO_BARE_GLOB_QUAL NO_BRACE_CCL ` +
	`NO_MAGIC_EQUAL_SUBST; } >/dev/null 2>&1 || true && ` +
	`{ \builtin unalias -- 'which'; \builtin unset -f -- 'which'; } >/dev/null 2>&1 || true && ` +
	`{ \builtin unalias -- 'unsetenv'; \builtin unset -f -- 'unsetenv'; } >/dev/null 2>&1 || true`

var (
	hereDoc   = regexp.MustCompile(`(?:^|[^<])<<-?\s*['"\\]?([A-Za-z_]\w*)`)
	ownInput  = regexp.MustCompile(`(?:^|[\s;&|])<\s*[^\s<(&]`)
	plainWord = regexp.MustCompile(`^[\w/.:=@%+,-]+$`)
)

// shellLine is what Claude Code gives its shell for a command (jobs.md §3 step 2). A command with an input of its own gets no
// other one.
func shellLine(snapshot, command, pwd string) string {
	input := " < /dev/null"
	if hereDoc.MatchString(command) || ownInput.MatchString(command) {
		input = ""
	}
	for _, path := range []*string{&snapshot, &pwd} {
		if !plainWord.MatchString(*path) {
			*path = shellQuote(*path)
		}
	}
	return "source " + snapshot + " 2>/dev/null || true && " + shellSettings + " && eval " + shellQuote(command) + input +
		" && pwd -P >| " + pwd
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

// throughPrefix is the line that hands another one to the program of CLAUDE_CODE_SHELL_PREFIX, as its only argument. From the
// last " -" on Claude Code takes that setting for arguments of the program, inside the name of a folder too.
func throughPrefix(prefix, line string) string {
	args := ""
	if i := strings.LastIndex(prefix, " -"); i > 0 {
		prefix, args = prefix[:i], prefix[i:]
	}
	return shellQuote(prefix) + args + " " + shellQuote(line)
}

// promptLines are the lines of a prompt. A fake:run goes on to the end of its here-document.
func promptLines(prompt string) []string {
	lines := strings.Split(prompt, "\n")
	for i := 0; i < len(lines); i++ {
		doc := hereDoc.FindStringSubmatch(lines[i])
		if doc == nil || !strings.HasPrefix(strings.TrimSpace(lines[i]), "fake:run ") {
			continue
		}
		if n := slices.Index(lines[i+1:], doc[1]); n >= 0 {
			lines = slices.Replace(lines, i, i+n+2, strings.Join(lines[i:i+n+2], "\n"))
		}
	}
	return lines
}

// ---------------------------------------------------------------------------------------------
// fake:run
// ---------------------------------------------------------------------------------------------

// program is a command that was started. Once ended is closed it has ended, with code.
type program struct {
	command string
	id      string // the agent's own word for it
	out     string // <id>.output: its output and errors
	cmd     *exec.Cmd
	ended   chan struct{}
	code    int
}

var runArgs = regexp.MustCompile(`(?s)^(bg +)?(?:timeout=(\d+) +)?(.*)$`)

// runCommand is fake:run [bg] [timeout=<ms>] <command>: a Bash call that really runs.
func (t *turnRun) runCommand(arg string) {
	m := runArgs.FindStringSubmatch(arg)
	behind, command := m[1] != "", m[3]
	ms, _ := strconv.Atoi(cmp.Or(m[2], "120000"))
	input := map[string]any{"command": command}
	if behind {
		input["run_in_background"] = true
	}
	if m[2] != "" {
		input["timeout"] = ms
	}
	t.tool("Bash", input, "in_progress", func(call string) (string, bool, any) {
		p, err := t.start(command)
		if err != nil {
			return err.Error(), true, nil
		}
		words := fmt.Sprintf("Command running in background with ID: %s. Output is being written to: %s. You will be notified "+
			"when it completes.", p.id, p.out)
		if !behind {
			select {
			case <-p.ended:
				return p.result()
			case <-t.ctx.Done():
				p.end()
				return p.result()
			case <-time.After(time.Duration(ms) * time.Millisecond):
			}
			words = strings.TrimPrefix(p.output()+"\n", "\n") + fmt.Sprintf("Command did not complete within its %gs timeout and "+
				"was moved to the background (ID: %s). Output is being written to: %s. You will be notified when it completes. "+
				"It is running now: do not start a second copy while it runs.", float64(ms)/1000, p.id, p.out)
		}
		// The adapter says what a tool gave back in an update of its own, before the one that ends the call.
		t.a.notify(t.sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "_meta": map[string]any{
			"claudeCode": map[string]any{"toolName": "Bash", "toolResponse": map[string]any{"backgroundTaskId": p.id}}}})
		go t.a.watch(t.sid, p)
		return words + " To check interim output, use Read on that file path.", false, nil
	})
}

// start runs a command in a session of its own, with its output and errors in one file from the first byte on.
func (t *turnRun) start(command string) (*program, error) {
	_, env := t.a.surroundings(t.sid)
	tmp, shell := cmp.Or(lookup(env, "CLAUDE_CODE_TMPDIR"), "/tmp"), "/bin/bash"
	if s := lookup(env, "SHELL"); filepath.Base(s) == "zsh" {
		shell = s
	}
	p := &program{command: command, id: randomID("b")[:9], ended: make(chan struct{})}
	p.out = filepath.Join(tmp, fmt.Sprintf("claude-%d", os.Getuid()), filepath.Base(filepath.Dir(t.tr.path)), t.sid, "tasks",
		p.id+".output")
	if err := os.MkdirAll(filepath.Dir(p.out), 0o700); err != nil {
		return nil, err
	}
	out, err := os.OpenFile(p.out, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	line := shellLine(fmt.Sprintf("%s/shell-snapshots/snapshot-%s-%d-%s.sh", t.a.cfgDir, filepath.Base(shell), time.Now().UnixMilli(),
		randomID("")[:6]), command, fmt.Sprintf("%s/claude-%s-cwd", tmp, randomID("")[:4]))
	if prefix := lookup(env, shellPrefix); prefix != "" {
		line = throughPrefix(prefix, line)
	}
	p.cmd = exec.Command(shell, "-c", line)
	p.cmd.Dir, p.cmd.Env, p.cmd.Stdout, p.cmd.Stderr = t.cwd, env, out, out
	ownSession(p.cmd)
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	t.a.mu.Lock()
	t.a.started = append(t.a.started, p)
	t.a.mu.Unlock()
	go func() {
		_ = p.cmd.Wait()
		p.code = p.cmd.ProcessState.ExitCode()
		if s, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && s.Signaled() {
			p.code = 128 + int(s.Signal())
		}
		close(p.ended)
	}()
	return p, nil
}

// output is what the command has written so far.
func (p *program) output() string {
	b, _ := os.ReadFile(p.out)
	return strings.TrimRight(string(b), "\n")
}

// result is what the model reads of a command that it waited for. The file is gone then.
func (p *program) result() (string, bool, any) {
	text := p.output()
	_ = os.Remove(p.out)
	if p.code != 0 {
		return strings.TrimRight(fmt.Sprintf("Exit code %d\n%s", p.code, text), "\n"), true, nil
	}
	return cmp.Or(text, "(Bash completed with no output)"), false, nil
}

// end ends a command as Claude Code does: SIGTERM to its group, and SIGKILL to what is left of it 1.5 s later.
func (p *program) end() {
	select {
	case <-p.ended: // what it left behind goes on
		return
	default:
	}
	_ = signalGroup(p.cmd, syscall.SIGTERM)
	for range 150 {
		if signalGroup(p.cmd, 0) != nil { // nobody is left
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = signalGroup(p.cmd, syscall.SIGKILL)
	<-p.ended
}

// watch waits for the end of a command behind, which is news for the model.
func (a *agent) watch(sid string, p *program) {
	<-p.ended
	how := "completed (exit code 0)"
	if p.code != 0 {
		how = fmt.Sprintf("failed with exit code %d", p.code)
	}
	a.mu.Lock()
	s := a.sessions[sid]
	s.ends = append(s.ends, `Background command "`+p.command+`" `+how)
	a.mu.Unlock()
	a.tellEnds(s)
}

// tellEnds starts a reply by itself when no reply is open and the model has not heard of a command's end.
func (a *agent) tellEnds(s *session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(s.ends) == 0 || s.cancel != nil || !s.live {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	news := []string{strings.Join(s.ends, "\n")}
	s.ends = nil
	a.turns.Add(1)
	go a.turn(ctx, cancel, nil, s, news, false)
}

// endsBehind are the ends that go with the result of a tool call, as its last lines.
func (t *turnRun) endsBehind() string {
	t.a.mu.Lock()
	defer t.a.mu.Unlock()
	s := t.a.sessions[t.sid]
	if len(s.ends) == 0 {
		return ""
	}
	news := "\n" + strings.Join(s.ends, "\n")
	s.ends = nil
	return news
}

// endPrograms ends every command and every tool server that still runs, once the agent's input has ended and no reply is open.
func (a *agent) endPrograms() {
	var all sync.WaitGroup
	for _, p := range a.started {
		all.Go(p.end)
	}
	for _, s := range a.servers {
		all.Go(s.end)
	}
	all.Wait()
}

// ---------------------------------------------------------------------------------------------
// fake:mcp and fake:limit
// ---------------------------------------------------------------------------------------------

// toolServer is a tool server over stdio (MCP) that the agent has started.
type toolServer struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	said  chan rpcMessage // closed when it has ended
	tools []string
	last  int // the id of the last request
}

// callTool is fake:mcp <tool> <json>: a call of a tool of the session's servers, and its answer said.
func (t *turnRun) callTool(arg string) {
	tool, input, _ := strings.Cut(arg, " ")
	args, name, err := parseInput(input), tool, fmt.Errorf("no server has the tool %q", tool)
	var server *toolServer
	o, _ := t.a.surroundings(t.sid)
	for _, n := range slices.Sorted(maps.Keys(o.McpServers)) {
		if s, serr := t.server(n); serr != nil {
			err = fmt.Errorf("the server %s: %w", n, serr)
		} else if slices.Contains(s.tools, tool) {
			server, name, err = s, "mcp__"+n+"__"+tool, nil
			break
		}
	}
	answer := ""
	t.tool(name, args, "in_progress", func(call string) (string, bool, any) {
		var res struct {
			Content []struct{ Text string }
			IsError bool
		}
		if err == nil {
			server.last++
			err = server.ask(t.ctx, server.last, "tools/call", map[string]any{"name": tool, "arguments": args,
				"_meta": map[string]any{"claudecode/toolUseId": call, "progressToken": server.last}}, &res)
		}
		if err != nil {
			answer = err.Error()
			return answer, true, nil
		}
		for _, c := range res.Content {
			answer += c.Text
		}
		return answer, res.IsError, nil
	})
	t.say(answer)
}

// server is a tool server of the session, started at its first call and greeted with the messages of Claude Code 2.1.347. It
// goes through CLAUDE_CODE_SHELL_PREFIX as well.
func (t *turnRun) server(name string) (*toolServer, error) {
	if s := t.a.servers[name]; s != nil {
		return s, nil
	}
	o, env := t.a.surroundings(t.sid)
	c := o.McpServers[name]
	argv := append([]string{c.Command}, c.Args...)
	if prefix := lookup(env, shellPrefix); prefix != "" {
		argv = []string{prefix, strings.Join(argv, " ")}
	}
	s := &toolServer{cmd: exec.Command(argv[0], argv[1:]...), said: make(chan rpcMessage)}
	for k, v := range c.Env {
		env = append(env, k+"="+v)
	}
	s.cmd.Dir, s.cmd.Env, s.cmd.Stderr = t.cwd, env, os.Stderr
	in, err := s.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	s.in = in
	go func() {
		for d := json.NewDecoder(out); ; {
			var m rpcMessage
			if d.Decode(&m) != nil {
				break
			}
			s.said <- m
		}
		_ = s.cmd.Process.Kill() // it said something else than JSON, or nothing more
		_ = s.cmd.Wait()
		close(s.said)
	}()
	if t.a.servers == nil {
		t.a.servers = map[string]*toolServer{}
	}
	t.a.servers[name] = s

	// First a question that a server of today's protocol does not know. It says so, and goes on.
	_ = s.ask(t.ctx, "server-discover-probe-1", "server/discover", map[string]any{}, nil)
	var list struct{ Tools []struct{ Name string } }
	err = s.ask(t.ctx, 0, "initialize", map[string]any{"protocolVersion": "2025-11-25",
		"capabilities": map[string]any{"roots": map[string]any{"listChanged": true}, "elicitation": map[string]any{"form": map[string]any{}, "url": map[string]any{}}},
		"clientInfo":   map[string]any{"name": "claude-code", "title": "Claude Code", "version": "2.1.347"}}, nil)
	if err == nil {
		s.write(rpcOut{JSONRPC: "2.0", Method: "notifications/initialized"})
		s.last = 1
		err = s.ask(t.ctx, s.last, "tools/list", nil, &list)
	}
	for _, tool := range list.Tools {
		s.tools = append(s.tools, tool.Name)
	}
	return s, err
}

func (s *toolServer) write(m rpcOut) {
	b, _ := json.Marshal(m)
	_, _ = s.in.Write(append(b, '\n'))
}

// ask sends a request and reads its answer into v. When the reply is cut meanwhile, it tells the server so and gives up.
func (s *toolServer) ask(ctx context.Context, id any, method string, params, v any) error {
	s.write(rpcOut{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	own, _ := json.Marshal(id)
	for {
		select {
		case m, ok := <-s.said:
			switch {
			case !ok:
				return errors.New("it has ended")
			case m.Method != "" || string(m.ID) != string(own): // its progress, or a late answer to a call that was given up
			case m.Error != nil:
				return errors.New(m.Error.Message)
			case v != nil:
				return json.Unmarshal(m.Result, v)
			default:
				return nil
			}
		case <-ctx.Done():
			s.write(rpcOut{JSONRPC: "2.0", Method: "notifications/cancelled", Params: map[string]any{"requestId": id, "reason": "interrupted"}})
			return errors.New("the call was cancelled")
		}
	}
}

// end ends the server: SIGINT, and SIGKILL half a second later.
func (s *toolServer) end() {
	_ = s.in.Close()
	_ = s.cmd.Process.Signal(os.Interrupt)
	kill := time.AfterFunc(500*time.Millisecond, func() { _ = s.cmd.Process.Kill() })
	defer kill.Stop()
	for range s.said {
	}
}

// limit is fake:limit: the model refuses the request because the owner's plan has reached its limit, and the reply ends with
// that error. What runs in the background runs on.
func (t *turnRun) limit() {
	resets := time.Now().Add(time.Hour).UTC()
	text := "You've hit your 5-hour limit · resets " + resets.Format("3:04pm (MST)")
	t.say(text)
	t.refused = &rpcError{Code: -32003, Message: text, Data: map[string]any{"errorKind": "rate_limit", "poolId": "plan",
		"meterId": "five_hour", "resetsAt": resets.Format("2006-01-02T15:04:05.000Z")}}
}
