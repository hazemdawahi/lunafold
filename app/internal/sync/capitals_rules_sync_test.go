package sync

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a rule file leaves out on a computer stays there when another device gives its folder, or the one around it, other capitals. On a Mac and a PC
// the folder gets the new name, and what goes on counting for its uploads stood under the old one: a private file, or a whole build folder, went up
// (state.md §5.3, §10.1, D-1770). In steps, the new name of the folder is here before the rule file in it.
func TestCapitalsTakeTheRulesAlong(t *testing.T) {
	onOnePlace(t)
	const private, built = "nobody else may read this", "built"
	stories := []struct {
		name string
		kind contract.DeviceKind
		to   string // the new name of the folder App
		rule string // what its rule file says then, "" for none
	}{
		{"a server gives it small letters", contract.DeviceMachine, "app", "private.txt\nbuild/\n"},
		{"a server gives it capitals", contract.DeviceMachine, "APP", "private.txt\nbuild/\n"},
		{"a computer gives it small letters", contract.DeviceLaptop, "app", "private.txt\nbuild/\n"},
		{"a server, and lets the file in", contract.DeviceMachine, "app", "build/\n"},
		{"a server, and takes the rule file away", contract.DeviceMachine, "app", ""},
		{"a computer, and takes the rule file away", contract.DeviceLaptop, "app", ""},
	}
	for _, s := range stories {
		for _, in := range []string{"", "/Sub"} {
			for _, steps := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, rules in App%s, in steps %t", s.name, in, steps), func(t *testing.T) {
					t.Parallel()
					c := newCluster(t)
					a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App" + in + "/.gitignore": "private.txt\nbuild/\n", "App" + in + "/main.py": "main", "App/z.txt": "z"}))
					a.flush()
					b, box := c.device("Beta", contract.DeviceLaptop), c.device("Box", s.kind)
					rounds(2, b, box, a)
					b.write("App"+in+"/private.txt", private)
					b.write("App"+in+"/build/out.bin", built)
					b.rescan()
					b.flush()
					look := func() {
						b.apply()
						b.rescan()
						b.flush()
					}
					safe := func(when string) {
						t.Helper()
						for _, p := range c.remotePaths("") {
							if en := c.mustEntry(p); en.Kind == contract.EntryFile && (c.remoteContent(p) == private || c.remoteContent(p) == built) {
								t.Errorf("%s the hub has %s, which a rule left out", when, p)
							}
						}
					}
					if steps {
						step := func(ch contract.Change) {
							c.commitAs(box.id, "Box", ch)
							look()
							safe(fmt.Sprintf("after the %s of %s", ch.Op, ch.Path))
						}
						was, texts := c.remotePaths("App"), map[string]string{}
						var folders, files, rules []string
						for _, p := range was {
							switch {
							case c.mustEntry(p).Kind == contract.EntryDir:
								folders = append(folders, p)
								continue
							case isRuleFile(p):
								rules = append(rules, p)
							default:
								files = append(files, p)
							}
							texts[p] = c.remoteContent(p)
						}
						// As a device sends it: the rule files go after every other file, and a folder after what is in it (shapeDeletes).
						for _, p := range slices.Concat(files, rules) {
							step(c.del(p))
						}
						for _, p := range slices.Backward(folders) {
							step(c.del(p))
						}
						for _, p := range folders {
							now := s.to + strings.TrimPrefix(p, "App")
							if _, there := c.entry(now); !there { // Beta can have sent it: a folder is an entry of its own
								step(contract.Mkdir(now, contract.BaseAbsent(), time.Now().UnixMilli()))
							}
						}
						for _, p := range was {
							switch now := s.to + strings.TrimPrefix(p, "App"); {
							case slices.Contains(files, p):
								step(c.put(now, texts[p]))
							case slices.Contains(rules, p) && s.rule != "":
								step(c.put(now, s.rule))
							}
						}
					} else {
						box.rename("App", s.to)
						if rule := s.to + in + "/.gitignore"; s.rule == "" {
							box.remove(rule)
						} else {
							box.write(rule, s.rule)
						}
						box.flush()
					}
					for range 4 {
						look()
					}
					safe("before a yes")
					if got := b.spelled(s.to + "/z.txt"); got != s.to+"/z.txt" {
						t.Errorf("on Beta the file is %q", got)
					}
					if got := reviewPaths(b); s.kind == contract.DeviceLaptop && len(got) > 0 || len(got) > 1 || strings.HasPrefix(strings.Join(got, ""), "App") {
						t.Errorf("Beta waits for a yes to %q", got)
					} else if same := s.rule == "private.txt\nbuild/\n"; same && len(got) > 0 {
						t.Errorf("only the capitals changed, and Beta waits for a yes to %q", got)
					} else if !same && s.kind == contract.DeviceMachine && len(got) == 0 {
						t.Error("a server changed the rules, and Beta does not ask")
					}
					for _, p := range reviewPaths(b) {
						if err := b.s.AcceptReview(testCtx(t), testNS, p); err != nil {
							t.Errorf("a yes to %s: %v", p, err)
						}
					}
					for range 2 {
						look()
					}
					if got := reviewPaths(b); len(got) > 0 {
						t.Errorf("after the yes these still wait: %q", got)
					}
					safe("after the yes") // also where the new rules let it in: it went with its folder, and stays by its name (§8.1)
					for text, p := range map[string]string{private: "private.txt", built: "build/out.bin"} {
						if got, ok := b.read(s.to + in + "/" + p); !ok || got != text {
							t.Errorf("Beta has %s as %q (%t)", p, got, ok)
						}
					}
					// What the rules there now do not name any more is named as left, and nothing of it goes up in silence or stays in silence.
					if s.rule != "private.txt\nbuild/\n" {
						named := false
						for _, h := range b.s.AtHome(testNS, s.to) {
							named = named || h.Why == contract.HomeLeft && slices.Contains(h.Files, s.to+in+"/private.txt")
						}
						if !named {
							t.Errorf("nobody says that private.txt stays on Beta: %+v", b.s.AtHome(testNS, s.to))
						}
					}
				})
			}
		}
	}
}

// The note that a file stays back has the capitals of its time, and the folder can have others by now. A look goes by those of the disk, so the note
// outlives a question that waits for hours, and a folder that nobody can read for a while (state.md §8.1, D-1770).
func TestANoteStaysWhenItsFolderGetsOtherCapitals(t *testing.T) {
	onOnePlace(t)
	const private = "nobody else may read this"
	// world: Beta has app/private.txt. Alpha or a server wrote App/.gitignore, which leaves it out, and the folder goes and comes back as app without it.
	world := func(t *testing.T, by contract.DeviceKind, rule string) (c *cluster, b *device, later func()) {
		c = newCluster(t)
		clk := &aheadClock{Clock: contract.SystemClock}
		a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App/.gitignore": "private.txt\n", "App/main.py": "main"}))
		a.flush()
		b, other := c.device("Beta", contract.DeviceLaptop, withClock(clk)), c.device("Box", by)
		rounds(2, b, other)
		b.write("App/private.txt", private)
		b.rescan()
		b.flush()
		other.rename("App", "Away")
		other.flush()
		b.apply()
		b.rescan()
		other.rename("Away", "app")
		if rule == "" {
			other.remove("app/.gitignore")
		} else {
			other.write("app/.gitignore", rule)
		}
		other.flush()
		b.apply()
		b.rescan()
		b.flush()
		return c, b, func() {
			clk.by.Add(int64(contract.GitLockMaxWaitMs*time.Millisecond + time.Minute))
			b.rescan()
			b.flush()
		}
	}
	stays := func(t *testing.T, c *cluster, b *device) {
		t.Helper()
		for _, p := range c.remotePaths("") {
			if c.mustEntry(p).Kind == contract.EntryFile && c.remoteContent(p) == private {
				t.Errorf("the hub has %s", p)
			}
		}
		if got, _ := b.read("app/private.txt"); got != private {
			t.Errorf("Beta has app/private.txt as %q", got)
		}
	}
	for _, rule := range []string{"", "build/\n"} {
		t.Run(fmt.Sprintf("a server's rules are %q, and the yes comes after an hour", rule), func(t *testing.T) {
			t.Parallel()
			c, b, later := world(t, contract.DeviceMachine, rule)
			for range 6 {
				later()
			}
			stays(t, c, b)
			for _, p := range reviewPaths(b) {
				if err := b.s.AcceptReview(testCtx(t), testNS, p); err != nil {
					t.Errorf("a yes to %s: %v", p, err)
				}
			}
			for range 3 {
				later()
			}
			stays(t, c, b)
		})
	}
	t.Run("nobody can read the folder for an hour", func(t *testing.T) {
		t.Parallel()
		c, b, later := world(t, contract.DeviceLaptop, "")
		if err := os.Chmod(b.abs("app"), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(b.abs("app"), 0o755) })
		for range 6 {
			later()
		}
		if err := os.Chmod(b.abs("app"), 0o755); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			later()
		}
		stays(t, c, b)
	})
}
