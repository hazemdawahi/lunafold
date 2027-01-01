package values

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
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

// loose is a desk whose hub lists one repository, shop, and the linked folder.
func loose(t *testing.T, h *hub, id string) *desk {
	d := newDesk(t, h, id)
	d.projects = []contract.Project{listed("shop"), workspace()}
	d.write(t, "shop/.git/HEAD", "x")
	return d
}

// An environment file in a folder without git goes by itself, and comes to the other computer. Then nobody asks any more.
func TestAFolderWithoutGit(t *testing.T) {
	o := newHome(t)
	d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	for _, c := range []*desk{d, other} {
		c.projects = []contract.Project{listed("shop"), workspace()}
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

// A new file waits for the search, or for no more than a moment when the file sync met it.
func TestHowSoonAFolderWithoutGitGoes(t *testing.T) {
	for _, c := range []struct {
		name string
		said bool
		in   int // ticks
	}{{"alone", false, searchTicks + 2}, {"the file sync met it", true, 3}} {
		t.Run(c.name, func(t *testing.T) {
			d := loose(t, newHub(), "dev_mac")
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			d.settled(t, "clients/acme/readme", "x")
			d.settled(t, "shop/apps/web/readme", "x")
			d.welcome(t)
			d.ticks(t, 4)
			for _, file := range []string{"clients/acme/.env", "shop/apps/web/.env"} {
				d.edit(t, file, "KEY=s3cret-two\n")
				if c.said {
					d.w.Search()
				}
				d.ticks(t, c.in)
				if !d.sent(file) {
					t.Errorf("the hub does not have %s", file)
				}
			}
		})
	}
}

// While the hub is away the status names a file in such a folder from the search on.
func TestAFolderWithoutGitWaits(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	d.ticks(t, 2)
	d.hub.before = func(string) error { return contract.NewError(contract.CodeUnavailable, "down") }
	d.edit(t, "tools/.env", "KEY=s3cret-two\n")
	d.w.Search()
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
		d.ticks(t, searchTicks+3)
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
		d.knows(t, "before the search", ": .env")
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
	first.projects, d.projects = []contract.Project{workspace()}, []contract.Project{workspace()}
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

// The line where a search came to its limit.
func TestTheLineOfASearchThatStopped(t *testing.T) {
	d := loose(t, newHub(), "dev_mac")
	d.w.cut.Store(true)
	d.says(t, "the folders without git", "Lunafold looked for .env files at 50000 files and folders outside your Git projects and stopped there. "+
		"The values of a file further down may be missing on your other machines. To send them, run in the folder of that file: lunafold values send")
	lines := stayLines([]Report{{Project: contract.ValuesProject{SpaceID: spc, Root: "data"}, Cut: true},
		{Project: contract.ValuesProject{SpaceID: spc, Root: "shop"}, Cut: true, git: true}, {Project: contract.ValuesProject{SpaceID: spc, Root: "small"}}})
	if len(lines) != 2 || !strings.Contains(lines[0], " in data and") || !strings.HasSuffix(lines[0], "lunafold values send") ||
		!strings.Contains(lines[1], " in shop and") || !strings.Contains(lines[1], ".lunafoldignore") {
		t.Errorf("the status says %q", lines)
	}
}

// What the last look passed by syncs again: a rule no longer leaves its folder out. It goes without a new connection.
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
				in := 3
				if how == "gone" {
					d.remove(t, ".lunafoldignore")
					d.touch(t, ".", -time.Hour)
				} else {
					d.write(t, ".lunafoldignore", "dist/\n") // in its place: the folder's time says nothing
					in = searchTicks + 2
				}
				d.ticks(t, in)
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
