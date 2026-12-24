package agentstate_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// joinsAgain starts d as a new device of w's hub, with the disk and the state it had. Its first passes run before the welcome.
func (d *device) joinsAgain(t *testing.T, w *world, id string) {
	t.Helper()
	router := fakes.NewRouter()
	d.w, d.id = w, id
	d.deps.Router, d.deps.Storage, d.deps.Clock = router, w.storage.As(id, d.name), w.clock
	d.restart(t)
	w.passes(t, 2, debounce, d)
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: id, DeviceName: d.name, Kind: contract.DeviceLaptop})
	w.round(t, d)
}

// D-723: the state of a computer that joined again is another device's. A memory file that went from the disk in between comes back
// and is deleted nowhere.
func TestAComputerThatJoinsAgainDeletesNoMemory(t *testing.T) {
	t.Parallel()
	w := newWorld()
	memory := map[string]string{"agent-memory/scout.md": "the owner likes short answers\n", "agent-memory/builder.md": "use make\n"}
	mac, pc := w.computer(t, laptopID, "MacBook", memory), w.computer(t, laptop2ID, "PC", nil)
	w.round(t, mac.device, pc.device)
	pc.checkConfig(t, memory)

	pc.remove(t, "agent-memory/scout.md")
	pc.joinsAgain(t, w, laptop3ID)
	w.settle(t, mac.device, pc.device)
	mac.checkConfig(t, memory)
	pc.checkConfig(t, memory)

	// From here on it is a computer like any other: a memory file that is gone for configDeleteWaitMs was deleted (D-601).
	pc.remove(t, "agent-memory/scout.md")
	w.settle(t, pc.device, mac.device)
	if _, err := os.Stat(filepath.Join(mac.cfg, "agent-memory", "scout.md")); !os.IsNotExist(err) {
		t.Fatalf("a delete made after the join did not arrive: %v", err)
	}
}

// The computer had a hub of its own and joins another one, which has more commits. What only this computer has stays on its disk, and
// the other hub gets it.
func TestAComputerThatComesFromAnotherHubKeepsItsMemory(t *testing.T) {
	t.Parallel()
	mine := map[string]string{"agent-memory/scout.md": "the only copy\n"}
	pc := newWorld().computer(t, laptop2ID, "PC", mine)
	pc.w.round(t, pc.device)

	w := newWorld()
	for i := range 20 {
		text := fmt.Appendf(nil, "note %d\n", i)
		commitShared(t, w, laptopID, "MacBook", []contract.Change{putShared("agent-memory/notes.md", text)}, text)
	}
	pc.joinsAgain(t, w, laptop3ID)
	pc.checkConfig(t, map[string]string{"agent-memory/scout.md": mine["agent-memory/scout.md"], "agent-memory/notes.md": "note 19\n"})
	if got, _ := w.stored(t, "agent-memory/scout.md"); got != mine["agent-memory/scout.md"] {
		t.Errorf("the hub has %q", got)
	}
}

// A state from before D-723 names no device. What this computer stored itself says that it is its own, and what was deleted while the
// program was updated is a delete.
func TestAnUpdateIsNoNewDevice(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"agent-memory/scout.md": "one\n", "agent-memory/builder.md": "two\n"})
	w.round(t, mac.device)
	p := filepath.Join(mac.state, "agentstate", "state.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil || state["device"] != laptopID {
		t.Fatalf("the state names device %v, err %v", state["device"], err)
	}
	delete(state, "device")
	if raw, err = json.Marshal(state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	mac.remove(t, "agent-memory/scout.md")
	mac.restart(t)
	w.settle(t, mac.device)
	if _, ok := w.stored(t, "agent-memory/scout.md"); ok {
		t.Error("the update brought a deleted memory file back")
	}
	if _, ok := w.stored(t, "agent-memory/builder.md"); !ok {
		t.Error("the update deleted a memory file")
	}
}
