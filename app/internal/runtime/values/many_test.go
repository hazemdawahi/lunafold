package values

import (
	"fmt"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// 3,000 repositories in one folder.
func TestManyRepositories(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.projects = nil
	for i := range 3000 {
		root := fmt.Sprintf("p%04d", i)
		for _, f := range []string{"/.git/HEAD", "/a/x", "/b/x", "/c/x"} {
			d.write(t, root+f, "x")
		}
		if i%10 == 0 {
			d.settled(t, root+"/.env", "A=s3cret-1\n")
		}
		if i%2 == 0 { // the hub lists half of them
			d.projects = append(d.projects, listed(root))
		}
	}
	took := func(what string, f func()) {
		at := time.Now()
		f()
		t.Logf("%s: %v", what, time.Since(at).Round(time.Millisecond))
	}
	took("the first look", func() { d.welcome(t) })
	took("a second look", func() { d.welcome(t) })
	took("one list of every folder", func() {
		for dir := range d.w.folders {
			folderNow(dir)
		}
	})
	took("a tick at rest", func() { d.ticks(t, 1) })
	took("a search of all projects", func() { d.w.searched = time.Time{}; if d.w.differs(t.Context()) { t.Error("it differs") } })
	took("the line of the status", func() { d.w.Waits() })
	n := 0
	took("a tick after a new file beside them", func() {
		d.write(t, "note.txt", "x")
		n = len(d.hub.calls)
		d.ticks(t, 1)
	})
	d.hub.calls = d.hub.calls[n:]
	d.ticks(t, 20)
	d.asked(t, "at rest")
}

