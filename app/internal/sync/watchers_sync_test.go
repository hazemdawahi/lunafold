package sync

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Two computers that watch the same space. What one writes reaches the other's disk, where its watcher
// sees it: a computer that took a file it received for a change of its own would send it back, and the
// two would answer each other without end. Here both write, change, rename and remove at the same time.
// After that both folders and the router hold the same, nothing became a conflict copy, and for five
// seconds neither computer asks the router for anything, though programs touch every file meanwhile.
func TestTwoLiveWatchersGoQuiet(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(100*time.Millisecond))
	b := c.device("Beta", contract.DeviceLaptop, withWatcher(100*time.Millisecond))
	c.sendHeads(a, b)
	askedA, askedB := a.asked(), b.asked()

	want := map[string]string{} // what all three must hold: every step below changes it too
	write := func(d *device, p, text string) {
		t.Helper()
		d.write(p, text)
		for dir := parentOf(p); dir != ""; dir = parentOf(dir) {
			want[dir] = "(folder)"
		}
		want[p] = text
	}
	remove := func(d *device, p string) {
		t.Helper()
		d.remove(p)
		maps.DeleteFunc(want, func(q, _ string) bool { return isUnder(q, p) })
	}
	rename := func(d *device, from, to string) {
		t.Helper()
		if err := os.Rename(d.abs(from), d.abs(to)); err != nil {
			t.Fatal(err)
		}
		for q, text := range maps.Clone(want) {
			if isUnder(q, from) {
				delete(want, q)
				want[to+q[len(from):]] = text
			}
		}
	}

	// Both write, each in a folder of its own and both in one. In the pauses a round starts while the
	// other computer writes on.
	for i := range 24 {
		write(a, fmt.Sprintf("alpha/%02d.txt", i), fmt.Sprint("alpha ", i))
		write(b, fmt.Sprintf("beta/%d/%02d.txt", i%4, i), fmt.Sprint("beta ", i))
		write(a, fmt.Sprintf("both/alpha %02d.txt", i), fmt.Sprint("alpha here ", i))
		write(b, fmt.Sprintf("both/beta %02d.txt", i), fmt.Sprint("beta here ", i))
		time.Sleep(time.Duration(i%4) * 60 * time.Millisecond)
	}
	c.agree(want, a, b)

	// Then each works on what the other one wrote.
	for i := range 24 {
		fromB, fromA := fmt.Sprintf("beta/%d/%02d.txt", i%4, i), fmt.Sprintf("alpha/%02d.txt", i)
		switch i % 3 {
		case 0:
			write(a, fromB, "changed by alpha")
			write(b, fromA, "changed by beta")
		case 1:
			rename(a, fromB, fromB+".renamed")
			rename(b, fromA, fromA+".renamed")
		case 2:
			remove(a, fromB)
			remove(b, fromA)
		}
		time.Sleep(time.Duration(i%4) * 60 * time.Millisecond)
	}
	rename(a, "beta/0", "beta/moved")
	rename(b, "alpha/00.txt", "alpha/00.TXT") // only the case of the name
	a.symlink("both/link", "beta 00.txt")
	want["both/link"] = "(link) beta 00.txt"
	b.mkdir("both/empty")
	want["both/empty"] = "(folder)"
	if err := os.Chmod(b.abs("alpha/03.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" { // a PC's disk has no executable bit (D-425)
		want["alpha/03.txt"] = "(program) changed by beta"
	}
	c.agree(want, a, b)

	// A checkout or a build touches files without a change. The watchers see it; nothing may go out.
	before := askedA() + askedB()
	for p := range want {
		a.setMtime(p, time.Now())
		b.setMtime(p, time.Now())
	}
	time.Sleep(5 * time.Second)
	if after := askedA() + askedB(); after != before {
		t.Fatalf("five quiet seconds were not quiet\nbefore:%s\nafter:%s", before, after)
	}
	// It was not quiet because a watcher had died.
	write(a, "last/alpha.txt", "one more")
	write(b, "last/beta.txt", "one more")
	c.agree(want, a, b)
}

// An ignored folder is not entered, whichever rule ignores it (state.md §10.1, §10.2). A folder that
// nobody may read stops a scan that comes to it, so a round that goes through never looked inside.
func TestIgnoredFoldersAreNotEntered(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	lock := func(rel string) {
		a.mkdir(rel)
		if err := setClosed(a.abs(rel), true); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = setClosed(a.abs(rel), false) })
	}
	noticed := func() string {
		_, err := a.s.Flush(testCtx(t), testNS)
		if rep := a.report(); err != nil || rep.LastError != nil || len(rep.Warnings) > 0 {
			return fmt.Sprintf("flush: %v, last error %+v, warnings %+v", err, rep.LastError, rep.Warnings)
		}
		// On Windows the folder waits like a file that another program holds, and is only named after some tries (D-422).
		var waits []string
		e := a.s.engine(testNS)
		if err := e.call(testCtx(t), func(context.Context) error {
			waits = slices.Sorted(maps.Keys(e.inUse))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(waits) > 0 {
			return fmt.Sprintf("these wait: %q", waits)
		}
		return ""
	}
	a.write(".gitignore", "build/\n")
	a.write(".lunafoldignore", "data/\n")
	a.write("src/app.go", "package app")
	lock("build/locked")
	lock("data/locked")
	lock("node_modules/locked") // a built-in rule
	if got := noticed(); got != "" {
		t.Fatalf("a scan entered an ignored folder: %s", got)
	}
	c.mustEntry("src/app.go")
	// The control: where nothing ignores it, the same folder is noticed.
	lock("src/locked")
	if noticed() == "" {
		t.Fatal("a folder that nobody may read went unnoticed, so this test proves nothing")
	}
}

// ---- Two folders and the router, side by side ----

// sendHeads tells devs every new head, as the router's sync.head does (state.md §6), until the test ends.
func (c *cluster) sendHeads(devs ...*device) {
	stop, done := make(chan struct{}), make(chan struct{})
	c.t.Cleanup(func() {
		close(stop)
		<-done
	})
	go func() {
		defer close(done)
		sent := int64(-1)
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if h := c.base.Head(testNS); h != sent {
				sent = h
				for _, d := range devs {
					d.s.OnHead(testNS, h)
				}
			}
		}
	}()
}

// asked counts what d asks the router for from now on; the function it returns says how much by now.
func (d *device) asked() func() string {
	var pages atomic.Int64
	d.st.mu.Lock()
	d.st.onChanges = func() { pages.Add(1) }
	d.st.mu.Unlock()
	blobs := d.countBlobReads("")
	return func() string {
		return fmt.Sprintf("\n  %s: %d commits, %d missing checks, %d feed pages, %d index pages, %d blob reads", d.name,
			len(d.st.requests()), d.st.missingChecks(), pages.Load(), d.st.indexCalls(), blobs.Load())
	}
}

// agree waits until the router and the folder of every device in devs hold want and nothing waits on
// any of them. A tree is a map of path → text for a file, or what else is there (note).
func (c *cluster) agree(want map[string]string, devs ...*device) {
	c.t.Helper()
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		head := c.base.Head(testNS)
		wrong := unlike("the router", want, c.inRouter())
		for _, d := range devs {
			wrong += unlike(d.name, want, d.onDisk())
			if st := d.s.Status()[0]; st.AppliedSeq != head || st.PendingUploads+st.PendingDownloads > 0 || st.LastError != nil {
				wrong += fmt.Sprintf("\n  %s is not done: applied %d of %d, %d to send, %d to fetch, last error %+v",
					d.name, st.AppliedSeq, head, st.PendingUploads, st.PendingDownloads, st.LastError)
			}
		}
		if wrong == "" && c.base.Head(testNS) == head {
			return
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("after a minute, at head %d, the folders and the router are not what they should be:%s", head, wrong)
		}
	}
}

// unlike lists where who's tree got differs from want ("" = nowhere).
func unlike(who string, want, got map[string]string) string {
	var out []string
	for p, text := range want {
		if have, ok := got[p]; !ok {
			out = append(out, fmt.Sprintf("\n  %s: %s is missing", who, p))
		} else if have != text {
			out = append(out, fmt.Sprintf("\n  %s: %s holds %q, want %q", who, p, have, text))
		}
	}
	for p, text := range got {
		if _, ok := want[p]; !ok {
			out = append(out, fmt.Sprintf("\n  %s: %s should not be there (%q)", who, p, text))
		}
	}
	slices.Sort(out)
	return strings.Join(out, "")
}

// onDisk is the tree of d's folder. What goes away while it is read is not in it.
func (d *device) onDisk() map[string]string {
	tree := map[string]string{}
	_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == d.root {
			return nil
		}
		rel := filepath.ToSlash(p[len(d.root)+1:])
		info, err := e.Info()
		switch {
		case err != nil:
		case e.IsDir():
			note(tree, rel, "(folder)")
		case e.Type()&fs.ModeSymlink != 0:
			if target, err := os.Readlink(p); err == nil {
				note(tree, rel, "(link) "+target)
			}
		default:
			if data, err := os.ReadFile(p); err == nil {
				note(tree, rel, program(info.Mode()&0o100 != 0)+string(data))
			}
		}
		return nil
	})
	return tree
}

// inRouter is the tree of what the router holds.
func (c *cluster) inRouter() map[string]string {
	c.t.Helper()
	page, err := c.base.Index(context.Background(), testNS, contract.IndexOptions{})
	if err != nil || page.NextCursor != nil {
		c.t.Fatalf("one index page must hold the whole space: %v", err)
	}
	tree := map[string]string{}
	for _, e := range page.Entries {
		switch e.Kind {
		case contract.EntryDir:
			note(tree, e.Path, "(folder)")
		case contract.EntrySymlink:
			note(tree, e.Path, "(link) "+e.Target)
		default:
			text := program(e.Exec)
			for _, ch := range e.Chunks {
				data, _ := c.base.Blob(ch.SHA256)
				text += string(data)
			}
			note(tree, e.Path, text)
		}
	}
	return tree
}

func program(exec bool) string {
	if exec {
		return "(program) "
	}
	return ""
}

// copyStamp is the time in a conflict copy's name (state.md §8), which no test can know.
var copyStamp = regexp.MustCompile(` \d{4}-\d{2}-\d{2} \d{6}( \d+)?\)`)

// note adds a path to a tree. A conflict copy's name loses its time; a second copy of the same file by
// the same device keeps a name of its own, so none of them hides another.
func note(tree map[string]string, p, text string) {
	p = copyStamp.ReplaceAllString(p, ")")
	for _, taken := tree[p]; taken; _, taken = tree[p] {
		p += " again"
	}
	tree[p] = text
}
