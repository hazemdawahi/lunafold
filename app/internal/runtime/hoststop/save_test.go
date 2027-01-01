package hoststop

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

var (
	away = contract.NewError(contract.CodeUnavailable, "the router is away")
	full = contract.NewError(contract.CodeInsufficientStorage, "no room")
	day  = contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up")
)

// size is a file of n bytes that is not with the router.
func size(path string, n int64) File { return File{Path: path, Bytes: n} }

// folders stands in for the file sync: by namespace, what one Flush does and what is pending after it.
type folders struct {
	m       *Meter
	list    []Folder
	flush   map[string]func(ctx context.Context) error
	mu      sync.Mutex
	pending map[string][]File
	unknown map[string]bool // nobody looked at everything in it
	flushes map[string]int
}

func newFolders(names ...string) *folders {
	f := &folders{m: NewMeter(&hub{BatchStorage: fakes.NewBatchStorage(fakes.NewStorage("dev_box", "box", time.Now))}),
		flush: map[string]func(context.Context) error{}, pending: map[string][]File{}, unknown: map[string]bool{}, flushes: map[string]int{}}
	for _, n := range names {
		f.list = append(f.list, Folder{Name: n, NS: "spc_" + n})
	}
	return f
}

func (f *folders) List() []Folder { return f.list }

func (f *folders) Flush(ctx context.Context, ns string) error {
	f.mu.Lock()
	f.flushes[ns]++
	do := f.flush[ns]
	f.mu.Unlock()
	if do == nil {
		return ctx.Err()
	}
	return do(ctx)
}

func (f *folders) Pending(ns string) ([]File, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pending[ns]), !f.unknown[ns]
}

// count is how often a folder was flushed, with the Flush that asks.
func (f *folders) count(ns string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.flushes[ns]
}

func (f *folders) leave(ns string, files ...File) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending[ns] = files
}

// sends is a Flush that takes d and gets n bytes and one commit through.
func (f *folders) sends(d time.Duration, n int64) func(context.Context) error {
	return func(ctx context.Context) error {
		pause(ctx, d)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		f.m.moved(ctx, n)
		changed(ctx)
		return nil
	}
}

// goesUp is a whole version of a file that a Flush gets through.
func (f *folders) goesUp(ctx context.Context, ns, path string) error {
	_, err := f.m.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: rand.Text(), Changes: []contract.Change{contract.PutSymlink(path, contract.BaseAny(), "x", 1)}})
	return err
}

type saved struct {
	word contract.OffWord
	left contract.PowerLeft
	took time.Duration
}

func (f *folders) save(t *testing.T) saved {
	t.Helper()
	start := time.Now()
	word, left, err := Save(t.Context(), f, f.m, func(contract.PowerLeft) {})
	if err != nil {
		t.Fatal(err)
	}
	return saved{word, left, time.Since(start)}
}

func (s saved) want(t *testing.T, word contract.OffWord, files int64, least, most time.Duration) {
	t.Helper()
	if s.word != word || s.left.Files != files || s.took < least || s.took > most {
		t.Errorf("%s with %+v after %s; want %s with %d files after %s to %s", s.word, s.left, s.took, word, files, least, most)
	}
}

func TestSave(t *testing.T) {
	for name, c := range map[string]struct {
		set   func(f *folders)
		word  contract.OffWord
		files int64
		least time.Duration
		most  time.Duration
	}{
		"nothing to do": {func(*folders) {}, contract.OffSaved, 0, 0, 0},
		"no folder":     {func(f *folders) { f.list = nil }, contract.OffSaved, 0, 0, 0},
		"one change, and one more while it goes up": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				if f.count("spc_demo") > 2 {
					return nil
				}
				return f.sends(time.Second, 10)(ctx)
			}
		}, contract.OffSaved, 0, 2 * time.Second, 2 * time.Second},
		"changes without end": {func(f *folders) { f.flush["spc_demo"] = f.sends(time.Second, 10) },
			contract.OffSaved, 0, saveStall, saveStall + 2*time.Second},
		"changes without end beside a folder that is refused": {func(f *folders) {
			f.flush["spc_demo"] = f.sends(time.Second, 10)
			f.flush["agents"] = func(context.Context) error { return full }
			f.unknown["agents"] = true
			f.list = append(f.list, Folder{"agents", "agents"})
		}, contract.OffStalled, 1, saveStall, saveStall + 5*time.Second},
		"a slow line that never rests": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				if f.count("spc_demo") > 1 {
					return nil
				}
				for range 60 {
					pause(ctx, 50*time.Second)
					f.m.moved(ctx, 1000)
				}
				changed(ctx)
				return ctx.Err()
			}
		}, contract.OffSaved, 0, 50 * time.Minute, 50 * time.Minute},
		"an upload that hangs": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				f.leave("spc_demo", size("big.bin", 1<<30))
				f.m.moved(ctx, 1000)
				<-ctx.Done()
				return ctx.Err()
			}
		}, contract.OffStalled, 1, saveStall, saveStall + 5*time.Second},
		// The sync's own upload began before the stop, and the Flush of that folder has to wait for it.
		"a folder that waits for an upload that began before": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				for range 9 {
					pause(ctx, 30*time.Second)
					f.m.moved(context.Background(), 10)
				}
				return ctx.Err()
			}
		}, contract.OffSaved, 0, 270 * time.Second, 270 * time.Second},
		"the router busy for a moment": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				if f.count("spc_demo") <= 10 {
					return away
				}
				return nil
			}
		}, contract.OffSaved, 0, 10 * savePause, 10 * savePause},
		"a refusal that was none": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				if f.count("spc_demo") == 1 {
					return full
				}
				return nil
			}
		}, contract.OffSaved, 0, savePause, savePause},
		"an upload that is refused": {func(f *folders) {
			f.leave("spc_demo", size("b", 5), size("a", 7))
			f.flush["spc_demo"] = func(context.Context) error { return full }
		}, contract.OffStalled, 2, savePause, savePause},
		"an upload that a used-up day refuses": {func(f *folders) {
			f.leave("spc_demo", size("b", 5), size("a", 7))
			for _, d := range f.list {
				f.flush[d.NS] = func(context.Context) error { return day }
			}
		}, contract.OffStalled, 2, savePause, savePause},
		"a folder whose files nobody could read": {func(f *folders) {
			f.unknown["spc_demo"] = true
			f.flush["spc_demo"] = func(context.Context) error { return full }
		}, contract.OffStalled, 1, savePause, savePause},
		"files that wait for a git command": {func(f *folders) {
			f.leave("spc_demo", size(".git/index", 5))
			f.flush["spc_demo"] = func(ctx context.Context) error {
				if f.count("spc_demo") == 6 {
					f.leave("spc_demo")
					return f.sends(0, 5)(ctx)
				}
				return nil
			}
		}, contract.OffSaved, 0, 5 * savePause, 5 * savePause},
		"files that wait for ever": {func(f *folders) { f.leave("spc_demo", size(".git/index", 5)) },
			contract.OffStalled, 1, saveStall, saveStall + savePause},
		"only a delete that is refused": {func(f *folders) {
			f.flush["spc_demo"] = func(context.Context) error { return full }
		}, contract.OffSaved, 0, savePause, savePause},
		"a file that waits for the owner": {func(f *folders) { f.leave("spc_demo", File{Path: ".claude/settings.json", Bytes: 5, Held: true}) },
			contract.OffStalled, 1, 0, 0},
		"files that change faster than they go up": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				f.leave("spc_demo", File{Path: "model.bin", Bytes: 10, Moving: true}, File{Path: "run.log", Bytes: 1, Moving: true})
				pause(ctx, time.Second)
				f.m.moved(ctx, 10)
				changed(ctx)
				return contract.NewError(contract.CodeDigestMismatch, "files kept changing")
			}
		}, contract.OffStalled, 2, saveStall, saveStall + 2*time.Second},
		"a long upload after one that changing files cut short, and a file that came meanwhile": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				switch f.count("spc_demo") {
				case 1:
					f.leave("spc_demo", size("model.bin", 1000))
					return contract.NewError(contract.CodeDigestMismatch, "files kept changing")
				case 2:
					f.leave("spc_demo", size("late.txt", 5))
					for range 12 {
						pause(ctx, 50*time.Second)
						f.m.moved(ctx, 100)
					}
					changed(ctx)
					return ctx.Err()
				}
				f.leave("spc_demo")
				return nil
			}
		}, contract.OffSaved, 0, savePause + 10*time.Minute, savePause + 10*time.Minute},
		"files that went away under the only upload": {func(f *folders) {
			f.flush["spc_demo"] = func(context.Context) error {
				first := f.count("spc_demo") == 1
				f.mu.Lock()
				defer f.mu.Unlock()
				if f.unknown["spc_demo"] = first; first {
					return contract.NewError(contract.CodeDigestMismatch, "files kept changing")
				}
				return nil
			}
		}, contract.OffSaved, 0, savePause, savePause},
		"files that change all the time, after a whole version of each": {func(f *folders) {
			f.flush["spc_demo"] = func(ctx context.Context) error {
				f.leave("spc_demo", File{Path: "model.bin", Bytes: 10, Moving: true}, File{Path: "run.log", Bytes: 1, Moving: true})
				pause(ctx, time.Second)
				switch f.count("spc_demo") {
				case 3:
					return f.goesUp(ctx, "spc_demo", "run.log")
				case 9:
					return f.goesUp(ctx, "spc_demo", "model.bin")
				}
				return contract.NewError(contract.CodeDigestMismatch, "files kept changing")
			}
		}, contract.OffSaved, 0, saveStall, saveStall + 5*time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFolders("demo", "site")
				c.set(f)
				f.save(t).want(t, c.word, c.files, c.least, c.most)
			})
		})
	}
}

// Every folder fails for as long as the router is away, and the whole of it takes no longer than one: they all wait at
// the same time.
func TestSaveWithoutTheRouter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFolders("a", "b", "c", "d")
		for _, d := range f.list {
			f.leave(d.NS, size("x", 1))
			f.flush[d.NS] = func(ctx context.Context) error {
				pause(ctx, 20*time.Second)
				return away
			}
		}
		f.save(t).want(t, Gone, 4, saveStall, saveStall+25*time.Second)
	})
}

func TestSaveEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFolders("demo")
		f.flush["spc_demo"] = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		start := time.Now()
		if _, _, err := Save(ctx, f, f.m, func(contract.PowerLeft) {}); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 3*time.Second {
			t.Errorf("%v after %s", err, time.Since(start))
		}
	})
}

// The card learns what is left at once, then when it changed, never twice within powerProgressMinMs, and never waits
// longer than powerSaveStallMs for a word.
func TestSaveSaysHowFarItIs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFolders("demo", "site")
		f.leave("spc_site", size("y", 5))
		f.flush["spc_demo"] = func(ctx context.Context) error {
			if f.count("spc_demo") > 1 {
				f.leave("spc_site")
				return nil
			}
			for n := 5; n >= 0; n-- {
				f.leave("spc_demo", slices.Repeat([]File{size("x", 10)}, n)...)
				pause(ctx, 500*time.Millisecond)
				f.m.moved(ctx, 1)
			}
			for range 10 {
				pause(ctx, 20*time.Second)
				f.m.moved(ctx, 1)
			}
			return nil
		}
		var said []contract.PowerLeft
		var at []time.Time
		if word, _, err := Save(t.Context(), f, f.m, func(l contract.PowerLeft) { said, at = append(said, l), append(at, time.Now()) }); err != nil || word != contract.OffSaved {
			t.Fatal(word, err)
		}
		if len(said) < 5 || said[0].Files != 6 && said[0].Files != 1 || said[0].Digest != "" {
			t.Errorf("said %+v", said)
		}
		for i := 1; i < len(at); i++ {
			if d := at[i].Sub(at[i-1]); d < savePause || d >= saveStall {
				t.Errorf("a word %s after the last one", d)
			}
		}
	})
}

// The digest names all files whatever their order, the names are the first of them, and each can stand on a card.
func TestLeft(t *testing.T) {
	raw, err := os.ReadFile("../../../../contracts/examples/power/OffState.stalled.json")
	if err != nil {
		t.Fatal(err)
	}
	var st contract.OffState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	a, b := leftFile{"demo", size("data/big.bin", 73400000)}, leftFile{"demo", size("notes.md", 320)}
	for _, files := range [][]leftFile{{a, b}, {b, a}} {
		if got := leftOf(files); got.Digest != st.Left.Digest || !slices.Equal(got.Names, st.Left.Names) || got.Files != 2 || got.Bytes != 73400320 {
			t.Errorf("%+v, want %+v", got, *st.Left)
		}
	}
	if got := leftOf([]leftFile{a}); got.Digest == st.Left.Digest {
		t.Error("another list has the same digest")
	}

	// Folders of which nobody knows the files come first, however they are called.
	got := leftOf([]leftFile{a, {"site", File{}}, {"demo", File{Path: "sub/a\u202eb/"}}, b})
	if want := []string{"demo/sub/a?b/", "site/", "demo/data/big.bin", "demo/notes.md"}; got.Files != 4 || !slices.Equal(got.Names, want) {
		t.Errorf("%+v, want %q", got, want)
	}

	var many []leftFile
	for i := range 50 {
		many = append(many, leftFile{"demo", size(fmt.Sprintf("%02d\n\x1b[31m\x7f\xff%s", i, strings.Repeat("ü", 400)), 1)})
	}
	got = leftOf(many)
	if got.Files != 50 || len(got.Names) != contract.PowerLeftNamesMax {
		t.Fatalf("%d files, %d names", got.Files, len(got.Names))
	}
	for i, n := range got.Names {
		if !strings.HasPrefix(n, fmt.Sprintf("demo/%02d??[31m??", i)) || utf8.RuneCountInString(n) > 300 || !strings.HasSuffix(n, "...") {
			t.Errorf("name %q", n)
		}
	}
}

// --- the real file sync -------------------------------------------------------------------------

// hub is the router's file store on a slow line: each upload and each commit takes a while. onPut may refuse one.
type hub struct {
	*fakes.BatchStorage
	perPut time.Duration
	onPut  func(ctx context.Context) error
	puts   atomic.Int64
	line   chan struct{} // there is one: the requests that the sync sends at the same time wait for each other
	hold   *pace.Hold
}

// The client of a real server can be measured.
var _ Storage = (*lfsync.HTTPStorage)(nil)

func (h *hub) Devices(context.Context) ([]contract.Device, error) { return nil, nil }

func (h *hub) ListSessions(context.Context) ([]contract.SessionSummary, error) { return nil, nil }
func (h *hub) Compare(context.Context, string, contract.CompareRequest) (contract.Signed, error) {
	return contract.Signed{}, nil
}

func (h *hub) Hold() *pace.Hold { return h.hold }

func (h *hub) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	if h.line != nil {
		select {
		case h.line <- struct{}{}:
			defer func() { <-h.line }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, b := range blobs {
		h.puts.Add(1)
		pause(ctx, h.perPut)
		if h.onPut != nil {
			if err := h.onPut(ctx); err != nil {
				return err
			}
		}
		if err := h.BatchStorage.PutBlobs(ctx, []contract.BlobSource{b}); err != nil {
			return err
		}
	}
	return ctx.Err()
}

const ns = "spc_01m3f0e8y8fyaaajtar921sh01"

// synced is one folder under the real file sync.
type synced struct {
	contract.Syncer
	dir string
	m   *Meter
}

func (s *synced) List() []Folder { return []Folder{{"demo", ns}} }
func (s *synced) Flush(ctx context.Context, ns string) error {
	_, err := s.Syncer.Flush(ctx, ns)
	return err
}
func (s *synced) Pending(ns string) ([]File, bool) { return s.Unsent(ns) }

func newSynced(t *testing.T, h *hub) *synced {
	t.Helper()
	s := &synced{dir: t.TempDir(), m: NewMeter(h)}
	h.BatchStorage, h.line = fakes.NewBatchStorage(fakes.NewStorage("dev_box", "box", time.Now)), make(chan struct{}, 1)
	h.hold = pace.NewHold(contract.UploadHoldRetryMs*time.Millisecond, 0)
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: "dev_box", DeviceName: "box", Kind: contract.DeviceMachine, ServerTime: time.Now().UnixMilli()})
	var err error
	s.Syncer, err = lfsync.NewWithOptions(contract.SyncDeps{Storage: s.m, Router: router, Clock: contract.SystemClock, Role: contract.DeviceMachine,
		StateDir: t.TempDir()}, lfsync.Options{NoWatcher: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(t.Context(), []contract.LocalSpace{{SpaceID: ns, Path: s.dir, Name: "demo"}}, contract.PathProfile{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return s
}

func (s *synced) write(t *testing.T, name, text string) {
	t.Helper()
	path := filepath.Join(s.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		t.Error(err)
	}
}

func (s *synced) save(t *testing.T) saved {
	t.Helper()
	start := time.Now()
	word, left, err := Save(t.Context(), s, s.m, func(contract.PowerLeft) {})
	if err != nil {
		t.Fatal(err)
	}
	return saved{word, left, time.Since(start)}
}

// stored is the text of a file as the hub has it.
func (h *hub) stored(t *testing.T, path string) string {
	t.Helper()
	e, ok := h.Entry(ns, path)
	if !ok {
		t.Fatalf("the hub does not have %s", path)
	}
	var out strings.Builder
	for _, c := range e.Chunks {
		data, ok := h.Blob(c.SHA256)
		if !ok {
			t.Fatalf("the hub does not have a chunk of %s", path)
		}
		out.Write(data)
	}
	return out.String()
}

// Files that are written all the time do not hold a stop for ever. The hub has a late whole version of each, not a mix of
// two, and the files beside them.
func TestSaveAFileThatIsWrittenAllTheTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &hub{perPut: 400 * time.Millisecond}
		s := newSynced(t, h)
		version := func(i int) string { return strings.Repeat(fmt.Sprintf("version %06d\n", i), 2000) }
		s.write(t, "run.state", version(0))
		s.write(t, "log.txt", "line 0\n")
		s.write(t, "notes.md", "notes")
		quit, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			// It grows at its end, as a log does. Written anew each time it would be empty for a moment, and the clock of the disk, which
			// goes on in real time, stands still for many of these pretended moments.
			log, err := os.OpenFile(filepath.Join(s.dir, "log.txt"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Error(err)
				return
			}
			defer log.Close()
			for i := 1; ; i++ {
				select {
				case <-quit:
					return
				case <-time.After(100 * time.Millisecond): // less than one upload takes
				}
				if i%30 == 0 { // as a program saves its state: beside it, then renamed
					s.write(t, "run.tmp~", version(i))
					if err := os.Rename(filepath.Join(s.dir, "run.tmp~"), filepath.Join(s.dir, "run.state")); err != nil {
						t.Error(err)
					}
				}
				if _, err := fmt.Fprintf(log, "line %d\n", i); err != nil {
					t.Error(err)
				}
			}
		}()
		got := s.save(t)
		close(quit)
		<-done
		got.want(t, contract.OffSaved, 0, saveStall, saveStall+10*time.Second)
		text := h.stored(t, "run.state")
		var i int
		if _, err := fmt.Sscanf(text, "version %d", &i); err != nil || text != version(i) || i < 450 {
			t.Errorf("the hub has no late whole version: %d, %d bytes", i, len(text))
		}
		if log := h.stored(t, "log.txt"); !strings.HasPrefix(log, "line 0\nline 1\n") || strings.Count(log, "\n") < 500 {
			t.Errorf("the hub has %d lines of the log", strings.Count(log, "\n"))
		}
		if h.stored(t, "notes.md") != "notes" {
			t.Error("the notes are not there")
		}
	})
}

func (s *synced) writeMany(t *testing.T, n int) {
	for i := range n {
		s.write(t, fmt.Sprintf("data/%02d/%04d.txt", i%40, i), fmt.Sprintf("file %d", i))
	}
}

// 3,000 files over a line that takes minutes for them: Save waits for as long as something gets through.
func TestSaveManyFilesToASlowHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &hub{perPut: 100 * time.Millisecond}
		s := newSynced(t, h)
		s.writeMany(t, 3000)
		s.save(t).want(t, contract.OffSaved, 0, 5*time.Minute, 6*time.Minute)
		for i := range 3000 {
			if got := h.stored(t, fmt.Sprintf("data/%02d/%04d.txt", i%40, i)); got != fmt.Sprintf("file %d", i) {
				t.Fatalf("file %d: %q", i, got)
			}
		}
	})
}

// The file sync and the agent state find by its methods what the client can do: one that the Meter hides is missing on
// every server, and nothing else says so.
func TestAMeterHidesNothing(t *testing.T) {
	client, meter := reflect.TypeFor[*lfsync.HTTPStorage](), reflect.TypeFor[*Meter]()
	for i := range client.NumMethod() {
		name := client.Method(i).Name
		if name == "Guards" || name == "RejectGuard" {
			continue // nobody asks the storage of a server for them
		}
		if name == "LineDied" {
			continue // package node has the client itself for it, from before there is a Meter around it
		}
		if _, ok := meter.MethodByName(name); !ok {
			t.Errorf("a Meter hides %s", name)
		}
	}
}

// A project that the hub has no room for sends nothing at all: the room that is left is for the edits of everybody
// (state.md §2.5).
func TestSaveKeepsTheLastRoomFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &hub{}
		s := newSynced(t, h)
		s.write(t, "site/.git/HEAD", "ref: refs/heads/main")
		s.write(t, "site/notes.md", "notes")
		s.save(t).want(t, contract.OffSaved, 0, 0, 5*time.Second)
		room := int64(10_000)
		h.SetRoom(&room, &room)
		before := h.puts.Load()
		s.write(t, "model/.git/HEAD", "ref: refs/heads/main")
		s.write(t, "model/weights.txt", strings.Repeat("weights ", 2000))
		s.write(t, "site/notes.md", "edited")
		got := s.save(t)
		got.want(t, contract.OffStalled, 2, 2*savePause, 2*savePause)
		for _, name := range got.left.Names {
			if !strings.HasPrefix(name, "demo/model/") {
				t.Errorf("%s is left", name)
			}
		}
		if n := h.puts.Load() - before; n != 1 || h.stored(t, "site/notes.md") != "edited" {
			t.Errorf("%d uploads, and the hub has %q", n, h.stored(t, "site/notes.md"))
		}
	})
}

// Files that change while they are sent go up as they were read, or as they are by then. The round takes minutes here, and
// what is written meanwhile goes up with the next one.
func TestSaveWhatCameDuringALongUpload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &hub{perPut: 100 * time.Millisecond}
		s := newSynced(t, h)
		synctest.Wait() // the sync's first look is over
		s.writeMany(t, 1200)
		h.onPut = func(context.Context) error {
			switch h.puts.Load() {
			case 1:
				for i := range 40 {
					s.write(t, fmt.Sprintf("data/%02d/%04d.txt", i, i), "changed")
				}
			case 1000:
				s.write(t, "late.txt", "late")
			}
			return nil
		}
		s.save(t).want(t, contract.OffSaved, 0, 110*time.Second, 150*time.Second)
		for name, text := range map[string]string{"late.txt": "late", "data/39/0039.txt": "changed", "data/39/1199.txt": "file 1199"} {
			if got := h.stored(t, name); got != text {
				t.Errorf("the hub has %q in %s", got, name)
			}
		}
	})
}

// The hub goes away in the middle: Save says so and calls nothing saved. Once it is back the next Save sends the rest,
// and nothing twice.
func TestSaveWhileTheHubIsAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gone atomic.Bool
		h := &hub{}
		h.onPut = func(context.Context) error {
			if h.puts.Load() > 1500 && gone.Load() {
				return away
			}
			return nil
		}
		gone.Store(true)
		s := newSynced(t, h)
		s.writeMany(t, 3000)
		got := s.save(t)
		got.want(t, Gone, got.left.Files, saveStall, saveStall+10*time.Second)
		if got.left.Files == 0 || got.left.Files > 3000 {
			t.Errorf("%d files left", got.left.Files)
		}
		gone.Store(false)
		before := h.puts.Load()
		s.save(t).want(t, contract.OffSaved, 0, 0, 5*time.Second)
		// The batches that were on their way when the hub went are sent again.
		if n, most := h.puts.Load()-before, int64(1501+contract.UploadConcurrency*contract.BlobBatchMaxCount); n > most {
			t.Errorf("%d uploads for the 1,500 that were left, at most %d", n, most)
		}
		h.stored(t, "data/39/2999.txt")
	})
}

// The hub refuses every upload for good: Save does not wait, and names what is left.
func TestSaveWhatTheHubRefuses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &hub{onPut: func(context.Context) error { return full }}
		s := newSynced(t, h)
		s.write(t, "data/big.bin", "12345")
		s.write(t, "notes.md", "123")
		got := s.save(t)
		got.want(t, contract.OffStalled, 2, savePause, savePause)
		if got.left.Bytes != 8 || !slices.Equal(got.left.Names, []string{"demo/data/big.bin", "demo/notes.md"}) {
			t.Errorf("%+v", got.left)
		}
	})
}

// A large file that changes each time it is sent: Save waits until it rests, and names it when it does not. A small one goes
// up as one whole reading each time (state.md §4.1), so its last one counts.
func TestSaveAFileThatDoesNotRest(t *testing.T) {
	const small, large = 1000, contract.BlobBatchItemMaxBytes/10 + 1 // lines of 10 bytes
	for name, c := range map[string]struct {
		rests time.Duration
		lines int
	}{"for a while": {20 * time.Second, large}, "at all": {time.Hour, large}, "at all, a small one": {time.Hour, small}} {
		bubble(t, name, func(t *testing.T) {
			h := &hub{perPut: time.Second}
			s := newSynced(t, h)
			rests := c.rests
			var n atomic.Int64 // the sync sends several requests at the same time
			end := time.Now().Add(rests)
			version := func() string { return strings.Repeat(fmt.Sprintf("%09d\n", n.Load()), c.lines) }
			h.onPut = func(context.Context) error {
				if time.Now().Before(end) {
					n.Add(1)
					s.write(t, "model.bin", version())
				}
				return nil
			}
			s.write(t, "notes.md", "notes")
			s.write(t, "model.bin", version())
			got := s.save(t)
			if h.stored(t, "notes.md") != "notes" {
				t.Error("the notes are not there")
			}
			if rests < saveStall {
				got.want(t, contract.OffSaved, 0, rests, rests+10*time.Second)
				if h.stored(t, "model.bin") != version() {
					t.Error("the hub does not have the last version")
				}
				return
			}
			if c.lines == small {
				got.want(t, contract.OffSaved, 0, saveStall, saveStall+10*time.Second)
				if text := h.stored(t, "model.bin"); text != strings.Repeat(text[:10], small) {
					t.Error("the hub has a mix of two versions")
				}
				return
			}
			got.want(t, contract.OffStalled, 1, saveStall, saveStall+10*time.Second)
			if !slices.Equal(got.left.Names, []string{"demo/model.bin"}) || got.left.Bytes != int64(10*large) {
				t.Errorf("%+v", got.left)
			}
		})
	}
}

// What never goes up by itself is named at once: a settings file with a key in it, a file that is too large, a name that
// does not sync, a file that nobody may read.
func TestSaveWhatNeverGoesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSynced(t, &hub{})
		s.write(t, "notes.md", "notes")
		s.write(t, ".claude/settings.json", `{"env":{"MY_API_KEY":"sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}}`)
		s.write(t, "big.bin", "")
		s.write(t, `one\two.txt`, "12")
		s.write(t, "secret.txt", "123")
		want := []string{"demo/.claude/settings.json", "demo/big.bin", `demo/one\two.txt`}
		if err := errors.Join(os.Truncate(filepath.Join(s.dir, "big.bin"), contract.MaxFileBytes+1), os.Chmod(filepath.Join(s.dir, "secret.txt"), 0)); err != nil {
			t.Fatal(err)
		}
		if os.Geteuid() != 0 {
			want = append(want, "demo/secret.txt")
		}
		got := s.save(t)
		got.want(t, contract.OffStalled, int64(len(want)), 0, savePause)
		if !slices.Equal(got.left.Names, want) {
			t.Errorf("%q, want %q", got.left.Names, want)
		}
	})
}

// What an upload got through counts once, however often it is tried again, and what another machine sent counts too.
func TestMeter(t *testing.T) {
	h := &hub{}
	h.BatchStorage = fakes.NewBatchStorage(fakes.NewStorage("dev_box", "box", time.Now))
	m := NewMeter(h)
	var c count
	ctx := context.WithValue(t.Context(), countKey{}, &c)
	text := strings.Repeat("x", 1000)
	want := func(bytes, changes int64) {
		t.Helper()
		if c.bytes.Load() != bytes || m.bytes.Load() != bytes || c.changes.Load() != changes {
			t.Errorf("%d bytes of %d, %d changes; want %d bytes, %d changes", c.bytes.Load(), m.bytes.Load(), c.changes.Load(), bytes, changes)
		}
	}
	put := func(open string) error {
		return m.PutBlobs(ctx, []contract.BlobSource{{SHA256: contract.SHA256Hex([]byte(text)), Size: 1000,
			Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(open)), nil }}})
	}
	for range 3 {
		if err := put(text[:400]); !contract.IsCode(err, contract.CodeDigestMismatch) {
			t.Fatal(err)
		}
	}
	want(400, 3)
	if err := put(text); err != nil {
		t.Fatal(err)
	}
	want(1000, 3)
	r, err := m.GetBlob(ctx, contract.SHA256Hex([]byte(text)), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r)
	want(2000, 3)
	if _, err := m.BatchGet(ctx, []string{contract.SHA256Hex([]byte(text))}, func(string, []byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	want(3000, 3)
}
