package sync

import (
	"os"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A program that keeps its document as a folder (TextEdit's .rtfd, a Keynote package) takes the old folder away and gives the new one its name.
func TestLosePackageSavedAnew(t *testing.T) {
	const doc = "docs/brief.rtfd"
	for name, look := range map[string]func(a *device){"a flush": func(a *device) { a.flush() }, "the whole folder": func(a *device) { a.rescan() }, "a watcher": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t)
			opts := []deviceOption{withGoneLook(3 * time.Second)}
			if look == nil {
				opts = append(opts, withWatcher(20*time.Millisecond))
			}
			a, b := c.device("Alpha", contract.DeviceLaptop, opts...), c.device("Beta", contract.DeviceLaptop)
			a.write(doc+"/TXT.rtf", "old")
			a.write(doc+"/picture.png", "picture")
			a.write("docs/other.txt", "stays")
			a.flush()
			b.apply()
			c.sendHeads(a, b)
			was := len(c.items())
			a.rename(doc, "docs/0A1B.tmp")
			looked := make(chan struct{})
			go func() {
				defer close(looked)
				if look != nil {
					look(a)
				}
			}()
			time.Sleep(700 * time.Millisecond)
			if c.deletedSince(was, doc+"/TXT.rtf") {
				t.Errorf("%s: GAP: the hub heard that it is gone while it was away for a moment", t.Name())
			}
			a.rename("docs/0A1B.tmp", doc)
			a.write(doc+"/TXT.rtf", "new")
			<-looked
			eventually(t, time.Minute, "all in the hub", func() bool {
				if look != nil {
					a.flush()
				}
				return len(a.s.PendingPaths(testNS)) == 0 && c.inHub()[doc+"/TXT.rtf"] == "new"
			})
			if c.deletedSince(was, doc+"/TXT.rtf") || c.deletedSince(was, doc) {
				t.Errorf("%s: GAP: a delete went", t.Name())
			}
			b.apply()
			b.mustRead(doc+"/TXT.rtf", "new")
			b.mustRead(doc+"/picture.png", "picture")
		})
	}
}

// A folder that lists its names and gives no file, or the other way round, or nothing: nothing is deleted, no round without a pause, and the delete goes
// once the folder answers.
func TestLoseAnErrorForEver(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("rights of a folder")
	}
	for _, mode := range []os.FileMode{0o444, 0o300, 0} {
		t.Run(mode.String(), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Mac", contract.DeviceLaptop, withWatcher(20*time.Millisecond), withGoneLook(250*time.Millisecond))
			a.write("docs/a.txt", "text")
			a.write("docs/b.txt", "text b")
			eventually(t, time.Minute, "both in the hub", func() bool { return len(c.remotePaths("docs/")) == 2 })
			was := len(c.items())
			var opens atomic.Int64
			TraceOpens(func(root, _ string) {
				if root == a.root {
					opens.Add(1)
				}
			})
			defer TraceOpens(nil)
			a.remove("docs/a.txt")
			_ = os.Chmod(a.abs("docs"), mode)
			defer func() { _ = os.Chmod(a.abs("docs"), 0o755) }()
			time.Sleep(2 * time.Second)
			early := opens.Load()
			time.Sleep(6 * time.Second)
			t.Logf("%s: %d opens in the first 2 s, %d in the next 6 s; the delete went: %v; waits %q", t.Name(), early, opens.Load()-early, c.deletedSince(was, "docs/a.txt"),
				a.s.PendingPaths(testNS))
			if opens.Load()-early > 200 {
				t.Errorf("%s: ROUNDS: %d opens in 6 s", t.Name(), opens.Load()-early)
			}
			if c.deletedSince(was, "docs/b.txt") || c.deletedSince(was, "docs") {
				t.Errorf("%s: GAP: the hub heard of a delete that nobody made", t.Name())
			}
			_ = os.Chmod(a.abs("docs"), 0o755)
			at := time.Now()
			eventually(t, time.Minute, "the delete", func() bool { return c.deletedSince(was, "docs/a.txt") })
			t.Logf("%s: the delete went %v after the folder answered", t.Name(), time.Since(at))
			if got := c.remotePaths("docs/"); !slices.Equal(got, []string{"docs/b.txt"}) {
				t.Errorf("%s: the hub has %q", t.Name(), got)
			}
		})
	}
}

// A file that goes and comes all the time while a flush looks: the flush ends, and it says "all is there" of nothing that is not.
func TestLoseAFlushOfAFileThatComesAndGoes(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop, withGoneLook(250*time.Millisecond))
	a.write("docs/a.txt", "text 0")
	a.write("docs/b.txt", "text b")
	a.flush()
	was := len(c.items())
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Remove(a.abs("docs/a.txt"))
			time.Sleep(40 * time.Millisecond)
			_ = os.WriteFile(a.abs("docs/a.txt"), []byte("text 1"), 0o644)
			time.Sleep(4 * time.Millisecond)
		}
	}()
	silent := 0
	for range 12 {
		at := time.Now()
		_, err := a.s.Flush(testCtx(t), testNS)
		waits := a.s.PendingPaths(testNS)
		if time.Since(at) > 10*time.Second {
			t.Errorf("%s: a flush took %v", t.Name(), time.Since(at))
		}
		if err == nil && len(waits) == 0 && c.inHub()["docs/a.txt"] != "text 1" {
			silent++
		}
	}
	t.Logf("%s: %d of 12 flushes said that all is there while the hub had no new version; deletes went: %v", t.Name(), silent, c.deletedSince(was, "docs/a.txt"))
	if silent > 0 {
		t.Errorf("%s: SILENT: %d of 12", t.Name(), silent)
	}
	if c.deletedSince(was, "docs/a.txt") {
		t.Errorf("%s: GAP: a delete went", t.Name())
	}
	close(stop)
	<-done
}
