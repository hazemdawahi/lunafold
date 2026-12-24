// Command agent-check is the one test that every agent of the list has to pass (contracts/agent-profiles.md §11.4): install
// it, install it again, start it, say hello, ask for a first session, stop it, look for what it left running, remove it. It
// needs no account and runs the code of the product. Foreign programs start here, so it runs in a container
// (tools/agents/box.sh) or on a machine that is thrown away, never on a person's computer.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/agentlist"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The largest download is 478 MB. The hello has its own limit, agentHelloTimeoutMs.
const installLimit = 15 * time.Minute

// pause is before a failure is tried once more.
var pause = 30 * time.Second

// check is one run on one system.
type check struct {
	system string
	jobs   int
	// try tests one agent once, from nothing.
	try func(ctx context.Context, a contract.ListedAgent) agentlist.Result
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("agent-check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	list := flags.String("list", "", "the list of agents, as contracts/agent-list.json")
	out := flags.String("out", "", "the file for the results, which goes to the list")
	only := flags.String("only", "", "test only these kinds, with commas between them")
	than := flags.String("newer-than", "", "test only the agents whose version is another than in this list")
	jobs := flags.Int("jobs", 2, "how many agents at a time")
	image := flags.String("box", "", "test in containers of this image, which tools/agents/box.sh makes")
	part := flags.String("part", "", "install or start: one half of the test of one agent, inside such a container")
	if flags.Parse(args) != nil {
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, "agent-check:", err); return 2 }
	agents, err := read(*list)
	if err != nil {
		return fail(err)
	}
	if *than != "" {
		old, err := read(*than)
		if err != nil {
			return fail(err)
		}
		agents = slices.DeleteFunc(agents, func(a contract.ListedAgent) bool {
			return slices.ContainsFunc(old, func(o contract.ListedAgent) bool { return o.Kind == a.Kind && o.Version == a.Version })
		})
	}
	if *only != "" {
		kinds := strings.Split(*only, ",")
		for _, kind := range kinds {
			if !slices.ContainsFunc(agents, func(a contract.ListedAgent) bool { return a.Kind == kind }) {
				return fail(fmt.Errorf("no agent %q in the list", kind))
			}
		}
		agents = slices.DeleteFunc(agents, func(a contract.ListedAgent) bool { return !slices.Contains(kinds, a.Kind) })
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := check{system: contract.AgentSystem(runtime.GOOS, runtime.GOARCH), jobs: max(1, *jobs), try: tryHere}
	if *part != "" {
		if len(agents) != 1 {
			return fail(errors.New("-part needs one agent"))
		}
		return write(stdout, half(ctx, *part, agents[0]))
	}
	if *image != "" {
		c.system, c.try = contract.AgentSystem("linux", runtime.GOARCH), box(*image).try
	}
	if *image == "" && os.Getenv("GITHUB_ACTIONS") != "true" {
		return fail(errors.New("agents start in containers here: sh tools/agents/box.sh"))
	}
	if *out == "" {
		return fail(errors.New("-out is missing"))
	}
	res := c.all(ctx, agents, stdout)
	raw, err := json.MarshalIndent(res, "", "  ")
	if err == nil {
		err = os.WriteFile(*out, append(raw, '\n'), 0o644)
	}
	if err = cmp.Or(err, ctx.Err()); err != nil {
		return fail(err)
	}
	if lost := c.lost(agents, res); len(lost) > 0 {
		fmt.Fprintf(stderr, "agent-check: the list has these for %s, and they fail: %s\n", c.system, strings.Join(lost, ", "))
		return 1
	}
	return 0
}

func read(file string) ([]contract.ListedAgent, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var list contract.AgentListFile
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return list.Agents, nil
}

func write(to io.Writer, r agentlist.Result) int {
	if json.NewEncoder(to).Encode(r) != nil {
		return 2
	}
	return 0
}

// all tests every agent that there is for this system, says each result as one line, and returns them in the list's order.
func (c check) all(ctx context.Context, agents []contract.ListedAgent, say io.Writer) agentlist.Results {
	agents = slices.DeleteFunc(slices.Clone(agents), func(a contract.ListedAgent) bool {
		_, ok := a.Archives[c.system]
		return a.Npm == nil && !ok
	})
	res := agentlist.Results{System: c.system, Day: time.Now().UTC().Format(time.DateOnly), Agents: make([]agentlist.Result, len(agents))}
	var wg sync.WaitGroup
	var saying sync.Mutex
	places := make(chan struct{}, c.jobs)
	for i, a := range agents {
		places <- struct{}{}
		wg.Go(func() {
			defer func() { <-places }()
			r := c.try(ctx, a)
			if r.Error != "" {
				select {
				case <-ctx.Done():
				case <-time.After(pause):
					r = c.try(ctx, a)
				}
			}
			r.Kind, r.Version = a.Kind, a.Version
			res.Agents[i] = r
			saying.Lock()
			defer saying.Unlock()
			write(say, r)
		})
	}
	wg.Wait()
	return res
}

// lost are the agents that the list offers on this system and that did not pass.
func (c check) lost(agents []contract.ListedAgent, res agentlist.Results) (kinds []string) {
	for _, a := range agents {
		if slices.Contains(a.Systems, c.system) && !slices.ContainsFunc(res.Agents, func(r agentlist.Result) bool { return r.Kind == a.Kind && r.Error == "" }) {
			kinds = append(kinds, a.Kind)
		}
	}
	return kinds
}

// tryHere is the whole test in this process and a new folder.
func tryHere(ctx context.Context, a contract.ListedAgent) agentlist.Result {
	root, err := os.MkdirTemp("", mark(a))
	if err != nil {
		return failed("install", err)
	}
	defer clear(root)
	if r := install(ctx, a, root); r.Error != "" {
		return r
	}
	return start(ctx, a, root, filepath.Base(root))
}

// clear takes the test's own folder away, also what an agent wrote into folders that it closed.
func clear(root string) {
	_ = filepath.WalkDir(root, func(file string, e os.DirEntry, _ error) error {
		if e != nil && e.IsDir() {
			_ = os.Chmod(file, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(root)
}

// half is a part of the test in a container of its own: only the first one has a network.
func half(ctx context.Context, part string, a contract.ListedAgent) agentlist.Result {
	root := filepath.Join(boxFolder, mark(a))
	if part == "install" {
		if err := os.Mkdir(root, 0o755); err != nil {
			return failed("install", err)
		}
		return install(ctx, a, root)
	}
	return start(ctx, a, root, "") // nothing else runs in there
}

// mark is the start of the name of an agent's folder, by which what it left running is found.
func mark(a contract.ListedAgent) string { return "agent-check-" + a.Kind + "-" }

func install(ctx context.Context, a contract.ListedAgent, root string) agentlist.Result {
	ctx, cancel := context.WithTimeout(ctx, installLimit)
	defer cancel()
	if _, err := put(ctx, a, filepath.Join(root, "agents")); err != nil {
		return failed("install", err)
	}
	return agentlist.Result{}
}

// put installs an agent into dir as a computer of a person does that syncs nothing.
func put(ctx context.Context, a contract.ListedAgent, dir string) (argv []string, err error) {
	tools := profiles.NewScanner(os.Getenv("PATH"), func() []string { return nil }, contract.SystemClock)
	return tools.InstallListed(ctx, a, dir, contract.AgentSystem(runtime.GOOS, runtime.GOARCH))
}

// start does the rest of the test, of an agent that install put into root. mark finds what it left running.
func start(ctx context.Context, a contract.ListedAgent, root, mark string) agentlist.Result {
	dir, home := filepath.Join(root, "agents"), filepath.Join(root, "home")
	// A second install finds the copy complete. Another one would stand in a new folder.
	before, err := os.Stat(filepath.Join(dir, a.Kind))
	if err != nil {
		return failed("install", err)
	}
	again, cancel := context.WithTimeout(ctx, installLimit)
	defer cancel()
	argv, err := put(again, a, dir)
	if err != nil {
		return failed("install again", err)
	}
	if after, err := os.Stat(filepath.Join(dir, a.Kind)); err != nil || !os.SameFile(before, after) {
		return failed("install again", errors.New("it was installed a second time"))
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return failed("start", err)
	}
	release, err := profiles.HoldListed(ctx, dir, a.Kind)
	if err != nil {
		return failed("start", err)
	}
	var log tail
	hello, err := profiles.Hello(ctx, profiles.HelloOptions{Argv: slices.Concat(argv, a.Args), Env: append(environment(home, a.Env), standIns[a.Kind]...), Version: "0.0.0-check", Log: &log})
	if last := log.last(); err != nil && last != "" {
		err = fmt.Errorf("%w; its last words: %s", err, last)
	}
	left, leftErr := endLeft(ctx, mark)
	release()
	says := a.OtherVersion(hello.Version)
	switch {
	case err != nil && hello.Protocol == 0:
		return failed("start", err)
	case err != nil && hello.Protocol != contract.AcpProtocolVersion:
		return failed("hello", err)
	case err != nil:
		return failed("session", err)
	case !hello.Opened && !hello.NeedsSignIn: // an answer to initialize alone is no pass
		return failed("session", errors.New("none opened, and it does not ask for a sign-in"))
	case says != "" && len(a.Systems) > 0: // the device would not run it
		return failed("hello", errors.New("it says that it is version "+says))
	case hello.NeedsSignIn && len(a.SignIn)+len(hello.SignIn) == 0:
		return failed("session", errors.New("it asks for a sign-in and names no way"))
	case !canStart(a, hello.Modes):
		return failed("session", errors.New("by their names, all its modes may ask nobody"))
	case leftErr != nil:
		return failed("stop", leftErr)
	case left != "":
		return failed("stop", errors.New("it left something running: "+left))
	}
	soon, cancel := context.WithTimeout(ctx, 30*time.Second) // Windows keeps a program's file for a moment after its end
	defer cancel()
	if err := profiles.RemoveListed(soon, dir, a.Kind); err != nil {
		return failed("remove", err)
	}
	return agentlist.Result{Says: says, Modes: hello.Modes, SignIn: hello.SignIn, NeedsSignIn: hello.NeedsSignIn}
}

// canStart reports whether a person's session has a mode to start in, or needs none. What the list knows of a mode counts.
func canStart(a contract.ListedAgent, modes []contract.ListedMode) bool {
	known := a.Modes
	a.Modes = slices.Clone(modes)
	for i, m := range a.Modes {
		if at := slices.IndexFunc(known, func(k contract.ListedMode) bool { return k.ID == m.ID }); at >= 0 {
			a.Modes[i].Asks = known[at].Asks
		}
	}
	return len(modes) == 0 || len(a.Profile().PhoneModes(contract.DeviceLaptop)) > 0
}

// inherited is all that an agent gets of this process's environment: no key, no token and no setting of ours.
var inherited = []string{"PATH", "LANG", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT",
	"PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMDATA", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS"}

// standIns are for an agent that opens no session before somebody chose its model, and has no answer that says so: the
// settings of a model that is not there. No prompt is sent, so nothing asks it.
var standIns = map[string][]string{
	"goose": {"GOOSE_PROVIDER=openai", "GOOSE_MODEL=none", "OPENAI_API_KEY=none", "OPENAI_HOST=http://127.0.0.1:9", "GOOSE_DISABLE_KEYRING=1"},
}

func environment(home string, own map[string]string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); slices.Contains(inherited, strings.ToUpper(name)) {
			env = append(env, kv)
		}
	}
	env = append(env, "HOME="+home)
	if runtime.GOOS == "windows" {
		env = append(env, "USERPROFILE="+home, "APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"))
	}
	for name, value := range own {
		env = append(env, name+"="+value)
	}
	return env
}

// unsafe is what a reason may not hold: it can have an agent's own words, and stands in a table of a web page.
var unsafe = regexp.MustCompile("[^ -~]+|[|<>`\\[\\]]")

func failed(step string, err error) agentlist.Result {
	why := strings.Join(strings.Fields(unsafe.ReplaceAllString(err.Error(), " ")), " ")
	return agentlist.Result{Error: step + ": " + why[:min(len(why), 300)]}
}

// tail keeps the end of what an agent prints beside its answers.
type tail struct{ end []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.end = append(t.end, p...)
	t.end = t.end[max(0, len(t.end)-4096):]
	return len(p), nil
}

func (t *tail) last() string {
	lines := strings.Split(strings.TrimSpace(string(t.end)), "\n")
	return lines[len(lines)-1]
}
