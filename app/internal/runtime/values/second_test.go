package values

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// secondAt is the SHA-256 of the newest text at the hub for the recovery code, "" when it has none.
func secondHub(d *desk, rel string) bool {
	for _, f := range d.hub.files {
		if f.Root+"/"+f.Name == rel && len(f.Names) > 0 && f.By == d.DeviceID {
			return true
		}
	}
	return false
}

func secondHour(t *testing.T, d *desk) { d.ticks(t, 60*60*1000/contract.ValuesLookIntervalMs) }

func secondGit(t *testing.T, d *desk, in string, args ...string) {
	t.Helper()
	if args[0] == "init" {
		d.remove(t, in+"/.git") // newLaptop's is none that git knows
	}
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir, cmd.Env = filepath.Join(d.space, in), append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func secondPanics(f func()) (why any) {
	defer func() { why = recover() }()
	f()
	return nil
}

// during runs f once, when the hub is asked for what it has: the look has read the folders by then.
func during(d *desk, f func()) {
	d.hub.before = func(call string) error {
		if call == "values" {
			d.hub.before = nil
			f()
		}
		return nil
	}
}

func old(t *testing.T, d *desk, rel string, at time.Duration) {
	t.Helper()
	when := d.clock.Now().Add(at)
	if err := os.Chtimes(filepath.Join(d.space, rel), when, when); err != nil {
		t.Fatal(err)
	}
}

// S1: an environment file without a value goes away while a look runs.
func TestSecondStubGone(t *testing.T) {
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
					if d.ready = ready; true {
						d.settled(t, c.stub, "API_KEY=\n")
					}
					return ready(file, read)
				}
			}
			during(d, func() { d.remove(t, c.stub) })
			d.welcome(t)
			if why := secondPanics(func() { d.ticks(t, 4) }); why != nil {
				t.Errorf("the daemon falls: %v", why)
			}
		})
	}
}

// S2: what stays here is put right while a look runs, as the status asks for.
func TestSecondPutRightDuringALook(t *testing.T) {
	for _, c := range []struct{ name string }{{"link"}, {"text"}} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			env := filepath.Join(d.space, "shop/.env")
			d.settled(t, "real.txt", "KEY=s3cret-one\n")
			d.write(t, "shop/readme", "x")
			if c.name == "text" {
				d.settled(t, "shop/.env", "K\x00E\x00Y\x00=\x00")
			} else if !symlink(t, filepath.Join(d.space, "real.txt"), env) {
				t.Skip("no links here")
			}
			d.ticks(t, 4)
			during(d, func() {
				_ = os.Remove(env)
				d.write(t, "shop/.env", "KEY=s3cret-one\n")
				old(t, d, "shop/.env", 0)
			})
			d.welcome(t)
			secondHour(t, d)
			if !secondHub(d, "shop/.env") {
				t.Errorf("an hour later the hub has no shop/.env; the status: %q", d.w.Lines())
			}
		})
	}
}

// S3: the first environment file of a folder inside a project.
func TestSecondFirstFileBelow(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.write(t, "shop/.git/HEAD", "ref: refs/heads/main\n")
	d.settled(t, "shop/apps/web/.env.example", "KEY=\n")
	d.welcome(t)
	d.ticks(t, 4)
	d.edit(t, "shop/apps/web/.env", "KEY=s3cret-web\n")
	d.ticks(t, 1)
	said := d.w.Lines()
	secondHour(t, d)
	if !secondHub(d, "shop/apps/web/.env") {
		t.Errorf("an hour later the hub has no shop/apps/web/.env; the status right after: %q, an hour later: %q", said, d.w.Lines())
	}
	d.welcome(t)
	t.Logf("after the next welcome the hub has it: %v", secondHub(d, "shop/apps/web/.env"))
}

// S4: the way out that the status names for a tracked file.
func TestSecondOutOfGit(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	git := func(args ...string) { secondGit(t, d, "shop", args...) }
	git("init", "-q", "-b", "main")
	git("add", "-f", ".env")
	git("commit", "-q", "-m", "with it")
	d.ticks(t, 1)
	d.welcome(t)
	d.ticks(t, 4)
	t.Logf("before: %q", d.w.Lines())
	git("rm", "-q", "--cached", ".env")
	git("commit", "-q", "-m", "without it")
	secondHour(t, d)
	if !secondHub(d, "shop/.env") {
		t.Errorf("an hour after git rm --cached the hub has no shop/.env; the status: %q", d.w.Lines())
	}
	d.welcome(t)
	t.Logf("after the next welcome the hub has it: %v, the status: %q", secondHub(d, "shop/.env"), d.w.Lines())
}

// S5: a rule that no longer names the file.
func TestSecondRuleGone(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "shop/.env.local", "KEY=s3cret-two\n")
	d.settled(t, "shop/.lunafoldignore", ".env.local\n")
	d.welcome(t)
	d.ticks(t, 4)
	if secondHub(d, "shop/.env.local") {
		t.Fatal("a file that a rule leaves out went")
	}
	d.remove(t, "shop/.lunafoldignore")
	secondHour(t, d)
	if !secondHub(d, "shop/.env.local") {
		t.Errorf("an hour after the rule went the hub has no shop/.env.local; the status: %q", d.w.Lines())
	}
}

// S6: a rule file that nobody can read, and an edit.
func TestSecondRuleUnread(t *testing.T) {
	if os.Geteuid() <= 0 {
		t.Skip("a mode keeps nobody from reading here")
	}
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "shop/.lunafoldignore", "dist/\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.says(t, "at rest", "")
	if err := os.Chmod(filepath.Join(d.space, "shop/.lunafoldignore"), 0); err != nil {
		t.Fatal(err)
	}
	d.edit(t, "shop/.env", "KEY=s3cret-2\n")
	d.says(t, "right after the edit", shopWaits)
	d.hub.calls = nil
	d.ticks(t, 4)
	d.says(t, "the look could not read the rules", shopWaits)
	t.Logf("asked: %q", d.hub.calls)
	_ = os.Chmod(filepath.Join(d.space, "shop/.lunafoldignore"), 0o644)
	secondHour(t, d)
	d.says(t, "readable again", "")
}

// S7: a program writes a file that a rule leaves out again and again.
func TestSecondLeftOutAndWritten(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.edit(t, "shop/.env.local", "KEY=s3cret-two\n")
	d.settled(t, "shop/.lunafoldignore", ".env.local\n")
	d.ticks(t, 2)
	during(d, func() { d.clock.Advance(time.Second); d.edit(t, "shop/.env.local", "KEY=s3cret-0\n") })
	d.welcome(t)
	for i := range 100 {
		d.clock.Advance(contract.ValuesLookIntervalMs * time.Millisecond)
		d.edit(t, "shop/.env.local", fmt.Sprintf("KEY=s3cret-%d\n", i))
		d.w.tick(t.Context())
	}
	d.says(t, "25 minutes later", "")
	t.Logf("asked %d times", len(d.hub.calls))
}

// S8: the project becomes private while the look asks the hub.
func TestSecondPrivateDuringALook(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	kept := &fakes.Kept{}
	d.w.Spaces = keptIn(d.space, kept)
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	during(d, func() { kept.Set("shop", contract.KeepKept) })
	d.welcome(t)
	if secondHub(d, "shop/.env") {
		t.Errorf("the values of a project went that is private by now: %q", d.hub.calls)
	}
}

// What should hold: each of these goes within a minute and a half.
func TestSecondMoves(t *testing.T) {
	mv := func(t *testing.T, d *desk, from, to string) {
		t.Helper()
		if err := os.Rename(filepath.Join(d.space, from), filepath.Join(d.space, to)); err != nil {
			t.Fatal(err)
		}
	}
	const year = 365 * 24 * time.Hour
	for _, c := range []struct {
		name, want string
		before, do func(t *testing.T, d *desk)
	}{
		{"moved in from last year", "shop/.env.production", nil, func(t *testing.T, d *desk) {
			d.write(t, "new.txt", "KEY=s3cret-two\n")
			old(t, d, "new.txt", -year)
			mv(t, d, "new.txt", "shop/.env.production")
		}},
		{"from next year", "shop/.env.local", nil, func(t *testing.T, d *desk) {
			d.write(t, "shop/.env.local", "KEY=s3cret-two\n")
			old(t, d, "shop/.env.local", year)
		}},
		{"a worktree beside", "wt/.env", nil, func(t *testing.T, d *desk) {
			secondGit(t, d, "shop", "worktree", "add", "-q", "../wt")
			d.settled(t, "wt/.env", "KEY=s3cret-two\n")
		}},
		{"a worktree in the project's folder", "shop/wt/.env", nil, func(t *testing.T, d *desk) {
			secondGit(t, d, "shop", "worktree", "add", "-q", "wt")
			d.settled(t, "shop/wt/.env", "KEY=s3cret-two\n")
		}},
		{"a folder that is renamed with its file", "shop/site/.env", func(t *testing.T, d *desk) { d.settled(t, "shop/web/.env", "KEY=s3cret-web\n") },
			func(t *testing.T, d *desk) { mv(t, d, "shop/web", "shop/site") }},
		{"a project that is renamed", "store/.env", nil, func(t *testing.T, d *desk) { mv(t, d, "shop", "store") }},
		{"a file whose capitals change", "shop/.env.local", func(t *testing.T, d *desk) { d.settled(t, "shop/.env.Local", "KEY=s3cret-two\n") },
			func(t *testing.T, d *desk) { mv(t, d, "shop/.env.Local", "shop/.env.local") }},
		{"a link that becomes a file", "shop/.env.local", func(t *testing.T, d *desk) {
			if !symlink(t, filepath.Join(d.space, "shop/.env"), filepath.Join(d.space, "shop/.env.local")) {
				t.Skip("no links here")
			}
		}, func(t *testing.T, d *desk) {
			d.remove(t, "shop/.env.local")
			d.settled(t, "shop/.env.local", "KEY=s3cret-two\n")
		}},
		{"a stub that gets its value", "shop/.env.local", func(t *testing.T, d *desk) { d.settled(t, "shop/.env.local", "KEY=\n") },
			func(t *testing.T, d *desk) { d.edit(t, "shop/.env.local", "KEY=s3cret-two\n") }},
	} {
		for _, when := range []string{"at rest", "during a look"} {
			t.Run(c.name+"/"+when, func(t *testing.T) {
				d := newDesk(t, newHub(), "dev_mac")
				d.write(t, "shop/readme", "x")
				secondGit(t, d, "shop", "init", "-q", "-b", "main")
				secondGit(t, d, "shop", "add", "readme")
				secondGit(t, d, "shop", "commit", "-q", "-m", "one")
				d.settled(t, "shop/.env", "KEY=s3cret-one\n")
				if c.before != nil {
					c.before(t, d)
				}
				if when == "at rest" {
					d.welcome(t)
					d.ticks(t, 4)
					c.do(t, d)
				} else {
					during(d, func() { c.do(t, d) })
					d.welcome(t)
				}
				d.ticks(t, 6)
				if !secondHub(d, c.want) {
					t.Errorf("the hub has no %s; the status: %q", c.want, d.w.Lines())
				}
				d.hub.calls = nil
				d.ticks(t, 40)
				if len(d.hub.calls) > 0 || len(d.w.Waits()) > 0 {
					t.Errorf("at rest it asked %q, and %v wait", d.hub.calls, d.w.Waits())
				}
			})
		}
	}
}

// The line from the edit on: a stub that lay there at the start gets its value.
func TestSecondLineOfAStub(t *testing.T) {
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

// How many requests cost files that never go and are written again and again, for a day.
func TestSecondRequestsOfADay(t *testing.T) {
	for _, c := range []struct {
		name, file string
		same       bool
	}{{"in no project, the same text", ".env", true}, {"left out by a rule, the same text", "shop/.env.local", true}, {"left out by a rule, another text", "shop/.env.local", false}} {
		for _, every := range []time.Duration{time.Second, 31 * time.Second, time.Minute} {
			d := newDesk(t, newHub(), "dev_mac")
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			d.settled(t, "shop/.lunafoldignore", ".env.local\n")
			d.settled(t, c.file, "KEY=s3cret-0\n")
			d.welcome(t)
			d.ticks(t, 4)
			d.hub.calls = nil
			begin := d.clock.Now()
			next := begin
			for i := 0; d.clock.Now().Sub(begin) < 2*time.Hour; i++ {
				d.clock.Advance(contract.ValuesLookIntervalMs * time.Millisecond)
				if now := d.clock.Now(); !now.Before(next) {
					at := next
					for next = next.Add(every); !next.After(now); next = next.Add(every) {
						at = next
					}
					text := "KEY=s3cret-0\n"
					if !c.same {
						text = fmt.Sprintf("KEY=s3cret-%d\n", i)
					}
					d.write(t, c.file, text)
					_ = os.Chtimes(filepath.Join(d.space, c.file), at, at)
				}
				d.w.tick(t.Context())
			}
			t.Logf("%s, written every %v: %d requests in two hours, %d a day", c.name, every, len(d.hub.calls), 12*len(d.hub.calls))
		}
	}
}

// 3,000 repositories in one folder.
func TestSecondManyRepositories(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.projects = nil
	for i := range 3000 {
		root := fmt.Sprintf("p%04d", i)
		for _, f := range []string{"/.git/HEAD", "/a/x", "/b/x", "/c/x"} {
			d.write(t, root+f, "x")
		}
		if i%10 == 0 {
			d.settled(t, root+"/.env", "A=s3cret-1\n")
		}
		if i%2 == 0 { // the hub lists half of them
			d.projects = append(d.projects, listed(root))
		}
	}
	took := func(what string, f func()) {
		at := time.Now()
		f()
		t.Logf("%s: %v", what, time.Since(at).Round(time.Millisecond))
	}
	took("the first look", func() { d.welcome(t) })
	took("a second look", func() { d.welcome(t) })
	took("one list of every folder", func() {
		for dir := range d.w.folders {
			folderNow(dir)
		}
	})
	took("a tick at rest", func() { d.ticks(t, 1) })
	took("the line of the status", func() { d.w.Waits() })
	n := 0
	took("a tick after a new file beside them", func() {
		d.write(t, "note.txt", "x")
		n = len(d.hub.calls)
		d.ticks(t, 1)
	})
	d.hub.calls = d.hub.calls[n:]
	d.ticks(t, 20)
	d.asked(t, "at rest")
}

// Everything at once, for the race detector: Run looks, others ask for the lines and learn, a person writes, and one file goes and comes.
func TestSecondTogether(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{}, 4)
	go func() { d.w.Run(ctx); done <- struct{}{} }()
	again := func(f func(i int)) {
		go func() {
			for i := 0; ctx.Err() == nil; i++ {
				f(i)
			}
			done <- struct{}{}
		}()
	}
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
	for range 4 {
		<-done
	}
	if s := d.logs.String(); strings.Contains(s, "level=ERROR") {
		t.Errorf("%s", s)
	}
}

// S9: a folder whose name the disk has in the other form of Unicode, as a clone or a zip from an older Mac brings it.
func TestSecondOtherForm(t *testing.T) {
	for _, c := range []struct{ name, root, disk, want string }{
		{"a folder below", "shop", "shop/Cafe\u0301/.env", "shop/Caf\u00e9/.env"}, {"the project", "Caf\u00e9", "Cafe\u0301/.env", "Caf\u00e9/.env"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.projects = []contract.Project{listed(c.root)}
			d.settled(t, c.disk, "KEY=s3cret-one\n")
			d.write(t, strings.Split(c.disk, "/")[0]+"/.git/HEAD", "ref: refs/heads/main\n")
			d.welcome(t)
			d.ticks(t, 4)
			d.hub.calls = nil
			secondHour(t, d)
			if !secondHub(d, c.want) || len(d.hub.calls) > 4 || len(d.w.Lines()) > 0 {
				t.Errorf("the hub has it: %v; %d requests in an hour, %d a day; the status: %q", secondHub(d, c.want), len(d.hub.calls), 24*len(d.hub.calls), d.w.Lines())
			}
			d.hub.calls = nil
			d.edit(t, c.disk, "KEY=s3cret-two\n")
			d.ticks(t, 4)
			if !strings.Contains(strings.Join(d.hub.calls, " "), "put "+c.want) {
				t.Errorf("after an edit it asked %q", d.hub.calls)
			}
		})
	}
}
