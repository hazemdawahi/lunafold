package sync

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// notHere are the files that a command in folder does not find on d, as "path rule", with the link above when there is one.
func (d *device) notHere(folder string) (out []string) {
	for _, n := range d.s.NotHereIn(testNS, folder) {
		out = append(out, strings.TrimSpace(n.Path+" "+n.Rule+" "+n.Link))
	}
	return out
}

func (d *device) lacks(folder string, want ...string) {
	d.t.Helper()
	if got := d.notHere(folder); !slices.Equal(got, want) {
		d.t.Errorf("%s, in %q: %q, want %q", d.name, folder, got, want)
	}
}

// deletesNothing looks at the whole disk again and again, also after a restart: what a disk cannot hold is no delete.
func (d *device) deletesNothing() {
	d.t.Helper()
	before := d.c.remotePaths("")
	for range 2 {
		d.rescan()
		d.flush()
		d.restart()
		d.flush()
	}
	if got := d.c.remotePaths(""); !slices.Equal(got, before) {
		d.t.Fatalf("%s changed the hub: %q, want %q", d.name, got, before)
	}
}

// A Windows PC names each file of the project that it cannot hold, a folder once with all that is in it. All of them stay in the hub and on
// the machine that can hold them, and one that gets another name there comes.
func TestNotHereInNamesWhatWindowsCannotHold(t *testing.T) {
	c := newCluster(t)
	put := func(paths ...string) {
		for _, p := range paths {
			c.commitAs("dev_linux", "Linux", c.fileChange(p, "of "+p, contract.BaseAbsent()))
		}
	}
	put("shop/ok.py", "shop/src/aux.c", "shop/a:b.txt", "shop/end.", "shop/con/deep/f.txt", "shop/con/g.txt", "blog/ok.md", "nul")
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	server := c.device("Server", contract.DeviceMachine)
	check := func() {
		t.Helper()
		pc.lacks("shop", "shop/a:b.txt windows_char", "shop/con windows_reserved", "shop/end. windows_trailing", "shop/src/aux.c windows_reserved")
		pc.lacks("shop/src", "shop/src/aux.c windows_reserved")
		pc.lacks("shop/con/deep", "shop/con windows_reserved") // the folder of a command itself
		pc.lacks("blog")
		pc.lacks("", "nul windows_reserved", "shop/a:b.txt windows_char", "shop/con windows_reserved", "shop/end. windows_trailing", "shop/src/aux.c windows_reserved")
		if p, rule := pc.s.RefusedIn(testNS, "shop"); p != "" {
			t.Errorf("%s ends a start (%s)", p, rule)
		}
	}
	check()
	pc.deletesNothing()
	check()
	if runtime.GOOS != "windows" { // the disk of this one is real
		server.apply()
		server.deletesNothing()
		server.mustRead("shop/src/aux.c", "of shop/src/aux.c")
		server.mustRead("shop/con/deep/f.txt", "of shop/con/deep/f.txt")
		server.lacks("shop")
	}

	c.commitAs("dev_linux", "Linux", contract.Delete("shop/src/aux.c", contract.BaseVersion(c.mustEntry("shop/src/aux.c").Version), false),
		c.fileChange("shop/src/helper.c", "of shop/src/aux.c", contract.BaseAbsent()))
	pc.apply()
	pc.mustRead("shop/src/helper.c", "of shop/src/aux.c")
	pc.lacks("shop/src")
	if got := pc.s.NotHereIn("spc_other", ""); got != nil {
		t.Errorf("a space that is not here: %v", got)
	}
}

// Two names that a disk takes for one. Each disk holds one of the two, whichever came first there, and names the other one: so two such
// computers can hold different ones, and both see that. The hub and a machine that tells them apart have both.
func TestNotHereInNamesTheOtherTwin(t *testing.T) {
	for name, twins := range map[string][2]string{
		"upper and lower case":  {"shop/README.md", "shop/readme.md"},
		"two forms of a letter": {"shop/notes.txt", "shop/note\u017f.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := strings.TrimPrefix(twins[0], "shop/"), strings.TrimPrefix(twins[1], "shop/")
			if !diskOpens(t, a, b) {
				t.Skip("the test's temp folder tells these names apart")
			}
			c := newCluster(t)
			c.base.SetCaseInsensitive(testNS, false)
			put := func(p string) {
				c.commitAs("dev_linux", "Linux", c.fileChange(p, "of "+p, contract.BaseAbsent()))
			}
			put(twins[0])
			first := c.device("First", contract.DeviceLaptop, withCaseSensitiveSpace())
			put(twins[1])
			first.apply()
			late := c.device("Late", contract.DeviceLaptop, withCaseSensitiveSpace())
			for _, d := range []*device{first, late} {
				d.deletesNothing()
				lacks := d.notHere("shop")
				if len(lacks) != 1 {
					t.Fatalf("%s lacks %q, want one of the two", d.name, lacks)
				}
				other := strings.TrimSuffix(lacks[0], " name_collision")
				has := twins[0]
				if other == has {
					has = twins[1]
				}
				if other != twins[0] && other != twins[1] {
					t.Fatalf("%s lacks %q", d.name, lacks)
				}
				d.mustRead(has, "of "+has) // the text of the one that it does not name
			}
			first.lacks("shop", twins[1]+" name_collision")
			for _, p := range twins {
				if got := c.remoteContent(p); got != "of "+p {
					t.Errorf("the hub has %q in %s", got, p)
				}
			}
			// Once the one that the disk does not hold is gone everywhere, nothing is missing here.
			c.commitAs("dev_linux", "Linux", c.del(twins[1]))
			first.apply()
			first.lacks("shop")
			first.mustRead(twins[0], "of "+twins[0])
		})
	}
}

// A link where the project has a folder, a change that waits for the owner's OK, and a name that the disk refuses.
func TestNotHereInNamesLinksAndReviews(t *testing.T) {
	if !canLink(t) {
		t.Skip("this user may make no links")
	}
	c, a, b := syncedPair(t, map[string]string{"shop/docs/readme.md": "hi", "shop/main.py": "m"})
	b.remove("shop/docs")
	b.symlink("shop/docs", t.TempDir())
	a.write("shop/docs/guide/new.md", "new")
	a.flush()
	b.apply()
	b.lacks("shop", "shop/docs/guide  shop/docs")
	b.lacks("shop/docs", "shop/docs/guide  shop/docs")

	c.kinds["dev_mach"] = contract.DeviceMachine // what a computer signs is the owner's, and waits for nobody
	c.commitAs("dev_mach", "Machine", c.fileChange("shop/.vscode/tasks.json", `{"tasks":[]}`, contract.BaseAbsent()))
	b.apply()
	if got := b.notHere("shop"); !slices.Contains(got, "shop/.vscode/tasks.json review") {
		t.Errorf("a change that waits for an OK is not named: %q", got)
	}
}

// WaitingIn names everything that waits for a command in the project, and nothing of another one.
func TestWaitingInNamesAllThatWaits(t *testing.T) {
	_, a, b := syncedPair(t, map[string]string{"shop/a.py": "1", "shop/lib/b.py": "1", "blog/c.md": "1"})
	cmd := runs(b)
	cmd.begin("shop")
	for _, p := range []string{"shop/a.py", "shop/lib/b.py", "shop/new.py", "blog/c.md"} {
		a.write(p, "2")
	}
	a.flush()
	b.apply()
	want := []string{"shop/a.py", "shop/lib/b.py", "shop/new.py"}
	for _, folder := range []string{"shop", "shop/lib"} {
		if got := b.s.WaitingIn(testNS, folder); !slices.Equal(got, want) || b.s.WaitsIn(testNS, folder) != want[0] {
			t.Errorf("in %s wait %q, first %q, want %q", folder, got, b.s.WaitsIn(testNS, folder), want)
		}
	}
	if got := b.s.WaitingIn(testNS, "blog"); got != nil {
		t.Errorf("in another project wait %q", got)
	}
	cmd.end("shop")
	b.apply()
	if got := b.s.WaitingIn(testNS, "shop"); got != nil {
		t.Errorf("after the end wait %q", got)
	}
}
