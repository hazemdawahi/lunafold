package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// movedTokenizer is a machine's tokenizer whose profile changes while A2 runs, as the runner's does when a welcome
// moves a space folder (D-337).
type movedTokenizer struct {
	mu  sync.Mutex
	cur *agentstate.Tokenizer
}

func (m *movedTokenizer) get() *agentstate.Tokenizer {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cur
}

func (m *movedTokenizer) set(t *agentstate.Tokenizer) {
	m.mu.Lock()
	m.cur = t
	m.mu.Unlock()
}

func (m *movedTokenizer) Profile() contract.PathProfile { return m.get().Profile() }
func (m *movedTokenizer) TokenizeFile(lp string, data []byte) ([]byte, error) {
	return m.get().TokenizeFile(lp, data)
}
func (m *movedTokenizer) DetokenizeFile(lp string, data []byte) ([]byte, error) {
	return m.get().DetokenizeFile(lp, data)
}
func (m *movedTokenizer) TokenizeString(s string) string   { return m.get().TokenizeString(s) }
func (m *movedTokenizer) DetokenizeString(s string) string { return m.get().DetokenizeString(s) }

// D-337: the machine's space folder moves (the laptop's paths arrive after its set-up) while it holds no lease of a
// session it ran in the old folder and held last; the lease of a session idle for leaseIdleReleaseMs goes back, so
// that is most of them. At the next grant the session resumes from the new folder: the machine's transcript names the
// old folder, where the agent no longer looks, so the committed transcript is materialized for the new folder and the
// old copy goes to displaced/, as any second copy does.
func TestPrepareAfterTheMachinesSpaceFolderMoved(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	tok := &movedTokenizer{}
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) {
		tok.set(d.Tokenizer.(*agentstate.Tokenizer))
		d.Tokenizer = tok
	})
	w.storage.SetSessionLease(sid, 1, machineID, "", "")
	mac.leases.Grant(sid, 1)
	before := mac.space
	l1 := prompt(t, "u1", before, 1, "one")
	l2 := reply(t, "a1", "msg_1", before, 2, text("done"))
	old := mac.writeTranscript(t, l1, l2)
	res, err := mac.s.FlushSession(ctx, sid, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.storage.SetSessionLease(sid, 1, "", machineID, "")
	mac.leases.Release(sid)

	// The laptop's paths arrive: the space's folder on the machine is the laptop's from now on.
	moved := filepath.Join(mac.home, "Users", "alice", "app")
	if err := os.MkdirAll(filepath.Join(moved, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	next, err := agentstate.NewTokenizer(contract.PathProfile{Home: mac.home, Spaces: map[string]string{spaceID: moved},
		TmpRoot: filepath.Join(mac.home, "tmp", "claude-501"), ClaudeConfigDir: mac.cfg, UID: 501}, ownSecret)
	if err != nil {
		t.Fatal(err)
	}
	tok.set(next)
	mac.space = moved

	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	mac.leases.Grant(sid, 2)
	if err := mac.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, true); err != nil {
		t.Fatal(err)
	}
	want := strings.ReplaceAll(l1+l2, inJSON(before), inJSON(moved))
	if got, err := os.ReadFile(mac.transcriptPath()); err != nil || string(got) != want {
		t.Fatalf("the transcript where the agent looks from the new folder (%s): %q, %v; want %q", mac.transcriptPath(), got, err, want)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the copy laid out for the old folder is still at %s (%v)", old, err)
	}
	if aside, _ := filepath.Glob(filepath.Join(mac.state, "displaced", sid+"-*.jsonl")); len(aside) != 1 {
		t.Errorf("displaced = %v, want the old folder's copy", aside)
	}
	if b := w.storedUnder(t, "conflicts/"); len(b) != 0 {
		t.Errorf("a conflict branch was made: %v", b)
	}
}

// The other side of D-337's rule: a session whose agent went on in a folder outside the space (its transcript records
// that cwd last) is still laid out for the space's folder, where it began and where the agent finds it. The machine,
// its last holder, goes on with its own copy and sets nothing aside.
func TestPrepareKeepsACopyWhoseCwdLaterLeftTheSpace(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 1, machineID, "", "")
	mac.leases.Grant(sid, 1)
	l1 := prompt(t, "u1", mac.space, 1, "one")
	l2 := reply(t, "a1", "msg_1", filepath.Join(mac.home, "scratch"), 2, text("done"))
	mac.writeTranscript(t, l1, l2)
	res, err := mac.s.FlushSession(ctx, sid, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.storage.SetSessionLease(sid, 1, "", machineID, "")
	mac.leases.Release(sid)

	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	mac.leases.Grant(sid, 2)
	if err := mac.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, true); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if got := mac.readTranscript(t); got != l1+l2 {
		t.Errorf("the machine's transcript changed: %q", got)
	}
	if aside, _ := filepath.Glob(filepath.Join(mac.state, "displaced", "*")); len(aside) != 0 {
		t.Errorf("displaced = %v, want nothing set aside", aside)
	}
}
