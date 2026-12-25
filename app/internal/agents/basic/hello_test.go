//go:build !windows

package basic_test

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
)

// An agent of the list behind the adapter (agent-profiles.md §11.3 to §11.5), against the fake agent.

// own reads a file that the fake keeps for itself.
func own(home, name string) string {
	raw, _ := os.ReadFile(filepath.Join(home, ".fake-agent", name))
	return string(raw)
}

func fakeWithSignIn(o *basic.Options) { o.SignedIn = profiles.SignedIn }

// §11.4: what a hello says of each kind of agent. initialize alone is no pass, and nothing that the agent started is left.
func TestHello(t *testing.T) {
	for _, c := range []struct {
		flavor, modes, says string
		opened              bool
		wait                time.Duration
	}{
		{flavor: "listed", modes: "ask YOLO", opened: true},
		{flavor: "starts-free", modes: "YOLO ask", opened: true},
		{flavor: "no-modes", opened: true},
		{flavor: "needs-login"},
		{flavor: "terminal-login"},
		{flavor: "noisy", modes: "ask", opened: true},
		{flavor: "forks", modes: "ask", opened: true},
		{flavor: "slow", modes: "ask", opened: true},
		{flavor: "chatter", says: "initialize: it prints other things than answers"},
		{flavor: "mute", says: "initialize: no answer in time", wait: time.Second},
		{flavor: "loader", says: "session/new: no answer in time", wait: 2 * time.Second},
		{flavor: "wrong-version", modes: "ask", opened: true, says: "it says that it is version 9.9.9, and Lunafold installed version 1.0.0"},
	} {
		t.Run(c.flavor, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), cmp.Or(c.wait, time.Minute))
			defer cancel()
			r, err := basic.Hello(ctx, options(t, home, c.flavor))
			if c.says == "" && err != nil || c.says != "" && (!contract.IsCode(err, contract.CodeAgentStartFailed) || !strings.HasSuffix(err.Error(), "Acme Agent does not start: "+c.says)) {
				t.Fatalf("%v", err)
			}
			var modes []string
			for _, m := range r.Modes {
				modes = append(modes, m.ID)
			}
			if r.Opened != c.opened || r.NeedsSignIn != (c.says == "" && !c.opened) || strings.Join(modes, " ") != c.modes {
				t.Errorf("%+v", r)
			}
			var ways []string
			for _, w := range r.SignIn {
				ways = append(ways, w.Type+" "+w.ID+" "+strings.Join(w.Args, " "))
			}
			want := map[string][]string{"needs-login": {"agent browser ", "agent stuck "}, "terminal-login": {"terminal tty login"}}[c.flavor]
			if !slices.Equal(ways, want) {
				t.Errorf("ways to sign in %q", ways)
			}
			if got := own(home, "authenticate"); got != "" {
				t.Errorf("it got authenticate for %q", got)
			}
			if c.flavor == "forks" {
				pid, err := strconv.Atoi(strings.TrimSpace(own(home, "child")))
				for end := time.Now().Add(2 * time.Second); syscall.Kill(pid, 0) == nil && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					// it is dead, and nobody took note of that yet
				}
				if err != nil || syscall.Kill(pid, 0) != syscall.ESRCH {
					t.Errorf("the program %d that it started lives on: %v", pid, err)
				}
			}
			for _, f := range chats(&adaptertest.Device{Home: home}) {
				raw, _ := os.ReadFile(f)
				_, dir, _ := strings.Cut(string(raw), `"Cwd":"`)
				dir, _, _ = strings.Cut(dir, `"`)
				if _, err := os.Stat(dir); !strings.Contains(dir, "lunafold-hello-") || !os.IsNotExist(err) {
					t.Errorf("the folder %q of its hello: %v", dir, err)
				}
			}
		})
	}
}

// Gemini CLI lives on when its input closes, so one that a Lunafold left when it ended hard still works. The next Lunafold ends
// it before it starts another one, and leaves a program alone that has its number by now.
func TestAnAgentThatWasLeft(t *testing.T) {
	d := device(t, "gemini")
	running := basic.RunningDir(filepath.Join(d.Home, ".lunafold", "state", "agents", "gemini"))
	notes := func() []os.DirEntry { list, _ := os.ReadDir(running); return list }
	a := d.Start()
	sid, _ := a.New()
	if len(notes()) != 1 {
		t.Fatalf("%d notes of one agent", len(notes()))
	}
	note, pid := filepath.Join(running, notes()[0].Name()), a.Process.Pid()
	was, err := os.ReadFile(note)
	if err != nil {
		t.Fatal(err)
	}
	for _, began := range []string{"Mon Jan  1 00:00:00 2001", ""} {
		if err := os.WriteFile(note, []byte(began), 0o600); err != nil {
			t.Fatal(err)
		}
		if profiles.EndLeft(running); len(notes()) != 0 {
			t.Errorf("a note of %q stays", began)
		}
		a.Say(sid, "still here?")
	}
	if err := os.WriteFile(note, was, 0o600); err != nil {
		t.Fatal(err)
	}
	profiles.EndLeft(running)
	d.Until("the agent that was left has ended", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	if len(notes()) != 0 {
		t.Error("its note stays")
	}

	b := d.Start()
	if len(notes()) != 1 {
		t.Error("the next one has no note")
	}
	b.Stop()
	d.Until("an agent that ended has no note", func() bool { return len(notes()) == 0 })
}

// A caller that goes away ends the hello and the agent at once.
func TestHelloStopped(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	began := time.Now()
	if _, err := basic.Hello(ctx, options(t, home, "mute")); err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Error(err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("it took %s", took)
	}
}

// §11.3: no session works in a mode that is not offered, also of an agent that starts in one or that named none to the list.
func TestListedModes(t *testing.T) {
	for _, c := range []struct{ flavor, says string }{{"listed", ""}, {"starts-free", ""}, {"needs-login", ""}, {"only-free", "all its modes may ask nobody (yolo, autopilot)"}} {
		t.Run(c.flavor, func(t *testing.T) {
			d := device(t, c.flavor)
			signInBefore(t, d.Home)
			a := d.Start()
			sid, res, err := a.NewSession(t.Context(), d.Cwd)
			if c.says != "" {
				if err == nil || !strings.Contains(err.Error(), c.says) {
					t.Errorf("%v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := string(res); !strings.Contains(got, `"currentModeId":"ask"`) || strings.Contains(got, "YOLO") {
				t.Errorf("the start says %s", got)
			}
			if raw, _ := os.ReadFile(chats(d)[0]); !strings.Contains(string(raw), `"Mode":"ask"`) {
				t.Errorf("the agent itself is in another mode: %s", raw)
			}
			if err := a.SetMode(t.Context(), sid, "YOLO"); err == nil {
				t.Error("it went to a mode that asks nobody")
			}
			if a.Say(sid, "fake:echo hi"); d.Adapter.SessionMode(t.Context(), sid) != "ask" {
				t.Errorf("the prompt ran in %q", d.Adapter.SessionMode(t.Context(), sid))
			}
		})
	}
}

// An agent that has no modes starts without one, goes on before its first prompt, and moves.
func TestNoModes(t *testing.T) {
	d, other := device(t, "no-modes"), device(t, "no-modes")
	a := d.Start()
	sid, m := a.New()
	if m.CurrentModeID != "" || len(m.AvailableModes) != 0 {
		t.Errorf("modes %+v", m)
	}
	a.Stop()
	b := d.Start()
	b.Resume(sid)
	b.Say(sid, "the first prompt")
	b.Stop()
	d.MoveTo(other, sid)
	c := other.Start()
	c.Resume(sid)
	c.Say(sid, "the second prompt")
	if _, last := heard(t, other); !strings.Contains(last, "the first prompt") || !strings.HasSuffix(last, "\nthe second prompt") {
		t.Errorf("on the other device it got %.400q", last)
	}
}

// §6.1: an agent that has no word of ACP for a missing sign-in says it in its own, in a hello as in a session.
func TestHelloOwnWords(t *testing.T) {
	o := options(t, t.TempDir(), "signed-out")
	o.Profile.Listed.Version = "2.6.6"
	if r, err := basic.Hello(t.Context(), o); err != nil || !r.NeedsSignIn || r.Opened {
		t.Errorf("%+v %v", r, err)
	}
}

// §11.2: a copy that changed itself starts no session.
func TestListedVersion(t *testing.T) {
	if err := startError(t, device(t, "wrong-version")); err == nil || !strings.Contains(err.Error(), "it says that it is version 9.9.9, and Lunafold installed version 1.0.0") {
		t.Error(err)
	}
}

// §11.3: it gets its own variables of the list, and nothing of the person's that looks like a secret, by its name or its value.
func TestListedEnvironment(t *testing.T) {
	d := device(t, "listed", withEnv("ANTHROPIC_API_KEY=sk-ant-api03-x", "OPENAI_API_KEY=sk-x", "GEMINI_API_KEY=x", "LUNAFOLD_TOKEN=x", "ACME_UPDATES=on", "MINE=yes",
		"AWS_SECRET_ACCESS_KEY=x", "GITHUB_TOKEN=x", "npm_config__authToken=x", "CURSOR_API_KEY=x", "MY_LOGIN=ghp_"+strings.Repeat("a1B2", 9), "SSH_AUTH_SOCK=/s", "GIT_AUTHOR_NAME=me",
		"OPENAI_API_KEY_2=x", "DATABASE_URL=postgres://me:hunter22@db/x", "ANTHROPIC_CUSTOM_HEADERS=Authorization: Bearer abcdefgh12345678"))
	a := d.Start()
	sid, _ := a.New()
	for name, want := range map[string]string{"ANTHROPIC_API_KEY": "", "OPENAI_API_KEY": "", "GEMINI_API_KEY": "", "LUNAFOLD_TOKEN": "", "ACME_UPDATES": "off", "MINE": "yes",
		"AWS_SECRET_ACCESS_KEY": "", "GITHUB_TOKEN": "", "npm_config__authToken": "", "CURSOR_API_KEY": "", "MY_LOGIN": "", "SSH_AUTH_SOCK": "/s", "GIT_AUTHOR_NAME": "me",
		"OPENAI_API_KEY_2": "", "DATABASE_URL": "", "ANTHROPIC_CUSTOM_HEADERS": ""} {
		if got := a.Ask(sid, "fake:env "+name); got != name+"="+want {
			t.Errorf("it has %q", got)
		}
	}
}
