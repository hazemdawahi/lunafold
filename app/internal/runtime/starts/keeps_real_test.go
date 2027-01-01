//go:build !windows

package starts

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// synced is a device with the real file sync, beside a hub in memory.
type synced struct {
	t        *testing.T
	hub      *fakes.Storage
	id       string
	kind     contract.DeviceKind
	space    string
	stateDir string
	held     func(string) []string
	s        *lfsync.Syncer
}

func (d *synced) begin() {
	d.t.Helper()
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: d.id, DeviceName: d.id, Kind: d.kind, ServerTime: time.Now().UnixMilli(),
		Spaces: []contract.Space{{SpaceID: space, Name: "dev"}}, Heads: map[string]int64{space: d.hub.Head(space)}})
	at := contract.LocalSpace{SpaceID: space, Path: d.space, Name: "dev"}
	s, err := lfsync.NewWithOptions(contract.SyncDeps{Storage: d.hub.As(d.id, d.id), Router: router, Role: d.kind, StateDir: d.stateDir,
		Settings: func() contract.Settings { return contract.Settings{} }, Spaces: func() []contract.LocalSpace { return []contract.LocalSpace{at} },
		Held: d.held}, lfsync.Options{FileSyncDebounce: 20 * time.Millisecond})
	must(d.t, err)
	must(d.t, s.Start(context.Background(), []contract.LocalSpace{at}, contract.PathProfile{}))
	d.s = s
}

func (d *synced) end() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := d.s.Stop(ctx); err != nil {
		d.t.Error(err)
	}
}

func (d *synced) write(files map[string]string) {
	d.t.Helper()
	for name, text := range files {
		at := filepath.Join(d.space, "search-model", name)
		must(d.t, os.MkdirAll(filepath.Dir(at), 0o755))
		must(d.t, os.WriteFile(at, []byte(text), 0o644))
	}
}

// sends gives the commit with all that this device has.
func (d *synced) sends() int64 {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	must(d.t, d.s.Rescan(ctx, space))
	seq, err := d.s.Flush(ctx, space)
	must(d.t, err)
	return seq
}

// texts are the files of the project whose name begins so, with what they hold.
func (d *synced) texts(begin string) map[string]string {
	all := map[string]string{}
	_ = fs.WalkDir(os.DirFS(filepath.Join(d.space, "search-model")), ".", func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && strings.HasPrefix(p, begin) {
			b, _ := os.ReadFile(filepath.Join(d.space, "search-model", p))
			all[p] = string(b)
		}
		return nil
	})
	return all
}

// The whole of it with the real file sync, the real keeper and a real command: what the owner changes meanwhile waits, also over a
// restart, and comes in after the end. The results go home. Of a file that both changed both texts stay, on both machines.
func TestACommandKeepsItsFilesForReal(t *testing.T) {
	w := newWorld(t)
	defer w.cleanJobs()
	var now atomic.Pointer[Starts] // the file sync asks while the next ones are read
	hub := fakes.NewStorage(laptop, "MacBook Air", nil)
	mac := &synced{t: t, hub: hub, id: laptop, kind: contract.DeviceLaptop, space: filepath.Join(w.root, "mac", "dev"), stateDir: filepath.Join(w.root, "mac", "state")}
	box := &synced{t: t, hub: hub, id: here, kind: contract.DeviceMachine, space: w.space, stateDir: filepath.Join(w.root, "state"),
		held: func(ns string) []string { return now.Load().Held(ns) }}
	mac.write(map[string]string{"a.txt": "1", "b.txt": "1", "old.txt": "1", "metrics.json": "0"})
	mac.begin()
	defer mac.end()
	seq := mac.sends()

	start := func() {
		s, err := New(w.o) // it reads the notes, before the file sync asks
		must(t, err)
		now.Store(s)
		box.begin()
		w.o.Sync = box.s
		w.begin()
		now.Store(w.s)
	}
	start()
	defer func() { w.end(); box.end() }()
	m := w.msg()
	m.Seq = seq
	m.Command = `cat a.txt b.txt >> "$STARTS"; echo mine > metrics.json; echo done > result.txt
while [ ! -e "$STARTS.go" ]; do sleep 0.02; done; cat a.txt b.txt old.txt >> "$STARTS"; ls >> "$STARTS"; echo >> "$STARTS"`
	if r := w.ask(m); r.State != contract.JobStartWaits {
		t.Fatalf("the answer is %+v", r)
	}
	read := func() string { b, _ := os.ReadFile(w.log); return string(b) }
	eventually(t, "the command reads", func() bool { return read() == "11" })

	mac.write(map[string]string{"a.txt": "2", "b.txt": "2", "new.txt": "2", "metrics.json": "theirs"})
	must(t, os.Remove(filepath.Join(mac.space, "search-model", "old.txt")))
	mac.s.OnHead(space, hub.Head(space))
	box.s.OnHead(space, mac.sends())
	eventually(t, "the job says that changes wait", func() bool {
		is, _ := w.s.Of(m.JobID)
		return len(is.Notes) == 1 && is.Notes[0] == "changes"
	})
	w.end()
	box.end()
	start()
	box.s.OnHead(space, hub.Head(space))
	if _, err := box.s.Apply(context.Background(), space); err != nil {
		t.Fatal(err)
	}
	if is := box.texts(""); is["a.txt"] != "1" || is["b.txt"] != "1" || is["old.txt"] != "1" || is["new.txt"] != "" || is["metrics.json"] != "mine\n" {
		t.Fatalf("after a restart the command has %q", is)
	}
	must(t, os.WriteFile(w.log+".go", nil, 0o600))
	eventually(t, "the results went home", func() bool { return w.note(m.JobID).EndSeq != 0 })
	if got := read(); !strings.HasPrefix(got, "11111") || strings.Contains(got, "new.txt") {
		t.Fatalf("the command read %q", got)
	}
	for _, d := range []*synced{box, mac} {
		d.s.OnHead(space, hub.Head(space))
		both := func() bool {
			texts := map[string]bool{}
			for _, text := range d.texts("metrics") {
				texts[text] = true
			}
			return texts["mine\n"] && texts["theirs"]
		}
		eventually(t, "all of it is on "+d.id, func() bool {
			d.s.OnHead(space, hub.Head(space))
			is := d.texts("")
			return is["a.txt"] == "2" && is["b.txt"] == "2" && is["new.txt"] == "2" && is["old.txt"] == "" && is["result.txt"] == "done\n" && both()
		})
	}
	if is, _ := w.s.Of(m.JobID); len(is.Notes) != 0 {
		t.Fatalf("the notes after the end are %v", is.Notes)
	}
}
