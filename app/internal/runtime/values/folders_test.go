package values

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// workspace is how the hub lists the linked folder itself, where nobody works.
func workspace() contract.Project {
	return contract.Project{SpaceID: spc, Kind: contract.ProjectWorkspace, State: contract.ProjectPresent}
}

// places are the files whose names the hub has, each as "its place: its name".
func (h *hub) places() (all []string) {
	for _, f := range h.files {
		if len(f.Names) > 0 {
			all = append(all, f.Root+": "+f.Name)
		}
	}
	slices.Sort(all)
	return all
}

func (d *desk) knows(t *testing.T, when string, want ...string) {
	t.Helper()
	if got := d.hub.places(); !slices.Equal(got, want) {
		t.Errorf("%s: the hub has %q, want %q", when, got, want)
	}
}

// loose is a desk with the file sync, whose hub lists one repository, shop, and the linked folder.
func loose(t *testing.T, h *hub, id string) *desk {
	d := newDesk(t, h, id)
	d.projects, d.synced = []contract.Project{listed("shop"), workspace()}, true
	d.write(t, "shop/.git/HEAD", "x")
	return d
}

// meets has the file sync look at the disk and say which environment files it met (sync/home.go). Below a folder whose rule files it cannot
// read it goes by what it met before.
func (d *desk) meets(t *testing.T) {
	t.Helper()
	if !d.synced {
		return
	}
	now := map[string]bool{}
	var in func(dir string, above lfsync.FolderRules)
	in = func(dir string, above lfsync.FolderRules) {
		at, shut := norm.NFC.String(filepath.ToSlash(dir)), false
		read := func(name string) []byte {
			data, err := os.ReadFile(filepath.Join(d.space, dir, name))
			shut = shut || os.IsPermission(err)
			return data
		}
		rules := above.In(at, read(".gitignore"), read(".lunafoldignore"), read(".git/info/exclude"))
		for p := range d.met {
			if shut && strings.HasPrefix(p, at+"/") {
				now[p] = true
			}
		}
		list, _ := os.ReadDir(filepath.Join(d.space, dir))
		for _, e := range list {
			switch p := path.Join(at, norm.NFC.String(e.Name())); {
			case e.IsDir() && e.Name() != ".git" && !shut && !rules.LeavesOut(p):
				in(filepath.Join(dir, e.Name()), rules)
			case !e.IsDir() && contract.IsValuesFile(p) && !lfsync.BuiltIn(p):
				now[p] = true
			}
		}
	}
	in("", lfsync.NewFolderRules())
	d.met = now
	d.w.Met(spc, slices.Sorted(maps.Keys(now)))
}

// An environment file in a folder without git goes by itself, and comes to the other computer. Then nobody asks any more.
func TestAFolderWithoutGit(t *testing.T) {
	o := newHome(t)
	d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	for _, c := range []*desk{d, other} {
		c.projects, c.synced = []contract.Project{listed("shop"), workspace()}, true
		c.write(t, "shop/.git/HEAD", "x")
		c.write(t, "tools/sub/readme", "x")
	}
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "tools/.env", "KEY=s3cret-two\n")
	d.settled(t, "tools/sub/.env.local", "KEY=s3cret-three\n")
	d.settled(t, ".env", "KEY=s3cret-four\n")
	d.settled(t, "tools/repo/.env", "KEY=s3cret-five\n")
	d.write(t, "tools/repo/.git/HEAD", "x")
	d.welcome(t)
	d.ticks(t, 2)
	d.knows(t, "half a minute after the start", ": .env", "shop: .env", "tools/repo: .env", "tools: .env", "tools: sub/.env.local")
	d.says(t, "then", "")
	other.write(t, "tools/repo/.git/HEAD", "x")
	other.welcome(t)
	other.ticks(t, 2)
	for file, want := range map[string]string{"tools/.env": "KEY=s3cret-two\n", "tools/sub/.env.local": "KEY=s3cret-three\n", ".env": "KEY=s3cret-four\n", "tools/repo/.env": "KEY=s3cret-five\n"} {
		other.has(t, "on the other computer", file, want)
	}
	for _, c := range []*desk{d, other} {
		c.welcome(t)
		c.ticks(t, 4)
		c.hub.calls = nil
		c.ticks(t, 4*searchTicks)
		c.asked(t, "two hours at rest")
	}
	d.edit(t, "tools/.env", "KEY=s3cret-2\n")
	d.ticks(t, 2)
	if !slices.Contains(d.hub.calls, "put tools/.env") {
		t.Errorf("a later edit did not go: %q", d.hub.calls)
	}
	d.restart()
	d.welcome(t)
	d.hub.calls = nil
	d.ticks(t, 2*searchTicks)
	d.asked(t, "after a new start")
}

// A new file goes a moment after the file sync met it, wherever it lies.
func TestHowSoonAFileGoes(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "clients/acme/readme", "x")
	d.settled(t, "shop/apps/web/readme", "x")
	d.welcome(t)
	d.ticks(t, 4)
	for _, file := range []string{"clients/acme/.env", "shop/apps/web/.env", "clients/b/deep/er/.env.local", "new/.dev.vars"} {
		d.edit(t, file, "KEY=s3cret-two\n")
		d.ticks(t, 3)
		if !d.sent(file) {
			t.Errorf("the hub does not have %s", file)
		}
	}
	d.hub.calls = nil
	d.ticks(t, 2*searchTicks)
	d.asked(t, "at rest")
}

// The daemon's first look can come before that of the file sync: then it goes by what it knows, and by the rest as soon as it hears of it.
func TestTheFileSyncLooksLater(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.synced = false
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "shop/apps/web/.env", "KEY=s3cret-two\n")
	d.settled(t, "tools/.env", "KEY=s3cret-three\n")
	d.welcome(t)
	d.ticks(t, 4)
	d.knows(t, "before its look", "shop: .env", "shop: apps/web/.env")
	d.synced = true
	d.ticks(t, 1)
	d.knows(t, "after it", "shop: .env", "shop: apps/web/.env", "tools: .env")
	d.says(t, "after it", "")
	d.synced = false
	d.restart()
	d.hub.calls = nil
	d.welcome(t)
	d.synced = true
	d.ticks(t, 4)
	d.asked(t, "after a new start", "projects", "values")
}

// While the hub is away the status names a file in such a folder as soon as the file sync met it.
func TestAFolderWithoutGitWaits(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.hub.before = func(string) error { return contract.NewError(contract.CodeUnavailable, "down") }
	d.edit(t, "tools/.env", "KEY=s3cret-two\n")
	d.ticks(t, 1)
	d.says(t, "the hub is away", "The values of tools/.env wait to go up.")
	d.hub.before = nil
	d.ticks(t, 4)
	d.says(t, "it is back", "")
	d.knows(t, "then", "shop: .env", "tools: .env")
}

// Each file is under one place, always the same one.
func TestOnePlaceForAFile(t *testing.T) {
	const upper, lower = "tools/.env", "tools/sub/.env"
	start := func(t *testing.T) *desk {
		d := loose(t, newHub(), "dev_mac")
		d.settled(t, "tools/sub/readme", "x")
		return d
	}
	all := func(t *testing.T, d *desk) { // an edit of each goes to the same place
		t.Helper()
		before := d.hub.places()
		for range 2 {
			d.restart()
			d.welcome(t)
			d.ticks(t, 2)
			d.knows(t, "after a new start", before...)
			for _, file := range []string{upper, lower} {
				if d.reads(file) != "-" {
					d.edit(t, file, fmt.Sprintf("KEY=s3cret-%d\n", d.clock.Now().UnixNano()))
				}
			}
			d.ticks(t, 4)
			d.knows(t, "after an edit", before...)
			d.says(t, "after an edit", "")
		}
	}
	t.Run("both at once", func(t *testing.T) {
		d := start(t)
		d.settled(t, upper, "KEY=s3cret-up\n")
		d.settled(t, lower, "KEY=s3cret-low\n")
		d.welcome(t)
		d.ticks(t, 2)
		d.knows(t, "then", "tools: .env", "tools: sub/.env")
		all(t, d)
	})
	t.Run("the upper one later", func(t *testing.T) {
		d := start(t)
		d.settled(t, lower, "KEY=s3cret-low\n")
		d.welcome(t)
		d.ticks(t, 2)
		d.edit(t, upper, "KEY=s3cret-up\n")
		d.ticks(t, 3)
		d.knows(t, "then", "tools/sub: .env", "tools: .env")
		all(t, d)
	})
	for _, c := range []struct {
		folder string
		want   []string
	}{{"tools", []string{"tools: .env", "tools: sub/.env"}}, {"tools/sub", []string{"tools/sub: .env", "tools: .env"}}} {
		t.Run("a command ran in "+c.folder, func(t *testing.T) {
			d := start(t)
			d.settled(t, upper, "KEY=s3cret-up\n")
			d.settled(t, lower, "KEY=s3cret-low\n")
			d.send(t, c.folder)
			d.welcome(t)
			d.ticks(t, 2)
			d.knows(t, "then", c.want...)
			all(t, d)
		})
	}
	t.Run("the folder itself", func(t *testing.T) { // as an older version sent it
		d := start(t)
		d.settled(t, ".env", "KEY=s3cret-own\n")
		d.settled(t, lower, "KEY=s3cret-low\n")
		used := d.clock.Now().UnixMilli()
		d.projects[1].LastActivityAt = &used // a command ran there
		d.welcome(t)
		d.ticks(t, 2)
		d.knows(t, "then", ": .env", "tools/sub: .env")
		all(t, d)
	})
}

// Git begins in a folder without it, or around one, and ends again. Each later edit goes, to the place that the file had.
func TestAFolderThatBecomesARepository(t *testing.T) {
	for _, c := range []struct{ file, git, place string }{
		{"tools/.env", "tools", "tools: .env"}, {"tools/sub/.env", "tools", "tools/sub: .env"},
	} {
		t.Run(c.file, func(t *testing.T) {
			d := loose(t, newHub(), "dev_mac")
			edit := func(when string) {
				t.Helper()
				d.hub.calls = nil
				d.edit(t, c.file, fmt.Sprintf("KEY=s3cret-%d\n", d.clock.Now().UnixNano()))
				d.ticks(t, 4)
				if !slices.Contains(d.hub.calls, "put "+c.file) {
					t.Errorf("%s: an edit did not go: %q", when, d.hub.calls)
				}
				d.knows(t, when, c.place)
				d.says(t, when, "")
				d.hub.calls = nil
				d.ticks(t, 2*searchTicks)
				d.asked(t, when+", at rest")
			}
			d.settled(t, c.file, "KEY=s3cret-one\n")
			d.welcome(t)
			d.ticks(t, 2)
			edit("without git")
			d.write(t, c.git+"/.git/HEAD", "x")
			edit("git began")
			d.projects = append(d.projects, listed(c.git))
			d.welcome(t)
			edit("the hub lists it")
			d.remove(t, c.git+"/.git")
			d.projects = d.projects[:2]
			d.welcome(t)
			edit("git ended")
		})
	}
}

// Another computer was the first to send from a folder further down. This one's edits go there too, also when nothing came from there.
func TestAPlaceThatAnotherComputerBegan(t *testing.T) {
	o := newHome(t)
	first, d := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	for _, c := range []*desk{first, d} {
		c.projects, c.synced = []contract.Project{workspace()}, true
	}
	first.settled(t, "tools/sub/.env", "KEY=s3cret-one\n")
	first.welcome(t)
	first.ticks(t, 2)
	d.w.apart.Store(ptr(contract.ValuesManaged)) // nothing comes here
	d.settled(t, "tools/.env", "KEY=s3cret-two\n")
	d.settled(t, "tools/sub/.env", "KEY=s3cret-old\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.edit(t, "tools/sub/.env", "KEY=s3cret-three\n")
	d.hub.calls = nil
	d.ticks(t, 4)
	if !slices.Contains(d.hub.calls, "put tools/sub/.env") {
		t.Errorf("the edit did not go: %q", d.hub.calls)
	}
	d.knows(t, "then", "tools/sub: .env", "tools: .env")
}

// A folder that got another name is a new place, and one that is gone for a day is forgotten.
func TestAFolderWithoutGitThatGoes(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.settled(t, "tools/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.move(t, "tools", "kit")
	d.ticks(t, searchTicks+2)
	if !d.sent("kit/.env") {
		t.Errorf("the new place did not go: %q", d.hub.places())
	}
	d.ticks(t, contract.ValuesForgetAfterMs/contract.ValuesLookIntervalMs+2)
	d.knows(t, "a day later", "kit: .env")
	d.remove(t, "kit")
	d.ticks(t, contract.ValuesForgetAfterMs/contract.ValuesLookIntervalMs+4)
	d.knows(t, "a day after it was deleted")
	d.settled(t, "kit/.env", "KEY=s3cret-two\n") // and made again
	d.ticks(t, searchTicks+2)
	d.knows(t, "made again", "kit: .env")
}

// What never goes from a folder without git.
func TestWhatStaysOfAFolderWithoutGit(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	kept := &fakes.Kept{}
	d.w.Spaces = keptIn(d.space, kept)
	kept.Set("diary", contract.KeepKept)
	kept.Set("tools/secret", contract.KeepKept)
	for _, file := range []string{"diary/.env", "diary/deep/.env", "tools/.env", "tools/secret/.env", "out/.env", "out2/a/.env", "node_modules/x/.env",
		"web/node_modules/x/.env", "named/.env", "readme/.env.example"} {
		d.settled(t, file, "KEY=s3cret-"+strings.ReplaceAll(file, "/", "-")+"\n")
	}
	d.settled(t, ".gitignore", "out/\n")
	d.settled(t, ".lunafoldignore", "out2/\nnamed/.env\n")
	link := symlink(t, filepath.Join(d.space, "diary"), filepath.Join(d.space, "linked"))
	d.welcome(t)
	d.ticks(t, 2*searchTicks)
	d.welcome(t)
	d.knows(t, "then", "tools: .env")
	for _, c := range d.hub.calls {
		for _, private := range []string{"diary", "secret", "out", "named", "linked", "node_modules"} {
			if strings.Contains(c, private) {
				t.Errorf("the hub was asked %q", c)
			}
		}
	}
	d.says(t, "then", "")
	d.hub.calls = nil
	d.ticks(t, 2*searchTicks)
	d.asked(t, "at rest")
	if link {
		d.settled(t, "real.txt", "KEY=s3cret-real\n")
		d.write(t, "holds/readme", "x")
		symlink(t, filepath.Join(d.space, "real.txt"), filepath.Join(d.space, "holds/.env"))
		d.ticks(t, searchTicks+2)
		d.says(t, "a link", "The values of holds/.env stay on this computer, "+stayWords[envfile.WhyLink])
	}
}

// A folder without git becomes private while a look is on its way.
func TestAFolderWithoutGitThatBecomesPrivate(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	kept := &fakes.Kept{}
	d.w.Spaces = keptIn(d.space, kept)
	d.settled(t, "tools/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	d.during(func() { kept.Set("tools", contract.KeepKept) })
	d.hub.calls = nil
	d.ticks(t, 2*searchTicks)
	if slices.ContainsFunc(d.hub.calls, func(c string) bool { return strings.Contains(c, "tools") }) {
		t.Errorf("the hub was asked %q", d.hub.calls)
	}
	kept.Set("tools", contract.KeepNone)
	d.welcome(t) // as the daemon does then
	d.knows(t, "it syncs again", "tools: .env")
}

// A server gets such values after a yes alone: one for this folder, or one for all projects.
func TestAServerAndAFolderWithoutGit(t *testing.T) {
	for _, yes := range []string{"", "tools", "*"} {
		t.Run("yes for "+yes, func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, "dev_box")
			if yes != "" {
				h.allow(yes, "dev_box")
			}
			d := loose(t, h, "dev_mac")
			d.settled(t, "tools/.env", "KEY=s3cret-one\n")
			d.settled(t, "other/.env", "KEY=s3cret-two\n")
			s.mkdir(t, "tools")
			s.mkdir(t, "other")
			d.welcome(t)
			d.ticks(t, 2)
			s.ask(t)
			for folder, text := range map[string]string{"tools": "KEY=s3cret-one\n", "other": "KEY=s3cret-two\n"} {
				if yes != "*" && yes != folder {
					text = "-"
				}
				s.has(t, "the server", folder+"/.env", text)
			}
		})
	}
}

// What the last look passed by syncs again: a rule no longer leaves its folder out. It goes without a new connection, in a moment.
func TestAFolderThatARuleLetsGo(t *testing.T) {
	for _, root := range []string{"shop", "tools"} {
		for _, how := range []string{"gone", "edited"} {
			t.Run(root+" "+how, func(t *testing.T) {
				d := loose(t, newHub(), "dev_mac")
				d.settled(t, root+"/.env", "KEY=s3cret-one\n")
				d.settled(t, ".lunafoldignore", root+"/\n")
				d.touch(t, ".", -2*time.Hour)
				d.welcome(t)
				d.ticks(t, 4)
				d.knows(t, "left out")
				if how == "gone" {
					d.remove(t, ".lunafoldignore")
					d.touch(t, ".", -time.Hour)
				} else {
					d.write(t, ".lunafoldignore", "dist/\n") // in its place: the folder's time says nothing
				}
				d.ticks(t, 3)
				d.knows(t, "then", root+": .env")
				d.hub.calls = nil
				d.ticks(t, 2*searchTicks)
				d.asked(t, "at rest")
			})
		}
	}
}

// While GET /v1/projects fails, a file that git let go of is no reason at each tick.
func TestAHubThatFailsAfterGitLetsGo(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	git := d.repository(t, ".env")
	d.ticks(t, 1)
	d.welcome(t)
	d.ticks(t, 4)
	git("rm", "-q", "--cached", ".env")
	d.hub.calls = nil
	d.hub.before = func(string) error { return contract.NewError(contract.CodeUnavailable, "down") }
	d.ticks(t, 2*searchTicks)
	if n := len(d.hub.calls); n > 12 {
		t.Errorf("%d requests in an hour", n)
	}
	d.hub.before = nil
	d.ticks(t, 2*searchTicks)
	if !d.sent("shop/.env") {
		t.Error("it did not go once the hub was back")
	}
}

// Two folders whose names differ in the form of Unicode alone, and the environment file is in one of them.
func TestTwoFormsOfOneFolder(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("one folder here")
	}
	for _, c := range []struct{ name, with, without string }{
		{"decomposed", "shop/Cafe\u0301/in/.env", "shop/Caf\u00e9/readme"}, {"composed", "shop/Caf\u00e9/in/.env", "shop/Cafe\u0301/readme"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.settled(t, c.with, "KEY=s3cret-one\n")
			d.settled(t, c.without, "x")
			d.welcome(t)
			d.ticks(t, 4)
			if !d.sent("shop/Caf\u00e9/in/.env") {
				t.Error("it did not go")
			}
			d.hub.calls = nil
			d.ticks(t, 2*searchTicks)
			d.asked(t, "at rest")
		})
	}
}

// A project becomes private while a file of another computer comes. From then on the hub hears nothing of it and no file changes, and
// when it syncs again the file comes.
func TestPrivateWhileAFileComes(t *testing.T) {
	for _, c := range []struct {
		at string
		n  int // at which of these
	}{{"values", 1}, {"copy", 1}, {"copy", 2}} {
		t.Run(fmt.Sprint(c.at, c.n), func(t *testing.T) {
			o := newHome(t)
			d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
			kept := &fakes.Kept{}
			d.w.Spaces = keptIn(d.space, kept)
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			other.settled(t, "shop/.env", "KEY=s3cret-one\nTHEIRS=s3cret-theirs\n")
			other.settled(t, "shop/.env.local", "KEY=s3cret-two\n")
			other.welcome(t)
			after, seen := -1, 0
			d.hub.calls = nil
			d.hub.before = func(is string) error {
				if is == c.at {
					if seen++; seen == c.n {
						after = len(d.hub.calls)
						kept.Set("shop", contract.KeepKept)
					}
				}
				return nil
			}
			d.welcome(t)
			if after < 0 {
				t.Fatalf("the hub was asked %q", d.hub.calls)
			}
			for _, call := range d.hub.calls[after:] {
				if call != "projects" && call != "values" {
					t.Errorf("once it was private the hub was asked %q", call)
				}
			}
			d.has(t, "while it is private", "shop/.env.local", "-")
			if c.n == 1 {
				d.has(t, "while it is private", "shop/.env", "KEY=s3cret-one\n")
			}
			kept.Set("shop", contract.KeepNone)
			d.welcome(t)
			if got := d.reads("shop/.env"); !strings.Contains(got, "THEIRS=s3cret-theirs") {
				t.Errorf("it syncs again: %q", got)
			}
		})
	}
}

// Git that begins in a folder above for real: what it tracks stays, as in every repository.
func TestGitTracksAFileOfAPlace(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.settled(t, "tools/sub/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	d.ticks(t, 2)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-f", "sub/.env"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = filepath.Join(d.space, "tools"), append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	d.ticks(t, 4)
	d.hub.calls = nil
	d.edit(t, "tools/sub/.env", "KEY=s3cret-two\n")
	d.ticks(t, 4)
	if slices.Contains(d.hub.calls, "put tools/sub/.env") {
		t.Errorf("a file that git tracks went: %q", d.hub.calls)
	}
	d.says(t, "then", "The values of tools/sub/.env stay on this computer, "+stayWords[envfile.WhyTracked])
}

// Git began around a place that was there first. A start in the repository names its file when the server may not have that place.
func TestAStartAroundAPlace(t *testing.T) {
	h := newHub()
	newServer(t, h, "dev_box")
	h.allow("tools", "dev_box")
	d := loose(t, h, "dev_mac")
	space := d.w.Spaces()[0]
	d.settled(t, "tools/sub/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.write(t, "tools/.git/HEAD", "x")
	d.settled(t, "tools/.env", "KEY=s3cret-two\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go d.w.Run(ctx)
	if behind, left, _ := d.w.ForStart(ctx, space, "tools", "dev_box"); len(behind) > 0 || !slices.Equal(left, []string{"tools/sub/.env"}) {
		t.Errorf("without a yes for it: behind %q, left %q", behind, left)
	}
	h.allow("tools/sub", "dev_box")
	if behind, left, _ := d.w.ForStart(ctx, space, "tools", "dev_box"); len(behind)+len(left) > 0 {
		t.Errorf("with a yes for it: behind %q, left %q", behind, left)
	}
}

// The owner made one project of the two: after `values forget` the file goes with the repository around it.
func TestForgetAPlaceInsideARepository(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.settled(t, "tools/sub/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.write(t, "tools/.git/HEAD", "x")
	d.projects = append(d.projects, listed("tools"))
	d.welcome(t)
	d.knows(t, "before", "tools/sub: .env")
	if err := d.Forget(t.Context(), contract.ValuesProject{SpaceID: spc, Root: "tools/sub"}); err != nil {
		t.Fatal(err)
	}
	d.welcome(t)
	d.ticks(t, 2)
	d.knows(t, "then", "tools: sub/.env")
}

// Which folder a file without git goes with: the upper one that holds a file of its own. So one yes is enough for a server where a command
// runs in that one (values.md §4.5).
func TestTheFolderThatAFileGoesWith(t *testing.T) {
	for _, c := range []struct {
		name              string
		beside, env, want []string
	}{
		{"an upper folder with a file of its own", []string{"app/main.py"}, []string{"app/api/.env", "app/web/deep/.env.local"},
			[]string{"app: api/.env", "app: web/deep/.env.local"}},
		{"only folders on the way", []string{"clients/acme/readme", "clients/b/src/main.go"}, []string{"clients/acme/.env", "clients/b/src/.env"},
			[]string{"clients/acme: .env", "clients/b/src: .env"}},
		{"a file further down", []string{"clients/acme/readme"}, []string{"clients/acme/api/v2/.env"}, []string{"clients/acme: api/v2/.env"}},
		{"what a system, an editor or git leaves there", []string{"clients/.DS_Store", "clients/.gitignore", "clients/notes~", "clients/acme/readme"},
			[]string{"clients/acme/.env"}, []string{"clients/acme: .env"}},
		{"an environment file in the upper one", nil, []string{"clients/.env.local", "clients/acme/.env"}, []string{"clients: .env.local", "clients: acme/.env"}},
		{"a repository on the way", []string{"app/main.py", "app/in/.git/HEAD", "app/in/web/main.js"}, []string{"app/in/web/api/.env", "app/x/.env"},
			[]string{"app/in: web/api/.env", "app: x/.env"}},
		{"what lies in the linked folder", []string{"readme", "deep/er/main.py"}, []string{".env", "deep/er/.env"}, []string{": .env", "deep/er: .env"}},
		{"a folder that the hub lists", []string{"app/main.py", "app/api/readme"}, []string{"app/api/in/.env", "app/.env"}, []string{"app/api: in/.env", "app: .env"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := loose(t, newHub(), "dev_mac")
			if c.name == "a folder that the hub lists" { // a command ran there
				d.projects = append(d.projects, contract.Project{SpaceID: spc, Root: "app/api", Kind: contract.ProjectFolder, State: contract.ProjectPresent})
			}
			for _, file := range c.beside {
				d.settled(t, file, "x")
			}
			for _, file := range c.env {
				d.settled(t, file, "KEY=s3cret-one\n")
			}
			d.welcome(t)
			d.ticks(t, 2)
			d.knows(t, "then", c.want...)
			d.says(t, "then", "")
			d.hub.calls = nil
			d.ticks(t, 2*searchTicks)
			d.asked(t, "at rest")
			d.restart()
			d.welcome(t)
			d.ticks(t, 4)
			d.asked(t, "after a new start", "projects", "values")
			d.knows(t, "after a new start", c.want...)
		})
	}
}

// A folder without git can hold more such files than one project may: each further one goes with its own folder, and none stays.
func TestManyFilesInAFolderWithoutGit(t *testing.T) {
	o := newHome(t)
	d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	const many = contract.ValueFilesPerProjectMax + 10
	file := func(i int) string { return fmt.Sprintf("work/c%03d/.env", i) }
	for _, c := range []*desk{d, other} {
		c.projects, c.synced = []contract.Project{workspace()}, true
		c.settled(t, "work/readme", "x")
	}
	for i := range many {
		d.settled(t, file(i), "KEY=s3cret-one\n")
		other.write(t, strings.TrimSuffix(file(i), ".env")+"readme", "x")
	}
	rests := func(when string, n int) {
		t.Helper()
		for range 2 {
			for _, c := range []*desk{d, other} {
				c.welcome(t)
				c.ticks(t, 4)
			}
		}
		for _, c := range []*desk{d, other} {
			c.hub.calls = nil
			c.ticks(t, 2*searchTicks)
			c.asked(t, when+", at rest")
			c.says(t, when, "")
		}
		if got := len(o.places()); got != n {
			t.Errorf("%s: the hub has %d files, want %d", when, got, n)
		}
	}
	rests("at the start", many)
	for i := range many {
		other.has(t, "on the other computer", file(i), "KEY=s3cret-one\n")
	}
	d.settled(t, "work/.env", "KEY=s3cret-up\n")
	rests("one in the upper folder", many+1)
	other.has(t, "then", "work/.env", "KEY=s3cret-up\n")
	d.hub.before = func(string) error { return contract.NewError(contract.CodeUnavailable, "down") }
	for _, i := range []int{0, contract.ValueFilesPerProjectMax, many - 1} {
		d.edit(t, file(i), "KEY=s3cret-two\n")
	}
	d.ticks(t, 1)
	d.says(t, "edited while the hub is away", "The values of "+file(0)+" and 2 more wait to go up.")
	d.hub.before, d.hub.calls = nil, nil
	d.ticks(t, 8)
	for _, i := range []int{0, contract.ValueFilesPerProjectMax, many - 1} {
		if !slices.Contains(d.hub.calls, "put "+file(i)) {
			t.Errorf("the edit of %s did not go: %q", file(i), d.hub.calls)
		}
	}
	d.says(t, "the hub is back", "")
}

// A server with a yes for the upper folder gets what lies further down too, and its copy is as new as the command that starts there.
func TestAStartRightAfterAnEdit(t *testing.T) {
	for _, c := range []struct {
		name, folder, file string
		allow              []string
		repository         string // where git begins after the file went
		left               string
	}{
		{"with the folder itself", "tools", "tools/.env", []string{"tools"}, "", ""},
		{"further down", "app", "app/api/.env", []string{"app"}, "", ""},
		{"with a place inside", "tools", "tools/sub/.env", []string{"tools", "tools/sub"}, "", ""},
		{"with a place inside that the server may not have", "tools", "tools/sub/.env", []string{"tools"}, "", "tools/sub/.env"},
		{"with a place inside a repository", "tools", "tools/sub/.env", []string{"tools", "tools/sub"}, "tools", ""},
		{"in the linked folder", "", "tools/sub/.env", []string{"", "tools/sub"}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, "dev_box")
			for _, root := range c.allow {
				h.allow(root, "dev_box")
			}
			d := loose(t, h, "dev_mac")
			s.mkdir(t, filepath.Dir(c.file))
			d.settled(t, "app/main.py", "x")
			d.settled(t, "tools/sub/readme", "x")
			d.settled(t, c.file, "KEY=s3cret-old\n")
			d.welcome(t)
			d.ticks(t, 2)
			if c.repository != "" {
				d.write(t, c.repository+"/.git/HEAD", "x")
				d.projects = append(d.projects, listed(c.repository))
				d.welcome(t)
			}
			if c.folder == "tools" && c.file != "tools/.env" {
				d.settled(t, "tools/.env", "KEY=s3cret-up\n") // the upper folder is a place too
				d.ticks(t, 4)
			}
			s.ask(t)
			want := "KEY=s3cret-old\n"
			if c.left != "" {
				want = "-"
			}
			s.has(t, "before the edit", c.file, want)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { d.w.Run(ctx); close(done) }()
			d.edit(t, c.file, "KEY=s3cret-new\n")
			behind, left, gone := d.w.ForStart(ctx, d.w.Spaces()[0], c.folder, "dev_box")
			cancel()
			<-done
			if len(behind) > 0 || strings.Join(left, " ") != c.left || len(gone) > 0 {
				t.Errorf("the start hears of %q that is behind, %q that stays and %q that is gone", behind, left, gone)
			}
			if s.ask(t); c.left == "" {
				want = "KEY=s3cret-new\n"
			}
			s.has(t, "at the start", c.file, want)
			d.ticks(t, 4)
			d.says(t, "then", "")
		})
	}
}

// A start further down than the folder that the file goes with. With the yes for that one it needs none of its own, and without it the
// server asks for the folder of the start, as it does for any.
func TestAStartBelowTheFolderOfItsFile(t *testing.T) {
	for _, root := range []string{"app", "app/api"} {
		t.Run("a yes for "+root, func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, "dev_box")
			if root == "app" {
				h.allow(root, "dev_box")
			}
			d := loose(t, h, "dev_mac")
			s.mkdir(t, "app/api")
			d.settled(t, "app/main.py", "x")
			d.settled(t, "app/api/.env", "KEY=s3cret-old\n")
			d.welcome(t)
			d.ticks(t, 2)
			d.knows(t, "before", "app: api/.env")
			start := func(text string) {
				t.Helper()
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { d.w.Run(ctx); close(done) }()
				d.edit(t, "app/api/.env", text)
				behind, left, gone := d.w.ForStart(ctx, d.w.Spaces()[0], "app/api", "dev_box")
				cancel()
				<-done
				if len(behind)+len(left)+len(gone) > 0 {
					t.Errorf("the start hears of %q that is behind, %q that stays and %q that is gone", behind, left, gone)
				}
				s.ask(t)
			}
			before := len(d.hub.calls)
			start("KEY=s3cret-new\n")
			if root == "app" {
				s.has(t, "at the start", "app/api/.env", "KEY=s3cret-new\n")
				d.knows(t, "then", "app: api/.env")
				return
			}
			s.has(t, "without a yes", "app/api/.env", "-")
			if len(d.w.wake) == 0 && !slices.Contains(d.hub.calls[before:], "projects") {
				t.Error("no look comes after it")
			}
			h.allow(root, "dev_box")
			start("KEY=s3cret-newest\n")
			s.has(t, "after the yes", "app/api/.env", "KEY=s3cret-newest\n")
			d.welcome(t)
			d.says(t, "then", "")
			d.knows(t, "then", "app/api: .env")
		})
	}
}

// A new file right before a start in the linked folder, further down than anything known.
func TestAStartRightAfterANewFile(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "dev_box")
	d := loose(t, h, "dev_mac")
	s.mkdir(t, "clients/acme")
	d.settled(t, "clients/acme/readme", "x")
	d.welcome(t)
	d.ticks(t, 2)
	d.edit(t, "clients/acme/.env", "KEY=s3cret-one\n")
	d.meets(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { d.w.Run(ctx); close(done) }()
	behind, left, _ := d.w.ForStart(ctx, d.w.Spaces()[0], "", "dev_box")
	cancel()
	<-done
	s.ask(t)
	if len(behind)+len(left) > 0 {
		t.Errorf("behind %q, left %q", behind, left)
	}
	s.has(t, "at the start", "clients/acme/.env", "KEY=s3cret-one\n")
}

// The owner makes one folder of two, by the command while the daemon runs, also of a place whose file came from another computer.
func TestForgetWhileTheDaemonRuns(t *testing.T) {
	for _, by := range []string{"the one that sent it", "the other one"} {
		for _, anew := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, new start %v", by, anew), func(t *testing.T) {
				o := newHome(t)
				d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
				for _, c := range []*desk{d, other} {
					c.projects, c.synced = []contract.Project{workspace()}, true
					c.settled(t, "tools/sub/readme", "x")
				}
				d.settled(t, "tools/sub/.env", "KEY=s3cret-low\n")
				for _, c := range []*desk{d, other} {
					c.welcome(t)
					c.ticks(t, 2)
				}
				d.settled(t, "tools/.env", "KEY=s3cret-up\n")
				for _, c := range []*desk{d, other} {
					c.ticks(t, 4)
					c.welcome(t)
				}
				if got, want := o.places(), []string{"tools/sub: .env", "tools: .env"}; !slices.Equal(got, want) {
					t.Fatalf("before: the hub has %q, want %q", got, want)
				}
				c := d
				if by == "the other one" {
					c = other
				}
				if err := c.command().Forget(t.Context(), contract.ValuesProject{SpaceID: spc, Root: "tools/sub"}); err != nil {
					t.Fatal(err)
				}
				if anew {
					c.restart()
				}
				c.welcome(t)
				c.ticks(t, 4)
				if got := o.places(); !slices.Contains(got, "tools: sub/.env") {
					t.Errorf("then the hub has %q", got)
				}
				c.says(t, "then", "")
				c.hub.calls = nil
				c.ticks(t, 2*searchTicks)
				c.asked(t, "at rest")
			})
		}
	}
}

// A rule leaves a folder out after its values went. What is edited there waits for nothing.
func TestARuleAfterTheValuesWent(t *testing.T) {
	for _, root := range []string{"shop", "tools", "tools/sub"} {
		t.Run(root, func(t *testing.T) {
			d := loose(t, newHub(), "dev_mac")
			d.settled(t, root+"/readme", "x")
			d.settled(t, root+"/.env", "KEY=s3cret-one\n")
			d.welcome(t)
			d.ticks(t, 2)
			d.edit(t, ".lunafoldignore", root+"/\n")
			if root == "shop" {
				d.projects = d.projects[1:] // the file sync took it away from the hub
			}
			d.ticks(t, 4)
			d.edit(t, root+"/.env", "KEY=s3cret-two\n")
			for _, n := range []int{1, 4, 2 * searchTicks} {
				d.ticks(t, n)
				d.says(t, "then", "")
			}
			d.hub.calls = nil
			d.ticks(t, 2*searchTicks)
			d.asked(t, "at rest")
			d.remove(t, ".lunafoldignore")
			d.ticks(t, 4)
			d.says(t, "without the rule", "")
			if !slices.Contains(d.hub.calls, "put "+root+"/.env") {
				t.Errorf("without the rule the edit did not go: %q", d.hub.calls)
			}
		})
	}
}

// A rule file that cannot be read may leave the folder's files out. They wait, named, until it can be read.
func TestAFolderWithoutGitWhoseRulesCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a file without rights is read here")
	}
	for _, c := range []struct {
		file string
		went bool // before the rule file changed
	}{{"tools/.env", false}, {"tools/.env", true}, {"tools/sub/.env", true}} {
		t.Run(fmt.Sprintf("%s, went before %v", c.file, c.went), func(t *testing.T) {
			d := loose(t, newHub(), "dev_mac")
			d.settled(t, "tools/readme", "x")
			d.settled(t, "tools/.lunafoldignore", "dist/\n")
			if c.went {
				d.settled(t, c.file, "KEY=s3cret-one\n")
				d.welcome(t)
				d.ticks(t, 2)
			}
			rules := filepath.Join(d.space, "tools/.lunafoldignore")
			if err := os.Chmod(rules, 0); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(rules, 0o600)
			d.edit(t, c.file, "KEY=s3cret-two\n")
			d.welcome(t)
			d.ticks(t, 4)
			d.says(t, "then", "The values of "+c.file+" wait to go up.")
			if err := os.Chmod(rules, 0o600); err != nil {
				t.Fatal(err)
			}
			d.ticks(t, 2*searchTicks)
			d.says(t, "it can be read again", "")
			d.knows(t, "it can be read again", "tools: "+strings.TrimPrefix(c.file, "tools/"))
		})
	}
}

// What an editor leaves beside an environment file is none, and no line names it.
func TestTheFileOfAnEditor(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "tools/.env", "KEY=s3cret-two\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.hub.calls = nil
	for _, file := range []string{"shop/.env.swp", "tools/.env.swo", "tools/sub/.env.local.swp", "alone/.env.swp"} {
		d.edit(t, file, "KEY=s3cret-swap\n")
	}
	for range 4 {
		d.ticks(t, 1)
		d.says(t, "an editor is open", "")
	}
	d.ticks(t, searchTicks)
	d.knows(t, "then", "shop: .env", "tools: .env")
	for _, call := range d.hub.calls {
		if strings.HasPrefix(call, "put") {
			t.Errorf("the hub was asked %q", d.hub.calls)
		}
	}
}
