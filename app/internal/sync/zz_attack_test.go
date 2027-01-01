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

func hubTexts(c *cluster) map[string]bool {
	texts := map[string]bool{}
	for _, p := range c.remotePaths("") {
		if c.mustEntry(p).Kind == contract.EntryFile {
			texts[c.remoteContent(p)] = true
		}
	}
	return texts
}

// 1: a program holds the rule file, and the device starts again before it lets go.
func TestZZHeldRulesAndAStart(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		for _, free := range []string{"before the start", "after the start", "after two rounds"} {
			for _, first := range []string{"look", "apply"} {
				t.Run(free+", first "+first, func(t *testing.T) {
					h, clk := holdEntries(t), &laterClock{Clock: contract.SystemClock}
					c, mac, pc := leftHome(t, kind, withClock(clk))
					pc.write("p/new.py", "made on the PC")
					everywhere(pc)
					h.stay(".gitignore")
					mac.goes("deleted")
					everywhere(pc)
					pc.mustRead("p/.gitignore", leftRules)
					pc.stop()
					if free == "before the start" {
						h.free()
					}
					if first == "look" {
						pc.start()
					} else {
						pc.begin()
						_, _ = pc.s.Apply(testCtx(t), testNS)
					}
					if free == "after two rounds" {
						pc.goesRound()
						pc.goesRound()
					}
					h.free()
					for i := range 3 {
						clk.by.Store(int64(i+1) * int64(time.Hour))
						everywhere(pc, mac)
					}
					pc.wantNone("p/.gitignore")
					c.noneLeft(pc)
					pc.mustRead("p/new.py", "made on the PC")
				})
			}
		}
	})
}

// 2: rules that stay let a file in which the rule file that goes names. It is new on the PC, and git ignores it nowhere.
func TestZZRulesThatStayLetItIn(t *testing.T) {
	for name, x := range map[string]map[string]string{
		"a .gitignore below":             {"p/.gitignore": "*.pt\n", "p/a/.gitignore": "!own.pt\n"},
		"a .lunafoldignore beside":       {"p/.gitignore": "*.pt\n", "p/.lunafoldignore": "!own.pt\n"},
		"a .lunafoldignore at the top":   {"p/.gitignore": "*.pt\n", ".lunafoldignore": "!own.pt\n"},
		"a .lunafoldignore below, a dir": {"p/.gitignore": "data/\n", "p/a/.lunafoldignore": "!data/\n"},
	} {
		for _, when := range []string{"new", "sent before"} {
			t.Run(name+", "+when, func(t *testing.T) {
				clk := &laterClock{Clock: contract.SystemClock}
				c := newCluster(t)
				mac, pc := c.device("Mac", contract.DeviceLaptop), c.device("PC", contract.DeviceLaptop, withClock(clk))
				for p, text := range x {
					mac.write(p, text)
				}
				mac.write("p/x.txt", "x")
				mac.write("p/a/stays.txt", "s")
				mac.flush()
				pc.apply()
				own := "p/a/own.pt"
				if strings.Contains(name, "dir") {
					own = "p/a/data/own.txt"
				}
				pc.write(own, "a text of the PC")
				if when == "sent before" {
					everywhere(pc)
					if _, ok := c.entry(own); !ok {
						t.Skip("these rules do not let it in")
					}
					pc.write(own, "an edit of the PC")
				} else {
					d := c.device("Check", contract.DeviceLaptop)
					d.apply()
					d.write("p/a/other-own", "")
				}
				mac.remove("p/.gitignore")
				mac.remove("p/x.txt")
				mac.flush()
				pc.apply()
				for i := range 3 {
					clk.by.Store(int64(i) * int64(time.Hour))
					everywhere(pc, mac)
				}
				if en, ok := c.entry(own); !ok {
					t.Errorf("%s stays at home: %v, home %+v", own, c.remotePaths(""), pc.report())
				} else if en.Kind == contract.EntryFile && when == "sent before" && !hubTexts(c)["an edit of the PC"] {
					t.Errorf("the edit of %s stays at home", own)
				}
			})
		}
	}
}

// 3: another branch in two commits, in a linked worktree, or with a shorter rule file.
func TestZZAnotherBranch(t *testing.T) {
	type step map[string]string
	gone := "\x00"
	for name, steps := range map[string][]step{
		"the rule file first, then HEAD": {{"p/.gitignore": gone}, {"p/.git/HEAD": "ref: refs/heads/old\n"}},
		"HEAD first, then the rule file": {{"p/.git/HEAD": "ref: refs/heads/old\n"}, {"p/.gitignore": gone}},
		"all at once":                    {{"p/.gitignore": gone, "p/.git/HEAD": "ref: refs/heads/old\n"}},
		"a shorter rule file":            {{"p/.gitignore": "other\n", "p/.git/HEAD": "ref: refs/heads/old\n"}},
		"a worktree":                     {{"w/.gitignore": gone, "p/.git/worktrees/w/HEAD": "ref: refs/heads/old\n"}},
		"other files first, then it":     {{"p/x.txt": gone}, {"p/.gitignore": gone}},
	} {
		t.Run(name, func(t *testing.T) {
			clk := &laterClock{Clock: contract.SystemClock}
			c := newCluster(t)
			mac, pc := c.device("Mac", contract.DeviceLaptop), c.device("PC", contract.DeviceLaptop, withClock(clk))
			for p, text := range map[string]string{"p/.git/HEAD": "ref: refs/heads/main\n", "p/.gitignore": "*.pt\n", "p/x.txt": "x", "p/a/stays.txt": "s",
				"p/.git/worktrees/w/HEAD": "ref: refs/heads/w\n", "w/.gitignore": "*.pt\n", "w/a/stays.txt": "s"} {
				mac.write(p, text)
			}
			mac.flush()
			pc.apply()
			pc.write("p/a/own.pt", "only on the PC")
			pc.write("w/a/own.pt", "only on the PC")
			everywhere(pc)
			for _, s := range steps {
				for p, text := range s {
					if text == gone {
						mac.remove(p)
					} else {
						mac.write(p, text)
					}
				}
				mac.flush()
				everywhere(pc)
			}
			clk.by.Store(int64(time.Hour))
			everywhere(pc, mac, pc)
			c.noEntry("p/a/own.pt")
			c.noEntry("w/a/own.pt")
		})
	}
}

// 4: a folder gets a new name here, and the hub refuses the new name for something that this device does not know. Are its texts still somewhere else?
func TestZZAMoveIntoARefusedFolder(t *testing.T) {
	for name, no := range refusals("lib") {
		if name == "mass_delete_guard" || name == "not_found" || name == "dir_not_empty" && os.Getenv("ZZ_NOT") != "" {
			continue
		}
		for _, from := range []string{"work", "Lib"} {
			for _, only := range []string{"each put", "the folder"} {
				t.Run(fmt.Sprintf("%s, from %s, %s", name, from, only), func(t *testing.T) {
					if from == "Lib" && diskOpens(t, "a", "A") {
						t.Skip("one folder there")
					}
					c := newCluster(t)
					a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
					a.puts("start.txt", "s")
					a.puts(from+"/a.txt", "text one")
					a.puts(from+"/b.txt", "text two")
					b.apply()
					b.mustRead(from+"/a.txt", "text one")
					b.lie(func(l *lies) {
						l.answer = func(req contract.CommitRequest) (contract.CommitResult, error, bool) {
							return contract.CommitResult{}, no, slices.ContainsFunc(req.Changes, func(ch contract.Change) bool {
								return ch.Op != contract.OpDelete && (ch.Path == "lib" || only == "each put" && isUnder(ch.Path, "lib"))
							})
						}
					})
					if err := renameDir(b.abs(from), b.abs("lib")); err != nil {
						t.Fatal(err)
					}
					for range 4 {
						b.goesRound()
						a.apply()
					}
					texts := hubTexts(c)
					for p, text := range map[string]string{"a.txt": "text one", "b.txt": "text two"} {
						if texts[text] {
							continue
						}
						_, atAlpha := a.read(from + "/" + p)
						t.Errorf("%q is on Beta alone: not in the hub, on Alpha: %v; hub %v; Beta %+v", text, atAlpha, c.remotePaths(""), b.report().LastError)
					}
				})
			}
		}
	}
}

// 5: capitals of a folder change here while another device put something in it.
func TestZZCapitalsWhileAnotherPuts(t *testing.T) {
	if diskOpens(t, "a", "A") {
		t.Skip("one folder there")
	}
	for _, extra := range []string{"Lib/new.txt", "Lib/a.txt", "Lib/deep/new.txt"} {
		t.Run(extra, func(t *testing.T) {
			clk := &laterClock{Clock: contract.SystemClock}
			c := newCluster(t)
			one, two := c.device("One", contract.DeviceLaptop, withClock(clk)), c.device("Two", contract.DeviceLaptop)
			one.write("Lib/a.txt", "text a")
			one.write("Lib/deep/b.txt", "text b")
			one.flush()
			two.apply()
			two.write(extra, "new of Two")
			two.flush()
			if err := renameDir(one.abs("Lib"), one.abs("lib")); err != nil {
				t.Fatal(err)
			}
			look := func(when string) {
				texts := hubTexts(c)
				for _, text := range []string{"text a", "text b", "new of Two"} {
					if !texts[text] && !(extra == "Lib/a.txt" && text == "text a" && texts["new of Two"]) {
						t.Errorf("%s: the hub lacks %q: %v", when, text, c.remotePaths(""))
					}
				}
			}
			_ = one.s.Rescan(t.Context(), testNS)
			_, _ = one.s.Flush(t.Context(), testNS)
			look("after the first flush")
			for i := range 3 {
				clk.by.Store(int64(i) * int64(time.Hour))
				one.goesRound()
				two.goesRound()
			}
			look("at the end")
		})
	}
}

// 6: nobody edited the file, only its time is another one (a backup, a touch), and another device gave it other capitals.
func TestZZATouchIsNoEdit(t *testing.T) {
	if diskOpens(t, "a", "A") {
		t.Skip("one file there")
	}
	c := newCluster(t)
	one, two := c.device("One", contract.DeviceLaptop), c.device("Two", contract.DeviceLaptop)
	one.write("proj/b.txt", "first")
	one.write("proj/z.txt", "z")
	one.flush()
	two.apply()
	if err := renameDir(one.abs("proj/b.txt"), one.abs("proj/B.txt")); err != nil {
		t.Fatal(err)
	}
	one.flush()
	two.setMtime("proj/b.txt", time.Now().Add(-48*time.Hour))
	everywhere(two, one)
	if got := c.remotePaths("proj"); len(got) != 3 {
		t.Errorf("a copy that nobody made: %q", got)
	}
}

// 7: the same with the hub of the tests itself and no lie about the commit: Lib is there, signed by nobody that this computer trusts any more, so Beta does not know it.
func TestZZAMoveBesideANameOfARemovedComputer(t *testing.T) {
	if diskOpens(t, "a", "A") {
		t.Skip("one folder there")
	}
	for _, to := range []string{"lib", "deep/lib"} {
		t.Run(to, func(t *testing.T) {
			clk := &laterClock{Clock: contract.SystemClock}
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop, withClock(clk))
			a.puts("start.txt", "s")
			a.puts("deep/x.txt", "x")
			a.puts("work/a.txt", "text one")
			a.puts("work/b.txt", "text two")
			b.apply()
			other, gone := strings.Replace(to, "lib", "Lib", 1), c.device("Gone", contract.DeviceLaptop)
			auto := true // no signature that anybody takes: as an entry of a computer that was removed
			if _, err := c.base.As(gone.id, gone.name).Commit(t.Context(), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()),
				Changes: []contract.Change{{Op: contract.OpMkdir, Path: other}}, Options: &contract.CommitOptions{AutoParents: &auto}}); err != nil {
				t.Fatal(err)
			}
			b.goesRound()
			if b.exists(other) {
				t.Fatalf("%s came to Beta", other)
			}
			if err := renameDir(b.abs("work"), b.abs(to)); err != nil {
				t.Fatal(err)
			}
			for i := range 4 {
				clk.by.Store(int64(i) * int64(time.Hour))
				b.goesRound()
				a.goesRound()
			}
			texts := hubTexts(c)
			for p, text := range map[string]string{"a.txt": "text one", "b.txt": "text two"} {
				_, old := a.read("work/" + p)
				_, now := a.read(to + "/" + p)
				if !texts[text] || !old && !now {
					t.Errorf("%q: in the hub %v, on Alpha %v; hub %v; Beta %+v", text, texts[text], old || now, c.remotePaths(""), b.report().LastError)
				}
			}
		})
	}
}
