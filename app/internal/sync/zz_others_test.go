package sync

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// with runs fn with the repairs, and without them.
func withAndWithout(t *testing.T, fn func(t *testing.T)) {
	for _, way := range []string{"with", "without", "repaired"} {
		t.Run(way, func(t *testing.T) {
			setWay(way)
			defer setWay("with")
			fn(t)
		})
	}
}

func setWay(way string) {
	capOff.Store(way == "without")
	goneOff.Store(way == "without")
	fixGap.Store(way == "repaired")
	fixList.Store(way == "repaired")
}

func inTime(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// A folder goes to another disk, and a link stands in its place.
func TestOthersFolderBecomesALink(t *testing.T) {
	for _, way := range []string{"a link to outside", "a link inside", "a file"} {
		t.Run(way, func(t *testing.T) {
			withAndWithout(t, func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(contract.GoneLookMs*time.Millisecond))
				b := c.device("Beta", contract.DeviceLaptop)
				a.write("data/a.txt", "a")
				a.write("data/sub/b.txt", "b")
				a.write("stays.txt", "stays")
				a.flush()
				b.apply()
				switch way {
				case "a file":
					a.remove("data")
					a.write("data", "a file now")
				case "a link inside":
					a.mkdir("store")
					if err := renameDir(a.abs("data"), a.abs("store/data")); err != nil {
						t.Fatal(err)
					}
					a.symlink("data", "store/data")
				default:
					out := filepath.Join(t.TempDir(), "out")
					if err := renameDir(a.abs("data"), out); err != nil {
						t.Fatal(err)
					}
					a.symlink("data", out)
				}
				began := time.Now()
				for i := range 3 {
					ctx, end := inTime(20 * time.Second)
					_, err := a.s.Flush(ctx, testNS)
					end()
					t.Logf("flush %d after %v: %v", i, time.Since(began).Round(time.Millisecond), err)
				}
				t.Logf("the hub has %q, state %+v", c.inHub(), a.report().State)
				if c.inHub()["data/a.txt"] != "" {
					t.Errorf("data/a.txt is still in the hub: pending %d, warnings %+v", a.report().PendingUploads, a.report().Warnings)
				}
				if e, ok := c.entry("data"); !ok || e.Kind == contract.EntryDir {
					t.Errorf("data in the hub: %+v", e.Kind)
				}
				b.apply()
				t.Logf("Beta has %q", b.onDisk())
			})
		})
	}
}

// What one deletes on purpose goes on the other, whatever its name is, and does not come back.
func TestOthersPlainDeletes(t *testing.T) {
	names := []string{"Re\u0301sume\u0301.txt", "Caf\u00e9.txt", "\ufb01le.txt", "stra\u00dfe.txt", "\u0130stanbul.txt", "\u03a3\u03af\u03c3\u03c5\u03c6\u03bf\u03c2.txt",
		"\u212aelvin.txt", "\u2126hm.txt", "long\u017f.txt", "\u1e9e.txt", "\u1112\u1161\u11ab.txt", "\U0001F469\u200d\U0001F4BB.txt", "LONGFI~1.TXT", "a b .txt", "UPPER.TXT",
		"MiXed/Fo\u0301lder/In.txt", "linked.txt", "link", "hard1.txt"}
	for _, turn := range []string{"the first deletes", "the second deletes"} {
		t.Run(turn, func(t *testing.T) {
			withAndWithout(t, func(t *testing.T) {
				c := newCluster(t)
				a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
				for i, n := range names {
					dir := "n" + strconv.Itoa(i) + "/"
					if n == "link" {
						a.write(dir+"target.txt", "target")
						a.symlink(dir+n, "target.txt")
					} else {
						a.write(dir+n, "text "+n)
					}
					a.write(dir+"longfilename one.txt", "stays")
				}
				a.flush()
				b.apply()
				del, get := a, b
				if turn != "the first deletes" {
					del, get = b, a
				}
				_ = os.Link(get.abs("n16/linked.txt"), filepath.Join(t.TempDir(), "outside.txt"))
				_ = os.Link(get.abs("n18/hard1.txt"), get.abs("n18/hard2.txt"))
				if turn == "the first deletes" {
					if err := renameDir(get.abs("n1/Caf\u00e9.txt"), get.abs("n1/Cafe\u0301.txt")); err != nil {
						t.Fatal(err)
					}
				}
				for i, n := range names {
					top, _, _ := strings.Cut(n, "/")
					for _, on := range del.names("n" + strconv.Itoa(i)) { // on Linux the name of the space is another one than that of the first disk
						if nfc(on) == nfc(top) {
							if err := os.RemoveAll(del.abs("n" + strconv.Itoa(i) + "/" + on)); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				del.flush()
				get.apply()
				look := func(when string) {
					for i, n := range names {
						dir := "n" + strconv.Itoa(i)
						want := []string{"longfilename one.txt"}
						if n == "link" {
							want = append(want, "target.txt")
						}
						if n == "hard1.txt" {
							want = []string{"hard2.txt", "longfilename one.txt"}
						}
						for _, d := range []*device{del, get} {
							if got := d.names(dir); !slices.Equal(got, want) && !(d == del && n == "hard1.txt") {
								t.Errorf("%s, %s: %+q holds %+q", when, d.name, n, got)
							}
						}
					}
				}
				look("at once")
				get.rescan()
				get.flush()
				del.apply()
				del.rescan()
				get.apply()
				look("later")
				t.Logf("later: %d and %d changes wait, deferred there %q", del.report().PendingUploads, get.report().PendingDownloads, func() (l []string) {
					get.onEngine(func(_ context.Context, e *engine) error {
						for p := range e.deferred {
							l = append(l, p)
						}
						return nil
					})
					return l
				}())
				if w := get.report().Warnings; len(w) > 0 {
					t.Logf("warnings %+v", w)
				}
			})
		})
	}
}

// Names that a PC opens as other ones: short names, and a folder that keeps capitals apart.
func TestOthersNamesOfAPC(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only a PC has them")
	}
	withAndWithout(t, func(t *testing.T) {
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, false)
		d := c.device("Pc", contract.DeviceLaptop, withCaseSensitiveSpace())
		d.write("longfolder name/x.txt", "x")
		d.write("f/longfilename one.txt", "one")
		d.mkdir("cs")
		out, err := exec.Command("fsutil", "file", "setCaseSensitiveInfo", d.abs("cs"), "enable").CombinedOutput()
		t.Logf("fsutil: %s %v", strings.TrimSpace(string(out)), err)
		d.flush()
		short, _ := exec.Command("cmd", "/c", "dir", "/x", d.root).CombinedOutput()
		t.Logf("%s", short)
		c.commitAs("dev_linux", "Linux", c.put("LONGFO~1/y.txt", "y"), c.put("f/LONGFI~1.TXT", "short"), c.put("cs/a.txt", "small"), c.put("cs/A.txt", "large"))
		d.apply()
		t.Logf("after the new ones: %q", d.onDisk())
		c.commitAs("dev_linux", "Linux", c.del("LONGFO~1/y.txt"), c.del("f/LONGFI~1.TXT"), c.del("cs/a.txt"))
		d.apply()
		d.rescan()
		d.flush()
		t.Logf("after the deletes: %q", d.onDisk())
		t.Logf("the hub: %q", c.inHub())
		d.mustRead("longfolder name/x.txt", "x")
		d.mustRead("f/longfilename one.txt", "one")
		if got := d.names("cs"); slices.Contains(got, "a.txt") {
			t.Errorf("cs holds %q", got)
		}
		c.noEntry("cs/a.txt")
		c.mustEntry("cs/A.txt")
		c.mustEntry("f/longfilename one.txt")
	})
}

// A branch gets other capitals on one computer. The other one hears of it, and then the hub is away or its disk is full.
func TestOthersTheGapOfABranch(t *testing.T) {
	needsGit(t)
	full := error(syscall.ENOSPC)
	if runtime.GOOS == "windows" {
		full = syscall.Errno(112)
	}
	for _, why := range []string{"the hub is away", "the disk is full"} {
		for _, then := range []string{"nothing more", "a restart", "a commit there"} {
			t.Run(why+", "+then, func(t *testing.T) {
				withAndWithout(t, func(t *testing.T) {
					c := newCluster(t)
					c.gitAuth = "dev_mac"
					a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
					r := &repo{t: t, c: c, devs: []*device{a, b}}
					a.gitIn("", "init", "-q", "-b", "main")
					a.commitIn(".", "base")
					a.gitIn("", "switch", "-q", "-c", "fix")
					id := a.commitIn(".", "fix")
					r.settle()
					a.gitIn("", "branch", "-M", "fix", "Fix")
					a.flush()

					var heal func()
					if why == "the hub is away" {
						b.onGetBlob(func(string) error { return routerDown() })
						heal = func() { b.onGetBlob(nil) }
					} else {
						was, waz, wax := replaceEntry, moveEntry, swapEntry
						on := true
						replaceEntry = func(h dirHandle, from, to string) error {
							if on && to == "Fix" {
								return &os.PathError{Op: "rename", Path: to, Err: full}
							}
							return was(h, from, to)
						}
						moveEntry = func(h dirHandle, from string, to dirHandle, name string) error {
							if on && name == "Fix" {
								return &os.PathError{Op: "rename", Path: name, Err: full}
							}
							return waz(h, from, to, name)
						}
						swapEntry = func(h dirHandle, from, to string) error {
							if on && (to == "Fix" || from == "Fix") {
								return &os.PathError{Op: "rename", Path: to, Err: full}
							}
							return wax(h, from, to)
						}
						defer func() { replaceEntry, moveEntry, swapEntry = was, waz, wax }()
						heal = func() { on = false }
					}
					say := func(when string) {
						refs, _ := b.tryGit("", "for-each-ref", "--format=%(refname)")
						head, _ := b.tryGit("", "symbolic-ref", "HEAD")
						st, _ := b.tryGit("", "--no-optional-locks", "status", "--porcelain")
						t.Logf("%s: HEAD %s, branches %q, git status %q", when, head, strings.Fields(refs), st)
						if _, err := b.tryGit("", "rev-parse", "HEAD"); err != nil {
							t.Errorf("%s: the open branch of the other computer is not there", when)
						}
					}
					ctx, end := inTime(20 * time.Second)
					_, err := b.s.Apply(ctx, testNS)
					end()
					t.Logf("apply: %v", err)
					say("in between")
					mine := ""
					switch then {
					case "a restart":
						b.restart()
						ctx, end := inTime(20 * time.Second)
						_, err := b.s.Flush(ctx, testNS)
						end()
						t.Logf("flush: %v", err)
						say("after a restart")
					case "a commit there":
						b.write("mine.txt", "mine\n")
						b.gitIn("", "add", "mine.txt")
						b.gitIn("", "commit", "-q", "-m", "mine")
						mine = b.gitIn("", "rev-parse", "HEAD")
						n := b.gitIn("", "rev-list", "--count", "HEAD")
						t.Logf("the commit there has %s commits in its history", n)
						if n != "3" {
							t.Errorf("the commit there has no history: %s", n)
						}
					}
					heal()
					r.settle()
					for range 2 { // all that they can do by themselves
						for _, d := range r.devs {
							d.rescan()
						}
						r.settle()
					}
					for _, d := range r.devs {
						if w := d.report().Warnings; len(w) > 0 {
							t.Logf("%s warns: %+v", d.name, w)
						}
					}
					if x, y := a.gitIn("", "for-each-ref"), b.gitIn("", "for-each-ref"); x != y {
						t.Errorf("the two do not agree at the end:\n%s\nand\n%s", x, y)
					}
					for _, d := range r.devs {
						refs := d.gitIn("", "for-each-ref", "--format=%(refname) %(objectname)")
						t.Logf("%s at the end: HEAD %s\n%s\nstatus %q", d.name, d.gitIn("", "symbolic-ref", "HEAD"), refs, d.gitIn("", "--no-optional-locks", "status", "--porcelain"))
						if !strings.Contains(refs, id) && mine == "" {
							t.Errorf("%s: no branch is at the commit", d.name)
						}
						if mine != "" && !strings.Contains(refs, mine) {
							t.Errorf("%s: no branch is at the commit made in between", d.name)
						}
						if got := d.gitIn("", "rev-list", "--count", "HEAD"); mine != "" && got != "3" {
							t.Errorf("%s: the open branch has %s commits", d.name, got)
						}
					}
				})
			})
		}
	}
}

// A project gets other capitals on one computer, and the hub goes away while the other one takes it over.
func TestOthersTheGapOfAFolder(t *testing.T) {
	needsGit(t)
	withAndWithout(t, func(t *testing.T) {
		c := newCluster(t)
		c.gitAuth = "dev_mac"
		a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
		r := &repo{t: t, c: c, devs: []*device{a, b}}
		a.write("work/notes.txt", "notes\n")
		a.gitIn("work", "init", "-q", "-b", "main")
		a.commitIn("work", "base")
		r.settle()
		if err := renameDir(a.abs("work"), a.abs("Work")); err != nil {
			t.Fatal(err)
		}
		a.flush()
		b.onGetBlob(func(string) error { return routerDown() })
		ctx, end := inTime(20 * time.Second)
		_, err := b.s.Apply(ctx, testNS)
		end()
		t.Logf("apply: %v, disk %q", err, b.names(""))
		head, err := b.tryGit("Work", "rev-parse", "HEAD")
		st, _ := b.tryGit("Work", "--no-optional-locks", "status", "--porcelain")
		_, notes := b.read("Work/notes.txt")
		t.Logf("in between: HEAD %s %v, status %q, notes there %v", head, err, st, notes)
		b.onGetBlob(nil)
		r.settle()
		same(t, "", a, b)
		t.Logf("at the end: %s", b.gitIn("Work", "for-each-ref"))
	})
}

// A folder moves, or goes, and a program writes one of its files at the old place while the round waits.
func TestOthersASaveAtTheOldPlace(t *testing.T) {
	for _, way := range []string{"moved", "deleted"} {
		t.Run(way, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(3*time.Second), withWatcher(20*time.Millisecond))
			b := c.device("Beta", contract.DeviceLaptop)
			n := 60
			if way == "deleted" {
				n = 5
			}
			for i := range n {
				a.write(fmt.Sprintf("Office/%d.txt", i), "text "+strconv.Itoa(i))
			}
			a.write("Office/Budget.xlsx", "old")
			a.write("stays.txt", "stays")
			a.flush()
			b.apply()
			if way == "moved" {
				a.rename("Office", "Archive")
			} else {
				a.remove("Office")
			}
			time.Sleep(700 * time.Millisecond)
			t.Logf("the round has sent the deletes already: %v", c.inHub()["Office/1.txt"] == "")
			a.write("Office/Budget.xlsx", "new")
			time.Sleep(4 * time.Second)
			t.Logf("without a flush the hub has %d entries, Office/Budget.xlsx = %q, Office/1.txt = %q, warnings %+v", len(c.inHub()), c.inHub()["Office/Budget.xlsx"], c.inHub()["Office/1.txt"], a.report().Warnings)
			a.flush()
			hub := c.inHub()
			if hub["Office/Budget.xlsx"] != "new" || hub["Office/1.txt"] != "" || way == "moved" && (hub["Archive/Budget.xlsx"] != "old" || hub["Archive/59.txt"] == "") {
				t.Errorf("the hub has %q", hub)
			}
			if g := a.report().Guards; len(g) > 0 {
				t.Errorf("guards %+v", g)
			}
			b.apply()
			same(t, "", a, b)
			b.mustRead("Office/Budget.xlsx", "new")
		})
	}
}

// How long a flush right after one delete takes.
func TestOthersOneDelete(t *testing.T) {
	for _, off := range []bool{false, true} {
		goneOff.Store(off)
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(contract.GoneLookMs*time.Millisecond))
		for i := range 2000 {
			a.write(fmt.Sprintf("d%d/%d.txt", i%50, i), "text "+strconv.Itoa(i))
		}
		a.flush()
		var one, none time.Duration
		for i := range 10 {
			at := time.Now()
			a.flush()
			none += time.Since(at)
			a.remove(fmt.Sprintf("d%d/%d.txt", i%50, i))
			at = time.Now()
			a.flush()
			one += time.Since(at)
		}
		t.Logf("MEASURED %s second look %v: a flush after one delete %v, after nothing %v", runtime.GOOS, !off, (one / 10).Round(100*time.Microsecond), (none / 10).Round(100*time.Microsecond))
	}
	goneOff.Store(false)
}

// What many deletes cost, on both sides.
func TestOthersMeasure(t *testing.T) {
	withoutBook(t, "it measures the disk, not the signatures")
	n := 20000
	if v, err := strconv.Atoi(os.Getenv("LF_MANY")); err == nil {
		n = v
	}
	for _, shape := range []struct {
		name string
		at   func(i int) string
		all  bool // the folders go too
	}{
		{"one folder", func(i int) string { return fmt.Sprintf("top/%d.txt", i) }, false},
		{"2000 folders", func(i int) string { return fmt.Sprintf("top/d%d/%d.txt", i%(n/10), i) }, false},
		{"10000 folders beside each other, and they go too", func(i int) string { return fmt.Sprintf("top/d%d/%d.txt", i%(n/2), i) }, true},
		{"5000 folders with one inside, and they go too", func(i int) string { return fmt.Sprintf("top/d%d/in/%d.txt", i%(n/4), i) }, true},
	} {
		for _, way := range strings.Fields(os.Getenv("LF_WAYS")) {
			if only := os.Getenv("LF_SHAPES"); only != "" && !strings.Contains(only, shape.name[:4]) {
				continue
			}
			withoutBook(t, "it measures the disk, not the signatures")
			fill := withBefore(func(d *device) {
				for i := range n {
					p := d.abs(shape.at(i))
					_ = os.MkdirAll(filepath.Dir(p), 0o755)
					if err := os.WriteFile(p, []byte("text "+strconv.Itoa(i)), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				d.write("stays.txt", "stays")
			})
			many := func(cfg *deviceConfig) { cfg.settings.MassDeleteMinFiles = 1 << 30 }
			c := newCluster(t)
			began := time.Now()
			ctx, end := inTime(20 * time.Minute)
			a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(contract.GoneLookMs*time.Millisecond), fill, many)
			if _, err := a.s.Flush(ctx, testNS); err != nil {
				t.Fatal(err)
			}
			b := c.device("Beta", contract.DeviceLaptop, fill, many)
			if _, err := b.s.Apply(ctx, testNS); err != nil {
				t.Fatal(err)
			}
			filled := time.Since(began)
			for i := range n {
				if err := os.Remove(a.abs(shape.at(i))); err != nil {
					t.Fatal(err)
				}
			}
			if shape.all {
				a.remove("top")
				a.mkdir("top")
			}
			setWay(way)
			capSpent.Store(0)
			capCalls.Store(0)
			goneSpent.Store(0)
			at := time.Now()
			if _, err := a.s.Flush(ctx, testNS); err != nil {
				t.Fatal(err)
			}
			sent := time.Since(at)
			gone := time.Duration(goneSpent.Load())
			capSpent.Store(0)
			capCalls.Store(0)
			at = time.Now()
			if _, err := b.s.Apply(ctx, testNS); err != nil {
				t.Fatal(err)
			}
			took := time.Since(at)
			t.Logf("MEASURED %s, %d files, %s, %s: the flush %v (second look %v); the other takes it over in %v (names %v in %d questions); filled in %v", runtime.GOOS, n, shape.name, way,
				sent.Round(time.Millisecond), gone.Round(time.Millisecond), took.Round(time.Millisecond), time.Duration(capSpent.Load()).Round(time.Millisecond), capCalls.Load(), filled.Round(time.Second))
			if left := len(c.remotePaths("top/")); !shape.all && shape.name == "one folder" && left != 0 {
				t.Errorf("%d are left in the hub", left)
			}
			for i := range n {
				if b.exists(shape.at(i)) {
					t.Fatalf("Beta still has %s", shape.at(i))
				}
			}
			setWay("with")
			end()
			a.stop()
			b.stop()
			_ = os.RemoveAll(a.root)
			_ = os.RemoveAll(b.root)
		}
	}
}

// The storm of capitals with the first repair taken out: does its own check see the loss?
func TestStormCapitalsWithout(t *testing.T) {
	if !diskOpens(t, "a", "A") {
		t.Skip("this disk keeps the two names apart")
	}
	capOff.Store(true)
	t.Cleanup(func() { capOff.Store(false) })
	runStorm(t, false, false, true)
}

func TestStormCapitalsRepaired(t *testing.T) {
	if !diskOpens(t, "a", "A") {
		t.Skip("this disk keeps the two names apart")
	}
	setWay("repaired")
	t.Cleanup(func() { setWay("with") })
	runStorm(t, false, false, true)
}

// The tests of names, with the two small repairs.
func TestRepairedNames(t *testing.T) {
	setWay("repaired")
	defer setWay("with")
	for name, fn := range map[string]func(*testing.T){"repository": TestARepositoryGetsOtherCapitals, "branch": TestABranchGetsOtherCapitals, "delete": TestADeleteOfTheOldCapitals,
		"other name": TestOtherName, "folders": TestLossTwoFoldersThatSwapTwice, "texts": TestLossTwoTextsThatSwapTwice, "edited": TestLossOtherCapitalsWhileItIsEdited,
		"twins": TestTwinsThatSwapWhileOneIsDeleted, "branches": TestTwoBranchesWithOneName, "case": TestANewCaseOfAName, "stories": TestStoriesOfNames} {
		t.Run(name, fn)
	}
}

// The same as they are, to compare.
func TestAsItIsNames(t *testing.T) {
	for i := range 3 {
		for name, fn := range map[string]func(*testing.T){"folders": TestLossTwoFoldersThatSwapTwice, "texts": TestLossTwoTextsThatSwapTwice, "twins": TestTwinsThatSwapWhileOneIsDeleted} {
			t.Run(name+strconv.Itoa(i), func(t *testing.T) { withAndWithout(t, fn) })
		}
	}
}

func TestOthersPlainAgain(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only a PC left one")
	}
	for i := range 4 {
		t.Run(strconv.Itoa(i), TestOthersPlainDeletes)
	}
}
