//go:build darwin || linux

package datasync

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

func (d *desk) saidOf(folder string) (out []string) {
	d.router.mu.Lock()
	defer d.router.mu.Unlock()
	for _, c := range d.router.said {
		if strings.HasPrefix(c.Path, folder+"/") {
			out = append(out, string(c.Op)+" "+c.Path)
		}
	}
	return out
}

// A folder with big files that never went up says nothing, and one that was there keeps its copies: no new file, no newer
// version and no delete of it goes out or comes, while the files beside it go on.
func TestBigFilesOfAKeptFolder(t *testing.T) {
	h := newHouse(t)
	first, second := noise(1, 2*mib), noise(2, 2*mib)
	h.mac.kept.Set("zebra", contract.KeepStopping)
	h.mac.write("ml/data/train.bin", first)
	h.mac.write("zebra/data/own.bin", first)
	h.mac.write("app/data/a.bin", first)
	for _, d := range []*desk{h.gpu, h.mac} {
		d.write(".gitignore", "data/\n")
		d.dev.Start(d.host())
		d.online(true)
	}
	h.until("the server has the files", func() bool {
		return h.gpu.read("ml/data/train.bin") == first && h.gpu.read("app/data/a.bin") == first
	})
	h.until("the laptop knows it", func() bool { _, ok := h.mac.dev.Has(spaceID, "ml/data/train.bin"); return ok })

	h.mac.kept.Set("ml", contract.KeepStopping)
	if err := h.mac.dev.Keep(t.Context(), spaceID); err != nil {
		t.Fatal(err)
	}
	h.mac.kept.Set("ml", contract.KeepKept)
	h.mac.kept.Set("zebra", contract.KeepKept)
	h.gpu.kept.Set("ml", contract.KeepKept)
	before := h.mac.saidOf("ml")
	h.mac.write("ml/data/train.bin", second)
	h.mac.write("ml/data/new.bin", second)
	h.gpu.write("ml/data/there.bin", second)
	h.mac.write("app/data/b.bin", second)
	h.until("the file beside it goes on", func() bool { return h.gpu.read("app/data/b.bin") == second })
	for range 40 { // some more looks at the disk
		h.clock.Advance(time.Minute)
		time.Sleep(5 * time.Millisecond)
	}
	if got := h.mac.saidOf("ml"); !slices.Equal(got, before) {
		t.Errorf("said since: %q", got[len(before):])
	}
	if got := h.gpu.saidOf("ml"); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "there.bin") }) {
		t.Errorf("the server said %q", got)
	}
	if got := h.mac.saidOf("zebra"); len(got) != 0 {
		t.Errorf("said of a folder that never went up: %q", got)
	}
	if h.gpu.read("ml/data/train.bin") != first || h.gpu.read("ml/data/new.bin") != "" || h.mac.read("ml/data/there.bin") != "" {
		t.Error("something of the kept folder moved")
	}
	for _, d := range []*desk{h.mac, h.gpu} {
		for l := range strings.Lines(d.log.String()) {
			if !strings.Contains(l, "level=DEBUG") && (strings.Contains(l, "zebra") || strings.Contains(l, "train")) {
				t.Errorf("it logs %s", l)
			}
		}
	}

	h.mac.kept.Set("ml", contract.KeepNone)
	h.gpu.kept.Set("ml", contract.KeepNone)
	h.until("it syncs again", func() bool {
		return h.gpu.read("ml/data/new.bin") == second && h.gpu.read("ml/data/train.bin") == second
	})
}

// From the click on, the device tells the router neither which file of the folder has no way there nor that a program works in it.
func TestADeviceNamesNothingOfAKeptFolder(t *testing.T) {
	h := newHouse(t)
	d := h.mac
	for _, p := range []string{"open/data/", "zebra/data/"} {
		d.write(p+"app.db", noise(4, 1000))
		d.write(p+"app.db-wal", noise(5, 1000))
	}
	d.dev.o.Working = func() []contract.DataProject {
		return []contract.DataProject{{SpaceID: spaceID, Root: "open"}, {SpaceID: spaceID, Root: "zebra"}}
	}
	names := func() (out []string) {
		for _, w := range d.dev.Warnings() {
			out = append(out, w.Details["path"].(string))
		}
		for _, p := range d.dev.busy(d.host()) {
			out = append(out, p.Root)
		}
		return out
	}
	d.dev.Start(d.host())
	d.online(true)
	h.until("both are named", func() bool {
		return slices.Equal(names(), []string{"open/data/app.db", "zebra/data/app.db", "open", "zebra"})
	})
	d.kept.Set("zebra", contract.KeepStopping)
	if got := names(); !slices.Equal(got, []string{"open/data/app.db", "open"}) {
		t.Errorf("it names %q", got)
	}
}

// The loop by itself, without the walk, which leaves a kept folder out: what it knew before the click, and what the router and
// others ask of it after.
func TestTheLoopAndAKeptFolder(t *testing.T) {
	with := func(name string, fn func(t *testing.T, s *stage, set func(contract.KeepState))) {
		bubble(t, name, contract.DeviceLaptop, func(t *testing.T, s *stage) {
			var state atomic.Value
			state.Store(contract.KeepNone)
			s.loop.o.Kept = func(_, path string) contract.KeepState {
				if strings.HasPrefix(path, "kept/") {
					return state.Load().(contract.KeepState)
				}
				return contract.KeepNone
			}
			fn(t, s, func(st contract.KeepState) {
				state.Store(st)
				if err := s.loop.Keep(t.Context(), aSpace); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
	// said takes what the router heard: how, the path, and where it was.
	said := func(s *stage) []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		var out []string
		for _, page := range s.said {
			for _, c := range page {
				out = append(out, strings.TrimSpace(string(c.Op)+" "+c.Path+" "+c.From))
			}
		}
		s.said = nil
		slices.Sort(out)
		return out
	}
	with("what was found before the click", func(t *testing.T, s *stage, set func(contract.KeepState)) {
		out := aPut("open/out", 1)
		out.Op, out.From = contract.DataMove, "kept/was"
		found := []contract.DataChange{aPut("kept/new", 0), aPut("open/a", 0), out}
		s.look = func(context.Context, string) (Look, error) {
			l := Look{Changes: found}
			found = nil
			return l, nil
		}
		s.start()
		time.Sleep(time.Minute) // without a connection
		set(contract.KeepStopping)
		s.loop.Connected()
		time.Sleep(time.Hour)
		synctest.Wait()
		s.want(said(s), "put open/a", "put open/out")
	})
	with("what the router asks for", func(t *testing.T, s *stage, set func(contract.KeepState)) {
		for _, p := range []string{"kept/a", "kept/b", "open/a"} {
			s.sets[p] = aSet(p, 1)
		}
		s.hold = func(contract.DataHold) (contract.DataHoldResult, error) {
			return contract.DataHoldResult{Unknown: []string{"kept/a", "open/a"}}, nil
		}
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			<-ctx.Done()
			return ctx.Err()
		}
		s.start()
		s.order("goes", "kept/b", 1, give)
		s.want(s.after(time.Second, &s.runs), "0 goes background true")
		s.order("comes", "kept/c", 1)
		s.want(s.after(time.Second, &s.runs)) // it waits for its turn
		set(contract.KeepStopping)
		s.loop.Connected()
		s.want(s.after(5*time.Minute, &s.runs), "2 comes background true") // what is missing here still comes, and the other one has ended
		s.want(said(s), "put open/a")
		ask := func(gives bool) error {
			o := contract.DataTransferOrder{Transfer: contract.DataTransfer{TransferID: "late", Set: aSet("kept/a", 1), From: server, To: here}}
			if gives {
				give(&o)
			}
			_, err := s.loop.OnTransfer(t.Context(), o)
			return err
		}
		if err := ask(true); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("while it stops the router can take a file: %v", err)
		}
		s.mu.Lock()
		s.holds = nil
		s.mu.Unlock()
		set(contract.KeepKept)
		if err := ask(false); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("a file can still come: %v", err)
		}
		s.loop.Connected()
		s.want(s.after(time.Hour, &s.runs))
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.holds) == 0 || s.holds[0].Count != 1 {
			t.Errorf("it says that it holds %+v", s.holds)
		}
	})
	with("what others did", func(t *testing.T, s *stage, set func(contract.KeepState)) {
		s.sets["kept/a"], s.sets["kept/b"], s.sets["open/a"] = aSet("kept/a", 1), aSet("kept/b", 1), aSet("open/a", 1)
		busy := true
		s.place = func([]contract.DataSet) error {
			if busy {
				return contract.NewError(contract.CodeLocked, "") // a program has it open
			}
			return nil
		}
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		news := func(path, from string) contract.DataNews {
			n := contract.DataNews{Set: aSet(path, 2), From: from}
			if from == "" {
				n.Set.DeletedAt = new(int64)
			}
			return n
		}
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{news("kept/a", "")}})
		s.want(s.after(time.Second, &s.did), "1 give up kept/a", "1 place kept/a locked")
		set(contract.KeepKept)
		busy = false
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{news("kept/b", ""), news("kept/c", "open/a"), news("open/c", "kept/b")}})
		s.want(s.after(time.Hour, &s.did))
		if got := said(s); len(got) != 0 {
			t.Errorf("it says %q", got)
		}
	})
}

// A private project is copied inside the workspace with its old times (cp -Rp). Its big file has come, the mark of the copy has not:
// keep-here.md §3 "Copied" lets such a folder wait. The marks are read by the real store, the hub and the server are played.
func TestBigFilesOfACopyOfAKeptFolder(t *testing.T) {
	for name, tell := range map[string]func(h *house){
		"the watcher tells of it": func(h *house) {
			h.mac.dev.Changed(spaceID, []string{"ml copy", "ml copy/notes.txt", "ml copy/data", "ml copy/data/train.bin"})
		},
		// What each flush of `lunafold run` in the copy asks (daemon/backend.go behind -> fresh.Said).
		"a command starts there": func(h *house) {
			go func() {
				for range 20 {
					h.mac.dev.Said(h.t.Context(), spaceID, "ml copy")
					time.Sleep(20 * time.Millisecond)
				}
			}()
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHouse(t)
			store, err := keephere.Open(filepath.Join(filepath.Dir(h.mac.state), "kept"))
			if err != nil {
				t.Fatal(err)
			}
			const mark = "kep_01k8zq3v5r7t9w1x3y5z7a9bcd\n"
			text := noise(1, 2*mib)
			h.mac.write("ml/"+keephere.MarkID, mark)
			if _, err := store.Keep(h.mac.root, keephere.Folder{SpaceID: spaceID, Path: "ml", State: contract.KeepKept}); err != nil {
				t.Fatal(err)
			}
			h.mac.write("ml/notes.txt", "mine")
			h.mac.write("ml/data/train.bin", text)
			h.mac.write("app/data/a.bin", noise(2, 2*mib))
			for _, d := range []*desk{h.gpu, h.mac} {
				d.write(".gitignore", "data/\n")
				host := d.host()
				if d == h.mac {
					spaces := host.Spaces
					host.Spaces = func() []contract.LocalSpace {
						l := spaces()
						l[0].Kept = store
						return l
					}
				}
				d.dev.Start(host)
				d.online(true)
			}
			h.until("the server has the open project", func() bool { return h.gpu.read("app/data/a.bin") != "" })
			if got := h.mac.saidOf("ml"); len(got) != 0 {
				t.Fatalf("said of the private project itself: %q", got)
			}

			h.mac.write("ml copy/notes.txt", "mine")
			h.mac.write("ml copy/data/train.bin", text)
			tell(h)
			for range 5 * 60 * 4 { // five minutes of this clock, and a few seconds of the one that the disk writes down
				h.clock.Advance(250 * time.Millisecond)
				time.Sleep(2 * time.Millisecond)
			}
			h.mac.write("ml copy/"+keephere.MarkID, mark) // the last file of the copy
			for range 5 * 60 * 4 {
				h.clock.Advance(250 * time.Millisecond)
				time.Sleep(time.Millisecond)
			}
			if got := h.mac.saidOf("ml copy"); len(got) != 0 {
				t.Errorf("the hub was told of a copy of a private project: %q", got)
			}
			if h.gpu.read("ml copy/data/train.bin") != "" {
				t.Error("the server has the private file")
			}
		})
	}
}
