package agentstate_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The agent's memory loses the secrets of the device too, and another one that has them reads it as it was.
func TestMemoryCarriesOwnSecretTokens(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	body := "The key is " + ownSecret + ", in " + lap.space + "/app.conf.\n"
	memory := func(d *device) string {
		return filepath.Join(d.cfg, "projects", d.a.ProjectDirName(d.space), "memory", "MEMORY.md")
	}
	writeFile(t, memory(lap), body)
	lap.run(t)
	got, ok := w.stored(t, "memory/"+spaceID+"/_root/MEMORY.md")
	if want := "The key is " + agentstate.SecretToken(ownSecret) + ", in " + lap.space + "/app.conf.\n"; !ok || got != want {
		t.Fatalf("stored memory = %q, %v", got, ok)
	}
	mac.run(t)
	if b, err := os.ReadFile(memory(mac)); err != nil || string(b) != body {
		t.Fatalf("memory on the other device = %q, %v", b, err)
	}
}

// Tool results keep paths byte for byte, but the uploading device's own secrets become secret
// tokens (state.md §13.2, §15.1); a device holding the secret restores them.
func TestToolResultsCarryOwnSecretTokens(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "show the config"))
	body := "token=" + ownSecret + " in " + lap.space + "/app.conf @@LF_HOME@@\n"
	rel := filepath.Join(sid, "tool-results", "r1.txt")
	writeFile(t, filepath.Join(lap.cfg, "projects", lap.a.ProjectDirName(lap.space), rel), body)
	lap.run(t)

	got, ok := w.stored(t, "sessions/"+sid+"/dir/tool-results/r1.txt")
	want := "token=" + agentstate.SecretToken(ownSecret) + " in " + lap.space + "/app.conf @@LF_ESC@@HOME@@\n"
	if !ok || got != want {
		t.Fatalf("stored tool result = %q, %v", got, ok)
	}
	mac.run(t)
	b, err := os.ReadFile(filepath.Join(mac.cfg, "projects", mac.a.ProjectDirName(mac.space), rel))
	if err != nil || string(b) != body {
		t.Fatalf("materialized tool result = %q, %v", b, err)
	}
}
