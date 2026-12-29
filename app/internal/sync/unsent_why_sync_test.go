package sync

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// unsentNow is the list of what the hub does not have, by path.
func (d *device) unsentNow() map[string]contract.UnsentFile {
	d.t.Helper()
	list, whole := d.s.Unsent(testNS)
	if !whole {
		d.t.Fatal("nobody knows the whole list after a flush")
	}
	out := map[string]contract.UnsentFile{}
	for _, f := range list {
		out[f.Path] = f
	}
	return out
}

// A settings file that holds a secret stays here for good, and the list says that this is why: a start waits for none of them. One
// that does not parse stays too, but only until somebody repairs it.
func TestTheListSaysWhichFileHoldsASecret(t *testing.T) {
	const p, key = "app/.claude/settings.local.json", `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-fakefakefakefakefakefakefake"}}`
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l.write("app/a.txt", "1")
	for _, step := range []struct {
		text                  string
		listed, secret, there bool
	}{
		{key, true, true, false},
		{`{"model":"x"}`, false, false, true},
		{key, true, true, true}, // the others have the one from before
		{`{"model":`, true, false, true},
		{key + "\n", true, true, true},
		{`{"model":"y"}`, false, false, true},
	} {
		l.write(p, step.text)
		l.flush()
		f, listed := l.unsentNow()[p]
		if listed != step.listed || f.Secret != step.secret || listed && !f.Held {
			t.Errorf("%s: %+v, listed %v", step.text, f, listed)
		}
		if _, there := c.entry(p); there != step.there {
			t.Errorf("%s: in the hub %v", step.text, there)
		}
	}
	noRemoteContent(c, key)
}

// A new folder with a file of a private one can be a copy whose mark comes last. It waits for a moment without a write, and the list
// says that it only waits.
func TestTheListSaysWhatWaitsAsACopy(t *testing.T) {
	was := busyFileSync
	t.Cleanup(func() { busyFileSync = was })
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping())
	a.write("p/a.txt", "from one template")
	a.write("p/own.txt", "private")
	a.keep("p")
	a.write("q/a.txt", "from one template")
	a.write("q/new.txt", "another project")
	a.write("r/z.txt", "a third one")
	a.flush()
	for path, waits := range map[string]bool{"q/a.txt": true, "q/new.txt": true, "r/z.txt": false} {
		if f, listed := a.unsentNow()[path]; listed != waits || f.Waits != waits || f.Held || f.Secret {
			t.Errorf("%s: %+v, listed %v", path, f, listed)
		}
	}
	busyFileSync = time.Nanosecond // the minute is over
	a.flush()
	if left := a.unsentNow(); len(left) != 0 {
		t.Errorf("still here: %+v", left)
	}
	c.mustEntry("q/new.txt")
}

// A program copies a private project, and is busy with a file for minutes that git ignores, or with a big one. Nothing of the copy goes
// up meanwhile: its mark comes after that file. What a program writes there that the private project does not have holds nothing up.
func TestACopyWaitsForAllThatIsStillCopied(t *testing.T) {
	big := strings.Repeat("private ", 5000)
	for name, c := range map[string]struct {
		text  func(n int) string
		waits bool
	}{
		"a copy":         {func(n int) string { return big[:4000*n] }, true},
		"another's work": {func(n int) string { return "step " + strings.Repeat("0.1 ", 1000*n) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			cl := newCluster(t)
			clk := fakes.NewClock(time.Now().Add(-3 * time.Hour)) // so each write counts from the look that sees it
			d := cl.device("Alpha", contract.DeviceLaptop, withKeeping(), withClock(clk))
			r := &retryRig{t: t, ctx: testCtx(t), c: cl, clk: clk, d: d, e: d.s.engine(testNS)}
			d.write("p/.gitignore", "data/\n")
			d.write("p/a.txt", "private")
			d.write("p/data/train.bin", big)
			d.keep("p")
			d.write("q/.gitignore", "data/\n")
			d.write("q/a.txt", "private")
			went := 0
			for n := 1; n <= 8; n++ { // two minutes and a half
				d.write("q/data/train.bin", c.text(n))
				r.advance(20*time.Second, 5*time.Second)
				d.flush()
				if _, up := cl.entry("q/a.txt"); up && went == 0 {
					went = n
				}
			}
			if (went == 0) != c.waits {
				t.Fatalf("it waits: %v; it went up at %d", c.waits, went)
			}
			r.until("the folder to go up a minute after the last write", 5*time.Second, 2*busyFileSync, func() bool {
				d.flush()
				_, up := cl.entry("q/a.txt")
				return up
			})
		})
	}
}

// The clock was three hours ahead, and the network put it right after the files were made. A folder that may be a copy of a private one
// still waits for no longer than a minute: a time of the disk that is yet to come counts from the first look that saw it.
func TestAFolderThatMayBeACopyAfterTheClockWentBack(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now().Add(-3 * time.Hour))
	d := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withClock(clk))
	r := &retryRig{t: t, ctx: testCtx(t), c: c, clk: clk, d: d, e: d.s.engine(testNS)}
	d.write("p/a.txt", "from one template")
	d.keep("p")
	d.write("q/a.txt", "from one template")
	d.write("q/new.txt", "another project")
	d.flush()
	if f := d.unsentNow()["q/new.txt"]; !f.Waits {
		t.Fatalf("it does not wait: %+v", f)
	}
	r.advance(busyFileSync-5*time.Second, 5*time.Second)
	d.write("q/b.txt", "written in that minute") // it counts from this one now
	r.advance(busyFileSync-5*time.Second, 5*time.Second)
	d.flush()
	if f := d.unsentNow()["q/new.txt"]; !f.Waits {
		t.Fatal("it does not wait for a minute after the last write")
	}
	r.until("the folder to go up", 5*time.Second, 2*busyFileSync, func() bool { d.flush(); return len(d.unsentNow()) == 0 })
	c.mustEntry("q/new.txt")
}
