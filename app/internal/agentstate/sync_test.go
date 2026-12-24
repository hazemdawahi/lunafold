package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var transcriptLP = "sessions/" + sid + "/transcript.jsonl"

func TestNewValidatesDeps(t *testing.T) {
	if _, err := agentstate.New(contract.AgentDeps{Role: contract.DeviceLaptop, StateDir: "/x"}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("no storage: %v", err)
	}
	w := newWorld()
	if _, err := agentstate.New(contract.AgentDeps{Storage: w.storage, Role: contract.DeviceLaptop, StateDir: "rel"}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("relative state dir: %v", err)
	}
	if _, err := agentstate.New(contract.AgentDeps{Storage: w.storage, Role: "phone", StateDir: t.TempDir()}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("bad role: %v", err)
	}
	s, err := agentstate.New(contract.AgentDeps{Storage: w.storage, Role: contract.DeviceLaptop, StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background(), nil, nil, nil, nil); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("start without collaborators: %v", err)
	}
	if _, err := s.FlushSession(context.Background(), sid, 1); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("flush before start: %v", err)
	}
}

func TestStartRunsInTheBackground(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "hi"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := lap.s.Start(ctx, lap.a, lap.tok, lap.leases, w.events); err != nil {
		t.Fatal(err)
	}
	if err := lap.s.Start(ctx, lap.a, lap.tok, lap.leases, w.events); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("second Start = %v", err)
	}
	for i := 0; ; i++ {
		lap.s.OnHead(ns, 0) // a hint wakes the loop and never blocks
		if _, ok := w.stored(t, transcriptLP); ok {
			break
		}
		if i == 400 {
			t.Fatal("the loop did not upload")
		}
		time.Sleep(5 * time.Millisecond)
	}
	lap.s.OnHead("spc_other", 7) // other namespaces are ignored
	// the loop ends with ctx once its pass in flight finished; nothing writes to StateDir later
	cancel()
	select {
	case <-lap.s.Stopped():
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not stop when ctx ended")
	}
}

func TestLeaseFencedUploadTailAndRetract(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 3, laptopID, "", "")
	lap.leases.Grant(sid, 3)
	l1 := prompt(t, "u1", lap.space, 1, "list "+lap.space+"/src")
	l2 := reply(t, "a1", "msg_1", lap.space, 2, text("Looking at "+lap.space+"/src/main.go"))
	lap.writeTranscript(t, l1, l2)
	lap.run(t)

	got, ok := w.stored(t, transcriptLP)
	if !ok || got != lap.logical(t, l1+l2) {
		t.Fatalf("stored transcript = %q", got)
	}
	if strings.Contains(got, lap.home) || !strings.Contains(got, "@@LF_SPACE:"+spaceID+"@@/src") {
		t.Fatalf("stored transcript is not tokenized: %q", got)
	}
	keys := eventKeys(w.events.Stored(sid))
	if !slices.Equal(keys, []string{"msg:u1:0", "msg:msg_1:0"}) {
		t.Fatalf("events = %v", keys)
	}
	if regs, err := lap.s.Registrations(context.Background()); err != nil || len(regs) != 1 || regs[0].SpaceID != spaceID ||
		regs[0].Kind != contract.RunnerTUI || regs[0].StateSync != contract.StateSyncFull {
		t.Fatalf("registrations = %+v, %v", regs, err)
	}

	// an append is committed on the version it extends and adds only the new event
	e1, _ := w.storage.Entry(ns, transcriptLP)
	l3 := reply(t, "a2", "msg_2", lap.space, 3, text("done"))
	lap.appendTranscript(t, l3)
	lap.run(t)
	e2, _ := w.storage.Entry(ns, transcriptLP)
	if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1+l2+l3) || e2.Version <= e1.Version {
		t.Fatalf("after append: v%d→v%d %q", e1.Version, e2.Version, got)
	}
	if keys := eventKeys(w.events.Stored(sid)); len(keys) != 3 || keys[2] != "msg:msg_2:0" {
		t.Fatalf("events after append = %v", keys)
	}
	lap.run(t) // nothing new: no commit, no event
	if e3, _ := w.storage.Entry(ns, transcriptLP); e3.Version != e2.Version || len(w.events.Stored(sid)) != 3 {
		t.Fatalf("idle pass changed state: v%d, %d events", e3.Version, len(w.events.Stored(sid)))
	}

	// a truncation (streaming error) rewrites the stored file and retracts the vanished keys
	l4 := reply(t, "a3", "msg_3", lap.space, 4, text("retried answer"))
	lap.writeTranscript(t, l1, l4)
	lap.run(t)
	if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, l1+l4) {
		t.Fatalf("after rewrite: %q", got)
	}
	r := retracts(t, w.events.Stored(sid))
	if len(r) != 1 || !slices.Equal(r[0].EventKeys, []string{"msg:msg_1:0", "msg:msg_2:0"}) || r[0].Reason != "transcript_truncated" {
		t.Fatalf("retracts = %+v", r)
	}
	if _, ok := findEvent(w.events.Stored(sid), "msg:msg_3:0"); !ok {
		t.Fatal("rewritten line not emitted")
	}
	if st := lap.s.Status(); len(st) != 1 || st[0].Namespace != ns || st[0].AppliedSeq == 0 || st[0].LastError != nil {
		t.Fatalf("status = %+v", st)
	}
}

func TestNeverLeasedSessionsUploadWithEpochZero(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	l1 := prompt(t, "u1", lap.space, 1, "hello")
	lap.writeTranscript(t, l1)

	// not registered yet: nothing is uploaded and nothing goes to a conflict branch
	lap.run(t)
	if _, ok := w.stored(t, transcriptLP); ok || len(w.storedUnder(t, "conflicts/")) != 0 {
		t.Fatal("an unregistered session was uploaded")
	}
	// registered by another device: still not a writer here
	w.storage.SetSessionLease(sid, 0, "", "", "dev_other")
	lap.run(t)
	if _, ok := w.stored(t, transcriptLP); ok {
		t.Fatal("uploaded without being the registrar")
	}
	// rule (c): this device's session.register created it and it was never leased
	w.storage.SetSessionLease(sid, 0, "", "", laptopID)
	lap.leases.SetRegistrar(sid, true)
	lap.run(t)
	if got, ok := w.stored(t, transcriptLP); !ok || got != lap.logical(t, l1) {
		t.Fatalf("registrar upload = %q, %v", got, ok)
	}
	if n := len(w.events.Stored(sid)); n != 0 {
		t.Fatalf("events sent without a lease: %d", n)
	}
	if err := lap.s.Upload(context.Background(), sid, contract.UploadFull); err != nil {
		t.Fatalf("upload request: %v", err)
	}
	if err := lap.s.Upload(context.Background(), sid, "everything"); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("bad scope: %v", err)
	}
	if err := lap.s.Upload(context.Background(), "1b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b", contract.UploadResume); !contract.IsCode(err, contract.CodeNotLeaseHolder) {
		t.Fatalf("upload of a session this device does not write: %v", err)
	}
}

// epochFirst looks at the epoch of a commit before the versions in it, as the router does (router/src/control/files/commit.ts):
// the fake storage looks at the versions first.
type epochFirst struct {
	contract.Storage
	epoch int64
}

func (e *epochFirst) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	if at, ok := req.Epochs[sid]; ok && at != e.epoch {
		return contract.CommitResult{}, contract.NewError(contract.CodeStaleEpoch, "the session lease moved on")
	}
	return e.Storage.Commit(ctx, ns, req)
}

func TestStaleEpochGoesToConflictBranchAndRematerializes(t *testing.T) {
	w := newWorld()
	hub := &epochFirst{Storage: w.storage.As(laptopID, "MacBook"), epoch: 1}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = hub })
	shared := prompt(t, "u1", lap.space, 1, "start")
	lap.writeTranscript(t, shared)
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.run(t)
	lap.run(t) // it has read its own commit in the feed, so the next pass does not see the machine's before it sends

	// the machine took over at epoch 2 and wrote more; the laptop still believes it holds epoch 1
	hub.epoch = 2
	machineLine := reply(t, "a9", "msg_9", lap.space, 5, text("machine work"))
	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	w.commitAs(t, machineID, "cloud", 2, lap.logical(t, shared+machineLine))
	localLine := reply(t, "a2", "msg_2", lap.space, 4, text("stale terminal work"))
	lap.appendTranscript(t, localLine)
	err := lap.s.RunOnce(context.Background())
	if !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Fatalf("RunOnce = %v, want stale_epoch", err)
	}
	branches := w.storedUnder(t, "conflicts/sessions/"+sid+"/")
	want := "conflicts/sessions/" + sid + "/MacBook-20261201T100000Z/transcript.jsonl"
	if !slices.Equal(branches, []string{want}) {
		t.Fatalf("conflict branch = %v", branches)
	}
	if got, _ := w.stored(t, want); got != lap.logical(t, shared+localLine) {
		t.Fatalf("branch content = %q", got)
	}
	if got := lap.readTranscript(t); got != shared+machineLine {
		t.Fatalf("not re-materialized: %q", got)
	}
	ws := lap.s.Warnings()
	if len(ws) != 1 || ws[0].Code != contract.WarnConflictBranch || ws[0].Details["sessionId"] != sid {
		t.Fatalf("warnings = %+v", ws)
	}
	// fenced: the next passes neither upload nor branch again
	lap.run(t)
	if e, _ := w.storage.Entry(ns, transcriptLP); e.DeviceID != machineID || len(w.storedUnder(t, "conflicts/")) != 1 {
		t.Fatalf("after fencing: writer %s, %d branches", e.DeviceID, len(w.storedUnder(t, "conflicts/")))
	}
}

// A commit that waited under the old epoch is refused once this device has the session back (state.md §13.4, D-450).
// Nobody else had it: no conflict branch, and the last steps go up under the new lease, whether its grant is here
// already or still on its way.
func TestStaleEpochAfterTheSessionCameBackKeepsTheLastSteps(t *testing.T) {
	ctx := context.Background()
	for _, here := range []bool{true, false} {
		w := newWorld()
		lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
		start := prompt(t, "u1", lap.space, 1, "start")
		lap.writeTranscript(t, start)
		w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		lap.leases.Grant(sid, 1)
		lap.run(t)

		last := reply(t, "a2", "msg_2", lap.space, 4, text("the last step"))
		lap.appendTranscript(t, last)
		w.storage.SetSessionLease(sid, 2, laptopID, "", "")
		if here {
			lap.leases.Grant(sid, 2)
		}
		if _, err := lap.s.FlushSession(ctx, sid, 1); !contract.IsCode(err, contract.CodeStaleEpoch) {
			t.Fatalf("grant here %v: flush under epoch 1 = %v, want stale_epoch", here, err)
		}
		lap.leases.Grant(sid, 2)
		if err := lap.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{}, true); err != nil {
			t.Fatal(err)
		}
		if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, start+last) || lap.readTranscript(t) != start+last {
			t.Fatalf("grant here %v: stored %q, local %q", here, got, lap.readTranscript(t))
		}
		if b := w.storedUnder(t, "conflicts/"); len(b) != 0 || len(lap.s.Warnings()) != 0 {
			t.Fatalf("grant here %v: branches %v, warnings %+v", here, b, lap.s.Warnings())
		}
	}
}

// A released holder's copy that it already synced is not a local change: once another device extended
// the transcript under a newer epoch, the old holder neither commits it again (stale_epoch) nor
// branches it, and it materializes the newer transcript (state.md §13.3, §13.4).
func TestLastHolderDoesNotResendItsSyncedCopy(t *testing.T) {
	w := newWorld()
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	mac.leases.Grant(sid, 2)
	l1 := prompt(t, "u1", mac.space, 1, "start")
	l2 := reply(t, "a1", "msg_1", mac.space, 2, text("cloud work"))
	mac.writeTranscript(t, l1, l2)
	mac.run(t)

	// released: a late line is still the machine's to write under epoch 2 (modes.md §5.3 b)
	mac.leases.Release(sid)
	w.storage.SetSessionLease(sid, 2, "", machineID, "")
	l3 := reply(t, "a2", "msg_2", mac.space, 3, text("late line"))
	mac.appendTranscript(t, l3)
	mac.run(t)
	if got, _ := w.stored(t, transcriptLP); got != mac.logical(t, l1+l2+l3) {
		t.Fatalf("late line not uploaded: %q", got)
	}

	// the laptop takes the session at epoch 3 and extends the transcript
	l4 := prompt(t, "u2", mac.space, 4, "back on the laptop")
	w.storage.SetSessionLease(sid, 3, laptopID, "", "")
	w.commitAs(t, laptopID, "MacBook", 3, mac.logical(t, l1+l2+l3+l4))
	before, _ := w.storage.Entry(ns, transcriptLP)
	if err := mac.s.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if after, _ := w.storage.Entry(ns, transcriptLP); after.Version != before.Version {
		t.Fatalf("the old holder committed over the laptop: v%d → v%d", before.Version, after.Version)
	}
	if b := w.storedUnder(t, "conflicts/"); len(b) != 0 {
		t.Fatalf("conflict branch of an unchanged copy: %v", b)
	}
	if ws := mac.s.Warnings(); len(ws) != 0 {
		t.Fatalf("warnings = %+v", ws)
	}
	if got := mac.readTranscript(t); got != l1+l2+l3+l4 {
		t.Fatalf("newer transcript not materialized: %q", got)
	}
}

func TestOnStaleEpochBranchesAndWaitsForOpenSession(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	base := prompt(t, "u1", lap.space, 1, "start")
	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	w.commitAs(t, machineID, "cloud", 2, lap.logical(t, base+reply(t, "a1", "msg_1", lap.space, 2, text("remote"))))
	local := base + reply(t, "a2", "msg_2", lap.space, 3, text("local"))
	lap.writeTranscript(t, local)
	live := filepath.Join(lap.cfg, "sessions", strconv.Itoa(os.Getpid())+".json")
	writeFile(t, live, `{"pid":`+strconv.Itoa(os.Getpid())+`,"sessionId":"`+sid+`","cwd":"`+lap.space+`"}`)

	if err := lap.s.OnStaleEpoch(context.Background(), sid, 2); err != nil {
		t.Fatal(err)
	}
	if len(w.storedUnder(t, "conflicts/sessions/"+sid+"/")) != 1 {
		t.Fatal("local changes were not branched")
	}
	if got := lap.readTranscript(t); got != local {
		t.Fatal("materialized while a local process has the session open")
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	lap.run(t)
	want, _ := w.stored(t, transcriptLP)
	if got := lap.readTranscript(t); lap.logical(t, got) != want {
		t.Fatalf("not materialized after the session closed: %q", got)
	}
	if err := lap.s.OnStaleEpoch(context.Background(), "not-a-session", 2); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("bad id: %v", err)
	}
}

func TestMaterializeOnAnotherDevice(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	l1 := prompt(t, "u1", lap.space, 1, "edit "+lap.space+"/main.go")
	lap.writeTranscript(t, l1)
	writeFile(t, filepath.Join(lap.cfg, "projects", lap.a.ProjectDirName(lap.space), sid, "tool-results", "r1.txt"), "result")
	lap.run(t)

	mac.run(t)
	onMac := func(s string) string { return strings.ReplaceAll(s, lap.space, mac.space) }
	if got := mac.readTranscript(t); got != onMac(l1) {
		t.Fatalf("materialized transcript = %q", got)
	}
	info, err := os.Stat(mac.transcriptPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	tr := filepath.Join(mac.cfg, "projects", mac.a.ProjectDirName(mac.space), sid, "tool-results", "r1.txt")
	if b, err := os.ReadFile(tr); err != nil || string(b) != "result" {
		t.Fatalf("tool result = %q, %v", b, err)
	}

	// an append on the holder is appended in place (same file)
	l2 := reply(t, "a1", "msg_1", lap.space, 2, text("ok"))
	lap.appendTranscript(t, l2)
	lap.run(t)
	mac.run(t)
	info2, _ := os.Stat(mac.transcriptPath())
	if got := mac.readTranscript(t); got != onMac(l1+l2) || !os.SameFile(info, info2) {
		t.Fatalf("append: %q, same file %v", got, os.SameFile(info, info2))
	}

	// exactly one <sid>.jsonl stays; other copies are displaced
	other := filepath.Join(mac.cfg, "projects", "-elsewhere", sid+".jsonl")
	writeFile(t, other, "old copy\n")
	l3 := reply(t, "a2", "msg_2", lap.space, 3, text("more"))
	lap.appendTranscript(t, l3)
	lap.run(t)
	mac.run(t)
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Fatalf("other copy still there: %v", err)
	}
	displaced, _ := filepath.Glob(filepath.Join(mac.state, "displaced", sid+"-*-elsewhere.jsonl"))
	if len(displaced) != 1 {
		t.Fatalf("displaced = %v", displaced)
	}

	// never while a local process has the session open
	live := filepath.Join(mac.cfg, "sessions", strconv.Itoa(os.Getpid())+".json")
	writeFile(t, live, `{"pid":`+strconv.Itoa(os.Getpid())+`,"sessionId":"`+sid+`","cwd":"`+mac.space+`"}`)
	l4 := reply(t, "a3", "msg_3", lap.space, 4, text("even more"))
	lap.appendTranscript(t, l4)
	lap.run(t)
	mac.run(t)
	if got := mac.readTranscript(t); got != onMac(l1+l2+l3) {
		t.Fatal("materialized into an open session")
	}
	if st := mac.s.Status(); st[0].PendingDownloads != 1 {
		t.Fatalf("pending downloads = %d", st[0].PendingDownloads)
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	mac.run(t)
	if got := mac.readTranscript(t); got != onMac(l1+l2+l3+l4) {
		t.Fatalf("after close: %q", got)
	}
}
