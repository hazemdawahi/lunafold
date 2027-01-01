package sync

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The owner changes a rule file on one of his laptops, and it counts on all of them from the moment it is there (state.md §10.1,
// D-708). Nobody reviews anything, and no file waits without a word.

// rulesPair are two laptops of the owner with the rule file .gitignore, and beside them a server when with says so.
func rulesPair(t *testing.T, rules string, with bool) (c *cluster, a, b *device) {
	c = newCluster(t)
	a, b = c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	if with {
		c.device("Mach", contract.DeviceMachine)
	}
	a.write("keep.txt", "beside it")
	a.write(".gitignore", rules)
	a.flush()
	b.apply()
	b.mustRead(".gitignore", rules)
	b.flush() // the look that new rules ask for is over: from now on b sends nothing by itself
	return c, a, b
}

// inSpace has d sync until the space has the paths: a rule file counts alone only once it stood still.
func (d *device) inSpace(paths ...string) {
	d.t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		d.flush()
		missing := slices.DeleteFunc(slices.Clone(paths), func(p string) bool { _, ok := d.c.entry(p); return ok })
		if len(missing) == 0 {
			return
		}
		if time.Now().After(end) {
			d.t.Fatalf("%s: never went up: %q", d.name, missing)
		}
	}
}

// arrives has d sync until rel is on its disk with want.
func (d *device) arrives(rel, want string) {
	d.t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		d.apply()
		d.flush()
		if got, ok := d.read(rel); ok && got == want {
			return
		}
		if time.Now().After(end) {
			d.t.Fatalf("%s: %s never came", d.name, rel)
		}
	}
}

func (d *device) noReviews() {
	d.t.Helper()
	if got := reviewPaths(d); len(got) > 0 {
		d.t.Fatalf("%s: a review waits for %q", d.name, got)
	}
}

func TestAFolderThatOneLaptopLetsInGoesUpFromAll(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		server, restart, gone bool
	}{{name: "two laptops"}, {name: "with a server", server: true}, {name: "a restart in between", server: true, restart: true},
		{name: "the file is deleted", gone: true}} {
		t.Run(tc.name, func(t *testing.T) {
			c, a, b := rulesPair(t, "notes/\n", tc.server)
			a.write("notes/a.txt", "of alpha")
			b.write("notes/b.txt", "of beta, from before")
			a.flush()
			b.flush()
			if got := c.remotePaths("notes"); len(got) > 0 {
				t.Fatalf("an ignored folder went up: %q", got)
			}
			// One batch: the rule, and what it lets in.
			if tc.gone {
				a.remove(".gitignore")
				a.rescan() // on this laptop a file that is gone counts later: a program may be saving it
			} else {
				a.write(".gitignore", "# nothing\n")
			}
			a.inSpace("notes/a.txt")
			b.apply()
			b.noReviews()
			if tc.restart {
				b.restart()
			}
			b.inSpace("notes/b.txt")
			b.arrives("notes/a.txt", "of alpha")
			b.write("notes/later.txt", "of beta, from now")
			b.inSpace("notes/later.txt")
			a.arrives("notes/later.txt", "of beta, from now")
			b.noReviews()
			a.noReviews()
		})
	}
}

func TestAFolderThatOneLaptopLeavesOutStaysOnAll(t *testing.T) {
	c, a, b := rulesPair(t, "*.log\n", true)
	a.write(".gitignore", "*.log\nprivate/\n")
	a.flush()
	b.apply()
	b.write("private/notes.txt", privateNotes) // at once, before the file stood still
	b.flush()
	b.restart()
	b.write("private/more.txt", privateNotes)
	b.flush()
	neverUploaded(c, privateNotes)
	b.noReviews()
}

// The owner wrote both versions, and one gave way. What either of them leaves out stays on this laptop until the owner has looked
// (D-1174). Then the version that has the name counts alone, as everywhere.
func TestBothLaptopsChangeARuleFileApart(t *testing.T) {
	c, a, b := rulesPair(t, "notes/\nwork/\n", false)
	b.write("notes/b.txt", "let in by the version that has the name")
	b.write("work/b.txt", privateNotes)
	a.write(".gitignore", "work/\n")
	b.write(".gitignore", "notes/\n")
	a.flush()
	b.flush()
	b.arrives(".gitignore", "work/\n")
	if got := b.conflictCopies("", ".gitignore"); len(got) != 1 {
		t.Fatalf("conflict copies %q, one was to keep the version of Beta", got)
	}
	b.write("free.txt", "neither of them leaves it out")
	b.inSpace("free.txt")
	b.restart()
	b.flush()
	if _, there := c.entry("notes/b.txt"); there {
		t.Fatal("notes/b.txt went up, and the version that Beta wrote leaves it out")
	}
	if got := reviewPaths(b); !slices.Equal(got, []string{".gitignore"}) {
		t.Fatalf("reviews %q, both versions were to wait for a look", got)
	}
	if err := b.s.AcceptReview(testCtx(t), testNS, ".gitignore"); err != nil {
		t.Fatal(err)
	}
	b.inSpace("notes/b.txt")
	neverUploaded(c, privateNotes)
	b.noReviews()
}

// A server changed the file and nobody reviewed that. What a laptop writes over it counts on the others too, and their review
// is over.
func TestALaptopWritesOverTheRulesOfAServer(t *testing.T) {
	c, a, b := rulesPair(t, "private/\n", true)
	c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(c.mustEntry(".gitignore").Version)))
	b.apply()
	if got := reviewPaths(b); !slices.Equal(got, []string{".gitignore"}) {
		t.Fatalf("reviews %q, the server's change was to wait", got)
	}
	b.write("private/b.txt", privateNotes)
	b.flush()
	neverUploaded(c, privateNotes)
	a.apply()
	a.write(".gitignore", "# nothing, says the owner\nother/\n")
	a.flush()
	b.arrives(".gitignore", "# nothing, says the owner\nother/\n")
	b.noReviews()
	b.inSpace("private/b.txt")
	b.write("other/b.txt", "stays")
	b.flush()
	c.noEntry("other/b.txt")
}

// listerDown does not say what the owner's devices are until it has the router back.
type listerDown struct {
	asked atomic.Int32
	st    atomic.Pointer[testStorage]
}

func (l *listerDown) Devices(ctx context.Context) ([]contract.Device, error) {
	if st := l.st.Load(); st != nil {
		return st.Devices(ctx)
	}
	l.asked.Add(1)
	return nil, routerDown()
}

// The router does not say who wrote the file: it waits for that word, and no review keeps the owner's own rules out.
func TestARuleFileWaitsForTheWordWhoWroteIt(t *testing.T) {
	withoutBook(t, "with one the signature says who wrote it, and nobody asks the hub")
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.write(".gitignore", "notes/\n")
	r.d.write("notes/a.txt", "a")
	r.d.flush()
	r.c.device("Beta", contract.DeviceLaptop)
	down := &listerDown{}
	if err := r.e.call(r.ctx, func(context.Context) error { r.e.s.devices.lister = down; return nil }); err != nil {
		t.Fatal(err)
	}
	r.c.commitAs("dev_beta", "Beta", r.c.fileChange(".gitignore", "# nothing\n", contract.BaseVersion(r.c.mustEntry(".gitignore").Version)))
	r.d.apply()
	r.d.mustRead(".gitignore", "notes/\n")
	r.d.noReviews()
	if down.asked.Load() == 0 {
		t.Fatal("nobody asked who wrote the rule file, so this test shows nothing")
	}
	down.st.Store(r.d.st)
	r.advance(2*time.Minute, time.Second)
	r.d.mustRead(".gitignore", "# nothing\n")
	r.d.noReviews()
	r.until("notes/a.txt to go up", time.Second, 5*time.Minute, func() bool { return r.committed("notes/a.txt") })
}
