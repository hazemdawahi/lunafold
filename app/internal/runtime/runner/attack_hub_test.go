package runner

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A server of the list that has no token, as after it was removed and added again, and whose container still has the code of its first day.
// What the hub answers to that code takes neither its lists and keys nor the texts that it keeps for 30 days.
func TestAttackAnotherHubByTheAnswerToACode(t *testing.T) {
	g, _, book, token := listed(t)
	g.opts.Env.EnrollCode = joinCode
	state := filepath.Join(g.data, "state")
	if err := os.Remove(token); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(state, "kept", "files", "2026-12-30", "app", "notes.txt")
	writeTestFile(t, kept, "a text of a person")
	if err := saveWelcome(filepath.Join(state, "welcome.json"), welcomeState{Spaces: []contract.Space{}, DeploymentID: "dep_own", DeviceID: book.Me()}); err != nil {
		t.Fatal(err)
	}
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, _ *http.Request) {
		hubJSON(w, 201, contract.EnrollResponse{DeploymentID: "dep_other", Device: contract.Device{DeviceID: "dev_01test"}, Token: machineToken})
	})
	g.router.Handle("POST /v1/trust/token", func(w http.ResponseWriter, _ *http.Request) { // its key gets it one too
		sayJSON(w, 201, map[string]any{"token": machineToken})
	})
	cancel, done := g.run(t)
	eventually(t, "a token", func() bool { _, err := os.Stat(token); return err == nil })
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("SILENT: the kept text went by a word of the hub: %v", err)
	}
	if !book.Begun() || book.Me() == "" {
		t.Errorf("SILENT: the list of machines went by a word of the hub (begun %v)", book.Begun())
	}
	cancel()
	<-done
}

// A text in kept/ may be nowhere else, so it stays also when the server comes to another hub.
func TestAnotherHubLeavesTheKeptTexts(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	ofTheOldHub(t, state, "dep_old")
	kept := filepath.Join(state, "kept", "files", "2026-12-30", "app", "notes.txt")
	writeTestFile(t, kept, "a text of a person")
	if err := forgetHub(state); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != "a text of a person" {
		t.Errorf("the kept text is %q: %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(state, "sync.db")); err == nil {
		t.Error("what it knew of the old hub is still there")
	}
}
