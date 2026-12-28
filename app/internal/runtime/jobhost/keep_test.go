//go:build !windows

package jobhost

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// A command in a project that is kept on one computer runs on, and the router hears neither of it nor of its end.
func TestAJobInAKeptProject(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		kept := &fakes.Kept{}
		d.o.Spaces = func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: spaceID, Path: d.space, Kept: kept}}
		}
		zebra, app := filepath.Join(d.space, "zebra"), filepath.Join(d.space, "app")
		for _, dir := range []string{zebra, app} {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		kept.Set("zebra", contract.KeepKept)
		goOn := filepath.Join(d.dir, "go")
		own := d.start("while [ ! -e "+goOn+" ]; do sleep 0.05; done", zebra)
		d.run()
		other := d.start("while [ ! -e "+goOn+" ]; do sleep 0.05; done", app)
		eventually(t, "the router knows the other job", func() bool { _, ok := d.last(other); return ok })
		if _, err := d.read(contract.JobReadMsg{JobID: own, Tail: p(int64(10))}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("its output is read from another machine: %v", err)
		}
		if _, err := d.stop(contract.JobStopMsg{JobID: own}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("it is stopped from another machine: %v", err)
		}
		// The other one is kept while it runs: its row goes, and its end is not said.
		kept.Set("app", contract.KeepStopping)
		d.Changed()
		eventually(t, "the router forgets the other job", func() bool { _, ok := d.last(other); return !ok })
		if err := os.WriteFile(goOn, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		third := d.start("true", d.space)
		eventually(t, "a job elsewhere ends", func() bool { return len(d.ends(third)) == 1 })
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, l := range d.lists {
			for _, r := range l {
				if r.JobID == own {
					t.Fatal("a list names it")
				}
			}
		}
		if len(d.ended[own])+len(d.ended[other]) != 0 {
			t.Error("its end was said")
		}
	})
}

// A session that is private runs a command in a project that syncs: the router hears of the command, and not whose it is.
func TestAJobOfAPrivateSession(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		list, err := keephere.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := list.Keep(d.space, keephere.Folder{SpaceID: spaceID, Path: "zebra", State: contract.KeepKept, Sessions: []string{"ses_private"}}); err != nil {
			t.Fatal(err)
		}
		d.o.Spaces = func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: spaceID, Path: d.space, Kept: list}}
		}
		ids := map[string]string{}
		for _, who := range []string{"ses_private", "ses_other"} {
			ids[who] = storetest.Put(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space, SessionID: &who}, "ok\n", nil)
		}
		d.run()
		for who, id := range ids {
			eventually(t, "the router hears the end", func() bool { return len(d.ends(id)) == 1 })
			want := who
			if who == "ses_private" {
				want = ""
			}
			if row, _ := d.last(id); row.SessionID != want || d.ends(id)[0].SessionID != want {
				t.Errorf("%s: the list says %q, the end %q", who, row.SessionID, d.ends(id)[0].SessionID)
			}
		}
	})
}
