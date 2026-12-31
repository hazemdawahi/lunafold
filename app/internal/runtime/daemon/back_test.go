package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/localtools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// backWorld is a hub with the work of another computer, and what of it is on this one.
type backWorld struct {
	*env
	t *testing.T

	mu       sync.Mutex
	projects []contract.ProjectRestore
	back     agentstate.Back
	sessions []contract.SessionSummary
	devices  []contract.Device
	envFiles []contract.ValuesFile
	// computers is what a hub says that brings values to computers.
	computers []contract.ValuesComputer
	hangs     chan struct{} // not nil: the router answers no question about its lists until it is closed
	silent    bool          // the router does not say what it knows of the environment files
	refuses   bool          // the router has no sessions in this version (contracts/launch.md), and nobody may ask for them
}

type countingSyncer struct {
	*fakes.Syncer
	w *backWorld
}

func (s countingSyncer) RestoreProjects() ([]contract.ProjectRestore, bool) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	return slices.Clone(s.w.projects), true
}

type countingAgent struct {
	*fakes.AgentState
	w *backWorld
}

func (a countingAgent) Restore() agentstate.Back {
	a.w.mu.Lock()
	defer a.w.mu.Unlock()
	b := a.w.back
	b.Sessions = slices.Clone(b.Sessions)
	return b
}

const oldLaptop, phoneServer = "dev_old", "dev_box"

func newBackWorld(t *testing.T) *backWorld {
	w := &backWorld{env: newEnv(t), t: t, back: agentstate.Back{Listed: true}}
	off := time.Now().Add(-48 * time.Hour).UnixMilli()
	w.devices = []contract.Device{
		{DeviceID: oldLaptop, Kind: contract.DeviceLaptop, Name: "MacBook-Pro", CreatedAt: 1, Presence: contract.PresenceOffline, LastSeenAt: &off},
		{DeviceID: phoneServer, Kind: contract.DeviceMachine, Name: "gpu-box", CreatedAt: 2, Presence: contract.PresenceOnline},
		{DeviceID: "dev_01test", Kind: contract.DeviceLaptop, Name: "Test Mac", CreatedAt: 3, Presence: contract.PresenceOnline},
	}
	w.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return countingSyncer{w.syncer, w}, nil }
	w.opts.Components.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) {
		return countingAgent{fakes.NewAgentState(), w}, nil
	}
	w.router.Handle("GET /v1/values", func(rw http.ResponseWriter, _ *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.silent {
			http.Error(rw, "", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(rw).Encode(contract.ValuesView{Files: w.envFiles, Yeses: []contract.ValuesYes{}, Computers: w.computers})
	})
	w.router.Handle("GET /v1/sessions", func(rw http.ResponseWriter, _ *http.Request) {
		w.mu.Lock()
		hangs, refuses := w.hangs, w.refuses
		w.mu.Unlock()
		if refuses {
			t.Error("the hub was asked for the sessions")
			http.Error(rw, "", http.StatusNotImplemented)
			return
		}
		if hangs != nil {
			<-hangs
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		_ = json.NewEncoder(rw).Encode(contract.SessionsPage{Sessions: w.sessions})
	})
	w.router.Handle("GET /v1/devices", func(rw http.ResponseWriter, _ *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		_ = json.NewEncoder(rw).Encode(contract.DevicesResponse{Devices: w.devices})
	})
	return w
}

func (w *backWorld) change(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
}

// session adds a stored session of a project, last used so many hours ago.
func (w *backWorld) session(id, folder string, hours int, here bool) *contract.SessionSummary {
	title := "Session " + id
	at := time.Now().Add(-time.Duration(hours) * time.Hour)
	left := int64(1000)
	if here {
		left = 0
	}
	w.back.Sessions = append(w.back.Sessions, restore.Session{ID: id, Project: w.spaceID + "/" + folder, Active: at, Here: here, Left: left})
	w.sessions = append(w.sessions, contract.SessionSummary{SessionID: id, Agent: "claude", SpaceID: w.spaceID, Cwd: folder, Title: &title,
		Where: contract.WhereLaptop, StateSync: contract.StateSyncPartial, LastActivityAt: at.UnixMilli(), RegisteredByDeviceID: oldLaptop})
	return &w.sessions[len(w.sessions)-1]
}

func (w *backWorld) folder(name string) string {
	return filepath.Join(filepath.Dir(w.paths.Root), "work", name)
}

// run starts the daemon as Run does, and gives it to the test. set runs before anything does.
func (w *backWorld) run(set func(*Daemon)) (d *Daemon, c *control.Client, stop func()) {
	w.t.Helper()
	cfg, _, err := config.Load(w.paths.ConfigFile)
	if err != nil {
		w.t.Fatal(err)
	}
	cfg.DeviceID = "dev_01test" // as the router says it
	d = &Daemon{opts: w.opts, cfg: cfg, log: w.opts.Logger, token: testToken, stopReq: make(chan string, 1)}
	ln, err := control.Listen(w.paths.Socket)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := d.build(); err != nil {
		w.t.Fatal(err)
	}
	if set != nil {
		set(d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.serve(ctx, ln) }()
	stop = sync.OnceFunc(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			w.t.Error("the daemon did not stop")
		}
		ln.Close()
	})
	w.t.Cleanup(stop)
	c = control.NewClient(w.paths.Socket)
	waitFor(w.t, func() bool { st, err := c.Status(context.Background()); return err == nil && st.Router.Connected })
	return d, c, stop
}

// installWait is how long a test waits for what an install does. An install comes behind everything else on the computer
// (taskpolicy -b): on a busy Mac with three processors a script of five lines stood still for 46 s.
const installWait = 5 * time.Minute

// until asks until ok, and returns the last answer.
func (w *backWorld) until(c *control.Client, ok func(control.Back) bool) control.Back {
	w.t.Helper()
	var b control.Back
	for end := time.Now().Add(installWait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		var err error
		if b, err = c.Back(context.Background()); err == nil && ok(b) {
			return b
		}
	}
	data, _ := json.Marshal(b)
	w.t.Fatalf("not reached: %s", data)
	return b
}

func in(state contract.RestoreState) func(control.Back) bool {
	return func(b control.Back) bool { return b.Restore != nil && b.Restore.State == state }
}

func (w *backWorld) marker() string {
	data, _ := os.ReadFile(filepath.Join(w.paths.StateDir, "back.json"))
	return string(data)
}

// state.md §13.8: the counts go on over a restart, no state is said before it is true, and "everything" goes out once.
func TestAComputerThatJoinedCountsUntilEverythingIsBack(t *testing.T) {
	w := newBackWorld(t)
	for _, p := range []string{"shop", "blog"} {
		if err := os.MkdirAll(w.folder(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 10, Here: 4, Left: 600}, {SpaceID: w.spaceID, Path: "blog", Files: 5, Left: 500}}
	w.back.Setup = restore.Count{Here: 1, All: 3, Left: 20}
	w.session("ses_blog", "blog", 30, false)
	w.session("ses_shop", "shop/web", 2, false)
	if err := os.MkdirAll(w.folder("shop/web"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, c, stop := w.run(nil)
	b := w.until(c, func(b control.Back) bool { return in(contract.RestoreComing)(b) && b.Restore.Projects != nil })
	r := b.Restore
	if *r.Projects != (contract.RestoreCount{All: 2, Bytes: 1100}) || *r.Sessions != (contract.RestoreCount{All: 2, Bytes: 2000}) ||
		*r.Setup != (contract.RestoreCount{Here: 1, All: 3, Bytes: 20}) || r.Last.SessionID != "ses_shop" || r.Last.Here {
		t.Fatalf("restore %+v", r)
	}
	if b.Facts.Last.Name != "shop" || b.Facts.Session.Folder != w.folder("shop/web") || b.Facts.Session.Title != "Session ses_shop" {
		t.Fatalf("facts %+v %+v", b.Facts.Last, b.Facts.Session)
	}

	// The project used last and its session came, and the daemon starts again.
	w.change(func() { w.projects[0].Here, w.projects[0].Left = 10, 0 })
	w.until(c, func(b control.Back) bool { return in(contract.RestoreComing)(b) && b.Restore.Projects.Here == 1 })
	stop()
	w.change(func() { w.back.Sessions[1].Here, w.back.Sessions[1].Left = true, 0 })
	d, c, _ := w.run(nil)
	if b := w.until(c, in(contract.RestoreGoOn)); !b.Restore.Last.Here || b.Restore.Projects.Here != 1 {
		t.Fatalf("restore %+v", b.Restore)
	}

	// The line is cut: what was true stays, and nothing new is said.
	if err := c.TestNetwork(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { st, _ := c.Status(context.Background()); return !st.Router.Connected })
	w.change(func() { w.projects[1].Here, w.projects[1].Left = 5, 0 })
	for range 3 {
		if b, err := c.Back(context.Background()); err != nil || b.Restore.State != contract.RestoreGoOn || b.Restore.Projects.Here != 1 || b.Restore.LeftMs != nil {
			t.Fatalf("without the router: %+v %v", b.Restore, err)
		}
		time.Sleep(lookFresh)
	}
	if err := c.TestNetwork(context.Background(), true); err != nil {
		t.Fatal(err)
	}

	w.change(func() {
		w.back.Sessions[0].Here, w.back.Sessions[0].Left, w.back.Sessions[0].LeftRest = true, 0, 70
		w.back.Setup = restore.Count{Here: 3, All: 3}
	})
	if b := w.until(c, in(contract.RestoreWorkHere)); *b.Restore.RestBytes != 70 {
		t.Fatalf("restore %+v", b.Restore)
	}
	if !strings.Contains(w.marker(), backComing) {
		t.Fatalf("marker %s", w.marker())
	}
	w.change(func() { w.back.Sessions[0].LeftRest = 0 })
	w.until(c, in(contract.RestoreEverything))
	if !strings.Contains(w.marker(), backDone) {
		t.Fatalf("marker %s", w.marker())
	}
	told := func() (states []contract.RestoreState) {
		for _, m := range fakews.OfType[*contract.DeviceStatusMsg](w.router) {
			if m.Status.Restore != nil {
				states = append(states, m.Status.Restore.State)
			}
		}
		return states
	}
	deadline := time.Now().Add(30 * time.Second)
	for !slices.Contains(told(), contract.RestoreEverything) {
		if time.Now().After(deadline) {
			t.Fatalf("the router heard %v", told())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if r := d.back.forRouter(); r != nil {
		t.Fatalf("said again: %+v", r)
	}
	// The screen that is open still shows it, and new work does not start it anew.
	w.change(func() { w.projects[0].Left = 9 })
	time.Sleep(lookFresh)
	if b, _ := c.Back(context.Background()); b.Restore == nil || b.Restore.State != contract.RestoreEverything {
		t.Fatalf("after everything: %+v", b.Restore)
	}
}

func TestWhoNeverCounts(t *testing.T) {
	for name, set := range map[string]func(w *backWorld){
		"a computer that had a state": func(w *backWorld) {
			if err := os.WriteFile(filepath.Join(w.paths.StateDir, "sync.db"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"the first computer": func(w *backWorld) { w.devices = w.devices[1:] },
		"an older one than the other": func(w *backWorld) {
			w.devices[0].CreatedAt = 9
		},
		"a hub with nothing in it": func(w *backWorld) { w.projects, w.back.Sessions, w.sessions = nil, nil, nil },
	} {
		t.Run(name, func(t *testing.T) {
			w := newBackWorld(t)
			w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 10, Left: 600}}
			w.session("ses_shop", "shop", 2, false)
			set(w)
			d, c, _ := w.run(nil)
			w.until(c, func(b control.Back) bool { return b.Restore == nil && b.Facts == nil })
			if d.back.forRouter() != nil || !strings.Contains(w.marker(), backDone) {
				t.Fatalf("restore %+v, marker %s", d.back.forRouter(), w.marker())
			}
		})
	}
}

// What only the router knows decides which session the owner goes on with.
func TestTheSessionToGoOnWith(t *testing.T) {
	online := func(w *backWorld) { w.devices[0].Presence = contract.PresenceOnline }
	for name, c := range map[string]struct {
		set       func(w *backWorld)
		last      string
		newer     bool
		elsewhere []string
		cannot    []restore.Cannot // without the time
		sessions  int
	}{
		"started from the phone, on the old laptop": {set: func(w *backWorld) {
			from := "web"
			w.session("ses_phone", "shop", 1, true).CreatedFrom = &from
		}, last: "ses_phone", sessions: 2},
		"started from the phone, its place is a server": {set: func(w *backWorld) {
			w.session("ses_phone", "shop", 1, true).Where = contract.WhereCloud
		}, last: "ses_shop", newer: true, elsewhere: []string{"gpu-box"}, sessions: 1},
		"runs on a server": {set: func(w *backWorld) {
			box := phoneServer
			w.session("ses_run", "shop", 1, false).RunnerDeviceID = &box
		}, last: "ses_shop", newer: true, elsewhere: []string{"gpu-box"}, sessions: 1},
		"open on the old laptop, which is on": {set: func(w *backWorld) {
			online(w)
			w.session("ses_open", "shop", 1, true).Attached = &contract.SessionAttached{DeviceID: oldLaptop, Kind: "tui"}
		}, last: "ses_shop", newer: true, elsewhere: []string{"MacBook-Pro"}, sessions: 1},
		"was open on the old laptop, which is off": {set: func(w *backWorld) {
			w.session("ses_open", "shop", 1, true).Attached = &contract.SessionAttached{DeviceID: oldLaptop, Kind: "tui"}
		}, last: "ses_open", sessions: 2},
		"its folder is not here": {set: func(w *backWorld) { w.session("ses_gone", "shop/gone", 1, true) },
			last: "ses_shop", newer: true, cannot: []restore.Cannot{{What: "1 session", Why: "its folder is not here"}}, sessions: 1},
		"only the old laptop has it": {set: func(w *backWorld) {
			w.session("ses_only", "shop", 1, false).StateSync = contract.StateSyncMetadata
			w.back.Sessions = w.back.Sessions[:1]
		}, last: "ses_shop", newer: true, cannot: []restore.Cannot{{What: "1 session", Computer: "MacBook-Pro"}}, sessions: 1},
		"the old laptop went off before it said that all of it is up": {set: func(w *backWorld) {
			w.session("ses_long_ago", "shop", 5000, false).StateSync = contract.StateSyncMetadata
			w.back.Sessions = w.back.Sessions[:1] // the agent would delete it here at once
			w.back.Stored = map[string]bool{"ses_long_ago": true}
		}, last: "ses_shop", sessions: 1},
		"put away":          {set: func(w *backWorld) { w.session("ses_archived", "shop", 1, true).Archived = true }, last: "ses_shop", sessions: 2},
		"no session at all": {set: func(w *backWorld) { w.back.Sessions, w.sessions = nil, nil }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newBackWorld(t)
			if err := os.MkdirAll(w.folder("shop"), 0o755); err != nil {
				t.Fatal(err)
			}
			w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 1, Here: 1, Used: 5}, {SpaceID: w.spaceID, Path: "blog", Files: 1, Left: 5, Used: 1}}
			w.session("ses_shop", "shop", 2, true)
			c.set(w)
			_, cl, _ := w.run(nil)
			f := w.until(cl, func(b control.Back) bool { return b.Facts != nil && b.Facts.Listed }).Facts
			last := ""
			if f.Session != nil {
				last = f.Session.ID
			}
			for i := range f.Cannot {
				if since := f.Cannot[i].OffSince; f.Cannot[i].Computer != "" && since.IsZero() {
					t.Fatal("no word since when it is off")
				}
				f.Cannot[i].OffSince = time.Time{}
			}
			if last != c.last || f.Newer != c.newer || !slices.Equal(f.Elsewhere, c.elsewhere) || !slices.Equal(f.Cannot, c.cannot) ||
				f.Sessions.All != c.sessions || f.Last == nil || f.Last.Name != "shop" {
				t.Fatalf("last %q newer %v elsewhere %v cannot %+v sessions %+v project %+v", last, f.Newer, f.Elsewhere, f.Cannot, f.Sessions, f.Last)
			}
		})
	}
}

// The old laptop comes online in the middle and sends a session that only it had, while this Mac slept.
func TestTheOldLaptopComesBackInTheMiddle(t *testing.T) {
	w := newBackWorld(t)
	w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 1, Here: 1}, {SpaceID: w.spaceID, Path: "blog", Files: 1, Left: 5}}
	if err := os.MkdirAll(w.folder("shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.session("ses_shop", "shop", 2, true)
	w.session("ses_only", "shop", 1, false).StateSync = contract.StateSyncMetadata
	only := w.back.Sessions[1]
	w.back.Sessions = w.back.Sessions[:1]
	_, c, _ := w.run(nil)
	w.until(c, func(b control.Back) bool { return in(contract.RestoreGoOn)(b) && len(b.Facts.Cannot) == 1 })
	ctx := context.Background()
	if err := c.TestPower(ctx, contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	w.change(func() {
		w.devices[0].Presence = contract.PresenceOnline
		w.back.Sessions = append(w.back.Sessions, only)
	})
	if err := c.TestPower(ctx, contract.PowerDidWake); err != nil {
		t.Fatal(err)
	}
	b := w.until(c, func(b control.Back) bool { return b.Restore.Sessions.All == 2 })
	if b.Restore.State != contract.RestoreGoOn || b.Restore.Last.SessionID != "ses_shop" || len(b.Facts.Cannot) != 0 || !b.Facts.Newer {
		t.Fatalf("while the newer one comes: %+v %+v", b.Restore, b.Facts)
	}
	w.change(func() { w.back.Sessions[1].Here, w.back.Sessions[1].Left = true, 0 })
	w.until(c, func(b control.Back) bool { return b.Restore.Last.SessionID == "ses_only" && b.Restore.Last.Here })
}

// No value of an environment file goes from computer to computer, so the view names those that are not here.
func TestTheEnvironmentFilesThatStay(t *testing.T) {
	w := newBackWorld(t)
	w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 1, Here: 1}, {SpaceID: w.spaceID, Path: "blog", Files: 1, Here: 1}}
	for _, p := range []string{"shop", "blog", "notes"} {
		if err := os.MkdirAll(w.folder(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.session("ses_shop", "shop", 2, true)
	file := func(by, root, name string, names ...string) contract.ValuesFile {
		ref := contract.ValuesFileRef{SpaceID: w.spaceID, Root: root, Name: name}
		return contract.ValuesFile{ValuesFileRef: ref, Names: names, By: by, At: 1, Copies: []contract.ValuesCopy{}}
	}
	w.envFiles = []contract.ValuesFile{
		file(oldLaptop, "shop", "apps/web/.env.local", "KEY"),
		file(oldLaptop, "gone", ".env", "KEY"), // its project is not there any more
		file(oldLaptop, "blog", ".env"),        // the file is gone from the computer that had it
		file("dev_01test", "blog", ".env.test", "KEY"),
	}
	_, c, _ := w.run(nil)
	cannot := func(want ...restore.Cannot) func(control.Back) bool {
		return func(b control.Back) bool {
			return b.Facts != nil && b.Facts.Listed && slices.Equal(b.Facts.Cannot, want)
		}
	}
	one := restore.Cannot{What: "The .env.local of shop", Why: "it stays on MacBook-Pro"}
	w.until(c, cannot(one))
	// The owner makes it here.
	if err := os.MkdirAll(w.folder("shop/apps/web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.folder("shop/apps/web/.env.local"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.until(c, cannot())
}

// values.md §10.6: how far the values are stands under the counts, and is asked for anew once everything else is back, also
// after a restart. An owner with one computer reads nothing of it.
func TestBackSaysHowFarTheValuesAre(t *testing.T) {
	w := newBackWorld(t)
	w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 1, Here: 1}}
	if err := os.MkdirAll(w.folder("shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.envFiles = []contract.ValuesFile{{ValuesFileRef: contract.ValuesFileRef{SpaceID: w.spaceID, Root: "shop", Name: ".env"}, Names: []string{"KEY"}, By: oldLaptop}}
	old := contract.ValuesComputer{DeviceID: oldLaptop}
	me := contract.ValuesComputer{DeviceID: "dev_01test", Yes: &contract.ComputerYes{ValuesYes: contract.ValuesYes{YesID: "yes_1"}}, Projects: 2, Here: 1,
		Waits: []contract.ComputerWait{{Why: contract.ValuesOff, By: oldLaptop, Projects: 1}}}
	w.computers = []contract.ValuesComputer{old, me}
	_, c, stop := w.run(nil)
	says := func(list []string, want string) bool { return strings.Join(list, "|") == want }
	const waits = "1 of 2 projects have their values.|1 waits for MacBook-Pro to be on"
	b := w.until(c, func(b control.Back) bool {
		return b.Facts != nil && says(b.Facts.Values, waits) && in(contract.RestoreEverything)(b)
	})
	if !b.Facts.ValuesOff || !b.Restore.Cannot || slices.ContainsFunc(b.Facts.Cannot, func(c restore.Cannot) bool { return strings.Contains(c.What, ".env") }) {
		t.Errorf("%+v", b.Facts)
	}
	w.change(func() { me.Here, me.Waits = 2, nil; w.computers = []contract.ValuesComputer{old, me} })
	w.until(c, func(b control.Back) bool {
		return b.Facts != nil && says(b.Facts.Values, "2 of 2 projects have their values") && !b.Facts.ValuesOff
	})
	stop()
	_, c, _ = w.run(nil)
	w.until(c, func(b control.Back) bool {
		return b.Facts == nil && says(b.Values, "2 of 2 projects have their values")
	})
	w.change(func() { w.computers = []contract.ValuesComputer{me} })
	w.until(c, func(b control.Back) bool { return b.Facts == nil && len(b.Values) == 0 })
}

func TestTheEnvironmentFilesThatStayAreCounted(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	var files []contract.ValuesFile
	for _, name := range []string{".env", ".env.local", "api/.env"} {
		files = append(files, contract.ValuesFile{ValuesFileRef: contract.ValuesFileRef{SpaceID: "spc_1", Root: "notes", Name: name}, Names: []string{"KEY"}, By: oldLaptop})
	}
	files = append(files, contract.ValuesFile{ValuesFileRef: contract.ValuesFileRef{SpaceID: "spc_2", Root: "notes", Name: ".env"}, Names: []string{"KEY"}, By: oldLaptop})
	files = append(files, contract.ValuesFile{ValuesFileRef: files[0].ValuesFileRef, Names: []string{"KEY"}, By: "dev_unknown"})
	got := envElsewhere(files, nil, map[string]string{"spc_1": root}, "dev_me", map[string]contract.Device{oldLaptop: {Name: "MacBook-Pro"}})
	if want := []restore.Cannot{{What: "3 .env files", Why: "they stay on MacBook-Pro"}, {What: "The .env of notes", Why: "it stays on another computer"}}; !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
}

// A line that is cut, or a router that takes its time: no screen waits for it, and what was true stays.
func TestARouterThatDoesNotAnswer(t *testing.T) {
	w := newBackWorld(t)
	w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 1, Here: 1}, {SpaceID: w.spaceID, Path: "blog", Files: 1, Left: 5}}
	if err := os.MkdirAll(w.folder("shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.session("ses_shop", "shop", 2, true)
	hangs := make(chan struct{})
	w.hangs = hangs
	d, c, _ := w.run(nil)
	answers := func() control.Back {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		b, err := c.Back(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for range 2 {
		if b := answers(); b.Restore == nil || b.Restore.State != contract.RestoreComing || b.Facts.Listed {
			t.Fatalf("before the first answer: %+v", b.Restore)
		}
	}
	// A list that takes longer than a look waits is taken by a later look.
	close(hangs)
	w.until(c, in(contract.RestoreGoOn))

	again := make(chan struct{})
	defer close(again)
	w.change(func() { w.hangs = again })
	d.back.looking.Lock()
	d.back.heard.at = d.back.heard.at.Add(-askEvery)
	d.back.looking.Unlock()
	w.change(func() { w.projects[1].Here, w.projects[1].Left = 1, 0 })
	w.until(c, in(contract.RestoreEverything)) // what is on this disk is counted all the same
}

func TestTheProjectSaysItsBranches(t *testing.T) {
	dir := t.TempDir()
	if b, c := lookGit(context.Background(), dir); b != -1 || c != -1 {
		t.Fatalf("no repository: %d %d", b, c)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "one")
	git("branch", "two")
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if b, c := lookGit(context.Background(), dir); b != 2 || c != 3 {
		t.Fatalf("%d branches, %d changes", b, c)
	}
}

func TestSpeed(t *testing.T) {
	at := time.Unix(1000, 0)
	var s speed
	left, got := int64(10_000), int64(0)
	for range 8 {
		got = s.of(at, left)
		at, left = at.Add(5*time.Second), left-500
	}
	if got != 100 {
		t.Fatalf("steady: %d", got)
	}
	if got = s.of(at, left+90_000); got == 0 || got > 100 {
		t.Fatalf("new work came: %d", got)
	}
	if got = s.of(at.Add(time.Hour), 10); got != 0 {
		t.Fatalf("after a sleep: %d", got)
	}
	at = at.Add(time.Hour)
	for range 8 {
		at = at.Add(5 * time.Second)
		got = s.of(at, 10)
	}
	if got != 0 {
		t.Fatalf("a line that stands still: %d", got)
	}
}

// fakeNpm is an npm that installs what it is told, unless a test says otherwise.
type fakeNpm struct {
	mu    sync.Mutex
	tools []localtools.Tool
	runs  []string
	check func(localtools.Step) localtools.Step
	run   func(context.Context, localtools.Step) localtools.Result
}

func (n *fakeNpm) find(context.Context, []string) (npmTools, *localtools.Npm, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n, &localtools.Npm{Folder: "/npm", List: localtools.List{Tools: slices.Clone(n.tools)}}, nil
}

func (n *fakeNpm) Check(_ context.Context, s localtools.Step) localtools.Step {
	if n.check != nil {
		return n.check(s)
	}
	return s
}

func (n *fakeNpm) Run(ctx context.Context, s localtools.Step, _ io.Writer) localtools.Result {
	n.mu.Lock()
	n.runs = append(n.runs, s.Name)
	n.mu.Unlock()
	if n.run != nil {
		return n.run(ctx, s)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.tools = append(n.tools, s.Tool)
	s.Kind = localtools.Done
	return localtools.Result{Step: s}
}

func (n *fakeNpm) ran() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.runs)
}

// toolList is what another computer said that it has.
func (w *backWorld) toolList(id string, names ...string) {
	w.t.Helper()
	m := contract.ToolingManifest{}
	for _, n := range names {
		m.NpmGlobals = append(m.NpmGlobals, contract.NpmPackage{Name: n, Version: "1.0.0", Source: contract.ToolPublic})
	}
	data, _ := json.Marshal(m)
	file := filepath.Join(w.paths.Root, filepath.FromSlash(contract.ToolListsDir), id+".json")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func skipNoTools(t *testing.T) {
	if contract.HostOS() == contract.OSWindows {
		t.Skip("localtools installs nothing on Windows yet")
	}
}

// agents.md §5.1: the tools come after the last session, one that the owner removed stays away, and what does not come is
// one line.
func TestTheToolsComeAfterTheLastSession(t *testing.T) {
	skipNoTools(t)
	w := newBackWorld(t)
	w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 1, Here: 1}}
	if err := os.MkdirAll(w.folder("shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.session("ses_shop", "shop", 2, false)
	w.toolList(oldLaptop, "here", "one", "two", "sudo-like")
	w.toolList("dev_01test", "mine-from-before")
	npm := &fakeNpm{tools: []localtools.Tool{{Name: "here", Version: "3.0.0"}, {Name: "own", Version: "1.0.0"}}}
	npm.check = func(s localtools.Step) localtools.Step {
		if s.Name == "sudo-like" {
			s.Kind, s.Why, s.At = localtools.Held, "it adds a command named sudo", time.Now().Add(time.Hour)
		}
		return s
	}
	use := func(d *Daemon) { d.tools.find = npm.find }
	_, c, stop := w.run(use)
	b := w.until(c, func(b control.Back) bool { return in(contract.RestoreComing)(b) && b.Restore.Tools != nil })
	time.Sleep(lookFresh)
	if got := npm.ran(); len(got) != 0 || b.Restore.Tools.All != 4 {
		t.Fatalf("before the last session: ran %v, tools %+v", got, b.Restore.Tools)
	}
	w.change(func() { w.back.Sessions[0].Here, w.back.Sessions[0].Left = true, 0 })
	b = w.until(c, func(b control.Back) bool { return in(contract.RestoreEverything)(b) })
	if got := npm.ran(); !slices.Equal(got, []string{"one", "two"}) || *b.Restore.Tools != (contract.RestoreCount{Here: 3, All: 3}) {
		t.Fatalf("ran %v, tools %+v", got, b.Restore.Tools)
	}
	if want := "npm tools that are not here: sudo-like (it adds a command named sudo)."; b.Tools != want {
		t.Fatalf("line %q", b.Tools)
	}
	stop()

	// He removes one by hand.
	npm.mu.Lock()
	npm.tools = slices.DeleteFunc(npm.tools, func(x localtools.Tool) bool { return x.Name == "one" })
	npm.mu.Unlock()
	d, c, _ := w.run(use)
	waitFor(t, func() bool {
		b, err := c.Back(context.Background())
		return err == nil && b.Tools == "npm tools that are not here: sudo-like (it adds a command named sudo)."
	})
	d.tools.wake()
	time.Sleep(200 * time.Millisecond)
	if got := npm.ran(); len(got) != 2 {
		t.Fatalf("it came back: %v", got)
	}
}

// A tool that waits comes later and is counted. One that has no room, or that failed for a day, is told.
func TestWhatIsSaidOfToolsThatDoNotCome(t *testing.T) {
	skipNoTools(t)
	for name, c := range map[string]struct {
		step   localtools.Step
		failed int
		noNpm  string
		want   string
	}{
		"too new":           {step: localtools.Step{Kind: localtools.Wait, Why: "it is too new"}},
		"failed once":       {step: localtools.Step{Kind: localtools.Wait, Why: "npm could not install it"}, failed: 1},
		"failed for a day":  {step: localtools.Step{Kind: localtools.Wait, Why: "npm could not install it"}, failed: 2, want: "it (npm could not install it)."},
		"no room":           {step: localtools.Step{Kind: localtools.Wait, Why: localtools.NoRoom}, want: "it (the disk is nearly full)."},
		"no npm":            {noNpm: "npm is not on this computer", want: "it: npm is not on this computer."},
		"held":              {step: localtools.Step{Kind: localtools.Held, Why: "it adds a command named git"}, want: "it (it adds a command named git)."},
		"nobody looked yet": {},
	} {
		t.Run(name, func(t *testing.T) {
			w := newBackWorld(t)
			w.toolList(oldLaptop, "it")
			d, _, stop := w.run(nil)
			stop()
			d.tools.mu.Lock()
			d.tools.noNpm = c.noNpm
			if c.step.Kind != "" {
				d.tools.npm = &localtools.Npm{}
				d.tools.mem = localtools.Memory{Tries: map[string]localtools.Tries{
					"it": {Version: "1.0.0", Kind: c.step.Kind, Why: c.step.Why, Failed: c.failed, Next: time.Now().Add(time.Hour)}}}
			}
			d.tools.mu.Unlock()
			want := c.want
			if want != "" {
				want = "npm tools that are not here: " + want
			}
			count, missing := d.tools.count()
			if got := d.tools.line(); got != want || (missing != nil) != (want != "") || count.Here != 0 || count.All != map[bool]int{true: 1}[want == ""] {
				t.Fatalf("line %q, count %+v, missing %+v", got, count, missing)
			}
		})
	}
}

func TestToolsAreOffByOneLine(t *testing.T) {
	skipNoTools(t)
	w := newBackWorld(t)
	if err := os.WriteFile(filepath.Join(w.paths.StateDir, "sync.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.toolList(oldLaptop, "one")
	raw := map[string]any{}
	data, _ := os.ReadFile(w.paths.ConfigFile)
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	write := func() {
		data, _ := json.Marshal(raw)
		if err := os.WriteFile(w.paths.ConfigFile, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw["npmTools"] = false
	write()
	npm := &fakeNpm{}
	d, _, _ := w.run(func(d *Daemon) { d.tools.find = npm.find })
	d.tools.wake()
	time.Sleep(300 * time.Millisecond)
	if got := npm.ran(); len(got) != 0 {
		t.Fatalf("ran %v", got)
	}
	delete(raw, "npmTools")
	write()
	waitFor(t, func() bool { d.tools.wake(); return len(npm.ran()) == 1 })
}

// A slow npm holds up neither the socket nor a stop, which ends it.
func TestASlowNpmHoldsNothingUp(t *testing.T) {
	skipNoTools(t)
	w := newBackWorld(t)
	if err := os.WriteFile(filepath.Join(w.paths.StateDir, "sync.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.toolList(oldLaptop, "one", "two")
	npm := &fakeNpm{run: func(ctx context.Context, s localtools.Step) localtools.Result {
		<-ctx.Done()
		return localtools.Result{Step: s}
	}}
	_, c, stop := w.run(func(d *Daemon) { d.tools.find = npm.find })
	waitFor(t, func() bool { return len(npm.ran()) == 1 })
	ctx := context.Background()
	start := time.Now()
	if err := c.TestPower(ctx, contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	if err := c.TestPower(ctx, contract.PowerDidWake); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Flush(ctx, nil); err != nil {
		t.Fatal(err)
	}
	stop()
	if took := time.Since(start); took > 20*time.Second {
		t.Fatalf("it took %v", took)
	}
	if got := npm.ran(); len(got) != 1 {
		t.Fatalf("ran %v", got)
	}
	data, _ := os.ReadFile(filepath.Join(w.paths.StateDir, "tools.json"))
	if strings.Contains(string(data), "one") {
		t.Fatalf("a stop counts as a failure: %s", data)
	}
}

// A name that the disk cannot hold, such as aux.c on a PC, keeps nobody waiting: the rest is everything that can come, and it is named.
func TestAComputerIsBackWithoutWhatItsDiskCannotHold(t *testing.T) {
	for n, want := range map[int][]string{1: {"shop/0.c"}, 2: {"shop/0.c", "shop/1.c"}, 3: {"3 files"}} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			w := newBackWorld(t)
			w.opts.Sleeping, w.refuses = contract.SleepingIn(nil), true
			if err := os.MkdirAll(w.folder("shop"), 0o755); err != nil {
				t.Fatal(err)
			}
			var refused []string
			for i := range n {
				refused = append(refused, fmt.Sprintf("shop/%d.c", i))
			}
			w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 10, Here: 4, Left: 600}, {SpaceID: w.spaceID, Refused: refused}}
			_, c, _ := w.run(nil)
			b := w.until(c, func(b control.Back) bool { return in(contract.RestoreComing)(b) && b.Restore.Projects != nil })
			var got []string
			for _, x := range b.Facts.Cannot {
				got = append(got, x.What)
			}
			if !slices.Equal(got, want) || !b.Restore.Cannot || b.Restore.Projects.All != 1 {
				t.Errorf("cannot %q, want %q: %+v", got, want, b.Restore)
			}
			w.change(func() { w.projects[0].Here, w.projects[0].Left = 10, 0 })
			w.until(c, in(contract.RestoreEverything))
		})
	}
}

// Without the agent's settings and conversations (contracts/launch.md) the hub refuses the list of sessions. A computer that
// joined does not ask for it, and is ready once its files are there.
func TestAComputerIsBackWithoutConversations(t *testing.T) {
	w := newBackWorld(t)
	w.opts.Sleeping, w.refuses = contract.SleepingIn(nil), true
	w.opts.Components.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) {
		t.Error("the sync of the agent's files was made")
		return fakes.NewAgentState(), nil
	}
	if err := os.MkdirAll(w.folder("shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.projects = []contract.ProjectRestore{{SpaceID: w.spaceID, Path: "shop", Files: 10, Here: 4, Left: 600}}
	_, c, _ := w.run(nil)
	w.until(c, in(contract.RestoreComing))
	w.change(func() { w.projects[0].Here, w.projects[0].Left = 10, 0 })
	b := w.until(c, in(contract.RestoreEverything))
	if b.Restore.Ready != nil || len(b.Notes) > 0 {
		t.Errorf("%+v", b)
	}
}
