//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/agentlist"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const flavor = "AGENT_CHECK_FAKE"

// The test program is the agent, too: the list's own environment says which one.
func TestMain(m *testing.M) {
	if f := os.Getenv(flavor); f != "" {
		os.Exit(fake(f))
	}
	pause = 0
	os.Exit(m.Run())
}

// fake is an agent that speaks ACP and breaks at one step.
func fake(f string) int {
	self, _ := os.Executable()
	switch f {
	case "stay":
		time.Sleep(time.Minute)
		return 0
	case "crash":
		return 1
	}
	if os.Getenv("A_KEY_OF_THE_TEST") != "" {
		return 1
	}
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		var m struct {
			ID     json.RawMessage
			Method string
		}
		if json.Unmarshal(in.Bytes(), &m) != nil || m.ID == nil {
			continue
		}
		answer := `"error":{"code":-32601,"message":"Method not found"}`
		switch {
		case m.Method == "initialize" && f == "old":
			answer = `"result":{"protocolVersion":2,"agentCapabilities":{}}`
		case m.Method == "initialize" && f == "no-way":
			answer = `"result":{"protocolVersion":1,"agentCapabilities":{}}`
		case m.Method == "initialize":
			answer = `"result":{"protocolVersion":1,"agentCapabilities":{},"agentInfo":{"name":"fake","version":"` + map[bool]string{true: "9.9.9", false: "1.0.0"}[f == "other" || f == "renamed"] +
				`"},"authMethods":[{"id":"page","name":"Sign in"}]}`
		case m.Method == "session/new" && f == "loader":
			answer = `"error":{"code":-32603,"message":"cannot load | <b>the agent</b>"}`
		case m.Method == "session/new" && f == "free":
			answer = `"result":{"sessionId":"s1","modes":{"currentModeId":"auto","availableModes":[{"id":"auto","name":"Auto"}]}}`
		case m.Method == "session/new" && (f == "signed-out" || f == "no-way"):
			answer = `"error":{"code":-32000,"message":"Authentication required"}`
		case m.Method == "session/new":
			answer = `"result":{"sessionId":"s1","modes":{"currentModeId":"ask","availableModes":[{"id":"ask","name":"Ask"},{"id":"plan","name":"Plan"}]}}`
			switch dir := filepath.Join(filepath.Dir(self), "kept"); f {
			case "leaves":
				// In a session of its own, and without its parent at once. The hello looks twice a second and ends what still has
				// one, so of three it misses at least one.
				for range 3 {
					cmd := exec.Command("/bin/sh", "-c", `"$0" < /dev/null > /dev/null 2>&1 &`, self)
					cmd.Env = append(os.Environ(), flavor+"=stay")
					cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
					_ = cmd.Run()
				}
			case "keeps":
				_ = os.Mkdir(dir, 0o755)
				_ = os.WriteFile(filepath.Join(dir, "file"), nil, 0o644)
				_ = os.Chmod(dir, 0o555)
			}
		}
		fmt.Printf(`{"jsonrpc":"2.0","id":%s,%s}`+"\n", m.ID, answer)
	}
	return 0
}

// listed is an agent of a flavor, installed from a server of the test. gets counts its downloads.
func listed(t *testing.T, f string) (a contract.ListedAgent, gets *atomic.Int32) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	gets = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gets.Add(1)
		_, _ = w.Write(program)
	}))
	t.Cleanup(srv.Close)
	system := contract.AgentSystem(runtime.GOOS, runtime.GOARCH)
	return contract.ListedAgent{Kind: strings.ReplaceAll(f, "-", ""), Name: f, Version: "1.0.0", Args: []string{}, Env: map[string]string{flavor: f},
		Archives: map[string]contract.ListedArchive{system: {URL: srv.URL + "/agent", SHA256: contract.SHA256Hex(program), Entry: "agent"}}}, gets
}

func TestEachStepCanFail(t *testing.T) {
	t.Setenv("A_KEY_OF_THE_TEST", "secret")
	t.Setenv("TMPDIR", t.TempDir())
	want := map[string]string{"good": "", "signed-out": "", "renamed": "", "changed": "install: ", "crash": "start: ", "old": "hello: ",
		"other": "hello: it says that it is version 9.9.9", "loader": "session: ", "no-way": "session: it asks for a sign-in and names no way",
		"free": "session: by their names, all its modes may ask nobody", "leaves": "stop: it left something running", "keeps": "remove: "}
	var agents []contract.ListedAgent
	tries := map[string]*atomic.Int32{}
	for f := range want {
		a, gets := listed(t, f)
		switch system := contract.AgentSystem(runtime.GOOS, runtime.GOARCH); f {
		case "changed":
			pin := a.Archives[system]
			pin.SHA256 = strings.Repeat("0", 64)
			a.Archives = map[string]contract.ListedArchive{system: pin}
		case "other": // the list offers it, and it says something else than the list
			a.Systems = []string{system}
		}
		agents = append(agents, a)
		tries[a.Kind] = gets
	}
	elsewhere := agents[0]
	elsewhere.Kind, elsewhere.Archives = "elsewhere", map[string]contract.ListedArchive{"plan9-x64": {}}
	c := check{system: contract.AgentSystem(runtime.GOOS, runtime.GOARCH), jobs: 4, try: tryHere}
	var said bytes.Buffer
	res := c.all(t.Context(), append(agents, elsewhere), &said)
	if len(res.Agents) != len(want) || strings.Count(said.String(), "\n") != len(want) {
		t.Fatalf("%d results and these lines, want %d:\n%s", len(res.Agents), len(want), said.String())
	}
	for i, r := range res.Agents {
		f := agents[i].Name
		if r.Kind != agents[i].Kind || r.Version != "1.0.0" || (r.Error == "") != (want[f] == "") || !strings.HasPrefix(r.Error, want[f]) {
			t.Errorf("%s: %+v, want %q", f, r, want[f])
		}
		downloads := int32(1) // a second install takes none, a second try takes one
		if want[f] != "" {
			downloads = 2
		}
		if n := tries[r.Kind].Load(); n != downloads {
			t.Errorf("%s: %d downloads, want %d", f, n, downloads)
		}
		if strings.ContainsAny(r.Error, "|<>`") {
			t.Errorf("%s: %q can break the table", f, r.Error)
		}
		if modes := len(r.Modes); f == "good" && (modes != 2 || len(r.SignIn) != 1 || r.NeedsSignIn || r.Says != "") {
			t.Errorf("good: %+v", r)
		}
		if f == "signed-out" && !r.NeedsSignIn || f == "renamed" && r.Says != "9.9.9" {
			t.Errorf("%s: %+v", f, r)
		}
	}
	if left, err := marked(t.Context(), "agent-check-"); err != nil || len(left) != 0 {
		t.Errorf("still running: %v, %v", left, err)
	}
}

// What a container gives comes from where the agent ran.
func TestSaid(t *testing.T) {
	ways := []contract.ListedSignIn{{ID: "web", Type: "agent"}, {ID: "moves", Type: "terminal", Env: map[string]string{"NODE_OPTIONS": "x"}}, {ID: "own", Type: "command", Args: []string{"x"}},
		{ID: "term", Type: "terminal", Env: map[string]string{"QWEN_ACP_TERMINAL_AUTH": "1"}}}
	raw, _ := json.Marshal(agentlist.Result{SignIn: ways, Says: "2.0.0", NeedsSignIn: true})
	r, err := said(raw)
	if err != nil || len(r.SignIn) != 2 || r.SignIn[0].ID != "web" || r.SignIn[1].ID != "term" || r.Says != "2.0.0" || !r.NeedsSignIn {
		t.Errorf("%+v, %v", r, err)
	}
	for _, out := range []string{"", "x", "{}", `{"passed": true, "error": "no"}`, `{"passed": false}`, string(raw) + string(raw)} {
		if r, err := said([]byte(out)); err == nil {
			t.Errorf("%q is a result: %+v", out, r)
		}
	}
}

// In a container nothing hides: a child without this one's environment, folder and session is seen. On a computer the same
// look sees everything that runs there, so it must never end anything.
func TestLeftInTheBox(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "60")
	cmd.Env, cmd.Dir, cmd.SysProcAttr = []string{}, "/", &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	defer func() { _ = cmd.Process.Kill(); <-ended }()
	if named, err := marked(t.Context(), "agent-check-"); err != nil || named[cmd.Process.Pid] != "" {
		t.Errorf("found by a name that it does not have: %v, %v", named, err)
	}
	if all, err := marked(t.Context(), ""); err != nil || all[cmd.Process.Pid] != "sleep" || all[1] != "" && runtime.GOOS == "linux" {
		t.Errorf("not found: %d of %d, %v", cmd.Process.Pid, len(all), err)
	}
	if left, err := endLeft(t.Context(), ""); err != nil || left == "" {
		t.Errorf("nothing is left: %q, %v", left, err)
	}
	select {
	case <-ended:
		t.Error("it was ended")
	default:
	}
}

func TestInstalledTwice(t *testing.T) {
	a, gets := listed(t, "good")
	root := filepath.Join(t.TempDir(), mark(a))
	if r := install(t.Context(), a, root); r.Error != "" {
		t.Fatal(r.Error)
	}
	copied := filepath.Join(root, "agents", a.Kind)
	files, err := os.ReadDir(copied)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files { // without its marker the copy is not complete
		if strings.HasPrefix(f.Name(), ".") {
			if err := os.Remove(filepath.Join(copied, f.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	if r := start(t.Context(), a, root, filepath.Base(root)); !strings.HasPrefix(r.Error, "install again: ") || gets.Load() != 2 {
		t.Errorf("%+v after %d downloads", r, gets.Load())
	}
}

func TestOneMoreTry(t *testing.T) {
	var n atomic.Int32
	c := check{system: "linux-arm64", jobs: 1, try: func(context.Context, contract.ListedAgent) agentlist.Result {
		if n.Add(1) == 1 {
			return agentlist.Result{Error: "install: the network"}
		}
		return agentlist.Result{}
	}}
	res := c.all(t.Context(), []contract.ListedAgent{{Kind: "a", Npm: &contract.ListedNpm{}}}, &bytes.Buffer{})
	if n.Load() != 2 || res.Agents[0].Error != "" {
		t.Errorf("%d tries: %+v", n.Load(), res)
	}
}

// The run is red only for an agent that the list offers here.
func TestRun(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GITHUB_ACTIONS", "true")
	good, _ := listed(t, "good")
	bad, _ := listed(t, "crash")
	dir := t.TempDir()
	file := func(name string, agents ...contract.ListedAgent) string {
		raw, err := json.Marshal(contract.AgentListFile{Agents: agents})
		if err != nil {
			t.Fatal(err)
		}
		name = filepath.Join(dir, name)
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	out := filepath.Join(dir, "out.json")
	try := func(want int, kinds []string, args ...string) {
		t.Helper()
		_ = os.Remove(out)
		var stdout, stderr bytes.Buffer
		if code := run(append(args, "--out", out), &stdout, &stderr); code != want {
			t.Fatalf("%v: exit %d, want %d: %s%s", args, code, want, stdout.String(), stderr.String())
		}
		if want == 2 {
			return
		}
		raw, err := os.ReadFile(out)
		var res agentlist.Results
		if err != nil || json.Unmarshal(raw, &res) != nil {
			t.Fatalf("no results: %v", err)
		}
		var got []string
		for _, r := range res.Agents {
			got = append(got, r.Kind)
		}
		if !slices.Equal(got, kinds) || res.System == "" || res.Day == "" {
			t.Errorf("%v: %+v", args, res)
		}
	}
	both := file("list.json", good, bad)
	try(0, []string{"good", "crash"}, "--list", both)
	t.Setenv("GITHUB_ACTIONS", "")
	try(2, nil, "--list", both) // on a person's computer
	t.Setenv("GITHUB_ACTIONS", "true")
	bad.Systems = []string{contract.AgentSystem(runtime.GOOS, runtime.GOARCH)}
	offered := file("offered.json", good, bad)
	try(1, []string{"good", "crash"}, "--list", offered)
	try(0, []string{"good"}, "--list", offered, "--only", "good")
	try(2, nil, "--list", offered, "--only", "other")
	good.Version = "0.9.0"
	try(0, []string{"good"}, "--list", offered, "--newer-than", file("old.json", good, bad))
}
