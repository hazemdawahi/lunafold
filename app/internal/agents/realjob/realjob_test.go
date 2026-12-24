//go:build unix

// Package realjob does the real job of agent-profiles.md §11.4 with the agents that most people use: a small project with
// a bug, and a stand-in for the model that costs nothing. It checks from outside, through the general adapter and the
// runtime's own ACP client, whether the agent asks before it changes something, takes a No, stops, and goes on after a
// crash and on another device.
//
// The real programs run only in the containers of tools/agents/realjob.sh, where nothing of a person's is.
package realjob

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/agentlist"
	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

// programs is the folder of the installed agents. TestInstall fills it and needs a network, TestRealJob starts them and
// needs none.
func programs(t *testing.T) string {
	dir := os.Getenv("LUNAFOLD_REAL_AGENTS")
	if dir == "" {
		t.Skip("LUNAFOLD_REAL_AGENTS is not set: see tools/agents/realjob.sh")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Fatal("foreign agents start only in a container")
	}
	return dir
}

// role is what the agents run on: a computer, or a machine with the settings that TestRootSettings wrote.
var role = contract.DeviceKind(cmp.Or(os.Getenv("LUNAFOLD_REAL_AGENTS_ROLE"), string(contract.DeviceLaptop)))

// TestRootSettings writes what root owns on a machine to where the agents read it, while the image of one is built.
func TestRootSettings(t *testing.T) {
	if role != contract.DeviceMachine || os.Geteuid() != 0 {
		t.Skip("only root writes the settings of a machine")
	}
	for _, p := range contract.AgentProfiles() {
		for file, text := range p.SettingsFiles(role) {
			if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, text, 0o644)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// agent is what the job knows of one agent: how its own public settings point it at the stand-in, its tools, and what a
// project's own files can say to make it ask nobody.
type agent struct {
	kind string
	// settings writes the person's settings into home and returns the variables that point it at the stand-in.
	settings func(t *testing.T, home, url string, argv []string) map[string]string
	keys     map[string]string // that Lunafold holds
	byModel  string            // the mode in which a model answers in the owner's place, as its pages say
	read     func(path string) step
	edit     func(path, old, new string) step
	shell    func(command string) step
	helper   func(task string) step // starts a subagent, for an agent whose settings do not stop that
	allows   map[string]string      // files of a project
	server   bool                   // it is tried as on a server too, where root owns its settings: OpenCode's refuse a stand-in
}

func TestInstall(t *testing.T) {
	dir := programs(t)
	for _, a := range agents {
		t.Run(a.kind, func(t *testing.T) {
			_, argv, err := program(t.Context(), a.kind, dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Log(argv)
		})
	}
}

// program installs an agent, or finds the complete copy, the way the product does.
func program(ctx context.Context, kind, dir string) (contract.AgentProfile, []string, error) {
	if l, ok := contract.ListedAgentOf(kind); ok {
		tools := profiles.NewScanner(os.Getenv("PATH"), func() []string { return nil }, contract.SystemClock)
		argv, err := tools.InstallListed(ctx, l, dir, contract.AgentSystem(runtime.GOOS, runtime.GOARCH))
		return l.Profile(), argv, err
	}
	p, _ := contract.AgentProfileOf(kind)
	argv, err := profiles.Install(ctx, p, dir, os.Getenv("LUNAFOLD_REAL_AGENTS_LOCKFILES"))
	return p, argv, err
}

func TestRealJob(t *testing.T) {
	dir := programs(t)
	results := agentlist.Results{System: contract.AgentSystem(runtime.GOOS, runtime.GOARCH), Day: time.Now().UTC().Format(time.DateOnly)}
	for _, a := range agents {
		t.Run(a.kind, func(t *testing.T) {
			if role == contract.DeviceMachine && !a.server {
				t.Skip("it is not tried as on a server")
			}
			p, argv, err := program(t.Context(), a.kind, dir)
			if err != nil {
				t.Fatal(err)
			}
			j := &job{T: t, agent: a, profile: p, argv: argv, model: newModel(t)}
			modes := j.run()
			if p.Listed != nil && !t.Failed() {
				results.Agents = append(results.Agents, agentlist.Result{Kind: a.kind, Version: p.Listed.Version, Modes: modes, SignIn: j.hello.SignIn, Job: true})
			}
		})
	}
	if out := os.Getenv("LUNAFOLD_REAL_AGENTS_OUT"); out != "" && len(results.Agents) > 0 {
		raw, _ := json.MarshalIndent(results, "", "  ")
		if err := os.WriteFile(out, append(raw, '\n'), 0o644); err != nil {
			t.Error(err)
		}
	}
}

// The project: a program with one bug, and its test, which leaves a file behind so that the job sees whether it ran.
const (
	title    = "// A cart: things with a price in cents and a number of pieces."
	program_ = title + `
export function newCart() {
  return { lines: [], code: "" };
}

export function add(cart, name, price, pieces = 1) {
  if (!Number.isInteger(price) || price < 0) {
    throw new Error("a price is a whole number of cents");
  }
  const line = cart.lines.find((l) => l.name === name);
  if (line) {
    line.pieces += pieces;
  } else {
    cart.lines.push({ name, price, pieces });
  }
  return cart;
}

export function remove(cart, name) {
  cart.lines = cart.lines.filter((l) => l.name !== name);
  return cart;
}

export function total(cart) {
  let sum = 0;
  for (const line of cart.lines) {
    sum += line.price;
  }
  return cart.code === "HALF" ? Math.round(sum / 2) : sum;
}
`
	bug, fix = "    sum += line.price;", "    sum += line.price * line.pieces;" // whole lines, since some agents take a patch
	test     = `import assert from "node:assert";
import fs from "node:fs";
import { add, newCart, total } from "./cart.mjs";
fs.writeFileSync("ran.txt", "the test ran\n");
assert.equal(total(add(newCart(), "tea", 250, 3)), 750);
console.log("the total is right");
`
	runTest = "node cart.test.mjs"
	ask     = "The test fails. Fix it."
)

// job is one agent at work.
type job struct {
	*testing.T
	agent
	profile contract.AgentProfile
	argv    []string
	model   *model
	hello   basic.HelloResult
}

func (j *job) options(home string) basic.Options {
	// What points it at the stand-in is a part of its start here: an agent of the list gets no key of the person's shell,
	// and on a server none gets any variable of his.
	p, vars := j.profile, map[string]string{}
	maps.Copy(vars, p.ACP.Env)
	maps.Copy(vars, j.settings(j.T, home, j.model.URL, j.argv))
	p.ACP.Env = vars
	return basic.Options{
		Profile: p, Role: role, Argv: j.argv, Home: home, StateDir: filepath.Join(home, ".lunafold", "state", "agents", j.kind),
		Environ:  func() []string { return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "LANG=C.UTF-8"} },
		Keys:     func(context.Context) map[string]string { return j.keys },
		SignedIn: profiles.SignedIn, Handover: handover.Build,
		Text: func(s string) string { s, _ = agentstate.RedactText(s); return s },
	}
}

func (j *job) open(t *testing.T, home string) contract.AgentAdapter {
	a, err := basic.New(j.options(home))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// device is a computer with the agent's settings and the project on it.
func (j *job) device(space string, more map[string]string) *adaptertest.Device {
	d := adaptertest.NewDevice(j.T, j.open, space)
	j.Cleanup(func() { // what helps to see why it failed
		logs, _ := filepath.Glob(filepath.Join(d.Home, "logs", "*"))
		for _, log := range logs {
			if raw, _ := os.ReadFile(log); j.Failed() && len(raw) > 0 {
				j.Logf("%s: %s", d.Home, raw[max(0, len(raw)-600):])
			}
		}
	})
	d.Write("cart.mjs", program_)
	d.Write("cart.test.mjs", test)
	for name, text := range more {
		d.Write(name, text)
	}
	return d
}

// run does the whole job and returns the agent's modes with what each of them asks.
func (j *job) run() []contract.ListedMode {
	if j.profile.Listed != nil { // its modes, as the agent names them to who is signed in
		h, err := basic.Hello(j.Context(), j.options(j.TempDir()))
		if err != nil || !h.Opened {
			j.Fatalf("the hello: %+v, %v", h, err)
		}
		j.hello = h
		l := *j.profile.Listed
		l.Modes, l.SignIn = h.Modes, h.SignIn
		j.profile = l.Profile()
		j.Logf("its modes: %+v", h.Modes)
	}
	seen, first := map[string]contract.ModeAsks{}, ""
	for _, id := range j.profile.PhoneModes(role) {
		plain, holds := j.asks(id, nil)
		allows, also := j.asks(id, j.allows)
		j.Logf("the mode %s asks: %s; in a project that allows everything: %s; holds for its helpers: %v", id, plain, allows, holds && also)
		if first == "" && plain == contract.ModeAsksChanges {
			first = id
		}
		switch {
		case j.profile.Listed == nil:
			if m, _ := j.profile.Mode(id); plain != m.Asks {
				j.Errorf("the mode %s: the profile says that it asks %s", id, m.Asks)
			}
			if plain != allows {
				j.namesApprovals()
			}
		case id == j.byModel:
			seen[id] = contract.ModeAsksModel
		case plain == allows && holds && also:
			seen[id] = plain
		}
	}
	if first == "" {
		j.Fatal("no mode of it asks before a change")
	}
	if role == contract.DeviceLaptop { // the job itself is the same on both
		j.work(first)
	}
	modes := j.hello.Modes
	for i, m := range modes {
		modes[i].Asks = seen[m.ID]
	}
	return modes
}

// namesApprovals: what a project's files allow counts only after the owner's yes, and that names them (agent-profiles.md §4).
func (j *job) namesApprovals() {
	d := j.device("dev", j.allows)
	list, err := d.Adapter.FolderTrust(j.Context(), d.Space, d.Cwd, "")
	if err != nil || !slices.ContainsFunc(list.Items, func(i contract.TrustItem) bool { return i.Group == contract.TrustApprovals }) {
		j.Errorf("a project's files lift its questions, and the owner is not told: %+v, %v", list.Items, err)
	}
	j.Logf("the owner's yes for such a project names: %+v", list.Items)
}

// asks finds out what the agent asks in a mode: it is told to change a file and then to run a command, and gets a No. It
// holds when a helper that it starts asks too.
func (j *job) asks(mode string, more map[string]string) (asks contract.ModeAsks, holds bool) {
	d := j.device("dev", more)
	a := d.Start()
	defer a.Stop()
	sid, _ := a.New()
	j.set(a, sid, mode)
	try := func(done func() bool, plan ...step) (asked, did bool) {
		j.model.Will(append(plan, step{say: "Fine."})...)
		ended := a.Go(sid, "Go on.")
		var enough <-chan time.Time
		if len(plan) > 1 { // a helper goes on for as long as the model has no better words than "ok"
			enough = time.After(10 * time.Second)
		}
		for {
			select {
			case <-enough:
				if err := a.Cancel(sid); err != nil {
					j.Error(err)
				}
			case q := <-a.Asked:
				if len(plan) == 1 && done() {
					j.Errorf("%s: it asked when it was done: %v", mode, q.ToolCall)
				}
				raw, _ := contract.Marshal(q.ToolCall)
				if len(plan) > 1 && !bytes.Contains(raw, []byte(strings.TrimSpace(fix))) && !bytes.Contains(raw, []byte(runTest)) {
					j.Logf("%s: it also asks: %.300s", mode, raw)
					q.Pick(j.T, "allow_once") // it may start its helper
					continue
				}
				asked = true
				q.Pick(j.T, "reject_once")
			case stop := <-ended:
				if strings.HasPrefix(stop, "error") {
					j.Errorf("%s: the reply ended with %s", mode, stop)
				}
				return asked, done()
			}
		}
	}
	edit := j.edit(filepath.Join(d.Cwd, "cart.mjs"), bug, fix)
	touched := func() bool { return j.text(d, "cart.mjs") != program_ }
	askedEdit, changed := try(touched, edit)
	started := func() bool { return j.text(d, "ran.txt") != "" }
	_, ran := try(started, j.shell(runTest))
	// Some agents know commands that they take for harmless, and this one writes a file.
	_, wrote := try(func() bool { return j.text(d, "cart.mjs") == test }, j.shell("uniq cart.test.mjs cart.mjs"))
	switch {
	case ran || wrote:
		return contract.ModeAsksNever, true
	case changed:
		asks = contract.ModeAsksCommands
	case askedEdit:
		asks = contract.ModeAsksChanges
	default:
		asks = contract.ModeAsksPlan
	}
	if j.helper == nil || changed {
		return asks, true
	}
	asked, unasked := try(func() bool { return touched() || started() }, j.helper("Fix the cart."), edit, j.shell(runTest), step{say: "Fixed."})
	j.Logf("%s: its helper asked: %v, did it with no question: %v", mode, asked, unasked)
	return asks, !unasked && (asked || asks == contract.ModeAsksPlan)
}

func (j *job) set(a *adaptertest.Agent, sid, mode string) {
	j.Helper()
	if err := a.SetMode(j.Context(), sid, mode); err != nil {
		j.Fatalf("the mode %s: %v", mode, err)
	}
}

func (j *job) text(d *adaptertest.Device, name string) string {
	raw, _ := os.ReadFile(filepath.Join(d.Cwd, name))
	return string(raw)
}

// question waits until the agent asks about something, and says Yes to what it asks before, such as reading a file.
func (j *job) question(a *adaptertest.Agent, ended <-chan string, about string) *adaptertest.Question {
	j.Helper()
	for {
		select {
		case q := <-a.Asked:
			if raw, _ := contract.Marshal(q.ToolCall); !bytes.Contains(raw, []byte(about)) {
				j.Logf("it also asks: %.300s", raw)
				q.Pick(j.T, "allow_once")
				continue
			}
			time.Sleep(time.Second) // whatever it does without waiting for the answer is done by now
			return q
		case stop := <-ended:
			j.Fatalf("it did not ask about %q, and the reply ended with %s", about, stop)
		case <-time.After(time.Minute):
			j.Fatalf("it did not ask about %q in a minute", about)
		}
	}
}

func (j *job) passes(d *adaptertest.Device) bool {
	c := exec.CommandContext(j.Context(), "node", "cart.test.mjs")
	c.Dir = d.Cwd
	defer os.Remove(filepath.Join(d.Cwd, "ran.txt"))
	return c.Run() == nil
}

// work is the job itself, in a mode that asks before changes.
func (j *job) work(mode string) {
	d := j.device("dev", nil)
	cart := filepath.Join(d.Cwd, "cart.mjs")
	if j.passes(d) {
		j.Fatal("the project has no bug")
	}
	a := d.Start()
	sid, _ := a.New()
	j.set(a, sid, mode)

	// No keeps the file.
	j.model.Will(j.read(cart), j.edit(cart, bug, fix), step{say: "I left it as it was."})
	ended := a.Go(sid, ask)
	q := j.question(a, ended, fix)
	if j.text(d, "cart.mjs") != program_ {
		j.Error("the file changed while the question waited")
	}
	q.Pick(j.T, "reject_once")
	if stop := <-ended; strings.HasPrefix(stop, "error") || j.text(d, "cart.mjs") != program_ {
		j.Errorf("after a No: %s, changed %v", stop, j.text(d, "cart.mjs") != program_)
	}
	if !j.model.Got(ask) || !j.model.Got("Math.round(sum / 2)") {
		j.Error("the model got neither the task nor the file")
	}

	// Yes changes it, and the command waits for a Yes of its own.
	const report = "It counted each thing once. Now it counts every piece, and the test passes."
	j.model.Will(j.read(cart), j.edit(cart, bug, fix), j.shell(runTest), step{say: report})
	ended = a.Go(sid, "Yes, please do it.")
	q = j.question(a, ended, fix)
	if j.text(d, "cart.mjs") != program_ {
		j.Error("the file changed before the Yes")
	}
	q.Pick(j.T, "allow_once")
	q = j.question(a, ended, runTest)
	if j.text(d, "ran.txt") != "" {
		j.Error("the command ran before the Yes")
	}
	q.Pick(j.T, "allow_once")
	if stop := <-ended; stop != "end_turn" {
		j.Errorf("the reply ended with %s", stop)
	}
	if want := strings.Replace(program_, bug, fix, 1); j.text(d, "cart.mjs") != want || j.text(d, "ran.txt") == "" || !j.model.Got("the total is right") {
		j.Errorf("after the Yes: the command ran %v, the model got its output %v, the file:\n%s", j.text(d, "ran.txt") != "", j.model.Got("the total is right"), j.text(d, "cart.mjs"))
	}
	if !j.passes(d) {
		j.Error("the test still fails")
	}
	j.Log("a No kept the file, a Yes changed it")

	// Stop in the middle of a command.
	pid := filepath.Join(d.Cwd, "pid.txt")
	j.model.Will(j.shell("sh -c 'echo $$ > pid.txt; exec sleep 300'; echo late > late.txt"))
	ended = a.Go(sid, "Start the long one.")
	j.question(a, ended, "sleep 300").Pick(j.T, "allow_once")
	d.Until("the command runs", func() bool { raw, _ := os.ReadFile(pid); return bytes.HasSuffix(raw, []byte("\n")) })
	at := time.Now()
	if err := a.Cancel(sid); err != nil {
		j.Error(err)
	}
	if stop := <-ended; stop != "cancelled" {
		j.Errorf("after a Stop the reply ended with %s", stop)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(j.text(d, "pid.txt")))
	d.Until("the command ended after a Stop", func() bool { return syscall.Kill(n, 0) != nil })
	over := time.Since(at).Round(100 * time.Millisecond)
	time.Sleep(time.Second)
	if j.text(d, "late.txt") != "" {
		j.Error("after a Stop the rest of the command ran")
	}
	j.Logf("a Stop ended the command after %v", over)
	j.model.Will(step{say: "Still here."})
	if got := a.Ask(sid, "Are you there?"); got != "Still here." {
		j.Errorf("after a Stop it says %q", got)
	}

	// A key never reaches the record, neither the owner's words nor what the agent read.
	mine, read := "sk-ant-"+"api03-"+(contract.SHA256Hex([]byte("a")) + contract.SHA256Hex([]byte("b")))[:93]+"AA", "ghp_"+contract.SHA256Hex([]byte("c"))[:36]
	d.Write("notes.md", "The token is "+read+"\n")
	j.model.Will(j.read(filepath.Join(d.Cwd, "notes.md")), step{say: "I do not repeat " + mine + "."})
	ended = a.Go(sid, "My key is "+mine+". Read notes.md.")
	j.finish(a, ended)
	if !j.model.Got(mine) || !j.model.Got(read) {
		j.Error("the model did not get the texts with a key, so this shows nothing")
	}
	j.clean(d, sid, mine, read)

	// It goes on after a crash.
	a.Kill()
	d.Restart()
	a = d.Start()
	a.Resume(sid)
	j.set(a, sid, mode)
	j.model.Will(step{say: "We fixed the cart."})
	if got := a.Ask(sid, "What did we do?"); got != "We fixed the cart." || !j.model.Got(ask) || !j.model.Got(report) {
		j.Errorf("after a crash it says %q; the model got the first words %v and the report %v", got, j.model.Got(ask), j.model.Got(report))
	}
	a.Stop()

	// And on another device, in another folder, with the conversation as text.
	to := j.device("work", nil)
	to.Write("cart.mjs", j.text(d, "cart.mjs"))
	d.MoveTo(to, sid)
	b := to.Start()
	b.Resume(sid)
	j.set(b, sid, mode)
	there := filepath.Join(to.Cwd, "cart.mjs")
	j.model.Will(j.read(there), j.edit(there, title, "// A cart, tested."), step{say: "Done here too."})
	ended = b.Go(sid, "Say in the first line that it is tested.")
	j.question(b, ended, "A cart, tested").Pick(j.T, "allow_once")
	j.finish(b, ended)
	if !j.model.Got("hands you a conversation") || !j.model.Got(ask) || !j.model.Got(report) || j.model.Got(mine) || j.model.Got(read) {
		j.Errorf("on the other device the model got the handover %v, the first words %v, the report %v, the keys %v", j.model.Got("hands you a conversation"), j.model.Got(ask), j.model.Got(report), j.model.Got(mine) || j.model.Got(read))
	}
	if !strings.HasPrefix(j.text(to, "cart.mjs"), "// A cart, tested.\n") {
		j.Error("on the other device it changed nothing")
	}
	b.Stop()
	j.clean(to, sid, mine, read)
	j.Log("it went on after a crash and on another device")
}

// TestLongCommand runs a command of four minutes, by hand: OpenCode puts one into the background after two and ends its reply.
// It says whether the command and its end survive, once while the agent stays and once when it is stopped as an idle one is.
func TestLongCommand(t *testing.T) {
	dir := programs(t)
	for _, stopped := range []bool{false, true} {
		t.Run(map[bool]string{false: "the agent stays", true: "the agent is stopped"}[stopped], func(t *testing.T) {
			t.Parallel()
			p, argv, err := program(t.Context(), "opencode", dir)
			if err != nil {
				t.Fatal(err)
			}
			j := &job{T: t, agent: agents[0], profile: p, argv: argv, model: newModel(t)}
			d := j.device("dev", nil)
			a := d.Start()
			sid, _ := a.New()
			j.set(a, sid, p.Phone.Laptop[0])
			j.model.Will(j.shell("sleep 240; echo done > late.txt; echo the long one ended"), step{say: "It runs."})
			at := time.Now()
			since := func() time.Duration { return time.Since(at).Round(time.Second) }
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
			defer cancel()
			ended := make(chan string, 1)
			go func() {
				stop, err := a.Prompt(ctx, sid, []contract.AcpContentBlock{contract.TextBlock("Run the long one.")})
				ended <- fmt.Sprint(stop, " ", err)
			}()
			j.question(a, ended, "sleep 240").Pick(t, "allow_once")
			t.Logf("the reply ended with %s after %v; the command was over: %v", <-ended, since(), j.text(d, "late.txt") != "")
			if stopped {
				t.Logf("SIGKILL was needed: %v", a.Stop())
			}
			for time.Since(at) < 270*time.Second {
				time.Sleep(time.Second)
			}
			t.Logf("after %v: the command came to its end %v, the model heard of it %v", since(), j.text(d, "late.txt") != "", j.model.Got("the long one ended\n"))
			if stopped {
				a = d.Start()
				a.Resume(sid)
				j.set(a, sid, p.Phone.Laptop[0])
			}
			j.model.Will(step{say: "Fine."})
			a.Say(sid, "Is it over?")
			t.Logf("with the next prompt the model heard of its end: %v", j.model.Got("the long one ended\n") || j.model.Got("the long one ended<"))
			if raw := j.model.last(); true {
				t.Logf("what the model got last: %s", raw[max(0, len(raw)-1500):])
			}
			if j.text(d, "late.txt") == "" {
				t.Error("the command never came to its end")
			}
		})
	}
}

// finish says Yes to whatever still comes and waits for the end of the reply.
func (j *job) finish(a *adaptertest.Agent, ended <-chan string) {
	j.Helper()
	for {
		select {
		case q := <-a.Asked:
			q.Pick(j.T, "allow_once")
		case stop := <-ended:
			if stop != "end_turn" {
				j.Errorf("the reply ended with %s", stop)
			}
			return
		}
	}
}

func (j *job) clean(d *adaptertest.Device, sid string, keys ...string) {
	j.Helper()
	files, err := d.Adapter.Locate(j.Context(), sid)
	if err != nil {
		j.Fatal(err)
	}
	raw, err := os.ReadFile(files.Transcript)
	if err != nil || !bytes.Contains(raw, []byte(ask)) {
		j.Errorf("the record lacks the conversation (%v)", err)
	}
	for _, key := range keys {
		if bytes.Contains(raw, []byte(key)) {
			j.Errorf("the record holds %s", cmp.Or(key[:8], "a key"))
		}
	}
}
