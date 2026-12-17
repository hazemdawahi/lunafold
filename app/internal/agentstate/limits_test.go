package agentstate_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// More than commitMaxChanges files and eventsPageMax events go out in several calls (the fakes
// reject larger ones), another device pages through the index, and one retract carries at most
// 1000 keys (config.md §9, stream.md §8.3).
func TestLimitsSplitCommitsEventsAndRetracts(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	first := prompt(t, "u0", lap.space, 0, "go")
	lines := []string{first}
	const replies = 1105
	for i := 1; i <= replies; i++ {
		n := strconv.Itoa(i)
		lines = append(lines, reply(t, "a"+n, "msg_"+n, lap.space, i, text("step "+n)))
	}
	lap.writeTranscript(t, lines...)
	const results = contract.CommitMaxChanges + 5
	rel := func(i int) string { return filepath.Join(sid, "tool-results", "r"+strconv.Itoa(i)+".txt") }
	for i := 0; i < results; i++ {
		writeFile(t, filepath.Join(lap.cfg, "projects", lap.a.ProjectDirName(lap.space), rel(i)), "result "+strconv.Itoa(i))
	}
	lap.run(t)

	for i := 0; i < results; i++ {
		if _, ok := w.storage.Entry(ns, "sessions/"+sid+"/dir/tool-results/r"+strconv.Itoa(i)+".txt"); !ok {
			t.Fatalf("tool result %d not stored", i)
		}
	}
	if n := len(w.events.Stored(sid)); n != replies+1 {
		t.Fatalf("%d events stored, want %d", n, replies+1)
	}
	mac.run(t)
	for i := 0; i < results; i++ {
		if _, err := os.Stat(filepath.Join(mac.cfg, "projects", mac.a.ProjectDirName(mac.space), rel(i))); err != nil {
			t.Fatalf("tool result %d not materialized: %v", i, err)
		}
	}

	// a rewrite that drops every reply retracts their keys in events of at most 1000 keys
	lap.writeTranscript(t, first, reply(t, "b1", "msg_new", lap.space, 2, text("again")))
	lap.run(t)
	gone := map[string]bool{}
	for _, r := range retracts(t, w.events.Stored(sid)) {
		if len(r.EventKeys) == 0 || len(r.EventKeys) > 1000 {
			t.Fatalf("retract with %d keys", len(r.EventKeys))
		}
		for _, k := range r.EventKeys {
			gone[k] = true
		}
	}
	if len(gone) != replies || !gone["msg:msg_1:0"] || !gone["msg:msg_"+strconv.Itoa(replies)+":0"] || gone["msg:u0:0"] {
		t.Fatalf("%d keys retracted, want %d", len(gone), replies)
	}
}
