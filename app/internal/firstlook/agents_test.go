//go:build !windows

package firstlook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// standIn puts a shell script in the place of an agent's program, in the one folder of the PATH.
func (w *world) standIn(p contract.AgentProfile, script string) (program string) {
	w.t.Helper()
	program = filepath.Join(w.path("/bin"), p.Find.Commands[0])
	w.file(program, "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(program, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.o.Environ = append(w.o.Environ, "PATH="+w.path("/bin"))
	return program
}

// look returns the agents, and fails when the look takes too long.
func (w *world) look() contract.FirstLook {
	w.t.Helper()
	start := time.Now()
	l, err := Look(w.t.Context(), w.o)
	if took := time.Since(start); err != nil || took > contract.SetupLookMs*time.Millisecond {
		w.t.Errorf("the look took %v, %v", took, err)
	}
	return l
}

func says(signedIn bool, err error) func(contract.AgentProfile, string) (bool, error) {
	return func(contract.AgentProfile, string) (bool, error) { return signedIn, err }
}

func TestAgents(t *testing.T) {
	p := sessionAgent(t)
	version := p.Find.TestedUpTo
	var login []string
	for _, way := range p.SignIn.Ways {
		if way.Way == "own_login" && slices.Contains(way.On, contract.DeviceLaptop) {
			login = way.Args
		}
	}
	if login == nil {
		t.Fatal("the shown agent has no sign-in of its own on a computer")
	}
	notAsked := func(contract.AgentProfile, string) (bool, error) {
		t.Error("it was asked whether it is signed in")
		return true, nil
	}
	for name, c := range map[string]struct {
		script   string
		signedIn func(contract.AgentProfile, string) (bool, error)
		want     func(a *contract.LookAgent, program string)
	}{
		"signed in": {"echo " + version, says(true, nil), func(a *contract.LookAgent, _ string) {
			a.Version, a.State = &version, contract.LookSignedIn
		}},
		"signed out": {"echo " + version, says(false, nil), func(a *contract.LookAgent, program string) {
			a.Version, a.State, a.SignIn = &version, contract.LookSignedOut, &contract.LookSignIn{Program: program, Args: login}
		}},
		"does not say whether": {"echo " + version, says(false, errors.New("no")), func(a *contract.LookAgent, _ string) {
			a.Version = &version
		}},
		"too old": {"echo 0.1.2", notAsked, func(a *contract.LookAgent, _ string) {
			old := "0.1.2"
			a.Version, a.State, a.MinVersion = &old, contract.LookTooOld, &p.Find.MinVersion
		}},
		"no version":  {"echo hello", notAsked, func(*contract.LookAgent, string) {}},
		"it fails":    {"echo " + version + "; exit 3", notAsked, func(*contract.LookAgent, string) {}},
		"no answer":   {"exit 0", notAsked, func(*contract.LookAgent, string) {}},
		"not started": {"exit 127", notAsked, func(*contract.LookAgent, string) {}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "darwin")
			w.o.Cwd = w.home
			program := w.standIn(p, c.script)
			w.o.SignedIn = func(p contract.AgentProfile, asked string) (bool, error) {
				if asked != program {
					t.Errorf("%s was asked, want %s", asked, program)
				}
				return c.signedIn(p, asked)
			}
			want := contract.LookAgent{Kind: p.Kind, Name: p.Name, Command: p.Find.Commands[0], State: contract.LookUnknown}
			c.want(&want, program)
			l := w.look()
			if !l.Complete || !reflect.DeepEqual(l.Agents, []contract.LookAgent{want}) {
				t.Errorf("%+v, complete %v, want %+v", l.Agents, l.Complete, want)
			}
		})
	}
}

// Which agents are in the answer: those that are on without an Add and that this computer has, in the order of the profiles. A
// program in the project you are in, or in the folder that you named, is not the person's.
func TestWhichAgents(t *testing.T) {
	kinds := func(l contract.FirstLook) string {
		var out []string
		for _, a := range l.Agents {
			out = append(out, a.Kind)
		}
		return strings.Join(out, " ")
	}
	w := newWorld(t, "darwin")
	w.o.Cwd, w.o.SignedIn = w.home, says(true, nil)
	if l := w.look(); l.Agents == nil || len(l.Agents) != 0 {
		t.Errorf("no agent is here: %+v", l.Agents)
	}
	var on, all []string
	for _, p := range w.o.Profiles {
		w.standIn(p, "echo "+p.Find.TestedUpTo)
		if all = append(all, p.Kind); p.On() {
			on = append(on, p.Kind)
		}
	}
	if got := kinds(w.look()); got != strings.Join(on, " ") {
		t.Errorf("%s, want those that are on: %s", got, on)
	}
	for i := range w.o.Profiles {
		w.o.Profiles[i].Shown, w.o.Profiles[i].Level = true, contract.AgentLevelFull
	}
	if got := kinds(w.look()); got != strings.Join(all, " ") {
		t.Errorf("%s, want all: %s", got, all)
	}
	w.make("R /bin", "D ~/dev/app")
	for cwd, want := range map[string]string{"/bin": "", "/bin/deeper": "", "~/dev/app": strings.Join(all, " ")} {
		w.o.Cwd = w.dir(w.path(cwd))
		if got := kinds(w.look()); got != want {
			t.Errorf("in %s: %q, want %q", cwd, got, want)
		}
	}
	w.o.Cwd, w.o.Folder = w.home, w.path("/bin")
	if got := kinds(w.look()); got != "" {
		t.Errorf("the folder of the programs is named: %q", got)
	}

	// A home folder that is a repository is no project: the person's programs are in it. A worktree is one.
	p := sessionAgent(t)
	for _, c := range []struct{ there, tools, want string }{
		{"R ~", "~/tools", p.Kind}, {"W ~/dev/fix -> ~/dev/app", "~/dev/fix/tools", ""}, {"W ~/dev/fix -> ~/dev/app", "~/dev/app/tools", ""}} {
		w := newWorld(t, "darwin")
		w.make(c.there, "D ~/dev/fix")
		w.o.Cwd, w.o.SignedIn = w.path("~/dev/fix"), says(true, nil)
		program := w.path(c.tools) + "/" + p.Find.Commands[0]
		w.file(program, "#!/bin/sh\necho "+p.Find.TestedUpTo+"\n")
		os.Chmod(program, 0o755)
		w.o.Environ = append(w.o.Environ, "PATH="+w.path(c.tools))
		if got := kinds(w.look()); got != c.want {
			t.Errorf("%s with programs in %s: %q, want %q", c.there, c.tools, got, c.want)
		}
	}

	// Of an agent that was not looked for in time nobody knows whether it is here.
	over, stop := context.WithCancel(t.Context())
	stop()
	if list, all := askAgents(over, over, w.o, nil); all || len(list) > 0 {
		t.Errorf("no time: %+v, all %v", list, all)
	}
}

// What starts the sign-in of an agent is its own way on a computer, also when it is not the first way, or needs no words.
func TestOwnSignIn(t *testing.T) {
	on := func(way string, args []string, on ...contract.DeviceKind) contract.ProfileSignInWay {
		return contract.ProfileSignInWay{Way: way, Args: args, On: on}
	}
	w := newWorld(t, "darwin")
	p := sessionAgent(t)
	w.o.Cwd, w.o.SignedIn = w.home, says(false, nil)
	program := w.standIn(p, "echo "+p.Find.TestedUpTo)
	for name, c := range map[string]struct {
		ways []contract.ProfileSignInWay
		want *contract.LookSignIn
	}{
		"none":      {nil, nil},
		"none here": {[]contract.ProfileSignInWay{on("own_login", []string{"there"}, contract.DeviceMachine), on("key", []string{"key"}, contract.DeviceLaptop)}, nil},
		"later": {[]contract.ProfileSignInWay{on("key", []string{"key"}, contract.DeviceLaptop), on("own_login", []string{"there"}, contract.DeviceMachine),
			on("own_login", []string{"here"}, contract.DeviceMachine, contract.DeviceLaptop), on("own_login", []string{"last"}, contract.DeviceLaptop)},
			&contract.LookSignIn{Program: program, Args: []string{"here"}}},
		"no words": {[]contract.ProfileSignInWay{on("own_login", nil, contract.DeviceLaptop)}, &contract.LookSignIn{Program: program, Args: []string{}}},
	} {
		p.SignIn.Ways = c.ways
		w.o.Profiles = []contract.AgentProfile{p}
		if l := w.look(); len(l.Agents) != 1 || l.Agents[0].State != contract.LookSignedOut || !reflect.DeepEqual(l.Agents[0].SignIn, c.want) {
			t.Errorf("%s: %+v, want %+v", name, l.Agents, c.want)
		}
	}
}

// An agent that the person added has no command that says something.
func TestOwnAgent(t *testing.T) {
	w := newWorld(t, "darwin")
	dir := w.path("~/.lunafold/agents")
	w.file(dir+"/acme.json", `{"name":"Acme","command":["acme-cli","acp"],"modesThatAsk":["ask"]}`)
	ps, problems := profiles.Load(dir, func(string) string { return "" })
	if len(problems) > 0 || len(ps) == 0 {
		t.Fatalf("%+v", problems)
	}
	own := ps[len(ps)-1]
	w.standIn(own, "echo started >> "+w.path("/started"))
	w.o.Cwd, w.o.Profiles, w.o.SignedIn = w.home, ps, says(true, nil)
	want := []contract.LookAgent{{Kind: own.Kind, Name: "Acme", Command: "acme-cli", State: contract.LookUnknown}}
	if l := w.look(); !reflect.DeepEqual(l.Agents, want) {
		t.Errorf("%+v, want %+v", l.Agents, want)
	}
	if _, err := os.Stat(w.path("/started")); err == nil {
		t.Error("it was started")
	}
}

// An agent that hangs counts as "does not say", and holds nothing up: neither the folders nor the other agents.
func TestAgentsHang(t *testing.T) {
	alive := func(pid int) bool { return syscall.Kill(pid, 0) == nil }
	for name, script := range map[string]string{
		"with a child": "/bin/sleep 60 & echo $! > PID; wait",
		// Job control gives the child a group of its own, so it stays, and holds the output open.
		"with a child that got away": "set -m; /bin/sleep 60 & echo $! > PID; wait",
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "darwin")
			w.make("RS ~/dev/app", "RS ~/dev/site")
			w.o.Cwd, w.o.SignedIn = w.home, says(true, nil)
			for i := range w.o.Profiles {
				w.o.Profiles[i].Shown, w.o.Profiles[i].Level = true, contract.AgentLevelFull
				w.standIn(w.o.Profiles[i], "echo "+w.o.Profiles[i].Find.TestedUpTo)
			}
			slow := w.o.Profiles[1]
			pidFile := w.path("/pid")
			w.standIn(slow, strings.ReplaceAll(script, "PID", pidFile))
			l := w.look()
			text, _ := os.ReadFile(pidFile)
			pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
			if err != nil {
				t.Fatal("it was not started: ", err)
			}
			if name == "with a child" {
				for end := time.Now().Add(5 * time.Second); alive(pid) && time.Now().Before(end); { // killed, and the system may need a moment
					time.Sleep(5 * time.Millisecond)
				}
				if alive(pid) {
					t.Error("the program's child is still there")
				}
			} else {
				syscall.Kill(pid, syscall.SIGKILL)
			}
			if got, want := w.answer(l), "refused ~ home, most_used ~/dev 2 ~/dev/site, new ~/my-workspace 0 -"; got != want {
				t.Errorf("the folders: %s, want %s", got, want)
			}
			if len(l.Agents) != len(w.o.Profiles) {
				t.Fatalf("%d agents, want %d", len(l.Agents), len(w.o.Profiles))
			}
			for i, a := range l.Agents {
				want := contract.LookSignedIn
				if i == 1 || w.o.Profiles[i].SignIn.Status == nil { // the slow one, and one that cannot be asked
					want = contract.LookUnknown
				}
				if a.State != want {
					t.Errorf("%s: %s, want %s", a.Kind, a.State, want)
				}
			}
		})
	}
}

// An agent may renew its sign-in while it is asked. One that takes long is unknown, and goes on.
func TestSignInGoesOn(t *testing.T) {
	w := newWorld(t, "darwin")
	p := sessionAgent(t)
	w.o.Cwd = w.home
	w.standIn(p, "echo "+p.Find.TestedUpTo)
	release, ended := make(chan struct{}), make(chan string, 1)
	w.o.SignedIn = func(_ contract.AgentProfile, program string) (bool, error) {
		<-release
		ended <- program
		return true, nil
	}
	l := w.look()
	if len(l.Agents) != 1 || l.Agents[0].State != contract.LookUnknown || l.Agents[0].Version == nil || !l.Complete {
		t.Errorf("%+v, complete %v", l.Agents, l.Complete)
	}
	close(release)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the check did not end")
	}
}

// Each looks at several things side by side, and ends with its context.
func TestEach(t *testing.T) {
	in := make([]int, 100)
	for i := range in {
		in[i] = i
	}
	sum := 0
	if !each(t.Context(), in, func(i int) int { return i * i }, func(n int) { sum += n }) || sum != 328350 {
		t.Errorf("the sum is %d", sum)
	}
	if !each(t.Context(), nil, func(i int) int { return i }, func(int) { t.Error("nothing was asked for") }) {
		t.Error("nothing did not come")
	}
	if _, ok := try(t.Context(), func() error { return fmt.Errorf("x") }); !ok {
		t.Error("try did not come back")
	}
}
