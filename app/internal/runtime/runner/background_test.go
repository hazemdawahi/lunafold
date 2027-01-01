package runner

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// These tests run a server without sessions of our own (machine.md §1.10). None sets LUNAFOLD_ACP_AGENT_COMMAND, which
// leaves the installs out by itself.

// agentWords stands in every file of an agent that the hub has.
const agentWords = "only on the computers"

// asked are the calls of the stand-ins for npm and claude.
func asked(t *testing.T, log string) []string {
	t.Helper()
	return strings.Fields(strings.ReplaceAll(readFile(log), " ", "_"))
}

// callsOfAgents puts stand-ins for npm and claude first on PATH, which fail and write down how they were called.
func callsOfAgents(t *testing.T) (log string) {
	t.Helper()
	bin := t.TempDir()
	log = filepath.Join(bin, "calls")
	for _, name := range []string{"npm", "claude"} {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> '" + log + "'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	return log
}

// withWords are the files below dir that hold agentWords.
func withWords(t *testing.T, dir string) (found []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.Contains(readFile(p), agentWords) {
			found = append(found, p)
		}
		return nil // a file that went away meanwhile
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func namesAnAgent(ns string) bool { return strings.HasPrefix(ns, contract.IDPrefixAgentNamespace) }

// A computer has a conversation, a memory, a history and settings in the hub. A server gets its project and nothing of
// these, with the program's own Claude Code and agent state in it: not in an hour, and npm and claude are never called.
// With sessions of our own the same server gets them, so the look finds what it looks for.
func TestAServerWithoutSessionsHasNothingOfAnAgent(t *testing.T) {
	for name, off := range map[string]bool{"without sessions": true, "with sessions": false} {
		t.Run(name, func(t *testing.T) {
			calls := callsOfAgents(t)
			t.Setenv("HOME", t.TempDir())
			p := newPowerRig(t)
			clock := fakes.NewClock(time.Now())
			p.opts.BackgroundOnly, p.opts.Clock = off, clock
			p.opts.InstallLocked, p.opts.InstallClaude = nil, nil // the real ones call npm
			for _, pkg := range []string{"acp", "claude-code"} {
				writeTestFile(t, filepath.Join(p.opts.ManifestDir, pkg, "package.json"), "{}")
			}
			p.opts.HealthEvery = 0
			c := &p.opts.Components
			var files contract.Syncer
			c.Syncer = func(d contract.SyncDeps) (s contract.Syncer, err error) {
				s, err = lfsync.New(d)
				files = s
				return s, err
			}
			c.Adapter, c.AgentSync = nil, agentstate.New
			c.AgentAdapter = func(o node.AdapterOptions) (contract.AgentAdapter, error) {
				return claude.New(claude.Options{Role: o.Role, Executable: o.Executable, ConfigDir: o.ConfigDir, Home: o.Home, TmpRoot: o.TmpRoot,
					ToolDataDir: o.DataDir, AgentHome: o.AgentHome, BackgroundOnly: off})
			}
			ns := contract.AgentNamespace(claude.Kind)
			for file, text := range map[string]string{
				"config/CLAUDE.md":                          agentWords,
				"config/settings.json":                      `{"env":{"NOTE":"` + agentWords + `"}}`,
				"agent-memory/notes.md":                     agentWords,
				"memory/spc_1/_root/MEMORY.md":              agentWords,
				"sessions/" + moveSID + "/transcript.jsonl": `{"type":"user","message":{"role":"user","content":"` + agentWords + `"}}` + "\n",
			} {
				commitFile(t, p.hub.Storage, ns, file, text)
			}
			if off {
				commitFile(t, p.hub.Storage, "spc_1", "main.go", "package main", p.onList(t).M[0])
			} else {
				commitFile(t, p.hub.Storage, "spc_1", "main.go", "package main")
			}

			quit, ended := make(chan struct{}), make(chan struct{})
			t.Cleanup(func() { close(quit); <-ended })
			go func() { // the time of the server
				defer close(ended)
				for {
					select {
					case <-quit:
						return
					case <-time.After(2 * time.Millisecond):
						clock.Advance(time.Second)
					}
				}
			}()
			p.start()
			if off {
				// A server has only what ran there: the first command, here in the linked folder itself, asks for it like this.
				eventually(t, "the project of the first command", func() bool { return files.Use(t.Context(), "spc_1", "") == nil })
			}
			eventually(t, "the project's file", func() bool { return readFile(filepath.Join(p.dir, "main.go")) == "package main" })
			if !off {
				eventually(t, "the agent's files, and a call of npm", func() bool {
					return len(withWords(t, p.opts.Env.Home)) > 2 && len(asked(t, calls)) > 0
				})
				return
			}
			ready := clock.Now()
			for clock.Now().Sub(ready) < time.Hour {
				time.Sleep(20 * time.Millisecond)
			}

			if got := asked(t, calls); len(got) > 0 {
				t.Errorf("a server without an agent called %q", got)
			}
			if got := append(withWords(t, p.opts.Env.Home), withWords(t, p.data)...); len(got) > 0 {
				t.Errorf("of the agent there are %q", got)
			}
			for _, dir := range []string{"claude", "acp", "agents", "agent-records", "npm-global"} {
				if in, err := os.ReadDir(filepath.Join(p.data, dir)); err != nil || len(in) > 0 {
					t.Errorf("%s has %v %v", dir, in, err)
				}
			}
			for _, h := range p.router.Hellos() {
				if h.Agents == nil || len(h.Agents) > 0 || slices.ContainsFunc(keys(h.Heads), namesAnAgent) ||
					!slices.Equal(h.Capabilities, []contract.Capability{contract.CapabilitySetupSync, contract.CapabilityPower, contract.CapabilityPorts, contract.CapabilityData, contract.CapabilityJobs,
						contract.CapabilityKeepHere, contract.CapabilityJobStart}) {
					t.Fatalf("hello %+v", h)
				}
			}
			all := statuses(p.router)
			for _, st := range all {
				if len(st.Agents) > 0 || slices.ContainsFunc(st.Sync.Namespaces, func(s contract.NamespaceSyncStatus) bool { return namesAnAgent(s.Namespace) }) {
					t.Fatalf("a status names the agent: %+v", st)
				}
			}
			if last := all[len(all)-1]; last.Sync.State != contract.SyncIdle || last.Hardware == nil || last.Power == nil {
				t.Errorf("after an hour the server says %+v", last)
			}
			if h := p.health(t); h.State != StateReady || !h.Quiet || h.Sync == nil || len(h.Sync.AgentFiles) > 0 {
				t.Errorf("health %+v", h)
			}
			p.order(contract.OffOrder{Step: contract.OffSave})
			if st := p.want(0, contract.OffSave, contract.OffSaved); st.Left != nil {
				t.Errorf("a stop leaves %+v", st.Left)
			}
		})
	}
}

func keys[V any](m map[string]V) (out []string) {
	for k := range m {
		out = append(out, k)
	}
	return out
}

// On a server of its own, as root, nothing is installed or linked and no tool is set up, no sign-in is ended, and the
// agent state is never asked. The server is ready without them, with a token of its own.
func TestAServerWithoutSessionsWaitsForNoAgent(t *testing.T) {
	calls := callsOfAgents(t)
	g := newRig(t, func(e *Env) {
		e.Provider = "own"
		e.Credential = &contract.AgentCredential{Kind: contract.AuthAPIKey, Value: "sk-ant-api03-FAKE"} // it would end a login
	})
	yes := true
	g.opts.BackgroundOnly = true
	g.opts.Chown, g.opts.Lchown = &yes, func(string, int, int) error { return nil }
	g.opts.InstallLocked = func(context.Context, string, string) error {
		t.Error("the runner installs an agent")
		return os.ErrPermission
	}
	writeTestFile(t, filepath.Join(g.root, "home", "luna", ".claude", ".credentials.json"), "{}")
	if err := os.MkdirAll(filepath.Join(g.root, "usr", "local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	ad := &toolAdapter{Adapter: fakes.NewAdapter()}
	ad.Auth.OK = true
	g.opts.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return ad, nil }
	var rotated atomic.Int32
	g.router.Handle("POST /v1/devices/dev_01test/rotate-token", func(w http.ResponseWriter, _ *http.Request) {
		rotated.Add(1)
		_ = json.NewEncoder(w).Encode(contract.TokenResponse{Token: "lfd_FAKE-rotated"})
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if rotated.Load() != 1 {
		t.Errorf("ready after %d rotations of the token", rotated.Load())
	}
	eventually(t, "the word that it is ready", func() bool { return len(fakews.OfType[*contract.PresenceAwakeMsg](g.router)) == 1 })
	time.Sleep(200 * time.Millisecond) // some looks of the health loop
	if got := g.agent.Calls(); len(got) > 0 {
		t.Errorf("the agent state was asked: %+v", got)
	}
	if got := asked(t, calls); len(got) > 0 || ad.calls.Load() > 0 {
		t.Errorf("calls %q, %d tool setups", got, ad.calls.Load())
	}
	if _, err := os.Lstat(filepath.Join(g.root, "usr", "local", "bin", "claude")); !os.IsNotExist(err) {
		t.Errorf("claude is on PATH: %v", err)
	}
	if st, _ := ad.AuthStatus(context.Background()); !st.OK {
		t.Error("the agent was signed out")
	}
}

// A stop in the first second, before the server said that it is ready: every file of the project is with the hub, the
// server says saved without a question, and nobody asks an agent, whose state here would refuse.
func TestAStopInTheFirstSecondWithoutSessions(t *testing.T) {
	for _, how := range []string{"from the dashboard", "from the host"} {
		t.Run(how, func(t *testing.T) {
			p := newPowerRig(t)
			p.opts.BackgroundOnly = true
			p.onList(t)
			p.opts.StopBudget = 15 * time.Second
			p.agent.refused.Store(true)
			const files = 100
			p.write(files) // made while the server was away from the hub
			if how == "from the host" {
				p.hub.perPut.Store(int64(20 * time.Millisecond))
			}
			stop, done := p.run(t)
			// The first welcome brings the project's folder, and the runner says hello again with it. The hub gives an order that
			// was lost with a connection again after the next hello; this one says it once, so it waits for that.
			eventually(t, "the welcome after the folder is known", func() bool {
				said := p.router.Hellos()
				return len(said) > 0 && len(said[len(said)-1].Paths.Spaces) > 0 && len(p.router.Welcomed()) == len(said)
			})
			p.order(contract.OffOrder{Step: contract.OffSave})
			if how == "from the host" { // it goes off in the middle of the save
				eventually(t, "the save on its way", func() bool { return p.hub.puts.Load() > 0 })
				stop()
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(slowMachine):
					t.Fatal("the runner did not stop")
				}
			} else {
				if st := p.want(0, contract.OffSave, contract.OffSaved); st.Left != nil {
					t.Errorf("left %+v", st.Left)
				}
				p.order(contract.OffOrder{Step: contract.OffOff})
				p.want(0, contract.OffOff, contract.OffGoing)
				if got := p.helper(); !slices.Equal(got, []string{"poweroff any"}) {
					t.Errorf("the helper was asked %q", got)
				}
			}
			if left := p.missing(files); len(left) > 0 {
				t.Errorf("the hub misses %d files", len(left))
			}
			if got := p.agent.Calls(); len(got) > 0 || p.agent.flushed.Load() > 0 {
				t.Errorf("the agent state was asked: %+v", got)
			}
		})
	}
}

// Without anything of an agent (launch.md) the server gets no folder of one either, not even an empty one.
func TestAServerGetsNoFolderOfAnAgent(t *testing.T) {
	for name, sleeping := range map[string]contract.Sleeping{"asleep": contract.SleepingIn(nil), "awake": nil} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t, func(e *Env) { e.Provider = "own" })
			g.opts.BackgroundOnly, g.opts.Sleeping = true, sleeping
			g.run(t)
			eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
			home := filepath.Join(g.root, "home", "luna")
			if _, err := os.Lstat(home); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(home, ".claude")); (err == nil) != (sleeping == nil) {
				t.Errorf("~/.claude: %v", err)
			}
		})
	}
}
