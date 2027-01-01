package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// jobsHere are the folders of the commands that run on one device and keep their files (SyncDeps.Held).
type jobsHere struct {
	d  *device
	mu gosync.Mutex
	in []string
}

// runs gives the device d a list of commands. It starts the device again: the list is part of what the Syncer is made of.
func runs(d *device) *jobsHere {
	c := &jobsHere{d: d}
	d.cfg.held = func(string) []string {
		c.mu.Lock()
		defer c.mu.Unlock()
		return slices.Clone(c.in)
	}
	d.restart()
	return c
}

func (c *jobsHere) ask(folder string) error {
	_, err := c.askUpTo(folder, 0)
	return err
}

// askUpTo asks as a start does that was told no before.
func (c *jobsHere) askUpTo(folder string, upTo int64) (int64, error) {
	return c.d.s.Hold(testCtx(c.d.t), testNS, folder, upTo, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.in = append(c.in, folder)
	})
}

// begin starts a command in folder.
func (c *jobsHere) begin(folder string) {
	c.d.t.Helper()
	if err := c.ask(folder); err != nil {
		c.d.t.Fatalf("%s: Hold(%q): %v", c.d.name, folder, err)
	}
}

// end ends the oldest command in folder. Nobody tells the sync.
func (c *jobsHere) end(folder string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.Index(c.in, folder); i >= 0 {
		c.in = slices.Delete(c.in, i, i+1)
	}
}

// looks is what a program sees of all in the folder dir: names, bytes, times and the files themselves.
func (d *device) looks(dir string) map[string]string {
	d.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(d.abs(dir), func(p string, en fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := en.Info()
		if errors.Is(err, fs.ErrNotExist) && strings.HasPrefix(en.Name(), tmpPrefix) {
			return nil // a file that was on its way got its name just now
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(d.root, p)
		line := st.Mode().String()
		if st.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			line += fmt.Sprintf(" %d %q", st.ModTime().UnixNano(), data)
		}
		out[filepath.ToSlash(rel)] = line
		return nil
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

func (d *device) looksLike(dir string, want map[string]string) {
	d.t.Helper()
	got := d.looks(dir)
	names := slices.Collect(maps.Keys(want))
	for p := range got {
		if _, was := want[p]; !was {
			names = append(names, p)
		}
	}
	slices.Sort(names)
	for _, p := range names {
		if got[p] != want[p] {
			d.t.Errorf("%s: %s changed under the command:\n  it was %.120q\n  it is  %.120q", d.name, p, want[p], got[p])
		}
	}
}

// files are the texts below dir, without what is in a .git.
func (d *device) files(dir string) map[string]string {
	d.t.Helper()
	out := map[string]string{}
	for p := range d.looks(dir) {
		if st, err := os.Lstat(d.abs(p)); err == nil && st.Mode().IsRegular() && !inGit(p) {
			out[p], _ = d.read(p)
		}
	}
	return out
}

// same fails unless all devices have the same files in dir.
func same(t *testing.T, dir string, ds ...*device) {
	t.Helper()
	want := ds[0].files(dir)
	for _, d := range ds[1:] {
		if got := d.files(dir); !maps.Equal(got, want) {
			t.Errorf("%s and %s differ in %q:\n  %v\n  %v", ds[0].name, d.name, dir, want, got)
		}
	}
}

// has fails unless each of texts is in a file below dir on each of the devices.
func has(t *testing.T, dir string, texts []string, ds ...*device) {
	t.Helper()
	for _, d := range ds {
		there := slices.Collect(maps.Values(d.files(dir)))
		for _, text := range texts {
			if !slices.Contains(there, text) {
				t.Errorf("%s has %q nowhere in %q: %v", d.name, text, dir, d.files(dir))
			}
		}
	}
}

// jobPair is a computer whose person goes on, and a device on which commands run.
func jobPair(t *testing.T, kind contract.DeviceKind) (*repo, *device, *device, *jobsHere) {
	t.Helper()
	c := newCluster(t)
	c.gitAuth = "dev_mac" // each workspace has one, and without it every device may write over the refs of the others
	a, b := c.device("Mac", contract.DeviceLaptop), c.device("Runs", kind)
	return &repo{t: t, c: c, devs: []*device{a, b}}, a, b, runs(b)
}

func needsGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
}

// waitsFor fails unless the paths, and only they, wait for a command on d.
func (d *device) waitsFor(paths ...string) {
	d.t.Helper()
	var got []string
	d.onEngine(func(_ context.Context, e *engine) error {
		got = slices.Sorted(maps.Keys(e.stand.still))
		return nil
	})
	if slices.Sort(paths); !slices.Equal(got, paths) {
		d.t.Errorf("%s: for a command wait %q, want %q", d.name, got, paths)
	}
}

// The project of a command keeps every byte that it started with, whatever happens to it elsewhere, and whatever happens to the sync
// here. All of it is there after the end, and everything else goes on meanwhile (state.md §8.4).
func TestAProjectStandsStillWhileACommandRuns(t *testing.T) {
	needsGit(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, how := range []string{"plain", "a restart after", "off meanwhile", "feed_expired", "a scan"} {
			t.Run(string(kind)+", "+how, func(t *testing.T) {
				t.Parallel()
				r, a, b, cmd := jobPair(t, kind)
				for p, text := range map[string]string{"proj/new.py": "one\n", "proj/gone.py": "gone\n", "proj/from.py": "moves\n", "proj/.gitignore": "*.log\n",
					"proj/lib/x.py": "x\n", "proj/lib/y.py": "y\n", "proj/x.log": "of Mac only\n", "other/a.txt": "one\n"} {
					a.write(p, text)
				}
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "base")
				r.settle()
				cmd.begin("proj/lib")
				was := b.looks("proj")

				a.write("proj/new.py", "two\n")
				a.write("proj/deep/down/z.py", "new\n")
				a.remove("proj/gone.py")
				a.remove("proj/lib/y.py")
				if err := renameDir(a.abs("proj/from.py"), a.abs("proj/to.py")); err != nil {
					t.Fatal(err)
				}
				a.write("proj/.gitignore", "*.tmp\n")
				a.gitIn("proj", "checkout", "-q", "-b", "side")
				id := a.commitIn("proj", "side")
				a.write("other/a.txt", "two\n")
				if how == "off meanwhile" {
					b.stop()
				}
				a.flush()
				switch how {
				case "off meanwhile":
					b.start()
				case "a restart after":
					b.apply()
					b.restart()
				case "feed_expired":
					b.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
				}
				head := r.c.base.Head(testNS)
				for range applyTriesMax + 1 {
					if got := b.apply(); got < head {
						t.Fatalf("Apply ended at %d of %d", got, head)
					}
					if how == "a scan" {
						b.rescan()
					}
				}
				b.flush()
				b.looksLike("proj", was)
				b.mustRead("other/a.txt", "two\n")
				if w := b.s.WaitsIn(testNS, "proj/lib"); !strings.HasPrefix(w, "proj/") {
					t.Errorf("WaitsIn says %q", w)
				}
				if w := b.s.WaitsIn(testNS, "other"); w != "" {
					t.Errorf("WaitsIn(other) says %q", w)
				}
				if seq, holds := b.s.AppliedPast(testNS, "proj/lib"); seq < head || holds != "" {
					t.Errorf("AppliedPast says %d of %d, %q", seq, head, holds)
				}
				if n := b.s.Status()[0].PendingDownloads; n == 0 {
					t.Error("the status says that nothing waits")
				}

				cmd.end("proj/lib")
				b.apply()
				if w := b.s.WaitsIn(testNS, "proj"); w != "" {
					t.Errorf("after the end WaitsIn says %q", w)
				}
				r.settleAll()
				same(t, "", a, b)
				b.mustRead("proj/new.py", "two\n")
				b.mustRead("proj/deep/down/z.py", "new\n")
				b.mustRead("proj/to.py", "moves\n")
				for _, p := range []string{"proj/gone.py", "proj/from.py", "proj/lib/y.py"} {
					if b.exists(p) {
						t.Errorf("%s is there still", p)
					}
				}
				if got := b.gitIn("proj", "rev-parse", "side"); got != id || b.gitIn("proj", "symbolic-ref", "HEAD") != "refs/heads/side" {
					t.Errorf("side is %s, want %s", got, id)
				}
				if out := b.gitIn("proj", "status", "--porcelain"); out != "" {
					t.Errorf("git status says %q", out)
				}
				b.gitIn("proj", "fsck", "--strict")
			})
		}
	}
}

// A command that saves its results writes into its own file each time, although somebody changed that file elsewhere. Both texts are
// there in the end, and no copy comes meanwhile.
func TestACommandSavesWhatChangedElsewhere(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			r, a, b, cmd := jobPair(t, kind)
			a.write("run/metrics.json", "{}\n")
			r.settle()
			cmd.begin("run")
			first, err := os.Stat(b.abs("run/metrics.json"))
			if err != nil {
				t.Fatal(err)
			}
			a.write("run/metrics.json", `{"by hand": 1}`)
			a.flush()
			last := ""
			for i := range 20 {
				last = fmt.Sprintf(`{"step": %d}`, i)
				b.write("run/metrics.json", last)
				if i%2 == 0 {
					b.apply()
				}
				b.flush()
				b.mustRead("run/metrics.json", last)
				if st, err := os.Stat(b.abs("run/metrics.json")); err != nil || !os.SameFile(first, st) {
					t.Fatalf("save %d: another file is in its place (%v)", i, err)
				}
			}
			a.apply()
			for _, d := range r.devs {
				if copies := d.conflictCopies("run", "metrics"); len(copies) > 0 {
					t.Fatalf("%s has the copies %q while the command runs", d.name, copies)
				}
			}
			a.mustRead("run/metrics.json", `{"by hand": 1}`)
			b.waitsFor("run/metrics.json")
			unsent, _ := b.s.Unsent(testNS)
			if len(unsent) != 1 || unsent[0].Path != "run/metrics.json" || !unsent[0].Command || unsent[0].Held {
				t.Errorf("Unsent says %+v", unsent)
			}
			cmd.end("run")
			r.settleAll()
			same(t, "", a, b)
			has(t, "run", []string{last, `{"by hand": 1}`}, a, b)
		})
	}
}

// Without git the project is the folder right below the linked one, so what stands beside the folder of the command waits too.
func TestWithoutGitTheFirstFolderStandsStill(t *testing.T) {
	t.Parallel()
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	a.write("analysis/src/a.py", "one\n")
	a.write("analysis/config.yaml", "one\n")
	r.settle()
	cmd.begin("analysis/src")
	was := b.looks("analysis")
	a.write("analysis/config.yaml", "two\n")
	a.write("beside/b.txt", "goes\n")
	a.flush()
	b.apply()
	b.looksLike("analysis", was)
	b.waitsFor("analysis/config.yaml")
	b.mustRead("beside/b.txt", "goes\n")
	cmd.end("analysis/src")
	r.settleAll()
	b.mustRead("analysis/config.yaml", "two\n")
	same(t, "", a, b)
}

// Somebody gives a folder above the project other capitals, or takes that folder away. On a disk that knows no capitals both names are
// one place there.
func TestAFolderAboveTheProjectChanges(t *testing.T) {
	needsGit(t)
	for _, to := range []string{"Work", "elsewhere", ""} {
		t.Run("to "+to, func(t *testing.T) {
			t.Parallel()
			r, a, b, cmd := jobPair(t, contract.DeviceLaptop)
			a.write("work/proj/a.py", "one\n")
			a.write("work/notes.txt", "notes\n")
			a.write("stays.txt", "stays\n")
			a.gitIn("work/proj", "init", "-q", "-b", "main")
			a.commitIn("work/proj", "base")
			r.settle()
			cmd.begin("work/proj")
			was := b.looks("work/proj")
			if to == "" {
				a.remove("work")
			} else if err := renameDir(a.abs("work"), a.abs(to)); err != nil {
				t.Fatal(err)
			}
			a.flush()
			for range 3 {
				b.apply()
				b.rescan()
			}
			b.flush()
			b.looksLike("work/proj", was)
			cmd.end("work/proj")
			r.settleAll()
			same(t, "", a, b)
			names := func(d *device) []string {
				return slices.DeleteFunc(slices.Sorted(maps.Keys(d.looks(""))), func(p string) bool { return strings.Contains(p, "/hooks") })
			}
			if ours, theirs := names(b), names(a); !slices.Equal(ours, theirs) {
				t.Errorf("after the end there are\n  %q here and\n  %q elsewhere", ours, theirs)
			}
			if names := b.names(""); to != "" && !slices.Contains(names, to) || slices.Contains(names, "work") {
				t.Errorf("after the end there are %q", names)
			}
			if to != "" {
				b.mustRead(to+"/proj/a.py", "one\n")
				b.mustRead(to+"/notes.txt", "notes\n")
				b.gitIn(to+"/proj", "fsck", "--strict")
			}
		})
	}
}

// The owner deletes a file of rules elsewhere. The computer on which the command ran asks nobody about it.
func TestADeletedRuleFileNeedsNoReviewAfterTheEnd(t *testing.T) {
	t.Parallel()
	r, a, b, cmd := jobPair(t, contract.DeviceLaptop)
	a.write("proj/.gitignore", "*.log\n")
	a.write("proj/a.py", "one\n")
	r.settle()
	cmd.begin("proj")
	a.remove("proj/.gitignore")
	a.flush()
	b.apply()
	b.waitsFor("proj/.gitignore")
	cmd.end("proj")
	b.apply()
	if all := b.s.Reviews(testNS); len(all) > 0 {
		t.Errorf("it asks for %+v", all)
	}
	r.settle()
	same(t, "", a, b)
	if b.exists("proj/.gitignore") {
		t.Error("the file is there still")
	}
}

// Every writer of the disk refuses a place that stands still, whoever calls it, and the door of git's own files is for one path.
func TestTheWritersOfTheDiskKnowWhatStandsStill(t *testing.T) {
	t.Parallel()
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	a.write("work/proj/a.py", "one\n")
	a.write("free/b.py", "one\n")
	r.settle()
	cmd.begin("work/proj")
	was := b.looks("work")
	b.onEngine(func(_ context.Context, e *engine) error {
		text := func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }
		st, err := e.fs.lstat("work/proj/a.py")
		if err != nil {
			return err
		}
		for what, write := range map[string]func() error{
			"writeFile": func() error {
				_, err := e.fs.writeFile("work/proj/a.py", false, 1, func(w io.Writer) error { return text(w) }, nil)
				return err
			},
			"writeSymlink":     func() error { _, err := e.fs.writeSymlink("work/proj/link", "a.py", nil); return err },
			"mkdir":            func() error { _, err := e.fs.mkdir("work/proj/new"); return err },
			"remove":           func() error { return e.fs.remove("work/proj/a.py", false) },
			"removeSame":       func() error { return e.fs.removeSame("work/proj/a.py", st) },
			"rename out":       func() error { return e.fs.rename("work/proj/a.py", "free/a.py") },
			"rename in":        func() error { return e.fs.rename("free/b.py", "work/proj/b.py") },
			"rename the above": func() error { return e.fs.rename("work", "free/work") },
		} {
			if err := write(); !errors.Is(err, errInUse) {
				t.Errorf("%s answers %v", what, err)
			}
		}
		return nil
	})
	b.looksLike("work", was)
	b.mustRead("free/b.py", "one\n")
}
