package agentstate_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// keepUnread keeps the file p from being read until it is let go, as a program does that another one on a Windows PC
// runs (D-424).
func keepUnread(t *testing.T, p string) (letGo func()) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a mode keeps nobody from reading a file here")
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	letGo = func() { _ = os.Chmod(p, 0o600) }
	t.Cleanup(letGo)
	return letGo
}

// A session leaves while a program keeps a subagent's file from being read, and that file has lines that are stored
// nowhere. The next holder's version does not take their place, and they go up when the session comes back.
func TestASubagentsFileThatWasHeldWhenTheSessionLeft(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	pc := w.device(t, contract.DeviceLaptop, laptopID, "PC", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	pc.leases.Grant(sid, 1)
	start := prompt(t, "u1", pc.space, 1, "start")
	pc.writeTranscript(t, start)
	sub := filepath.Join(pc.cfg, "projects", pc.a.ProjectDirName(pc.space), sid, "subagents", "agent-1.jsonl")
	one, two := prompt(t, "s1", pc.space, 2, "look"), reply(t, "s2", "msg_s2", pc.space, 3, text("what it found"))
	writeFile(t, sub, one)
	if err := pc.s.Upload(ctx, sid, contract.UploadFull); err != nil {
		t.Fatal(err)
	}
	writeFile(t, sub, one+two)
	letGo := keepUnread(t, sub)
	if _, err := pc.s.FlushSession(ctx, sid, 1); err != nil {
		t.Fatal(err)
	}
	letGo()
	const lp = "sessions/" + sid + "/dir/subagents/agent-1.jsonl"
	if got, _ := w.stored(t, lp); got != pc.logical(t, one) {
		t.Fatalf("stored %q", got)
	}
	pc.leases.Release(sid)
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	w.commitAs(t, machineID, "Mac", 2, pc.logical(t, start+reply(t, "a9", "msg_9", pc.space, 5, text("work on the Mac"))))
	pc.run(t)
	pc.run(t)
	if b, err := os.ReadFile(sub); err != nil || string(b) != one+two || !strings.Contains(pc.readTranscript(t), "work on the Mac") {
		t.Fatalf("the PC's file is %q %v", b, err)
	}
	w.storage.SetSessionLease(sid, 3, laptopID, machineID, "")
	pc.leases.Grant(sid, 3)
	if err := pc.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.s.FlushSession(ctx, sid, 3); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.stored(t, lp); got != pc.logical(t, one+two) {
		t.Fatalf("stored %q", got)
	}
}

// atDownload runs free at the first download.
type atDownload struct {
	contract.Storage
	free func()
}

func (s *atDownload) GetBlob(ctx context.Context, sha256 string, r *contract.ByteRange) (io.ReadCloser, error) {
	s.free()
	return s.Storage.GetBlob(ctx, sha256, r)
}

// The PC's terminal wrote a line after its session left. A program keeps the transcript from being read just while a pass
// lists the sessions: that pass does not write the next holder's transcript over the line. A later one saves it on a
// conflict branch first.
func TestATranscriptThatIsHeldWhileThePassListsIt(t *testing.T) {
	w := newWorld()
	letGo := func() {}
	pc := w.device(t, contract.DeviceLaptop, laptopID, "PC", "dev/app", func(d *contract.AgentDeps) {
		d.Storage = &atDownload{Storage: d.Storage, free: func() { letGo() }}
	})
	start := prompt(t, "u1", pc.space, 1, "start")
	pc.writeTranscript(t, start)
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	pc.leases.Grant(sid, 1)
	pc.run(t)
	pc.leases.Release(sid)
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	w.commitAs(t, machineID, "Mac", 2, pc.logical(t, start+reply(t, "a9", "msg_9", pc.space, 5, text("work on the Mac"))))
	const mine = "work in the PC's terminal"
	pc.appendTranscript(t, reply(t, "a2", "msg_2", pc.space, 4, text(mine)))
	letGo = keepUnread(t, pc.transcriptPath())
	pc.s.OnHead(ns, w.storage.Head(ns))
	pc.run(t)
	letGo()
	if got := pc.readTranscript(t); !strings.Contains(got, mine) {
		t.Fatalf("the PC's transcript is %q", got)
	}
	_ = pc.s.RunOnce(context.Background()) // makes the branch
	pc.run(t)
	branches := w.storedUnder(t, "conflicts/")
	if len(branches) != 1 {
		t.Fatalf("conflict branches %q", branches)
	}
	if got, _ := w.stored(t, branches[0]); !strings.Contains(got, mine) || !strings.Contains(pc.readTranscript(t), "work on the Mac") {
		t.Fatalf("the branch has %q, the PC %q", got, pc.readTranscript(t))
	}
}

// The PC's terminal writes a line and a program keeps the transcript from being read, both while the PC, which has the
// session again, downloads the next holder's version. The PC does not write that over the line: it says that the session
// is not ready, and the next try saves the line on a conflict branch first.
func TestATranscriptThatIsHeldWhenTheStoredOneComes(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	meanwhile := func() {}
	pc := w.device(t, contract.DeviceLaptop, laptopID, "PC", "dev/app", func(d *contract.AgentDeps) {
		d.Storage = &atDownload{Storage: d.Storage, free: func() { meanwhile() }}
	})
	start := prompt(t, "u1", pc.space, 1, "start")
	pc.writeTranscript(t, start)
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	pc.leases.Grant(sid, 1)
	pc.run(t)
	pc.leases.Release(sid)
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	w.commitAs(t, machineID, "Mac", 2, pc.logical(t, start+reply(t, "a9", "msg_9", pc.space, 5, text("work on the Mac"))))
	w.storage.SetSessionLease(sid, 3, laptopID, machineID, "")
	pc.leases.Grant(sid, 3)
	const mine = "work in the PC's terminal"
	letGo := func() {}
	meanwhile = func() {
		meanwhile = func() {}
		pc.appendTranscript(t, reply(t, "a2", "msg_2", pc.space, 4, text(mine)))
		letGo = keepUnread(t, pc.transcriptPath())
	}
	if err := pc.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{}, false); err == nil {
		t.Fatal("the session is ready, though nobody knows what the PC's transcript holds")
	}
	letGo()
	if got := pc.readTranscript(t); !strings.Contains(got, mine) {
		t.Fatalf("the PC's transcript is %q", got)
	}
	if err := pc.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{}, false); err != nil {
		t.Fatal(err)
	}
	branches := w.storedUnder(t, "conflicts/")
	if len(branches) != 1 {
		t.Fatalf("conflict branches %q", branches)
	}
	if got, _ := w.stored(t, branches[0]); !strings.Contains(got, mine) || !strings.Contains(pc.readTranscript(t), "work on the Mac") {
		t.Fatalf("the branch has %q, the PC %q", got, pc.readTranscript(t))
	}
}
