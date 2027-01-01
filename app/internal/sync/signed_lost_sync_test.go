package sync

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// The person lost a machine and came back with the recovery code (state.md §18.8, trust.md §16.1). What only that machine had written comes
// to every machine once, and the new computer signs it again.

// newer brings in the computer Newer with the recovery code after lost were lost.
func (c *cluster) newer(lost ...string) *device {
	c.t.Helper()
	c.signs.byCode("Newer", lost, nil)
	return c.device("Newer", contract.DeviceLaptop)
}

// allBy waits until the hub has every one of names with a signature of the device by.
func (c *cluster) allBy(by string, names ...string) {
	c.t.Helper()
	at := time.Now().Add(30 * time.Second)
	for {
		var not []string
		for _, p := range names {
			now := c.nowAt(p)
			switch {
			case now.entry != nil && now.entry.Signed != nil && now.entry.Signed.By == by, now.gone != nil && now.gone.Signed.By == by:
			default:
				not = append(not, p)
			}
		}
		if len(not) == 0 {
			return
		}
		if time.Now().After(at) {
			c.t.Fatalf("%d of %d are not signed by %s, such as %s", len(not), len(names), by, not[0])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// onlySays fails unless the one line about changes that d did not use, or kept something from, begins with line; "": there is none.
func (d *device) onlySays(line string) {
	d.t.Helper()
	got := d.warnings(contract.WarnChangeNotUsed)
	if (len(got) == 0) != (line == "") || len(got) > 1 || len(got) == 1 && !strings.HasPrefix(got[0].Message, line) {
		d.t.Errorf("%s says %v, want %q", d.name, got, line)
	}
}

// calm fails when a device says anything about changes that it did not use, or asks the person for something.
func (d *device) calm() {
	d.t.Helper()
	d.onlySays("")
	if got := d.toReview(); len(got) != 0 {
		d.t.Errorf("%s asks for a yes: %q", d.name, got)
	}
}

func TestALostComputerGivesItsFilesBack(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 12)
	old.write("gone.txt", "soon")
	old.write("app/.claude/settings.json", `{"model": "opus"}`)
	old.mkdir("empty")
	old.flush()
	old.remove("gone.txt")
	old.puts("work/f003.txt", "a later text")
	old.stop()

	n := c.newer(old.id)
	n.allThere(names, true)
	n.mustRead("work/f003.txt", "a later text")
	n.mustRead("app/.claude/settings.json", `{"model": "opus"}`)
	n.wantNone("gone.txt")
	if !n.exists("empty") {
		t.Error("the empty folder did not come")
	}
	all := append(slices.Clone(names), "app/.claude/settings.json", "empty", "work", "app")
	c.allBy(n.id, all...)
	c.allBy(old.id, "gone.txt") // nobody stands for a delete of it: there is no file that goes for it without a copy
	n.calm()
	noConflictCopies(t, c, n)

	// Somebody who comes later gets all of it from the new computer, and an edit goes on from there.
	n.puts("work/f001.txt", "goes on")
	b := c.device("Beta", contract.DeviceLaptop)
	b.allThere(names, true)
	b.mustRead("work/f001.txt", "goes on")
	b.wantNone("gone.txt")
	b.calm()
}

// "I took it out before" is another answer: a hacked hub can show an old list, and what that machine wrote since is nobody's.
func TestAComputerThatWasRemovedBeforeGivesNothing(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 5)
	old.flush()
	old.stop()
	c.signs.byCode("Newer", nil, []string{old.id})
	n := c.device("Newer", contract.DeviceLaptop)
	n.allThere(names, false)
	eventually(t, 30*time.Second, "a line that names them", func() bool { return n.signedLine(reasonUnknownWriter) != "" })
	n.puts("new.txt", "new")
	if c.remoteContent("new.txt") != "new" || c.remoteContent(names[0]) != "text "+names[0] {
		t.Error("the new computer's own file did not go up, or the hub lost what was there")
	}
}

// Its keys are with a thief, who never heard of the list, and the hub does what the thief wants.
func TestALostComputerCountsOnce(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	old.puts(plan, "one")
	old.stop()
	dir := t.TempDir()
	signtest.CopyDir(t, dir, c.signs.seatOf(old.id).m.Dir)
	thief := signing.Open(dir)

	n := c.newer(old.id)
	n.mustRead(plan, "one")
	c.allBy(n.id, plan)
	late := func(p, text string) contract.ChangeItem {
		ch := c.fileChange(p, text, contract.BaseAbsent())
		s, err := thief.SignChangeAt(testNS, sentEntry(ch), c.stampAt(p), max(time.Now().UnixMilli(), c.stampAt(p))+1000)
		if err != nil {
			t.Fatal(err)
		}
		s.By = old.id
		ch.Signed = &s
		return itemOf(ch, c.base.Head(testNS)+100)
	}
	told := []contract.ChangeItem{late(plan, "of the thief"), late("work/evil.txt", "evil")}
	for _, again := range []func(){func() { n.insists(told...) }, n.relists, n.restart, n.relists} {
		again()
		n.mustRead(plan, "one")
		n.wantNone("work/evil.txt")
		n.wantNot("work/evil.txt", reasonUnknownWriter)
	}
}

// A computer that was off while the lost one went on has older texts. It takes the newest ones, and sends none of its own over them.
func TestALostComputerAndAnOlderText(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	for _, p := range []string{"a.txt", "b.txt", "c.txt"} {
		old.puts(p, "one")
	}
	b.apply()
	b.mustRead("a.txt", "one")
	b.stop()
	for _, p := range []string{"a.txt", "b.txt"} {
		old.puts(p, "two")
	}
	old.remove("c.txt")
	old.puts("new.txt", "new")
	old.stop()
	b.write("b.txt", "mine")

	c.signs.byCode("Newer", []string{old.id}, nil) // it is not on yet
	b.start()
	b.apply()
	b.flush()
	b.mustRead("a.txt", "two")
	b.mustRead("new.txt", "new")
	b.wantNone("c.txt")
	copies := b.conflictCopies("", "b.txt")
	if len(copies) != 1 {
		t.Fatalf("copies %q of %q", copies, b.names(""))
	}
	texts := []string{}
	for _, p := range []string{"b.txt", copies[0]} {
		text, _ := b.read(p)
		texts = append(texts, text)
	}
	if slices.Sort(texts); !slices.Equal(texts, []string{"mine", "two"}) {
		t.Errorf("both texts should be there: %q", texts)
	}
	if got := c.remoteContent("a.txt"); got != "two" {
		t.Errorf("the hub has %q", got)
	}
	b.onlySays("Old deleted 1 file before you removed it. It is in ")

	n := c.device("Newer", contract.DeviceLaptop)
	n.mustRead("a.txt", "two")
	n.mustRead("new.txt", "new")
	n.wantNone("c.txt")
	c.allBy(n.id, "a.txt", "new.txt")
	b.apply()
	b.mustRead("a.txt", "two")
	b.wantNone("c.txt")
	n.calm()
}

// The first copy of the new computer is cut in its middle, twice, and goes on.
func TestALostComputerAndAFirstCopyThatIsCut(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 40)
	old.flush()
	old.stop()
	c.signs.byCode("Newer", []string{old.id}, nil)
	var left atomic.Int64
	left.Store(10)
	n := c.device("Newer", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.storage = func(d *device, s contract.Storage) contract.Storage {
			d.st.mu.Lock()
			defer d.st.mu.Unlock()
			d.st.onGetBlob = func(string) error {
				if left.Add(-1) < 0 {
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				}
				return nil
			}
			return s
		}
	})
	n.stop()
	left.Store(10)
	n.start()
	n.stop()
	left.Store(1000)
	n.start()
	n.apply()
	for _, p := range names {
		n.mustRead(p, "text "+p)
	}
	c.allBy(n.id, names...)
	n.calm()
	noConflictCopies(t, c, n)
}

// What a server wrote counts as before: a file that can start programs waits for the person, and its deletes are nobody's.
func TestALostServerGivesItsFilesBack(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, box := c.device("Old", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	old.puts("keep.txt", "of the computer")
	box.apply()
	old.stop()
	box.write("out/model.txt", "a model")
	box.write("app/.mcp.json", "{}")
	box.flush()
	box.stop()

	n := c.newer(old.id, box.id)
	n.mustRead("keep.txt", "of the computer")
	n.mustRead("out/model.txt", "a model")
	if got := n.toReview(); !slices.Equal(got, []string{"app/.mcp.json"}) || n.exists("app/.mcp.json") {
		t.Fatalf("waits for a yes: %q, there: %v", got, n.exists("app/.mcp.json"))
	}
	c.allBy(n.id, "keep.txt", "out/model.txt")
	n.restart()
	n.relists()
	if got := n.toReview(); !slices.Equal(got, []string{"app/.mcp.json"}) {
		t.Fatalf("after a restart waits %q", got)
	}
	if err := n.s.AcceptReview(testCtx(t), testNS, "app/.mcp.json"); err != nil {
		t.Fatal(err)
	}
	n.flush()
	n.mustRead("app/.mcp.json", "{}")
	c.allBy(n.id, "app/.mcp.json")
	n.calm()
}

// The first new computer broke too, before it had signed anything again.
func TestTwoLostComputersOneAfterTheOther(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 5)
	old.flush()
	old.stop()
	first := c.signs.byCode("First", []string{old.id}, nil)
	n := c.newer(first)
	n.allThere(names, true)
	c.allBy(n.id, names...)
	n.calm()
}

// A server that was on takes what the lost computer had sent while it was off, and everything else stays as it was.
func TestALostComputerAndAServerThatStays(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, box := c.device("Old", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	names := bulk(old, "work", 5)
	old.flush()
	box.apply()
	box.stop()
	old.puts("work/f000.txt", "a later text")
	old.puts("work/late.txt", "late")
	old.remove(names[1])
	old.flush()
	old.stop()
	c.signs.byCode("Newer", []string{old.id}, nil)
	box.start()
	box.apply()
	check := func() {
		t.Helper()
		box.mustRead("work/f000.txt", "a later text")
		box.mustRead("work/late.txt", "late")
		box.wantNone(names[1])
		box.allThere(names[2:], true)
		box.onlySays("Old deleted 1 file before you removed it. It is in ")
	}
	check()
	n := c.device("Newer", contract.DeviceLaptop)
	c.allBy(n.id, "work/f000.txt", "work/late.txt", names[2])
	box.apply()
	check()
	noConflictCopies(t, c, box)
}

// A whole repository of an only computer.
func TestALostComputerGivesItsRepositoryBack(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	old.mkdir("proj")
	old.gitIn("proj", "init", "-q", "-b", "main")
	for _, text := range []string{"base", "one", "two"} {
		old.commitIn("proj", text)
	}
	gitWork([]string{"branch", "side"}, []string{"tag", "v1"})(old)
	r := &repo{t: t, c: c, devs: []*device{old}}
	r.settle()
	refs, head := old.refs(), old.gitIn("proj", "rev-parse", "HEAD")
	old.stop()

	n := c.newer(old.id)
	r.devs = []*device{n}
	r.settle()
	if got := n.refs(); len(got) != len(refs) || got["refs/heads/main"] != refs["refs/heads/main"] || got["refs/heads/side"] != refs["refs/heads/side"] {
		t.Errorf("refs %v, want %v", got, refs)
	}
	if got := n.gitIn("proj", "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD %s, want %s", got, head)
	}
	n.gitIn("proj", "fsck", "--strict")
	if got := strings.TrimSpace(n.gitIn("proj", "status", "--porcelain")); got != "" {
		t.Errorf("git status says %q", got)
	}
	n.calm()
	r.noConflict()
	n.commitIn("proj", "three")
	r.settle()
	n.gitIn("proj", "fsck", "--strict")
	c.allBy(n.id, "proj/.git/HEAD", "proj/.git/refs/heads/side", "proj/.git/config")
}

// twoPages gives the index in two pages, and runs between after the first one, once.
type twoPages struct {
	contract.Storage
	at      string // the first path of the second page
	between func()
}

func (s *twoPages) Index(ctx context.Context, ns string, opts contract.IndexOptions) (contract.IndexPage, error) {
	if s.between == nil || opts.Prefix != "" {
		return s.Storage.Index(ctx, ns, opts)
	}
	second := opts.Cursor == "second"
	if second {
		s.between()
		s.between, opts.Cursor = nil, ""
	}
	page, err := s.Storage.Index(ctx, ns, opts)
	if err != nil || page.NextCursor != nil {
		return page, errors.Join(err, errors.New("the test wants an index of one page"))
	}
	page.Entries = slices.DeleteFunc(page.Entries, func(e contract.Entry) bool { return (e.Path >= s.at) != second })
	page.Gone = slices.DeleteFunc(page.Gone, func(g contract.SignedGone) bool { return (g.Path >= s.at) != second })
	if !second {
		next := "second"
		page.NextCursor = &next
	}
	return page, nil
}

// A computer reads the index page by page. After the first page the lost one sends its last file, then the list comes, and the second page has
// a change that names it. The file stands on no page, and the feed names it when the look is over.
func TestTheListWithALostComputerComesInTheMiddleOfALook(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	pages := &twoPages{at: "m"}
	old := c.device("Old", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.storage = func(_ *device, s contract.Storage) contract.Storage { pages.Storage = s; return pages }
	})
	old.puts("a.txt", "one")
	b.apply()
	pages.between = func() {
		old.puts("late.txt", "the last file")
		old.stop()
		c.signs.byCode("Newer", []string{old.id}, nil)
		n := c.device("Newer", contract.DeviceLaptop)
		n.puts("z.txt", "of the new one")
		n.stop()
	}
	b.lie(func(l *lies) { l.expired = true })
	b.apply()
	if pages.between != nil {
		t.Fatal("the list did not come in the middle")
	}
	b.truth()
	b.apply()
	b.mustRead("z.txt", "of the new one")
	b.mustRead("late.txt", "the last file")
	b.calm()
}
