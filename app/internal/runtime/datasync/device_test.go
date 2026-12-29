package datasync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The data layer as the daemon and the runner have it: a Device on each side with its real records, disk and loop, the router of
// the tests behind the messages of the connection, and a file sync that is a stand-in.

// desk is a computer or a server around a Device.
type desk struct {
	t      *testing.T
	id     string
	kind   contract.DeviceKind
	state  string
	clock  *fakes.Clock
	member *fakes.DataMember
	syncer *deskSyncer
	router *deskRouter
	dev    *Device
	log    *lockedLog
	kept   fakes.Kept

	mu   sync.Mutex
	root string // of the workspace
}

// deskSyncer is the file sync, as far as a Device asks it.
type deskSyncer struct {
	*fakes.Syncer
	mu    sync.Mutex
	entry *contract.DataEntryRef
	used  []string          // the list of a server's projects; nil: it has all of the folder
	left  map[string]string // the rule files that went with their folder, and what they said
	asked []contract.DataStat
	taken []string
	early bool   // the first scan is not through
	look  func() // called when a look asks for that, before it gets the answer
}

func (s *deskSyncer) Told(string, []contract.DataSet) {}
func (s *deskSyncer) DataReady(string) bool {
	early := s.is(nil)
	s.mu.Lock()
	look := s.look
	s.mu.Unlock()
	if look != nil {
		look()
	}
	return !early
}

// is reports whether the first scan is not through, after set.
func (s *deskSyncer) is(early *bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if early != nil {
		s.early = *early
	}
	return s.early
}

func (s *deskSyncer) OwnRule(_, path string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text, ok := s.left[path]
	return []byte(text), ok
}
func (s *deskSyncer) Entry(_, _ string, now contract.DataStat) *contract.DataEntryRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, now)
	return s.entry
}
func (s *deskSyncer) Leaves(string, string, int64) bool { return false }
func (s *deskSyncer) Known(string, string) bool         { return false }
func (s *deskSyncer) Elsewhere(_, path string, dir bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !contract.NewWithin(s.used, false).Has(path, dir)
}
func (s *deskSyncer) Waits(string, string) bool { return false }
func (s *deskSyncer) New(_, path string) bool   { return path != "ml" && path != "app" }
func (s *deskSyncer) TakeBack(_ string, paths []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken = append(s.taken, paths...)
}

// deskRouter carries the messages of a device to the router of the tests, each as it stands on the line.
type deskRouter struct {
	*fakes.Router
	member *fakes.DataMember

	mu   sync.Mutex
	said []contract.DataChange
	hold chan struct{} // a report is answered once this closes; nil: at once
}

func (r *deskRouter) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	line, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	var result any
	switch msg.(type) {
	case *contract.DataSayMsg:
		var m contract.DataSayMsg
		if err := json.Unmarshal(line, &m); err != nil {
			return nil, err
		}
		r.mu.Lock()
		r.said = append(r.said, m.Changes...)
		r.mu.Unlock()
		answers, err := r.member.Say(ctx, m.Changes)
		if err != nil {
			return nil, err
		}
		result = contract.DataSaid{Answers: answers}
	case *contract.DataHoldMsg:
		var m contract.DataHoldMsg
		if err := json.Unmarshal(line, &m); err != nil {
			return nil, err
		}
		if result, err = r.member.Hold(ctx, m.DataHold); err != nil {
			return nil, err
		}
	case *contract.DataReportMsg:
		r.mu.Lock()
		hold := r.hold
		r.mu.Unlock()
		if hold != nil {
			<-hold
		}
		var m contract.DataReportMsg
		return nil, errors.Join(json.Unmarshal(line, &m), r.member.Report(ctx, m.DataReport))
	case *contract.DataMovedMsg:
		var m contract.DataMovedMsg
		return nil, errors.Join(json.Unmarshal(line, &m), r.member.Moved(ctx, m.DataMoved))
	case *contract.DataOnlyMsg:
		result = contract.DataOnly{Files: []contract.DataOnlyFile{{SpaceID: spaceID, Path: "data/run.bin", Size: 9 * mib}}}
	default:
		return nil, errors.New("no message about big files")
	}
	return json.Marshal(result)
}

// ordered brings what the router of the tests orders through Device.Take.
type ordered struct{ d *Device }

func (o ordered) take(m contract.Message) (any, error) {
	a, err := o.d.Take(m)
	if err != nil {
		return nil, err
	}
	return a.(*wsclient.Deferred).Wait(context.Background())
}

func (o ordered) OnTransfer(_ context.Context, t contract.DataTransferOrder) (contract.DataTransferResult, error) {
	r, err := o.take(&contract.DataTransferMsg{DataTransferOrder: t})
	if err != nil {
		return contract.DataTransferResult{}, err
	}
	return r.(contract.DataTransferResult), nil
}

func (o ordered) OnCancel(id string) {
	_, _ = o.take(&contract.DataCancelMsg{DataCancel: contract.DataCancel{TransferID: id}})
}
func (o ordered) OnChanged(c contract.DataChanged) {
	_, _ = o.take(&contract.DataChangedMsg{DataChanged: c})
}

// lockedLog is what a device logs above debug.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// house is a laptop, a server and the router between them.
type house struct {
	t        *testing.T
	clock    *fakes.Clock
	hub      *fakes.DataMoves
	mac, gpu *desk
	line     *memory
}

func newHouse(t *testing.T) *house {
	clock := fakes.NewClock(time.Now().Truncate(time.Second))
	h := &house{t: t, clock: clock, hub: fakes.NewDataMoves(clock), line: &memory{}}
	h.mac, h.gpu = h.desk(macID, contract.DeviceLaptop), h.desk(gpuID, contract.DeviceMachine)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.hub.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return h
}

func (h *house) desk(id string, kind contract.DeviceKind) *desk {
	h.t.Helper()
	dir, err := filepath.EvalSymlinks(h.t.TempDir())
	if err != nil {
		h.t.Fatal(err)
	}
	d := &desk{t: h.t, id: id, kind: kind, state: filepath.Join(dir, "state"), clock: h.clock, root: filepath.Join(dir, "work"), log: &lockedLog{},
		member: h.hub.Member(id, kind, spaceID), syncer: &deskSyncer{Syncer: fakes.NewSyncer()}}
	d.router = &deskRouter{Router: fakes.NewRouter(), member: d.member}
	d.write(".gitignore", "data/\n")
	o := DeviceOptions{Role: kind, StateDir: d.state, Use: func(context.Context, string) ([]contract.DataOpen, error) { return nil, nil }, Clock: h.clock,
		Logger: slog.New(slog.NewTextHandler(d.log, &slog.HandlerOptions{Level: slog.LevelDebug})), Disk: func(string) (int64, int64, error) { return 900 * gib, 1024 * gib, nil }}
	if kind == contract.DeviceLaptop {
		o.Folder = filepath.Join(dir, "bytes")
		o.Reach = func() []contract.DataReach { return []contract.DataReach{{DeviceID: gpuID}} }
		o.Pipe = func(self, _ string, background bool, s contract.DataStore) (Pipe, error) {
			return datapipe.NewPipe(datapipe.PipeOptions{Host: datapipe.Host{Dir: "/nowhere"}, Self: self, Store: s, Background: background,
				Start: func(string, ...string) (io.ReadWriteCloser, error) { return h.line.dial() }}), nil
		}
	} else {
		o.Serve = func(ctx context.Context, self string, s contract.DataStore, transfer func(string) (contract.DataTransfer, bool)) {
			l, err := h.line.listen()
			if err == nil {
				err = (&datapipe.Server{Self: self, Store: s, Transfer: transfer}).Serve(ctx, l)
			}
			if err != nil {
				h.t.Errorf("serve: %v", err)
			}
		}
	}
	d.dev = NewDevice(o)
	h.t.Cleanup(d.stop)
	return d
}

func (d *desk) host() Host {
	return Host{Router: d.router, Syncer: d.syncer, Self: func() string { return d.id }, DeviceName: func() string { return "one" },
		Kind: func(id string) contract.DeviceKind {
			if id == gpuID {
				return contract.DeviceMachine
			}
			return contract.DeviceLaptop
		},
		Spaces: func() []contract.LocalSpace {
			d.mu.Lock()
			defer d.mu.Unlock()
			return []contract.LocalSpace{{SpaceID: spaceID, Path: d.root, Kept: &d.kept}}
		}}
}

func (d *desk) path(rel string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return filepath.Join(d.root, rel)
}

func (d *desk) write(rel, text string) {
	d.t.Helper()
	p, then := d.path(rel), d.clock.Now().Add(-time.Hour)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644), os.Chtimes(p, then, then)); err != nil {
		d.t.Fatal(err)
	}
}

func (d *desk) read(rel string) string {
	b, _ := os.ReadFile(d.path(rel))
	return string(b)
}

// online is a welcome of the router, whose connection then stands.
func (d *desk) online(keeps bool) {
	d.dev.Welcome(contract.DeviceWelcomeMsg{DeviceID: d.id, Data: keeps, Spaces: []contract.Space{{SpaceID: spaceID}}})
	d.member.Connect(ordered{d.dev})
	d.dev.Connected()
}

func (d *desk) stop() {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d.dev.Stop(ctx)
	if ctx.Err() != nil {
		d.t.Error("it did not stop")
	}
}

// until has much patience: a dataset of 300 files waits 300 times for the disk, which took a busy Mac at GitHub over two minutes.
func (h *house) until(what string, fn func() bool) {
	h.t.Helper()
	for end := time.Now().Add(6 * time.Minute); !fn(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			h.t.Fatalf("it never happened: %s\nmac: %s\ngpu: %s", what, h.mac.log, h.gpu.log)
		}
		h.clock.Advance(250 * time.Millisecond)
	}
}

func works(d *desk) func() bool {
	return func() bool { on, known := d.dev.On(); return on && known }
}

// Two devices as the programs have them: a file of the laptop goes to the server, which starts again with its workspace in another
// folder, as a new container does. It looks before it gives anything, and what was in the old folder comes again.
func TestDevices(t *testing.T) {
	h := newHouse(t)
	big, small := noise(1, 9*mib), noise(2, 1000)
	h.mac.write("data/train.bin", big)
	h.mac.write("data/a.idx", small)
	h.mac.syncer.entry = &contract.DataEntryRef{Version: 3, Same: true}
	if on, known := h.mac.dev.On(); on || known {
		t.Error("it knows before the router spoke")
	}
	for _, d := range []*desk{h.gpu, h.mac} {
		d.dev.Start(d.host())
		d.online(true)
	}
	h.until("the server has the files", func() bool {
		return h.gpu.read("data/train.bin") == big && h.gpu.read("data/a.idx") == small
	})
	for _, d := range []*desk{h.mac, h.gpu} {
		h.until("both know that they have it", func() bool { _, ok := d.dev.Has(spaceID, "data/train.bin"); return ok })
		if _, ok := d.dev.Has(spaceID, "data/none"); ok {
			t.Error("it has a file that is nowhere")
		}
	}
	if err := h.gpu.dev.Needed(t.Context(), spaceID, "sub"); err != nil {
		t.Error(err)
	}
	h.mac.router.mu.Lock()
	for _, c := range h.mac.router.said {
		if c.Op == contract.DataPut && (c.Entry == nil || *c.Entry != *h.mac.syncer.entry) {
			t.Errorf("a put does not name the entry: %+v", c)
		}
	}
	h.mac.router.mu.Unlock()
	if i := slices.IndexFunc(h.mac.syncer.asked, func(s contract.DataStat) bool { return s.Size == 9*mib }); i < 0 {
		t.Error("the file sync was not asked with the file as it is")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	h.gpu.dev.Stop(ctx)
	if on, known := h.gpu.dev.On(); on || known {
		t.Error("while it is closed the files have to wait")
	}
	if _, ok := h.gpu.dev.Has(spaceID, "data/train.bin"); !ok {
		t.Error("it forgot what it has")
	}
	h.gpu.mu.Lock()
	h.gpu.root += "2"
	h.gpu.mu.Unlock()
	h.gpu.write(".gitignore", "data/\n")
	h.gpu.dev.Start(h.gpu.host())
	h.until("the new folder has the files", func() bool { return h.gpu.read("data/train.bin") == big && h.gpu.read("data/a.idx") == small })
	if h.mac.read("data/train.bin") != big {
		t.Error("the laptop lost its file")
	}
	for _, d := range []*desk{h.mac, h.gpu} {
		if s := d.log.String(); strings.Contains(s, "train") || strings.Contains(s, d.root) || strings.Contains(s, "level=WARN") {
			t.Errorf("it logs %s", s)
		}
	}
}

// What the daemon and the runner ask before they stop, and the pause: a file that was written a moment ago is told at once, but
// nothing while its workspace is paused, which holds over a new start.
func TestDevicePauseAndLookNow(t *testing.T) {
	h := newHouse(t)
	d := h.gpu
	young := func(rel string) {
		t.Helper()
		d.write(rel, noise(3, 9*mib))
		if now := h.clock.Now(); os.Chtimes(d.path(rel), now, now) != nil {
			t.Fatal(rel)
		}
	}
	said := func() (n int) {
		d.router.mu.Lock()
		defer d.router.mu.Unlock()
		return len(d.router.said)
	}
	if err := d.dev.LookNow(t.Context(), spaceID); err == nil {
		t.Error("it looked before it started")
	}
	young("data/run.bin")
	d.dev.Pause(spaceID)
	for range 2 {
		d.dev.Start(d.host())
		d.online(true)
		h.until("it works", works(d))
		if err := d.dev.LookNow(t.Context(), spaceID); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("a paused workspace: %v", err)
		}
	}
	if said() != 0 {
		t.Error("a paused workspace was told")
	}
	d.dev.Resume(spaceID)
	young("data/run.bin")
	if err := d.dev.LookNow(t.Context(), spaceID); err != nil || said() != 1 {
		t.Errorf("%v, %d changes were told", err, said())
	}
	if o, err := d.dev.Only(t.Context()); err != nil || len(o.Files) != 1 {
		t.Errorf("%v, %v", o, err)
	}
	read := d.dev.Moved() // a stop waits while this grows
	if read < 9*mib {
		t.Errorf("%d bytes were read", read)
	}
	h.mac.dev.Start(h.mac.host())
	h.mac.online(true)
	h.until("the laptop has it", func() bool { return len(h.mac.read("data/run.bin")) == 9*mib })
	if came, went := h.mac.dev.Moved(), d.dev.Moved()-read; came < 9*mib || came > 10*mib || went < 9*mib || went > 10*mib {
		t.Errorf("%d bytes came, %d went", came, went)
	}
	d.online(false)
	if err := d.dev.LookNow(t.Context(), spaceID); err != nil {
		t.Errorf("a router that keeps no big files: %v", err)
	}
	if o, err := d.dev.Only(t.Context()); err != nil || len(o.Files) != 0 {
		t.Errorf("%v, %v", o, err)
	}
}

// A disk that does not answer any more, such as a network drive that is gone, holds up for good whoever asks what a program has open
// there. Small files and a new big one go on, what the status asks is answered at once, and so is a stop: one question hangs, not more.
func TestNobodySaysWhoUsesTheFiles(t *testing.T) {
	h := newHouse(t)
	d := h.mac
	var asked atomic.Int32
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	d.dev.o.Use = inuse.Within(50*time.Millisecond, func(context.Context, string) ([]contract.DataOpen, error) {
		asked.Add(1)
		<-never
		return nil, nil
	})
	host := d.host()
	st := fakes.NewStorage(macID, "one", nil)
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: macID, Kind: d.kind, Spaces: []contract.Space{{SpaceID: spaceID}}})
	files, err := lfsync.NewWithOptions(contract.SyncDeps{Storage: st, Router: router, Clock: contract.SystemClock, Role: d.kind, StateDir: d.state,
		Settings: func() contract.Settings { return contract.Settings{} }, Spaces: host.Spaces, Data: d.dev}, lfsync.Options{NoWatcher: true})
	if err != nil {
		t.Fatal(err)
	}
	host.Syncer = files
	small := func(rel string) {
		t.Helper()
		d.write(rel, "small")
		if err := files.Rescan(t.Context(), spaceID); err != nil {
			t.Fatal(err)
		}
		if _, ok := st.Entry(spaceID, rel); !ok {
			t.Errorf("%s did not go", rel)
		}
	}
	if err := files.Start(t.Context(), host.Spaces(), contract.PathProfile{}); err != nil {
		t.Fatal(err)
	}
	h.gpu.dev.Start(h.gpu.host())
	h.gpu.online(true)
	d.dev.Start(host)
	d.online(true)
	h.until("it works", works(d))
	small("src/before.txt")
	d.write("data/a.bin", noise(8, 3*mib))
	d.dev.Changed(spaceID, []string{"data/a.bin"})
	h.until("a new big file is on the server", func() bool { return h.gpu.read("data/a.bin") == d.read("data/a.bin") })
	if asked.Load() == 0 {
		t.Fatal("nobody asked")
	}
	small("src/after.txt")

	// The server's next version would take the place of a file here, so that one waits: whoever has it open could write into nothing.
	h.gpu.write("data/a.bin", noise(9, 3*mib))
	h.gpu.dev.Changed(spaceID, []string{"data/a.bin"})
	h.until("it came", func() bool { return strings.Contains(d.log.String(), "a big file waits for its place") })
	if d.read("data/a.bin") == h.gpu.read("data/a.bin") {
		t.Error("it is in its place")
	}

	began := time.Now()
	d.dev.On()
	d.dev.Has(spaceID, "data/a.bin")
	d.dev.Moving(spaceID)
	d.dev.Warnings()
	d.write("data/b.bin", noise(10, 3*mib))
	d.dev.Changed(spaceID, []string{"data/b.bin"})
	d.stop()
	if err := files.Stop(t.Context()); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the status and the stop took %s", took)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("%d questions hang", n)
	}
}

// The usual small dataset, 300 pictures of 100 KB: it goes as one version, in one transfer and not in 300, one after another.
func TestThreeHundredPictures(t *testing.T) {
	h := newHouse(t)
	for i := range 300 {
		h.mac.write(fmt.Sprintf("data/%03d.jpg", i), noise(uint64(i), 100_000))
	}
	h.gpu.dev.Start(h.gpu.host())
	h.gpu.online(true)
	h.until("the server works", works(h.gpu))
	began := time.Now()
	h.mac.dev.Start(h.mac.host())
	h.mac.online(true)
	h.until("the server has them", func() bool { return len(h.gpu.read("data/299.jpg")) == 100_000 })
	t.Logf("%v", time.Since(began))
	h.mac.router.mu.Lock()
	defer h.mac.router.mu.Unlock()
	if n := len(h.mac.router.said); n != 1 {
		t.Errorf("%d versions", n)
	}
}

// The owner names a file of a pack in .lunafoldignore: it stays on the computer, the server moves its copy to the trash, and the
// other files of the folder go on.
func TestLeftOutOfAPackLater(t *testing.T) {
	h := newHouse(t)
	for i := range contract.DataPackMinFiles + 1 {
		h.mac.write(fmt.Sprintf("data/%03d.txt", i), "text")
	}
	h.mac.write("data/plan.txt", "private")
	for _, d := range []*desk{h.gpu, h.mac} {
		d.dev.Start(d.host())
		d.online(true)
	}
	h.until("the server has it", func() bool { return h.gpu.read("data/plan.txt") == "private" && h.gpu.read("data/000.txt") == "text" })
	h.gpu.write(".lunafoldignore", "plan.txt\n") // the file sync brings it, and here before the new version
	h.gpu.dev.Changed(spaceID, []string{".lunafoldignore"})
	h.mac.write(".lunafoldignore", "plan.txt\n")
	h.mac.write("data/001.txt", "changed")
	h.mac.dev.Changed(spaceID, []string{".lunafoldignore", "data/001.txt"})
	h.until("the server has the change and not the file", func() bool {
		return h.gpu.read("data/001.txt") == "changed" && h.gpu.read("data/plan.txt") == ""
	})
	if h.mac.read("data/plan.txt") != "private" {
		t.Error("the computer lost it")
	}
}

// The owner adds one file of an ignored data folder to git by force (git add -f): it stays with its folder, which goes on, to a
// server that has it before and to one that does not.
func TestOneFileOfAPackInGit(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprintf("the server has the folder %v", before), func(t *testing.T) {
			h := newHouse(t)
			git := func(d *desk, args ...string) {
				t.Helper()
				c := exec.Command("git", append([]string{"-C", d.root}, args...)...)
				c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
				if out, err := c.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				d.dev.Changed(spaceID, []string{".git/index"})
			}
			git(h.mac, "init", "-q")
			for i := range contract.DataPackMinFiles + 1 {
				h.mac.write(fmt.Sprintf("data/%03d.txt", i), "text")
			}
			git(h.mac, "add", ".gitignore")
			start := func(d *desk) { d.dev.Start(d.host()); d.online(true) }
			start(h.mac)
			if before {
				start(h.gpu)
				h.until("the server has it", func() bool { return h.gpu.read("data/003.txt") == "text" })
			} else {
				h.until("the router knows it", func() bool { return h.hub.Hub.Holders(spaceID, "data")[macID] == 1 })
			}
			git(h.mac, "add", "-f", "data/003.txt")
			if !before {
				start(h.gpu)
			}
			h.mac.write("data/001.txt", "changed")
			h.mac.write("data/003.txt", "changed too")
			h.mac.dev.Changed(spaceID, []string{"data/001.txt", "data/003.txt"})
			h.until("the server has both changes", func() bool {
				return h.gpu.read("data/001.txt") == "changed" && h.gpu.read("data/003.txt") == "changed too" && h.gpu.read("data/004.txt") == "text"
			})
		})
	}
}

// What stays here is named with its reason, and no more once it can travel.
func TestDeviceNamesWhatStays(t *testing.T) {
	h := newHouse(t)
	d := h.mac
	long := "data/" + strings.Repeat("n", contract.SegmentMaxBytes+1)
	if err := os.MkdirAll(d.path("data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Create(d.path(long)); err != nil {
		long = "" // this disk takes no such name
	} else {
		f.Close()
	}
	d.write("data/app.db", noise(4, 1000))
	d.write("data/app.db-wal", noise(5, 1000))
	d.write("data/shut.bin", noise(6, 1000))
	d.write("data/pg/PG_VERSION", "17\n")
	d.write("data/pg/base/1/1259", noise(7, 1000))
	if err := os.Chmod(d.path("data/shut.bin"), 0); err != nil {
		t.Fatal(err)
	}
	d.dev.Start(d.host())
	d.online(true)
	named := func() map[string]string {
		out := map[string]string{}
		for _, w := range d.dev.Warnings() {
			if w.Code != contract.WarnInvalidName || w.Details["spaceId"] != spaceID {
				t.Errorf("%+v", w)
			}
			out[w.Details["path"].(string)] = w.Details["rule"].(string)
		}
		return out
	}
	want := map[string]string{"data/app.db": "database_open", "data/shut.bin": "unreadable", "data/pg": "database"}
	if long != "" {
		want[long] = "segmentMaxBytes"
	}
	if os.Getuid() == 0 || runtime.GOOS == "windows" { // no mode closes it to them
		delete(want, "data/shut.bin")
	}
	h.until("they are named", func() bool { return maps.Equal(named(), want) })
	if err := errors.Join(os.Remove(d.path("data/app.db-wal")), os.Chmod(d.path("data/shut.bin"), 0o600)); err != nil {
		t.Fatal(err)
	}
	d.dev.Changed(spaceID, []string{"data/app.db-wal", "data/shut.bin"})
	delete(want, "data/app.db")
	delete(want, "data/shut.bin")
	h.until("the others are not", func() bool { return maps.Equal(named(), want) })
}

// A router that keeps no big files, or that none has spoken for yet: nothing is opened, and no folder is made.
func TestDeviceKnowsTheProjectsOfAServer(t *testing.T) {
	h := newHouse(t)
	h.gpu.syncer.used, h.gpu.syncer.left = []string{"api"}, map[string]string{"api/.lunafoldignore": "scratch/\n"}
	model := noise(1, 5*mib)
	h.mac.write("api/data/model.bin", model)
	h.gpu.write("lib/data/own.bin", noise(2, 5*mib))
	h.gpu.write("api/scratch/own.pt", noise(3, 5*mib))
	for _, d := range []*desk{h.gpu, h.mac} {
		d.dev.Start(d.host())
		d.online(true)
	}
	h.until("the server has the model", func() bool { return h.gpu.read("api/data/model.bin") == model })
	if err := os.Rename(h.mac.path("api"), h.mac.path("shop")); err != nil {
		t.Fatal(err)
	}
	h.mac.dev.Changed(spaceID, nil)
	h.until("the server's copy went", func() bool { return h.gpu.read("api/data/model.bin") == "" })
	h.gpu.syncer.mu.Lock()
	h.gpu.syncer.used = []string{"shop"} // a job there
	h.gpu.syncer.mu.Unlock()
	h.gpu.dev.Changed(spaceID, nil)
	h.until("the server has the model again", func() bool { return h.gpu.read("shop/data/model.bin") == model })
	h.gpu.router.mu.Lock()
	defer h.gpu.router.mu.Unlock()
	dropped := map[string]bool{}
	for _, c := range h.gpu.router.said {
		if dropped[c.Path] = true; c.Op != contract.DataDrop {
			t.Errorf("the server says %s %s", c.Op, c.Path)
		}
	}
	if delete(dropped, "api/data/model.bin"); len(dropped) != 1 || !dropped["shop/data/model.bin"] {
		t.Errorf("the server dropped %v", dropped)
	}
}

func TestDeviceWithoutBigFiles(t *testing.T) {
	h := newHouse(t)
	d := h.mac
	nothing := func(what string) {
		t.Helper()
		time.Sleep(50 * time.Millisecond)
		for _, p := range []string{d.state, d.dev.o.Folder} {
			if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: %s is there: %v", what, p, err)
			}
		}
		if err := d.dev.Needed(t.Context(), spaceID, ""); err != nil || d.dev.Coming(spaceID, "") != nil {
			t.Errorf("%s: a session waits: %v", what, err)
		}
		if _, err := (ordered{d.dev}).OnTransfer(t.Context(), contract.DataTransferOrder{}); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("%s: it takes a transfer: %v", what, err)
		}
		if _, err := d.dev.Release(t.Context(), spaceID, "a", 0); !contract.IsCode(err, contract.CodeLocked) {
			t.Errorf("%s: it lets go: %v", what, err)
		}
		d.dev.Scanned(spaceID)
		d.dev.Changed(spaceID, nil)
		d.dev.Sleeping()
		d.dev.Woke()
	}
	d.dev.Start(d.host())
	nothing("before the welcome")
	d.online(false)
	nothing("with an old router")
	if on, known := d.dev.On(); on || !known {
		t.Errorf("on %v, known %v", on, known)
	}
	d.online(true) // it was updated
	h.until("it works", works(d))
	d.online(false) // and went back
	if on, known := d.dev.On(); on || !known {
		t.Errorf("on %v, known %v", on, known)
	}
}

// Records that do not open: one line says so, without a path, and a session waits for nothing. It works once they can be opened.
func TestDeviceWithBrokenRecords(t *testing.T) {
	h := newHouse(t)
	d := h.gpu
	db := filepath.Join(d.state, "data", "disk.db")
	if err := errors.Join(os.MkdirAll(filepath.Dir(db), 0o700), os.WriteFile(db, bytes.Repeat([]byte("no database "), 9000), 0o600)); err != nil {
		t.Fatal(err)
	}
	d.dev.Start(d.host())
	d.online(true)
	lines := func() int { return strings.Count(d.log.String(), "level=WARN") }
	h.until("it says why", func() bool { return lines() > 0 })
	if err := d.dev.Needed(t.Context(), spaceID, ""); err != nil {
		t.Errorf("a session waits: %v", err)
	}
	if on, known := d.dev.On(); on || known {
		t.Errorf("on %v, known %v: the files have to wait", on, known)
	}
	for range 100 { // some more tries
		h.clock.Advance(time.Minute)
		time.Sleep(time.Millisecond)
	}
	if n, s := lines(), d.log.String(); n != 1 || strings.Contains(s, d.state) {
		t.Errorf("%d lines:\n%s", n, s)
	}
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	h.until("it works", works(d))
}

// The list of the big files is broken: new records begin at once, and one line says so, without a path.
func TestDeviceBeginsNewRecords(t *testing.T) {
	h := newHouse(t)
	d := h.gpu
	db := filepath.Join(d.state, "data.db")
	if err := errors.Join(os.MkdirAll(d.state, 0o700), os.WriteFile(db, bytes.Repeat([]byte("no database "), 9000), 0o600)); err != nil {
		t.Fatal(err)
	}
	d.dev.Start(d.host())
	d.online(true)
	h.until("it works", works(d))
	if s := d.log.String(); strings.Count(s, "level=WARN") != 1 || !strings.Contains(s, "data.db.broken") || strings.Contains(s, d.state) {
		t.Errorf("the log:\n%s", s)
	}
}

// A laptop whose file sync cannot say which rules are its own takes no big file: a server could change them.
func TestALaptopNeedsItsOwnRules(t *testing.T) {
	h := newHouse(t)
	host := h.mac.host()
	host.Syncer = fakes.NewSyncer()
	h.mac.dev.Start(host)
	h.mac.online(true)
	h.until("it says why", func() bool { return strings.Contains(h.mac.log.String(), "not_supported") })
	if _, err := os.Lstat(h.mac.state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("it opened something: %v", err)
	}
}

// A workspace whose folder is away, as on a disk that is not plugged in: nothing of it is deleted anywhere.
func TestDeviceWhileTheFolderIsAway(t *testing.T) {
	h := newHouse(t)
	h.mac.write("data/a.bin", noise(5, 100_000))
	for _, d := range []*desk{h.gpu, h.mac} {
		d.dev.Start(d.host())
		d.online(true)
	}
	h.until("both have it", func() bool {
		return h.gpu.read("data/a.bin") != "" && len(h.hub.Hub.Holders(spaceID, "data/a.bin")) == 2
	})
	away := h.mac.path("") + "-away"
	if err := os.Rename(h.mac.path(""), away); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		h.mac.dev.Scanned(spaceID)
		h.clock.Advance(time.Minute)
		time.Sleep(time.Millisecond)
	}
	if set, ok := h.hub.Hub.Get(spaceID, "data/a.bin"); !ok || set.DeletedAt != nil || h.gpu.read("data/a.bin") == "" {
		t.Errorf("it is gone: %+v", set)
	}
	if err := os.Rename(away, h.mac.path("")); err != nil {
		t.Fatal(err)
	}
	h.mac.write("data/b.bin", noise(6, 1000))
	h.until("it goes on", func() bool { return h.gpu.read("data/b.bin") != "" })
}

// A key is tried as soon as its server is online: the server's end of the pipe is there before the file sync and the records are.
func TestTheDoorOpensFirst(t *testing.T) {
	h := newHouse(t)
	h.gpu.online(true)
	ask := func(want contract.ErrorCode) {
		t.Helper()
		h.until("somebody answers", func() bool {
			c, err := h.line.dial()
			if err != nil {
				return false
			}
			c.Close()
			return true
		})
		_, err := door{h.gpu.dev}.Sink(t.Context(), contract.DataTransfer{})
		_, err2 := door{h.gpu.dev}.Source(t.Context(), contract.DataTransfer{})
		if !contract.IsCode(err, want) || !contract.IsCode(err2, want) {
			t.Errorf("%v, %v", err, err2)
		}
	}
	ask(contract.CodeUnavailable)
	h.line.mu.Lock()
	first := h.line.accept
	h.line.mu.Unlock()
	h.gpu.dev.Start(h.gpu.host())
	h.until("it works", works(h.gpu))
	h.line.mu.Lock()
	if h.line.accept != first {
		t.Error("it closed in between")
	}
	h.line.mu.Unlock()
	h.gpu.stop()
	if c, err := h.line.dial(); err == nil {
		c.Close()
		t.Error("it is still open")
	}
	h.gpu.dev.Start(h.gpu.host())
	ask(contract.CodeUnavailable)
}

// Nothing is taken for data before the file sync has been through the workspace: a project's git index may not be here yet.
func TestDeviceWaitsForTheFirstScan(t *testing.T) {
	h := newHouse(t)
	early, through := true, false
	h.mac.syncer.is(&early)
	h.mac.write("data/a.bin", noise(9, 1000))
	h.mac.dev.Start(h.mac.host())
	h.mac.online(true)
	h.until("it works", works(h.mac))
	for range 2000 { // more than eight minutes, of which a file has to stand still for two
		h.clock.Advance(250 * time.Millisecond)
		time.Sleep(time.Millisecond)
	}
	if _, ok := h.hub.Hub.Get(spaceID, "data/a.bin"); ok {
		t.Error("it said a file before the scan")
	}
	h.mac.syncer.is(&through)
	h.mac.dev.Scanned(spaceID)
	h.until("the router knows it", func() bool { _, ok := h.hub.Hub.Get(spaceID, "data/a.bin"); return ok })
}

// A scan that ends while the first look asks for it is heard: the next look comes at once, and not after the minute of a look that failed.
func TestDeviceHearsAScanDuringItsFirstLook(t *testing.T) {
	early, through := true, false
	for range 25 { // of two that begin in one moment
		h := newHouse(t)
		d := h.mac
		d.syncer.is(&early)
		var looks atomic.Int32
		d.syncer.look = func() {
			if looks.Add(1) == 1 {
				d.syncer.is(&through)
				d.dev.Scanned(spaceID)
			}
		}
		d.dev.Start(d.host())
		d.online(true)
		h.until("it looks", func() bool { return looks.Load() > 0 })
		for end := time.Now().Add(time.Minute); looks.Load() < 2; time.Sleep(time.Millisecond) { // its clock stands still
			if time.Now().After(end) {
				t.Fatal("the word of the scan was lost")
			}
		}
		d.stop()
	}
}

// A workspace that is not here any more is forgotten. Its files stay.
func TestDeviceForgetsAWorkspace(t *testing.T) {
	h := newHouse(t)
	d := h.gpu
	d.write("data/a.bin", noise(10, 1000))
	d.dev.Start(d.host())
	d.online(true)
	h.until("it has the file", func() bool { _, ok := d.dev.Has(spaceID, "data/a.bin"); return ok })
	d.online(true)
	time.Sleep(20 * time.Millisecond)
	if _, ok := d.dev.Has(spaceID, "data/a.bin"); !ok {
		t.Fatal("it forgot a workspace that it has")
	}
	d.dev.Welcome(contract.DeviceWelcomeMsg{DeviceID: d.id, Data: true})
	h.until("it forgot it", func() bool { _, ok := d.dev.Has(spaceID, "data/a.bin"); return !ok })
	if d.read("data/a.bin") == "" {
		t.Error("the file is gone")
	}
}

// A computer has the ordinary file from which a big one came, and no records. It says so once, however often it looks, and gets the
// newest one as soon as somebody gives it, without a conflict copy.
func TestAnOlderFileIsSaidOnce(t *testing.T) {
	h := newHouse(t)
	one, two := noise(11, 2000), noise(12, 3000)
	h.hub.Hub.Index(spaceID, "data/a.bin", 3) // an ordinary file once, which this computer has as it was
	h.mac.syncer.entry = &contract.DataEntryRef{Version: 3, Same: true}
	h.mac.write("data/a.bin", one)
	for _, d := range []*desk{h.gpu, h.mac} {
		d.dev.Start(d.host())
		d.online(true)
	}
	h.until("both have the first", func() bool { return h.gpu.read("data/a.bin") == one })
	h.mac.write("data/a.bin", two)
	h.mac.dev.Scanned(spaceID)
	h.until("both have the second", func() bool {
		held := h.hub.Hub.Holders(spaceID, "data/a.bin")
		return h.gpu.read("data/a.bin") == two && held[gpuID] == 2 && held[macID] == 2
	})
	h.mac.member.Disconnect()
	h.gpu.member.Disconnect()
	h.gpu.dev.Disconnected()
	h.mac.stop()
	if err := errors.Join(os.RemoveAll(h.mac.state), os.RemoveAll(h.mac.dev.o.Folder)); err != nil {
		t.Fatal(err)
	}
	h.mac.write("data/a.bin", one)
	said := func() (n int) {
		h.mac.router.mu.Lock()
		defer h.mac.router.mu.Unlock()
		for _, c := range h.mac.router.said {
			if c.Op == contract.DataPut {
				n++
			}
		}
		return n
	}
	before := said()
	h.mac.dev.Start(h.mac.host())
	h.mac.online(true)
	h.until("it says its file", func() bool { return said() > before })
	for range 100 {
		h.mac.dev.Scanned(spaceID)
		h.clock.Advance(10 * time.Second)
		time.Sleep(2 * time.Millisecond)
	}
	if n := said() - before; n != 1 {
		t.Errorf("it said it %d times", n)
	}
	if h.mac.read("data/a.bin") != one {
		t.Error("it lost its file")
	}
	h.gpu.online(true)
	h.until("it has the newest", func() bool { return h.mac.read("data/a.bin") == two })
	all, err := os.ReadDir(h.mac.path("data"))
	if err != nil || len(all) != 1 {
		t.Errorf("%d files: %v", len(all), err)
	}
}

// Fifty starts and stops, some of them at once and some in the middle of the start, leave nothing behind.
func TestDeviceStartsAndStops(t *testing.T) {
	h := newHouse(t)
	h.mac.write("data/a.bin", noise(7, 1000))
	for _, d := range []*desk{h.gpu, h.mac} {
		d.online(true)
		d.stop()
	}
	before := runtime.NumGoroutine()
	for i := range 50 {
		for _, d := range []*desk{h.gpu, h.mac} {
			d.dev.Start(d.host())
		}
		if i%3 == 0 {
			h.until("they work", func() bool { return works(h.mac)() && works(h.gpu)() })
		}
		if i%7 == 0 {
			h.mac.dev.Start(h.mac.host()) // once more without a stop
		}
		for _, d := range []*desk{h.gpu, h.mac} {
			d.stop()
		}
	}
	for end := time.Now().Add(20 * time.Second); runtime.NumGoroutine() > before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			all := make([]byte, 1<<20)
			t.Fatalf("%d goroutines, %d before\n%s", runtime.NumGoroutine(), before, all[:runtime.Stack(all, true)])
		}
	}
}

// A stop in the middle of a transfer waits for nothing, and what came is there afterwards.
func TestDeviceStopsInTheMiddle(t *testing.T) {
	h := newHouse(t)
	h.mac.write("data/a.bin", noise(8, 40*mib))
	var once sync.Once
	came := make(chan struct{})
	serve := h.gpu.dev.o.Serve
	h.gpu.dev.o.Serve = func(ctx context.Context, self string, s contract.DataStore, transfer func(string) (contract.DataTransfer, bool)) {
		serve(ctx, self, slowly{s, func() { once.Do(func() { close(came) }) }}, transfer)
	}
	for _, d := range []*desk{h.gpu, h.mac} {
		d.dev.Start(d.host())
		d.online(true)
	}
	h.until("some of it came", func() bool {
		select {
		case <-came:
			return true
		default:
			return false
		}
	})
	began := time.Now()
	var both sync.WaitGroup
	for _, d := range []*desk{h.gpu, h.mac} {
		both.Go(d.stop)
	}
	both.Wait()
	if took := time.Since(began); took > contract.SleepFlushBudgetMs*time.Millisecond/4 {
		t.Errorf("it took %s", took)
	}
	if h.gpu.read("data/a.bin") != "" {
		t.Error("it is in the project already")
	}
	h.gpu.dev.o.Serve = serve
	for _, d := range []*desk{h.gpu, h.mac} {
		d.dev.Start(d.host())
	}
	want := h.mac.read("data/a.bin") // once: each step of the clock that reads it takes long on a busy machine
	h.until("it came", func() bool { return h.gpu.read("data/a.bin") == want })
}

// slowly tells of each piece that came, and takes its time for it.
type slowly struct {
	contract.DataStore
	taken func()
}

func (s slowly) Sink(ctx context.Context, t contract.DataTransfer) (contract.DataSink, error) {
	k, err := s.DataStore.Sink(ctx, t)
	return slowSink{k, s.taken}, err
}

type slowSink struct {
	contract.DataSink
	taken func()
}

func (k slowSink) Take(ctx context.Context, piece []byte) error {
	err := k.DataSink.Take(ctx, piece)
	k.taken()
	select {
	case <-ctx.Done():
	case <-time.After(200 * time.Millisecond):
	}
	return err
}

// An order that comes while a report waits for its answer waits too, but not whoever brings it: the answer comes the same way.
func TestAnOrderNeverHoldsUpAnAnswer(t *testing.T) {
	h := newHouse(t)
	d := h.gpu
	d.router.hold = make(chan struct{})
	d.dev.Start(d.host())
	d.online(true)
	h.until("it works", works(d))
	d.member.Disconnect() // the orders of this test only
	loop, _ := d.dev.works()
	h.until("a report is on its way", func() bool {
		if loop.reporting.TryLock() {
			loop.reporting.Unlock()
			return false
		}
		return true
	})
	set := contract.DataSet{SpaceID: spaceID, Path: "data/x", Kind: contract.DataFileSet, Version: 1, ManifestID: contract.SHA256Hex(nil), Size: 5, Files: 1,
		Origin: macID, Home: macID, ChangedAt: 1, GoneIn: 1}
	a, err := d.dev.Take(&contract.DataTransferMsg{DataTransferOrder: contract.DataTransferOrder{Transfer: contract.DataTransfer{TransferID: "one", Set: set, From: macID, To: gpuID}}})
	b, berr := d.dev.Take(&contract.DataCancelMsg{DataCancel: contract.DataCancel{TransferID: "one"}})
	if err != nil || berr != nil {
		t.Fatal(err, berr)
	}
	select {
	case <-a.(*wsclient.Deferred).Done():
		t.Error("it answered in the middle of a report")
	case <-time.After(50 * time.Millisecond):
	}
	close(d.router.hold)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := a.(*wsclient.Deferred).Wait(ctx); err != nil {
		t.Error(err)
	}
	if _, err := b.(*wsclient.Deferred).Wait(ctx); err != nil {
		t.Error(err)
	}
	if _, ok := loop.Lookup("one"); ok {
		t.Error("the cancel came before its order")
	}
}

// What works in a project, by the folder that its session has.
func TestDeviceNamesTheProjects(t *testing.T) {
	h := newHouse(t)
	d := h.mac
	d.write("one/.git/HEAD", "ref: refs/heads/main\n")
	d.write("one/src/a", "a")
	d.dev.o.Working = func() []contract.DataProject {
		return []contract.DataProject{{SpaceID: spaceID, Root: "one/src"}, {SpaceID: spaceID, Root: "gone"}, {SpaceID: spaceID, Root: "one"}, {SpaceID: "spc_other", Root: "x"}}
	}
	want := []contract.DataProject{{SpaceID: spaceID, Root: "gone"}, {SpaceID: spaceID, Root: "one"}, {SpaceID: "spc_other", Root: "x"}}
	if got := d.dev.busy(d.host()); !slices.Equal(got, want) {
		t.Errorf("busy %+v", got)
	}
}
