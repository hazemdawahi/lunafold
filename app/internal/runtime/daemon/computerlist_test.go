package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/installed"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// listWorld is an old computer with one space, whose Homebrew and Node are stand-ins.
type listWorld struct {
	*fakes.Syncer
	contract.AgentAdapter
	t        *testing.T
	d        *Daemon
	clock    *fakes.Clock
	home     string
	space    contract.LocalSpace
	projects []contract.ProjectRestore
	unread   bool // the index is not read yet
	files    []contract.ProjectFile
	asked    []string // of ProjectFiles

	list contract.ToolingManifest // what the adapter got last
	told int
}

func (w *listWorld) SetComputer(m contract.ToolingManifest) { w.list, w.told = m, w.told+1 }

func (w *listWorld) RestoreProjects() ([]contract.ProjectRestore, bool) { return w.projects, !w.unread }

func (w *listWorld) ProjectFiles(_ context.Context, _, folder string, _ int64) ([]contract.ProjectFile, bool) {
	w.asked = append(w.asked, folder)
	return w.files, !w.unread
}

func (w *listWorld) CopyFiles(context.Context, string, string, string, []contract.ProjectFile) error {
	w.t.Error("the list copies files")
	return nil
}

// server says that a server wrote a file of the space, in that commit.
func (w *listWorld) server(name string, version int64) {
	w.files = append(w.files, contract.ProjectFile{Path: name, Name: name, Kind: contract.EntryFile, Version: version, Strange: true})
}

func newListWorld(t *testing.T) *listWorld {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins are shell scripts")
	}
	places := homebrew.Places
	homebrew.Places = nil
	t.Cleanup(func() { homebrew.Places = places })
	for _, name := range []string{"NVM_DIR", "FNM_DIR"} {
		t.Setenv(name, "")
	}
	w := &listWorld{t: t, Syncer: fakes.NewSyncer(), AgentAdapter: fakes.NewAdapter(), home: t.TempDir(), clock: fakes.NewClock(time.Now().Add(time.Hour))}
	t.Setenv("HOME", w.home)
	w.space = contract.LocalSpace{SpaceID: contract.NewID(contract.IDPrefixSpace, time.Now()), Path: filepath.Join(w.home, "work"), Name: "work"}
	w.write("bin/node", "#!/bin/sh\necho v22.22.1\n")
	paths := config.PathsIn(filepath.Join(w.home, ".lunafold"))
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	w.d = &Daemon{opts: Options{Paths: paths, Home: w.home, Env: []string{"PATH=" + filepath.Join(w.home, "bin")}}, log: slog.New(slog.DiscardHandler),
		cfg: contract.LaptopConfig{Spaces: []contract.LocalSpace{w.space}}, Node: &node.Node{Syncer: w, Adapter: w}}
	w.d.tools = newTools(w.d, w.clock)
	w.d.ready = newReady(w.d, w.clock)
	w.SetApplied(w.space.SpaceID, 500)
	w.start()
	return w
}

// start is the daemon's start: what is known is read from the disk.
func (w *listWorld) start() { w.d.list = newComputerList(w.d, w.clock) }

func (w *listWorld) write(name, text string) string {
	w.t.Helper()
	at := filepath.Join(w.home, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(text), 0o755); err != nil {
		w.t.Fatal(err)
	}
	return at
}

// install makes the packages of a folder of the space, as npm leaves them.
func (w *listWorld) install(folder, version string) {
	one := fmt.Sprintf(`"node_modules/a":{"version":%q}`, version)
	w.write("work/"+folder+"/package.json", `{"name":"x","dependencies":{"a":"*"}}`)
	w.write("work/"+folder+"/package-lock.json", `{"packages":{"":{},`+one+`}}`)
	w.write("work/"+folder+"/node_modules/.package-lock.json", `{"packages":{`+one+`}}`)
}

func (w *listWorld) project(folder string, used int64) {
	w.projects = append(w.projects, contract.ProjectRestore{SpaceID: w.space.SpaceID, Path: folder, Files: 2, Here: 2, Used: used})
}

func (w *listWorld) pass() time.Duration { return w.d.list.pass(context.Background()) }

// locks are the entries of the list, by their lock files.
func (w *listWorld) locks() map[string]contract.InstalledLock {
	all := map[string]contract.InstalledLock{}
	for _, l := range w.list.Installed {
		all[l.Lock] = l
	}
	return all
}

func TestTheListOfAnOldComputer(t *testing.T) {
	w := newListWorld(t)
	brew := filepath.Join(w.home, "brew")
	homebrew.Places = []string{brew}
	w.write("brew/bin/brew", "#!/bin/sh\ntouch "+w.home+"/started\n")
	w.write("brew/Cellar/jq/1.8.1/INSTALL_RECEIPT.json", `{"installed_on_request":true,"source":{"tap":"homebrew/core"}}`)
	w.write(".nvm/versions/node/v22.22.1/bin/node", "x")
	w.install("shop/web", "1.0.0")
	w.project("shop", 5)
	w.project("", 9) // the files outside every project
	w.unread = true
	if next := w.pass(); next != contract.ComputerLookMs*time.Millisecond {
		t.Fatalf("the index is not read, and the next look is in %v", next)
	}
	if len(w.list.Homebrew.Formulae) != 1 || len(w.list.Runtimes) != 1 || len(w.list.Installed) != 0 {
		t.Errorf("without an index the list has %+v", w.list)
	}
	w.unread = false
	if next := w.pass(); next != contract.ComputerListMs*time.Millisecond {
		t.Fatalf("the list is done, and the next look is in %v", next)
	}
	l := w.locks()["shop/web/package-lock.json"]
	if !l.Valid() || l.SpaceID != w.space.SpaceID || l.Seq != 500 || l.Runtime != "22.22.1" || l.Manager != contract.LockNpm || len(w.list.Installed) != 1 {
		t.Errorf("installed: %+v", w.list.Installed)
	}
	if got := strings.Join(w.asked, ","); got != "shop" {
		t.Errorf("asked for the files of %q", got)
	}
	if _, err := os.Stat(filepath.Join(w.home, "started")); err == nil {
		t.Error("brew was started")
	}

	// The next start knows it all without a new look, and tells nothing twice.
	told, before := w.told, w.list
	w.pass()
	if w.told != told {
		t.Error("nothing changed, and the list was told again")
	}
	w.start()
	w.d.list.tell()
	if !reflect.DeepEqual(w.list, before) {
		t.Errorf("after a start the list is %+v, want %+v", w.list, before)
	}
	if w.pass(); len(w.asked) != 1 {
		t.Error("after a start the same packages were looked at again")
	}
}

func TestAnInstallCountsOnceItIsQuiet(t *testing.T) {
	w := newListWorld(t)
	w.install("shop", "1.0.0")
	w.project("shop", 5)
	w.clock = fakes.NewClock(time.Now())
	w.start()
	next := w.pass()
	if len(w.list.Installed) != 0 || next <= 0 || next > contract.ComputerInstallQuietMs*time.Millisecond {
		t.Fatalf("an install of this moment is listed: %+v, or looked at again in %v", w.list.Installed, next)
	}
	w.clock.Advance(next)
	if w.pass(); len(w.list.Installed) != 1 {
		t.Fatal("an install that ended is not listed")
	}
}

func TestAnEntryStaysUntilTheNextProof(t *testing.T) {
	w := newListWorld(t)
	w.install("shop", "1.0.0")
	w.project("shop", 5)
	w.pass()
	first := w.locks()["shop/package-lock.json"]
	w.write("work/shop/package-lock.json", `{"packages":{"":{},"node_modules/a":{"version":"2.0.0"}}}`) // another branch
	if w.pass(); w.locks()["shop/package-lock.json"] != first || first.SHA256 == "" {
		t.Errorf("another lock file without an install: %+v, want %+v", w.list.Installed, first)
	}
	w.install("shop", "2.0.0")
	if w.pass(); w.locks()["shop/package-lock.json"].SHA256 == first.SHA256 {
		t.Error("the new install is not listed")
	}
	if err := os.RemoveAll(filepath.Join(w.space.Path, "shop", "node_modules")); err != nil {
		t.Fatal(err)
	}
	if w.pass(); len(w.list.Installed) != 1 {
		t.Error("the entry went with the packages")
	}
	if err := os.Rename(w.space.Path, w.space.Path+"-away"); err != nil { // a disk that is not there now
		t.Fatal(err)
	}
	if w.pass(); len(w.list.Installed) != 1 {
		t.Error("the entry went with the disk")
	}
	if err := os.Rename(w.space.Path+"-away", w.space.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.space.Path, "shop", "package-lock.json")); err != nil {
		t.Fatal(err)
	}
	if w.pass(); len(w.list.Installed) != 0 {
		t.Errorf("the lock file is gone, and listed: %+v", w.list.Installed)
	}
}

// again looks at the packages once more, as if they had changed.
func (w *listWorld) again() contract.InstalledLock {
	for key, u := range w.d.list.mem.Units {
		u.Seen = ""
		w.d.list.mem.Units[key] = u
	}
	w.pass()
	return w.locks()["shop/package-lock.json"]
}

// seq names a commit after which no file of a server was here at the install.
func TestTheCommitOfAnInstall(t *testing.T) {
	w := newListWorld(t)
	early, late := w.write("work/shop/early.js", "x"), "work/shop/late.js"
	w.project("shop", 5)
	time.Sleep(20 * time.Millisecond) // a later time on this disk
	w.install("shop", "1.0.0")
	w.server("shop/early.js", 300)
	if w.pass(); w.locks()["shop/package-lock.json"].Seq != 500 {
		t.Fatalf("%s was here before the install: %+v", early, w.list.Installed)
	}
	time.Sleep(20 * time.Millisecond)
	w.write(late, "x")
	w.server("shop/late.js", 450)
	w.server("shop/gone.js", 480)
	if e := w.again(); e.Seq != 449 {
		t.Errorf("a file of a server came after the install: %+v, want the commit 449", e)
	}
}

// What came after the install, or beside it, says nothing of what the owner installed: the entry stays as it was.
func TestWhatProvesNoInstall(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *listWorld)
		seq    int64 // of the entry then; 0: there is none
	}{
		"nothing": {func(*listWorld) {}, 500},
		"a server wrote the lock file after the install": {func(w *listWorld) {
			time.Sleep(20 * time.Millisecond)
			w.write("work/shop/package-lock.json", `{"packages":{"":{}, "node_modules/a":{"version":"1.0.0"}}}`)
			w.server("shop/package-lock.json", 450)
		}, 0},
		"packages that came with the files": {func(w *listWorld) {
			w.files = []contract.ProjectFile{{Path: "shop/node_modules/a/x.js", Name: "shop/node_modules/a/x.js", Kind: contract.EntryFile, Version: 3}}
		}, 0},
		"Lunafold's own install":                            {func(w *listWorld) { w.own("shop", new(int64(77))) }, 77},
		"Lunafold's own install without the project's part": {func(w *listWorld) { w.own("shop", nil) }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := newListWorld(t)
			w.install("shop", "1.0.0")
			w.project("shop", 5)
			c.change(w)
			if e := w.again(); e.Seq != c.seq || (c.seq == 0) != (e.SHA256 == "") {
				t.Errorf("without an entry before: %+v, want the commit %d", e, c.seq)
			}
		})
	}
}

// own says that the packages of a folder are as Lunafold's own install left them.
func (w *listWorld) own(folder string, seq *int64) {
	w.t.Helper()
	root, err := os.OpenRoot(filepath.Join(w.space.Path, folder))
	if err != nil {
		w.t.Fatal(err)
	}
	defer root.Close()
	n, err := needs.Look(context.Background(), root, nil)
	if err != nil || len(n.Units) != 1 {
		w.t.Fatalf("%v, needs %+v", err, n)
	}
	w.d.ready.mem.Projects[projectKey(w.space.SpaceID, folder)] = projectMemory{Units: map[string]unitDone{
		unitKey(n.Units[0]): {Ended: installed.Ended(root, n.Units[0]), Seq: seq, Alone: seq == nil}}}
}

func TestTheListHasTheNewestInstallsOfManyProjects(t *testing.T) {
	w := newListWorld(t)
	old := time.Now().Add(-24 * time.Hour)
	for i := range contract.ComputerRecordsMax + 5 {
		folder := fmt.Sprintf("p%03d", i)
		w.install(folder, "1.0.0")
		at := old.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(filepath.Join(w.space.Path, folder, "node_modules", ".package-lock.json"), at, at); err != nil {
			t.Fatal(err)
		}
		w.project(folder, int64(i))
	}
	w.pass()
	got := w.locks()
	if _, oldest := got["p004/package-lock.json"]; len(got) != contract.ComputerRecordsMax || oldest || got["p005/package-lock.json"].SHA256 == "" {
		t.Errorf("%d entries, the oldest among them: %v", len(got), oldest)
	}
}

func TestAProjectBehindALinkIsNotLookedAt(t *testing.T) {
	w := newListWorld(t)
	w.install("../elsewhere/shop", "1.0.0")
	if err := os.MkdirAll(w.space.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(w.home, "elsewhere", "shop"), filepath.Join(w.space.Path, "shop")); err != nil {
		t.Fatal(err)
	}
	w.project("shop", 5)
	if w.pass(); len(w.list.Installed) != 0 {
		t.Errorf("listed: %+v", w.list.Installed)
	}
}

func isThere(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

// While the switch is off, nothing of it is on the disk.
func TestNoListWhileTheSwitchIsOff(t *testing.T) {
	for _, off := range []bool{false, true} {
		e := newEnv(t)
		e.opts.Ready = &ReadyOptions{Off: off}
		c, done := e.start(t)
		list := filepath.Join(e.paths.StateDir, "installed.json")
		if off {
			time.Sleep(500 * time.Millisecond)
		} else {
			waitFor(t, func() bool { return isThere(list) })
		}
		if err := c.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		<-done
		if isThere(list) == off {
			t.Errorf("off %v: state/installed.json is there: %v", off, !off)
		}
	}
}
