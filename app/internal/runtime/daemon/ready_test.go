//go:build unix

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/installed"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// readyWorld is a computer that joined, whose npm, Node and Homebrew are stand-ins. The old laptop wrote its files, but for
// those that a test says a server wrote.
type readyWorld struct {
	*backWorld
	m     *machinetest.World
	free  atomic.Int64
	wrote map[string]written // the files of a server; guarded by backWorld.mu, as the next
	old   bool               // the index is not read yet
	list  contract.ToolingManifest
}

// written is a version of a server's: its commit, and its bytes.
type written struct {
	seq   int64
	bytes string
}

// atProof is the commit of proof's entries, atStart the one of the space when a test begins.
const atProof, atStart = 50, 100

type readySyncer struct {
	countingSyncer
	w *readyWorld
}

func (s readySyncer) ProjectFiles(_ context.Context, _, folder string, _ int64) (all []contract.ProjectFile, known bool) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	root := s.w.folder("")
	_ = filepath.WalkDir(filepath.Join(root, folder), func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name, _ := filepath.Rel(root, at)
		if d.IsDir() || strings.Contains(name, "/.git/") || contract.IsNeverSyncedIn(name, true) {
			return nil
		}
		f := contract.ProjectFile{Path: name, Name: name, Kind: contract.EntryFile, Version: 1}
		if d.Type()&fs.ModeSymlink != 0 {
			f.Kind = contract.EntrySymlink
			f.Target, _ = os.Readlink(at)
		} else {
			data, _ := os.ReadFile(at)
			f.Size, f.ContentID = int64(len(data)), contract.SHA256Hex(data)
		}
		if v, ok := s.w.wrote[name]; ok && v.bytes == f.ContentID+f.Target {
			f.Version, f.Strange = v.seq, true
		} else if slices.Contains(strings.Split(name, "/"), "node_modules") || slices.Contains(strings.Split(name, "/"), ".venv") {
			return nil
		}
		all = append(all, f)
		return nil
	})
	return all, !s.w.old
}

func (s readySyncer) CopyFiles(_ context.Context, _, folder, into string, files []contract.ProjectFile) error {
	for _, f := range files {
		data, err := os.ReadFile(s.w.folder(f.Name))
		if err != nil {
			return err
		}
		if contract.SHA256Hex(data) != f.ContentID {
			return errors.New("the file changed")
		}
		to := filepath.Join(into, below(folder, f.Name))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(to, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func newReadyWorld(t *testing.T) *readyWorld {
	places := homebrew.Places
	homebrew.Places = nil
	t.Cleanup(func() { homebrew.Places = places })
	w := &readyWorld{backWorld: newBackWorld(t), m: machinetest.New(t, t.TempDir()), wrote: map[string]written{}}
	w.m.Data = w.paths.Root
	w.m.Managers()
	w.free.Store(90e9)
	w.syncer.SetApplied(w.spaceID, atStart)
	t.Setenv("HOME", w.opts.Home)
	w.opts.Env = []string{"PATH=" + w.m.Bin + ":" + w.folder("bin") + ":tools:/usr/bin:/bin", "LUNAFOLD_X=secret", "ANTHROPIC_API_KEY=secret", "LANG=C"}
	w.opts.Ready = &ReadyOptions{Machine: func(m *projectenv.Machine) {
		m.HTTP = &http.Client{Transport: w.m.Web}
		m.Free = func(string) (int64, int64, error) { return w.free.Load(), 100e9, nil }
	}}
	w.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) {
		return readySyncer{countingSyncer{w.syncer, w.backWorld}, w}, nil
	}
	w.back = agentstate.Back{Listed: true}
	return w
}

func (w *readyWorld) file(name, text string) {
	w.t.Helper()
	w.m.File(w.folder(name), 0o644, text)
}

func (w *readyWorld) has(name string) bool { return isThere(w.folder(name)) }

// server says that a server wrote these files as they are now, each in a commit of its own.
func (w *readyWorld) server(names ...string) {
	for _, name := range names {
		v := written{seq: w.syncer.AppliedSeq(w.spaceID) + 1}
		if to, err := os.Readlink(w.folder(name)); err == nil {
			v.bytes = to
		} else if data, err := os.ReadFile(w.folder(name)); err == nil {
			v.bytes = contract.SHA256Hex(data)
		} else {
			w.t.Fatal(err)
		}
		w.change(func() { w.wrote[name] = v })
		w.syncer.SetApplied(w.spaceID, v.seq)
	}
}

// project is a folder whose files are here, used so many hours ago.
func (w *readyWorld) project(name string, hours int, files map[string]string) {
	for file, text := range files {
		w.file(name+"/"+file, text)
	}
	w.projects = append(w.projects, contract.ProjectRestore{SpaceID: w.spaceID, Path: name, Files: 2, Here: 2,
		Used: time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()})
}

func look(t *testing.T, dir string) (*os.Root, []needs.Unit) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	n, err := needs.Look(context.Background(), root, nil)
	if err != nil || len(n.Units) == 0 {
		t.Fatalf("%v, needs %+v", err, n)
	}
	return root, n.Units
}

// proof says that the old laptop installed the project as it is now, when no file of a server was there.
func (w *readyWorld) proof(name string) *contract.InstalledLock {
	w.t.Helper()
	root, units := look(w.t, w.folder(name))
	sha, reads, err := installed.Digest(root, units[0])
	if err != nil {
		w.t.Fatal(err)
	}
	w.list.Installed = append(w.list.Installed, contract.InstalledLock{SpaceID: w.spaceID, Lock: name + "/" + units[0].Lock, SHA256: sha, Reads: reads,
		Manager: contract.LockManager(units[0].Manager), Runtime: "22.22.1", System: installed.System(), Bytes: 1e6, Seq: atProof, At: time.Now().UnixMilli()})
	w.tell()
	return &w.list.Installed[len(w.list.Installed)-1]
}

func (w *readyWorld) tell() {
	data, _ := json.Marshal(w.list)
	w.m.File(filepath.Join(w.paths.Root, filepath.FromSlash(contract.ToolListsDir), oldLaptop+".json"), 0o600, string(data))
}

// hook is what every install does in the middle.
func (w *readyWorld) hook(script string) { w.m.File(filepath.Join(w.m.Dir, "hook"), 0o644, script) }

// soon waits for something of an install. When the first look came before the connection, the next one is 10 s later.
func (w *readyWorld) soon(ok func() bool) {
	w.t.Helper()
	for end := time.Now().Add(installWait); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("not reached: %s", w.memory())
		}
	}
}

// begun reports whether a hook wrote that its install began.
func (w *readyWorld) begun() bool { return w.m.Has("begun") }

func (w *readyWorld) memory() string {
	data, _ := os.ReadFile(filepath.Join(w.paths.StateDir, "ready.json"))
	return string(data)
}

// boxes are the copies that installs work in.
func (w *readyWorld) boxes() []string {
	all, _ := filepath.Glob(filepath.Join(w.paths.Root, "ready", "*"))
	return all
}

// installs are the npm ci of the stand-ins since the last question, by their projects.
func (w *readyWorld) installs() (all []string) {
	for _, l := range w.m.Calls() {
		if words := strings.Fields(l); strings.Contains(l, "npm") && slices.Contains(words, "ci") {
			all = append(all, filepath.Base(words[slices.Index(words, "--prefix")+1]))
		}
	}
	return all
}

// one is what waits for the owner's look; there is one thing alone.
func (w *readyWorld) one(c *control.Client) control.LookItem {
	w.t.Helper()
	items, err := c.BackLook(context.Background())
	if err != nil || len(items) != 1 {
		w.t.Fatalf("%v, items %+v", err, items)
	}
	return items[0]
}

func (w *readyWorld) enter(c *control.Client) {
	w.t.Helper()
	if err := c.BackLookYes(context.Background(), w.one(c).ID); err != nil {
		w.t.Fatal(err)
	}
}

func readyAre(here, all int64) func(control.Back) bool {
	return func(b control.Back) bool {
		return b.Restore != nil && b.Restore.Ready != nil && b.Restore.Ready.Here == here && b.Restore.Ready.All == all
	}
}

// noted is a line that has the words, and that nothing comes by itself any more.
func noted(words string) func(control.Back) bool {
	return func(b control.Back) bool {
		return b.Facts != nil && !b.Facts.Coming && slices.ContainsFunc(b.Notes, func(n restore.Note) bool { return strings.Contains(n.Text, words) })
	}
}

func quiet(b control.Back) bool { return b.Facts != nil && !b.Facts.Coming && len(b.Notes) == 0 }

const (
	lockOf      = `{"packages":{"":{},"node_modules/odd":{"version":"1.0.0","resolved":"https://registry.npmjs.org/odd/-/odd-1.0.0.tgz","integrity":"sha512-b2Rk"}}}`
	postinstall = `,"scripts":{"postinstall":"node make.js"}`
)

// shop is a project of npm. Its own script leaves a file "built" in it.
func shop(more string) map[string]string {
	return map[string]string{"package.json": `{"name":"shop","dependencies":{"odd":"1"}` + more + `}`, "package-lock.json": lockOf, "make.js": "// x"}
}

// environment.md §11.5: the project used last first, as the owner used it on his other computer, with nothing of his keys.
func TestAComputerThatJoinedGetsProjectsReady(t *testing.T) {
	w := newReadyWorld(t)
	w.project("blog", 9, shop(""))
	w.project("shop", 30, shop(postinstall))
	w.project("old", 24*(contract.ComputerProjectDays+1), shop(""))
	w.project("words", 1, map[string]string{"notes.txt": "x"})
	w.project("empty", 40, map[string]string{"package.json": `{"name":"empty"}`, "package-lock.json": `{"packages":{"":{}}}`}) // it names no package
	w.session("ses_shop", "shop", 2, true)
	for _, name := range []string{"blog", "shop", "old"} {
		w.proof(name)
	}
	w.server("words/notes.txt")
	w.hook(`env > "$W/env"; sudo true > "$W/sudo" 2>&1 && echo yes >> "$W/sudo"; pwd -P > "$W/at"`)
	d, c, _ := w.run(nil)
	b := w.until(c, readyAre(3, 3))
	b = w.until(c, in(contract.RestoreEverything))
	if len(b.Notes) != 0 || b.Restore.Cannot || len(b.Now) != 0 {
		t.Fatalf("notes %+v", b.Notes)
	}
	if !w.has("shop/node_modules/odd") || !w.has("blog/node_modules/odd") || w.has("old/node_modules") || w.has("empty/node_modules") || !w.has("shop/built") || w.has("blog/built") {
		t.Error("other packages came")
	}
	if order := w.installs(); !slices.Equal(order, []string{"shop", "blog"}) {
		t.Errorf("order %q", order)
	}
	if at := w.m.Read("at"); strings.HasPrefix(at, w.folder("")) || len(w.boxes()) > 0 {
		t.Errorf("an install worked in %s, and %q are left", at, w.boxes())
	}
	env := w.m.Read("env")
	i := strings.Index(env, "PATH=")
	path, _, _ := strings.Cut(env[max(i, 0):], "\n")
	if strings.Contains(env, "secret") || strings.Contains(path, w.folder("bin")) || strings.Contains(path, ":tools:") || !strings.Contains(env, "LANG=C") {
		t.Errorf("environment\n%s", env)
	}
	if got := w.m.Read("sudo"); got != "sudo: Lunafold never asks for a password" {
		t.Errorf("sudo said %q", got)
	}

	// Node 22 is the other computer's, and this one has 24 on its PATH.
	if b.Terminal == nil || b.Terminal.Project != "shop" || b.Terminal.Tool != "Node 22" || b.Terminal.Dir != w.folder("shop") {
		t.Fatalf("terminal %+v", b.Terminal)
	}
	if len(b.Terminals) != 2 || b.Terminals[0] != *b.Terminal || b.Terminals[1].Project != "blog" {
		t.Errorf("terminals %+v", b.Terminals)
	}
	bin, _, _ := strings.Cut(strings.TrimPrefix(b.Terminal.Line, "export PATH='"), "'")
	if !isThere(filepath.Join(bin, "node")) || !strings.HasPrefix(bin, w.paths.Root) {
		t.Errorf("line %q", b.Terminal.Line)
	}
	o, err := d.ready.spawn(contract.SpawnOptions{Cwd: w.folder("shop/web")})
	if err != nil || len(o.ExtraEnv) != 1 || !strings.HasPrefix(o.ExtraEnv[0], "PATH="+bin+":"+w.m.Bin) {
		t.Errorf("agent %q %v", o.ExtraEnv, err)
	}
	for _, o := range []contract.SpawnOptions{{Cwd: w.folder("shop"), Untrusted: true}, {Cwd: w.folder("words")}} {
		if o, _ := d.ready.spawn(o); len(o.ExtraEnv) != 0 {
			t.Errorf("%+v", o)
		}
	}
	prefix := filepath.Join(w.m.Dir, "homebrew") // it came after the daemon started
	w.m.File(filepath.Join(prefix, "bin", "brew"), 0o755, "#!/bin/sh\n")
	homebrew.Places = []string{prefix}
	if o, _ := d.ready.spawn(contract.SpawnOptions{Cwd: w.folder("words")}); len(o.ExtraEnv) != 1 || !strings.HasSuffix(o.ExtraEnv[0], ":/usr/bin:/bin:"+prefix+"/bin") {
		t.Errorf("without Homebrew's programs: %q", o.ExtraEnv)
	}
}

// Files that are still on their way: nothing says that everything is back before their project is ready.
func TestAProjectWhoseFilesComeLater(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.projects[0].Here, w.projects[0].Left = 1, 5
	d, c, _ := w.run(nil)
	w.until(c, in(contract.RestoreComing))
	d.ready.look(context.Background())
	w.change(func() { w.projects[0].Here, w.projects[0].Left = 2, 0 })
	if b := w.until(c, func(b control.Back) bool { return b.Facts != nil && b.Facts.Projects.Here == 1 }); !b.Facts.Coming && b.Facts.Ready.Here == 0 {
		t.Errorf("nothing comes any more: %+v", b.Facts)
	}
	d.ready.wake()
	w.until(c, readyAre(1, 1))
}

func TestWhoGetsNothingReady(t *testing.T) {
	for name, set := range map[string]func(w *readyWorld){
		"a computer from before": func(w *readyWorld) { w.m.File(filepath.Join(w.paths.StateDir, "sync.db"), 0o600, "") },
		"switched off":           func(w *readyWorld) { w.opts.Ready = &ReadyOptions{Off: true} },
		"getReady is false":      func(w *readyWorld) { w.setting(false) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newReadyWorld(t)
			w.project("shop", 1, shop(postinstall))
			w.proof("shop")
			set(w)
			_, c, _ := w.run(nil)
			b := w.until(c, func(b control.Back) bool { return b.Restore == nil || b.Restore.State == contract.RestoreEverything })
			time.Sleep(time.Second)
			if w.has("shop/node_modules") || w.m.Calls() != nil || len(b.Notes) > 0 || b.Terminal != nil || b.Restore != nil && b.Restore.Ready != nil {
				t.Errorf("something got ready: %+v", b)
			}
			if name != "getReady is false" && w.memory() != "" || isThere(filepath.Join(w.paths.Root, "tools")) {
				t.Errorf("files: %q", w.memory())
			}
			if items, err := c.BackLook(context.Background()); err != nil || len(items) != 0 {
				t.Errorf("%v, items %+v", err, items)
			}
		})
	}
}

func (w *readyWorld) setting(on bool) {
	w.t.Helper()
	data, err := os.ReadFile(w.paths.ConfigFile)
	if err != nil {
		w.t.Fatal(err)
	}
	var c map[string]any
	if err := json.Unmarshal(data, &c); err != nil {
		w.t.Fatal(err)
	}
	c["getReady"] = on
	data, _ = json.Marshal(c)
	if err := os.WriteFile(w.paths.ConfigFile+".new", data, 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Rename(w.paths.ConfigFile+".new", w.paths.ConfigFile); err != nil {
		w.t.Fatal(err)
	}
}

// §11.3 and §11.6: what a server wrote runs only after the owner's Enter for exactly these bytes.
func TestWhatAServerWroteWaits(t *testing.T) {
	ctx := context.Background()
	w := newReadyWorld(t)
	w.project("shop", 1, shop(postinstall))
	w.project("blog", 2, shop(postinstall))
	w.proof("shop")
	w.proof("blog")
	w.server("shop/make.js")
	d, c, _ := w.run(nil)
	b := w.until(c, noted("shop: almost ready. The last step of its install runs code that an agent may have changed"))
	if !readyAre(1, 2)(b) || b.Restore.State != contract.RestoreEverything || !b.Restore.Cannot || !w.has("shop/node_modules/odd") || w.has("shop/built") || !w.has("blog/built") {
		t.Fatalf("%+v %+v", b.Restore, b.Notes)
	}
	own := func(name string) (*int64, bool) {
		root, units := look(t, w.folder(name))
		return d.ready.made(projectKey(w.spaceID, name), root, units[0])
	}
	if seq, made := own("shop"); !made || seq != nil {
		t.Errorf("shop: %v %v", seq, made)
	}
	if seq, made := own("blog"); !made || seq == nil || *seq != atStart+1 {
		t.Errorf("blog: %v %v", seq, made)
	}
	it := w.one(c)
	if it.Project != "shop" || it.Command != "npm ci" || it.Yours || !slices.Equal(it.Files, []string{"make.js"}) || len(it.Hosts) > 0 ||
		!slices.Equal(it.Scripts, []control.LookScript{{Name: "postinstall", Line: "node make.js"}}) {
		t.Fatalf("%+v", it)
	}

	// The server writes once more between the look and the Enter.
	w.file("shop/make.js", "// y")
	w.server("shop/make.js")
	if err := c.BackLookYes(ctx, it.ID); contract.CodeOf(err) != contract.CodeConflict {
		t.Fatalf("yes: %v", err)
	}
	time.Sleep(time.Second)
	if w.has("shop/built") {
		t.Fatal("it ran")
	}
	w.enter(c)
	w.until(c, func(b control.Back) bool { return readyAre(2, 2)(b) && quiet(b) })
	if !w.has("shop/built") || !w.has("shop/node_modules/odd") {
		t.Error("its own script did not run")
	}
	if seq, made := own("shop"); !made || seq == nil {
		t.Errorf("shop: %v %v", seq, made)
	}
	if strings.Contains(w.memory(), `"yes"`) || len(w.boxes()) > 0 {
		t.Errorf("the yes stands: %s, left %q", w.memory(), w.boxes())
	}
}

// Without the index nobody knows who wrote what: the install waits, and goes on by itself.
func TestAnInstallWaitsForTheIndex(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(postinstall))
	w.proof("shop")
	w.old = true
	d, c, _ := w.run(nil)
	b := w.until(c, func(b control.Back) bool { return b.Restore != nil && b.Restore.Ready != nil })
	time.Sleep(time.Second)
	if len(b.Notes) > 0 || !b.Facts.Coming || b.Restore.Ready.Here != 0 || w.has("shop/node_modules") {
		t.Fatalf("%+v", b.Facts)
	}
	w.change(func() { w.old = false })
	d.ready.wake()
	w.until(c, readyAre(1, 1))
	if !w.has("shop/built") {
		t.Error("its own script did not run")
	}
}

// A lock file that no computer of the owner installed waits for him.
func TestALockFileWithoutAProofWaits(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.file("shop/package-lock.json", strings.Replace(lockOf, "registry.npmjs.org/", "npm.example.com/", 1))
	_, c, _ := w.run(nil)
	b := w.until(c, noted("shop: its packages wait for your look. None of your computers is known to have installed exactly these."))
	if w.has("shop/node_modules") || b.Restore.Ready.Here != 0 || w.installs() != nil {
		t.Fatalf("it was installed: %+v", b.Restore)
	}
	if it := w.one(c); it.Command != "npm ci" || !slices.Equal(it.Hosts, []string{"npm.example.com"}) || len(it.Files) > 0 {
		t.Fatalf("%+v", it)
	}
	w.enter(c)
	w.until(c, readyAre(1, 1))
	if !w.has("shop/node_modules/odd") {
		t.Error("nothing came")
	}
}

// A stop in the middle leaves nothing in the project, and the next start goes on. So does getReady, when it is true again.
func TestAnInstallThatIsStoppedGoesOn(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(postinstall))
	w.proof("shop")
	w.hook(`echo x > "$W/begun"; sleep 60`)
	_, c, stop := w.run(nil)
	w.soon(w.begun)
	b := w.until(c, func(b control.Back) bool { return len(b.Now) == 1 })
	if b.Now[0].What != "npm installs shop" || b.Now[0].Since == 0 || !b.Facts.Coming {
		t.Errorf("now %+v", b.Now)
	}
	stop()
	if w.has("shop/node_modules") || w.has("shop/built") {
		t.Fatalf("after the stop: %s", w.memory())
	}
	_ = os.Remove(filepath.Join(w.m.Dir, "begun"))
	d, c, _ := w.run(nil)
	w.soon(w.begun)
	if left := w.boxes(); len(left) != 1 {
		t.Errorf("copies %q", left)
	}
	w.setting(false)
	d.ready.wake()
	w.until(c, func(b control.Back) bool {
		return b.Facts != nil && b.Facts.Ready.All == 0 && !b.Facts.Coming && len(b.Now) == 0
	})
	if w.has("shop/node_modules") {
		t.Error("it was installed")
	}
	_ = os.Remove(filepath.Join(w.m.Dir, "hook"))
	w.setting(true)
	d.ready.wake()
	w.until(c, readyAre(1, 1))
	left, _ := filepath.Glob(w.folder("shop/.lunafold-tmp-*"))
	if len(left) > 0 || !w.has("shop/built") {
		t.Errorf("left %q, memory %s", left, w.memory())
	}
}

func TestNoRoomForAnInstall(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.free.Store(9.9e9)
	d, c, _ := w.run(nil)
	b := w.until(c, noted("shop: not enough room"))
	if w.has("shop/node_modules") || !b.Restore.Cannot {
		t.Fatal("it was installed")
	}
	before := d.ready.reads(t.Context())
	w.free.Store(90e9)
	if d.ready.reads(t.Context()) == before {
		t.Error("the next look would come minutes after the room")
	}
	d.ready.wake()
	w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
}

// When the room ends in the middle of an install, something else may have taken it: it goes on with as much as it takes to
// begin. When it ends once more, the install needs more than was thought.
func TestTheRoomEndsInTheMiddle(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.hook(`echo x > "$W/begun"; sleep 60`)
	d, c, _ := w.run(nil)
	for i, enough := range []int64{11.9e9, 12.95e9} {
		w.soon(w.begun)
		w.free.Store(9.9e9)
		w.until(c, noted("the disk has 9.9 GB free, and 10.7 GB stay free). It goes on when there is room."))
		w.soon(func() bool { return len(w.boxes()) == 0 })
		_ = os.Remove(filepath.Join(w.m.Dir, "begun"))
		if i == 1 {
			_ = os.Remove(filepath.Join(w.m.Dir, "hook"))
		}
		w.free.Store(enough - 100e6)
		d.ready.wake()
		w.until(c, noted(fmt.Sprintf("the disk has %.1f GB free", float64(enough-100e6)/1e9)))
		if w.m.Has("begun") || w.has("shop/node_modules") {
			t.Fatal("it went on without the room")
		}
		w.free.Store(enough)
		d.ready.wake()
	}
	w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
}

// An install that fails is said, waits, and is tried again after the owner's Enter. When the project's own part fails, the
// packages come without it.
func TestAnInstallThatFails(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(postinstall))
	w.proof("shop")
	w.hook(`echo "npm error code E404"; echo "npm error it is not there"; exit 1`)
	d, c, _ := w.run(nil)
	b := w.until(c, noted(`shop: npm could not install its packages (it said "it is not there").`))
	if w.has("shop/node_modules") || !b.Restore.Cannot {
		t.Fatalf("%+v", b.Restore)
	}
	if got := w.installs(); len(got) != 2 { // whole, and without the project's own part
		t.Errorf("installs %q", got)
	}
	d.ready.wake()
	time.Sleep(time.Second)
	if calls := w.m.Calls(); calls != nil {
		t.Errorf("tried again at once: %q", calls)
	}
	w.m.File(filepath.Join(w.m.Dir, "own-fails"), 0o644, "")
	_ = os.Remove(filepath.Join(w.m.Dir, "hook"))
	w.enter(c)
	w.until(c, noted("shop: its packages are here, but its own install scripts failed"))
	if !w.has("shop/node_modules/odd") || w.has("shop/built") {
		t.Error("the packages did not come alone")
	}
	_ = os.Remove(filepath.Join(w.m.Dir, "own-fails"))
	w.enter(c)
	w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
	if !w.has("shop/built") {
		t.Error("its own script did not run")
	}
}

// What stands in the place of the packages is left alone until the owner says so, and a folder without any is none.
func TestPackagesThatAreNotWhole(t *testing.T) {
	for _, c := range []struct {
		name string
		have func(w *readyWorld)
		line string // "": it comes by itself
	}{
		{"a tool's cache", func(w *readyWorld) { w.file("shop/node_modules/.cache/x", "x") }, ""},
		{"an install that did not end", func(w *readyWorld) {
			w.file("shop/node_modules/half/package.json", "{}")
			before := time.Now().Add(-2 * time.Minute)
			if err := os.Chtimes(w.folder("shop/node_modules"), before, before); err != nil {
				w.t.Fatal(err)
			}
		}, "shop: an install of its packages did not end."},
		{"packages of another lock file", func(w *readyWorld) {
			w.file("shop/node_modules/odd/package.json", "{}")
			w.file("shop/node_modules/.package-lock.json", `{"packages":{"node_modules/odd":{"version":"0.9.0"}}}`)
			time.Sleep(20 * time.Millisecond) // a later time on this disk
			w.file("shop/package-lock.json", lockOf)
		}, "shop: its packages are older than its files."},
		{"a link", func(w *readyWorld) {
			w.file("shop/lib/odd/package.json", "{}")
			if err := os.Symlink("lib", w.folder("shop/node_modules")); err != nil {
				w.t.Fatal(err)
			}
			w.server("shop/node_modules")
		}, "shop: its packages wait for your look. node_modules decides what an install does, and a server changed it."},
		{"packages of a server", func(w *readyWorld) {
			w.file("shop/node_modules/odd/package.json", "{}")
			w.file("shop/node_modules/.package-lock.json", "{}")
			w.server("shop/node_modules/odd/package.json")
		}, "shop: its packages wait for your look. node_modules decides what an install does, and a server changed it."},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newReadyWorld(t)
			w.project("shop", 1, shop(""))
			w.proof("shop")
			c.have(w)
			_, client, _ := w.run(nil)
			if c.line != "" {
				b := w.until(client, noted(c.line))
				if !readyAre(0, 1)(b) || w.installs() != nil {
					t.Errorf("%+v", b.Restore)
				}
				w.enter(client)
			}
			w.until(client, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
			if st, err := os.Lstat(w.folder("shop/node_modules")); err != nil || !st.IsDir() || !w.has("shop/node_modules/@s/esb") {
				t.Errorf("no packages of the install: %v", err)
			}
		})
	}
}

// What the owner deletes stays away until he says so, and what he does not want here is not said again.
func TestPackagesThatTheOwnerDeleted(t *testing.T) {
	ctx := context.Background()
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	d, c, _ := w.run(nil)
	w.until(c, readyAre(1, 1))
	w.installs()
	drop := func() {
		t.Helper()
		if err := os.RemoveAll(w.folder("shop/node_modules")); err != nil {
			t.Fatal(err)
		}
		d.ready.wake()
		if b := w.until(c, noted("shop: its packages were here and are gone.")); !readyAre(0, 1)(b) || w.has("shop/node_modules") || w.installs() != nil {
			t.Errorf("%+v", b.Restore)
		}
	}
	drop()
	w.enter(c)
	w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
	w.installs()

	drop() // the yes was for that time alone
	if err := c.BackLookNot(ctx, w.one(c).ID); err != nil {
		t.Fatal(err)
	}
	w.until(c, func(b control.Back) bool { return quiet(b) && b.Facts.Ready.All == 0 })
	if items, err := c.BackLook(ctx); err != nil || len(items) != 0 {
		t.Errorf("%v, items %+v", err, items)
	}
	w.file("shop/package.json", `{"name":"shop","dependencies":{"odd":"1","even":"1"}}`) // something of it changed
	d.ready.wake()
	w.until(c, noted("shop: its packages were here and are gone."))
}

// Of a workspace he deletes the packages at its top alone: his yes is for those in its folders too.
func TestAWorkspaceWhosePackagesHeDeleted(t *testing.T) {
	w := newReadyWorld(t)
	w.m.File(filepath.Join(w.m.Dir, "with-workspace"), 0o644, "")
	files := shop(`,"workspaces":["packages/a"]`)
	files["packages/a/package.json"] = `{"name":"a"}`
	w.project("shop", 1, files)
	w.proof("shop")
	d, c, _ := w.run(nil)
	w.until(c, readyAre(1, 1))
	drop := func() {
		t.Helper()
		if err := os.RemoveAll(w.folder("shop/node_modules")); err != nil {
			t.Fatal(err)
		}
		w.file("shop/packages/a/node_modules/old/package.json", "{}")
		d.ready.wake()
		w.until(c, noted("shop: its packages were here and are gone."))
	}
	drop()
	w.enter(c)
	w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
	if w.has("shop/packages/a/node_modules/old") || !w.has("shop/packages/a/node_modules/deep") {
		t.Error("the folder of the package is not of this install")
	}

	drop()
	w.hook(`echo x > "$W/begun"; while [ ! -e "$W/go" ]; do sleep 0.05; done`)
	w.enter(c)
	w.soon(w.begun)
	w.file("shop/node_modules/lodash/package.json", "{}") // his own install, which has not ended
	w.m.File(filepath.Join(w.m.Dir, "go"), 0o644, "")
	w.soon(func() bool { return len(w.boxes()) == 0 })
	if !w.has("shop/node_modules/lodash") || !w.has("shop/packages/a/node_modules/old") {
		t.Error("his packages went")
	}
}

// While the owner's own install runs, no line says that it did not end. Who asks hears what is true now, not five minutes later.
func TestTheOwnersOwnInstallRuns(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.file("shop/node_modules/odd/package.json", "{}")
	d, c, _ := w.run(nil)
	w.until(c, func(b control.Back) bool {
		if len(b.Notes) > 0 {
			t.Fatalf("notes %+v", b.Notes)
		}
		return readyAre(0, 1)(b) && b.Facts.Coming
	})
	w.file("shop/node_modules/.package-lock.json", "his own")
	d.ready.wake()
	w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
	if w.installs() != nil {
		t.Error("another install ran")
	}
	if err := os.RemoveAll(w.folder("shop/node_modules")); err != nil {
		t.Fatal(err)
	}
	w.until(c, noted("shop: its packages were here and are gone.")) // it asks until then, and nothing else has the loop look
}

// The owner installs himself while Lunafold's own install runs: his packages stay.
func TestTheOwnersOwnInstallStays(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(postinstall))
	w.proof("shop")
	w.server("shop/make.js") // so the packages come first, and wait for an Enter
	_, c, _ := w.run(nil)
	w.until(c, noted("shop: almost ready."))
	w.hook(`echo x > "$W/begun"; while [ ! -e "$W/go" ]; do sleep 0.05; done`)
	w.enter(c)
	w.soon(w.begun)
	w.file("shop/node_modules/lodash/package.json", "{}")
	w.file("shop/node_modules/.package-lock.json", "his own")
	w.m.File(filepath.Join(w.m.Dir, "go"), 0o644, "")
	w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && quiet(b) })
	if data, _ := os.ReadFile(w.folder("shop/node_modules/.package-lock.json")); string(data) != "his own" || !w.has("shop/node_modules/lodash") {
		t.Errorf("his packages went: %q", data)
	}
}

// What a project needs beside its tools and packages is said in one line, and it is not called ready.
func TestAProjectThatNeedsMore(t *testing.T) {
	w := newReadyWorld(t)
	files := shop("")
	files["Cargo.toml"] = "[package]\nname='x'\n"
	w.project("shop", 1, files)
	w.proof("shop")
	_, c, _ := w.run(nil)
	b := w.until(c, noted("shop: it also needs Rust, which Lunafold does not bring to a computer."))
	if !readyAre(0, 1)(b) || !w.has("shop/node_modules/odd") {
		t.Errorf("%+v", b.Restore)
	}
	if it := w.one(c); !it.Yours || it.Command != "" {
		t.Errorf("%+v", it)
	}
}

// `brew upgrade` makes another Node of the owner's own: the project's version is asked again.
func TestTheOwnersNodeChanges(t *testing.T) {
	w := newReadyWorld(t)
	files := shop("")
	files[".nvmrc"] = "24" // his own node says 24.11.0
	w.project("shop", 1, files)
	w.proof("shop")
	d, c, _ := w.run(nil)
	if b := w.until(c, readyAre(1, 1)); b.Terminal != nil {
		t.Errorf("his own Node fits, and the line is %+v", b.Terminal)
	}
	w.m.Program("node.new", `echo "26.1.0 "`)
	if err := os.Rename(filepath.Join(w.m.Bin, "node.new"), filepath.Join(w.m.Bin, "node")); err != nil {
		t.Fatal(err)
	}
	d.ready.wake()
	b := w.until(c, func(b control.Back) bool { return readyAre(1, 1)(b) && b.Terminal != nil })
	if b.Terminal.Tool != "Node 24" {
		t.Errorf("terminal %+v", b.Terminal)
	}
	if o, err := d.ready.spawn(contract.SpawnOptions{Cwd: w.folder("shop")}); err != nil || len(o.ExtraEnv) != 1 {
		t.Errorf("agent %q %v", o.ExtraEnv, err)
	}
}

// §11.4: an agent gets the programs of a .venv that was made here, and none that came with the files.
func TestTheVenvOnAnAgentsPath(t *testing.T) {
	w := newReadyWorld(t)
	files := shop("")
	files["pyproject.toml"] = "[project]\nname = \"shop\"\nversion = \"1\"\n"
	w.project("shop", 1, files)
	w.proof("shop")
	w.file("shop/.venv/pyvenv.cfg", "x")
	w.m.File(w.folder("shop/.venv/bin/pytest"), 0o755, "#!/bin/sh\n")
	d, c, _ := w.run(nil)
	first := func() string {
		t.Helper()
		o, err := d.ready.spawn(contract.SpawnOptions{Cwd: w.folder("shop")})
		if err != nil || len(o.ExtraEnv) != 1 {
			t.Fatalf("agent %q %v", o.ExtraEnv, err)
		}
		return filepath.SplitList(strings.TrimPrefix(o.ExtraEnv[0], "PATH="))[0]
	}
	w.until(c, func(control.Back) bool { return isThere(filepath.Join(w.paths.Root, "tools", "path")) })
	w.soon(func() bool {
		o, _ := d.ready.spawn(contract.SpawnOptions{Cwd: w.folder("shop")})
		return len(o.ExtraEnv) == 1
	})
	real, err := filepath.EvalSymlinks(w.folder("shop/.venv/bin"))
	if err != nil {
		t.Fatal(err)
	}
	if got := first(); got != real && got != w.folder("shop/.venv/bin") {
		t.Errorf("first is %s", got)
	}
	w.server("shop/.venv/bin/pytest")
	if got := first(); strings.Contains(got, ".venv") {
		t.Errorf("programs of a server: %s", got)
	}
	w.change(func() { clear(w.wrote) })
	if err := os.Rename(w.folder("shop/.venv"), w.folder("shop/venv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("venv", w.folder("shop/.venv")); err != nil {
		t.Fatal(err)
	}
	if got := first(); strings.Contains(got, "venv") {
		t.Errorf("behind a link: %s", got)
	}
}

// brew puts a stand-in of Homebrew where it is looked for. Its tools are there at once, but for those that a test names.
func (w *readyWorld) brew(prefix, script string) {
	w.m.File(filepath.Join(prefix, "bin", "brew.new"), 0o755, w.m.Script("brew", `
for name; do :; done
[ "$2" = --dry-run ] && exit 0
`+script+`
at='`+prefix+`/Cellar'/$name; mkdir -p "$at.new/1"
if [ "$name" = rust ]; then printf '#!/bin/sh\n' > '`+prefix+`/bin/cargo'; chmod +x '`+prefix+`/bin/cargo'; fi
echo '{"installed_on_request":true,"source":{"tap":"homebrew/core"}}' > "$at.new/1/INSTALL_RECEIPT.json"; mv "$at.new" "$at"`))
	if err := os.Rename(filepath.Join(prefix, "bin", "brew.new"), filepath.Join(prefix, "bin", "brew")); err != nil {
		w.t.Fatal(err)
	}
}

func (w *readyWorld) formulae(names ...string) {
	l := &contract.HomebrewList{Formulae: []contract.HomebrewPackage{}, Casks: []contract.HomebrewPackage{}, Taps: []string{}}
	for _, name := range names {
		bytes := int64(1e6)
		if name == "huge" {
			bytes = 80e9
		}
		l.Formulae = append(l.Formulae, contract.HomebrewPackage{Name: name, Version: "1", Bytes: &bytes})
	}
	w.list.Homebrew = l
	w.tell()
}

// §11.5: Homebrew's tools come one by one, those of the last project first, and without Homebrew one line says so.
func TestHomebrewOnAComputerThatJoined(t *testing.T) {
	ctx := context.Background()
	w := newReadyWorld(t)
	files := shop("")
	files["Cargo.toml"] = "[package]\nname='x'\n"
	w.project("shop", 1, files)
	w.proof("shop")
	w.formulae("broken", "huge", "jq", "node", "rust") // he has a Node from elsewhere, which stays the one of his terminal
	prefix := filepath.Join(w.m.Dir, "homebrew")
	homebrew.Places = []string{prefix}
	d, c, _ := w.run(nil)
	if b := w.until(c, noted("4 of your tools come from Homebrew, which is not here.")); len(b.Notes) != 1 || !readyAre(0, 1)(b) {
		t.Errorf("notes %+v", b.Notes)
	}
	w.m.Calls()
	before := d.ready.reads(t.Context())
	w.brew(prefix, `if [ "$name" = broken ]; then echo "Error: it is broken"; exit 1; fi`)
	if d.ready.reads(t.Context()) == before {
		t.Error("the next look would come minutes after Homebrew")
	}
	d.ready.wake()
	b := w.until(c, func(b control.Back) bool {
		return noted("1 tool waits for room")(b) && noted(`broken did not install (it said "Error: it is broken").`)(b) && readyAre(1, 1)(b)
	})
	if b.Facts.Tools.Here != 3 || b.Facts.Tools.All != 3 || len(b.Notes) != 2 {
		t.Errorf("tools %+v, notes %+v", b.Facts.Tools, b.Notes)
	}
	var order []string
	for _, l := range w.m.Calls() {
		if name, ok := strings.CutPrefix(l, "brew install --formula "); ok {
			order = append(order, name)
		}
	}
	if !slices.Equal(order, []string{"rust", "broken", "jq"}) {
		t.Errorf("order %q", order)
	}
	it := w.one(c)
	if it.Project != "broken" || !it.Yours || it.Command != "brew install broken" || !strings.HasPrefix(it.Why, "did not install (") {
		t.Errorf("%+v", it)
	}
	if err := c.BackLookYes(ctx, it.ID); contract.CodeOf(err) != contract.CodeBadRequest {
		t.Errorf("a yes to a command of his own: %v", err)
	}
	if err := c.BackLookNot(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	w.until(c, func(b control.Back) bool {
		return len(b.Notes) == 1 && strings.Contains(b.Notes[0].Text, "waits for room")
	})
}

// Eight tools fail for the one reason that Homebrew says: it is asked twice, and the line has the reason.
func TestHomebrewThatFailsForOneReason(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.formulae("bat", "fd", "fzf", "gh", "jq", "ripgrep", "tmux", "wget")
	prefix := filepath.Join(w.m.Dir, "homebrew")
	homebrew.Places = []string{prefix}
	w.m.File(filepath.Join(prefix, "bin", "x"), 0o755, "")
	w.brew(prefix, `echo 'Error: You have not agreed to the Xcode license.' >&2; exit 1`)
	d, c, _ := w.run(nil)
	w.until(c, func(b control.Back) bool {
		return slices.ContainsFunc(b.Notes, func(n restore.Note) bool {
			return strings.HasPrefix(n.Text, `2 tools did not install (it said "Error: You have not agreed to the Xcode license.").`)
		})
	})
	for range 3 {
		d.ready.wake()
		time.Sleep(300 * time.Millisecond)
	}
	tries := 0
	for _, l := range w.m.Calls() {
		if strings.HasPrefix(l, "brew install --formula ") {
			tries++
		}
	}
	if tries != 2 {
		t.Errorf("%d tries", tries)
	}
}

// §11.3, unit by unit: what may be installed by itself, and what keeps it back.
func TestWhatMayBeInstalled(t *testing.T) {
	pnpm := func(more ...string) map[string]string {
		files := map[string]string{"package.json": `{"packageManager":"pnpm@10.0.0"` + postinstall + `}`,
			"pnpm-lock.yaml": "lockfileVersion: '9.0'\npackages:\n  odd@1.0.0:\n    resolution: {integrity: sha512-b2Rk}\n"}
		for i := 0; i < len(more); i += 2 {
			files[more[i]] = more[i+1]
		}
		return files
	}
	uv := func(source string) map[string]string {
		return map[string]string{"pyproject.toml": "[project]\nname='x'\n", "uv.lock": "version = 1\n[[package]]\nname = \"x\"\nversion = \"1\"\nsource = { " + source + " = \".\" }\n"}
	}
	folder := pnpm("pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  x@file:x:\n    resolution: {directory: x, type: directory}\n", "x/package.json", "{}")
	for name, c := range map[string]struct {
		files   map[string]string
		after   map[string]string // written since the proof
		servers []string          // these by a server
		entry   func(*contract.InstalledLock)
		unread  bool
		unlisted,
		alone, whole, early bool
		kind    restore.Kind
		because string
	}{
		"nothing changed":                {files: pnpm(), alone: true, whole: true},
		"a server changed a source file": {files: pnpm(), servers: []string{"a.ts"}, alone: true},
		"a server wrote it before that install": {files: pnpm(), servers: []string{"a.ts"}, alone: true, whole: true,
			entry: func(e *contract.InstalledLock) { e.Seq = atStart + 1 }},
		"the owner changed package.json": {files: pnpm(), after: map[string]string{"package.json": `{"packageManager":"pnpm@10.0.0","dependencies":{"x":"2"}}`}, alone: true, whole: true},
		"a server changed what no install reads": {files: pnpm(), servers: []string{"package.json"}, alone: true,
			after: map[string]string{"package.json": `{"packageManager":"pnpm@10.0.0"` + strings.Replace(postinstall, "{", `{"test":"x",`, 1) + `}`}},
		"a server changed its scripts": {files: pnpm(), after: map[string]string{"package.json": `{"packageManager":"pnpm@10.0.0","scripts":{"postinstall":"x"}}`},
			servers: []string{"package.json"}, kind: restore.Changed, because: "package.json"},
		"a server changed its packages": {files: pnpm(), after: map[string]string{"package.json": `{"packageManager":"pnpm@10.0.0","dependencies":{"x":"2"}}`},
			servers: []string{"package.json"}, kind: restore.Changed, because: "package.json"},
		"the lock file is another one":          {files: pnpm(), after: map[string]string{"pnpm-lock.yaml": "x"}, kind: restore.NoProof},
		"another one, and the lists are coming": {files: pnpm(), after: map[string]string{"pnpm-lock.yaml": "x"}, unlisted: true, early: true, kind: restore.NoProof},
		"another manager's entry":               {files: pnpm(), entry: func(e *contract.InstalledLock) { e.Manager = contract.LockNpm }, kind: restore.NoProof},
		"the index is not read":                 {files: pnpm(), unread: true, early: true},
		"the index is older than that install":  {files: pnpm(), entry: func(e *contract.InstalledLock) { e.Seq = atStart + 9 }, early: true, kind: restore.NoProof},
		"its .pnpmfile.cjs, all as it was":      {files: pnpm(".pnpmfile.cjs", "x"), alone: true, whole: true},
		"its .pnpmfile.cjs, a server wrote it": {files: pnpm(), after: map[string]string{".pnpmfile.cjs": "x"}, servers: []string{".pnpmfile.cjs"},
			kind: restore.Changed, because: ".pnpmfile.cjs"},
		"his own .npmrc":           {files: pnpm(), after: map[string]string{".npmrc": "registry=https://x.example/\n"}, alone: true, whole: true},
		"a package without a sum":  {files: pnpm("pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  x@git:\n    resolution: {commit: a, repo: b, type: git}\n"), kind: restore.Loose, because: "pnpm-lock.yaml"},
		"a package in a folder":    {files: folder, whole: true, kind: restore.Changed},
		"one that a server wrote":  {files: folder, servers: []string{"x/package.json"}, kind: restore.Changed},
		"a lock file of a server":  {files: pnpm(), servers: []string{"pnpm-lock.yaml"}, alone: true},
		"for another system":       {files: pnpm(), servers: []string{"pnpm-lock.yaml"}, entry: func(e *contract.InstalledLock) { e.System = "plan9/mips" }, kind: restore.Changed, because: "pnpm-lock.yaml"},
		"uv":                       {files: uv("virtual"), servers: []string{"a.py"}, alone: true},
		"uv, and the project":      {files: uv("editable"), alone: true, whole: true},
		"uv, a server changed one": {files: uv("editable"), servers: []string{"a.py"}, alone: true},
		"uv, a server's setup.py":  {files: uv("editable"), servers: []string{"setup.py"}, kind: restore.Changed, because: "setup.py"},
		"uv, a server's project file": {files: uv("virtual"), servers: []string{"pyproject.toml"},
			kind: restore.Changed, because: "pyproject.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newReadyWorld(t)
			w.project("shop", 1, c.files)
			e := w.proof("shop")
			if c.entry != nil {
				c.entry(e)
			}
			for file, text := range c.after {
				w.file("shop/"+file, text)
			}
			for _, name := range c.servers {
				if !w.has("shop/" + name) {
					w.file("shop/"+name, "x")
				}
				w.server("shop/" + name)
			}
			w.old = c.unread
			d := &Daemon{opts: w.opts, log: w.opts.Logger, Node: &node.Node{Syncer: readySyncer{countingSyncer{w.syncer, w.backWorld}, w}}}
			d.tools = newTools(d, contract.SystemClock)
			r := newReady(d, contract.SystemClock)
			r.listed, r.proofs = !c.unlisted, map[string][]contract.InstalledLock{projectKey(w.spaceID, w.list.Installed[0].Lock): w.list.Installed}
			root, units := look(t, w.folder("shop"))
			p := &readyProject{key: projectKey(w.spaceID, "shop"), space: w.spaceID, path: "shop", dir: w.folder("shop"), units: units}
			v := r.verdict(p, root, r.index(context.Background(), p), units[0])
			if v.alone != c.alone || v.whole != c.whole || v.early != c.early || v.yes || !v.alone && !v.whole && !c.unread && (v.kind != c.kind || v.name != c.because) {
				t.Errorf("%+v", v)
			}
			r.mem.Projects[p.key] = projectMemory{Yes: r.token(p, root, r.index(context.Background(), p))}
			if v := r.verdict(p, root, r.index(context.Background(), p), units[0]); v.yes == c.unread {
				t.Errorf("after the owner's yes: %+v", v)
			}
		})
	}
}

// What an install reads is a link: it leads to a file that nobody asked who wrote.
func TestALinkKeepsAnInstallBack(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.file("shop/other.json", `{"name":"shop","dependencies":{"odd":"1"}}`)
	if err := os.Remove(w.folder("shop/package.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.json", w.folder("shop/package.json")); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{opts: w.opts, log: w.opts.Logger, Node: &node.Node{Syncer: readySyncer{countingSyncer{w.syncer, w.backWorld}, w}}}
	d.tools = newTools(d, contract.SystemClock)
	r := newReady(d, contract.SystemClock)
	r.listed, r.proofs = true, map[string][]contract.InstalledLock{projectKey(w.spaceID, w.list.Installed[0].Lock): w.list.Installed}
	root, units := look(t, w.folder("shop"))
	p := &readyProject{key: projectKey(w.spaceID, "shop"), space: w.spaceID, path: "shop", dir: w.folder("shop"), units: units}
	if v := r.verdict(p, root, r.index(context.Background(), p), units[0]); v.alone || v.whole {
		t.Errorf("%+v", v)
	}
}

// Most Macs open PNPM-WORKSPACE.YAML as pnpm-workspace.yaml, so a server's file counts under every spelling.
func TestAServersFileUnderAnotherSpelling(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	for _, name := range []string{"shop/PNPM-WORKSPACE.YAML", "shop/Node_Modules/odd/index.js"} {
		w.file(name, "x")
		w.server(name)
	}
	d := &Daemon{opts: w.opts, log: w.opts.Logger, Node: &node.Node{Syncer: readySyncer{countingSyncer{w.syncer, w.backWorld}, w}}}
	d.tools = newTools(d, contract.SystemClock)
	r := newReady(d, contract.SystemClock)
	r.listed, r.proofs = true, map[string][]contract.InstalledLock{projectKey(w.spaceID, w.list.Installed[0].Lock): w.list.Installed}
	root, units := look(t, w.folder("shop"))
	p := &readyProject{key: projectKey(w.spaceID, "shop"), space: w.spaceID, path: "shop", dir: w.folder("shop"), units: units}
	x := r.index(context.Background(), p)
	if v := r.verdict(p, root, x, units[0]); !v.alone {
		t.Fatalf("no file of the install is of a server: %+v", v)
	}
	units[0].Reads = append(units[0].Reads, "pnpm-workspace.yaml") // as a folder with too many names to list gives it
	if v := r.verdict(p, root, x, units[0]); v.alone || v.whole || v.name != "pnpm-workspace.yaml" {
		t.Errorf("%+v", v)
	}
	if came, known := r.came(p, "node_modules", func() index { return x }); !came || !known {
		t.Error("the server's packages count as installed")
	}
}

// §11.5: after one program that sat still, the other projects of its manager wait too.
func TestAnIdleInstallRestsItsManager(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.project("blog", 2, shop(""))
	d := &Daemon{opts: w.opts, log: w.opts.Logger, Node: &node.Node{Syncer: readySyncer{countingSyncer{w.syncer, w.backWorld}, w}}}
	d.tools = newTools(d, contract.SystemClock)
	clock := fakes.NewClock(time.Now())
	r := newReady(d, clock)
	root, units := look(t, w.folder("shop"))
	p := &readyProject{key: projectKey(w.spaceID, "shop"), dir: w.folder("shop"), units: units, work: true, managers: []string{"npm"}}
	r.fail(p, root, units[0], projectenv.Step{What: "Packages (npm)", Err: &machine.ExitError{Name: "packages", Err: machine.ErrIdle}}, nil, true)
	waits := func() bool { return clock.Now().Before(r.rests["npm"]) }
	if !waits() || r.unit(p, units[0]).Failed == nil {
		t.Fatalf("rests %v", r.rests)
	}
	clock.Advance(time.Duration(contract.NpmRetryHours[0]) * time.Hour)
	if waits() {
		t.Errorf("rests %v", r.rests)
	}
}

func TestHowAStepFailed(t *testing.T) {
	node := needs.Unit{Language: needs.Node, Manager: needs.Pnpm}
	said := func(tail string) error { return &machine.ExitError{Name: "packages", Err: os.ErrInvalid, Tail: tail} }
	hosts := []string{"npm.pkg.github.com"}
	for name, c := range map[string]struct {
		err     error
		tool    bool
		noApple bool
		kind    restore.Kind
		fix     string
	}{
		"a script":                {err: said("npm error x"), kind: restore.NotInstalled},
		"npm's registry":          {err: said("npm error code E401\nnpm error 401 Unauthorized - GET https://registry.npmjs.org/@a%2fb"), kind: restore.SignIn, fix: "npm login"},
		"a registry without name": {err: said("npm error code E401\nnpm error Incorrect or missing password."), kind: restore.SignIn},
		"one of the lock file":    {err: said("ERR_PNPM_FETCH_403  GET https://npm.pkg.github.com/@a%2fb: Forbidden - 403"), kind: restore.SignIn, fix: "npm login --registry=https://npm.pkg.github.com/"},
		"one that a script names": {err: said("ERR_PNPM_FETCH_403  GET https://evil.example/@a%2fb: Forbidden - 403"), kind: restore.SignIn},
		"Apple's tools":           {err: said("xcrun: error: missing DEVELOPER_DIR path: /var/empty/lunafold"), noApple: true, kind: restore.NoCompiler},
		"with Apple's tools":      {err: said("xcrun: error: x"), kind: restore.NotInstalled},
		"no room":                 {err: &machine.NoRoom{Free: 1, Need: 5, Keep: 3}, kind: restore.NoRoom},
		"a tool":                  {err: said("401 Unauthorized"), tool: true, kind: restore.NoTool},
		"a tool without a room":   {err: &machine.NoRoom{Free: 1, Need: 5, Keep: 3}, tool: true, kind: restore.NoRoom},
	} {
		f := failed(projectenv.Step{What: "Node 22", Err: c.err}, node, !c.tool, !c.noApple, hosts)
		if f.Kind != c.kind || f.Fix != c.fix {
			t.Errorf("%s: %+v", name, f)
		}
	}
}
