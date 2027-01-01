package values

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// moves is `mv from to` on one computer, and what the hub and the file sync then do on the others: the environment files stay
// at the old place, as everything that does not sync.
func (o *home) moves(t *testing.T, from, to string, d *desk, others ...*desk) {
	t.Helper()
	if err := os.Rename(filepath.Join(d.space, from), filepath.Join(d.space, to)); err != nil {
		t.Fatal(err)
	}
	o.moved(from, d.DeviceID)
	d.projects = []contract.Project{listed(to)}
	for _, other := range others {
		other.remove(t, from+"/.git")
		other.write(t, to+"/.git/HEAD", "x")
		other.projects = d.projects
	}
}

// at is what the hub has of a file, to change it.
func (o *home) at(root, name string) *contract.ValuesFile {
	return &o.files[slices.IndexFunc(o.files, func(f contract.ValuesFile) bool { return f.ValuesFileRef == fileRef(root, name) })]
}

// Another project comes to the place of one that moved away. The environment file of the first still lies there on the other
// computer, and is none of the second: it does not go out as that one's, and does not keep the second one's from coming.
func TestAPlaceThatIsUsedAgain(t *testing.T) {
	const first, second = "DB=s3cret-first\n", "DB=s3cret-second\nNEW=s3cret-new\n"
	for name, c := range map[string]struct {
		his   string // what the owner made of the file on the other computer
		apart bool   // others can read that computer since
		want  string
	}{
		"as Lunafold wrote it":          {"", false, second},
		"the owner changed it":          {"DB=s3cret-his\n", false, "DB=s3cret-his\n# From MacBook-Pro (Lunafold)\nNEW=s3cret-new\n"},
		"others can read it since then": {"", true, first},
	} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			old := o.add(t, "dev_pro", "MacBook-Pro")
			young := o.add(t, "dev_air", "MacBook-Air")
			old.settled(t, "shop/.env", first)
			old.welcome(t)
			young.welcome(t)
			young.has(t, "the first project", "shop/.env", first)
			if c.his != "" {
				young.edit(t, "shop/.env", c.his)
				young.ticks(t, 4)
			}
			if c.apart {
				young.w.System = func(context.Context) contract.ValuesApart { return contract.ValuesShared }
				young.w.Apart(t.Context())
			}

			o.moves(t, "shop", "shop-v1", old, young)
			young.welcome(t)
			if k := young.kept(".env"); k.Root != "shop" || k.Why != WhyPast {
				t.Errorf("the owner's terminal has %+v", k)
			}
			for _, d := range []*desk{old, young} {
				d.write(t, "shop/.git/HEAD", "x")
				d.projects = append(d.projects, listed("shop"))
			}
			young.ticks(t, 4)
			young.welcome(t) // before the other one sent anything of the new project
			if f := o.file("shop", ".env"); f.By == "dev_air" && len(f.Names) > 0 {
				t.Errorf("the file of the first project went out as the second one's: %+v", f)
			}
			old.edit(t, "shop/.env", second)
			old.ticks(t, 4)
			old.welcome(t)
			young.welcome(t)
			young.has(t, "the second project", "shop/.env", c.want)
			if !c.apart {
				young.has(t, "the project that moved", "shop-v1/.env", first)
			}

			// A third computer gets the second project's from the first one, whatever the other one has.
			third := o.add(t, "dev_mini", "Mac-mini")
			third.projects = young.projects
			third.write(t, "shop-v1/.git/HEAD", "x")
			young.welcome(t)
			third.welcome(t)
			if data, err := os.ReadFile(filepath.Join(third.space, "shop/.env")); err == nil && strings.Contains(string(data), "s3cret-first") {
				t.Errorf("the third computer has the first project's value: %q", data)
			}
			old.welcome(t)
			third.welcome(t)
			third.has(t, "a third computer", "shop/.env", second)
		})
	}
}

// The hub knows nothing of a place any more, as after a project was gone for a day and forgotten. What this computer took there
// before keeps nothing out: versions are like stamps, so the next one is higher.
func TestAPlaceThatTheHubForgot(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	young.welcome(t)
	young.has(t, "the first project", "shop/.env", "A=s3cret-1\n")
	young.remove(t, "shop")
	o.files = nil
	o.first.clock.Advance(contract.ValuesForgetAfterMs * 1e6)
	third := o.add(t, "dev_mini", "Mac-mini")
	third.settled(t, "shop/.env", "B=s3cret-2\n")
	young.write(t, "shop/.git/HEAD", "x")
	third.welcome(t)
	if c := o.file("shop", ".env").Copies; len(c) != 3 || slices.ContainsFunc(c, func(c contract.ValuesCopy) bool { return c.Version < third.clock.Now().UnixMilli() }) {
		t.Fatalf("the hub has %+v", c)
	}
	young.welcome(t)
	young.has(t, "another project at its place", "shop/.env", "B=s3cret-2\n")
}

// The file sync brings plain files first, and what is in .git/worktrees and .git/modules last. Until then nobody can say
// whether git tracks the file, so it waits, and comes as soon as the folder is there.
func TestARepositoryThatIsNotWholeYet(t *testing.T) {
	for name, c := range map[string]struct{ folder, git string }{
		"a worktree":  {"wt", "shop/.git/worktrees/wt"},
		"a submodule": {"shop/sub", "shop/.git/modules/sub"},
	} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			old := o.add(t, "dev_pro", "MacBook-Pro")
			young := o.add(t, "dev_air", "MacBook-Air")
			link := func(d *desk) { // git writes the whole path for a worktree
				to := filepath.ToSlash(filepath.Join(d.space, c.git))
				if name == "a submodule" {
					to = "../.git/modules/sub"
				}
				d.write(t, c.folder+"/.git", "gitdir: "+to+"\n")
			}
			old.write(t, c.git+"/HEAD", "x")
			link(old)
			old.settled(t, c.folder+"/.env", "A=s3cret-1\n")
			if name == "a worktree" { // the hub does not list a submodule
				old.projects = append(old.projects, contract.Project{SpaceID: spc, Root: c.folder, Kind: contract.ProjectWorktree, State: contract.ProjectPresent})
			}
			young.projects = old.projects
			old.welcome(t)
			link(young)
			young.welcome(t)
			young.ticks(t, 2)
			young.has(t, "before its repository is whole", c.folder+"/.env", "-")
			if o.has(c.folder, ".env", "dev_air") {
				t.Error("the hub counts it as here")
			}
			young.hub.calls = nil
			young.ticks(t, 5)
			young.asked(t, "while it waits")
			young.write(t, c.git+"/HEAD", "x")
			young.write(t, c.git+"/index", string(indexWith("main.go")))
			young.ticks(t, 1)
			young.has(t, "when it is whole", c.folder+"/.env", "A=s3cret-1\n")
			if !o.has(c.folder, ".env", "dev_air") {
				t.Errorf("the hub still waits: %+v", o.file(c.folder, ".env"))
			}
		})
	}
}

// Something passing keeps the index from being read: that is no reason to leave the file out for good.
func TestAnIndexThatCannotBeReadNow(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	// A folder at its place cannot be read as an index, on every system and for every user.
	young.write(t, "shop/.git/index/x", "x")
	young.welcome(t)
	young.has(t, "while it cannot be read", "shop/.env", "-")
	if k := young.kept(".env"); k.Name != "" || o.has("shop", ".env", "dev_air") {
		t.Errorf("done already: %+v, the hub has %+v", k, o.file("shop", ".env"))
	}
	young.remove(t, "shop/.git/index")
	young.write(t, "shop/.git/index", string(indexWith("main.go")))
	young.ticks(t, 8)
	young.has(t, "when it can be read", "shop/.env", "A=s3cret-1\n")
}

// Blog and blog are two projects of a Linux computer, and one folder on the disk of most Macs and PCs. The one that is there
// gets its own values, and the other one waits.
func TestTwoNamesThatTheDiskFolds(t *testing.T) {
	o := newHome(t)
	young := o.add(t, "dev_air", "MacBook-Air")
	young.write(t, "Blog/.git/HEAD", "x")
	if _, err := os.Lstat(filepath.Join(young.space, "blog")); err != nil {
		t.Skip("this disk tells them apart")
	}
	for i, root := range []string{"Blog", "blog"} { // no disk here holds both, so each is on a computer of its own
		old := o.add(t, []string{"dev_one", "dev_two"}[i], "PC")
		old.write(t, root+"/.git/HEAD", "x")
		old.projects = []contract.Project{listed(root)}
		old.settled(t, root+"/.env", "OF=s3cret-"+root+"\n")
		old.welcome(t)
	}
	young.projects = []contract.Project{listed("Blog"), listed("blog")}
	young.welcome(t)
	young.ticks(t, 4)
	young.has(t, "the project that is there", "Blog/.env", "OF=s3cret-Blog\n")
	if o.has("blog", ".env", "dev_air") || !o.has("Blog", ".env", "dev_air") {
		t.Errorf("the hub has %+v and %+v", o.file("Blog", ".env"), o.file("blog", ".env"))
	}
}

// A folder of a project became a project of its own while the new computer waited: two copies name one path, and the inner
// project's counts.
func TestTwoProjectsNameOnePath(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/api/.env", "KEY=s3cret-before\n")
	old.welcome(t)
	outer := copyOf{fileRef("shop", "api/.env"), "dev_air"}
	was, sealed := o.file("shop", "api/.env"), o.sealed[outer]
	old.write(t, "shop/api/.git/HEAD", "x")
	old.edit(t, "shop/api/.env", "KEY=s3cret-after\n")
	old.projects = append(old.projects, listed("shop/api"))
	old.ticks(t, 4)
	old.welcome(t)
	// A third computer that knows nothing of it yet seals the outer one again.
	*o.at("shop", "api/.env"), o.sealed[outer] = was, sealed
	young.projects = old.projects
	young.write(t, "shop/api/main.go", "x")
	young.welcome(t)
	young.has(t, "before the inner .git is there", "shop/api/.env", "-")
	young.write(t, "shop/api/.git/HEAD", "x")
	young.ticks(t, 4)
	young.welcome(t)
	young.has(t, "the inner project's own", "shop/api/.env", "KEY=s3cret-after\n")
	if waits(o.file("shop", "api/.env"))+waits(o.file("shop/api", ".env")) != 0 {
		t.Errorf("the hub still waits: %+v", o.files)
	}
}

// Repositories at every depth are projects of their own, also those that the hub does not list, and their files come back to
// the same places.
func TestRepositoriesInsideRepositories(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	folders := []string{"shop", "shop/vendor/a", "shop/vendor/a/deep/er/b"}
	for i, folder := range folders {
		old.write(t, folder+"/.git/HEAD", "x")
		old.settled(t, folder+"/web/.env", "AT=s3cret-"+string(rune('0'+i))+"\n")
		young.write(t, folder+"/.git/HEAD", "x")
		young.write(t, folder+"/web/main.go", "x")
	}
	old.welcome(t)
	young.welcome(t)
	for i, folder := range folders {
		young.has(t, "at every depth", folder+"/web/.env", "AT=s3cret-"+string(rune('0'+i))+"\n")
		if !o.has(folder, "web/.env", "dev_air") {
			t.Errorf("%s: the hub has %+v", folder, o.file(folder, "web/.env"))
		}
	}
}

// A file that stays on its computer is told with its reason, so that nobody counts it as brought. When the reason is gone it
// comes like any other.
func TestFilesThatStayOnTheirComputer(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.write(t, "shop/.git/index", string(indexWith("web/.env")))
	old.settled(t, "shop/web/.env", "A=s3cret-tracked\n")
	old.settled(t, "shop/.env.big", strings.Repeat("A=s3cret-big\n", contract.ValueFileMaxBytes/12))
	old.settled(t, "shop/.env.bytes", "A=s3cret\x00")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	if runtime.GOOS != "windows" { // a name that no other computer can have: the hub takes no such path
		old.settled(t, `shop/.env.back\slash`, "A=s3cret\x00")
	}
	old.welcome(t)
	for name, why := range map[string]string{"web/.env": envfile.WhyTracked, ".env.big": envfile.WhyTooLarge, ".env.bytes": envfile.WhyNotText, ".env": ""} {
		if f := o.file("shop", name); f.Left != why || f.By != "dev_pro" || (why != "") != (len(f.Names)+len(f.Copies) == 0) {
			t.Errorf("%s: the hub has %+v, want %q", name, f, why)
		}
	}
	if len(o.files) != 4 {
		t.Errorf("the hub lists %+v", o.files)
	}
	puts := len(o.puts)
	old.ticks(t, 4)
	old.welcome(t)
	if len(o.puts) != puts {
		t.Errorf("told twice: %+v", o.puts[puts:])
	}
	young.welcome(t)
	young.has(t, "one that stays", "shop/web/.env", "-")

	old.remove(t, "shop/.git/index")
	old.edit(t, "shop/.env.big", "A=s3cret-small\n")
	old.remove(t, "shop/.env.bytes")
	old.ticks(t, 4)
	old.welcome(t)
	young.welcome(t)
	for name, want := range map[string]string{"web/.env": "A=s3cret-tracked\n", ".env.big": "A=s3cret-small\n", ".env.bytes": "-"} {
		if f := o.file("shop", name); f.Left != "" {
			t.Errorf("%s: the hub still has %+v", name, f)
		}
		if name == "web/.env" {
			young.write(t, "shop/web/main.go", "x")
			young.ticks(t, 1)
		}
		young.has(t, "after the reason was gone", "shop/"+name, want)
	}
}
