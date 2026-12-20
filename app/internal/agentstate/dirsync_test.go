package agentstate

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The folders a pass changed on the device are on disk before the state file that describes the
// pass (state.md §5.4, D-323; reliability audit, gap 15). Otherwise a power cut can leave a state
// that says "memory/notes.md is here at the new version" beside a folder whose rename was lost,
// and the next pass takes the old file for a local change, or the missing one for a local delete.
func TestSaveSyncsTheFoldersItChangedFirst(t *testing.T) {
	var log []string
	diskTrace = func(op, path string) { log = append(log, op+" "+path) }
	t.Cleanup(func() { diskTrace = nil })
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Sync{deps: contract.AgentDeps{Role: contract.DeviceLaptop}, dir: filepath.Join(root, "state"), st: &persisted{}}
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(rel, data string) {
		t.Helper()
		err := s.inRoots([]string{home}, filepath.Join(home, rel), func(d *lfsync.ConfinedDir, rel string) error {
			return d.WriteFile(rel, []byte(data), false)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	write("memory/notes.md", "a note")
	write("memory/plan.md", "a plan")
	write("top.md", "at the top")
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	saved := slices.Index(log, "save "+s.statePath())
	if saved < 0 {
		t.Fatalf("no save in the log: %v", log)
	}
	for _, dir := range []string{home, filepath.Join(home, "memory")} {
		if i := slices.Index(log, "syncdir "+dir); i < 0 || i > saved {
			t.Fatalf("folder %s was not flushed before the state was saved: %v", dir, log)
		}
	}
	if n := len(log); n != 3 {
		t.Fatalf("%d steps, want each of the two folders flushed once, then the save: %v", n, log)
	}

	// A removal counts too, and a pass that changed nothing flushes nothing.
	log = nil
	err = s.inRoots([]string{home}, filepath.Join(home, "top.md"), func(d *lfsync.ConfinedDir, rel string) error { return d.Remove(rel) })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(log, []string{"syncdir " + home, "save " + s.statePath()}) {
		t.Fatalf("after a removal: %v", log)
	}
	log = nil
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(log, []string{"save " + s.statePath()}) {
		t.Fatalf("after a pass that changed nothing: %v", log)
	}
}
