package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const privateNotes = "my private notes"

// A scan that comes while a program saves a rule file finds it empty, cut off, gone or locked. Nobody can tell that
// from an edit, so what the file kept here when it last stood still stays here as well (state.md §10.1).
func TestRuleFileCaughtInASave(t *testing.T) {
	const before, after = "# mine\nprivate/\nshared/\n", "# mine\nprivate/\nshared/\nother/\n"
	for name, half := range map[string]func(d *device, rule string){
		"gone":    func(d *device, rule string) { d.remove(rule) }, // saved through a rename
		"empty":   func(d *device, rule string) { d.startSave(rule) },
		"cut off": func(d *device, rule string) { d.startSave(rule)(after[:9]) },
		"locked": func(d *device, rule string) {
			if err := os.Chmod(d.abs(rule), 0); err != nil {
				d.t.Fatal(err)
			}
		},
	} {
		for _, rule := range []string{".gitignore", ".lunafoldignore", "app/.gitignore", ".git/info/exclude"} {
			t.Run(rule+" "+name, func(t *testing.T) {
				r := newRetryRig(t, contract.DeviceLaptop) // its clock stands still
				dir := ""
				if strings.HasPrefix(rule, "app/") {
					dir = "app/"
				}
				r.d.write(dir+"shared/a.txt", "synced before the rule")
				r.d.flush()
				r.d.write(rule, before)
				r.d.flush()
				r.d.write(dir+"private/notes.txt", privateNotes)
				r.d.write(dir+"shared/notes.txt", privateNotes)
				half(r.d, rule)
				r.d.flush()
				r.d.remove(rule)
				r.d.write(rule, after)
				r.d.flush()
				r.d.write(dir+"other/notes.txt", privateNotes) // the new version counts at once
				r.d.flush()
				neverUploaded(r.c, privateNotes)
				if got := r.c.remoteContent(rule); rule != ".git/info/exclude" && got != after {
					t.Fatalf("remote %s = %q", rule, got)
				}
			})
		}
	}
}

// What an edit lets in goes up by itself once the rule file stood still for the debounce. A file that was emptied or
// deleted could be one that is being saved for longer; `lunafold sync rescan` takes it as it is.
func TestRuleFileCountsAloneOnceItStandsStill(t *testing.T) {
	const wait = contract.GitLockMaxWaitMs * time.Millisecond
	for name, change := range map[string]func(d *device){
		"edited":  func(d *device) { d.write(".gitignore", "# nothing\n") },
		"emptied": func(d *device) { d.write(".gitignore", "") },
		"deleted": func(d *device) { d.remove(".gitignore") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			r.d.write(".gitignore", "private/\n")
			r.d.write("private/a.txt", "a")
			r.d.flush()
			change(r.d)
			r.d.flush()
			r.c.noEntry("private/a.txt")
			if name != "edited" {
				r.advance(wait-time.Minute, time.Minute)
				r.c.noEntry("private/a.txt")
			}
			r.until("private/a.txt to go up", 50*time.Millisecond, 2*time.Minute, func() bool { return r.committed("private/a.txt") })
			// The owner's rescan does not wait.
			r.d.write(".gitignore", "other/\n")
			r.d.write("other/b.txt", "b")
			r.d.flush()
			change(r.d)
			r.d.rescan()
			r.c.mustEntry("other/b.txt")
		})
	}
	// A file that cannot be read says nothing new, however long.
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.write(".gitignore", "private/\n")
	r.d.write("private/a.txt", privateNotes)
	r.d.flush()
	if err := os.Chmod(r.d.abs(".gitignore"), 0); err != nil {
		t.Fatal(err)
	}
	r.advance(2*time.Hour, time.Minute)
	r.d.flush()
	neverUploaded(r.c, privateNotes)
}

// A round reads the rules at its start and may upload for hours. A rule that the owner saves meanwhile holds for
// everything that was not sent yet.
func TestRuleSavedWhileARoundUploads(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	// Each hook is there before the files are: a round of its own can find them at once.
	var once gosync.Once
	a.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		once.Do(func() { a.write(".lunafoldignore", "private/\n") })
		return nil
	}
	a.write("a/x.txt", "x")
	a.write("private/notes.txt", privateNotes)
	if _, err := a.s.Flush(testCtx(t), testNS, "a"); err != nil { // "a" goes in a commit of its own, first
		t.Fatal(err)
	}
	neverUploaded(c, privateNotes)
	// A project that the router does not have yet sends all of its contents before its first commit. It has the same rule.
	const privateRef = "a branch of my own"
	var again gosync.Once
	a.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		again.Do(func() { a.write("repo/.lunafoldignore", ".git/refs/heads/mine\n") })
		return nil
	}
	a.write("repo/readme.md", "read me")
	a.write("repo/.git/refs/heads/mine", privateRef)
	a.flush()
	c.mustEntry("repo/readme.md")
	neverUploaded(c, privateRef)
	// Saved between the upload of a file and its commit: the file gets no entry.
	a.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		a.write(".lunafoldignore", "private/\nlate.txt\n")
		return nil
	}
	a.write("late.txt", "late")
	a.flush()
	c.noEntry("late.txt")
}

// One batch goes up in many requests, and a large file in pieces. The rules are asked before each of them, and before each
// attempt of one.
func TestRuleSavedWhileABatchUploads(t *testing.T) {
	var large string // in three pieces
	for _, s := range []string{"1", "2", "3"} {
		large += strings.Repeat(s, contract.ChunkMaxBytes)
	}
	for name, text := range map[string]string{"small": privateNotes, "large": large} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			l := c.device("Laptop", contract.DeviceLaptop)
			e := l.s.engine(testNS)
			if err := e.call(testCtx(t), func(context.Context) error { e.s.opts.UploadConcurrency = 1; return nil }); err != nil {
				t.Fatal(err)
			}
			requests := 0
			var late func() (io.ReadCloser, error)
			l.st.onPutBlobs = func(_ context.Context, blobs []contract.BlobSource) error {
				if requests++; requests > 1 {
					return nil
				}
				late = blobs[len(blobs)-1].Open
				l.write(".lunafoldignore", "private/\na/000.txt\n")
				if r, err := blobs[0].Open(); err == nil {
					r.Close()
					t.Error("another attempt of the first request sends what stays here by now")
				}
				return nil
			}
			if name == "small" {
				for i := range contract.BlobBatchMaxCount {
					l.write(fmt.Sprintf("a/%03d.txt", i), fmt.Sprint(i))
				}
			}
			l.write("a/private/notes.txt", text)
			l.flush()
			c.noEntry("a/private/notes.txt")
			if r, err := late(); err == nil {
				r.Close()
				t.Error("a request that is over still gets its files")
			}
			chunks := digestBytes([]byte(text)).Chunks
			if _, ok := c.base.Blob(chunks[len(chunks)-1].SHA256); ok {
				t.Error("the last piece reached the store")
			}
		})
	}
}

// A rule file that is ignored itself is no change that a scan sees: its rules are read again all the same.
func TestChangeOfAnIgnoredRuleFile(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write(".gitignore", ".lunafoldignore\n")
	a.write(".lunafoldignore", "# mine\n")
	a.write("a/b/x.txt", "x")
	a.flush()
	a.settle()
	e := a.s.engine(testNS)
	round := func(p string) { // the round after the watcher reported p
		t.Helper()
		if err := e.call(testCtx(t), func(ctx context.Context) error {
			return e.scanRound(ctx, false, []string{p}, stepBackground)
		}); err != nil {
			t.Fatal(err)
		}
	}
	a.write(".lunafoldignore", "# mine\nprivate.txt\n")
	round(".lunafoldignore")
	a.write("a/b/private.txt", privateNotes)
	round("a/b/private.txt")
	neverUploaded(c, privateNotes)
}

// While a machine's change of a rule file waits for the review, the laptop goes on with its own copy. What the owner
// writes into the file meanwhile is that copy.
func TestOwnEditOfARuleFileUnderReview(t *testing.T) {
	for _, first := range []string{"", "*.tmp\n"} {
		for _, rule := range []string{".gitignore", "app/.lunafoldignore"} {
			t.Run(rule+" "+first, func(t *testing.T) {
				c := newCluster(t)
				l := c.device("Laptop", contract.DeviceLaptop)
				c.device("Mach", contract.DeviceMachine)
				l.write("app/x.txt", "x")
				base := contract.BaseAbsent()
				if first != "" {
					l.write(rule, first)
				}
				l.flush()
				if first != "" {
					base = contract.BaseVersion(c.mustEntry(rule).Version)
				}
				c.commitAs("dev_mach", "Mach", c.fileChange(rule, "dist/\n", base))
				l.apply()
				l.mustRead(rule, "dist/\n")
				private := strings.TrimSuffix(rule, baseOf(rule)) + "private/notes.txt"
				l.write(rule, "dist/\nprivate/\n")
				l.write(private, privateNotes)
				l.flush()
				l.flush()
				neverUploaded(c, privateNotes)
				if got := c.remoteContent(rule); got != "dist/\nprivate/\n" || len(reviewPaths(l)) != 0 {
					t.Fatalf("remote %s = %q, reviews %q", rule, got, reviewPaths(l))
				}
			})
		}
	}
	// A new mode of the file is no edit: the machine's rules go on waiting.
	r := newRetryRig(t, contract.DeviceLaptop)
	l, c := r.d, r.c
	c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "private/\n")
	l.flush()
	c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(c.mustEntry(".gitignore").Version)))
	l.apply()
	if err := os.Chmod(l.abs(".gitignore"), 0o755); err != nil {
		t.Fatal(err)
	}
	l.flush()
	l.write("private/notes.txt", privateNotes)
	r.advance(2*time.Hour, time.Minute)
	neverUploaded(c, privateNotes)
	if got := reviewPaths(l); len(got) != 1 {
		t.Fatalf("reviews %q, want the machine's change", got)
	}
}

// savedOwnRule is d's own copy of rule file p in its state on the disk, which is what a crash leaves.
func (d *device) savedOwnRule(p string) ownRule {
	var meta spaceMeta
	if err := d.s.store.db.View(func(tx *bolt.Tx) error {
		return json.Unmarshal(tx.Bucket([]byte(testNS)).Bucket(bucketMeta).Get(keyMeta), &meta)
	}); err != nil {
		d.t.Error(err)
	}
	return meta.OwnRules[p]
}

// A machine's change arrives while a program saves the laptop's rule file. The laptop's own copy is what the file said
// before the save, and it is on the disk before the machine's version is: a crash in between changes nothing.
func TestOwnCopyOfARuleFileCaughtInASave(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	l, c := r.d, r.c
	c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "private/\n")
	l.flush()
	l.startSave(".gitignore")
	l.flush()
	var saved ownRule
	l.st.onGetBlob = func(string) error {
		saved = l.savedOwnRule(".gitignore")
		return nil
	}
	c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(c.mustEntry(".gitignore").Version)))
	l.apply()
	if saved.Data != "private/\n" {
		t.Fatalf("the own copy on the disk before the machine's version: %+v", saved)
	}
	l.mustRead(".gitignore", "# nothing\n")
	r.advance(time.Hour, time.Minute)
	l.write("private/notes.txt", privateNotes)
	l.flush()
	neverUploaded(c, privateNotes)
}

// The laptop's state cannot be saved, on a full disk for example. A machine's version of a rule file waits then: with it
// here and the laptop's own copy nowhere on the disk, the next start would take it for the owner's own edit.
func TestRuleFileWaitsWhileTheOwnCopyCannotBeSaved(t *testing.T) {
	for _, gone := range []bool{false, true} {
		t.Run(fmt.Sprintf("gone=%v", gone), func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			l, c := r.d, r.c
			c.device("Mach", contract.DeviceMachine)
			l.write(".gitignore", "private/\n")
			l.write("private/notes.txt", privateNotes)
			l.flush()
			if err := l.s.store.db.Close(); err != nil { // every save fails from here on
				t.Fatal(err)
			}
			base := contract.BaseVersion(c.mustEntry(".gitignore").Version)
			change := c.fileChange(".gitignore", "# nothing\n", base)
			if gone {
				change = contract.Change{Op: contract.OpDelete, Path: ".gitignore", Base: base}
			}
			c.commitAs("dev_mach", "Mach", change)
			l.s.OnHead(testNS, c.base.Head(testNS))
			r.advance(time.Minute, time.Second)
			l.mustRead(".gitignore", "private/\n")
			l.restart()
			l.flush()
			if text, there := l.read(".gitignore"); there == gone || text == "private/\n" {
				t.Errorf("the machine's change never came: %q %v", text, there)
			}
			neverUploaded(c, privateNotes)
			if got := reviewPaths(l); len(got) != 1 {
				t.Errorf("reviews %q, want the machine's change", got)
			}
		})
	}
}

// The owner goes on with a rule file that another of their laptops wrote. A save here counts like any other: until the
// file stands still, what it said before counts as well.
func TestRuleFileOfAnotherLaptopCaughtInASave(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	b := r.c.device("Beta", contract.DeviceLaptop)
	r.d.write(".gitignore", "*.log\n")
	r.d.flush()
	b.apply()
	b.write(".gitignore", "*.log\nprivate/\n")
	b.flush()
	r.d.apply()
	r.d.write("private/notes.txt", privateNotes)
	write := r.d.startSave(".gitignore")
	write("*.log\npri")
	r.d.flush()
	r.d.flush()
	write("vate/\nother/\n")
	r.d.flush()
	r.d.write("other/notes.txt", privateNotes)
	r.d.flush()
	neverUploaded(r.c, privateNotes)
	if got := r.c.remoteContent(".gitignore"); got != "*.log\nprivate/\nother/\n" {
		t.Fatalf("remote .gitignore = %q", got)
	}
}

// The owner writes a rule on one laptop, and the other has it on its disk. What it keeps out stays there, too, and nobody
// reviews it, also when a machine changes the file next: that change waits (state.md §10.1, D-708).
func TestRulesOfTheOwnersOtherLaptop(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"shared/x.txt": "x"})
	c.device("Mach", contract.DeviceMachine)
	b.write(".gitignore", "secret/\n")
	b.flush()
	a.apply()
	a.write(".gitignore", "private/\nshared/\n")
	a.flush()
	b.apply()
	for _, dir := range []string{"private", "shared"} {
		b.write(dir+"/notes.txt", privateNotes)
	}
	b.write("shared/x.txt", "x, changed")
	b.flush()
	neverUploaded(c, privateNotes)
	if got := c.remoteContent("shared/x.txt"); got != "x" || len(reviewPaths(b)) != 0 {
		t.Fatalf("remote shared/x.txt = %q, reviews %q", got, reviewPaths(b))
	}
	c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(c.mustEntry(".gitignore").Version)))
	b.apply()
	b.restart()
	b.flush()
	neverUploaded(c, privateNotes)
}

// The folder of a space is replaced (a new Mac, a backup that comes back with the rule file or without it). The records
// of the old one go, but the rules of a machine that nobody accepted are not the laptop's own for that. The own copy
// names the machine's next version before that one is on the disk, so a crash in between changes nothing.
func TestOwnRulesOutliveAReplacedFolder(t *testing.T) {
	for _, name := range []string{"with the rule file", "without it"} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			l := c.device("Laptop", contract.DeviceLaptop)
			c.device("Mach", contract.DeviceMachine)
			l.write(".gitignore", "private/\n")
			l.write("private/notes.txt", privateNotes)
			l.flush()
			machineRules := func(text string) {
				c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", text, contract.BaseVersion(c.mustEntry(".gitignore").Version)))
			}
			machineRules("# nothing\n")
			l.apply()
			l.stop()
			if err := os.CopyFS(l.root+".restored", os.DirFS(l.root)); err != nil {
				t.Fatal(err)
			}
			for _, mv := range [][2]string{{l.root, l.root + ".old"}, {l.root + ".restored", l.root}} {
				if err := os.Rename(mv[0], mv[1]); err != nil {
					t.Fatal(err)
				}
			}
			if name == "without it" {
				l.remove(".gitignore")
			}
			machineRules("# still nothing\n")
			var down atomic.Bool
			down.Store(true)
			l.st.onGetBlob = func(string) error {
				if down.Load() {
					return routerDown()
				}
				return nil
			}
			l.start()
			own, next := l.savedOwnRule(".gitignore"), digestBytes([]byte("# still nothing\n")).ContentID
			if own.Data != "private/\n" || own.Next != next {
				t.Fatalf("the own copy before the machine's version is here: %+v, want next %s", own, next)
			}
			down.Store(false)
			l.flush()
			l.mustRead(".gitignore", "# still nothing\n")
			neverUploaded(c, privateNotes)
			if got := reviewPaths(l); len(got) != 1 {
				t.Fatalf("reviews %q, want the machine's change", got)
			}
		})
	}
}

// A machine's change of a rule file reaches the hub right before the laptop's own commit of it. The laptop's version
// becomes a conflict copy, and its rules go on governing its uploads.
func TestOwnRulesWhenTheCommitMeetsAMachinesChange(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	var first atomic.Bool // the first version is at the hub; a round of its own can come right behind it
	var once gosync.Once
	l.st.onCommit = func(contract.CommitRequest) error {
		if first.Load() {
			once.Do(func() {
				c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(c.mustEntry(".gitignore").Version)))
			})
		}
		return nil
	}
	l.write(".gitignore", "private/\n")
	l.flush()
	first.Store(true)
	l.write(".gitignore", "private/\nother/\n")
	l.flush()
	l.settle()
	l.write("private/notes.txt", privateNotes)
	l.write("other/notes.txt", privateNotes)
	l.flush()
	neverUploaded(c, privateNotes)
}

// The same, and something comes in the moment in which the owner's version is a conflict copy already and the machine's is
// not here yet. What the owner saved last counts, and the review says so.
func TestOwnRulesWhileTheirFileIsAConflictCopy(t *testing.T) {
	const mine = "private/\nother/\n"
	for _, moment := range []string{"saved during the commit", "caught in a save", "saved under its new name", "restart", "rescan", "deleted by the machine"} {
		for _, rule := range []string{".gitignore", "app/.lunafoldignore"} {
			t.Run(moment+" "+rule, func(t *testing.T) {
				c := newCluster(t)
				l := c.device("Laptop", contract.DeviceLaptop)
				c.device("Mach", contract.DeviceMachine)
				l.write(rule, "private/\n")
				l.flush()
				l.settle()
				var write func(string)
				var met, moved gosync.Once
				saved := make(chan struct{})
				l.st.onCommit = func(contract.CommitRequest) error {
					<-saved // a round of its own can be faster than this test
					met.Do(func() {
						c.commitAs("dev_mach", "Mach", c.fileChange(rule, "# nothing\n", contract.BaseVersion(c.mustEntry(rule).Version)))
						switch moment {
						case "saved during the commit":
							l.write(rule, mine)
						case "caught in a save":
							write(mine)
						}
					})
					return nil
				}
				var away atomic.Bool
				l.st.onAsk = func() error {
					if _, err := os.Lstat(l.abs(rule)); err == nil {
						return nil
					}
					moved.Do(func() {
						switch moment {
						case "saved under its new name":
							write(mine)
						case "restart", "rescan":
							away.Store(true)
						case "deleted by the machine":
							c.commitAs("dev_mach", "Mach", contract.Change{Op: contract.OpDelete, Path: rule, Base: contract.BaseVersion(c.mustEntry(rule).Version)})
						}
					})
					if away.Load() {
						return routerDown()
					}
					return nil
				}
				switch moment {
				case "saved during the commit":
					l.write(rule, "private/\nthird/\n")
				case "caught in a save", "saved under its new name":
					write = l.startSave(rule)
				default:
					l.write(rule, mine)
				}
				close(saved)
				if _, err := l.s.Flush(testCtx(t), testNS); (err != nil) != away.Load() {
					t.Fatal(err)
				}
				away.Store(false)
				switch moment {
				case "restart":
					l.restart()
				case "rescan":
					l.rescan()
				}
				l.settle()
				l.write(joinPath(parentOf(rule), "private/notes.txt"), privateNotes)
				l.write(joinPath(parentOf(rule), "other/notes.txt"), privateNotes)
				l.flush()
				neverUploaded(c, privateNotes)
				if got := reviewPaths(l); !slices.Equal(got, []string{rule}) {
					t.Fatalf("reviews %q, want the one of %s", got, rule)
				}
			})
		}
	}
}

// A pull brings the machine's version while a program saves the owner's, whose text comes when the file is a conflict copy.
// From then on that copy is a file like any other: what the machine makes of it is no rule of the owner's.
func TestOwnRulesWhenAPullMeetsASave(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "private/\n")
	l.flush()
	l.settle()
	var write func(string)
	var once gosync.Once
	l.st.onGetBlob = func(string) error {
		once.Do(func() { write("private/\nother/\n") })
		return nil
	}
	write = l.startSave(".gitignore")
	c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(c.mustEntry(".gitignore").Version)))
	l.apply()
	l.flush()
	l.settle()
	copies := l.conflictCopies("", ".gitignore")
	if len(copies) != 1 {
		t.Fatalf("conflict copies %q", copies)
	}
	c.commitAs("dev_mach", "Mach", c.fileChange(copies[0], "# nothing\n", contract.BaseVersion(c.mustEntry(copies[0]).Version)))
	l.apply()
	l.mustRead(copies[0], "# nothing\n")
	l.restart()
	l.write("private/notes.txt", privateNotes)
	l.write("other/notes.txt", privateNotes)
	l.flush()
	neverUploaded(c, privateNotes)
}

// Lunafold was killed when the machine's version was on the disk and only the own copy said that it comes. By now there is a
// second one, which is fetched before a scan looks at the first: that is no rule of the owner's either.
func TestOwnRulesAfterAKillAndASecondVersion(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "private/\n")
	l.flush()
	l.settle()
	l.stop()
	for _, text := range []string{"# nothing\n", "# still nothing\n"} {
		c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", text, contract.BaseVersion(c.mustEntry(".gitignore").Version)))
	}
	l.write(".gitignore", "# nothing\n")
	st, err := openStore(l.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	recs, former, meta, err := st.load(testNS)
	meta.OwnRules = map[string]ownRule{".gitignore": {Data: "private/\n", Next: digestBytes([]byte("# nothing\n")).ContentID}}
	meta.Refetch = map[string]bool{".gitignore": false}
	if err := errors.Join(err, st.save(testNS, recs, former, &meta), st.close()); err != nil {
		t.Fatal(err)
	}
	l.write("private/notes.txt", privateNotes)
	l.start()
	l.flush()
	neverUploaded(c, privateNotes)
}

// Somebody holds a lock on the rule file, so the version that the laptop had before comes back. The owner's lines count.
func TestOwnRulesThatALockKeepsBack(t *testing.T) {
	withoutBook(t, "with one the owner's lines stay in their file (TestHubRefusesRulesThatHideAFile)")
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l.write(".gitignore", "private/\n")
	l.flush()
	l.settle()
	if _, err := c.base.As("dev_other", "Other").AcquireLock(testCtx(t), testNS,
		contract.CreateLockRequest{Path: ".gitignore", Reason: contract.LockReasonUser}); err != nil {
		t.Fatal(err)
	}
	l.write(".gitignore", "private/\nother/\n")
	l.flush()
	l.settle()
	l.mustRead(".gitignore", "private/\n")
	l.write("other/notes.txt", privateNotes)
	l.flush()
	neverUploaded(c, privateNotes)
	if got := reviewPaths(l); len(got) != 1 {
		t.Fatalf("reviews %q, want the older version", got)
	}
}

// The exclude file of a repository has no conflict copy: the version of the laptop that decides about it takes the place.
func TestOwnExcludeLostToAnotherLaptop(t *testing.T) {
	const rule = "repo/.git/info/exclude"
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
	a.write(rule, "private/\n")
	a.flush()
	b.apply()
	b.settle()
	c.mu.Lock()
	c.gitAuth = "dev_alpha"
	c.mu.Unlock()
	var once gosync.Once
	b.st.onCommit = func(contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_alpha", "Alpha", c.fileChange(rule, "# alpha\n", contract.BaseVersion(c.mustEntry(rule).Version)))
		})
		return nil
	}
	b.write(rule, "private/\nother/\n")
	b.flush()
	b.settle()
	b.mustRead(rule, "# alpha\n")
	b.write("repo/other/notes.txt", privateNotes)
	b.flush()
	neverUploaded(c, privateNotes)
}

// Nobody could read the owner's rule file since the start when the machine's version comes: nothing new leaves its folder.
func TestOwnCopyOfARuleFileThatNobodyRead(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "private/\n")
	l.flush()
	l.stop()
	l.write(".gitignore", "private/\nother/\n")
	if err := os.Chmod(l.abs(".gitignore"), 0); err != nil {
		t.Fatal(err)
	}
	c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(c.mustEntry(".gitignore").Version)))
	l.write("other/notes.txt", privateNotes)
	l.start()
	l.flush()
	neverUploaded(c, privateNotes)
}

// A machine's change of a protected file waits. The owner writes something into their own, saves a rule that keeps the
// file here, and rejects the change at once. The hub gets the version from before, and not what is on this disk.
func TestRejectRightAfterARuleWasSaved(t *testing.T) {
	const rel, before = ".mcp.json", "{}"
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(rel, before)
	l.flush()
	c.commitAs("dev_mach", "Mach", c.fileChange(rel, `{"mcpServers":{}}`, contract.BaseVersion(c.mustEntry(rel).Version)))
	l.apply()
	l.write(rel, privateNotes)
	l.write(".lunafoldignore", rel+"\n")
	if err := l.s.RejectReview(testCtx(t), testNS, rel); err != nil {
		t.Fatal(err)
	}
	neverUploaded(c, privateNotes)
	l.mustRead(rel, privateNotes)
	if got := c.remoteContent(rel); got != before {
		t.Fatalf("remote %s = %q, want %q", rel, got, before)
	}
}

// A second computer joins with files of its own, and the hub cannot give it the rule file yet. Nobody knows what the
// file says, so nothing new goes up until it is there.
func TestNothingNewGoesUpBeforeTheRulesAreHere(t *testing.T) {
	const rules = "private/\n"
	c := newCluster(t)
	d := digestBytes([]byte(rules))
	c.commitAs("dev_alpha", "Alpha",
		contract.PutFile(".lunafoldignore", contract.BaseAbsent(), d.Chunks, d.CRC32, time.Now().UnixMilli(), false))
	b := c.device("Beta", contract.DeviceLaptop, withFiles(map[string]string{"private/notes.txt": privateNotes, "x.txt": "x"}))
	b.flush()
	neverUploaded(c, privateNotes)
	c.noEntry("x.txt")
	c.base.AddBlob([]byte(rules))
	b.rescan()
	b.flush()
	b.mustRead(".lunafoldignore", rules)
	c.mustEntry("x.txt")
	neverUploaded(c, privateNotes)
}

// Rule files are read as git reads them (gitignore(5), git's wildmatch.c).
func TestRuleFilesAsGitReadsThem(t *testing.T) {
	r := newRules(nil, true)
	for _, tc := range []struct {
		rules, p string
		excluded bool
	}{
		{"\ufeffprivate.txt\r\n*.log\n", "private.txt", true}, // the byte order mark of some editors
		{"Prive\u0301.txt\n", "Priv\u00e9.txt", true},         // a name in decomposed letters
		{"[[:alpha:]]rivate.txt\n", "private.txt", true},
		{"[[:upper:]]rivate.txt\n", "private.txt", false},
		{"notes[[:digit:][:space:]].txt\n", "notes1.txt", true},
		{"notes[![:digit:]].txt\n", "notes1.txt", false},
		{"notes[[:punct:]]txt\n", "notes.txt", true},
		{"notes[[:nothing:]].txt\n", "notesx.txt", false},
	} {
		for _, fold := range []contract.RuleFold{contract.FoldNone, contract.FoldAPFS} {
			want := tc.excluded || fold != contract.FoldNone && strings.Contains(tc.rules, "upper") // such a disk knows no capitals
			f := (&frame{fold: fold}).child([]byte(tc.rules), nil, nil, "")
			if d := r.decide(f, tc.p, false); d.excluded != want {
				t.Errorf("fold %d: %q excludes %q = %v, want %v", fold, tc.rules, tc.p, d.excluded, want)
			}
		}
	}
}

// git reads the info/exclude of the repository, which a linked worktree and a submodule have elsewhere, and follows a
// symlink there (gitrepository-layout(5)).
func TestExcludeOutsideTheGitFolder(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	main := filepath.Join(t.TempDir(), "main", ".git") // not in the space
	outside := func(rel, content string) {
		t.Helper()
		p := filepath.Join(main, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outside("info/exclude", "private.txt\n")
	outside("worktrees/feature/commondir", "../..\n")
	a.write("feature/.git", "gitdir: "+filepath.Join(main, "worktrees", "feature")+"\n")
	a.write("app/.git/modules/lib/info/exclude", "private.txt\n")
	a.write("app/lib/.git", "gitdir: ../.git/modules/lib\n")
	a.mkdir("linked/.git/info")
	a.symlink("linked/.git/info/exclude", filepath.Join(main, "info", "exclude"))
	a.mkdir("folder/.git")
	a.symlink("folder/.git/info", filepath.Join(main, "info"))
	for _, dir := range []string{"feature", "app/lib", "linked", "folder"} {
		a.write(dir+"/private.txt", privateNotes)
		a.write(dir+"/x.txt", "x")
	}
	a.flush()
	neverUploaded(c, privateNotes)
	for _, dir := range []string{"feature", "app/lib", "linked", "folder"} {
		c.mustEntry(dir + "/x.txt")
		c.noEntry(dir + "/private.txt")
	}
}

// The lock that an Office program's owner file makes names the document. None is taken for one that stays here.
func TestNoLockNamesAnIgnoredDocument(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write(".gitignore", "salaries.xlsx\n")
	for _, name := range []string{"salaries.xlsx", "plan.xlsx"} {
		a.write(name, privateNotes+name)
		a.write("~$"+name, "open")
	}
	a.flush()
	locks, err := c.base.Locks(context.Background(), testNS, "")
	if err != nil || len(locks) != 1 || locks[0].Path != "plan.xlsx" {
		t.Fatalf("locks %+v, %v; want plan.xlsx alone", locks, err)
	}
}
