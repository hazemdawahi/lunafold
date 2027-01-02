package values

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// sent reports whether the hub has the names of a file from this computer.
func (d *desk) sent(rel string) bool {
	return slices.ContainsFunc(d.hub.files, func(f contract.ValuesFile) bool {
		return f.Root+"/"+f.Name == rel && len(f.Names) > 0 && f.By == d.DeviceID
	})
}

// during runs f once, when the hub is asked for what it has: the look has read the folders by then.
func (d *desk) during(f func()) { d.at("values", f) }

// at runs f once, right before the hub is asked that.
func (d *desk) at(call string, f func()) {
	d.hub.before = func(is string) error {
		if is == call {
			d.hub.before = nil
			f()
		}
		return nil
	}
}

// touch gives a file or a folder a time, counted from now on the clock.
func (d *desk) touch(t *testing.T, rel string, at time.Duration) {
	t.Helper()
	when := d.clock.Now().Add(at)
	if err := os.Chtimes(filepath.Join(d.space, rel), when, when); err != nil {
		t.Fatal(err)
	}
}

func (d *desk) move(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(filepath.Join(d.space, from), filepath.Join(d.space, to)); err != nil {
		t.Fatal(err)
	}
}

// repository makes the project shop a repository that git knows, with these files in it.
func (d *desk) repository(t *testing.T, files ...string) (git func(args ...string)) {
	t.Helper()
	d.remove(t, "shop/.git")
	home := t.TempDir()
	git = func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir, cmd.Env = filepath.Join(d.space, "shop"), append(os.Environ(), "HOME="+home, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git(append([]string{"add", "-f"}, files...)...)
	git("commit", "-q", "-m", "one")
	return git
}

const searchTicks = contract.ValuesSearchIntervalMs / contract.ValuesLookIntervalMs

// A file without a value goes while a look runs: nothing was noted of it, and the next tick asks for it.
func TestAStubThatGoesDuringALook(t *testing.T) {
	for _, c := range []struct{ name, stub string }{{"in a folder below", "shop/api/.env"}, {"in the project's own folder", "shop/.env.local"}} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.projects = []contract.Project{listed("app"), listed("shop")}
			d.edit(t, "app/.env", "KEY=s3cret-one\n")
			d.write(t, "shop/readme", "x")
			d.ticks(t, 4)
			if c.stub == "shop/api/.env" {
				d.settled(t, c.stub, "API_KEY=\n")
			} else {
				ready := d.ready
				d.ready = func(file string, read *envfile.Found) bool { // the look is at the project before this one
					d.ready = ready
					d.settled(t, c.stub, "API_KEY=\n")
					return ready(file, read)
				}
			}
			d.during(func() { d.remove(t, c.stub) })
			d.welcome(t)
			d.ticks(t, 4)
			d.hub.calls = nil
			d.ticks(t, 20)
			d.asked(t, "at rest")
		})
	}
}

// What stays here is put right while a look runs, as the status asks for. It goes, and the line goes with it.
func TestAFileThatIsPutRightDuringALook(t *testing.T) {
	for _, c := range []string{"link", "text", "gone"} {
		t.Run(c, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			env := filepath.Join(d.space, "shop/.env")
			d.settled(t, "real.txt", "KEY=s3cret-one\n")
			d.write(t, "shop/readme", "x")
			if c != "link" {
				d.settled(t, "shop/.env", "K\x00E\x00Y\x00=\x00")
			} else if !symlink(t, filepath.Join(d.space, "real.txt"), env) {
				t.Skip("no links here")
			}
			d.ticks(t, 4)
			d.during(func() {
				d.remove(t, "shop/.env")
				if c != "gone" {
					d.edit(t, "shop/.env", "KEY=s3cret-one\n")
				}
			})
			d.welcome(t)
			d.ticks(t, 4)
			if d.sent("shop/.env") != (c != "gone") {
				t.Errorf("the hub has it: %v", d.sent("shop/.env"))
			}
			d.says(t, "a minute later", "")
		})
	}
}

// The first environment file of a folder further down, or of a repository that was cloned there, changes no time that the ticks ask for.
func TestTheFirstFileOfAFolderFurtherDown(t *testing.T) {
	for _, c := range []struct{ name, file string }{{"a folder", "shop/apps/web/.env"}, {"a repository", "shop/vendor/lib/.env"}} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			d.settled(t, "shop/apps/web/.env.example", "KEY=\n")
			d.settled(t, "shop/vendor/readme", "x")
			d.welcome(t)
			d.ticks(t, 4)
			d.hub.calls = nil
			d.ticks(t, 4*searchTicks)
			d.asked(t, "two hours at rest")
			d.edit(t, c.file, "KEY=s3cret-two\n")
			if c.name == "a repository" {
				d.write(t, "shop/vendor/lib/.git/HEAD", "x")
			}
			d.ticks(t, searchTicks+2)
			if !d.sent(c.file) {
				t.Errorf("the hub does not have %s", c.file)
			}
			d.hub.calls = nil
			d.ticks(t, 4*searchTicks)
			d.asked(t, "at rest again")
		})
	}
}

// The way out that the status names for a file that git tracks. Other work with git asks the hub nothing.
func TestAFileThatGitLetsGo(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	git := d.repository(t, ".env")
	d.ticks(t, 1)
	d.welcome(t)
	d.ticks(t, 4)
	d.says(t, "while git tracks it", "The values of shop/.env stay on this computer, "+stayWords[envfile.WhyTracked])
	d.hub.calls = nil
	d.write(t, "shop/main.go", "x")
	git("add", "main.go")
	git("commit", "-q", "-m", "two")
	d.ticks(t, 4)
	d.asked(t, "after another commit")
	git("rm", "-q", "--cached", ".env")
	d.ticks(t, 4)
	if !d.sent("shop/.env") {
		t.Error("the hub does not have it a minute after git rm --cached")
	}
	d.says(t, "a minute after git rm --cached", "")
	d.hub.calls = nil
	d.ticks(t, 2*searchTicks)
	d.asked(t, "at rest")
}

// A rule that no longer names a file: the rule file is gone, which its folder's time tells, or somebody edited it in its place.
func TestARuleThatLetsAFileGo(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(t *testing.T, d *desk)
		in   int // ticks
	}{
		{"gone", func(t *testing.T, d *desk) {
			d.remove(t, "shop/.lunafoldignore")
			d.touch(t, "shop", -2*time.Hour) // it did not change just now
		}, 2},
		{"edited", func(t *testing.T, d *desk) { d.write(t, "shop/.lunafoldignore", "dist/\n") }, searchTicks + 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			d.settled(t, "shop/.env.local", "KEY=s3cret-two\n")
			d.settled(t, "shop/.lunafoldignore", ".env.local\n")
			d.touch(t, "shop", -time.Hour)
			d.welcome(t)
			d.ticks(t, 4)
			if d.sent("shop/.env.local") {
				t.Fatal("a file that a rule leaves out went")
			}
			d.hub.calls = nil
			c.do(t, d)
			d.ticks(t, c.in)
			if !d.sent("shop/.env.local") {
				t.Errorf("the hub does not have shop/.env.local; it was asked %q", d.hub.calls)
			}
			d.hub.calls = nil
			d.ticks(t, 2*searchTicks)
			d.asked(t, "at rest")
		})
	}
}

// While the rules cannot be read nobody knows what stays here, and an edit that did not go waits.
func TestTheLineWhileARuleFileCannotBeRead(t *testing.T) {
	if os.Geteuid() <= 0 {
		t.Skip("a mode keeps nobody from reading here")
	}
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "shop/.lunafoldignore", "dist/\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.says(t, "at rest", "")
	rules := filepath.Join(d.space, "shop/.lunafoldignore")
	if err := os.Chmod(rules, 0); err != nil {
		t.Fatal(err)
	}
	d.edit(t, "shop/.env", "KEY=s3cret-2\n")
	d.ticks(t, 4)
	d.says(t, "the look could not read the rules", shopWaits)
	if err := os.Chmod(rules, 0o600); err != nil {
		t.Fatal(err)
	}
	d.ticks(t, searchTicks)
	d.says(t, "readable again", "")
}

// A program writes a file that a rule leaves out again and again, also while a look runs: it never waits to go up.
func TestALeftOutFileThatIsWrittenAgainAndAgain(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.edit(t, "shop/.env.local", "KEY=s3cret-two\n")
	d.settled(t, "shop/.lunafoldignore", ".env.local\n")
	d.ticks(t, 2)
	d.during(func() { d.clock.Advance(time.Second); d.edit(t, "shop/.env.local", "KEY=s3cret-0\n") })
	d.welcome(t)
	for i := range 20 {
		d.clock.Advance(contract.ValuesLookIntervalMs * time.Millisecond)
		d.edit(t, "shop/.env.local", fmt.Sprintf("KEY=s3cret-%d\n", i))
		d.w.tick(t.Context())
		d.says(t, fmt.Sprint("after write ", i), "")
	}
}

// The line begins with the edit, also for a file that lay there without a value when the computer started.
func TestTheLineOfAStubThatGetsItsValue(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env.local", "KEY=s3cret-one\n")
	d.settled(t, "shop/.env", "KEY=\n")
	d.welcome(t)
	d.ticks(t, 4)
	d.edit(t, "shop/.env", "KEY=s3cret-two\n")
	d.says(t, "right after the edit", shopWaits)
	d.ticks(t, 4)
	d.says(t, "after it went", "")
}

// A project becomes private while a look is on its way. From then on nothing of it goes: no values, no names, no word about a file.
func TestAProjectThatBecomesPrivateDuringALook(t *testing.T) {
	for _, c := range []struct {
		name, at string
		with     func(t *testing.T, d, other *desk)
		want     []string
	}{
		{"its file", "values", func(t *testing.T, d, _ *desk) { d.settled(t, "shop/.env", "KEY=s3cret-one\n") }, []string{"projects", "values"}},
		{"between two requests", "put shop/.env", func(t *testing.T, d, _ *desk) {
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			for i := range contract.ValueCopiesPerRequestMax {
				newServer(t, d.hub.hub, fmt.Sprint("dev_box", i))
			}
			d.hub.allow("*", "*")
		}, []string{"projects", "values", "put shop/.env"}},
		{"a file that stays here", "values", func(t *testing.T, d, _ *desk) { d.settled(t, "shop/.env", "K\x00E\x00Y\x00=\x00") }, []string{"projects", "values"}},
		{"a file of another computer", "values", func(t *testing.T, d, other *desk) {
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			other.settled(t, "shop/.env", "KEY=s3cret-one\n")
			other.welcome(t)
		}, []string{"projects", "values"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := newHome(t)
			d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
			kept := &fakes.Kept{}
			d.w.Spaces = keptIn(d.space, kept)
			c.with(t, d, other)
			d.w.take = false
			d.at(c.at, func() { kept.Set("shop", contract.KeepKept) })
			d.w.look(t.Context())
			d.asked(t, "the look", c.want...)
			d.welcome(t)
			d.says(t, "the next look", "")
		})
	}
}

// A clone or an archive from an older Mac brings names in the other form of Unicode, and Linux and Windows open only the form that the
// disk has. The file goes, and one of another computer comes into the same folder.
func TestAFolderInTheOtherFormOfUnicode(t *testing.T) {
	for _, c := range []struct{ name, root, disk, file string }{
		{"a folder below", "shop", "shop/Cafe\u0301/.env", "shop/Caf\u00e9/.env"}, {"the project", "Caf\u00e9", "Cafe\u0301/.env", "Caf\u00e9/.env"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := newHome(t)
			d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
			d.projects = []contract.Project{listed(c.root)}
			other.projects = d.projects
			d.settled(t, c.disk, "KEY=s3cret-one\n")
			d.write(t, strings.Split(c.disk, "/")[0]+"/.git/HEAD", "x")
			other.write(t, c.root+"/.git/HEAD", "x")
			other.write(t, filepath.Dir(c.file)+"/readme", "x")
			d.welcome(t)
			d.ticks(t, 4)
			d.says(t, "after the first look", "")
			if !d.sent(c.file) {
				t.Errorf("the hub does not have it: %q", d.hub.calls)
			}
			d.hub.calls = nil
			d.ticks(t, 2*searchTicks)
			d.asked(t, "an hour at rest")
			d.edit(t, c.disk, "KEY=s3cret-two\n")
			d.says(t, "right after an edit", "The values of "+c.file+" wait to go up.")
			d.ticks(t, 4)
			d.says(t, "after it went", "")

			other.welcome(t)
			other.has(t, "what came", c.file, "KEY=s3cret-two\n")
			other.settled(t, c.file+".local", "NEW=s3cret-new\n")
			other.welcome(t)
			d.welcome(t)
			d.has(t, "what came back", c.disk+".local", "NEW=s3cret-new\n")
			list, err := os.ReadDir(filepath.Join(d.space, filepath.Dir(filepath.Dir(c.disk))))
			if err != nil {
				t.Fatal(err)
			}
			if n := slices.IndexFunc(list, func(e os.DirEntry) bool { return e.Name() == "Caf\u00e9" }); n >= 0 {
				t.Errorf("a second folder came beside the one that was there: %v", list)
			}
		})
	}
}

// A fault in a look, or in a look at the disk, ends that one and nothing else: the daemon goes on, the status says it, and after a pause the
// next look does what was left.
func TestAFaultInALookEndsNothingElse(t *testing.T) {
	for _, where := range []string{"look", "changed"} {
		t.Run(where, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			projects, faults := d.w.Projects, 1
			d.w.Projects = func(ctx context.Context) ([]contract.Project, error) {
				if faults > 0 && where == "look" {
					faults--
					var none map[string]int
					none["s3cret"]++
				}
				return projects(ctx)
			}
			if where == "changed" {
				// A write into no map, and no pointer to nothing: Windows hands a wrong access to memory over on the goroutine's own small stack,
				// and on a processor with many registers Go ends the program there.
				d.w.files, d.w.folders = nil, map[string]*folder{filepath.Join(d.space, "shop"): {}}
			}
			ctx, stop := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { d.w.Run(ctx); close(done) }()
			if _, err := d.w.Bring(ctx); err != errFault {
				t.Errorf("bring says %v", err)
			}
			for begin := time.Now(); ; time.Sleep(5 * time.Millisecond) {
				if lines := d.w.stays.Load(); lines != nil && len(*lines) == 0 {
					break
				} else if lines != nil && (*lines)[0] != faultLine {
					t.Errorf("the status says %q", *lines)
				}
				if d.clock.Advance(contract.ValuesLookIntervalMs * time.Millisecond); time.Since(begin) > 20*time.Second {
					t.Fatal("no look came to its end after the fault")
				}
			}
			stop()
			<-done
			if !d.sent("shop/.env") {
				t.Error("the hub does not have the file")
			}
			d.says(t, "after the next look", "")
			if s := d.logs.String(); strings.Count(s, "broke off") != 1 || !strings.Contains(s, "values.(*Watch)."+where+":") {
				t.Errorf("the log does not say where, or says it again: %s", s)
			}
		})
	}
}

// Files that come by another way than an edit go within a minute and a half, at rest and while a look runs, and then nothing is asked.
func TestFilesThatMove(t *testing.T) {
	const year = 365 * 24 * time.Hour
	for _, c := range []struct {
		name, want string
		before, do func(t *testing.T, d *desk, git func(args ...string))
	}{
		{"moved in from last year", "shop/.env.production", nil, func(t *testing.T, d *desk, _ func(...string)) {
			d.write(t, "new.txt", "KEY=s3cret-two\n")
			d.touch(t, "new.txt", -year)
			d.move(t, "new.txt", "shop/.env.production")
		}},
		{"from next year", "shop/.env.local", nil, func(t *testing.T, d *desk, _ func(...string)) {
			d.write(t, "shop/.env.local", "KEY=s3cret-two\n")
			d.touch(t, "shop/.env.local", year)
		}},
		{"a worktree beside", "wt/.env", nil, func(t *testing.T, d *desk, git func(...string)) {
			git("worktree", "add", "-q", "../wt")
			d.settled(t, "wt/.env", "KEY=s3cret-two\n")
		}},
		{"a worktree in the project's folder", "shop/wt/.env", nil, func(t *testing.T, d *desk, git func(...string)) {
			git("worktree", "add", "-q", "wt")
			d.settled(t, "shop/wt/.env", "KEY=s3cret-two\n")
		}},
		{"a folder that is renamed with its file", "shop/site/.env", func(t *testing.T, d *desk, _ func(...string)) { d.settled(t, "shop/web/.env", "KEY=s3cret-web\n") },
			func(t *testing.T, d *desk, _ func(...string)) { d.move(t, "shop/web", "shop/site") }},
		{"a project that is renamed", "store/.env", nil, func(t *testing.T, d *desk, _ func(...string)) { d.move(t, "shop", "store") }},
		{"a file whose capitals change", "shop/.env.local", func(t *testing.T, d *desk, _ func(...string)) { d.settled(t, "shop/.env.Local", "KEY=s3cret-two\n") },
			func(t *testing.T, d *desk, _ func(...string)) { d.move(t, "shop/.env.Local", "shop/.env.local") }},
		{"a link that becomes a file", "shop/.env.local", func(t *testing.T, d *desk, _ func(...string)) {
			if !symlink(t, filepath.Join(d.space, "shop/.env"), filepath.Join(d.space, "shop/.env.local")) {
				t.Skip("no links here")
			}
		}, func(t *testing.T, d *desk, _ func(...string)) {
			d.remove(t, "shop/.env.local")
			d.settled(t, "shop/.env.local", "KEY=s3cret-two\n")
		}},
		{"a stub that gets its value", "shop/.env.local", func(t *testing.T, d *desk, _ func(...string)) { d.settled(t, "shop/.env.local", "KEY=\n") },
			func(t *testing.T, d *desk, _ func(...string)) { d.edit(t, "shop/.env.local", "KEY=s3cret-two\n") }},
	} {
		for _, when := range []string{"at rest", "during a look"} {
			t.Run(c.name+"/"+when, func(t *testing.T) {
				d := newDesk(t, newHub(), "dev_mac")
				d.write(t, "shop/readme", "x")
				git := d.repository(t, "readme")
				d.settled(t, "shop/.env", "KEY=s3cret-one\n")
				if c.before != nil {
					c.before(t, d, git)
				}
				if when == "at rest" {
					d.welcome(t)
					d.ticks(t, 4)
					c.do(t, d, git)
				} else {
					d.during(func() { c.do(t, d, git) })
					d.welcome(t)
				}
				d.ticks(t, 6)
				if !d.sent(c.want) {
					t.Errorf("the hub has no %s; the status: %q", c.want, d.w.Lines())
				}
				d.hub.calls = nil
				d.ticks(t, 40)
				d.asked(t, "at rest")
				if wait := d.w.Waits(); len(wait) > 0 {
					t.Errorf("%v wait", wait)
				}
			})
		}
	}
}

// Run looks while others ask for the lines and learn, and files come and go under it.
func TestALookBesideEverythingElse(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{}, 4)
	again := func(f func(i int)) {
		go func() {
			for i := 0; ctx.Err() == nil; i++ {
				f(i)
			}
			done <- struct{}{}
		}()
	}
	go func() { d.w.Run(ctx); done <- struct{}{} }()
	again(func(int) { d.w.Lines() })
	again(func(int) { _ = d.w.Computer.LearnAround(ctx, d.w.Spaces()) })
	again(func(i int) {
		p := filepath.Join(d.space, fmt.Sprintf("shop/s%d/.env", i%5))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(fmt.Sprintf("KEY=s3cret-%d\n", i)), 0o600)
		if d.w.Changed(); i%3 == 0 {
			_ = os.RemoveAll(filepath.Dir(p))
		}
	})
	for range 400 {
		d.clock.Advance(contract.ValuesLookIntervalMs * time.Millisecond)
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	for range cap(done) {
		<-done
	}
	if s := d.logs.String(); strings.Contains(s, "level=ERROR") {
		t.Errorf("%s", s)
	}
}
