package sync

import (
	"fmt"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// comesBack makes d a computer that was removed and joined again: the same folder and state with a new device id. The hub says so
// with welcome.
func (d *device) comesBack() (welcome func()) {
	w, _ := d.router.Welcome()
	d.id, d.name = d.id+"2", d.name+" 2"
	d.c.mu.Lock()
	d.c.kinds[d.id] = d.kind
	d.c.mu.Unlock()
	d.st = &testStorage{Storage: d.c.base.As(d.id, d.name), c: d.c, id: d.id}
	d.router = fakes.NewRouter()
	return func() {
		w.DeviceID, w.DeviceName, w.ServerTime = d.id, d.name, time.Now().UnixMilli()
		d.router.SetWelcome(w)
	}
}

// joinsAgain starts d as a computer that came back. Its first round runs before the hub's welcome, as after a real join.
func (d *device) joinsAgain() {
	d.t.Helper()
	welcome := d.comesBack()
	d.start()
	welcome()
}

// sameAsHub fails when d's folder and the hub's list of files differ.
func (d *device) sameAsHub(dir string) {
	d.t.Helper()
	var here, there []string
	for _, n := range d.names(dir) {
		here = append(here, dir+"/"+n)
	}
	for _, p := range d.c.remotePaths(dir + "/") {
		there = append(there, p)
	}
	if !slices.Equal(here, there) {
		d.t.Fatalf("%s has %v, the hub %v", d.name, here, there)
	}
}

// D-723: what went from the folder while the computer was in no workspace is no delete of the new device.
func TestSyncAComputerThatJoinsAgainDeletesNothing(t *testing.T) {
	files := map[string]string{"a.txt": "a", "d/b.txt": "b", "d/c.txt": "c", "e/f.txt": "f", "g.txt": "g"}
	for name, change := range map[string]func(b *device){
		"some went": func(b *device) { b.remove("a.txt"); b.remove("d") },
		"the folder is empty": func(b *device) {
			for p := range files {
				b.remove(p)
			}
			b.remove("d")
			b.remove("e")
		},
		"empty but for the Finder's file": func(b *device) {
			for p := range files {
				b.remove(p)
			}
			b.remove("d")
			b.remove("e")
			b.write(".DS_Store", "x")
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, a, b := syncedPair(t, files)
			b.stop()
			change(b)
			b.joinsAgain()
			b.flush()
			b.apply()
			for p, s := range files {
				b.mustRead(p, s)
				c.mustEntry(p)
			}
			if n := countDeletes(b.st.requests()); n != 0 {
				t.Fatalf("%d deletes sent", n)
			}
			if rep := b.report(); rep.State != contract.SyncIdle || len(rep.Guards) != 0 {
				t.Fatalf("report %+v", rep)
			}
			// From here on it is a computer like any other.
			b.remove("a.txt")
			b.flush()
			c.noEntry("a.txt")
			a.apply()
			if a.exists("a.txt") {
				t.Fatal("a delete made after the join did not arrive")
			}
		})
	}
}

// The first look at a large folder takes longer than the way to the hub, so the welcome comes in the middle of it. What that look missed
// went while the computer was in no workspace, all the same.
func TestSyncAWelcomeDuringTheFirstLookDeletesNothing(t *testing.T) {
	files := map[string]string{"a.txt": "a", "d/b.txt": "b", "d/c.txt": "c", "e/f.txt": "f"}
	c, _, b := syncedPair(t, files)
	b.stop()
	b.remove("a.txt")
	b.remove("d")
	b.write("e/f.txt", "changed while it was out")
	b.write("new.txt", "new")
	b.welcomedInALook()
	files["e/f.txt"], files["new.txt"] = "changed while it was out", "new"
	for p, s := range files {
		c.mustEntry(p)
		b.mustRead(p, s)
	}
}

// The same for a settings file with what an agent may do, of which a server's version waits for review: that it is gone here
// takes nothing back on the server.
func TestSyncAWelcomeDuringTheFirstLookTakesNoRuleBack(t *testing.T) {
	c, l, _ := shop(t, npm)
	there := c.remoteContent(shopRules)
	l.stop()
	l.remove(shopRules)
	l.welcomedInALook()
	if got := c.remoteContent(shopRules); got != there {
		t.Fatalf("the hub has %q, and had %q", got, there)
	}
}

// welcomedInALook starts d as a computer that came back, with the hub's welcome in the middle of its first look at the folder. Nothing
// may be deleted by that.
func (d *device) welcomedInALook() {
	d.t.Helper()
	welcome, looks, looked := d.comesBack(), 0, make(chan struct{})
	d.onLook = func() { // the engine asks as it starts, and then ahead of each look at the whole folder
		if looks++; looks == 2 {
			welcome()
			close(looked)
		}
	}
	d.begin()
	select {
	case <-looked:
	case <-time.After(time.Minute):
		d.t.Fatal("no look at the folder")
	}
	d.flush()
	d.apply()
	if n := countDeletes(d.st.requests()); n != 0 {
		d.t.Fatalf("%d deletes sent", n)
	}
}

// D-723: what changed in the folder meanwhile is an edit of the version it was made from, and what is new is new.
func TestSyncAComputerThatJoinsAgainKeepsItsEdits(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"edited.txt": "one", "both.txt": "one", "old/x.txt": "x", "file": "f", "dir/in.txt": "in"})
	b.stop()
	b.write("edited.txt", "two, here")
	b.write("both.txt", "two, here")
	b.write("new.txt", "new")
	if err := os.Rename(b.abs("old"), b.abs("renamed")); err != nil {
		t.Fatal(err)
	}
	b.remove("dir")
	b.write("dir", "a file now")
	b.remove("file")
	b.write("file/in.txt", "a folder now")
	a.write("both.txt", "two, there")
	a.write("later.txt", "later")
	a.flush()

	b.joinsAgain()
	b.flush()
	b.flush()
	for p, s := range map[string]string{"edited.txt": "two, here", "both.txt": "two, there", "new.txt": "new", "later.txt": "later",
		"old/x.txt": "x", "renamed/x.txt": "x", "file": "f", "dir/in.txt": "in"} {
		if got := c.remoteContent(p); got != s {
			t.Errorf("the hub has %q in %s, want %q", got, p, s)
		}
		b.mustRead(p, s)
	}
	for p, n := range map[string]int{"both.txt": 1, "edited.txt": 0, "dir": 1, "file": 1} {
		if got := b.conflictCopies("", p); len(got) != n {
			t.Errorf("copies of %s: %v, want %d", p, got, n)
		}
	}
	if rep := b.report(); rep.State != contract.SyncIdle || rep.PendingUploads != 0 || len(rep.Warnings) != 0 || countDeletes(b.st.requests()) != 0 {
		t.Errorf("report %+v, %d deletes sent", rep, countDeletes(b.st.requests()))
	}
}

// A commit that was made meanwhile and stands only in packed-refs is no branch that went.
func TestSyncAComputerThatJoinsAgainKeepsItsCommits(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	b := r.devs[1]
	b.stop()
	id := b.commit("out")
	b.git("pack-refs", "--all")
	b.joinsAgain()
	r.settle()
	r.want(map[string]string{"main": id})
	r.told()
}

// The deletes that the hub held for the device before ask nobody any more: what they name comes back.
func TestSyncAHeldDeleteEndsWithItsDevice(t *testing.T) {
	c, _, b := syncedPair(t, bulkFiles("bulk", 60))
	b.remove("bulk")
	b.flush()
	if rep := b.report(); rep.State != contract.SyncGuardPending {
		t.Fatalf("report %+v", rep)
	}
	b.stop()
	b.joinsAgain()
	b.flush()
	b.sameAsHub("bulk")
	if rep := b.report(); rep.State != contract.SyncIdle || len(rep.Guards) != 0 {
		t.Fatalf("report %+v", rep)
	}
	c.mustEntry("bulk/f59.txt")
}

// A version from before D-723 kept no device id: the files a device wrote itself say that the records are its own, and what was
// deleted while the program was updated stays deleted.
func TestSyncAnUpdateIsNoNewDevice(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"a.txt": "a", "b.txt": "b"})
	a.stop()
	st, err := openStore(a.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	_, _, meta, err := st.load(testNS)
	if err != nil || meta.Device != a.id {
		t.Fatalf("stored device %q, err %v", meta.Device, err)
	}
	meta.Device = ""
	if err := st.save(testNS, nil, nil, &meta); err != nil {
		t.Fatal(err)
	}
	if err := st.close(); err != nil {
		t.Fatal(err)
	}
	a.remove("a.txt")
	a.start()
	a.flush()
	c.noEntry("a.txt")
	a.apply()
	if a.exists("a.txt") {
		t.Fatal("the update brought a deleted file back")
	}
}

// What another computer deletes while a first copy is cut is not there once the copy is through: neither a file that had come
// already nor one that waited for the network.
func TestSyncDeletesWhileTheFirstCopyWasCut(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	for i := range 40 {
		a.write(fmt.Sprintf("d/f%02d.txt", i), fmt.Sprintf("content %d", i))
	}
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop)
	b.stop()
	b.remove("d")
	b.stateDir = t.TempDir()
	var left atomic.Int64
	left.Store(20)
	b.st.mu.Lock()
	b.st.onGetBlob = func(string) error {
		if left.Add(-1) < 0 {
			return routerDown()
		}
		return nil
	}
	b.st.mu.Unlock()
	b.start() // the copy is cut after 20 files
	came := b.names("d")
	if len(came) == 0 || len(came) >= 40 {
		t.Fatalf("%d files came before the cut", len(came))
	}
	b.stop()
	b.start() // and once more, as after the lid was closed: what did not come waits in this run too
	for i := range 40 {
		if i%4 != 0 {
			a.remove(fmt.Sprintf("d/f%02d.txt", i))
		}
	}
	a.flush()
	if n := len(c.remotePaths("d/")); n != 10 {
		t.Fatalf("the hub has %d files, want 10", n)
	}
	left.Store(1000)
	b.rescan()
	b.flush()
	b.sameAsHub("d")
	if n := countDeletes(b.st.requests()); n != 0 {
		t.Fatalf("%d deletes sent", n)
	}
}

// A first copy is one long round. Until it is through it says how many files are still to come, and the rounds from before the
// hub's welcome are no error.
func TestSyncAFirstCopyIsNoError(t *testing.T) {
	c := newCluster(t)
	var puts []contract.Change
	for i := range 12 {
		puts = append(puts, c.fileChange(fmt.Sprintf("d/f%02d.txt", i), fmt.Sprintf("content %d", i), contract.BaseAbsent()))
	}
	c.commitAs("dev_other", "Other", puts...)
	b := c.device("Beta", contract.DeviceLaptop)
	b.stop()
	b.remove("d")
	b.stateDir = t.TempDir()
	w, _ := b.router.Welcome()
	b.router = fakes.NewRouter()
	b.start()
	// Nobody knows yet what the folder has to get, so it is not level.
	if st := b.s.Status()[0]; st.LastError != nil || b.report().State != contract.SyncSyncing {
		t.Fatalf("before the welcome: %+v, %s", st, b.report().State)
	}
	gate := make(chan struct{})
	b.st.mu.Lock()
	b.st.onGetBlob = func(string) error {
		<-gate
		return nil
	}
	b.st.mu.Unlock()
	b.router.SetWelcome(w)
	b.router.SetState(contract.ConnReady)
	pending := func() int64 {
		if st := b.s.Status()[0]; st.LastError == nil {
			return st.PendingDownloads
		}
		return -1
	}
	eventually(t, 10*time.Second, "the copy to begin", func() bool { return pending() == 12 && b.report().State == contract.SyncSyncing })
	gate <- struct{}{}
	eventually(t, 10*time.Second, "one file to arrive", func() bool { return pending() == 11 })
	close(gate)
	eventually(t, 10*time.Second, "the copy to end", func() bool { return pending() == 0 && b.report().State == contract.SyncIdle })
	b.sameAsHub("d")
}
