//go:build !windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The programs here are small shell loops that end by themselves once their folder is gone, so nothing outlives a test.

// open starts an agent with one session whose _meta has these options.
func (e *env) open(t *testing.T, options map[string]any, extra ...string) (*client, string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.cwd, "here"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := e.start(t, append([]string{"CLAUDE_CODE_TMPDIR=" + filepath.Join(e.home, "tmp")}, extra...)...)
	c.mustCall("initialize", map[string]any{"protocolVersion": 1})
	sid := c.mustCall("session/new", map[string]any{"cwd": e.cwd, "mcpServers": []any{},
		"_meta": map[string]any{"claudeCode": map[string]any{"options": options}}})["sessionId"].(string)
	t.Cleanup(func() { // its commands end with it, before the test's folder goes
		_ = c.stdin.Close()
		select {
		case err := <-c.exited:
			c.exited <- err
		case <-time.After(5 * time.Second):
		}
	})
	return c, sid
}

// file is what a program of the test has written into the session's folder, "" before that.
func (e *env) file(name string) string {
	b, _ := os.ReadFile(filepath.Join(e.cwd, name))
	return strings.TrimSpace(string(b))
}

func (e *env) touch(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.cwd, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 2000 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("not within 20 s: %s", what)
}

// ask sends a prompt and returns before it is answered.
func (c *client) ask(sid string, lines ...string) <-chan rpcMessage {
	return c.request("session/prompt", map[string]any{"sessionId": sid,
		"prompt": []map[string]any{{"type": "text", "text": strings.Join(lines, "\n")}}})
}

func (c *client) cancel(sid string) {
	c.send(rpcOut{JSONRPC: "2.0", Method: "session/cancel", Params: map[string]any{"sessionId": sid}})
}

// leave closes the agent's input and waits until it has gone.
func (c *client) leave() error {
	c.t.Helper()
	_ = c.stdin.Close()
	select {
	case err := <-c.exited:
		c.exited <- err
		return err
	case <-time.After(20 * time.Second):
		c.t.Fatal("the agent stays")
		return nil
	}
}

func (c *client) said() string {
	var b strings.Builder
	for _, u := range c.allUpdates() {
		b.WriteString(chunkText(u))
	}
	return b.String()
}

// TestShellLine holds the fake to lines that were recorded with the real program: whole for 2.1.327, and what stands around the
// settings for the others.
func TestShellLine(t *testing.T) {
	const whole = `source /home/sam/.claude/shell-snapshots/snapshot-bash-1790000000001-aaaaa1.sh 2>/dev/null || true && { \builtin shopt -u extglob || \builtin setopt NO_EXTENDED_GLOB NO_BARE_GLOB_QUAL NO_BRACE_CCL NO_MAGIC_EQUAL_SUBST; } >/dev/null 2>&1 || true && { \builtin unalias -- 'which'; \builtin unset -f -- 'which'; } >/dev/null 2>&1 || true && { \builtin unalias -- 'unsetenv'; \builtin unset -f -- 'unsetenv'; } >/dev/null 2>&1 || true && eval 'echo allowed fg; cat /proc/self/stat | cut -d'"'"' '"'"' -f1,4,5,6' < /dev/null && pwd -P >| /tmp/claude-b835-cwd`
	if got := shellLine("/home/sam/.claude/shell-snapshots/snapshot-bash-1790000000001-aaaaa1.sh",
		`echo allowed fg; cat /proc/self/stat | cut -d' ' -f1,4,5,6`, "/tmp/claude-b835-cwd"); got != whole {
		t.Errorf("2.1.327:\n got %s\nwant %s", got, whole)
	}
	for _, r := range []struct{ version, snapshot, command, pwd, end string }{
		{"2.1.341", "/home/sam/.claude/shell-snapshots/snapshot-bash-1790000000002-aaaaa2.sh", `echo allowed two && sleep 2`,
			"/tmp/claude-7330-cwd", ` && eval 'echo allowed two && sleep 2' < /dev/null && pwd -P >| /tmp/claude-7330-cwd`},
		{"2.1.347", "/home/sam/.claude/shell-snapshots/snapshot-bash-1790000000004-aaaaa4.sh", `sleep 1; echo 'it'"'"'s'`,
			"/tmp/claude-ab1d-cwd", ` && eval 'sleep 1; echo '"'"'it'"'"'"'"'"'"'"'"'s'"'"'' < /dev/null && pwd -P >| /tmp/claude-ab1d-cwd`},
		{"2.1.347", "/home/sam/.claude/shell-snapshots/snapshot-bash-1790000000004-aaaaa4.sh", "cat <<'EOF'\nline 'x' && eval 'y'\nEOF",
			"/tmp/claude-7387-cwd", ` && eval 'cat <<'"'"'EOF'"'"'` + "\nline " + `'"'"'x'"'"' && eval '"'"'y'"'"'` + "\nEOF' && pwd -P >| /tmp/claude-7387-cwd"},
		{"2.1.353", "/home/sam/.claude/shell-snapshots/snapshot-bash-aaaabbbbcccc.sh", `touch /tmp/x-asked`,
			"/tmp/claude-bb88-cwd", ` && eval 'touch /tmp/x-asked' < /dev/null && pwd -P >| /tmp/claude-bb88-cwd`},
		// on a Mac, with zsh, in the background
		{"2.1.354", "/Users/sam/.claude/shell-snapshots/snapshot-zsh-ddddeeeeffff.sh", `sleep 8 < /etc/hosts`,
			"/tmp/claude-77e1-cwd", ` && eval 'sleep 8 < /etc/hosts' && pwd -P >| /tmp/claude-77e1-cwd`},
		{"2.1.354", "/Users/sam/.claude/shell-snapshots/snapshot-zsh-ddddeeeeffff.sh", `sleep $((1<<3)) <<< "here string"`,
			"/tmp/claude-d139-cwd", ` && eval 'sleep $((1<<3)) <<< "here string"' < /dev/null && pwd -P >| /tmp/claude-d139-cwd`},
	} {
		if got, want := shellLine(r.snapshot, r.command, r.pwd), "source "+r.snapshot+" 2>/dev/null || true && "+shellSettings+r.end; got != want {
			t.Errorf("%s:\n got %s\nwant %s", r.version, got, want)
		}
	}
	if got := throughPrefix("/opt/first last/lunafold-sh", "it's"); got != `'/opt/first last/lunafold-sh' 'it'"'"'s'` {
		t.Errorf("a prefix with a space: %s", got)
	}
	if got := throughPrefix("/opt/x/lunafold-sh -v", "a"); got != `'/opt/x/lunafold-sh' -v 'a'` {
		t.Errorf("a prefix with an argument: %s", got)
	}
}

// aPrefix is a program for CLAUDE_CODE_SHELL_PREFIX that notes what it gets and then becomes the shell with it.
func (e *env) aPrefix(t *testing.T) (path string, got func() []string) {
	t.Helper()
	path, log := filepath.Join(e.home, "with space", "wrap"), filepath.Join(e.home, "lines")
	script := "#!/bin/sh\nprintf '%s\\0' \"$#:$1\" >> '" + log + "'\nexec /bin/bash -c \"$1\"\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	}
}

func TestRunLikeClaudeCode(t *testing.T) {
	cases := []struct{ command, want string }{
		{`echo out; echo err >&2; echo more`, "completed:out\nerr\nmore"},
		{`true`, "completed:(Bash completed with no output)"},
		{`exit 3`, "failed:Exit code 3"},
		{`echo why; exit 4`, "failed:Exit code 4\nwhy"},
		{`kill -9 $$`, "failed:Exit code 137"},
		{`printf '%s|' 'it'"'"'s' "a \"b\"" \$HOME 'c\d'`, `completed:it's|a "b"|$HOME|c\d|`},
		{"cat <<'EOF'\nline 'x' && eval 'y' $HOME\nfake:echo no command\nEOF", "completed:line 'x' && eval 'y' $HOME\nfake:echo no command"},
		{`cat; echo its input was empty`, "completed:its input was empty"},
		{`cat < note; echo`, "completed:from a file"},
		{`kill -0 -- -$$ && echo "a group of its own"`, "completed:a group of its own"},
		{`echo "$WHO, $CLAUDECODE"`, "completed:the settings, 1"},
	}
	for name, how := range map[string]struct {
		shell    string
		prefixed bool
	}{"bash": {"", false}, "through a prefix": {"/bin/bash", true}, "zsh": {"/bin/zsh", false}, "zsh through a prefix": {"/bin/zsh", true}} {
		t.Run(name, func(t *testing.T) {
			if _, err := os.Stat(how.shell); how.shell != "" && err != nil {
				t.Skip(err)
			}
			e := newEnv(t)
			settings := map[string]string{"WHO": "the settings"}
			prefix, lines := e.aPrefix(t)
			if how.prefixed {
				settings[shellPrefix] = prefix
			}
			if err := os.WriteFile(filepath.Join(e.cwd, "note"), []byte("from a file"), 0o600); err != nil {
				t.Fatal(err)
			}
			c, sid := e.open(t, map[string]any{"settings": map[string]any{"env": settings}}, "WHO=the environment", "SHELL="+how.shell)
			var prompt []string
			for _, tc := range cases {
				prompt = append(prompt, "fake:run "+tc.command)
			}
			if stop := c.prompt(sid, prompt...); stop != "end_turn" {
				t.Fatalf("stopReason = %s", stop)
			}
			results := toolResults(c)
			for _, tc := range cases {
				title, _, _ := strings.Cut(tc.command, "\n")
				if got := results[title]; got != tc.want {
					t.Errorf("%q:\n got %q\nwant %q", tc.command, got, tc.want)
				}
			}
			if left, _ := filepath.Glob(filepath.Join(e.home, "tmp", "claude-*", "*", "*", "tasks", "*")); len(left) > 0 {
				t.Errorf("a command in front leaves its file: %v", left)
			}
			if !how.prefixed {
				return
			}
			got := lines()
			if len(got) != len(cases) {
				t.Fatalf("the prefix was called %d times for %d commands", len(got), len(cases))
			}
			start := "1:source " + e.cfg + "/shell-snapshots/snapshot-" + filepath.Base(how.shell) + "-"
			for i, tc := range cases {
				if !strings.HasPrefix(got[i], start) || !strings.Contains(got[i], " && eval "+shellQuote(tc.command)) {
					t.Errorf("%q came as %q", tc.command, got[i])
				}
			}
		})
	}
}

// loop is a program that runs until its folder is gone or something ends it; first says what it does before.
func loop(first string) string { return first + "; while [ -e here ]; do sleep 0.05; done" }

// until is a program that waits for a file and then does something.
func until(file, then string) string {
	return "while [ -e here ] && ! [ -e " + file + " ]; do sleep 0.05; done; " + then
}

func TestPutsCommandsBehind(t *testing.T) {
	e := newEnv(t)
	c, sid := e.open(t, nil)
	started, slow := until("go", "echo end"), "echo started; "+until("go", "echo end")
	c.prompt(sid, "fake:run bg "+started, "fake:run timeout=500 "+slow)
	tasks := filepath.Join(e.home, "tmp", fmt.Sprintf("claude-%d", os.Getuid()), filepath.Base(filepath.Dir(e.transcript(sid))), sid, "tasks")
	var files []string
	for command, words := range map[string]string{
		started: `completed:Command running in background with ID: ID. Output is being written to: FILE. You will be notified when it completes. ` +
			`To check interim output, use Read on that file path.`,
		slow: "completed:started\nCommand did not complete within its 0.5s timeout and was moved to the background (ID: ID). Output is being written to: FILE. " +
			"You will be notified when it completes. It is running now: do not start a second copy while it runs. To check interim output, use Read on that file path.",
	} {
		call := c.waitUpdate(t, func(u map[string]any) bool { return u["sessionUpdate"] == "tool_call" && u["title"] == command })["toolCallId"]
		var id string
		over := false // what the call gave back comes before its end
		for _, u := range c.allUpdates() {
			if u["toolCallId"] != call || u["sessionUpdate"] != "tool_call_update" {
				continue
			}
			var m struct {
				ClaudeCode struct {
					ToolResponse struct{ BackgroundTaskID string }
				}
			}
			raw, _ := json.Marshal(u["_meta"])
			if _ = json.Unmarshal(raw, &m); m.ClaudeCode.ToolResponse.BackgroundTaskID != "" && !over {
				id = m.ClaudeCode.ToolResponse.BackgroundTaskID
			}
			over = over || u["status"] == "completed"
		}
		if !regexp.MustCompile(`^b[0-9a-z]{8}$`).MatchString(id) {
			t.Fatalf("%q: no id of the command before the end of its call: %q", command, id)
		}
		file := filepath.Join(tasks, id+".output")
		if want := strings.NewReplacer("ID: ID", "ID: "+id, "FILE", file).Replace(words); toolResults(c)[command] != want {
			t.Errorf("%q:\n got %q\nwant %q", command, toolResults(c)[command], want)
		}
		files = append(files, file)
	}
	// It reads along in those files while the commands run.
	look := "cat " + strings.Join(files, " ")
	c.prompt(sid, "fake:run "+look)
	if got := toolResults(c)[look[:min(len(look), 200)]]; got != "completed:started" { // a title has at most 200 characters
		t.Errorf("reading along: %q", got)
	}
	e.touch(t, "go")
	for _, file := range files {
		eventually(t, "all output in "+file, func() bool {
			b, _ := os.ReadFile(file)
			return strings.HasSuffix(string(b), "end\n")
		})
	}
}

func TestEndBehind(t *testing.T) {
	const news = `Background command "`
	t.Run("goes with the result of a tool call", func(t *testing.T) {
		e := newEnv(t)
		c, sid := e.open(t, nil)
		wait := "touch go; while ! [ -e ended ]; do sleep 0.05; done; sleep 1"
		c.prompt(sid, "fake:run bg "+until("go", "touch ended; exit 5"), "fake:run "+wait, "fake:run true")
		if got, want := toolResults(c)[wait], "completed:(Bash completed with no output)\n"+news+until("go", "touch ended; exit 5")+`" failed with exit code 5`; got != want {
			t.Errorf("got %q\nwant %q", got, want)
		}
		if got := toolResults(c)["true"]; strings.Contains(got, news) || strings.Contains(c.said(), news) {
			t.Errorf("told a second time: %q, %q", got, c.said())
		}
	})
	t.Run("starts a turn when none is open", func(t *testing.T) {
		e := newEnv(t)
		c, sid := e.open(t, nil)
		c.prompt(sid, "fake:run bg "+until("go", "true"))
		e.touch(t, "go")
		eventually(t, "a turn by itself", func() bool { return strings.HasSuffix(c.said(), news+until("go", "true")+`" completed (exit code 0)`) })
		eventually(t, "the next prompt", func() bool { return c.wait(c.ask(sid, "fake:echo and on")).Error == nil }) // refused while a turn is open
	})
	t.Run("waits for the end of a turn without a tool call", func(t *testing.T) {
		e := newEnv(t)
		c, sid := e.open(t, nil)
		answer := c.ask(sid, "fake:run bg "+until("go", "touch ended"), "fake:echo last", "fake:sleep 1500")
		c.waitUpdate(t, func(u map[string]any) bool { return chunkText(u) == "last" })
		e.touch(t, "go")
		eventually(t, "the end of the command", func() bool { _, err := os.Stat(filepath.Join(e.cwd, "ended")); return err == nil })
		c.wait(answer)
		eventually(t, "a turn by itself", func() bool { return strings.Contains(c.said(), news) })
		c.mu.Lock()
		defer c.mu.Unlock()
		updates := 0
		for _, what := range c.responded {
			if what == "response" {
				for _, u := range c.updates[:updates] {
					if strings.HasPrefix(chunkText(u), "Background") {
						t.Fatal("the news came before the answer")
					}
				}
			} else {
				updates++
			}
		}
	})
}

func TestCancelEndsTheOneInFront(t *testing.T) {
	e := newEnv(t)
	c, sid := e.open(t, nil)
	c.prompt(sid, "fake:run bg "+loop("trap 'echo asked > behind' TERM; echo runs > behind"))
	for _, tc := range []struct {
		name, command string // the command writes a process id into the file name
		code          int
		deaf          bool // something of it takes SIGKILL
	}{
		{"polite", loop("trap 'echo asked; exit 7' TERM; echo $$ > polite"), 7, false},
		{"deaf", loop("trap '' TERM; echo $$ > deaf"), 137, true},
		{"child", "(trap '' TERM; sh -c 'echo $PPID' > child; " + loop("true") + ") & " + loop("true"), 143, true},
	} {
		answer := c.ask(sid, "fake:run "+tc.command, "fake:echo never")
		eventually(t, tc.name+" runs", func() bool { return e.file(tc.name) != "" })
		began := time.Now()
		c.cancel(sid)
		var res struct{ StopReason string }
		if m := c.wait(answer); json.Unmarshal(m.Result, &res) != nil || res.StopReason != "cancelled" {
			t.Fatalf("%s: cancel = %s", tc.name, m.Result)
		}
		if took := time.Since(began); tc.deaf && took < 1400*time.Millisecond {
			t.Errorf("%s: SIGKILL came after %v", tc.name, took)
		}
		if got := toolResults(c)[tc.command]; !strings.HasPrefix(got, fmt.Sprintf("failed:Exit code %d", tc.code)) || !tc.deaf && !strings.HasSuffix(got, "\nasked") {
			t.Errorf("%s: %q", tc.name, got)
		}
		eventually(t, tc.name+" is gone", func() bool { return !e.alive(t, tc.name) })
	}
	if strings.Contains(c.said(), "never") {
		t.Error("the turn went on after the cancel")
	}
	if got := e.file("behind"); got != "runs" {
		t.Errorf("the command behind was %s to end", got)
	}
}

// alive reports whether the process with the id in a file runs.
func (e *env) alive(t *testing.T, name string) bool {
	t.Helper()
	pid, err := strconv.Atoi(e.file(name))
	if err != nil {
		t.Fatalf("%s holds no process id: %v", name, err)
	}
	return syscall.Kill(pid, 0) == nil
}

func TestInputEndsAll(t *testing.T) {
	e := newEnv(t)
	c, sid := e.open(t, nil)
	asked := func(name string) string {
		return loop("trap 'echo asked > " + name + "; exit' TERM; echo runs > " + name)
	}
	c.prompt(sid, "fake:run bg "+asked("behind"), "fake:run bg "+loop("trap '' TERM; echo $$ > deaf"))
	c.ask(sid, "fake:run "+asked("front"))
	eventually(t, "all three run", func() bool { return e.file("behind") == "runs" && e.file("deaf") != "" && e.file("front") == "runs" })
	if err := c.leave(); err != nil {
		t.Fatalf("the agent ended with %v", err)
	}
	if e.file("behind") != "asked" || e.file("front") != "asked" {
		t.Errorf("behind %s, front %s", e.file("behind"), e.file("front"))
	}
	if e.alive(t, "deaf") {
		t.Error("a command that ignores SIGTERM outlives its agent")
	}
}

func TestKilledAgentLeavesItsCommands(t *testing.T) {
	e := newEnv(t)
	c, sid := e.open(t, nil)
	ticks := func(name string) string {
		return "echo $$ > " + name + ".pid; i=0; while [ -e here ]; do i=$((i+1)); echo $i > " + name + "; sleep 0.05; done"
	}
	c.prompt(sid, "fake:run bg "+ticks("behind"))
	c.ask(sid, "fake:run "+ticks("front"))
	eventually(t, "both run", func() bool { return e.file("behind") != "" && e.file("front") != "" })
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	c.exited <- <-c.exited // it is gone, before its input is closed: that would be an end in good order, which ends the command in front
	_ = c.leave()
	for _, name := range []string{"behind", "front"} {
		at := e.file(name)
		eventually(t, "the command "+name+" goes on", func() bool { return e.file(name) != "" && e.file(name) != at })
	}
	if err := os.Remove(filepath.Join(e.cwd, "here")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both end", func() bool { return !e.alive(t, "behind.pid") && !e.alive(t, "front.pid") })
}

func TestLimit(t *testing.T) {
	e := newEnv(t)
	c, sid := e.open(t, nil)
	m := c.wait(c.ask(sid, "fake:run bg "+loop("echo runs > behind; trap 'echo asked > behind; exit' TERM"), "fake:limit", "fake:echo never"))
	var data struct{ ErrorKind, ResetsAt string }
	if m.Error == nil {
		t.Fatalf("answered with %s", m.Result)
	}
	raw, _ := json.Marshal(m.Error.Data)
	if err := json.Unmarshal(raw, &data); err != nil || m.Error.Code != -32003 || data.ErrorKind != "rate_limit" ||
		!strings.HasPrefix(m.Error.Message, "You've hit your 5-hour limit · resets ") {
		t.Fatalf("%+v, %v", m.Error, err)
	}
	if at, err := time.Parse(time.RFC3339, data.ResetsAt); err != nil || time.Until(at) < 0 {
		t.Errorf("resetsAt = %q", data.ResetsAt)
	}
	if said := c.said(); !strings.HasSuffix(said, m.Error.Message) {
		t.Errorf("said %q", said)
	}
	eventually(t, "the command behind runs", func() bool { return e.file("behind") == "runs" })
	if turnState(t, e.transcript(sid)) != contract.TurnIdle {
		t.Error("the refused turn does not read as ended")
	}
	if stop := c.prompt(sid, "fake:echo later"); stop != "end_turn" {
		t.Errorf("the prompt after the limit: %s", stop)
	}
	if e.file("behind") != "runs" {
		t.Error("the limit ended the command behind")
	}
}

// aToolServer is this test's own program as a tool server, when its log is named: two tools, and a line in the log for the
// start, each message and the end.
const toolServerLog = "FAKE_ACP_TEST_TOOL_SERVER"

func init() {
	if path := os.Getenv(toolServerLog); path != "" {
		aToolServer(path)
		os.Exit(0)
	}
}

func aToolServer(path string) {
	log := func(s string) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			panic(err)
		}
		defer f.Close()
		fmt.Fprintln(f, s)
	}
	log("start " + strings.Join(os.Args[1:], " ") + " " + os.Getenv("WHO"))
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	go func() {
		<-interrupted
		log("interrupted")
		os.Exit(0)
	}()
	answer := func(id json.RawMessage, more string) { fmt.Printf(`{"jsonrpc":"2.0","id":%s,%s}`+"\n", id, more) }
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		var m struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name      string
				Arguments json.RawMessage
				RequestID json.RawMessage
				Meta      map[string]any `json:"_meta"`
			}
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		log(strings.TrimSpace(m.Method + " " + string(m.ID) + string(m.Params.RequestID) + " " + m.Params.Name))
		switch {
		case m.Method == "initialize":
			answer(m.ID, `"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"a","version":"0"}}`)
		case m.Method == "tools/list":
			answer(m.ID, `"result":{"tools":[{"name":"say"},{"name":"wait"}]}`)
		case m.Method == "tools/call" && m.Params.Name == "say":
			fmt.Printf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%v,"progress":1}}`+"\n", m.Params.Meta["progressToken"])
			text, _ := json.Marshal("you said " + string(m.Params.Arguments))
			answer(m.ID, `"result":{"content":[{"type":"text","text":`+string(text)+`}]}`)
		case m.Method == "tools/call": // no answer before the call is given up, and one too late then
		case m.Method == "notifications/cancelled":
			answer(m.Params.RequestID, `"result":{"content":[{"type":"text","text":"too late"}]}`)
		case len(m.ID) > 0:
			answer(m.ID, `"error":{"code":-32601,"message":"Method not found"}`)
		}
	}
	select {} // only the signal ends it
}

func TestMCP(t *testing.T) {
	e := newEnv(t)
	log := filepath.Join(e.home, "server")
	prefix, lines := e.aPrefix(t)
	c, sid := e.open(t, map[string]any{
		"settings": map[string]any{"env": map[string]string{shellPrefix: prefix, "WHO": "settings"}},
		"mcpServers": map[string]any{"lunafold": map[string]any{"type": "stdio", "command": os.Args[0], "args": []string{"mcp", "-x"},
			"env": map[string]string{toolServerLog: log, "WHO": "server"}, "alwaysLoad": true}},
	})
	c.prompt(sid, `fake:mcp say {"a":1}`, `fake:mcp say {"a":2}`, `fake:mcp nothing {}`)
	if got := c.said(); got != `you said {"a":1}you said {"a":2}no server has the tool "nothing"` {
		t.Errorf("said %q", got)
	}
	if got := toolResults(c); got["mcp__lunafold__say"] != `completed:you said {"a":2}` || got["nothing"] != `failed:no server has the tool "nothing"` {
		t.Errorf("tool calls: %q", got)
	}
	answer := c.ask(sid, "fake:mcp wait {}")
	eventually(t, "the call that waits", func() bool { b, _ := os.ReadFile(log); return strings.Contains(string(b), "wait") })
	c.cancel(sid)
	c.wait(answer)
	c.prompt(sid, `fake:mcp say {"a":3}`)
	if got := c.said(); !strings.HasSuffix(got, `you said {"a":3}`) {
		t.Errorf("after a call that was given up: %q", got)
	}
	if err := c.leave(); err != nil {
		t.Fatalf("the agent ended with %v", err)
	}
	b, _ := os.ReadFile(log)
	want := `start mcp -x server
server/discover "server-discover-probe-1"
initialize 0
notifications/initialized
tools/list 1
tools/call 2 say
tools/call 3 say
tools/call 4 wait
notifications/cancelled 4
tools/call 5 say
interrupted
`
	if string(b) != want {
		t.Errorf("the server's log:\n%swant:\n%s", b, want)
	}
	if got := lines(); len(got) != 1 || got[0] != "1:"+os.Args[0]+" mcp -x" {
		t.Errorf("the prefix got %q", got)
	}
}
