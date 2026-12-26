package agentstate_test

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// The first copy of a setup can wait, everything else goes up from the last part of the router's room and of its day
// (state.md §2.5).

// lastPart is a device's storage client on a router that keeps what is left for uploads that cannot wait. room is what
// it has for the others, nil when it is an older one that refuses without a word; until, when set, is the end of a day
// whose part for them is used up. asked counts the requests that can wait, contents what their checks asked for, now the
// requests that cannot. With told it tells its room in the answer to a check only, as the real one does.
type lastPart struct {
	*fakes.Storage
	w                    *world
	room                 *int64
	until                time.Time
	asked, contents, now int
	told                 bool
	last                 *int64
}

func (s *lastPart) note(ctx context.Context) (now bool) {
	if now = contract.UploadNow(ctx); now {
		s.now++
	} else {
		s.asked++
	}
	return now
}

func (s *lastPart) Room(now bool) (int64, bool) {
	room := s.room
	if s.told {
		room = s.last
	}
	if room == nil || now {
		return 0, false
	}
	return *room, true
}

func (s *lastPart) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	if !s.note(ctx) {
		s.contents += len(hashes)
	}
	s.last = bytesOf(*cmp.Or(s.room, bytesOf(0)))
	return s.Storage.MissingBlobs(ctx, hashes)
}

func (s *lastPart) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	if !s.note(ctx) {
		if left := s.until.Sub(s.w.clock.Now()); left > 0 {
			err := contract.NewError(contract.CodePlatformQuotaExceeded, "the free day is used up")
			err.RetryAfterMs = left.Milliseconds()
			return err
		}
		if s.room == nil || *s.room < blobs[0].Size {
			return noRoom()
		}
	}
	return s.Storage.PutBlobs(ctx, blobs)
}

func bytesOf(n int64) *int64 { return &n }

// setupLaptop has a session at epoch 1 and a setup of two files; the router has none of it.
func (w *world) setupLaptop(t *testing.T, room *int64) (*device, *lastPart) {
	t.Helper()
	st := &lastPart{Storage: w.storage.As(laptopID, "MacBook"), w: w, room: room}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st })
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))
	lap.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n", "skills/big/data.txt": strings.Repeat("a skill ", 500)})
	return lap, st
}

// waits checks that the setup waits for that and nothing else does: no error, and the session is stored.
func (d *device) waits(t *testing.T, why contract.WaitReason) *contract.SyncWaiting {
	t.Helper()
	d.run(t)
	d.holds(t)
	st := d.s.Status()[0]
	if st.LastError != nil || st.Waiting == nil || st.Waiting.For != why || st.PendingUploads != st.Waiting.Files {
		t.Fatalf("status while the setup waits: %+v, waiting %+v", st, st.Waiting)
	}
	if left := d.w.storedUnder(t, "config/"); len(left) != 0 {
		t.Fatalf("a part of the setup is stored: %v", left)
	}
	return st.Waiting
}

func (d *device) setupThere(t *testing.T) {
	t.Helper()
	d.w.clock.Advance(debounce)
	if d.run(t); d.s.Status()[0].Waiting != nil {
		t.Fatalf("still waits: %+v", d.s.Status()[0].Waiting)
	}
	d.w.checkStored(t, map[string]string{"CLAUDE.md": "be brief\n", "skills/big/data.txt": strings.Repeat("a skill ", 500)})
}

func TestTheFirstCopyOfASetupWaitsForRoom(t *testing.T) {
	for name, room := range map[string]*int64{"a router that tells its room": bytesOf(1000), "an older one": nil} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap, st := w.setupLaptop(t, room)
			got := lap.waits(t, contract.WaitForRoom)
			if got.Until != nil || got.Files < 2 || got.Bytes < 4009 {
				t.Fatalf("what waits: %+v", got)
			}
			st.asked, st.contents = 0, 0
			for i := range 120 { // an hour of work
				if i%20 == 0 {
					lap.appendTranscript(t, reply(t, string(rune('a'+i/20)), string(rune('a'+i/20)), lap.space, i+2, text("a line")))
				}
				w.clock.Advance(30 * time.Second)
				lap.waits(t, contract.WaitForRoom)
			}
			if st.asked < 5 || st.asked > 12 || room != nil && st.asked > 6 { // an older router answers the put, not the check
				t.Fatalf("%d requests for the setup in an hour without room", st.asked)
			}
			if room != nil && st.contents != st.asked {
				t.Fatalf("%d checks asked for %d contents: one is enough to hear the room", st.asked, st.contents)
			}
			if st.now == 0 {
				t.Fatal("the session did not say that it cannot wait")
			}

			st.room = bytesOf(1 << 20)
			if room == nil {
				w.clock.Advance(contract.UploadHoldRetryMs * time.Millisecond)
			}
			lap.setupThere(t)

			// From now on a change to it cannot wait, also after a start.
			for _, v := range []string{"be very brief\n", "say nothing\n"} {
				st.room, st.asked = bytesOf(0), 0
				lap.writeConfig(t, map[string]string{"CLAUDE.md": v})
				w.clock.Advance(time.Hour)
				lap.run(t)
				if got, _ := w.stored(t, "config/CLAUDE.md"); got != v || st.asked != 0 {
					t.Fatalf("stored: %q, %d requests that can wait", got, st.asked)
				}
				lap.restart(t)
			}
		})
	}
}

// A new storage of the router changes its budget: a setup that waits, on a device with nothing else to send, goes then
// and not at the end of uploadHoldRetryMs.
func TestAWaitingSetupGoesWithANewStorage(t *testing.T) {
	w := newWorld()
	st := &lastPart{Storage: w.storage.As(laptopID, "MacBook"), w: w, room: bytesOf(0), told: true}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st })
	budget := func(n int64) {
		lap.deps.Router.(*fakes.Router).SetWelcome(contract.DeviceWelcomeMsg{DeviceID: laptopID, DeviceName: "MacBook", Kind: contract.DeviceLaptop,
			Settings: contract.Settings{StorageBudgetBytes: n}})
	}
	budget(1000)
	lap.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n"})
	lap.run(t)
	if lap.s.Status()[0].Waiting == nil {
		t.Fatal("the setup does not wait")
	}
	st.room = bytesOf(1 << 20)
	budget(1 << 30)
	w.clock.Advance(5 * time.Second)
	lap.run(t)
	if w := lap.s.Status()[0].Waiting; w != nil {
		t.Fatalf("still waits after a new storage: %+v", w)
	}
}

// What of a session did not go up is in its registration, also after a start, until it is up (stream.md §7.5).
func TestARegistrationSaysWhatIsOnlyHere(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	behind := func(want bool) {
		t.Helper()
		regs, err := lap.s.Registrations(context.Background())
		if err != nil || len(regs) != 1 || regs[0].Behind != want {
			t.Fatalf("the registrations: %+v, %v; want behind %v", regs, err, want)
		}
	}
	flush := func(want contract.ErrorCode) {
		t.Helper()
		if _, err := lap.s.FlushSession(context.Background(), sid, 1); contract.CodeOf(err) != want {
			t.Fatalf("the flush: %v, want %q", err, want)
		}
	}
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))
	flush("")
	behind(false)
	lap.appendTranscript(t, reply(t, "a1", "a1", lap.space, 2, text("the last words")))
	lap.blobs.Storage.(*fakes.Storage).FailNext("PutBlobs", noRoom())
	flush(contract.CodeInsufficientStorage)
	behind(true)
	lap.restart(t)
	behind(true)
	flush("")
	behind(false)
	// A flush whose time is over before it can ask the hub, as at a short sleep in the second after an upload.
	late, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	tooLate := func() {
		t.Helper()
		if _, err := lap.s.FlushSession(late, sid, 1); err == nil {
			t.Fatal("a flush without time says that it worked")
		}
	}
	tooLate()
	behind(false) // nothing new
	lap.appendTranscript(t, prompt(t, "u2", lap.space, 3, "and then"))
	tooLate()
	behind(true)
	flush("")
	behind(false)
	release := lap.s.HoldWork() // a pass that does not end in time
	tooLate()
	release()
	behind(true)
	flush("")
	behind(false)
}

// On a used-up day the setup is asked for once, and again when the next one begins. A device that starts asks once more.
func TestTheFirstCopyOfASetupWaitsForTheDay(t *testing.T) {
	w := newWorld()
	lap, st := w.setupLaptop(t, bytesOf(1<<20))
	st.until = w.clock.Now().Add(5 * time.Hour)
	if got := lap.waits(t, contract.WaitForDay); got.Until == nil || *got.Until != st.until.UnixMilli() {
		t.Fatalf("what waits: %+v", got)
	}
	st.asked = 0
	hours := func(n int) {
		t.Helper()
		for range n * 60 {
			w.clock.Advance(time.Minute)
			lap.waits(t, contract.WaitForDay)
		}
	}
	hours(2)
	if st.asked != 0 {
		t.Fatalf("%d requests for the setup on a day that is used up", st.asked)
	}
	lap.restart(t)
	hours(2)
	if st.asked != 2 { // the check and the put
		t.Fatalf("%d requests after a start", st.asked)
	}
	w.clock.Advance(time.Hour + contract.UploadHoldSpreadMs*time.Millisecond)
	lap.setupThere(t)
}

// A device that is updated has a setup in the router: a change to it cannot wait.
func TestAnUpdatedDevicesSetupIsThere(t *testing.T) {
	w := newWorld()
	lap, st := w.setupLaptop(t, bytesOf(1<<20))
	lap.setupThere(t)
	files, err := filepath.Glob(filepath.Join(lap.state, "agentstate", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("state files: %v, %v", files, err)
	}
	for _, f := range files {
		if data, err := os.ReadFile(f); err != nil || strings.Contains(string(data), "firstSetup") {
			t.Fatalf("%s says that the first copy is not done: %v", f, err)
		}
	}
	lap.restart(t)
	st.room, st.asked = bytesOf(0), 0
	lap.writeConfig(t, map[string]string{"skills/new/SKILL.md": "a new skill\n"})
	w.clock.Advance(time.Hour)
	lap.run(t)
	if _, ok := w.stored(t, "config/skills/new/SKILL.md"); !ok || st.asked != 0 {
		t.Fatalf("stored %v, %d requests that can wait", ok, st.asked)
	}
}

// A rule that the owner takes back on his computer goes on his servers also when the router has no room or its day is
// used up: the server asks again.
func TestARuleTakenBackReachesTheServerWithoutRoom(t *testing.T) {
	for name, full := range map[string]func(st *lastPart){
		"no room":       func(st *lastPart) { st.room = bytesOf(0) },
		"a used-up day": func(st *lastPart) { st.until = st.w.clock.Now().Add(5 * time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			st := &lastPart{Storage: w.storage.As(laptopID, "MacBook"), w: w, room: bytesOf(1 << 20)}
			p := &permPair{lap: w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st }),
				mac: w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")}
			writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)", "Bash(rm:*)"))
			p.pass(t)
			full(st)
			st.asked, st.now = 0, 0
			writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
			p.pass(t)
			if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
				t.Fatalf("the server still allows %v", got)
			}
			if st.asked != 0 || st.now == 0 {
				t.Fatalf("%d requests that can wait, %d that cannot", st.asked, st.now)
			}
		})
	}
}
