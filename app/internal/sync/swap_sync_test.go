//go:build darwin || linux

package sync

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A save in the very moment in which another computer's version, or its delete, takes the place of a file (state.md §5.4,
// D-701): it is kept, under its own name or as a conflict copy, whatever the program does to save.

// diskCall, while a test sets it, stands around each call of the disk that changes an entry. The variables are set once, before any
// engine runs, as fsTrace is.
var diskCall atomic.Pointer[func(call string, do func() error, names ...string) error]

func init() {
	around := func(call string, do func() error, names ...string) error {
		if fn := diskCall.Load(); fn != nil {
			return (*fn)(call, do, names...)
		}
		return do()
	}
	oldRemove, oldReplace, oldSwap, oldMove := removeEntry, replaceEntry, swapEntry, moveEntry
	removeEntry = func(d dirHandle, n string, dir bool) error {
		return around("remove", func() error { return oldRemove(d, n, dir) }, n)
	}
	replaceEntry = func(d dirHandle, from, to string) error {
		return around("replace", func() error { return oldReplace(d, from, to) }, from, to)
	}
	swapEntry = func(d dirHandle, a, b string) error {
		return around("swap", func() error { return oldSwap(d, a, b) }, a, b)
	}
	moveEntry = func(fd dirHandle, from string, td dirHandle, to string) error {
		return around("move", func() error { return oldMove(fd, from, td, to) }, from, to)
	}
}

// onDiskCalls sets diskCall until the test ends.
func onDiskCalls(t testing.TB, fn func(call string, do func() error, names ...string) error) {
	diskCall.Store(&fn)
	t.Cleanup(func() { diskCall.Store(nil) })
}

// atTheDisk calls look before and after each call of the disk that changes an entry, with the names it is about.
func atTheDisk(t testing.TB, look func(call string, after bool, names ...string)) {
	onDiskCalls(t, func(call string, do func() error, names ...string) error {
		look(call, false, names...)
		err := do()
		look(call, true, names...)
		return err
	})
}

// atTheLast runs save once, right before the first call of the disk that touches the entry name: after the last look at it.
func atTheLast(t *testing.T, name string, save func()) {
	var once gosync.Once
	atTheDisk(t, func(_ string, after bool, names ...string) {
		if !after && slices.Contains(names, name) {
			once.Do(save)
		}
	})
}

// textsOfBoth are the contents of the files in the folder rel of d, and those of the space.
func (d *device) textsOfBoth(rel string) (here, there []string) {
	d.t.Helper()
	for _, n := range d.names(rel) {
		if s, ok := d.read(joinPath(rel, n)); ok {
			here = append(here, s)
		}
	}
	for _, p := range d.c.remotePaths(rel) {
		if en := d.c.mustEntry(p); en.Kind == contract.EntryFile {
			there = append(there, d.c.remoteContent(p))
		}
	}
	return here, there
}

// bothKeep fails the test for each of these texts that is not in the folder rel of d and in the space, and for a temp file there.
func (d *device) bothKeep(rel string, texts ...string) {
	d.t.Helper()
	here, there := d.textsOfBoth(rel)
	for _, want := range texts {
		if !slices.Contains(here, want) || !slices.Contains(there, want) {
			d.t.Errorf("%q is gone: on the disk %q, in the space %q", want, here, there)
		}
	}
	d.noTemps(rel)
}

func (d *device) noTemps(rel string) {
	d.t.Helper()
	for _, n := range d.names(rel) {
		if IsTemp(n) {
			d.t.Errorf("%s was left behind", joinPath(rel, n))
		}
	}
}

// saveBeside saves as many programs do: into a file beside it, which then takes the name.
func (d *device) saveBeside(rel, text string) {
	if err := os.WriteFile(d.abs(rel+"~"), []byte(text), 0o644); err != nil {
		d.t.Error(err)
	}
	if err := os.Rename(d.abs(rel+"~"), d.abs(rel)); err != nil {
		d.t.Error(err)
	}
}

// swapped is a laptop with a.txt, and theirs makes another computer's version of it, or its delete.
func swapped(t *testing.T, opts ...deviceOption) (d *device, theirs func(del bool)) {
	c := newCluster(t)
	d = c.device("Alpha", contract.DeviceLaptop, append([]deviceOption{onlyFlushes}, opts...)...)
	d.write("a.txt", "first")
	d.write("keep.txt", "beside it")
	d.flush()
	return d, func(del bool) {
		ch := contract.Change{Op: contract.OpDelete, Path: "a.txt", Base: contract.BaseVersion(c.mustEntry("a.txt").Version)}
		if !del {
			ch = c.fileChange("a.txt", "theirs", ch.Base)
		}
		c.commitAs("dev_beta", "Beta", ch)
	}
}

func TestASaveInTheMomentOfAnotherVersion(t *testing.T) {
	const mine = "mine, of this moment"
	saves := []struct {
		name string
		save func(d *device)
	}{
		{"written in place", func(d *device) { d.write("a.txt", mine) }},
		{"by a rename", func(d *device) { d.saveBeside("a.txt", mine) }},
	}
	for _, s := range saves {
		for _, op := range []string{"a version", "a delete"} {
			t.Run(op+"/"+s.name, func(t *testing.T) {
				d, theirs := swapped(t)
				atTheLast(t, "a.txt", func() { s.save(d) })
				theirs(op == "a delete")
				d.apply()
				d.flush()
				d.rescan()
				d.bothKeep("", mine)
				if op == "a version" {
					d.mustRead("a.txt", "theirs")
				}
			})
		}
		t.Run("right after it/"+s.name, func(t *testing.T) {
			d, theirs := swapped(t)
			var once gosync.Once
			atTheDisk(t, func(call string, after bool, _ ...string) {
				if call == "swap" && after {
					once.Do(func() { s.save(d) })
				}
			})
			theirs(false)
			d.apply()
			d.flush()
			d.bothKeep("", mine)
			d.mustRead("a.txt", mine) // an ordinary edit of the version that came
			if cc := d.conflictCopies("", "a.txt"); len(cc) > 0 {
				t.Errorf("conflict copies %q", cc)
			}
		})
	}
}

// A program opened the file before the swap and writes into it after it. What came out stays for swapLook, for such a program, and is
// looked at only then.
func TestAWriteIntoTheFileThatCameOut(t *testing.T) {
	for _, writes := range []bool{true, false} {
		t.Run(fmt.Sprintf("writes=%v", writes), func(t *testing.T) {
			d, theirs := swapped(t)
			var f *os.File
			var out time.Time
			atTheDisk(t, func(call string, after bool, names ...string) {
				switch {
				case call == "swap" && !after:
					var err error
					if f, err = os.OpenFile(d.abs("a.txt"), os.O_WRONLY, 0); err != nil {
						t.Error(err)
					}
				case call == "swap":
					out = time.Now()
					if writes {
						_, _ = f.WriteString("mine, a little later")
					}
					f.Close()
				case call == "remove" && !after && isAside(names[0]) && !writes:
					if stood := time.Since(out); stood < swapLook {
						t.Errorf("what came out stood there for %v only", stood)
					}
				}
			})
			theirs(false)
			d.apply()
			d.flush()
			d.rescan()
			if out.IsZero() {
				t.Fatal("nothing was swapped")
			}
			if writes {
				d.bothKeep("", "mine, a little later")
			}
			d.noTemps("")
			d.mustRead("a.txt", "theirs")
		})
	}
}

// Another computer deletes a file, alone or with its folder, that a program here opened right before, and the program writes a moment
// after the file left its place. It stays for swapLook, for such a program, and what was written is back at its name.
func TestAWriteIntoTheFileThatGoes(t *testing.T) {
	for _, gone := range []string{"sub/a.txt", "sub"} {
		for _, writes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s goes/writes=%v", gone, writes), func(t *testing.T) {
				for try := 1; ; try++ {
					d, _ := swapped(t)
					d.write("sub/a.txt", "first")
					d.flush()
					var f *os.File
					var out time.Time
					var written atomic.Bool
					late := false
					atTheDisk(t, func(call string, after bool, names ...string) {
						switch {
						case call == "move" && names[0] == "a.txt" && !after:
							var err error
							if f, err = os.OpenFile(d.abs("sub/a.txt"), os.O_WRONLY, 0); err != nil {
								t.Error(err)
							}
						case call == "move" && names[0] == "a.txt":
							out = time.Now()
							go func(f *os.File) {
								defer f.Close()
								if time.Sleep(swapLook / 5); writes { // the first look at it is over
									_, _ = f.WriteString("mine, a little later")
									written.Store(true)
								}
							}(f)
						case call == "remove" && !after && isAside(names[0]):
							late = late || writes && !written.Load()
							if stood := time.Since(out); stood < swapLook {
								t.Errorf("what went stood there for %v only", stood)
							}
						}
					})
					d.c.commitAs("dev_beta", "Beta", contract.Delete(gone, contract.BaseVersion(d.c.mustEntry(gone).Version), gone == "sub"))
					d.apply()
					d.flush()
					d.rescan()
					diskCall.Store(nil)
					switch {
					case out.IsZero():
						t.Fatal("nothing went")
					case late && !t.Failed() && try < 20:
						continue // this machine was slower than swapLook
					case writes:
						d.bothKeep("sub", "mine, a little later")
						d.mustRead("sub/a.txt", "mine, a little later")
					case d.exists(gone):
						t.Errorf("%s is there", gone)
					}
					if d.exists("sub") {
						d.noTemps("sub")
					}
					return
				}
			})
		}
	}
}

// The files of a big delete wait together for that look, and not one after the other. Their folder goes too.
func TestManyFilesGoTogether(t *testing.T) {
	d, _ := swapped(t)
	const n = 120
	for i := range n {
		d.write(fmt.Sprintf("sub/deep/f%d.txt", i), "text")
	}
	d.flush()
	out, most := 0, 0
	atTheDisk(t, func(call string, after bool, names ...string) {
		switch {
		case call == "move" && after && isAside(names[1]):
			out++
			most = max(most, out)
		case call == "remove" && after && isAside(names[0]):
			out--
		}
	})
	d.c.commitAs("dev_beta", "Beta", contract.Delete("sub", contract.BaseVersion(d.c.mustEntry("sub").Version), true))
	d.apply()
	if out != 0 || most < 2 {
		t.Errorf("%d are out still, and at most %d were at once", out, most)
	}
	if d.exists("sub") {
		t.Errorf("sub is there, with %q", d.names("sub"))
	}
	d.flush()
	d.noTemps("")
}

func (d *device) reads(rel, text string) bool { got, _ := d.read(rel); return got == text }

// A program that saves all the time saves before each step of one replacement, and after it. What each of these saves replaced
// itself is its own matter: what our calls took out of the place is kept.
func TestFourSavesInOneReplacement(t *testing.T) {
	d, theirs := swapped(t)
	n := 0
	var last string
	var out []string // what stood at the place when a call of ours took it
	atTheDisk(t, func(call string, after bool, names ...string) {
		if n == 4 {
			return
		}
		if call == "swap" && after {
			if text, ok := d.read(names[0]); ok {
				out = append(out, text)
			}
		}
		n++
		last = fmt.Sprintf("mine %d", n)
		d.saveBeside("a.txt", last)
	})
	theirs(false)
	d.apply()
	if n != 4 {
		t.Fatalf("%d saves", n)
	}
	d.flush()
	d.rescan()
	d.bothKeep("", append(out, last)...)
	d.mustRead("a.txt", last)
	if len(out) != 1 || out[0] != "mine 3" {
		t.Errorf("the swap took out %q", out)
	}
}

// A second save right after a delete was called off, and one that has the place before the first one is back.
func TestASaveInTheMomentOfADelete(t *testing.T) {
	d, theirs := swapped(t)
	moves := 0
	atTheDisk(t, func(call string, after bool, names ...string) {
		if call == "move" && names[0] == "a.txt" && moves == 0 {
			if moves = 1; after {
				t.Error("nothing was called before")
			}
			d.saveBeside("a.txt", "mine 1")
		} else if call == "move" && names[0] == "a.txt" && after && moves == 1 {
			moves = 2
			d.write("a.txt", "mine 2")
		}
	})
	theirs(true)
	d.apply()
	d.flush()
	d.rescan()
	if moves != 2 {
		t.Fatalf("%d saves", moves)
	}
	d.bothKeep("", "mine 1", "mine 2")
	d.mustRead("a.txt", "mine 2")
}

func TestANewFileInTheMomentOfAnother(t *testing.T) {
	d, _ := swapped(t)
	atTheLast(t, "new.txt", func() { d.write("new.txt", "mine") })
	d.c.commitAs("dev_beta", "Beta", d.c.fileChange("new.txt", "theirs", contract.BaseAbsent()))
	d.apply()
	d.flush()
	d.rescan()
	d.bothKeep("", "mine", "theirs")
	d.mustRead("new.txt", "theirs")
}

// What came to the place is a folder with work in it, or a symlink. Neither is removed.
func TestAnotherKindInTheMomentOfAVersion(t *testing.T) {
	t.Run("a folder", func(t *testing.T) {
		d, theirs := swapped(t)
		atTheLast(t, "a.txt", func() { d.remove("a.txt"); d.write("a.txt/in.txt", "mine") })
		theirs(false)
		d.apply()
		d.flush()
		d.rescan()
		d.mustRead("a.txt", "theirs")
		cc := d.conflictCopies("", "a.txt")
		if len(cc) != 1 {
			t.Fatalf("conflict copies %q of %q", cc, d.names(""))
		}
		d.mustRead(cc[0]+"/in.txt", "mine")
		if got := d.c.remoteContent(cc[0] + "/in.txt"); got != "mine" {
			t.Errorf("the space has %q", got)
		}
		d.noTemps("")
	})
	t.Run("a symlink", func(t *testing.T) {
		d, theirs := swapped(t)
		atTheLast(t, "a.txt", func() { d.remove("a.txt"); d.symlink("a.txt", "keep.txt") })
		theirs(false)
		d.apply()
		d.flush()
		d.rescan()
		cc := d.conflictCopies("", "a.txt")
		if len(cc) != 1 {
			t.Fatalf("conflict copies %q of %q", cc, d.names(""))
		}
		if target, err := os.Readlink(d.abs(cc[0])); err != nil || target != "keep.txt" {
			t.Errorf("the copy is %q, %v", target, err)
		}
		d.noTemps("")
	})
	t.Run("a symlink for a symlink", func(t *testing.T) {
		d, _ := swapped(t)
		d.symlink("link", "a.txt")
		d.flush()
		atTheLast(t, "link", func() { d.remove("link"); d.symlink("link", "mine.txt") })
		d.c.commitAs("dev_beta", "Beta", contract.PutSymlink("link", contract.BaseVersion(d.c.mustEntry("link").Version), "keep.txt", 1))
		d.apply()
		d.flush()
		d.rescan()
		var targets []string
		for _, n := range append(d.conflictCopies("", "link"), "link") {
			target, _ := os.Readlink(d.abs(n))
			targets = append(targets, target)
		}
		if !slices.Equal(targets, []string{"mine.txt", "keep.txt"}) {
			t.Errorf("the links lead to %q", targets)
		}
		d.noTemps("")
	})
}

// Files of git, and those that no scan looks after, are written as before: no entry is left aside there.
func TestWhereNothingIsSwapped(t *testing.T) {
	var swaps atomic.Int32
	atTheDisk(t, func(call string, after bool, names ...string) {
		if call == "swap" || slices.ContainsFunc(names, isAside) {
			swaps.Add(1)
		}
	})
	d, two := repoOnTwo(t)
	swaps.Store(0)
	two.gitIn("app", "commit", "-q", "--allow-empty", "-m", "two") // no file of the work tree changes
	id := two.gitIn("app", "rev-parse", "HEAD")
	two.flush()
	d.apply()
	d.mustRead(refMain, id+"\n")
	if d.exists(mainLock) {
		t.Error("git's lock is still there")
	}
	dir := t.TempDir()
	cd, err := OpenConfinedDir(dir, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cd.Close()
	if err := cd.WriteFile("s.json", []byte("one"), false); err != nil {
		t.Fatal(err)
	}
	was, err := cd.Lstat("s.json")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := cd.WriteFileOver("s.json", []byte("two"), false, was); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if n := swaps.Load(); n > 0 {
		t.Errorf("%d calls were about a swap", n)
	}
}

// A disk that cannot swap two names, or that gives an entry another inode when it is renamed, goes on as before, and is asked once.
func TestASwapOnADiskWithoutOne(t *testing.T) {
	for _, how := range []string{"no call", "another inode"} {
		t.Run(how, func(t *testing.T) {
			d, theirs := swapped(t)
			asked := 0
			onDiskCalls(t, func(call string, do func() error, names ...string) error {
				if call == "swap" {
					asked++
					return syscall.ENOTSUP
				}
				if err := do(); err != nil || call != "move" || how != "another inode" {
					return err
				}
				to := d.abs(names[1])
				was, err := os.Stat(to)
				text, rerr := os.ReadFile(to)
				return errors.Join(err, rerr, os.WriteFile(to+"~", text, 0o644), os.Chtimes(to+"~", was.ModTime(), was.ModTime()), os.Rename(to+"~", to))
			})
			for range 3 {
				theirs(false)
				d.apply()
				d.mustRead("a.txt", "theirs")
				d.write("a.txt", "next")
				d.flush()
			}
			theirs(true)
			d.apply()
			d.rescan()
			if d.exists("a.txt") {
				d.apply()
				d.rescan()
			}
			if want := map[string]int{"no call": 1}[how]; asked != want {
				t.Errorf("the disk was asked %d times", asked)
			}
			if got := d.names(""); !slices.Equal(got, []string{"keep.txt"}) {
				t.Errorf("the folder has %q", got)
			}
		})
	}
}

// A swap that fails leaves the file and nothing else. One whose file is gone in that moment is decided again.
func TestASwapThatFails(t *testing.T) {
	d, theirs := swapped(t)
	onDiskCalls(t, func(call string, do func() error, _ ...string) error {
		if call == "swap" {
			return syscall.EIO
		}
		return do()
	})
	theirs(false)
	d.apply()
	d.mustRead("a.txt", "first")
	d.noTemps("")
	diskCall.Store(nil)
	d.rescan()
	d.apply()
	d.mustRead("a.txt", "theirs")

	d.write("a.txt", "second")
	d.flush()
	var once gosync.Once
	atTheDisk(t, func(call string, after bool, _ ...string) {
		if call == "swap" && !after {
			once.Do(func() {
				if err := os.Rename(d.abs("a.txt"), d.abs("a.txt.bak")); err != nil {
					t.Error(err)
				}
			})
		}
	})
	theirs(false)
	d.apply()
	d.mustRead("a.txt", "theirs")
	d.mustRead("a.txt.bak", "second")
	d.noTemps("")
}

// A name that has no room for the marks is cut, and what was saved becomes a conflict copy with the file's extension.
func TestAnAsideOfALongName(t *testing.T) {
	d, _ := swapped(t)
	long := strings.Repeat("é", 120) + ".md"
	d.write(long, "first")
	d.flush()
	atTheLast(t, long, func() { d.write(long, "mine") })
	d.c.commitAs("dev_beta", "Beta", d.c.fileChange(long, "theirs", contract.BaseVersion(d.c.mustEntry(long).Version)))
	d.apply()
	d.flush()
	d.rescan()
	d.bothKeep("", "mine", "theirs")
	d.mustRead(long, "theirs")
	if !slices.ContainsFunc(d.names(""), func(n string) bool {
		return strings.Contains(n, " (conflict from Alpha ") && strings.HasSuffix(n, ".md")
	}) {
		t.Errorf("no conflict copy with the extension: %q", d.names(""))
	}
}

// The name of an entry that is aside says whose it is and has room on the disk. It ends as no file of the project does, so that a tool
// that runs every *.test.ts in the folder leaves it alone.
func TestTheNameOfAnAside(t *testing.T) {
	looked := mark(localStat{Size: 1})
	for _, name := range []string{"a", "a.test.ts", "a.txt~", ".env", strings.Repeat("x", asideNameMax-3) + ".ts", strings.Repeat("é", 120) + ".md",
		strings.Repeat("x", asideNameMax), strings.Repeat("x", asideNameMax+1), "a." + strings.Repeat("y", 250), strings.Repeat("字", 85)} {
		aside := asideName(noMark, looked, name)
		in, out, own, cut, ok := parseAside(aside)
		if len(aside) > contract.SegmentMaxBytes || !isAside(aside) || !ok || in != noMark || out != looked || own != name && (!cut || len(name) <= asideNameMax) {
			t.Errorf("%q: %q reads as %q %q %q %v %v", name, aside, in, out, own, cut, ok)
		}
		if _, ext := splitExt(name); ext != "" && strings.HasSuffix(aside, ext) {
			t.Errorf("%q ends as a file of the project does", aside)
		}
	}
}

// What a scan does with an entry that it finds aside, by its marks and by what stands at its place.
func TestWhatASwapLeftIsSettled(t *testing.T) {
	const other = "aaaaaaaaaaaa"
	d, _ := swapped(t)
	d.write("same.txt", "the same")
	d.write("taken.txt", "theirs")
	d.write("sub/.gitignore", "secret.txt\n")
	d.write("sub/secret.txt", "stays here")
	d.write(".claude/settings.json", "{}")
	d.rescan()
	// A swap moves a whole file to such a name. A file written there could be met by a look while it is still empty.
	left := func(dir, name, text string) {
		whole := filepath.Join(t.TempDir(), "whole")
		if err := os.WriteFile(whole, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(whole, d.abs(dir+asideName(noMark, other, name))); err != nil {
			t.Fatal(err)
		}
	}
	left("", "back.txt", "nothing has its place")
	left("", "same.txt", "the same")
	left("", "taken.txt", "mine")
	left("sub/", ".gitignore", "secret.txt\nbuild\n")
	secret := `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-0000000000000000000000000000"}}`
	left(".claude/", "settings.json", secret)
	d.write(asidePrefix+"of somebody else", "not ours")
	for n, brought := range map[string]bool{"new.txt": true, "old.txt": false} { // by its own mark
		d.write("tmp", n)
		st, err := d.lstat("tmp")
		if err != nil {
			t.Fatal(err)
		}
		in, out := other, mark(st)
		if brought {
			in, out = out, in
		}
		if err := os.Rename(d.abs("tmp"), d.abs(asideName(in, out, n))); err != nil {
			t.Fatal(err)
		}
	}
	d.rescan()
	d.flush()
	d.mustRead("back.txt", "nothing has its place")
	d.mustRead("taken.txt", "theirs")
	d.mustRead("sub/.gitignore", "secret.txt\n")
	want := map[string]int{"same.txt": 0, "taken.txt": 1}
	for n, k := range want {
		if cc := d.conflictCopies("", n); len(cc) != k {
			t.Errorf("%s has the copies %q", n, cc)
		}
	}
	d.bothKeep("sub", "secret.txt\nbuild\n")
	here, there := d.textsOfBoth(".claude")
	if !slices.Contains(here, secret) || slices.Contains(there, secret) {
		t.Errorf("the settings with a key: here %q, in the space %q", here, there)
	}
	d.c.noEntry("sub/secret.txt")
	for _, n := range d.names("") {
		if n == "new.txt" || n == "old.txt" || IsTemp(n) && n != asidePrefix+"of somebody else" {
			t.Errorf("%s is there", n)
		}
	}
}

// lstat is the stat of rel as the syncer has it.
func (d *device) lstat(rel string) (localStat, error) {
	fs, err := openRoot(d.root, false)
	if err != nil {
		return localStat{}, err
	}
	defer fs.Close()
	return fs.lstat(rel)
}

// Another computer deletes the folder in which a person's text still lies aside.
func TestAFolderDeletedElsewhereKeepsAnAside(t *testing.T) {
	d, _ := swapped(t)
	d.write("sub/a.txt", "first")
	d.flush()
	d.write("sub/"+asideName(noMark, "aaaaaaaaaaaa", "a.txt"), "mine")
	d.c.commitAs("dev_beta", "Beta", contract.Delete("sub", contract.BaseVersion(d.c.mustEntry("sub").Version), true))
	d.apply()
	d.flush()
	d.rescan()
	d.bothKeep("sub", "mine")
	if here, _ := d.textsOfBoth("sub"); !slices.Equal(here, []string{"mine"}) {
		t.Errorf("sub has %q", here)
	}
}

// TestHelperDiesInASwap is no test: it is the program that puts "theirs" at a.txt in the folder of the variable, or removes it, and
// is killed at the step that the variable names.
func TestHelperDiesInASwap(t *testing.T) {
	how := strings.Split(os.Getenv("LUNAFOLD_TEST_SWAP"), "|") // the folder, the op, the call, before or after, whether a person saves
	if len(how) != 5 {
		t.Skip("only as a program of its own")
	}
	fs, err := openRoot(how[0], false)
	if err != nil {
		t.Fatal(err)
	}
	fs.swaps = true
	a := fs.root + "/a.txt"
	first := true
	atTheDisk(t, func(call string, after bool, names ...string) {
		if !after && first {
			if first = false; how[4] == "true" {
				if err := os.WriteFile(a, []byte("mine"), 0o644); err != nil {
					t.Error(err)
				}
			}
		}
		if call == how[2] && after == (how[3] == "after") {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	})
	cur, err := fs.lstat("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if how[1] == "delete" {
		err = fs.removeSame("a.txt", cur)
	} else {
		_, err = fs.writeFile("a.txt", false, 0, writeString("theirs"), func(now localStat) error {
			if !unchanged(now, cur) {
				return errLocalChanged
			}
			return nil
		})
		fs.leftAside("a.txt") // as after each page of files
	}
	t.Fatalf("it was not killed: %v", err)
}

// A kill after each step of a replacement or a delete, with a save in that moment and without one: after the next start every text is at
// its path or in a conflict copy, a whole version stands at the path, and nothing is left beside it.
func TestAKillInTheMomentOfASwap(t *testing.T) {
	for _, k := range []struct {
		op, call, when string
		saved          bool
	}{
		{"version", "move", "before", false}, {"version", "move", "before", true}, // only the temp file is there
		{"version", "swap", "before", false}, {"version", "swap", "before", true},
		{"version", "swap", "after", false}, {"version", "swap", "after", true},
		{"version", "remove", "before", false}, {"version", "remove", "after", false},
		{"delete", "move", "after", false}, {"delete", "move", "after", true},
		{"delete", "remove", "after", false},
	} {
		t.Run(fmt.Sprintf("%s/%s %s/saved=%v", k.op, k.when, k.call, k.saved), func(t *testing.T) {
			d, theirs := swapped(t)
			d.stop()
			theirs(k.op == "delete")
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperDiesInASwap$")
			cmd.Env = append(os.Environ(), "LUNAFOLD_TEST_SWAP="+strings.Join([]string{d.root, k.op, k.call, k.when, fmt.Sprint(k.saved)}, "|"))
			var ended *exec.ExitError
			if out, err := cmd.CombinedOutput(); !errors.As(err, &ended) || ended.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("the helper was not killed: %v %s", err, out)
			}
			d.start()
			d.apply()
			d.flush()
			d.rescan()
			cc := d.conflictCopies("", "a.txt")
			switch {
			case k.saved:
				d.bothKeep("", "mine")
			case len(cc) > 0:
				t.Errorf("nobody saved, and there is %q", cc)
			}
			switch {
			case k.op == "version":
				d.mustRead("a.txt", "theirs")
			case !k.saved && d.exists("a.txt"):
				t.Error("the deleted file is there")
			}
			d.noTemps("")
		})
	}
}

// Two computers change one file while a program on the first saves it without a pause. The last text is on both, and each text that a
// version took out of its place is in the hub: it went up before, or as a conflict copy.
func TestAProgramThatSavesWithoutAPause(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop, onlyFlushes)
	a.write("a.txt", "first")
	a.flush()
	b.apply()
	var mu gosync.Mutex
	var out []string
	atTheDisk(t, func(call string, after bool, names ...string) {
		var from string // the name that what stood at a.txt has now
		switch {
		case !after || call != "swap" && call != "move":
			return
		case call == "swap" && names[1] == "a.txt":
			from = names[0]
		case names[0] == "a.txt":
			from = names[1]
		default:
			return
		}
		for _, d := range []*device{a, b} {
			if text, ok := d.read(from); ok {
				mu.Lock()
				out = append(out, text)
				mu.Unlock()
			}
		}
	})
	var stop atomic.Bool
	last := make(chan string, 1)
	go func() {
		text := ""
		for i := 0; !stop.Load(); i++ {
			text = fmt.Sprintf("mine %d", i)
			a.saveBeside("a.txt", text)
		}
		last <- text
	}()
	for end, i := time.Now().Add(savingFor), 0; time.Now().Before(end); i++ {
		b.apply()
		b.write("a.txt", fmt.Sprintf("theirs %d", i))
		b.flush()
		a.apply()
	}
	stop.Store(true)
	text := <-last
	for range 3 {
		a.flush()
		b.flush()
		a.apply()
		b.apply()
	}
	a.bothKeep("", text)
	b.bothKeep("", text)
	mu.Lock()
	defer mu.Unlock()
	lost := 0
	for _, s := range out {
		if _, ok := c.base.Blob(digestBytes([]byte(s)).Chunks[0].SHA256); !ok {
			lost++
		}
	}
	if lost > 0 || len(out) < 10 {
		t.Errorf("%d of %d texts that a version took out of their place are gone", lost, len(out))
	}
	t.Logf("%d texts were taken out, %d conflict copies", len(out), len(a.conflictCopies("", "a.txt")))
}

// savingFor is how long that program saves.
const savingFor = 6 * time.Second
