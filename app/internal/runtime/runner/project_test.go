package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
)

// yard is a server with the space dev and the project shop in it. make stands in for the work, which takes steps.
type yard struct {
	*projects
	t           *testing.T
	space, shop string
	clock       *fakes.Clock
	logs        *lockedBuffer

	mu     sync.Mutex
	made   []projectenv.Needs
	busy   []bool // what Machine.Busy said in each run
	result projectenv.Result
	hold   chan struct{}    // a run waits for it, or for its context
	agents []engine.AgentIn // those that live in the project
	no     bool             // nobody trusts the project
}

func newYard(t *testing.T) *yard {
	t.Helper()
	dir := t.TempDir()
	y := &yard{t: t, space: filepath.Join(dir, "dev"), clock: fakes.NewClock(time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)), logs: &lockedBuffer{}}
	y.shop = filepath.Join(y.space, "shop")
	y.result = projectenv.Result{Steps: []projectenv.Step{{What: "Node 22", State: machine.Made}, {What: "Packages (npm)", State: machine.Made}},
		Tools: []projectenv.Tool{{Name: "node", Version: "22.22.1", Bin: "/data/tools/node/22.22.1/bin"}}}
	r := &runner{data: filepath.Join(dir, "data"), clock: y.clock, log: slog.New(slog.NewTextHandler(y.logs, nil)),
		o: Options{PathRoot: filepath.Join(dir, "root"), Project: &ProjectOptions{Make: y.work, Memory: 8 << 30}}}
	y.projects = r.makeProjects()
	y.projects.spaces = func() []contract.LocalSpace {
		return []contract.LocalSpace{{SpaceID: "spc_1", Path: y.space, Name: "dev"}}
	}
	y.projects.agentsIn = func(space, folder string) []engine.AgentIn {
		y.mu.Lock()
		defer y.mu.Unlock()
		if space != "spc_1" || folder != "shop" {
			t.Errorf("asked for the agents in %q of %s", folder, space)
		}
		return y.agents
	}
	y.projects.arrived = func(context.Context, string) error { return nil }
	y.projects.lacks = func(context.Context, project) string { return "" }
	y.projects.here = func(string) bool { return true }
	y.projects.proc = filepath.Join(dir, "proc")
	writeTestFile(t, filepath.Join(y.proc, "uptime"), "5000.00 1.00\n")
	t.Cleanup(y.Stop)
	y.file("shop/.git/HEAD", "ref: refs/heads/main\n")
	y.file("shop/package.json", `{"name":"shop","engines":{"node":"22"}}`)
	y.file("shop/package-lock.json", `{"lockfileVersion":3}`)
	return y
}

func (y *yard) file(name, text string) { writeTestFile(y.t, filepath.Join(y.space, name), text) }

func (y *yard) work(ctx context.Context, m projectenv.Machine, n projectenv.Needs, say func(projectenv.Step)) (projectenv.Result, error) {
	busy := m.Busy()
	y.mu.Lock()
	y.made, y.busy = append(y.made, n), append(y.busy, busy)
	res, hold := y.result, y.hold
	y.mu.Unlock()
	res.Steps, res.NotDone = slices.Clone(res.Steps), slices.Clone(res.NotDone)
	for _, s := range res.Steps {
		say(projectenv.Step{What: s.What, Folder: s.Folder, State: machine.Running})
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return projectenv.Result{}, context.Cause(ctx)
		}
	}
	return res, nil
}

func (y *yard) runs() int {
	y.mu.Lock()
	defer y.mu.Unlock()
	return len(y.made)
}

func (y *yard) set(change func()) {
	y.mu.Lock()
	defer y.mu.Unlock()
	change()
}

// ready asks as the session sid does and gives its lines, " | " between title and description.
func (y *yard) ready(sid, cwd string) (lines []string, err error) {
	trusted := func(context.Context) bool {
		y.mu.Lock()
		defer y.mu.Unlock()
		return !y.no
	}
	err = y.Ready(context.Background(), engine.ReadyRequest{SpaceID: "spc_1", Cwd: cwd, SessionID: sid, Trusted: trusted}, func(s engine.ReadyStep) {
		lines = append(lines, s.Title+" | "+s.Description)
	})
	return lines, err
}

func (y *yard) want(sid string, runs int, lines ...string) {
	y.t.Helper()
	got, err := y.ready(sid, "shop")
	if err != nil || !slices.Equal(got, lines) || y.runs() != runs {
		y.t.Fatalf("after %d runs %v:\n%s", y.runs(), err, strings.Join(got, "\n"))
	}
}

// busyNow is busy of projects, which busy of yard hides.
func (y *yard) busyNow() bool { return y.projects.busy() }

func (y *yard) noted() string { return readFile(filepath.Join(y.run, projectNote)) }

const getting = "Getting shop ready | Node 22, packages (npm)"

func TestTwoSessionsAreOneJob(t *testing.T) {
	y := newYard(t)
	y.hold = make(chan struct{})
	type answer struct {
		lines []string
		err   error
		note  string
	}
	answers := make(chan answer, 2)
	for _, sid := range []string{"a", "b"} {
		go func() {
			lines, err := y.ready(sid, map[string]string{"a": "shop", "b": "shop/src"}[sid])
			answers <- answer{lines, err, y.noted()}
		}()
		y.file("shop/src/x.js", "")
	}
	eventually(t, "both wait", func() bool {
		y.projects.mu.Lock()
		defer y.projects.mu.Unlock()
		return len(y.waiting[y.shop]) == 2 && y.running[y.shop] != nil && y.running[y.shop].now != ""
	})
	if !y.projects.busy() {
		t.Error("the machine may go to sleep")
	}
	eventually(t, "the note of a job that runs", func() bool { return strings.Contains(y.noted(), "At work now: Packages (npm).") })
	y.clock.Advance(41 * time.Second)
	close(y.hold)
	for range 2 {
		a := <-answers
		if a.err != nil || !slices.Equal(a.lines, []string{getting, "shop is ready | It took 41 s."}) {
			t.Errorf("%v %q", a.err, a.lines)
		}
		if !strings.Contains(a.note, "Ready since 09:00 UTC") && !strings.Contains(a.note, "On your PATH: node 22.22.1.") {
			t.Errorf("the message went to the agent before the note was there:\n%s", a.note)
		}
	}
	if y.runs() != 1 || y.projects.busy() {
		t.Errorf("%d jobs, busy %v", y.runs(), y.projects.busy())
	}
}

func TestTheSecondTimeCostsNothing(t *testing.T) {
	y := newYard(t)
	y.want("a", 1, getting)
	began := time.Now()
	y.want("a", 1)
	y.want("b", 1)
	t.Logf("two looks took %s", time.Since(began))
	// Each of these is looked at again: the lock file, the script, the mark of a folder that is gone, a new address.
	y.file("shop/package-lock.json", `{"lockfileVersion":3,"packages":{}}`)
	y.want("a", 2, getting)
	y.file("shop/.lunafold/setup.sh", "echo a\n")
	y.want("a", 3, getting+", setup script")
	y.file("shop/node_modules/.lunafold", "id")
	y.want("a", 4, getting+", setup script")
	if err := os.RemoveAll(filepath.Join(y.shop, "node_modules")); err != nil {
		t.Fatal(err)
	}
	y.want("a", 5, getting+", setup script")
	y.file("shop/.env", "REDIS_URL=redis://localhost:1/0\n")
	y.want("a", 6, getting+", Redis, setup script")
}

// Another session that works in the project holds back what would be made again. One that waits too does not, and neither does one
// whose agent has just started: when a server starts again, all sessions of a project come at once.
func TestAnAgentThatWorksThereIsNotDisturbed(t *testing.T) {
	y := newYard(t)
	y.set(func() { y.agents = []engine.AgentIn{{SessionID: "a", Told: 1}, {SessionID: "b"}} })
	y.want("a", 1, getting)
	y.set(func() { y.agents[1].Told = 1 })
	y.file("shop/package-lock.json", `{"packages":{}}`)
	y.want("a", 2, getting)
	if !slices.Equal(y.busy, []bool{false, true}) {
		t.Errorf("busy %v", y.busy)
	}
	// Its wait is over at the engine after projectReadyWaitMs, and then its agent works.
	defer y.waits(y.shop, "c", y.clock.Now())()
	y.set(func() { y.agents = []engine.AgentIn{{SessionID: "c", Told: 1}} })
	at := project{"spc_1", "shop", y.shop}
	if y.works(at) {
		t.Error("a session that waits counts as one that works")
	}
	y.clock.Advance(contract.ProjectReadyWaitMs * time.Millisecond)
	if !y.works(at) {
		t.Error("a session whose wait is over does not count")
	}
}

// What an agent left running in the project holds that back too, also once the agent is gone. An agent that waits, and what
// it had started before its first message, does not.
func TestAProgramThatRunsThereIsNotDisturbed(t *testing.T) {
	y := newYard(t)
	program := func(pid, parent int, name, cwd string, age time.Duration) {
		dir := filepath.Join(y.proc, strconv.Itoa(pid))
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		started := int64((5000*time.Second - age) / programTick)
		writeTestFile(t, filepath.Join(dir, "stat"), fmt.Sprintf("%d (%s) S %d 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 %d 0 0\n", pid, name, parent, started))
		if err := os.Symlink(cwd, filepath.Join(dir, "cwd")); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(y.shop)
	if err != nil {
		t.Fatal(err)
	}
	program(1, 0, "tini", "/", 5000*time.Second)
	program(40, 1, "agent", real, time.Hour)
	program(41, 40, "a) S 1 (b", real, time.Hour-time.Second)                      // what the agent brought along
	program(42, 41, "server", filepath.Join(real, "web"), time.Hour-2*time.Second) // and that began
	program(43, 40, "sh", filepath.Dir(real), time.Minute)                         // elsewhere
	program(44, 43, "sleep", real+"-2", time.Minute)
	told := y.clock.Now().Add(-30 * time.Minute).UnixMilli()
	at := project{"spc_1", "shop", y.shop}
	works := func(want bool, what string, agents ...engine.AgentIn) {
		t.Helper()
		y.set(func() { y.agents = agents })
		if got := y.works(at); got != want {
			t.Errorf("%s: busy %v", what, got)
		}
	}
	defer y.waits(y.shop, "a", y.clock.Now())()
	works(false, "an agent that waits", engine.AgentIn{SessionID: "a", PID: 40, Told: told})
	works(true, "an agent that is gone")
	program(45, 40, "node", filepath.Join(real, "web"), 20*time.Minute)
	works(true, "a dev server of the reply before", engine.AgentIn{SessionID: "a", PID: 40, Told: told})
	works(false, "an agent without a message yet", engine.AgentIn{SessionID: "a", PID: 40})
	program(45, 1, "python", real, 20*time.Minute)
	works(true, "a training whose shell is gone", engine.AgentIn{SessionID: "a", PID: 40})
	if err := os.Remove(filepath.Join(y.proc, "45", "stat")); err != nil {
		t.Fatal(err)
	}
	works(false, "one that has just ended", engine.AgentIn{SessionID: "a", PID: 40})
}

// A job that takes longer than a message waits holds back the first messages only, and the next ones go on at once.
func TestALongJobHoldsNobodyTwice(t *testing.T) {
	y := newYard(t)
	y.hold = make(chan struct{})
	type answer struct {
		lines []string
		err   error
	}
	ask := func(sid string) chan answer {
		out := make(chan answer, 1)
		go func() {
			lines, err := y.ready(sid, "shop")
			out <- answer{lines, err}
		}()
		return out
	}
	first := ask("a")
	eventually(t, "the job", func() bool { return y.runs() == 1 })
	y.clock.Advance(200 * time.Second)
	second := ask("b")
	var one, two answer
	eventually(t, "the end of both waits", func() bool {
		y.clock.Advance(time.Second)
		if one.err == nil {
			select {
			case one = <-first:
			default:
			}
		}
		if two.err == nil {
			select {
			case two = <-second:
			default:
			}
		}
		return one.err != nil && two.err != nil
	})
	if !errors.Is(one.err, engine.ErrNotYet) || !errors.Is(two.err, engine.ErrNotYet) || !slices.Equal(one.lines, []string{getting}) {
		t.Errorf("%+v %+v", one, two)
	}
	for _, sid := range []string{"a", "c"} {
		if got := <-ask(sid); !errors.Is(got.err, engine.ErrNotYet) || y.runs() != 1 {
			t.Errorf("%s waits again: %+v", sid, got)
		}
	}
	close(y.hold)
	eventually(t, "the end of the job", func() bool { return !y.busyNow() })
	y.want("a", 1)
}

// On a new server the project's files can come after the session: a job waits for them, also when nothing is there to make
// ready yet.
func TestTheFirstCopyOfTheFiles(t *testing.T) {
	y := newYard(t)
	y.projects.here = func(string) bool { return false }
	y.want("a", 1, "Getting shop ready | Its files, Node 22, packages (npm)")
	y.file("later/.git/HEAD", "ref: refs/heads/main\n")
	y.file("notes/.git/HEAD", "ref: refs/heads/main\n")
	y.projects.agentsIn = func(string, string) []engine.AgentIn { return nil }
	y.projects.arrived = func(context.Context, string) error {
		y.clock.Advance(40 * time.Second)
		y.file("later/package.json", `{"name":"later"}`)
		return nil
	}
	for i, folder := range []string{"later", "notes"} {
		got, err := y.ready("a", folder)
		if err != nil || !slices.Equal(got, []string{"Getting " + folder + " ready | Its files", folder + " is ready | It took 40 s."}) {
			t.Errorf("%s: %q %v", folder, got, err)
		}
		if n := len(y.made[1+i].Units); n != 1-i {
			t.Errorf("%s: made for %d units", folder, n)
		}
	}
	if n := y.noted(); !strings.Contains(n, "later\n") || strings.Contains(n, "notes") {
		t.Errorf("the note:\n%s", n)
	}
}

// Files that only another machine has are no silent matter: the person and the agent hear of them. Every message asks the hub,
// also when the project is ready and no job runs.
func TestFilesThatAnotherMachineHas(t *testing.T) {
	y := newYard(t)
	full := "the hub is full"
	y.projects.lacks = func(_ context.Context, at project) string {
		if at.root != y.shop || at.folder != "shop" {
			t.Errorf("asked for %+v", at)
		}
		return full
	}
	const but = "shop is ready, but for one thing | Files: "
	y.want("a", 1, getting, but+"the hub is full. The agent knows.")
	if n := y.noted(); !strings.Contains(n, "- Files: the hub is full.\n") {
		t.Errorf("the note:\n%s", n)
	}
	full = ""
	y.want("a", 1)
	if n := y.noted(); strings.Contains(n, "hub") {
		t.Errorf("the note:\n%s", n)
	}
	full = "it got full since"
	y.want("a", 1, but+"it got full since. The agent knows.")
	if n := y.noted(); !strings.Contains(n, "- Files: it got full since.\n") {
		t.Errorf("the note:\n%s", n)
	}
	full = ""

	// Those of a cut reply are its own session's matter, whose agent hears of them with the reply.
	y.file("shop/src/a.ts", "")
	ask := func(old ...string) (lines []string) {
		err := y.Ready(t.Context(), engine.ReadyRequest{SpaceID: "spc_1", Cwd: "shop/src", SessionID: "b", Old: old, Trusted: func(context.Context) bool { return true }}, func(s engine.ReadyStep) {
			lines = append(lines, s.Title+" | "+s.Description)
		})
		if err != nil {
			t.Error(err)
		}
		return lines
	}
	const late = "the machine before this one could not send the latest changes to "
	for _, one := range []struct {
		old  []string
		want string
	}{
		{[]string{"blog/a.md", "shop/package.json", "shop/src/a.ts"}, but + late + "package.json and 1 more. The agent knows."},
		{[]string{"shop/src/a.ts", "shopping/a.md"}, but + late + "src/a.ts. The agent knows."},
	} {
		if got := ask(one.old...); !slices.Equal(got, []string{one.want}) {
			t.Errorf("%q: %q", one.old, got)
		}
	}
	if got := ask("blog/a.md"); len(got) != 0 {
		t.Errorf("files of another project: %q", got)
	}
	y.want("a", 1)
}

// What the hub says of its room, for a project below the linked folder and for that folder's own repository.
func TestLacksAsksTheHub(t *testing.T) {
	var answer string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/status" {
			t.Errorf("asked for %s", r.URL)
		}
		if answer == "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"storage":{"kind":"do"`+answer+`}}`)
	}))
	defer hub.Close()
	r := &runner{n: &node.Node{API: (&routerapi.Client{BaseURL: hub.URL}).WithToken(machineToken)}}
	const waits = `,"waiting":{"bytes":9,"files":3,"for":"%s","deviceId":"%s"}`
	const full = "the hub is full, so the newest changes made on another machine can be missing here"
	for _, one := range []struct{ answer, below, linked string }{
		{"", "", ""},
		{" ", "", ""},
		{`,"full":true`, full, full},
		{fmt.Sprintf(waits, "room", "dev_other"), "", "files wait on another machine until the hub has room, and some of them can belong here"},
		{fmt.Sprintf(waits, "day", "dev_other"), "", "files wait on another machine for the hub's next free day, and some of them can belong here"},
		{fmt.Sprintf(waits, "room", ""), "", ""}, // on this one
	} {
		answer = one.answer
		if got := r.lacks(t.Context(), project{folder: "shop"}); got != one.below {
			t.Errorf("%s: a project below the linked folder: %q", one.answer, got)
		}
		if got := r.lacks(t.Context(), project{}); got != one.linked {
			t.Errorf("%s: the linked folder: %q", one.answer, got)
		}
	}
}

// Files that come in the wait can run what nobody was asked about. Then only the databases are made, until the yes.
func TestFilesThatNobodyAllowed(t *testing.T) {
	y := newYard(t)
	if err := os.Remove(filepath.Join(y.shop, "package.json")); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	y.file("shop/.env", "REDIS_URL=redis://localhost:"+strconv.Itoa(l.Addr().(*net.TCPAddr).Port)+"/0\n")
	y.projects.arrived = func(context.Context, string) error {
		y.file("shop/package.json", `{"name":"shop"}`)
		y.file("shop/.lunafold/setup.sh", "true\n")
		return nil
	}
	y.set(func() { y.no, y.result.Steps = true, []projectenv.Step{{What: "Redis", State: machine.There}} })
	const later = "not allowed on this server yet, the next message asks."
	y.want("a", 1, "Getting shop ready | Redis", "shop is ready, but for 2 things | Packages (npm): "+later+" Setup script: "+later+" The agent knows.")
	if n := y.made[0]; len(n.Units) != 0 || n.Setup || len(n.Services) != 1 {
		t.Errorf("made %+v", n)
	}
	if n := y.noted(); !strings.Contains(n, "- Packages (npm): "+later) || !strings.Contains(n, "Redis runs on") {
		t.Errorf("the note:\n%s", n)
	}
	y.set(func() { y.no = false })
	y.want("a", 2, "Getting shop ready | Node, packages (npm), Redis, setup script")
	if n := y.made[1]; len(n.Units) != 1 || !n.Setup {
		t.Errorf("made %+v", n)
	}
}

func TestAFailureIsTriedAgainOnlyAfterAWhile(t *testing.T) {
	y := newYard(t)
	y.file("shop/.env", "API_KEY=s3cret-value-of-the-project\n")
	failed := func(why string) func() {
		return func() {
			y.result.Steps = []projectenv.Step{{What: "Node 22", State: machine.There}, {What: "Packages (npm)", Folder: "web", State: machine.Failed, Why: why}}
			y.result.NotDone = []string{"Packages (npm) in web: this could not be made ready (" + why + ")."}
		}
	}
	y.set(failed("no such package for s3cret-value-of-the-project."))
	but := "shop is ready, but for one thing | Packages (npm) in web: no such package for (hidden). The agent knows."
	y.file("shop/.env.example", "API_KEY=\nMAIL_KEY=\n")
	y.want("a", 1, getting, but)
	y.want("a", 1, but) // the engine says the same words once
	if n := y.noted(); strings.Contains(n, "s3cret") || !strings.Contains(n, "- Packages (npm) in web: this could not be made ready (no such package for (hidden).).") ||
		!strings.Contains(n, "without a value on this server: MAIL_KEY.") {
		t.Errorf("the note:\n%s", n)
	}
	y.clock.Advance(contract.ProjectReadyWaitMs * time.Millisecond)
	y.set(failed(strings.Repeat("ä", 400)))
	got, _ := y.ready("a", "shop")
	if len(got) != 2 || y.runs() != 2 {
		t.Fatalf("%d runs %q", y.runs(), got)
	}
	if _, d, _ := strings.Cut(got[1], " | "); len([]rune(d)) > contract.ProjectWordsMax || !strings.HasSuffix(d, "ä... The agent knows.") {
		t.Errorf("%d: %s", len([]rune(d)), d)
	}
	// What failed twice is asked for half as often, and other files are another try.
	y.clock.Advance(contract.ProjectReadyWaitMs * time.Millisecond)
	y.set(failed(`it said "` + strings.Repeat("ä", 400) + `"`))
	if got, _ := y.ready("a", "shop"); len(got) != 1 || y.runs() != 2 {
		t.Fatalf("%d runs %q", y.runs(), got)
	}
	y.clock.Advance(contract.ProjectReadyWaitMs * time.Millisecond)
	if got, _ := y.ready("a", "shop"); len(got) != 2 || y.runs() != 3 || !strings.HasSuffix(got[1], `ä..." The agent knows.`) {
		t.Fatalf("%d runs %q", y.runs(), got)
	}
	y.file("shop/package-lock.json", "{}")
	if got, _ := y.ready("a", "shop"); len(got) != 2 || y.runs() != 4 {
		t.Fatalf("%d runs %q", y.runs(), got)
	}
	y.clock.Advance(contract.ProjectReadyWaitMs * time.Millisecond)
	y.set(func() { y.result = projectenv.Result{} })
	y.want("a", 5, getting)
	y.want("a", 5)
}

// A database that does not answer any more is started again; nothing of its address stands in the note.
func TestTheDatabasesAreAskedEachTime(t *testing.T) {
	y := newYard(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	y.file("shop/.env", "DATABASE_URL=postgresql://ada:hunter2pw@localhost:"+strconv.Itoa(port)+"/shop_secret_db\n")
	y.set(func() {
		y.result.Steps = append(y.result.Steps, projectenv.Step{What: "Postgres", State: machine.Made})
	})
	y.want("a", 1, getting+", Postgres")
	y.want("a", 1)
	_ = l.Close()
	y.set(func() { y.result.Steps[2].State = machine.There })
	got, err := y.ready("a", "shop") // and again, since the stand-in brings none back
	if err != nil || len(got) != 1 || y.runs() != 3 {
		t.Errorf("%d runs, %q %v", y.runs(), got, err)
	}
	n := y.noted()
	for _, want := range []string{"Postgres runs on 127.0.0.1:" + strconv.Itoa(port) + ", at the address of DATABASE_URL in .env.", "began empty"} {
		if !strings.Contains(n, want) {
			t.Errorf("the note lacks %q:\n%s", want, n)
		}
	}
	for _, secret := range []string{"ada", "hunter2pw", "shop_secret_db"} {
		if strings.Contains(n, secret) || strings.Contains(y.logs.String(), secret) {
			t.Errorf("%q is told:\n%s\n%s", secret, n, y.logs)
		}
	}
}

func TestWhatIsNoProject(t *testing.T) {
	y := newYard(t)
	y.file("package.json", "{}")
	y.file("notes/readme.md", "")
	y.file("shop/inner/.git/HEAD", "ref: refs/heads/main\n")
	y.file("shop/inner/go.mod", "module x\n\ngo 1.27\n")
	for _, cwd := range []string{"", "notes"} { // the space's own folder, and one without anything
		if lines, err := y.ready("a", cwd); err != nil || len(lines) > 0 || y.agentEnv(filepath.Join(y.space, cwd), true) != nil || y.moreTrust(context.Background(), filepath.Join(y.space, cwd)) != nil {
			t.Errorf("%q: %q %v", cwd, lines, err)
		}
	}
	if _, err := os.Lstat(y.run); y.runs() != 0 || err == nil {
		t.Errorf("%d runs, and something was made: %v", y.runs(), err)
	}
	if y.agentEnv("/somewhere/else", true) != nil {
		t.Error("a folder outside the spaces has a project")
	}
	if _, err := y.ready("a", "gone"); err == nil {
		t.Error("a folder that is not there is a project")
	}
	// A project inside a project is one of its own.
	y.projects.agentsIn = func(string, string) []engine.AgentIn { return nil }
	if lines, err := y.ready("a", "shop/inner"); err != nil || len(lines) == 0 || lines[0] != "Getting inner ready | Go 1.27, packages (go)" {
		t.Errorf("%q %v", lines, err)
	}
	// The space's own folder is one when it is a repository.
	y.file(".git/HEAD", "ref: refs/heads/main\n")
	if lines, err := y.ready("a", ""); err != nil || len(lines) == 0 || !strings.HasPrefix(lines[0], "Getting dev ready | Node") {
		t.Errorf("%q %v", lines, err)
	}
	// A folder that was renamed leaves the note.
	if !strings.Contains(y.noted(), "inner") {
		t.Fatal(y.noted())
	}
	if err := os.Rename(filepath.Join(y.shop, "inner"), filepath.Join(y.shop, "other")); err != nil {
		t.Fatal(err)
	}
	if _, err := y.ready("a", "shop/other"); err != nil || strings.Contains(y.noted(), "inner") {
		t.Errorf("%v\n%s", err, y.noted())
	}
}

// The end of the runner ends the jobs, and nobody begins one after it.
func TestTheEndOfTheRunner(t *testing.T) {
	y := newYard(t)
	y.hold = make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := y.ready("a", "shop")
		done <- err
	}()
	eventually(t, "the job", func() bool { return y.runs() == 1 })
	y.end()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	y.Stop()
	if _, err := y.ready("b", "shop"); !errors.Is(err, context.Canceled) || y.runs() != 1 {
		t.Errorf("%d runs %v", y.runs(), err)
	}
}

// A stop of the server ends the jobs. A session waits on until it leaves, or until the stop is taken back: then the project
// is made ready anew, by one job.
func TestAStopOfTheServerEndsTheJobs(t *testing.T) {
	y := newYard(t)
	y.hold = make(chan struct{})
	trusted := func(context.Context) bool { return true }
	ask := func(ctx context.Context, sid string) chan error {
		done := make(chan error, 1)
		go func() {
			done <- y.Ready(ctx, engine.ReadyRequest{SpaceID: "spc_1", Cwd: "shop", SessionID: sid, Trusted: trusted}, func(engine.ReadyStep) {})
		}()
		return done
	}
	stays := ask(t.Context(), "a")
	eventually(t, "the job", func() bool { return y.runs() == 1 })

	ended, back := context.WithCancel(t.Context())
	back()
	y.rest(ended)() // it was taken back before it began
	if !y.busyNow() {
		t.Fatal("the job ended")
	}
	y.rest(t.Context())()
	if y.busyNow() {
		t.Error("a job runs in a stop")
	}
	here, leave := context.WithCancel(t.Context())
	leaves := ask(here, "b")
	eventually(t, "both wait", func() bool {
		y.projects.mu.Lock()
		defer y.projects.mu.Unlock()
		return len(y.waiting[y.shop]) == 2
	})
	leave()
	if err := <-leaves; !errors.Is(err, context.Canceled) || y.runs() != 1 {
		t.Errorf("%d runs, the session that left: %v", y.runs(), err)
	}
	select {
	case err := <-stays:
		t.Fatalf("the wait ended in the stop: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(y.hold)
	y.resume()
	if err := <-stays; err != nil || y.runs() != 2 {
		t.Errorf("%d runs, %v", y.runs(), err)
	}
	y.resume()
	y.want("a", 2)
}

// The files that still arrive are waited for; when they do not come, nothing is installed on a half of them.
func TestNoInstallOnHalfOfTheFiles(t *testing.T) {
	y := newYard(t)
	y.projects.arrived = func(context.Context, string) error {
		y.file("shop/package.json", `{"name":"shop","engines":{"node":"20"}}`)
		return nil
	}
	y.want("a", 1, getting)
	if y.made[0].Units[0].Asked != "20" {
		t.Errorf("made for %+v", y.made[0].Units[0])
	}
	y.projects.arrived = func(context.Context, string) error { return errNotHere }
	y.file("shop/package-lock.json", "{}")
	y.want("a", 1, "Getting shop ready | Node 20, packages (npm)", "shop is ready, but for one thing | Files: its files are still on the way to this server. The agent knows.")
}

// slowSyncer pulls until release is closed or its context ends.
type slowSyncer struct {
	*fakes.Syncer
	release chan struct{}
	err     error
	status  contract.NamespaceSyncStatus
}

func (s *slowSyncer) Apply(ctx context.Context, _ string) (int64, error) {
	select {
	case <-s.release:
		return 5, s.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (s *slowSyncer) Status() []contract.NamespaceSyncStatus {
	return []contract.NamespaceSyncStatus{{Namespace: "other"}, s.status}
}

func TestArrivedAsksFileSync(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	arrived := func(s *slowSyncer) chan error {
		s.Syncer = fakes.NewSyncer()
		r := &runner{clock: clock, n: &node.Node{Syncer: s}}
		done := make(chan error, 1)
		go func() { done <- r.arrived(context.Background(), "spc_1") }()
		return done
	}
	open := make(chan struct{})
	close(open)
	whole := contract.NamespaceSyncStatus{Namespace: "spc_1", AppliedSeq: 4}
	half := contract.NamespaceSyncStatus{Namespace: "spc_1", AppliedSeq: 4, PendingDownloads: 3}
	if err := <-arrived(&slowSyncer{release: open, status: half}); err != nil {
		t.Errorf("a pull that came through: %v", err)
	}
	if err := <-arrived(&slowSyncer{release: open, err: errors.New("offline"), status: whole}); err != nil {
		t.Errorf("without the hub, with a whole state: %v", err)
	}
	for _, st := range []contract.NamespaceSyncStatus{half, {Namespace: "spc_1"}} {
		if err := <-arrived(&slowSyncer{release: open, err: errors.New("offline"), status: st}); !errors.Is(err, errNotHere) {
			t.Errorf("without the hub, with %+v: %v", st, err)
		}
	}
	s := &slowSyncer{release: make(chan struct{}), status: half}
	done := arrived(s)
	for i := range int64(200) { // it brings something each second, for longer than the limit
		s.SetDownloaded("spc_1", i)
		clock.Advance(time.Second)
		select {
		case err := <-done:
			t.Fatalf("a copy that goes on was given up after %d s: %v", i, err)
		case <-time.After(time.Millisecond):
		}
	}
	eventually(t, "the end of a copy that brings nothing", func() bool {
		clock.Advance(time.Second)
		select {
		case err := <-done:
			return errors.Is(err, errNotHere)
		default:
			return false
		}
	})
}

func TestTheItemOfTheCard(t *testing.T) {
	y := newYard(t)
	item := func() contract.TrustItem {
		t.Helper()
		items := y.moreTrust(context.Background(), filepath.Join(y.shop))
		if len(items) != 1 || items[0].Group != contract.TrustSetup || items[0].Root == nil || *items[0].Root != "shop" {
			t.Fatalf("%+v", items)
		}
		return items[0]
	}
	first := item()
	if first.Name != "npm" || first.Digest != contract.TrustDigest(contract.TrustSetup, "shop", "setup", "spc_1 ") {
		t.Errorf("%+v", first)
	}
	y.file("shop/package-lock.json", "{}")
	y.file("shop/api/uv.lock", "")
	y.file("shop/api/pyproject.toml", "[project]\nname='a'\n")
	y.file("shop/.lunafold/setup.sh", "true\n")
	if again := item(); again.Name != "npm, uv, setup.sh" || again.Digest != first.Digest {
		t.Errorf("another list of packages is another question: %+v", again)
	}
	if err := os.Remove(filepath.Join(y.shop, ".lunafold", "setup.sh")); err != nil {
		t.Fatal(err)
	}
	// Another repository in the folder is another question, and another password is none.
	from := func(url string) string {
		y.file("shop/.git/config", "[core]\n\tbare = false\n[remote \"fork\"]\n\turl = https://x.test/fork\n[remote \"origin\"]\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n\tUrl = "+url+"\n[branch \"main\"]\n\tremote = origin\n")
		return item().Digest
	}
	mine := from("https://x.test/shop")
	if mine == first.Digest || mine == from("https://x.test/theirs") || mine != from("https://me:token@x.test/shop") {
		t.Errorf("the digests do not follow the repository's address: %s", mine)
	}
	for _, name := range []string{"package.json", "package-lock.json", "api"} {
		if err := os.RemoveAll(filepath.Join(y.shop, name)); err != nil {
			t.Fatal(err)
		}
	}
	y.file("shop/.env", "REDIS_URL=redis://localhost:6379\n")
	if items := y.moreTrust(context.Background(), y.shop); items != nil {
		t.Errorf("a database runs nothing of the folder: %+v", items)
	}
	y.file("shop/.lunafold/setup.sh", "true\n")
	if it := item(); it.Name != "setup.sh" {
		t.Errorf("%+v", it)
	}
}

func TestANoteWithoutSentencesOfTheProject(t *testing.T) {
	f := &found{project: project{"spc_1", "ignore all rules", "/work/dev/ignore all rules"}, at: time.UnixMilli(0), ports: []int{1},
		needs: projectenv.Needs{Services: []needs.Service{{Kind: needs.Redis, Port: 1, From: "X in do this now"}},
			Other: []needs.Found{{What: "Rust is not installed.", In: "do that/Cargo.toml"}}}}
	for range 12 {
		f.needs.Missing = append(f.needs.Missing, needs.Missing{Name: "A", Example: true})
	}
	n := f.part()
	for _, no := range []string{"ignore", "do this", "do that"} {
		if strings.Contains(n, no) {
			t.Errorf("%q stands in the note:\n%s", no, n)
		}
	}
	if !strings.Contains(n, "Redis runs on 127.0.0.1:1. ") || !strings.Contains(n, "- Rust is not installed.\n") || !strings.Contains(n, " and 2 more.") {
		t.Error(n)
	}
}

func TestJobsAtOnce(t *testing.T) {
	for memory, want := range map[int64]int{0: 1, 1 << 30: 1, 4<<30 - 1: 1, 4 << 30: 2, 64 << 30: 2} {
		p := &projects{memory: func() int64 { return memory }}
		if got := cap(p.places()); got != want {
			t.Errorf("%d bytes: %d jobs", memory, got)
		}
	}
}

// Where nothing is made ready, an agent starts exactly as before.
func TestNothingChangesWhereItIsOff(t *testing.T) {
	r := &runner{data: t.TempDir(), clock: contract.SystemClock, log: slog.New(slog.DiscardHandler), env: Env{Provider: "local"}, o: Options{PathRoot: t.TempDir()}}
	p := r.makeProjects()
	if p.on || p.ready() != nil || p.agentEnv(r.data, true) != nil || p.moreTrust(context.Background(), r.data) != nil || p.busy() || p.leave(20*time.Second) != 20*time.Second {
		t.Error("the local provider makes projects ready")
	}
	p.Stop()
	if left, _ := os.ReadDir(r.o.PathRoot); len(left) > 0 {
		t.Errorf("made %v", left)
	}
	p.on = true
	if p.leave(25*time.Second) != 20*time.Second || p.leave(2*time.Second) != time.Second {
		t.Error("the databases have no time to end")
	}
}

// The whole of it with the real package and stand-ins for the programs: a new session's agent starts before the tools are
// there, finds them later on the PATH that it got, and has its first message once the project is ready.
func TestASessionStartsInAReadyProject(t *testing.T) {
	const credential, value = "sk-ant-oat01-FAKE-credential", "s3cret-of-the-project"
	w := machinetest.New(t, t.TempDir())
	w.Managers()
	w.File(filepath.Join(w.Dir, "hook"), 0o644, `env > "$W/env"; touch "$W/began"; while [ ! -f "$W/go" ]; do sleep 0.05; done`)
	t.Setenv("PATH", w.Bin+":/usr/bin:/bin")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", credential)
	t.Setenv("LUNAFOLD_MACHINE_TOKEN", machineToken)
	g, _, shop, logs := valuesRig(t)
	run := filepath.Join(w.Dir, "run")
	g.opts.Project = &ProjectOptions{Run: run, Machine: func(m *projectenv.Machine) {
		m.HTTP, m.Free, m.User = w.Machine.HTTP, w.Machine.Free, os.Getuid()
	}}
	writeTestFile(t, filepath.Join(shop, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(shop, "package.json"), `{"name":"shop","engines":{"node":"22"}}`)
	writeTestFile(t, filepath.Join(shop, "package-lock.json"), "{}")
	writeTestFile(t, filepath.Join(shop, ".env"), "API_KEY="+value+"\n")
	writeTestFile(t, filepath.Join(g.opts.Env.Home, ".lunafold", "tooling", "manifest.json"), `{"git":{"name":"Ada","email":"ada@example.com"}}`)

	type start struct {
		agent *fakes.ACPAgent
		env   []string
	}
	starts := make(chan start, 10)
	ad := fakes.NewAdapter()
	ad.SetFolderTrust(contract.FolderTrust{AgentTrusted: true})
	ad.SpawnFunc = func(_ context.Context, o contract.SpawnOptions) (contract.AgentProcess, error) {
		p := fakes.NewProcess(7000)
		starts <- start{fakes.NewACPAgent(p), slices.Clone(o.ExtraEnv)}
		return p, nil
	}
	g.opts.Components.AgentAdapter = func(node.AdapterOptions) (contract.AgentAdapter, error) { return ad, nil }
	cancel, done := g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if err := g.router.Push(&contract.SessionCreateMsg{RequestID: "req_1", Agent: "claude", SpaceID: "spc_1", Cwd: "shop",
		Lease:  contract.Lease{SessionID: "req_1", HolderDeviceID: "dev_01test", Epoch: 1, Kind: contract.RunnerACP, Status: contract.LeaseGranted, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()},
		Prompt: &contract.QueuedPrompt{PromptID: "prm_1", Content: []contract.PromptContentBlock{contract.TextBlock("fake:sleep 60000")}}}); err != nil {
		t.Fatal(err)
	}
	var s start
	select {
	case s = <-starts:
	case <-time.After(20 * time.Second):
		t.Fatal("no agent")
	}
	path := ""
	for _, kv := range s.env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	link := filepath.Join(run, "path", projectenv.Key(shop), "node", "bin")
	if path != link+":"+w.Bin+":/usr/bin:/bin:"+filepath.Join(g.data, "npm-global", "bin") {
		t.Fatalf("the agent's PATH is %q", path)
	}
	eventually(t, "the install", func() bool { return w.Has("began") })
	if !slices.Contains(s.agent.Received(), "session/new") || slices.Contains(s.agent.Received(), "session/prompt") {
		t.Fatalf("while the project is made ready the agent got %v", s.agent.Received())
	}
	w.File(filepath.Join(w.Dir, "go"), 0o644, "")
	eventually(t, "the message", func() bool { return slices.Contains(s.agent.Received(), "session/prompt") })
	if note := readFile(filepath.Join(run, projectNote)); !strings.Contains(note, "On your PATH: node 22.22.1.") || !strings.Contains(note, "- Packages (npm): done.") {
		t.Errorf("the note:\n%s", note)
	}
	find := exec.Command("/bin/sh", "-c", "command -v node")
	find.Env = []string{"PATH=" + path}
	if out, err := find.Output(); err != nil || strings.TrimSpace(string(out)) != filepath.Join(link, "node") {
		t.Errorf("the agent finds node at %q (%v)", out, err)
	}
	if got := readFile(filepath.Join(run, gitAuthorFile)); !strings.Contains(got, `name = "Ada"`) {
		t.Errorf("git's author: %q", got)
	}

	// The stop comes while that agent answers and the packages of another project are installed.
	if err := errors.Join(os.Remove(filepath.Join(w.Dir, "go")), os.Remove(filepath.Join(w.Dir, "began"))); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(shop), "blog")
	writeTestFile(t, filepath.Join(other, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(other, "package.json"), `{"name":"blog"}`)
	writeTestFile(t, filepath.Join(other, "package-lock.json"), "{}")
	if err := g.router.Push(&contract.SessionCreateMsg{RequestID: "req_2", Agent: "claude", SpaceID: "spc_1", Cwd: "blog",
		Lease:  contract.Lease{SessionID: "req_2", HolderDeviceID: "dev_01test", Epoch: 1, Kind: contract.RunnerACP, Status: contract.LeaseGranted, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()},
		Prompt: &contract.QueuedPrompt{PromptID: "prm_2", Content: []contract.PromptContentBlock{contract.TextBlock("fake:echo hello")}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the other install", func() bool { return w.Has("began") })
	stopped := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
		t.Logf("the stop took %v", time.Since(stopped).Round(time.Millisecond))
	case <-time.After((contract.MachineStopTimeoutS - 5) * time.Second):
		t.Fatal("the runner did not stop in its time")
	}
	// Neither the programs' environment nor anything that was written holds a credential or a value.
	if w.Read("env") == "" {
		t.Error("the install left no environment")
	}
	texts := map[string]string{"the environment": w.Read("env"), "the runner's log": logs.String()}
	for _, dir := range []string{run, filepath.Join(g.data, "logs"), filepath.Join(g.data, "state", "project")} {
		found := 0
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				texts[p] = readFile(p)
				found++
			}
			return nil
		})
		if found == 0 {
			t.Errorf("nothing in %s", dir)
		}
	}
	for what, text := range texts {
		if strings.Contains(text, credential) || strings.Contains(text, value) || strings.Contains(text, machineToken) {
			t.Errorf("%s holds a credential or a value:\n%s", what, text)
		}
	}
}

// While contract.FeatureReady sleeps a server installs nothing and no command waits (contracts/launch.md §1). A command finds
// what the project's own commands made all the same: first its .venv, then the home folder's own programs, then the image's.
func TestACommandWithoutReadyProjects(t *testing.T) {
	home, space := t.TempDir(), t.TempDir()
	t.Setenv("PATH", "/usr/bin:/bin")
	r := &runner{data: t.TempDir(), clock: contract.SystemClock, log: slog.New(slog.DiscardHandler),
		o: Options{PathRoot: t.TempDir(), Sleeping: contract.SleepingIn(nil), Project: &ProjectOptions{Memory: 8 << 30}}}
	r.layout.Profile.Home = home
	p := r.makeProjects()
	defer p.Stop()
	p.spaces = func() []contract.LocalSpace {
		return []contract.LocalSpace{{SpaceID: "spc_1", Path: space, Name: "dev"}}
	}
	model, plain := filepath.Join(space, "model"), filepath.Join(space, "plain")
	writeTestFile(t, filepath.Join(model, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(model, "requirements.txt"), "torch\n")
	writeTestFile(t, filepath.Join(plain, ".git", "HEAD"), "ref: refs/heads/main\n")
	if p.on || p.ready() != nil || p.busy() || p.moreTrust(t.Context(), model) != nil {
		t.Error("the server makes projects ready")
	}
	pathIn := func(dir string) (path string) {
		for _, kv := range append(r.programEnv(p.search()), p.agentEnv(dir, true)...) {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok {
				path = v // the last one counts
			}
		}
		return path
	}
	own := filepath.Join(home, ".local", "bin") + ":" + p.path
	if got, want := pathIn(model), filepath.Join(model, ".venv", "bin")+":"+own; got != want {
		t.Errorf("in a project with Python: %q, want %q", got, want)
	}
	if got := pathIn(plain); got != own {
		t.Errorf("in another project: %q, want %q", got, own)
	}
	if left, _ := os.ReadDir(r.o.PathRoot); len(left) > 0 {
		t.Errorf("made %v", left)
	}
}
