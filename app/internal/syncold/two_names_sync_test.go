package sync

import (
	"context"
	"os"
	"runtime"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Two names that this disk takes for one, with the same text (state.md §5.3, D-704): one is here, and both stay in the space.
func TestTwoNamesWithOneTextOnADiskThatFolds(t *testing.T) {
	if !detectFold(t.TempDir()) {
		t.Skip("this disk tells the two names apart")
	}
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			c.base.SetCaseInsensitive(testNS, false)
			c.commitAs("dev_linux", "Linux", c.fileChange("d/README.md", "one text", contract.BaseAbsent()),
				c.fileChange("d/readme.md", "one text", contract.BaseAbsent()))
			d := c.device("Mac", kind, withCaseSensitiveSpace())
			d.flush()
			d.rescan()
			d.flush()
			for _, p := range []string{"d/README.md", "d/readme.md"} {
				if _, ok := c.entry(p); !ok {
					t.Errorf("the space lost %s", p)
				}
			}
			d.mustRead("d/README.md", "one text")
		})
	}
}

// foldsNames skips a test about a disk that takes two spellings of a name for one.
func foldsNames(t *testing.T) {
	t.Helper()
	if !detectFold(t.TempDir()) {
		t.Skip("this disk tells the two names apart")
	}
}

// twoNames is a space that holds both, with one text.
func twoNames(t *testing.T) *cluster {
	c := newCluster(t)
	c.base.SetCaseInsensitive(testNS, false)
	c.commitAs("dev_linux", "Linux", c.put("d/README.md", "one text"), c.put("d/readme.md", "one text"))
	return c
}

func (c *cluster) bothNames(t *testing.T, d *device) {
	t.Helper()
	for _, p := range []string{"d/README.md", "d/readme.md"} {
		if _, ok := c.entry(p); !ok {
			t.Errorf("the space lost %s", p)
		}
	}
	if del := d.askedDeletes(); len(del) > 0 {
		t.Errorf("it deleted %q", del)
	}
	if n := d.names("d"); len(n) != 1 {
		t.Errorf("the folder holds %q", n)
	}
}

func TestTwoNamesAndAKill(t *testing.T) {
	foldsNames(t)
	everyKillOf(t, 4, func(t *testing.T, kill func() (func() bool, func())) bool {
		c := twoNames(t)
		var dead func() bool
		var over func()
		d := c.device("Mac", contract.DeviceLaptop, withCaseSensitiveSpace(), withBefore(func(*device) { dead, over = kill() }))
		d.stop()
		over()
		d.start()
		d.flush()
		d.rescan()
		d.flush()
		c.bothNames(t, d)
		return dead()
	})
}

// The one that is here goes, or takes the other's name: the space's other name comes here in its place.
func TestTwoNamesOneGoes(t *testing.T) {
	foldsNames(t)
	c := twoNames(t)
	d := c.device("Mac", contract.DeviceLaptop, withCaseSensitiveSpace())
	d.flush()
	c.bothNames(t, d)
	here, other := "README.md", "readme.md"
	if d.names("d")[0] != here {
		here, other = other, here
	}
	c.commitAs("dev_linux", "Linux", c.del("d/"+here), c.put("d/"+other, "another text"))
	d.apply()
	d.rescan()
	d.flush()
	if n := d.names("d"); !slices.Equal(n, []string{other}) {
		t.Fatalf("the folder holds %q, want %q", n, other)
	}
	d.mustRead("d/"+other, "another text")
	if w := d.warnings(contract.WarnUnsafePath); len(w) != 0 {
		t.Errorf("warnings %v", w)
	}
}

// One person changes the case of a name, and it arrives as that.
func TestANewCaseOfAName(t *testing.T) {
	foldsNames(t)
	for _, sensitive := range []bool{true, false} {
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, !sensitive)
		c.commitAs("dev_linux", "Linux", c.put("src/Button.tsx", "button"))
		var opts []deviceOption
		if sensitive {
			opts = append(opts, withCaseSensitiveSpace())
		}
		d := c.device("Mac", contract.DeviceLaptop, opts...)
		d.flush()
		c.commitAs("dev_linux", "Linux", c.del("src/Button.tsx"), c.fileChange("src/button.tsx", "button", contract.BaseAbsent()))
		d.apply()
		d.rescan()
		d.flush()
		if n := d.names("src"); !slices.Equal(n, []string{"button.tsx"}) {
			t.Errorf("the folder holds %q", n)
		}
		if del, w := d.askedDeletes(), d.warnings(contract.WarnUnsafePath); len(del)+len(w) > 0 {
			t.Errorf("it deleted %q and warns %v", del, w)
		}
	}
}

// The folder of the computer that joins has the file in other letters, with the same text: it takes the name that the space
// has, and nobody is asked or told. With another text both stay, and the line that exists names it.
func TestAFileThatIsHereInOtherLetters(t *testing.T) {
	foldsNames(t)
	for _, text := range []string{"one text", "another text"} {
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, false)
		c.commitAs("dev_linux", "Linux", c.put("d/readme.md", "one text"))
		d := c.device("Mac", contract.DeviceLaptop, withCaseSensitiveSpace(), withFiles(map[string]string{"d/README.md": text}))
		d.flush()
		d.rescan()
		d.flush()
		same := text == "one text"
		if _, ok := c.entry("d/README.md"); ok == same {
			t.Errorf("%s: README.md is in the space: %v", text, ok)
		}
		if got := c.remoteContent("d/readme.md"); got != "one text" {
			t.Errorf("%s: readme.md holds %q", text, got)
		}
		if n := d.names("d"); len(n) != 1 || same != (n[0] == "readme.md") {
			t.Errorf("%s: the folder holds %q", text, n)
		}
		if w := d.warnings(contract.WarnUnsafePath); same != (len(w) == 0) {
			t.Errorf("%s: warnings %v", text, w)
		}
		if del := d.askedDeletes(); len(del) > 0 {
			t.Errorf("%s: it deleted %q", text, del)
		}
	}
}

// Two branches that differ only by case, at one commit.
func TestTwoBranchesWithOneName(t *testing.T) {
	foldsNames(t)
	c := newCluster(t)
	c.base.SetCaseInsensitive(testNS, false)
	c.commitAs("dev_linux", "Linux", append(c.repository("repo", "one"), c.put("repo/.git/refs/heads/Fix", objectID("one")+"\n"),
		c.put("repo/.git/refs/heads/fix", objectID("one")+"\n"))...)
	d := c.device("Mac", contract.DeviceLaptop, withCaseSensitiveSpace())
	for range 2 {
		d.flush()
		d.rescan()
	}
	for _, p := range []string{"repo/.git/refs/heads/Fix", "repo/.git/refs/heads/fix"} {
		if _, ok := c.entry(p); !ok {
			t.Errorf("the space lost the branch %s", p)
		}
	}
	if del := d.askedDeletes(); len(del) > 0 {
		t.Errorf("it deleted %q", del)
	}
}

// The quick question for the spelling of a name says yes only when it is that one, also after the name changed.
func TestTheSpellingOfAName(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only a Mac is asked")
	}
	foldsNames(t)
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.write("Src/In/Button.tsx", "button")
	d.write("other/x.txt", "x")
	so := func(p string, want bool) {
		t.Helper()
		var got bool
		d.onEngine(func(_ context.Context, e *engine) error { got = e.fs.spelledSo(p); return nil })
		if got != want {
			t.Errorf("spelledSo(%q) = %v", p, got)
		}
	}
	so("src/in/button.tsx", false) // the wrong ones first: what a program opened a file by must not count
	so("Src/In/button.tsx", false)
	so("src/In/Button.tsx", false)
	so("Src/In/Button.tsx", true)
	if err := renameDir(d.abs("Src/In/Button.tsx"), d.abs("Src/In/button.tsx")); err != nil {
		t.Fatal(err)
	}
	so("Src/In/Button.tsx", false)
	so("Src/In/button.tsx", true)
	if err := renameDir(d.abs("Src"), d.abs("src")); err != nil {
		t.Fatal(err)
	}
	so("Src/In/button.tsx", false)
	so("src/In/button.tsx", true)
	if err := os.Link(d.abs("other/x.txt"), d.abs("other/Y.txt")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"other/y.txt", "other/X.txt"} {
		so(p, false)
	}
}
