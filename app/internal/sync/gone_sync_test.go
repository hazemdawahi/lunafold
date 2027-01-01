package sync

import (
	"context"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// deletedSince reports whether the hub got a delete of p after the change number n.
func (c *cluster) deletedSince(n int, p string) bool {
	c.t.Helper()
	return slices.ContainsFunc(c.items()[n:], func(it contract.ChangeItem) bool { return it.Op == contract.OpDelete && it.Path == p })
}

func (d *device) rename(from, to string) {
	d.t.Helper()
	if err := renameDir(d.abs(from), d.abs(to)); err != nil {
		d.t.Fatal(err)
	}
}

// A program takes the old file away and gives the new one its name a moment later. Whatever kind of round looks in between, no other computer hears
// that the file is gone (D-1570).
func TestAFileThatIsGoneForAMoment(t *testing.T) {
	const doc, aside = "Office/Budget.xlsx", "Office/0A1B2C3D.tmp"
	for _, round := range []struct {
		name string
		opts []deviceOption
		look func(a *device)
	}{
		{"a flush", nil, func(a *device) { a.flush() }},
		{"the look at the whole folder", nil, func(a *device) { a.rescan() }},
		{"a round after a change", []deviceOption{withWatcher(20 * time.Millisecond)}, nil},
	} {
		for _, way := range []struct {
			name, text string
			back       func(a *device, text string)
		}{
			{"a new version", "new", func(a *device, text string) { a.write(doc, text); a.remove(aside) }},
			{"the old one", "old", func(a *device, _ string) { a.rename(aside, doc) }},
		} {
			t.Run(round.name+", and "+way.name+" comes back", func(t *testing.T) {
				t.Parallel()
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, append(round.opts, withGoneLook(3*time.Second))...)
				b := c.device("Beta", contract.DeviceLaptop)
				a.write(doc, "old")
				a.write("Office/other.txt", "stays")
				a.flush()
				b.apply()
				c.sendHeads(a, b)
				was := len(c.items())

				a.rename(doc, aside)
				looked := make(chan struct{})
				go func() {
					defer close(looked)
					if round.look != nil {
						round.look(a)
					}
				}()
				time.Sleep(700 * time.Millisecond) // the round has looked, and waits
				if c.deletedSince(was, doc) {
					t.Error("the hub heard that it is gone")
				}
				way.back(a, way.text)
				<-looked
				if round.look == nil {
					eventually(t, time.Minute, "the document in the hub", func() bool { return len(a.s.PendingPaths(testNS)) == 0 && c.remoteContent(doc) == way.text })
				} else if got := c.remoteContent(doc); got != way.text { // in that very round
					t.Errorf("the hub has %q", got)
				}
				if c.deletedSince(was, doc) {
					t.Error("the hub heard that it is gone")
				}
				b.apply()
				want := map[string]string{"Office": "(folder)", doc: way.text, "Office/other.txt": "stays"}
				if got := c.inHub(); !maps.Equal(got, want) {
					t.Errorf("the hub has %q", got)
				}
				if got := b.onDisk(); !maps.Equal(got, want) {
					t.Errorf("Beta has %q", got)
				}
			})
		}
	}
}

// A program that saves again and again has taken the file away once more when the time is over. It was there in between, so it is not gone.
func TestAFileThatIsGoneAgainWhenTheTimeIsOver(t *testing.T) {
	const doc, aside = "Office/Budget.xlsx", "Office/0A1B2C3D.tmp"
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(3*time.Second))
	a.write(doc, "text")
	a.flush()
	was := len(c.items())

	a.rename(doc, aside)
	looked := make(chan struct{})
	go func() {
		defer close(looked)
		a.flush()
	}()
	time.Sleep(700 * time.Millisecond) // the flush has looked, and waits
	a.rename(aside, doc)
	time.Sleep(1300 * time.Millisecond)
	a.rename(doc, aside)
	time.Sleep(1600 * time.Millisecond) // over the end of the first wait, and less than a wait of its own
	a.rename(aside, doc)
	<-looked
	if c.deletedSince(was, doc) {
		t.Error("the hub heard that it is gone")
	}
}

// What stays away is deleted in the same round: one wait is for all of them, and none is needed when nothing went lately.
func TestADeleteGoesAfterTheSecondLook(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(400*time.Millisecond))
	const many = 48 // massDeleteMinFiles is 50, and more would wait for the person (state.md §18.7)
	for i := range many {
		a.write("notes/"+strconv.Itoa(i%4)+"/"+strconv.Itoa(i)+".txt", "text")
	}
	for i := range 4 {
		a.write("notes/"+strconv.Itoa(i)+"/stays.txt", "text")
	}
	a.flush()
	for i := range many {
		a.remove("notes/" + strconv.Itoa(i%4) + "/" + strconv.Itoa(i) + ".txt")
	}
	began := time.Now()
	a.flush()
	if took := time.Since(began); took < 400*time.Millisecond || took > 12*time.Second { // one for each are 19 seconds
		t.Errorf("the flush took %v", took)
	}
	if got := c.inHub(); len(got) != 9 { // notes, and four folders with one file each
		t.Errorf("the hub has %q", got)
	}
}

func TestNoWaitForWhatWentLongAgo(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(time.Hour))
	a.write("notes/a.txt", "text")
	a.write("notes/stays.txt", "text")
	a.write("r/.git/HEAD", "ref: refs/heads/main\n")
	a.write("r/.git/description", "of git\n")
	a.write("folder/b.txt", "text")
	a.flush()
	a.remove("notes/a.txt")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(a.abs("notes"), old, old); err != nil {
		t.Fatal(err)
	}
	a.remove("r/.git/description") // git's files have rules of their own
	a.remove("folder")
	if err := os.Chtimes(a.root, old, old); err != nil {
		t.Fatal(err)
	}
	a.flush() // an hour's wait would fail here
	for _, p := range []string{"notes/a.txt", "folder/b.txt", "folder", "r/.git/description"} {
		c.noEntry(p)
	}
}

// A person can empty a file: it goes as it is once its time is over. One wait is for all of them, and for what went in the same moment.
func TestAnEmptiedFileGoesAfterTheSecondLook(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(400*time.Millisecond))
	b := c.device("Beta", contract.DeviceLaptop)
	want := map[string]string{"notes": "(folder)"}
	for i := range 40 {
		p := "notes/" + strconv.Itoa(i) + ".txt"
		a.write(p, "text")
		want[p] = ""
	}
	a.write("notes/goes.txt", "text")
	a.flush()
	b.apply()
	for p := range want {
		if p != "notes" {
			a.write(p, "")
		}
	}
	a.remove("notes/goes.txt")
	began := time.Now()
	a.flush()
	if took := time.Since(began); took < 400*time.Millisecond || took > 12*time.Second { // one for each are 16 seconds
		t.Errorf("the flush took %v", took)
	}
	if got := c.inHub(); !maps.Equal(got, want) {
		t.Errorf("the hub has %q", got)
	}
	b.apply()
	if got := b.onDisk(); !maps.Equal(got, want) {
		t.Errorf("Beta has %q", got)
	}
}

// None waits that is new, that was empty before, or that was emptied long ago.
func TestNoWaitForWhatHadNoText(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(time.Hour))
	a.write("notes/old.txt", "text")
	a.write("notes/empty.txt", "")
	a.flush()
	a.write("notes/new.txt", "")
	if err := os.Chmod(a.abs("notes/empty.txt"), 0o755); err != nil { // still empty, and it goes up again
		t.Fatal(err)
	}
	a.write("notes/old.txt", "")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(a.abs("notes/old.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	a.flush() // an hour's wait would fail here
	want := map[string]string{"notes": "(folder)", "notes/old.txt": "", "notes/empty.txt": "", "notes/new.txt": ""}
	if got := c.inHub(); !maps.Equal(got, want) {
		t.Errorf("the hub has %q", got)
	}
}

// Only the capitals of a name change. On a Mac and a PC the old name still opens the file: that is no file that came back, and both names go in one commit.
func TestARenameInOtherCapitalsWaitsForNothing(t *testing.T) {
	c := newCluster(t)
	look := time.Hour
	if !diskFolds(t) { // the old name is gone there, and has its time
		look = 50 * time.Millisecond
	}
	a := c.device("Alpha", contract.DeviceLaptop, withGoneLook(look))
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("notes/todo.txt", "text")
	a.flush()
	b.apply()
	a.rename("notes/todo.txt", "notes/ToDo.txt")
	a.flush()
	want := map[string]string{"notes": "(folder)", "notes/ToDo.txt": "text"}
	if got := c.inHub(); !maps.Equal(got, want) {
		t.Errorf("the hub has %q", got)
	}
	b.apply()
	if got := b.onDisk(); !maps.Equal(got, want) {
		t.Errorf("Beta has %q", got)
	}
}

// A program that keeps its document as a folder, as TextEdit does for one with pictures, takes the whole folder away and gives the new one
// its name.
func TestAFolderThatIsGoneForAMoment(t *testing.T) {
	const doc, aside = "Office/Letter.rtfd", "Office/0A1B2C3D.tmp"
	for _, how := range []string{"a flush", "the look at the whole folder", "a round after a change"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t)
			opts := []deviceOption{withGoneLook(3 * time.Second)}
			if how == "a round after a change" {
				opts = append(opts, withWatcher(20*time.Millisecond))
			}
			a, b := c.device("Alpha", contract.DeviceLaptop, opts...), c.device("Beta", contract.DeviceLaptop)
			a.write(doc+"/TXT.rtf", "old")
			a.write(doc+"/picture.png", "picture")
			a.write("Office/other.txt", "stays")
			a.flush()
			b.apply()
			c.sendHeads(a, b)
			was := len(c.items())

			a.rename(doc, aside)
			looked := make(chan struct{})
			go func() {
				defer close(looked)
				switch how {
				case "a flush":
					a.flush()
				case "the look at the whole folder":
					a.rescan()
				}
			}()
			time.Sleep(700 * time.Millisecond) // the round has looked, and waits
			a.rename(aside, doc)
			a.write(doc+"/TXT.rtf", "new")
			<-looked
			eventually(t, time.Minute, "the document in the hub", func() bool {
				return len(a.s.PendingPaths(testNS)) == 0 && c.remoteContent(doc+"/TXT.rtf") == "new"
			})
			for _, p := range []string{doc, doc + "/TXT.rtf", doc + "/picture.png"} {
				if c.deletedSince(was, p) {
					t.Errorf("the hub heard that %s is gone", p)
				}
			}
			a.flush()
			b.apply()
			b.mustRead(doc+"/TXT.rtf", "new")
			b.mustRead(doc+"/picture.png", "picture")
		})
	}
}

// A file is gone for longer than that, and back while a big file of the same round goes up: it is looked at once more right before the delete.
func TestAFileThatIsBackWhileABigOneGoesUp(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.write("docs/report.docx", "old")
	a.flush()
	b.apply()
	was := len(c.items())
	a.remove("docs/report.docx")
	a.write("docs/video.bin", strings.Repeat("0123456789abcdef", 1<<16))
	a.st.mu.Lock()
	a.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		a.write("docs/report.docx", "back")
		return nil
	}
	a.st.mu.Unlock()
	a.flush()
	if c.deletedSince(was, "docs/report.docx") {
		t.Error("the hub heard that it is gone")
	}
	a.flush()
	b.apply()
	b.mustRead("docs/report.docx", "back")
	b.mustRead("docs/video.bin", strings.Repeat("0123456789abcdef", 1<<16))
}
