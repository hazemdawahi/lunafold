package data

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// lookOnPC is a look on a Windows PC while the commands of the owner's other computers do this in the project (How.Job). By the
// clock of the test it is an hour later than every change of the disk.
func (d *device) lookOnPC(j Job) Look {
	d.t.Helper()
	d.clock.Advance(max(time.Since(d.clock.Now()), 0) + time.Hour)
	return d.lookAs(func(string) Job { return j })
}

// lookAs is such a look at once, where job says it for each path. It goes only to these paths, or everywhere.
func (d *device) lookAs(job func(path string) Job, paths ...string) Look {
	d.t.Helper()
	t, err := lfsync.OpenDataTree(lfsync.DataTreeOptions{Root: d.root})
	if err != nil {
		d.t.Fatal(err)
	}
	defer t.Close()
	d.keep.reads = nil
	l, err := d.layer.LookAs(context.Background(), testSpace, t, d.keep, How{Paths: paths, Job: func(path string) Job {
		j := job(path)
		j.Results = isUnder(path, "runs")
		return j
	}})
	if err != nil {
		d.t.Fatal(err)
	}
	return l
}

// ended is a command that ran from now on and ended, the number n of its project. The disk's time is not that of what was there
// before, nor is what the command writes older than the command: Linux takes the time of a file from its last tick.
func ended(n int64) Job {
	time.Sleep(20 * time.Millisecond)
	defer time.Sleep(20 * time.Millisecond)
	return Job{State: JobEnded, Since: time.Now().UnixNano(), Ended: n}
}

// The version that a look finds before a command is as old as its files are, else it would count as a result of that command. The
// disk's own time says it: the time that a file came with can be any.
func TestALookBeforeACommandSaysHowOldAVersionIs(t *testing.T) {
	d := newLaptop(t)
	from := time.Now().Truncate(time.Millisecond)
	for i, p := range names("data/", ".txt", 11) {
		d.writeAt(p, p, from.Add(-48*time.Hour-time.Duration(i)*time.Hour))
	}
	written := time.Now()
	time.Sleep(20 * time.Millisecond) // the look is later
	l := d.lookOnPC(Job{State: JobWaits})
	d.said("before a command", l, "put data 0 11")
	if got := time.UnixMilli(*l.Changes[0].ChangedAt); got.Before(from) || got.After(written) {
		t.Errorf("it is of %v, and its files were written from %v to %v", got, from, written)
	}
}

// Without a command, and while one runs, no file is asked for, so its record stays as it is, whatever became of it.
func TestALookLeavesTheRecordsOfWhatItMayNotOpen(t *testing.T) {
	d := newLaptop(t)
	d.big("runs/last.pt", 2*mib)
	d.big("data/train.bin", 2*mib)
	d.sync()
	d.remove("runs")
	d.write("data/train.bin", "another one")
	for _, state := range []JobState{NoJob, JobRuns} {
		l := d.lookOnPC(Job{State: state})
		d.said("nobody may look", l)
		d.read("nobody may look")
		d.record("nobody may look", "runs/last.pt", 1, d.id)
		d.record("nobody may look", "data/train.bin", 1, d.id)
	}
	d.said("before a command", d.lookOnPC(Job{State: JobWaits}), "put data/train.bin 1 1", "drop runs/last.pt 1")
}

// Only the first look after the end of a command says what is gone, whatever comes later and over a restart too. What goes after that
// the person removed: it stays as it is, and the look of the next start says that it is not here.
func TestOnlyTheFirstLookAfterACommandSaysWhatItDeleted(t *testing.T) {
	d := newLaptop(t)
	for _, p := range []string{"runs/a.pt", "runs/b.pt", "runs/c.pt", "runs/d.pt"} {
		d.big(p, 2*mib)
	}
	d.sync()
	one := ended(1)
	d.remove("runs/a.pt")
	l := d.lookOnPC(one)
	d.said("what the command deleted", l, "delete runs/a.pt 1")
	d.say(l)
	d.remove("runs/b.pt")
	d.said("what the person removed", d.lookOnPC(one))
	d.restart()
	d.said("after a restart", d.lookOnPC(one))
	d.said("without a command", d.lookOnPC(Job{}))
	d.record("nobody deleted it", "runs/b.pt", 1, d.id)

	one.Waits = true
	l = d.lookOnPC(one)
	d.said("another start waits", l, "drop runs/b.pt 1")
	d.say(l)
	d.remove("runs/c.pt")
	l = d.lookOnPC(ended(2))
	d.said("what the next command deleted", l, "delete runs/c.pt 1")
	d.say(l)
	d.said("all is said", d.lookOnPC(ended(2)))
}

// A file that a command deleted from an input folder waits with the folder for one that it wrote last: the look that says it counts,
// not the one that found it.
func TestADeleteThatWaitsForItsInputFolder(t *testing.T) {
	d := newLaptop(t)
	files := names("data/", ".txt", 12)
	for _, p := range files {
		d.write(p, p)
	}
	d.sync()
	d.lookOnPC(Job{})
	one := ended(1)
	d.remove(files[0])
	d.writeAt(files[1], "another one", d.clock.Now())
	l := d.lookAs(func(string) Job { return one })
	if d.said("one was written a moment ago", l); l.Waiting == 0 || len(l.Fresh) != 1 || l.Fresh[0].Path != files[1] {
		t.Fatalf("nobody waits for it: %+v", l)
	}
	l = d.lookOnPC(one)
	d.said("all of it has settled", l, "put data 1 11")
	d.say(l)
	d.remove(files[2])
	d.said("and what the person removed then", d.lookOnPC(one))
}

// A look in which a command ran in the project may not have seen all of it: it says so, and the next one says what is gone.
func TestALookInWhichACommandRan(t *testing.T) {
	d := newLaptop(t)
	d.big("app/runs/a.pt", 2*mib)
	d.big("old/runs/a.pt", 2*mib)
	d.sync()
	one := ended(1)
	d.remove("app/runs/a.pt")
	d.remove("old/runs/a.pt")
	d.clock.Advance(max(time.Since(d.clock.Now()), 0) + time.Hour)
	ran := false
	job := func(path string) Job {
		j := one
		if j.Root = "old"; isUnder(path, "app") {
			if j.Root = "app"; path == "app/runs/a.pt" && !ran {
				ran, j.State = true, JobRuns
			}
		}
		return j
	}
	l := d.lookAs(job)
	if d.said("a command ran in one of two projects", l, "delete old/runs/a.pt 1"); !slices.Equal(l.Ran, []string{"app"}) {
		t.Errorf("a command ran in %q", l.Ran)
	}
	d.say(l)
	if l = d.lookAs(job); len(l.Ran) > 0 {
		t.Errorf("a command ran in %q", l.Ran)
	}
	d.said("and then no more", l, "delete app/runs/a.pt 1")
}

// A folder that a command moved is a move, though every file in it is older than the command: nothing is deleted, and nothing read.
// A file that no record knows stays unknown wherever it goes.
func TestAFolderThatACommandMoved(t *testing.T) {
	d := newLaptop(t)
	d.big("runs/exp1/last.pt", 2*mib)
	d.write("runs/exp1/notes.txt", "a note")
	d.sync()
	d.big("runs/exp1/by-hand.pt", 2*mib) // no look saw this one
	one := ended(1)
	d.rename("runs/exp1", "runs/exp1_old")
	l := d.lookOnPC(one)
	d.said("a folder with another name", l, "move runs/exp1_old/last.pt 1 1 from runs/exp1/last.pt", "move runs/exp1_old/notes.txt 1 1 from runs/exp1/notes.txt")
	d.read("a folder with another name")
	d.say(l)

	two := ended(2)
	d.rename("runs/exp1_old", "runs/exp1")
	d.writeAt("runs/exp1_old/last.pt", "a new one", time.Now())
	l = d.lookOnPC(two)
	d.said("a new one in its place", l, "move runs/exp1/notes.txt 2 1 from runs/exp1_old/notes.txt", "put runs/exp1/last.pt 0 1", "put runs/exp1_old/last.pt 2 1")
	d.read("a new one in its place", "runs/exp1_old/last.pt")
	d.say(l)
	d.said("all is said", d.lookOnPC(two))

	d.rename("runs/exp1", "dataset/exp1") // the person did that: it is there, so it is not gone
	d.said("a folder that the person moved", d.lookOnPC(two), "move dataset/exp1/last.pt 3 1 from runs/exp1/last.pt",
		"move dataset/exp1/notes.txt 3 1 from runs/exp1/notes.txt")
}

// The small files of a folder are one pack, and it goes on under their new names.
func TestAFolderOfAPackThatACommandMoved(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("runs/exp1/", ".txt", 30) {
		d.write(p, p)
	}
	d.sync()
	one := ended(1)
	d.rename("runs/exp1", "runs/exp1_old")
	l := d.lookOnPC(one)
	d.said("a folder with another name", l, "put runs 1 30")
	d.say(l)
	if got, want := d.lines(d.record("it is the pack", "runs", 2, d.id)), names("exp1_old/", ".txt", 30); !slices.Equal(got, want) {
		t.Errorf("the pack has %q", got)
	}
	d.rename("runs", "dataset")
	two := ended(2)
	d.said("a look only to where it was", d.lookAs(func(string) Job { return two }, "runs"))
	d.said("all of the folder", d.lookOnPC(two), "move dataset 2 30 from runs")
}

// A file that cannot be read is told with its own time, and a data set with that of the first of its files that nobody heard of: the
// proof of a job waits for what was there at its end.
func TestAFileThatCannotBeReadKeepsItsTime(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("data/", ".txt", 12) {
		d.write(p, p)
	}
	for _, p := range names("runs/", ".txt", 12) {
		d.write(p, p)
	}
	d.sync()
	d.lookOnPC(Job{})
	one := ended(1)
	type span struct{ from, to int64 } // the disk says when a file was written, and the test only between which two moments
	want := map[string]span{}
	for _, f := range []struct{ path, text, told string }{
		{"runs/0001.txt", "another", "runs/0001.txt"}, {"runs/best.pt", "held", "runs/best.pt"},
		{"data/0001.txt", "another", "data"}, {"data/0002.txt", "held", ""},
	} {
		from := time.Now().UnixMilli()
		time.Sleep(20 * time.Millisecond)
		d.write(f.path, f.text)
		if f.told != "" {
			want[f.told] = span{from, time.Now().UnixMilli()}
		}
	}
	for _, p := range []string{"runs/0001.txt", "runs/best.pt", "data/0002.txt"} {
		d.keep.fail[p] = contract.NewError(contract.CodeLocked, "a program has it")
	}
	for range 2 { // the second look does not read what the first one did, and nobody has heard of it all the same
		l := d.lookOnPC(one)
		d.said("held", l)
		if len(l.Fresh) != len(want) {
			t.Errorf("told of %+v, want %v", l.Fresh, want)
		}
		for _, f := range l.Fresh {
			if w := want[f.Path]; f.ChangedAt < w.from || f.ChangedAt > w.to {
				t.Errorf("%s changed at %d, want between %d and %d", f.Path, f.ChangedAt, w.from, w.to)
			}
		}
	}
	clear(d.keep.fail)
	d.said("they can be read", d.lookOnPC(one), "put data 1 12", "put runs 1 13")
}

// The disk of a PC knows no executable bit: a file has the one of its record, also when it is written anew or gets another name.
func TestThePCKeepsTheBitOfTheRecord(t *testing.T) {
	d := newLaptop(t)
	d.big("data/tool.bin", 2*mib)
	d.big("runs/best.pt", 2*mib)
	d.sync()
	if err := d.layer.change(testSpace, func(r *records) error {
		for _, p := range []string{"data/tool.bin", "runs/best.pt"} {
			set, st, ctime, _ := unpackFile(p, r.files.Get([]byte(p)))
			st.Exec = true
			if err := r.files.Put([]byte(p), packFile(set, &st, ctime)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.said("nobody changed a file", d.lookOnPC(Job{State: JobWaits}))
	d.read("nobody changed a file")
	exec := func(path string, version int64) {
		t.Helper()
		if err := d.keep.ReadManifest(d.record("the bit", path, version, d.id), func(f contract.DataFile) error {
			if !f.Exec {
				t.Errorf("%s lost its bit", path)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	one := ended(1)
	d.writeAt("runs/best.pt", "a better one", time.Now())
	l := d.lookOnPC(one)
	d.said("written anew", l, "put runs/best.pt 1 1")
	d.say(l)
	exec("runs/best.pt", 2)
	two := ended(2)
	d.rename("runs/best.pt", "runs/kept.pt")
	l = d.lookOnPC(two)
	d.said("another name", l, "move runs/kept.pt 2 1 from runs/best.pt")
	d.say(l)
	exec("runs/kept.pt", 3)
}
