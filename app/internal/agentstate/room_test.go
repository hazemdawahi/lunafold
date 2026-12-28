package agentstate_test

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A router that takes no new contents: its room is used up, or the part of its day that uploads get
// (files-api.md §3.3). Reads, events and leases go on there.

// fullStorage is a device's storage client on such a router: refuse, when set, answers each upload, and spent
// each commit too. checks and puts are the hashes of each request about contents to store, reads counts the
// downloads and commits the commits.
type fullStorage struct {
	*fakes.Storage
	refuse, spent  func() error
	checks, puts   [][]string
	reads, commits int
}

func (s *fullStorage) GetBlob(ctx context.Context, sha256 string, r *contract.ByteRange) (io.ReadCloser, error) {
	s.reads++
	return s.Storage.GetBlob(ctx, sha256, r)
}

func (s *fullStorage) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	s.checks = append(s.checks, hashes)
	return s.Storage.MissingBlobs(ctx, hashes)
}

func (s *fullStorage) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	var hashes []string
	for _, b := range blobs {
		hashes = append(hashes, b.SHA256)
	}
	s.puts = append(s.puts, hashes)
	if s.refuse != nil {
		return s.refuse()
	}
	return s.Storage.PutBlobs(ctx, blobs)
}

// Commit refuses a commit that names a chunk the router does not have, as the router does.
func (s *fullStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	s.commits++
	if s.spent != nil {
		return contract.CommitResult{}, s.spent()
	}
	for _, c := range req.Changes {
		for _, ch := range c.Chunks {
			if _, ok := s.Blob(ch.SHA256); !ok {
				return contract.CommitResult{}, contract.NewError(contract.CodeBlobMissing, c.Path)
			}
		}
	}
	return s.Storage.Commit(ctx, ns, req)
}

func noRoom() error {
	return contract.NewError(contract.CodeInsufficientStorage, "the storage budget is used up").
		WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
}

// fullLaptop holds sid at epoch 1 and has its first line stored.
func (w *world) fullLaptop(t *testing.T) (*device, *fullStorage) {
	t.Helper()
	st := &fullStorage{Storage: w.storage.As(laptopID, "MacBook")}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st })
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))
	lap.run(t)
	return lap, st
}

// refused is a pass that ends with code.
func (d *device) refused(t *testing.T, code contract.ErrorCode) {
	t.Helper()
	d.s.OnHead(ns, d.w.storage.Head(ns))
	if err := d.s.RunOnce(context.Background()); !contract.IsCode(err, code) {
		t.Fatalf("%s RunOnce: %v, want %s", d.name, err, code)
	}
}

// holds fails unless the session is stored as this device has it.
func (d *device) holds(t *testing.T) {
	t.Helper()
	if got, _ := d.w.stored(t, transcriptLP); got != d.logical(t, d.readTranscript(t)) {
		t.Fatalf("the stored transcript is not this device's: %q", got)
	}
}

func (w *world) hasEvent(t *testing.T, text string, epoch int64) {
	t.Helper()
	if !slices.ContainsFunc(w.events.Stored(sid), func(e contract.CanonicalEvent) bool {
		return e.Epoch == epoch && strings.Contains(string(e.Data), text)
	}) {
		t.Fatalf("no event %q under epoch %d: %v", text, epoch, eventKeys(w.events.Stored(sid)))
	}
}

// A conversation grows while the router has no room. The device sends its events at once, so the
// conversation goes on on every screen, and asks for room only now and then: a pass runs every
// second, and one small conversation used up the free day of a full router in 8 hours. When there
// is room, everything is stored.
func TestAFullRouterIsAskedNowAndThen(t *testing.T) {
	w := newWorld()
	lap, st := w.fullLaptop(t)
	st.refuse, st.checks, st.puts = noRoom, nil, nil
	for i := range 120 {
		if i%10 == 0 {
			lap.appendTranscript(t, reply(t, fmt.Sprintf("a%d", i), fmt.Sprintf("msg_%d", i), lap.space, i+2, text(fmt.Sprintf("line %d", i))))
		}
		lap.refused(t, contract.CodeInsufficientStorage)
		w.hasEvent(t, fmt.Sprintf("line %d", i-i%10), 1)
		w.clock.Advance(30 * time.Second)
	}
	// tried after 2 s, and each time after twice as long: 2, 6, 14 s, ... 34 minutes
	if n := len(st.puts); n < 5 || n > 11 || len(st.checks) != n {
		t.Fatalf("%d checks and %d uploads in an hour without room", len(st.checks), n)
	}
	if e := lap.s.Status()[0].LastError; e == nil || e.Code != contract.CodeInsufficientStorage {
		t.Fatalf("status without room: %+v", e)
	}

	st.refuse = nil
	w.clock.Advance(contract.FullRescanIntervalS * time.Second)
	lap.run(t)
	lap.holds(t)
	if e := lap.s.Status()[0].LastError; e != nil {
		t.Fatalf("status with room again: %+v", e)
	}
	if r := retracts(t, w.events.Stored(sid)); len(r) != 0 {
		t.Fatalf("retracts: %+v", r)
	}
}

// The owner makes room, or a file that went makes it: the conversation goes up at once, and not at the end of the wait. So
// it comes to the other computers with the files, which go up then too.
func TestRoomEndsTheWait(t *testing.T) {
	for name, room := range map[string]func(w *world, lap *device){
		"a larger budget": func(_ *world, lap *device) {
			router := lap.deps.Router.(*fakes.Router)
			m, _ := router.Welcome()
			m.Settings.StorageBudgetBytes += 1 << 30
			router.SetWelcome(m)
		},
		"room that the router tells": func(w *world, _ *device) {
			free := int64(5_000_000)
			w.storage.SetRoom(&free, &free)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap, st := w.fullLaptop(t)
			none := int64(0)
			w.storage.SetRoom(&none, &none)
			st.refuse, st.puts = noRoom, nil
			lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("building")))
			for range 3 {
				lap.refused(t, contract.CodeInsufficientStorage)
				w.clock.Advance(time.Second)
			}
			if len(st.puts) != 1 {
				t.Fatalf("%d uploads in three seconds without room", len(st.puts))
			}
			st.refuse = nil
			room(w, lap)
			lap.run(t)
			lap.holds(t)
		})
	}
}

// A router whose day is used up says when the next one begins: the device tries again then, however
// long its own wait has become.
func TestTheNextDayEndsTheWait(t *testing.T) {
	w := newWorld()
	lap, st := w.fullLaptop(t)
	midnight := w.clock.Now().Add(50 * time.Minute)
	st.refuse = func() error {
		left := midnight.Sub(w.clock.Now())
		if left <= 0 {
			return nil
		}
		err := contract.NewError(contract.CodePlatformQuotaExceeded, "the Free plan's daily quota is used up")
		err.RetryAfterMs = left.Milliseconds()
		return err
	}
	lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("building")))
	for w.clock.Now().Before(midnight) {
		lap.refused(t, contract.CodePlatformQuotaExceeded)
		w.clock.Advance(30 * time.Second)
	}
	st.refuse = nil
	lap.run(t)
	lap.holds(t)
}

// A day that is used up takes no commit either, so a delete is sent now and then too. A full storage
// takes one at once: it makes room.
func TestADeleteWithoutRoom(t *testing.T) {
	w := newWorld()
	lap, st := w.fullLaptop(t)
	lap.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n", "agent-memory/a.md": "one\n", "agent-memory/b.md": "two\n"})
	w.clock.Advance(2 * time.Second)
	lap.run(t)
	// A memory file counts as deleted once it has been gone for configDeleteWaitMs (state.md §13.1).
	forgotten := func(rel string) {
		lap.remove(t, rel)
		w.clock.Advance(2 * time.Second)
		_ = lap.s.RunOnce(context.Background())
		w.clock.Advance(goneWait)
	}
	st.spent, st.commits = func() error {
		err := contract.NewError(contract.CodePlatformQuotaExceeded, "the Free plan's daily quota is used up")
		err.RetryAfterMs = (10 * time.Hour).Milliseconds()
		return err
	}, 0
	forgotten("agent-memory/a.md")
	for range 120 {
		w.clock.Advance(30 * time.Second)
		lap.refused(t, contract.CodePlatformQuotaExceeded)
	}
	if st.commits < 5 || st.commits > 11 {
		t.Fatalf("%d commits in an hour of a day that is used up", st.commits)
	}
	st.spent = nil
	w.clock.Advance(contract.FullRescanIntervalS * time.Second)
	lap.run(t)

	st.refuse = noRoom
	lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("building")))
	lap.refused(t, contract.CodeInsufficientStorage)
	forgotten("agent-memory/b.md")
	w.clock.Advance(2 * time.Second)
	lap.refused(t, contract.CodeInsufficientStorage)
	if left := w.storedUnder(t, "agent-memory/"); len(left) != 0 {
		t.Fatalf("still stored: %v", left)
	}
}

// Moving a session, or taking one up again, waits for no such time: the router may have room by now.
func TestASessionThatMovesTriesAtOnce(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap, st := w.fullLaptop(t)
	st.refuse = noRoom
	lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("building")))
	for range 5 {
		lap.refused(t, contract.CodeInsufficientStorage)
		w.clock.Advance(16 * time.Second)
	}
	lap.refused(t, contract.CodeInsufficientStorage)
	if _, err := lap.s.FlushSession(ctx, sid, 1); !contract.IsCode(err, contract.CodeInsufficientStorage) {
		t.Fatalf("a flush without room: %v", err)
	}
	st.refuse = nil
	lap.refused(t, contract.CodeInsufficientStorage) // the pass still waits
	res, err := lap.s.FlushSession(ctx, sid, 1)
	if err != nil || res.Transcript == nil {
		t.Fatalf("a flush with room again: %+v, %v", res, err)
	}
	lap.holds(t)
}

// Without room a session goes on where it is: one lease of this device after the other, prepared or
// taken by a terminal, and each sends its events.
func TestASessionGoesOnHereWithoutRoom(t *testing.T) {
	w := newWorld()
	lap, st := w.fullLaptop(t)
	st.refuse = noRoom
	var last contract.TranscriptRef
	for epoch := int64(2); epoch <= 5; epoch++ {
		lap.leases.Release(sid)
		w.storage.SetSessionLease(sid, epoch, laptopID, laptopID, "")
		lap.leases.Grant(sid, epoch)
		word := fmt.Sprintf("work of lease %d", epoch)
		lap.appendTranscript(t, reply(t, fmt.Sprintf("a%d", epoch), fmt.Sprintf("msg_%d", epoch), lap.space, int(epoch), text(word)))
		if epoch == 4 { // a terminal's leases come with no preparation, this one does
			e, _ := w.storage.Entry(ns, transcriptLP)
			last = contract.TranscriptRef{Version: e.Version, Size: e.Size, ContentID: e.ContentID}
			if err := lap.s.PrepareSession(context.Background(), sid, epoch,
				contract.ResumeFrom{AgentSeq: w.storage.Head(ns), Transcript: &last}, true); err != nil {
				t.Fatalf("PrepareSession without room: %v", err)
			}
		} else {
			lap.refused(t, contract.CodeInsufficientStorage)
		}
		w.hasEvent(t, word, epoch)
	}
	if e, _ := w.storage.Entry(ns, transcriptLP); e.Version != last.Version {
		t.Fatalf("stored without room: v%d after v%d", e.Version, last.Version)
	}
	if r := retracts(t, w.events.Stored(sid)); len(r) != 0 {
		t.Fatalf("retracts: %+v", r)
	}
	st.refuse = nil
	w.clock.Advance(contract.FullRescanIntervalS * time.Second)
	lap.run(t)
	lap.holds(t)
}

// Another machine took the session up, and what this device wrote last is not stored: the router had
// no room for it. Its copy stays as it is until those lines are in a conflict branch.
func TestLinesThatCouldNotBeSavedAreNotReplaced(t *testing.T) {
	w := newWorld()
	lap, st := w.fullLaptop(t)
	shared := lap.readTranscript(t)
	st.refuse = noRoom
	mine := reply(t, "a1", "msg_1", lap.space, 2, text("the laptop's last words"))
	lap.appendTranscript(t, mine)
	lap.refused(t, contract.CodeInsufficientStorage)

	lap.leases.Lose(sid)
	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	theirs := reply(t, "a2", "msg_2", lap.space, 3, text("the server's work, which is longer than the laptop's"))
	w.commitAs(t, machineID, "cloud", 2, lap.logical(t, shared+theirs))
	st.reads, st.puts = 0, nil
	keeps := func() {
		t.Helper()
		for range 20 {
			w.clock.Advance(time.Second)
			lap.refused(t, contract.CodeInsufficientStorage)
			if got := lap.readTranscript(t); got != shared+mine {
				t.Fatalf("lines that are stored nowhere were replaced: %q", got)
			}
		}
	}
	keeps() // as the last holder, which has not heard of the new one
	if err := lap.s.OnStaleEpoch(context.Background(), sid, 2); !contract.IsCode(err, contract.CodeInsufficientStorage) {
		t.Fatalf("OnStaleEpoch without room: %v", err)
	}
	keeps()
	if st.reads != 1 || len(st.puts) > 5 { // one look at the stored lines, however often the branch is tried
		t.Fatalf("%d reads and %d uploads in 40 s", st.reads, len(st.puts))
	}

	st.refuse = nil
	w.clock.Advance(contract.FullRescanIntervalS * time.Second)
	lap.run(t)
	branches := w.storedUnder(t, "conflicts/sessions/"+sid+"/")
	if len(branches) != 1 {
		t.Fatalf("conflict branches: %v", branches)
	}
	if got, _ := w.stored(t, branches[0]); got != lap.logical(t, shared+mine) {
		t.Fatalf("the branch has %q", got)
	}
	if got := lap.readTranscript(t); got != shared+theirs {
		t.Fatalf("not the stored conversation: %q", got)
	}
}

// Events go out without the pictures and long outputs that the router has no room for, and those
// are stored as soon as it has.
func TestEventsGoOnWithoutTheirPictures(t *testing.T) {
	w := newWorld()
	st := &fullStorage{Storage: w.storage.As(laptopID, "MacBook"), refuse: noRoom}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st })
	lap.writeSession(t)
	lap.refused(t, contract.CodeInsufficientStorage)
	w.hasEvent(t, hashOf(sessionPNG), 1)
	lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("a nice picture")))
	w.clock.Advance(time.Second)
	lap.refused(t, contract.CodeInsufficientStorage)
	w.hasEvent(t, "a nice picture", 1)
	sent := len(w.events.Stored(sid))

	lap.restart(t) // what is owed is on disk
	st.refuse = nil
	lap.run(t)
	w.sessionStored(t)
	if n := len(w.events.Stored(sid)); n != sent {
		t.Fatalf("%d events, %d were sent before", n, sent)
	}
	st.checks = nil
	w.clock.Advance(time.Second)
	lap.run(t)
	if len(st.checks) != 0 {
		t.Fatalf("asked again for what is stored: %v", st.checks)
	}
}

// Each second of a conversation makes a version, and only its last chunk is new. The chunks that the
// stored version names are there as long as it is stored, so the device does not ask for them. It
// asks for all when the router misses one, and when it hands the session over.
func TestAVersionAsksOnlyForItsNewChunks(t *testing.T) {
	w := newWorld()
	lap, st := w.fullLaptop(t)
	for i := range 9 { // 9 MiB: chunks of 4, 4 and 1 MiB
		lap.appendTranscript(t, reply(t, fmt.Sprintf("b%d", i), fmt.Sprintf("big_%d", i), lap.space, i+2, text(strings.Repeat("x", 1<<20))))
	}
	lap.run(t)
	stored := func() []contract.Chunk {
		e, _ := w.storage.Entry(ns, transcriptLP)
		return e.Chunks
	}
	line := func(n int) {
		lap.appendTranscript(t, reply(t, fmt.Sprintf("a%d", n), fmt.Sprintf("msg_%d", n), lap.space, 20+n, text("a short line")))
		w.clock.Advance(time.Second)
		st.checks = nil
	}
	line(1)
	lap.run(t)
	c := stored()
	if len(c) != 3 || len(st.checks) != 1 || !slices.Equal(st.checks[0], []string{c[2].SHA256}) {
		t.Fatalf("%d chunks are stored, and the version after one line asked for %d: %v", len(c), len(st.checks), st.checks)
	}

	w.storage.DropBlob(c[0].SHA256) // whatever took it
	line(2)
	lap.run(t)
	if len(st.checks) != 2 || len(st.checks[1]) != 3 {
		t.Fatalf("after a refused commit the device asked for %v", st.checks)
	}
	lap.holds(t)

	line(3)
	if _, err := lap.s.FlushSession(context.Background(), sid, 1); err != nil {
		t.Fatal(err)
	}
	if len(st.checks) != 1 || len(st.checks[0]) != 3 {
		t.Fatalf("a flush asked for %v", st.checks)
	}
	lap.holds(t)
}
