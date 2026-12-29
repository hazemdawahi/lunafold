package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// advanceUntil advances the fake clock by step until done delivers (at most limit steps). It stands while nobody waits for it: on a busy
// machine a minute of it would be over before the code asked again.
func advanceUntil(t *testing.T, w *world, step time.Duration, limit int, done <-chan error) error {
	t.Helper()
	for end := time.Now().Add(time.Minute); limit > 0 && time.Now().Before(end); {
		select {
		case err := <-done:
			return err
		case <-time.After(2 * time.Millisecond):
			if w.clock.Waits() {
				w.clock.Advance(step)
				limit--
			}
		}
	}
	t.Fatal("call did not return")
	return nil
}

func TestFlushThenPrepareOnTheNewHolder(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	l1 := prompt(t, "u1", lap.space, 1, "build it")
	l2 := reply(t, "a1", "msg_1", lap.space, 2, text("building"), toolUse("toolu_1", "Bash", map[string]any{"command": "make"}))
	lap.writeTranscript(t, l1, l2)

	res, err := lap.s.FlushSession(ctx, sid, 1)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := w.storage.Entry(ns, transcriptLP)
	if res.AgentSeq != w.storage.Head(ns) || res.Transcript == nil || res.Transcript.Version != e.Version ||
		res.Transcript.ContentID != e.ContentID || res.Transcript.Size != e.Size {
		t.Fatalf("flush result = %+v (entry v%d, head %d)", res, e.Version, w.storage.Head(ns))
	}
	sent := len(w.events.Stored(sid))
	if sent != 3 {
		t.Fatalf("flush sent %d events: %v", sent, eventKeys(w.events.Stored(sid)))
	}

	// the router moves the lease; an event of epoch 1 never reached the stored transcript
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	lap.leases.Release(sid)
	mac.leases.Grant(sid, 2)
	ghost, err := contract.NewEvent("msg:msg_ghost:0", t0.UnixMilli(), contract.AcpUpdateData{Source: "transcript",
		Update: []byte(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"lost"},"messageId":"msg_ghost"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.events.Canonical(ctx, sid, 1, []contract.CanonicalEventInput{ghost}); err != nil {
		t.Fatal(err)
	}

	if err := mac.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, false); err != nil {
		t.Fatal(err)
	}
	if got := mac.readTranscript(t); got != onDevice(l1+l2, lap, mac) {
		t.Fatalf("machine transcript = %q", got)
	}
	evs := w.events.Stored(sid)
	r := retracts(t, evs)
	if len(r) != 1 || len(r[0].EventKeys) != 1 || r[0].EventKeys[0] != "msg:msg_ghost:0" || r[0].Reason != "transcript_truncated" {
		t.Fatalf("retracts = %+v", r)
	}
	if len(evs) != sent+2 { // the ghost and the retract; identical events are not sent again
		t.Fatalf("events after prepare: %v", eventKeys(evs))
	}
	if last := evs[len(evs)-1]; last.Epoch != 2 {
		t.Fatalf("retract sent under epoch %d", last.Epoch)
	}

	// the new holder's appends are uploaded under its epoch
	mac.appendTranscript(t, reply(t, "a2", "msg_2", mac.space, 3, text("built")))
	mac.run(t)
	if e2, _ := w.storage.Entry(ns, transcriptLP); e2.DeviceID != machineID || e2.Version <= e.Version {
		t.Fatalf("machine upload: %+v", e2)
	}
}

// noted false: the power went after the router took the upload and before this device noted its version.
func TestPrepareCommitsAStrictExtensionAsLastHolder(t *testing.T) {
	for _, noted := range []bool{true, false} {
		ctx := context.Background()
		w := newWorld()
		lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
		w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		lap.leases.Grant(sid, 1)
		l1 := prompt(t, "u1", lap.space, 1, "one")
		lap.writeTranscript(t, l1)
		lap.run(t)
		notes := filepath.Join(lap.state, "agentstate", "state.json")
		before, err := os.ReadFile(notes)
		if err != nil {
			t.Fatal(err)
		}
		l2 := reply(t, "a1", "msg_1", lap.space, 2, text("two"))
		lap.appendTranscript(t, l2)
		res, err := lap.s.FlushSession(ctx, sid, 1)
		if err != nil {
			t.Fatal(err)
		}
		w.storage.SetSessionLease(sid, 1, "", laptopID, "")
		lap.leases.Release(sid)
		l3 := reply(t, "a2", "msg_2", lap.space, 3, text("three"))
		lap.appendTranscript(t, l3)
		if !noted {
			if err := os.WriteFile(notes, before, 0o600); err != nil {
				t.Fatal(err)
			}
			lap.restart(t)
		}

		w.storage.SetSessionLease(sid, 2, laptopID, "", "")
		lap.leases.Grant(sid, 2)
		if err := lap.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, true); err != nil {
			t.Fatal(err)
		}
		if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1+l2+l3) {
			t.Fatalf("noted %v: extension not committed: %q", noted, got)
		}
		if b := w.storedUnder(t, "conflicts/"); len(b) != 0 {
			t.Fatalf("noted %v: unexpected conflict branch %v", noted, b)
		}
		if got := lap.readTranscript(t); got != l1+l2+l3 {
			t.Fatalf("noted %v: local transcript changed", noted)
		}
	}
}

func TestPrepareBranchesADivergentLastHolderCopy(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	l1 := prompt(t, "u1", lap.space, 1, "one")
	l2 := reply(t, "a1", "msg_1", lap.space, 2, text("two"))
	lap.writeTranscript(t, l1, l2)
	res, err := lap.s.FlushSession(ctx, sid, 1)
	if err != nil {
		t.Fatal(err)
	}
	lap.leases.Release(sid)
	rewritten := l1 + reply(t, "a9", "msg_9", lap.space, 3, text("rewritten locally"))
	lap.writeTranscript(t, rewritten)

	w.storage.SetSessionLease(sid, 2, laptopID, "", "")
	lap.leases.Grant(sid, 2)
	if err := lap.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, true); err != nil {
		t.Fatal(err)
	}
	branches := w.storedUnder(t, "conflicts/sessions/"+sid+"/")
	if len(branches) != 1 {
		t.Fatalf("branches = %v", branches)
	}
	if got, _ := w.stored(t, branches[0]); got != lap.logical(t, rewritten) {
		t.Fatalf("branch = %q", got)
	}
	if got := lap.readTranscript(t); got != l1+l2 {
		t.Fatalf("stored state not materialized: %q", got)
	}
}

func TestPrepareTimesOutWithoutProgress(t *testing.T) {
	w := newWorld()
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	mac.leases.Grant(sid, 2)
	done := make(chan error, 1)
	go func() {
		done <- mac.s.PrepareSession(context.Background(), sid, 2, contract.ResumeFrom{AgentSeq: 99}, false)
	}()
	err := advanceUntil(t, w, time.Second, 500, done)
	if !contract.IsCode(err, contract.CodeSyncTimeout) {
		t.Fatalf("PrepareSession = %v, want sync_timeout", err)
	}
	if st := mac.s.Status(); st[0].LastError == nil || st[0].LastError.Code != contract.CodeSyncTimeout {
		t.Fatalf("status = %+v", st)
	}
}

func TestFlushNeverSplitsACompaction(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	l1 := prompt(t, "u1", lap.space, 1, "long task")
	l2 := reply(t, "a1", "msg_1", lap.space, 2, text("working"))
	boundary := compactBoundary(t, "cb1", lap.space, 3)
	lap.writeTranscript(t, l1, l2)
	if err := lap.s.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	lap.appendTranscript(t, boundary)

	done := make(chan error, 1)
	go func() {
		_, err := lap.s.FlushSession(ctx, sid, 1)
		done <- err
	}()
	if err := advanceUntil(t, w, 250*time.Millisecond, 500, done); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1+l2) {
		t.Fatalf("flush with an open compaction stored %q", got)
	}
	if w.clock.Now().Sub(t0) < 5*time.Second {
		t.Fatalf("flush waited only %v", w.clock.Now().Sub(t0))
	}
	// A pass that waited behind the flush runs before the release, and one after it while no other device got the
	// session: both leave the open compaction out too.
	for _, when := range []string{"before the release", "after it"} {
		if err := lap.s.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1+l2) {
			t.Fatalf("a pass %s stored the open compaction: %q", when, got)
		}
		lap.leases.Release(sid)
		w.storage.SetSessionLease(sid, 1, "", laptopID, "")
	}

	summary := compactSummary(t, "cs1", lap.space, 4)
	lap.appendTranscript(t, summary)
	if _, err := lap.s.FlushSession(ctx, sid, 1); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1+l2+boundary+summary) {
		t.Fatalf("closed compaction not stored whole: %q", got)
	}
	keys := eventKeys(w.events.Stored(sid))
	if !strings.Contains(strings.Join(keys, " "), "compact:cb1:summary") {
		t.Fatalf("events = %v", keys)
	}
}

// lostAnswer is a storage whose next commit is applied and whose answer is lost.
type lostAnswer struct {
	contract.Storage
	lose bool
}

func (l *lostAnswer) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	res, err := l.Storage.Commit(ctx, ns, req)
	if l.lose && err == nil {
		l.lose = false
		return contract.CommitResult{}, contract.NewError(contract.CodeUnavailable, "the answer was lost")
	}
	return res, err
}

// The router took this device's upload and the device does not know it: the power went before the pass saved
// that, or the answer never came. The next agent goes on from the device's own copy, which has more than what
// is stored, and nothing of it lands in a conflict branch (handoff.md §2.2 A3).
func TestGoesOnFromItsOwnCopyWhenTheAnswerWasLost(t *testing.T) {
	for _, how := range []string{"the power went", "the agent died"} {
		t.Run(how, func(t *testing.T) {
			ctx := context.Background()
			w := newWorld()
			st := &lostAnswer{Storage: w.storage.As(laptopID, "MacBook")}
			lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st })
			w.storage.SetSessionLease(sid, 1, laptopID, "", "")
			lap.leases.Grant(sid, 1)
			first := prompt(t, "u1", lap.space, 1, "long task") + reply(t, "a1", "msg_1", lap.space, 2, text("an hour of work"))
			lap.writeTranscript(t, first)
			lap.run(t)
			second := reply(t, "a2", "msg_2", lap.space, 3, text("step two"))
			lap.appendTranscript(t, second)
			st.lose = true
			if err := lap.s.RunOnce(ctx); err == nil {
				t.Fatal("the answer was not lost")
			}
			third := reply(t, "a3", "msg_3", lap.space, 4, text("step three"))
			lap.appendTranscript(t, third)

			epoch := int64(1)
			if how == "the power went" {
				lap.restart(t)
				epoch = 2
				w.storage.SetSessionLease(sid, epoch, laptopID, laptopID, "")
				lap.leases.Grant(sid, epoch)
				lap.s.OnHead(ns, w.storage.Head(ns))
			}
			if err := lap.s.PrepareSession(ctx, sid, epoch, contract.ResumeFrom{}, true); err != nil {
				t.Fatal(err)
			}
			if got := lap.readTranscript(t); got != first+second+third {
				t.Errorf("the next agent starts from %d of %d bytes", len(got), len(first+second+third))
			}
			lap.wantNoBranch(t)
			lap.wantStored(t, "prepared", first+second+third)
		})
	}
}

// lostAnswers is an event sink whose questions for the known keys get no answer, so many times.
type lostAnswers struct {
	contract.EventSink
	left atomic.Int32
}

func (l *lostAnswers) KnownKeys(ctx context.Context, sid string) (map[string]contract.EventKeyInfo, error) {
	if l.left.Add(-1) >= 0 {
		return nil, contract.NewError(contract.CodeUnavailable, "connection reset by peer")
	}
	return l.EventSink.KnownKeys(ctx, sid)
}

// The line breaks while a session comes to its next machine. Its start waits for the line, as it does for the files before: a
// reply that moves does not end over it. Without an end to that, the start fails in handoffSyncStallMs.
func TestPrepareGoesOnOnceTheLineIsBack(t *testing.T) {
	for _, times := range []int32{1, 5, 1 << 20} {
		ctx := context.Background()
		w := newWorld()
		lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
		lost := &lostAnswers{EventSink: w.events}
		mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) { d.Events = lost })
		w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		lap.leases.Grant(sid, 1)
		lines := prompt(t, "u1", lap.space, 1, "build it")
		lap.writeTranscript(t, lines)
		res, err := lap.s.FlushSession(ctx, sid, 1)
		if err != nil {
			t.Fatal(err)
		}
		w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
		lap.leases.Release(sid)
		mac.leases.Grant(sid, 2)
		lost.left.Store(times)
		done, start := make(chan error, 1), w.clock.Now()
		go func() {
			done <- mac.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, false)
		}()
		err = advanceUntil(t, w, time.Second, 1000, done)
		if times == 1<<20 {
			if took := w.clock.Now().Sub(start); !contract.IsCode(err, contract.CodeUnavailable) || took < contract.HandoffSyncStallMs*time.Millisecond {
				t.Errorf("a line that stays away: %v after %v", err, took)
			}
			continue
		}
		if err != nil || lost.left.Load() >= 0 {
			t.Errorf("%d answers got lost: %v, %d of them never asked for", times, err, lost.left.Load()+1)
		}
		if got := mac.readTranscript(t); got != onDevice(lines, lap, mac) {
			t.Errorf("the conversation there: %q", got)
		}
	}
}
