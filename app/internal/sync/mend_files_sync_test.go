package sync

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder goes on the Mac while the other device has a file of its own in it, that the hub has too. So the folder stays there for that file,
// and its rule file is gone: what git ignored there stays where it is (D-1734).
func TestIgnoredFilesStayInAFolderThatIsKept(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		for _, goes := range []string{"deleted", "renamed"} {
			for _, own := range []string{"p/new.py", "p/main.py", "p/sub/new.py"} {
				for _, off := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s, with %s, started again: %v", goes, own, off), func(t *testing.T) {
						clk := &laterClock{Clock: contract.SystemClock}
						c, mac, pc := leftHome(t, kind, withClock(clk))
						pc.write(own, "made on the PC")
						everywhere(pc)
						mac.goes(goes)
						everywhere(pc)
						if off {
							pc.restart()
						}
						clk.by.Store(int64(time.Hour))
						everywhere(pc, mac, pc)
						c.noneLeft(pc)
						pc.mustRead(own, "made on the PC")
						mac.mustRead(own, "made on the PC")
						pc.wantHome("p", contract.HomeFiles{Why: contract.HomeLeft, Count: 3, Files: []string{"p/keys/", "p/model.pt", "p/sub/x.log"}})
						pc.write("p/later.pt", "a new file, and no rule names it any more")
						pc.write(own, "edited on the PC")
						everywhere(pc, mac)
						mac.mustRead("p/later.pt", "a new file, and no rule names it any more")
						mac.mustRead(own, "edited on the PC")
						c.noneLeft(pc)
					})
				}
			}
		}
	})
}

// A program on the other device holds the rule file, so it goes an hour after the files that went with it, alone by then.
func TestIgnoredFilesStayWhenTheirRulesGoLater(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		h, clk := holdEntries(t), &laterClock{Clock: contract.SystemClock}
		c, mac, pc := leftHome(t, kind, withClock(clk))
		pc.write("p/new.py", "made on the PC")
		everywhere(pc)
		h.stay(".gitignore")
		mac.goes("deleted")
		everywhere(pc)
		pc.mustRead("p/.gitignore", leftRules)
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

// The same with each way in which the rules of a folder can go while something in it stays.
func TestRulesThatGoWithOtherFiles(t *testing.T) {
	type side map[string]string
	gone := "\x00"
	for name, x := range map[string]struct{ first, then side }{
		"a folder below":                  {side{"p/a/.gitignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/a/.gitignore": gone, "p/a/x.txt": gone}},
		"the folder above":                {side{"p/.gitignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.gitignore": gone, "p/a/x.txt": gone}},
		"both":                            {side{"p/.gitignore": "*.pt\n", "p/a/.gitignore": "*.log\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.gitignore": gone, "p/a/.gitignore": gone, "p/a/x.txt": gone}},
		".lunafoldignore":                 {side{"p/a/.lunafoldignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/a/.lunafoldignore": gone, "p/a/x.txt": gone}},
		"a text that is empty":            {side{"p/a/.gitignore": "*.pt\n", "p/a/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/a/.gitignore": "", "p/a/x.txt": gone}},
		"the workspace itself":            {side{".gitignore": "*.pt\n", "x.txt": "x", "p/a/stays.txt": "s"}, side{".gitignore": gone, "x.txt": gone}},
		"another branch":                  {side{"p/.git/HEAD": "ref: refs/heads/main\n", "p/.gitignore": "*.pt\n", "p/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.git/HEAD": "ref: refs/heads/old\n", "p/.gitignore": gone, "p/x.txt": gone, "p/a/stays.txt": "as it was there"}},
		"another branch, no file is gone": {side{"p/.git/HEAD": "ref: refs/heads/main\n", "p/.gitignore": "*.pt\n", "p/a/stays.txt": "s"}, side{"p/.git/HEAD": "ref: refs/heads/old\n", "p/.gitignore": gone, "p/a/stays.txt": "as it was there"}},
		".git/info/exclude":               {side{"p/.git/HEAD": "ref: refs/heads/main\n", "p/.git/info/exclude": "*.pt\n", "p/x.txt": "x", "p/a/stays.txt": "s"}, side{"p/.git/HEAD": gone, "p/.git/info/exclude": gone, "p/x.txt": gone}},
	} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for _, off := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, it was off: %v", name, kind, off), func(t *testing.T) {
					clk := &laterClock{Clock: contract.SystemClock}
					c := newCluster(t)
					mac := c.device("Mac", contract.DeviceLaptop)
					pc := c.device("PC", kind, withClock(clk))
					for p, text := range x.first {
						mac.write(p, text)
					}
					mac.flush()
					pc.apply()
					pc.write("p/a/own.pt", "only on the PC")
					everywhere(pc)
					c.noEntry("p/a/own.pt")
					if off {
						pc.stop()
					}
					for p, text := range x.then {
						if text == gone {
							mac.remove(p)
						} else {
							mac.write(p, text)
						}
					}
					mac.flush()
					if off {
						pc.start()
					}
					everywhere(pc)
					clk.by.Store(int64(time.Hour))
					pc.write("p/a/stays.txt", "edited on the PC")
					everywhere(pc, mac, pc)
					pc.mustRead("p/a/own.pt", "only on the PC")
					c.noEntry("p/a/own.pt")
					mac.mustRead("p/a/stays.txt", "edited on the PC")
				})
			}
		}
	}
}

// Two computers make a folder, or a file, of one name in other capitals before they hear of each other. Nothing holds up the other files, and
// every text is in the hub.
func TestOneNameInOtherCapitals(t *testing.T) {
	type side map[string]string
	for name, x := range map[string]struct{ first, own side }{
		"two folders":                {side{"Lib/b.txt": "b"}, side{"lib/a.txt": "a"}},
		"two folders with one file":  {side{"Lib/a.txt": "b"}, side{"lib/a.txt": "a"}},
		"a folder in a folder":       {side{"work/Docs/b.txt": "b"}, side{"work/docs/a.txt": "a"}},
		"a folder with a folder":     {side{"Lib/Deep/b.txt": "b"}, side{"lib/deep/a.txt": "a"}},
		"two files":                  {side{"README.md": "b"}, side{"readme.md": "a"}},
		"two files of one text":      {side{"README.md": "b"}, side{"readme.md": "b"}},
		"a file, and a folder here":  {side{"Lib": "b"}, side{"lib/a.txt": "a"}},
		"a folder, and a file here":  {side{"Lib/b.txt": "b"}, side{"lib": "a"}},
		"a folder with what git has": {side{"Proj/deep/b.txt": "b"}, side{"proj/node_modules/m/x.js": "x", "proj/c.txt": "c"}},
	} {
		for _, off := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, it was off: %v", name, off), func(t *testing.T) {
				clk := &laterClock{Clock: contract.SystemClock}
				c := newCluster(t)
				one, two := c.device("One", contract.DeviceLaptop, withClock(clk)), c.device("Two", contract.DeviceLaptop, withClock(clk))
				one.write("start.txt", "s")
				one.write("work/w.txt", "w")
				one.flush()
				two.apply()
				if off {
					two.stop()
				}
				for p, text := range x.first {
					one.write(p, text)
				}
				one.flush()
				for p, text := range x.own {
					two.write(p, text)
				}
				two.write("zzz.txt", "another file of this computer")
				if off {
					two.start()
				}
				for i := range 4 {
					clk.by.Store(int64(i) * int64(time.Hour))
					for _, d := range []*device{two, one} {
						_ = d.s.Rescan(t.Context(), testNS)
						_, _ = d.s.Flush(t.Context(), testNS)
						_, _ = d.s.Apply(t.Context(), testNS)
					}
				}
				one.mustRead("zzz.txt", "another file of this computer")
				texts := map[string]bool{}
				for _, p := range c.remotePaths("") {
					if c.mustEntry(p).Kind == contract.EntryFile {
						texts[c.remoteContent(p)] = true
					}
				}
				for p, text := range x.first {
					if !texts[text] {
						t.Errorf("%q of %s is gone from the hub: %q", text, p, c.remotePaths(""))
					}
				}
				for p, text := range x.own {
					if !texts[text] && text != "x" {
						t.Errorf("%q of %s is not in the hub: %q", text, p, c.remotePaths(""))
					}
				}
				if r := two.report(); r.State != contract.SyncIdle || r.LastError != nil {
					t.Errorf("Two is %s, %d up: %v", r.State, r.PendingUploads, r.LastError)
				}
			})
		}
	}
}

// A folder gets another name here, and the hub refuses that name for something that this device does not know. All of it waits: no delete of an
// old name goes alone, which would leave its text on this one device (D-1735).
func TestAFolderThatMovesToARefusedName(t *testing.T) {
	for name, no := range refusals("lib") {
		switch name {
		case "mass_delete_guard", "not_found": // no hub says so of something new
			continue
		case "dir_not_empty", "conflict, no entry": // only a wrong hub says so of a new folder: not held
			continue
		}
		for _, from := range []string{"work", "Lib"} {
			for _, folder := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, from %s, only the folder: %v", name, from, folder), func(t *testing.T) {
					if from == "Lib" && diskOpens(t, "a", "A") {
						t.Skip("one folder there")
					}
					c := newCluster(t)
					a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
					a.puts(from+"/a.txt", "text one")
					a.puts(from+"/b.txt", "text two")
					b.apply()
					b.mustRead(from+"/b.txt", "text two")
					b.lie(func(l *lies) {
						l.answer = func(req contract.CommitRequest) (contract.CommitResult, error, bool) {
							return contract.CommitResult{}, no, slices.ContainsFunc(req.Changes, func(ch contract.Change) bool {
								return ch.Op != contract.OpDelete && (ch.Path == "lib" || !folder && isUnder(ch.Path, "lib"))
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
					a.mustRead(from+"/a.txt", "text one")
					a.mustRead(from+"/b.txt", "text two")
					b.mustRead("lib/a.txt", "text one")
					if r := b.report(); r.PendingUploads == 0 || r.LastError == nil {
						t.Errorf("nothing says that the folder waits: %d up, %v", r.PendingUploads, r.LastError)
					}
					honestAgain(b, a)
					a.mustRead("lib/a.txt", "text one")
					a.mustRead("lib/b.txt", "text two")
				})
			}
		}
	}
}

// Another device gives a file other capitals while this one has an edit of it. Both texts are in the hub, whichever comes first (D-1736).
func TestAnEditOfAFileThatGetsOtherCapitals(t *testing.T) {
	for _, off := range []bool{false, true} {
		for _, first := range []string{"the change", "a look", "the change, and the edit after it"} {
			for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
				t.Run(fmt.Sprintf("%s, it was off: %v, first %s", kind, off, first), func(t *testing.T) {
					clk := &laterClock{Clock: contract.SystemClock}
					c := newCluster(t)
					one, two := c.device("One", contract.DeviceLaptop, withClock(clk)), c.device("Two", kind, withClock(clk))
					one.write("proj/b.txt", "first")
					one.write("proj/z.txt", "z")
					one.flush()
					two.apply()
					if off {
						two.stop()
					}
					if err := renameDir(one.abs("proj/b.txt"), one.abs("proj/B.txt")); err != nil {
						t.Fatal(err)
					}
					one.flush()
					edit := func() { two.write("proj/b.txt", "first, and an edit of Two") }
					if first != "the change, and the edit after it" {
						edit()
					}
					if off {
						two.start()
					}
					if first == "a look" {
						two.rescan()
					}
					two.apply()
					if first == "the change, and the edit after it" {
						edit()
					}
					for i := range 3 {
						clk.by.Store(int64(i) * int64(time.Hour))
						everywhere(two, one)
					}
					texts := map[string]bool{}
					for _, p := range c.remotePaths("") {
						if c.mustEntry(p).Kind == contract.EntryFile {
							texts[c.remoteContent(p)] = true
						}
					}
					want := "first"
					if first == "the change, and the edit after it" && diskOpens(t, "a", "A") {
						want = "first, and an edit of Two" // the one file there
					}
					if !texts["first, and an edit of Two"] || !texts[want] {
						t.Errorf("the hub has only %q: %v", c.remotePaths(""), texts)
					}
					one.mustRead("proj/B.txt", want)
				})
			}
		}
	}
}
