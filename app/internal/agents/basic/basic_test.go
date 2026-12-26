//go:build !windows

package basic_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/acp"
)

// What the suite does not say of a basic agent (agent-profiles.md §2 to §7), against the fake agent.

// device is a laptop with the fake of a kind.
func device(t *testing.T, kind string, edit ...func(*basic.Options)) *adaptertest.Device {
	t.Helper()
	return adaptertest.NewDevice(t, func(t *testing.T, home string) contract.AgentAdapter {
		o := options(t, home, kind)
		for _, e := range edit {
			e(&o)
		}
		return adapter(t, o)
	}, "dev")
}

func withEnv(env ...string) func(*basic.Options) {
	return func(o *basic.Options) {
		inherited := o.Environ
		o.Environ = func() []string { return append(inherited(), env...) }
	}
}

// chats are the files of the agent's own sessions on a device, the latest last.
func chats(d *adaptertest.Device) []string {
	files, _ := filepath.Glob(filepath.Join(d.Home, ".fake-agent/*.chat"))
	own, _ := filepath.Glob(filepath.Join(d.Home, ".lunafold/state/agents/*/home/.fake-agent/*.chat"))
	files = append(files, own...)
	slices.SortFunc(files, func(a, b string) int {
		x, _ := os.Stat(a)
		y, _ := os.Stat(b)
		return x.ModTime().Compare(y.ModTime())
	})
	return files
}

// heard are the texts that the agent's latest own session got from the user, and last is the newest of them. What the agent
// wrote in the user's place is left out.
func heard(t *testing.T, d *adaptertest.Device) (texts []string, last string) {
	t.Helper()
	files := chats(d)
	if len(files) == 0 {
		t.Fatal("the agent has no session of its own")
	}
	var chat struct{ Said []struct{ Who, Text string } }
	raw, _ := os.ReadFile(files[len(files)-1])
	if err := json.Unmarshal(raw, &chat); err != nil {
		t.Fatal(err)
	}
	for _, s := range chat.Said {
		if s.Who == "user" && !strings.HasPrefix(s.Text, "<session_context>") && !strings.HasPrefix(s.Text, "[Function Response: ") {
			texts, last = append(texts, s.Text), s.Text
		}
	}
	return texts, last
}

func record(t *testing.T, d *adaptertest.Device, sid string) []contract.AgentRecordLine {
	t.Helper()
	var out []contract.AgentRecordLine
	for line := range strings.Lines(string(d.Logical(sid))) {
		var l contract.AgentRecordLine
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&l); err != nil {
			t.Fatalf("record line %s: %v", line, err)
		}
		out = append(out, l)
	}
	return out
}

func rpcCode(err error) int {
	if e, ok := errors.AsType[*contract.ACPError](err); ok {
		return e.Code
	}
	return 0
}

// §6.1: the agent's own session goes on where it can, and only what it has not got is handed over.
func TestHandoverOnlyWhereItIsNeeded(t *testing.T) {
	for _, c := range []struct {
		kind string
		own  bool // it can go on with a session of its own in a new process
		sent int  // the handovers in the end
	}{{"opencode", true, 2}, {"gemini", true, 2}, {"plain", false, 3}} {
		t.Run(c.kind, func(t *testing.T) {
			a, b := device(t, c.kind), device(t, c.kind)
			from := "HANDOVER from " + profile(t, c.kind).Name + ", since "
			one := a.Start()
			sid, _ := one.New()
			one.Say(sid, "the first prompt")
			one.Say(sid, "the second prompt")
			if got, _ := heard(t, a); !slices.Equal(got, []string{"the first prompt", "the second prompt"}) {
				t.Errorf("in one process the agent got %.400q", got)
			}
			one.Stop()

			two := a.Start()
			two.Resume(sid)
			if n := len(two.Updates()); n > 0 {
				t.Errorf("%d updates of a replay reached the client", n)
			}
			two.Say(sid, "the third prompt")
			if _, last := heard(t, a); strings.HasPrefix(last, from+"false") == c.own {
				t.Errorf("in a new process on the same device it got %.400q", last)
			}
			two.Stop()

			a.MoveTo(b, sid)
			three := b.Start()
			three.Resume(sid)
			three.Say(sid, "the fourth prompt")
			three.Say(sid, "the fifth prompt")
			if got, last := heard(t, b); len(got) != 2 || !strings.HasPrefix(got[0], from+"false, cut false") || !strings.Contains(got[0], "the first prompt") ||
				!strings.HasSuffix(got[0], "\nthe fourth prompt") || last != "the fifth prompt" {
				t.Errorf("on the other device it got %.900q", got)
			}
			three.Stop()

			b.MoveTo(a, sid)
			four := a.Start()
			four.Resume(sid)
			four.Say(sid, "the sixth prompt")
			_, last := heard(t, a)
			if c.own && (!strings.HasPrefix(last, from+"true, cut false") || strings.Contains(last, "the first prompt") || !strings.Contains(last, "the fourth prompt")) ||
				!c.own && !strings.Contains(last, "the first prompt") {
				t.Errorf("back on the first device it got %.900q", last)
			}
			sent := 0
			for _, l := range record(t, a, sid) {
				if l.Type == contract.RecordHandover {
					sent++
				}
			}
			if sent != c.sent {
				t.Errorf("the record says %d handovers, not %d", sent, c.sent)
			}
		})
	}
}

// environment.md §10.6: an agent hears once on what server it is, in front of the person's message, and again when that says
// something else. The person's conversation does not have it.
func TestAnAgentHearsWhereItRuns(t *testing.T) {
	for kind, forgets := range map[string]bool{"opencode": false, "plain": true} { // forgets: a new process begins a new session of its own
		t.Run(kind, func(t *testing.T) {
			note := "This machine is a server."
			d := device(t, kind, func(o *basic.Options) { o.Note = func() string { return note } })
			one := d.Start()
			sid, _ := one.New()
			one.Say(sid, "the first prompt")
			one.Say(sid, "the second prompt")
			one.Stop()
			if got, _ := heard(t, d); !slices.Equal(got, []string{note + "\nthe first prompt", "the second prompt"}) {
				t.Errorf("it got %.400q", got)
			}
			two := d.Start()
			two.Resume(sid)
			two.Say(sid, "the third prompt")
			if _, last := heard(t, d); strings.HasPrefix(last, note) != forgets || !strings.HasSuffix(last, "the third prompt") {
				t.Errorf("in a new process it got %.400q", last)
			}
			note = "This machine is a server with a graphics card."
			two.Say(sid, "the fourth prompt")
			if _, last := heard(t, d); last != note+"\nthe fourth prompt" {
				t.Errorf("of the card it got %.400q", last)
			}
			two.Stop()
			if strings.Contains(string(d.Logical(sid)), "This machine") {
				t.Error("the conversation has the server's words")
			}
		})
	}
}

// §6.1 step 2: a load goes on when what the user said last in the replay is this session's last prompt, whatever the agent
// itself wrote in the user's place. Else it is another conversation.
func TestLoad(t *testing.T) {
	key := "sk-ant-api03-" + strings.Repeat("a", 40)
	for name, c := range map[string]struct {
		last   []string
		change func(said []any) []any
		goesOn bool
	}{
		"as it was":                     {[]string{"two  words\n and more"}, nil, true},
		"after tools, and with a key":   {[]string{"use " + key, "fake:write a.txt x", "fake:read a.txt"}, nil, true},
		"the agent forgot the start":    {[]string{"two"}, func(s []any) []any { return s[3:] }, true},
		"the last prompt is missing":    {[]string{"two"}, func(s []any) []any { return s[:3] }, false},
		"another one came after it":     {[]string{"two"}, func(s []any) []any { return append(s, map[string]string{"Who": "user", "Text": "three"}) }, false},
		"nothing the user said is left": {[]string{"two"}, func(s []any) []any { return s[:1] }, false},
	} {
		t.Run(name, func(t *testing.T) {
			d := device(t, "gemini")
			a := d.Start()
			sid, _ := a.New()
			a.Say(sid, "one")
			a.Say(sid, c.last...)
			a.Stop()
			if c.change != nil {
				file := chats(d)[0]
				var chat map[string]any
				raw, _ := os.ReadFile(file)
				_ = json.Unmarshal(raw, &chat)
				chat["Said"] = c.change(chat["Said"].([]any))
				raw, _ = json.Marshal(chat)
				if err := os.WriteFile(file, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			b := d.Start()
			b.Resume(sid)
			b.Say(sid, "go on")
			if _, last := heard(t, d); (last == "go on") != c.goesOn || !c.goesOn && !strings.HasPrefix(last, "HANDOVER from Gemini CLI, since false") {
				t.Errorf("the agent went on with %.400q", last)
			}
		})
	}
}

// §6.1: an agent's own session that holds what its model refuses is given up, and one whose key was refused is not.
func TestSpoiltSession(t *testing.T) {
	d := device(t, "gemini")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "one")
	fail := func(a *adaptertest.Agent, with string) error {
		_, err := a.Prompt(t.Context(), sid, []contract.AcpContentBlock{contract.TextBlock("fake:fail 400 " + with)})
		return err
	}
	if err := fail(a, "API key not valid. Please pass a valid API key."); rpcCode(err) != -32000 {
		t.Errorf("a refused key: %v", err)
	}
	a.Say(sid, "two") // the same process goes on
	if err := fail(a, "The input token count exceeds the maximum number of tokens allowed."); rpcCode(err) != 400 {
		t.Errorf("a conversation that the model refuses: %v", err)
	}
	<-a.Done()
	b := d.Start()
	b.Resume(sid)
	b.Say(sid, "three")
	if got, last := heard(t, d); len(got) != 1 || !strings.HasPrefix(last, "HANDOVER from Gemini CLI, since false, cut true") || !strings.HasSuffix(last, "\nthree") {
		t.Errorf("after that the agent got %.400q", got)
	}
}

// §6.1: a reply that ends without a word is a failed one, and what went with its prompt goes with the next one too.
func TestReplyWithoutAWord(t *testing.T) {
	a, b := device(t, "opencode"), device(t, "opencode")
	one := a.Start()
	sid, _ := one.New()
	one.Say(sid, "Fix the cart")
	one.Stop()
	a.MoveTo(b, sid)
	two := b.Start()
	two.Resume(sid)
	_, err := two.Prompt(t.Context(), sid, []contract.AcpContentBlock{contract.TextBlock("fake:title")})
	if rpcCode(err) != contract.ACPInternalError || !strings.Contains(err.Error(), "OpenCode ended its reply without a word.") {
		t.Fatalf("a reply without a word: %v", err)
	}
	lines := record(t, b, sid)
	if end := lines[len(lines)-1]; end.Type != contract.RecordEnd || end.StopReason != string(contract.TurnEndError) {
		t.Errorf("the record ends with %+v", end)
	}
	two.Say(sid, "Go on")
	if got, last := heard(t, b); len(got) != 2 || !strings.HasPrefix(last, "HANDOVER from OpenCode") || !strings.HasSuffix(last, "\nGo on") {
		t.Errorf("after that the agent got %.400q", got)
	}
}

// The agent's own session goes on only when the record is still the one it is of. A device that lost its list of them, or
// whose record took another way, starts from the record.
func TestOwnSessionNotTrusted(t *testing.T) {
	const list = ".lunafold/state/agents/opencode/sessions.json"
	var before []byte // the list, as the first reply left it
	change := func(fn func(record string) string) func(t *testing.T, d *adaptertest.Device, sid string) error {
		return func(t *testing.T, d *adaptertest.Device, sid string) error {
			files, _ := d.Adapter.Locate(t.Context(), sid)
			raw, _ := os.ReadFile(files.Transcript)
			return os.WriteFile(files.Transcript, []byte(fn(string(raw))), 0o600)
		}
	}
	for name, c := range map[string]struct {
		change func(t *testing.T, d *adaptertest.Device, sid string) error
		goesOn bool
	}{
		"nothing": {func(*testing.T, *adaptertest.Device, string) error { return nil }, true},
		"no list": {func(_ *testing.T, d *adaptertest.Device, _ string) error {
			return os.Remove(filepath.Join(d.Home, list))
		}, false},
		// Lunafold was killed before it wrote the list again. What the agent said since is its own.
		"an older list": {func(_ *testing.T, d *adaptertest.Device, _ string) error {
			return os.WriteFile(filepath.Join(d.Home, list), before, 0o600)
		}, true},
		"another record": {change(func(r string) string { return strings.Replace(r, "end_turn", "cancelled", 1) }), false},
		// The rest of a reply that was cut never left this device, and another copy of the record came back.
		"a shorter record": {change(func(r string) string { return r[:strings.LastIndex(r, `{"type":"update"`)] }), false},
	} {
		t.Run(name, func(t *testing.T) {
			d := device(t, "opencode")
			a := d.Start()
			sid, _ := a.New()
			a.Say(sid, "one")
			before, _ = os.ReadFile(filepath.Join(d.Home, list))
			<-a.Go(sid, "fake:echo half a reply", "fake:crash")
			a.Stop()
			if err := c.change(t, d, sid); err != nil {
				t.Fatal(err)
			}
			d.Restart()
			b := d.Start()
			b.Resume(sid)
			b.Say(sid, "two")
			if _, last := heard(t, d); strings.HasPrefix(last, "HANDOVER") == c.goesOn {
				t.Errorf("the agent got %.400q", last)
			}
		})
	}
}

// §6.4, §7: a handover says that the last reply was cut, comes again when its prompt failed, and as a digest leaves the
// whole in a private file that it names and does not attach.
func TestHandoverAfterTrouble(t *testing.T) {
	a, b := device(t, "opencode"), device(t, "opencode")
	one := a.Start()
	sid, _ := one.New()
	<-one.Go(sid, "fake:echo half a reply", "fake:crash")
	a.MoveTo(b, sid)
	two := b.Start()
	two.Resume(sid)
	<-two.Go(sid, "fake:crash") // before it showed that it has the conversation
	two = b.Start()
	two.Resume(sid)
	if _, err := two.Prompt(t.Context(), sid, []contract.AcpContentBlock{contract.TextBlock("fake:fail -32000 the key was refused")}); rpcCode(err) != -32000 {
		t.Fatalf("a refused key: %v", err)
	}
	two.Say(sid, "again")
	if got, last := heard(t, b); len(got) != 2 || !strings.HasPrefix(last, "HANDOVER from OpenCode, since false, cut true") || !strings.Contains(last, "half a reply") {
		t.Errorf("after a failed prompt the agent got %.900q", got)
	}
	two.Say(sid, "fake:echo "+strings.Repeat("long ", 10_000))
	two.Stop()

	c := device(t, "opencode")
	b.MoveTo(c, sid)
	three := c.Start()
	three.Resume(sid)
	three.Say(sid, "go on")
	file := filepath.Join(c.Home, ".lunafold/state/agents/opencode/handovers", sid+".md")
	if got, last := heard(t, c); len(got) != 1 || last != "HANDOVER digest, all of it in "+file+"\ngo on" {
		t.Errorf("a long conversation was handed over as %.400q", got)
	}
	st, err := os.Stat(file)
	raw, _ := os.ReadFile(file)
	if err != nil || st.Mode().Perm() != 0o600 || !strings.Contains(string(raw), "half a reply") {
		t.Errorf("the whole conversation: %v %v", st, err)
	}
	lines := record(t, c, sid)
	i := slices.IndexFunc(lines, func(l contract.AgentRecordLine) bool { return l.Form == contract.HandoverDigest })
	if i < 0 || lines[i].Agent != "opencode" || lines[i+1].Type != contract.RecordPrompt {
		t.Error("the record does not say that a digest went before the prompt")
	}
}

// §6.3: a prompt never runs a command of the agent's own, which can be one of the project's files.
func TestNoCommands(t *testing.T) {
	d := device(t, "opencode")
	d.Write(".fake/commands/deploy", "of the project")
	a := d.Start()
	sid, _ := a.New()
	for _, prompt := range []string{"/deploy now", " \n/deploy"} {
		a.Say(sid, prompt)
		if _, last := heard(t, d); last != "The user's message:\n\n"+prompt {
			t.Errorf("the prompt %q reached the agent as %q", prompt, last)
		}
	}
	// a first block that the agent would not count as the user's, so that the second starts the prompt
	blocks := []contract.AcpContentBlock{contract.AcpContentBlock(`{"type":"text","text":"x","annotations":{"audience":["assistant"]}}`), contract.TextBlock("/deploy")}
	if _, err := a.Prompt(t.Context(), sid, blocks); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{`{"type":"resource_link","name":"","uri":"/deploy"}`, `{"type":"image","uri":"/deploy","mimeType":"image/png","data":""}`} {
		if _, err := a.Prompt(t.Context(), sid, []contract.AcpContentBlock{contract.AcpContentBlock(b)}); rpcCode(err) != contract.ACPInvalidParams {
			t.Errorf("the block %s: %v", b, err)
		}
	}
	a.Stop()
	moved := device(t, "opencode")
	moved.Write(".fake/commands/deploy", "of the project")
	d.MoveTo(moved, sid)
	b := moved.Start()
	b.Resume(sid)
	b.Say(sid, "/deploy") // behind the handover, which is no part of what the user typed
	b.Stop()
	for _, on := range []*adaptertest.Device{d, moved} {
		if _, err := os.Stat(filepath.Join(on.Cwd, "command-ran")); err == nil {
			t.Error("a command of the project ran")
		}
	}
	if slices.ContainsFunc(a.Updates(), func(u adaptertest.Update) bool { return u.Kind() == "available_commands_update" }) {
		t.Error("the agent's commands were offered")
	}
	lines := record(t, d, sid)
	i := slices.IndexFunc(lines, func(l contract.AgentRecordLine) bool { return l.Type == contract.RecordPrompt })
	if string(lines[i].Content[0]) != `{"text":"/deploy now","type":"text"}` || lines[i].From != "owner" || lines[i].Mode != "build" {
		t.Errorf("the record of the prompt: %+v", lines[i])
	}
}

// §2, §4: only modes the profile knows are offered, by the profile's names, and what the agent says of its mode is
// believed only where a model cannot say it too.
func TestModes(t *testing.T) {
	d := device(t, "opencode")
	a := d.Start()
	sid, m := a.New()
	if len(m.AvailableModes) != 2 || m.CurrentModeID != "build" || m.AvailableModes[0].Name != "Ask me" || m.AvailableModes[1].ID != "plan" {
		t.Errorf("offered: %+v", m)
	}
	if err := a.SetMode(t.Context(), sid, "custom"); rpcCode(err) != contract.ACPInvalidParams {
		t.Errorf("a mode of the project's own: %v", err)
	}
	a.Say(sid, "fake:mode plan")
	a.Say(sid, "in plan")
	i := slices.IndexFunc(a.Updates(), func(u adaptertest.Update) bool { return u.Kind() == "current_mode_update" })
	if i < 0 || a.Updates()[i].Fields["currentModeId"] != "plan" {
		t.Error("the client does not know that the agent changed its mode")
	}
	if got := d.Adapter.SessionMode(t.Context(), sid); got != "plan" {
		t.Errorf("the last prompt ran in %q", got)
	}

	g := device(t, "gemini")
	b := g.Start()
	sid, m = b.New()
	if len(m.AvailableModes) != 4 || m.AvailableModes[1].Name != "Accept edits" {
		t.Errorf("offered: %+v", m)
	}
	if err := b.SetMode(t.Context(), sid, "plan"); err != nil {
		t.Fatal(err)
	}
	if n := len(b.Updates()); n > 0 {
		t.Errorf("the agent's own word for the change was passed on: %+v", b.Updates())
	}
	if got := b.Ask(sid, "fake:echo [MODE_UPDATE] yolo"); got != "[MODE_UPDATE] yolo" {
		t.Errorf("a model's words became %q", got)
	}
	if b.Say(sid, "next"); g.Adapter.SessionMode(t.Context(), sid) != "plan" {
		t.Error("a model's words changed the mode")
	}

	o := device(t, "plain", withEnv("FAKE_ACP_PROFILE=options"))
	c := o.Start()
	sid, _ = c.New()
	if err := c.SetMode(t.Context(), sid, "ask"); err != nil {
		t.Errorf("an agent that has its modes as an option only: %v", err)
	}
}

// §2, §2.1: an agent that is not signed in, that would use a refused provider or that lacks the mode to start in.
func TestStartRefused(t *testing.T) {
	for name, c := range map[string]struct {
		env  string
		code int
		says string
	}{
		"no provider":      {"FAKE_ACP_PROFILE=signed-out", -32000, "No models are available"},
		"refused provider": {"FAKE_ACP_MODEL=claude-agent/opus", -32000, "does not use OpenCode with the provider claude-agent"},
		"no asking mode":   {"FAKE_ACP_PROFILE=asks-never", contract.ACPInternalError, `does not offer the mode "build"`},
	} {
		t.Run(name, func(t *testing.T) {
			d := device(t, "opencode", withEnv(c.env))
			_, _, err := d.Start().NewSession(t.Context(), d.Cwd)
			if rpcCode(err) != c.code || !strings.Contains(err.Error(), c.says) {
				t.Errorf("session/new: %v", err)
			}
			if list, _ := d.Adapter.ListLocal(t.Context()); len(list) > 0 {
				t.Errorf("a session that did not start is listed: %+v", list)
			}
		})
	}
}

// startError is how the start of an agent ends: in Spawn, or with its first answer.
func startError(t *testing.T, d *adaptertest.Device) error {
	t.Helper()
	p, err := d.Adapter.Spawn(t.Context(), contract.SpawnOptions{Cwd: d.Cwd, LogDir: d.Home})
	if err == nil {
		_, err = acp.New(p.Stdin(), p.Stdout(), nil, nil).Initialize(t.Context(), contract.NewAcpInitializeParams("0.0.0"))
		_ = p.Kill()
		_ = p.Wait()
	}
	return err
}

// §2, §4: versions that Lunafold does not start, and one that does not take its settings.
func TestVersionsAndSettings(t *testing.T) {
	for _, c := range []struct{ env, says string }{
		{"FAKE_ACP_VERSION=2.6.5", "version 2.6.5 is older than 2.6.6"},
		{"FAKE_ACP_VERSION=2.6.6-beta.1", "is older than 2.6.6"},
		{"FAKE_ACP_VERSION=3.0.0", "version 3.0.0 is newer than this Lunafold knows (2.6.6)"},
		{"FAKE_ACP_VERSION=2.31.0", ""},
		{"FAKE_ACP_VERSION=next", "did not say its version"},
		{"FAKE_ACP_IGNORES_SETTINGS=1", "could act without asking: version 2.6.6 runs build, plan by other rules"},
		{"FAKE_ACP_READS_PROJECT=1", "could act without asking: version 2.6.6 reads a project's settings when it is told not to"},
	} {
		err := startError(t, device(t, "opencode", withEnv(c.env)))
		if c.says == "" && err != nil || c.says != "" && (!contract.IsCode(err, contract.CodeAgentStartFailed) || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: %v", c.env, err)
		}
	}

	// the program behind a version manager's link changes, and the link does not
	version := filepath.Join(t.TempDir(), "version")
	d := device(t, "opencode", func(o *basic.Options) {
		o.Argv = []string{"/bin/sh", "-c", `FAKE_ACP_VERSION=$(cat ` + version + `) exec "$0" "$@"`, fakeAgent}
	})
	for _, c := range []struct{ version, says string }{{"2.6.6", ""}, {"2.7.0", "is version 2.7.0 now, and Lunafold checked version 2.6.6"}, {"2.7.0", ""}} {
		if err := os.WriteFile(version, []byte(c.version), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := startError(t, d); (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("version %s: %v", c.version, err)
		}
	}
}

// D-357: a check can renew a sign-in, so one runs at a time, and a caller that cannot wait (hello) does not cut it short. It
// gets the last answer, or an error while there is none.
func TestSignInCheckOutlivesItsCaller(t *testing.T) {
	var asked atomic.Int32
	hold := make(chan struct{})
	d := device(t, "opencode", func(o *basic.Options) {
		o.SignedIn = func(ctx context.Context, p contract.AgentProfile, _, _ []string) (contract.AgentAuthStatus, error) {
			asked.Add(1)
			<-hold
			if ctx.Err() != nil {
				t.Errorf("the check ended with its caller: %v", ctx.Err())
			}
			return contract.AgentAuthStatus{Agent: p.Kind, Kind: contract.AuthOther, OK: true}, nil
		}
	})
	leave := func() (contract.AgentAuthStatus, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		return d.Adapter.AuthStatus(ctx)
	}
	for range 2 {
		if st, err := leave(); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Fatalf("before the first answer: %+v %v", st, err)
		}
	}
	d.Until("the check", func() bool { return asked.Load() == 1 })
	close(hold)
	if st, err := d.Adapter.AuthStatus(t.Context()); err != nil || !st.OK {
		t.Fatalf("a caller that waits: %+v %v", st, err)
	}
	hold = make(chan struct{}) // no check runs now
	if st, err := leave(); err != nil || !st.OK {
		t.Fatalf("the last answer: %+v %v", st, err)
	}
	close(hold)
	if _, err := d.Adapter.AuthStatus(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// §2.1, §4: a machine's agent runs with root's settings file, with this machine's keys, and with nothing else of the
// runner's environment.
func TestMachine(t *testing.T) {
	d := device(t, "opencode")
	p := profile(t, "opencode")
	set := *p.Settings
	set.Machine.File = filepath.Join(d.Home, "etc", "opencode.json")
	p.Settings, p.ACP.MachineEnv = &set, map[string]string{"FAKE_ACP_PROFILE": "opencode"}
	o := options(t, d.Home, "opencode", "OPENAI_API_KEY=sk-of-the-runner", "LC_ALL=C", "SECRET_THING=x", "LUNAFOLD_MACHINE_TOKEN=lfd_x")
	o.Profile, o.Role = p, contract.DeviceMachine
	o.Owner = &contract.FileOwner{UID: os.Getuid(), GID: os.Getgid()}
	o.Keys = func(context.Context) map[string]string {
		return map[string]string{"ANTHROPIC_API_KEY": "sk-ant-api03-of-this-machine", "OPENAI_API_KEY": "sk-ant-oat01-a-plan"}
	}
	d.Adapter = adapter(t, o)
	if err := os.MkdirAll(filepath.Dir(set.Machine.File), 0o700); err != nil {
		t.Fatal(err)
	}
	_, text, _ := p.SettingsFor(contract.DeviceMachine)
	for _, c := range []struct {
		text []byte
		says string
	}{{nil, "does not hold them"}, {[]byte("{}"), "does not hold them"}, {append(text, '\n'), ""}} {
		if c.text != nil {
			if err := os.WriteFile(set.Machine.File, c.text, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := startError(t, d); (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("with %.20q as root's settings file: %v", c.text, err)
		}
	}
	a := d.Start()
	sid, _ := a.New()
	for name, want := range map[string]string{"ANTHROPIC_API_KEY": "sk-ant-api03-of-this-machine", "OPENAI_API_KEY": "", "LC_ALL": "C", "SECRET_THING": "",
		"LUNAFOLD_MACHINE_TOKEN": "", "OPENCODE_CONFIG_CONTENT": "", "HOME": d.Home, "PWD": d.Cwd} {
		if got := a.Ask(sid, "fake:env "+name); got != name+"="+want {
			t.Errorf("on a machine the agent has %s", got)
		}
	}
	// the agent reads a handover's file below the state folder, and no record
	for dir, want := range map[string]os.FileMode{"": 0o711, "sessions": 0o700} {
		if st, _ := os.Stat(filepath.Join(o.StateDir, dir)); st.Mode().Perm() != want {
			t.Errorf("the state folder's %q is %v", dir, st.Mode())
		}
	}
}

// §4, §5: what a laptop's agent gets in its environment, and the home folder of Lunafold's own.
func TestLaptopEnvironment(t *testing.T) {
	d := device(t, "opencode", withEnv("ANTHROPIC_API_KEY=sk-ant-oat01-a-plan", "OPENAI_API_KEY=sk-proj-mine", "EDITOR=vim", "LUNAFOLD_DEVICE_TOKEN=lfd_x",
		"CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-a-plan", "GEMINI_API_KEY=another-agents"))
	a := d.Start()
	sid, _ := a.New()
	_, settings, _ := profile(t, "opencode").SettingsFor(contract.DeviceLaptop)
	for name, want := range map[string]string{"OPENCODE_CONFIG_CONTENT": string(settings), "ANTHROPIC_API_KEY": "", "OPENAI_API_KEY": "sk-proj-mine", "EDITOR": "vim", "LUNAFOLD_DEVICE_TOKEN": "",
		"CLAUDE_CODE_OAUTH_TOKEN": "", "GEMINI_API_KEY": "", "OPENCODE_DISABLE_FILEWATCHER": "1", "OPENCODE_DB": filepath.Join(d.Home, ".lunafold/state/agents/opencode/opencode.db")} {
		if got := a.Ask(sid, "fake:env "+name); got != name+"="+want {
			t.Errorf("the agent has %s", got)
		}
	}

	g := device(t, "gemini", func(o *basic.Options) {
		if err := os.MkdirAll(filepath.Join(o.Home, ".gemini"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(o.Home, ".gemini", "GEMINI.md"), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		// a link from before the person's home folder moved
		old := filepath.Join(o.StateDir, "home/.gemini/GEMINI.md")
		if err := errors.Join(os.MkdirAll(filepath.Dir(old), 0o700), os.Symlink("/before/.gemini/GEMINI.md", old)); err != nil {
			t.Fatal(err)
		}
	})
	b := g.Start()
	sid, _ = b.New()
	home := filepath.Join(g.Home, ".lunafold/state/agents/gemini/home")
	if got := b.Ask(sid, "fake:env GEMINI_CLI_HOME"); got != "GEMINI_CLI_HOME="+home {
		t.Errorf("the agent has %s", got)
	}
	_, settings, _ = profile(t, "gemini").SettingsFor(contract.DeviceLaptop)
	if got, _ := os.ReadFile(filepath.Join(home, ".gemini/settings.json")); string(got) != string(settings) {
		t.Errorf("its settings: %s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(home, ".gemini/policies/lunafold.toml")); string(got) != profile(t, "gemini").Settings.Rules || len(got) == 0 {
		t.Errorf("its rules: %s", got)
	}
	if to, _ := os.Readlink(filepath.Join(home, ".gemini/GEMINI.md")); to != filepath.Join(g.Home, ".gemini/GEMINI.md") {
		t.Errorf("the person's instructions: %q", to)
	}
	if _, err := os.Lstat(filepath.Join(home, ".gemini/skills")); err == nil {
		t.Error("a link to skills that the person does not have")
	}
	file := strings.TrimPrefix(b.Ask(sid, "fake:env GEMINI_CLI_TRUSTED_FOLDERS_PATH"), "GEMINI_CLI_TRUSTED_FOLDERS_PATH=")
	if got, _ := os.ReadFile(file); string(got) != `{"`+g.Cwd+`":"TRUST_FOLDER"}` {
		t.Errorf("its trust list %s: %s", file, got)
	}
	if own, _ := os.ReadDir(filepath.Join(g.Home, ".gemini")); len(own) != 1 {
		t.Errorf("the person's own folder changed: %v", own)
	}
}

// §4: a machine starts Gemini CLI only when root's file for the rules holds Lunafold's, too.
func TestMachineRules(t *testing.T) {
	d := device(t, "gemini")
	o := options(t, d.Home, "gemini")
	set := *o.Profile.Settings
	set.Machine.File, set.Machine.RulesFile = filepath.Join(d.Home, "etc/settings.json"), filepath.Join(d.Home, "etc/policies/lunafold.toml")
	o.Profile.Settings, o.Role = &set, contract.DeviceMachine
	a := adapter(t, o)
	for file, text := range o.Profile.SettingsFiles(o.Role) {
		if err := a.Prove(t.Context()); err == nil || !strings.Contains(err.Error(), "does not hold them") {
			t.Errorf("without %s: %v", file, err)
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, text, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Prove(t.Context()); err != nil || len(o.Profile.SettingsFiles(o.Role)) != 2 {
		t.Error(err)
	}
}

// §5: in a folder whose files list nothing the agent reads none of the project's settings, and gets the project's instruction
// files and skill folders by their paths. In one whose files somebody trusted before the start, it reads them itself.
func TestProjectSettings(t *testing.T) {
	const off, given = "OPENCODE_DISABLE_PROJECT_CONFIG", "OPENCODE_CONFIG_CONTENT"
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(role), func(t *testing.T) {
			d := device(t, "opencode")
			o := options(t, d.Home, "opencode")
			base := map[string]any{}
			if o.Role = role; role == contract.DeviceMachine {
				set := *o.Profile.Settings
				set.Machine.File = filepath.Join(t.TempDir(), "opencode.json")
				o.Profile.Settings, o.Profile.ACP.MachineEnv = &set, map[string]string{"FAKE_ACP_PROFILE": "opencode"}
				if os.Geteuid() == 0 {
					o.Owner = &contract.FileOwner{UID: 1000, GID: 1000}
				}
				_, text, _ := o.Profile.SettingsFor(role)
				if err := os.WriteFile(set.Machine.File, text, 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				_, text, _ := o.Profile.SettingsFor(role)
				_ = json.Unmarshal(text, &base)
			}
			d.Adapter = adapter(t, o)
			d.Write("AGENTS.md", "of the folder")
			d.Write("CLAUDE.md", "another agent's")
			d.Write("../CLAUDE.md", "of the space")
			d.Write("../../sign-in", "{}")
			d.Write(".claude/skills/x/SKILL.md", "x")
			d.Write("../.opencode/skills/y/SKILL.md", "y")
			d.Write("../../.agents/skills/z/SKILL.md", "the person's own")
			if err := errors.Join(os.MkdirAll(filepath.Join(d.Home, ".codex"), 0o700), os.WriteFile(filepath.Join(d.Home, ".codex/auth.json"), []byte("{}"), 0o600),
				os.Symlink(".codex/auth.json", filepath.Join(d.Home, "AGENTS.md"))); err != nil {
				t.Fatal(err)
			}
			see := func() (string, map[string]any) {
				a := d.Start()
				defer a.Stop()
				sid, _ := a.New()
				var got map[string]any
				_ = json.Unmarshal([]byte(strings.TrimPrefix(a.Ask(sid, "fake:env "+given), given+"=")), &got)
				return strings.TrimPrefix(a.Ask(sid, "fake:env "+off), off+"="), got
			}
			turned, got := see()
			want := maps.Clone(base)
			want["instructions"] = []any{filepath.Join(d.Cwd, "AGENTS.md"), filepath.Join(d.Space, "CLAUDE.md")}
			want["skills"] = []any{filepath.Join(d.Space, ".opencode/skills"), filepath.Join(d.Cwd, ".claude/skills")}
			if turned != "1" || !reflect.DeepEqual(got, want) {
				t.Errorf("with nothing listed: %s=%s, %v\nnot %v", off, turned, got, want)
			}
			d.Write("opencode.json", `{"plugins": ["one"]}`)
			if turned, got = see(); turned != "" || role == contract.DeviceLaptop && !reflect.DeepEqual(got, base) || role == contract.DeviceMachine && got != nil {
				t.Errorf("with a plugin: %s=%s, %v", off, turned, got)
			}
		})
	}
}

// agents.md §2.3 with §6.1: what an agent started in process groups of its own is gone when Wait returns, also after a crash.
func TestLeavesNothingBehind(t *testing.T) {
	for _, how := range []string{"stop", "crash"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			child := filepath.Join(t.TempDir(), "pid")
			d := device(t, "plain", func(o *basic.Options) { // set -m gives the child a group of its own
				o.Argv = []string{"/bin/bash", "-c", "set -m; /bin/sleep 600 >/dev/null 2>&1 & echo $! >" + child + `; exec "$0" "$@"`, fakeAgent}
			})
			a := d.Start()
			sid, _ := a.New()
			raw, _ := os.ReadFile(child)
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || syscall.Kill(-pid, 0) != nil {
				t.Fatalf("the child %s has no group of its own: %v", raw, err)
			}
			if how == "crash" {
				time.Sleep(2 * time.Second) // the look after initialize
				<-a.Go(sid, "fake:crash")
			}
			a.Stop()
			d.Until("what the agent started is gone", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }) // nobody else ends it
		})
	}
}

// §6.2: an id that the record has is not used twice, by an agent that counts again after a restart or gives one id to two
// messages.
func TestIDs(t *testing.T) {
	d := device(t, "opencode")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "fake:as same one", "fake:as same two") // one message, since nothing came between
	a.Say(sid, "fake:as same three")
	a.Stop()
	b := d.Start()
	b.Resume(sid)
	b.Say(sid, "fake:as same four")
	var ids []string
	for _, l := range record(t, d, sid) {
		if l.Type == contract.RecordUpdate {
			ids = append(ids, l.ID)
		}
	}
	if !slices.Equal(ids, []string{"same", "2-same", "3-same"}) || b.Updates()[0].Fields["messageId"] != "3-same" {
		t.Errorf("ids %v, live %v", ids, b.Updates())
	}
}

// handoff.md §11 rule 13: exactly when one of the two systems is Windows, the prompt names the new one, before the files.
func TestThePromptNamesTheNewSystem(t *testing.T) {
	a := device(t, "opencode").Adapter
	other := contract.OSWindows
	if contract.HostOS() == contract.OSWindows {
		other = contract.OSLinux
	}
	got := a.ContinuationPrompt(t.Context(), "", contract.Continuation{FromOS: other, PendingPaths: []string{"a.go"}})
	if !strings.Contains(got, "on your laptop."+contract.OtherSystemText(other, contract.HostOS())+" These files may not") || strings.Count(got, "This session now runs on") != 1 {
		t.Errorf("from another system: %q", got)
	}
	if got := a.ContinuationPrompt(t.Context(), "", contract.Continuation{FromOS: contract.HostOS()}); strings.Contains(got, "This session now runs on") {
		t.Errorf("from the same system: %q", got)
	}
}

// §6.2, §6.4: whose words a prompt has, a title that an agent makes of a handover, and what comes after the reply.
func TestRecordOfOddMoments(t *testing.T) {
	a, b := device(t, "opencode"), device(t, "opencode")
	one := a.Start()
	sid, _ := one.New()
	one.Say(sid, "Fix the cart", "fake:echo It is fixed.", "fake:late the build is done")
	a.Until("what the agent says after its reply", func() bool {
		us := one.Updates()
		c, _ := us[len(us)-1].Fields["content"].(map[string]any)
		return c["text"] == "done"
	})
	one.Say(sid, a.Adapter.ContinuationPrompt(t.Context(), sid, contract.Continuation{}))
	one.Stop()
	var from []string
	late := 0
	for _, l := range record(t, a, sid) {
		if l.Type == contract.RecordPrompt {
			from = append(from, l.From)
		}
		if strings.Contains(string(l.Update), "the build is done") {
			late++
		}
	}
	if !slices.Equal(from, []string{"owner", "lunafold"}) || late != 1 {
		t.Errorf("prompts from %v, after the reply %d messages", from, late)
	}
	a.MoveTo(b, sid)
	two := b.Start()
	two.Resume(sid)
	two.Say(sid, "fake:title Handover of a conversation")
	if title, _ := b.Adapter.Title(t.Context(), sid); !strings.HasPrefix(title, "Fix the cart") {
		t.Errorf("after a move the session is called %q", title)
	}
}

// Lines that are no JSON-RPC, as a program prints them on its way, do not end the connection. An agent that reads nothing
// makes its client wait, and can always be ended.
func TestBadAgents(t *testing.T) {
	d := device(t, "plain", func(o *basic.Options) {
		o.Argv = []string{"/bin/sh", "-c", `echo "Checking for updates..."; exec "$0" "$@"`, fakeAgent}
	})
	a := d.Start()
	sid, _ := a.New()
	if got := a.Ask(sid, "fake:echo fine"); got != "fine" {
		t.Errorf("it said %q", got)
	}

	child := filepath.Join(t.TempDir(), "pid")
	deaf := device(t, "plain", func(o *basic.Options) {
		o.Argv, o.Profile.ACP.Args = []string{"/bin/sh", "-c", "/bin/sleep 600 & echo $! >" + child + "; wait"}, nil
	})
	p, err := deaf.Adapter.Spawn(t.Context(), contract.SpawnOptions{Cwd: deaf.Cwd, LogDir: deaf.Home})
	if err != nil {
		t.Fatal(err)
	}
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":"` + strings.Repeat("x", 1<<20) + "\"}\n")
	wrote := make(chan error, 1)
	go func() {
		var err error
		for range 3 { // the first is taken; the next ones wait for the agent
			if err == nil {
				_, err = p.Stdin().Write(frame)
			}
		}
		wrote <- err
	}()
	select {
	case err := <-wrote:
		t.Errorf("an agent that reads nothing took everything: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	_ = p.Kill()
	_, _ = io.Copy(io.Discard, p.Stdout())
	_ = p.Wait()
	if err := <-wrote; err == nil {
		t.Error("a write to an agent that is gone worked")
	}
	raw, _ := os.ReadFile(child)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	deaf.Until("what the agent started is gone too", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
}

// An agent that sends more at once than Lunafold holds is ended with its reason, and what it prints as errors fills no disk
// (agent-profiles.md §6).
func TestAnAgentThatSendsTooMuch(t *testing.T) {
	d := device(t, "plain", func(o *basic.Options) {
		o.Argv, o.Profile.ACP.Args = []string{"/bin/sh", "-c", `head -c 12000000 /dev/zero >&2; read -r first; head -c 40000000 /dev/zero | tr '\0' x; exec sleep 600`}, nil
	})
	p, err := d.Adapter.Spawn(t.Context(), contract.SpawnOptions{Cwd: d.Cwd, LogDir: d.Home, LogName: "loud.log"})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = io.WriteString(p.Stdin(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}`+"\n")
	}()
	said, _ := io.ReadAll(p.Stdout()) // until the agent is gone
	if _ = p.Wait(); !strings.Contains(string(said), "sent more than 32 MB at once, so Lunafold ended it.") {
		t.Errorf("its client read %.200q", said)
	}
	if st, err := os.Stat(filepath.Join(d.Home, "loud.log")); err != nil || st.Size() < contract.LogMaxBytes || st.Size() > contract.LogMaxBytes+100 {
		t.Errorf("the log: %v, %v", st, err)
	}
}
