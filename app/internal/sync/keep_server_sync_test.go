package sync

import (
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// A server and a folder that is kept on one computer: the hub shows it nothing of the folder (contracts/keep-here.md §5 and §6).

// closes and opens are the hub's part of a click and of "Sync again".
func (c *cluster) closes(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shut = append(c.shut, p)
}

func (c *cluster) opens(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shut = slices.DeleteFunc(c.shut, func(q string) bool { return q == p })
}

// closedFor are the folders that the hub hides from a device.
func (c *cluster) closedFor(id string) []string {
	if !c.isServer(id) {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.shut)
}

func (c *cluster) hidden(id, p string) bool { return underAny(p, c.closedFor(id)) }

func (c *cluster) closedTo(req contract.CommitRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.shut {
		if err := lockedAt(req, p, "dev_other"); err != nil {
			return err
		}
	}
	return nil
}

func (c *cluster) hideIn(id string, page *contract.ChangesPage) {
	page.Kept = c.closedFor(id)
	if len(page.Kept) == 0 {
		return
	}
	var shown []contract.ChangeRecord
	for _, r := range page.Changes {
		page.NextSince = max(page.NextSince, r.Seq)
		r.Items = slices.DeleteFunc(slices.Clone(r.Items), func(it contract.ChangeItem) bool { return underAny(it.Path, page.Kept) })
		if len(r.Items) > 0 {
			shown = append(shown, r)
		}
	}
	page.Changes = shown
}

// indexFor fills a page as the hub does: one without anything to show is no page.
func (c *cluster) indexFor(id string, ask func(contract.IndexOptions) (contract.IndexPage, error), o contract.IndexOptions) (contract.IndexPage, error) {
	closed := c.closedFor(id)
	for {
		page, err := ask(o)
		if err != nil || len(closed) == 0 {
			return page, err
		}
		page.Kept = closed
		page.Entries = slices.DeleteFunc(page.Entries, func(e contract.Entry) bool { return underAny(e.Path, closed) })
		page.Gone = slices.DeleteFunc(page.Gone, func(g contract.SignedGone) bool { return underAny(g.Path, closed) })
		if len(page.Entries)+len(page.Gone) > 0 || page.NextCursor == nil || *page.NextCursor == "" {
			return page, nil
		}
		o.Cursor = *page.NextCursor
	}
}

// withAndWithoutBook runs a test with signed changes, and as it was without.
func withAndWithoutBook(t *testing.T, test func(t *testing.T)) {
	t.Run("signed", test)
	t.Run("unsigned", func(t *testing.T) {
		withoutBook(t, "a hub without a list of machines says less of what was deleted")
		test(t)
	})
}

// keptBy is the entry of another computer's folder, written before the device starts.
func keptBy(f *keephere.Folder, p string) deviceOption {
	return withBefore(func(d *device) {
		*f = d.entry(keephere.Folder{Path: p, HubPath: p, State: contract.KeepKept, By: &keephere.Holder{DeviceID: "dev_other", Name: "Other"}})
	})
}

// The hub closed the folder, and the server asks before its own list has it. It takes nothing that is missing for a delete, sends
// nothing, and does not go past what it was not shown. It goes on as soon as the list is there.
func TestAPageBeforeTheListOnAServer(t *testing.T) {
	withAndWithoutBook(t, func(t *testing.T) {
		for _, how := range []string{"feed", "index", "after a restart"} {
			t.Run(how, func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(map[string]string{"p/a.txt": "1", "p/d/b.txt": "1", "q/x.txt": "1"}))
				a.flush()
				box := c.device("Box", contract.DeviceMachine, withKeeping())
				box.apply()
				had := map[string]string{"p/a.txt": "1", "p/d/b.txt": "1"}
				box.has(had, "p")
				a.edit("p/a.txt", "2") // on its way when the folder is closed
				c.closes("p")
				a.keep("p")
				a.edit("q/x.txt", "2")
				before := box.s.Status()[0].AppliedSeq
				switch how {
				case "index":
					box.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
				case "after a restart":
					box.restart()
				}
				for range 3 {
					if _, err := box.s.Apply(testCtx(t), testNS); !contract.IsCode(err, contract.CodeUnavailable) {
						t.Fatalf("it used a page that leaves out a folder it knows nothing of: %v", err)
					}
				}
				box.has(had, "p")
				if at := box.s.Status()[0].AppliedSeq; at > before {
					t.Fatalf("it went past what it was not shown: %d, then %d", before, at)
				}
				f := box.closed("p")
				box.apply()
				box.rescan()
				box.has(had, "p")
				box.has(map[string]string{"q/x.txt": "2"}, "q")
				if s := box.s.Status()[0]; s.AppliedSeq != c.base.Head(testNS) || s.LastError != nil {
					t.Fatalf("the rest waits: %+v", s)
				}
				box.neverNamed("p")

				c.opens("p")
				box.mustLift(f)
				box.apply()
				box.has(map[string]string{"p/a.txt": "2", "p/d/b.txt": "1"}, "p")
				box.flush()
				box.neverNamed("p")
			})
		}
	})
}

// "Sync again": each server has the whole project, whatever it saw of it before. What one wrote there itself is not lost.
func TestEachServerHasTheWholeProjectAfterSyncAgain(t *testing.T) {
	withAndWithoutBook(t, func(t *testing.T) {
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(map[string]string{"p/a.txt": "1", "p/both.txt": "1", "p/gone.txt": "1", "p/same.txt": "1",
			"p/d/b.txt": "1", "p/d/mine.txt": "1", "q/x.txt": "1"}))
		a.flush()
		server := func(name string, opts ...deviceOption) *device {
			return c.device(name, contract.DeviceMachine, append(opts, withKeeping())...)
		}
		on, off, old := server("On"), server("Off"), server("Old")
		for _, d := range []*device{on, off, old} {
			d.apply()
		}
		a.edit("p/d/b.txt", "right before the click")
		off.stop()
		old.stop()
		fa := a.keep("p")
		c.closes("p")
		kept := map[*device]keephere.Folder{on: on.closed("p")}
		a.write("p/a.txt", "2")
		a.write("p/both.txt", "the computer wrote")
		a.write("p/new/deep.txt", "2")
		a.remove("p/gone.txt")
		a.edit("q/x.txt", "2")
		old.write("p/both.txt", "the server wrote")
		old.write("p/d/mine.txt", "the server's own")
		old.write("p/only.txt", "only on the server")

		had := on.texts("p")
		on.apply()
		on.has(had, "p")
		var fresh, small keephere.Folder
		added := server("Added", keptBy(&fresh, "p"))
		kept[added] = fresh
		full := server("Full", keptBy(&small, "p"))
		kept[full] = small
		for _, d := range []*device{on, added, full} {
			d.apply()
			d.has(map[string]string{"q/x.txt": "2"}, "q")
		}
		for _, d := range []*device{added, full} {
			if d.exists("p") {
				t.Fatalf("%s has the folder: %q", d.name, d.names("p"))
			}
		}
		// Old comes back while the folder is closed, and Off only after it was opened: that one never hears of the click.
		old.entry(keephere.Folder{Path: "p", HubPath: "p", State: contract.KeepKept, By: &keephere.Holder{DeviceID: "dev_other", Name: "Other"}})
		old.start()
		kept[old] = old.kept.List()[0]
		old.flush()
		old.neverNamed("p")

		full.st.mu.Lock()
		full.st.onGetBlob = func(string) error { return syscall.ENOSPC }
		full.st.mu.Unlock()
		c.opens("p")
		a.mustLift(fa)
		a.flush()
		off.start()
		for d, f := range kept {
			if d != full {
				d.mustLift(f)
			}
		}
		_ = full.lift(kept[full])
		_, _ = full.s.Apply(testCtx(t), testNS)
		full.st.mu.Lock()
		full.st.onGetBlob = nil
		full.st.mu.Unlock()
		if len(full.kept.List()) > 0 {
			full.mustLift(kept[full])
		}
		everywhere(a, on, off, old, added, full)

		want := a.texts("")
		for _, d := range []*device{on, off, old, added, full} {
			d.has(want, "")
		}
		var texts []string
		for p, text := range want {
			if texts = append(texts, text); strings.HasPrefix(p, "p/gone") {
				t.Errorf("%s came back", p)
			}
		}
		for _, text := range []string{"2", "the computer wrote", "the server wrote", "the server's own", "only on the server", "right before the click", "1"} {
			if !slices.Contains(texts, text) {
				t.Errorf("%q was lost: %q", text, want)
			}
		}
		for p, text := range map[string]string{"p/a.txt": "2", "p/new/deep.txt": "2", "p/d/b.txt": "right before the click", "p/same.txt": "1"} {
			if want[p] != text {
				t.Errorf("%s is %q", p, want[p])
			}
		}
	})
}

// The folder is closed again while a server still compares: it ends that, and keeps its files and its entry.
func TestClosedAgainWhileAServerCompares(t *testing.T) {
	withAndWithoutBook(t, func(t *testing.T) {
		for _, again := range []string{"p", "p/d"} {
			t.Run(again, func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(map[string]string{"p/a.txt": "1", "p/d/b.txt": "1"}))
				a.flush()
				box := c.device("Box", contract.DeviceMachine, withKeeping())
				box.apply()
				fa := a.keep("p")
				c.closes("p")
				f := box.closed("p")
				a.edit("p/a.txt", "2")
				c.opens("p")
				a.mustLift(fa)
				a.flush()
				c.closes(again) // this server has not heard of the second click
				if err := box.lift(f); !contract.IsCode(err, contract.CodeUnavailable) {
					t.Fatalf("it compared with an answer that leaves the folder out: %v", err)
				}
				box.has(map[string]string{"p/a.txt": "1", "p/d/b.txt": "1"}, "p")
				if len(box.kept.List()) != 1 {
					t.Fatal("its entry is gone")
				}
				box.flush()
				box.neverNamed("p")
				c.opens(again)
				box.mustLift(f)
				box.apply()
				box.has(map[string]string{"p/a.txt": "2", "p/d/b.txt": "1"}, "p")
			})
		}
	})
}

// openedElsewhere takes a folder that another computer opened, as the program does: by the signature of that computer.
func (d *device) openedElsewhere(f keephere.Folder) error {
	l := d.liftOf(f)
	f = d.kept.List()[slices.IndexFunc(d.kept.List(), func(o keephere.Folder) bool { return o.ID == f.ID })]
	l.Opened, l.Theirs, l.Accepted = f.HubPath, max(f.At, 1), f.Accepted
	l.Accept = func() error {
		_, err := d.kept.Change(f.ID, f.Path, func(f *keephere.Folder) { f.Accepted = true })
		return err
	}
	return d.s.Lift(testCtx(d.t), testNS, l)
}

// "Sync again" stops in the middle on a server: the folder's own signed entry is there by then, and files are missing. The next try goes on
// until the server has the whole project. That signature opens nothing that was closed after it.
func TestSyncAgainStopsInTheMiddleOnAServer(t *testing.T) {
	for _, how := range []string{"a full disk", "a cut line", "a restart"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(map[string]string{"p/a.txt": "1", "p/b.txt": "1", "p/d/c.txt": "1"}))
			a.flush()
			box := c.device("Box", contract.DeviceMachine, withKeeping())
			box.apply()
			closes := func() (mine, theirs keephere.Folder) {
				mine = a.keep("p")
				c.closes("p")
				theirs = box.entry(keephere.Folder{Path: "p", HubPath: "p", State: contract.KeepKept, At: time.Now().UnixMilli(),
					By: &keephere.Holder{DeviceID: a.id, Name: a.name}})
				box.take("p", contract.KeepKept)
				time.Sleep(3 * time.Millisecond) // the stamps are in milliseconds
				return mine, theirs
			}
			fa, f := closes()
			for _, p := range []string{"p/a.txt", "p/b.txt", "p/d/c.txt"} {
				a.write(p, "2, and longer")
			}
			box.write("p/a.txt", "the server's own")
			c.opens("p")
			l := a.liftOf(fa)
			l.Opened = "p"
			if err := a.s.Lift(testCtx(t), testNS, l); err != nil {
				t.Fatal(err)
			}
			a.flush()

			stop, n := error(syscall.ENOSPC), atomic.Int32{} // some files come side by side
			if how != "a full disk" {
				stop = contract.NewError(contract.CodeUnavailable, "the line is cut")
			}
			hook := func(fn func(string) error) {
				box.st.mu.Lock()
				defer box.st.mu.Unlock()
				box.st.onGetBlob = fn
			}
			hook(func(string) error {
				if n.Add(1) > 1 {
					return stop
				}
				return nil
			})
			if err := box.openedElsewhere(f); err == nil || n.Load() < 2 {
				t.Fatalf("it did not stop in the middle: %v after %d files", err, n.Load())
			}
			box.flush()
			box.neverNamed("p/")
			hook(nil)
			if how == "a restart" {
				box.stop()
				box.openKept()
				box.start()
			}
			if err := box.openedElsewhere(f); err != nil {
				t.Fatal("the next try:", err)
			}
			everywhere(a, box)
			want := a.texts("p")
			box.has(want, "p")
			if texts := slices.Collect(maps.Values(want)); want["p/b.txt"] != "2, and longer" || want["p/d/c.txt"] != "2, and longer" ||
				!slices.Contains(texts, "the server's own") || !slices.Contains(texts, "2, and longer") {
				t.Fatalf("the folder is not whole: %q", want)
			}

			_, f = closes()
			if _, err := box.kept.Change(f.ID, "", func(f *keephere.Folder) { f.At = 1 }); err != nil { // the clock of the computer is ahead
				t.Fatal(err)
			}
			c.opens("p") // the hub alone
			if err := box.openedElsewhere(f); !contract.IsCode(err, contract.CodeForbidden) {
				t.Fatalf("the signature from before the second click opened it: %v", err)
			}
		})
	}
}
