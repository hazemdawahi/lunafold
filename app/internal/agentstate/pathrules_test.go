package agentstate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestNeverSyncedToolCallsFollowPathRules: a tool call naming a path on the never-synced list of
// examples/state/PathRules.json, at any depth, is redacted in its events (stream.md §8.7); the
// list's exceptions and protected-only paths are not.
func TestNeverSyncedToolCallsFollowPathRules(t *testing.T) {
	var rules struct {
		NeverSynced           []string `json:"neverSynced"`
		NeverSyncedExceptions []string `json:"neverSyncedExceptions"`
		Protected             []string `json:"protected"`
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "contracts", "examples", "state", "PathRules.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &rules); err != nil {
		t.Fatal(err)
	}
	type sample struct {
		path  string
		never bool
	}
	var samples []sample
	concrete := func(pattern string) string {
		p := strings.ReplaceAll(strings.ReplaceAll(pattern, "**", "x"), "*", "x")
		if strings.HasSuffix(p, "/") {
			p += "file"
		}
		return p
	}
	for _, p := range rules.NeverSynced {
		samples = append(samples, sample{concrete(p), true})
	}
	for _, p := range rules.NeverSyncedExceptions {
		samples = append(samples, sample{p, false})
	}
	for _, p := range rules.Protected {
		if !slices.Contains(rules.NeverSynced, p) {
			samples = append(samples, sample{concrete(p), false})
		}
	}
	if len(samples) < 50 {
		t.Fatalf("only %d samples from PathRules.json", len(samples))
	}

	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lines := []string{prompt(t, "u0", lap.space, 1, "read the files")}
	for i, s := range samples {
		lines = append(lines, reply(t, fmt.Sprintf("a%d", i), fmt.Sprintf("msg_%d", i), lap.space, i+2,
			toolUse(fmt.Sprintf("toolu_%02d", i), "Read", map[string]any{"file_path": lap.space + "/pkg/" + s.path})))
	}
	lap.writeTranscript(t, lines...)
	if _, err := lap.s.FlushSession(context.Background(), sid, 1); err != nil {
		t.Fatal(err)
	}
	evs := w.events.Stored(sid)
	for i, s := range samples {
		e, ok := findEvent(evs, fmt.Sprintf("tool:toolu_%02d", i))
		if !ok {
			t.Fatalf("no event for %s", s.path)
		}
		if redacted := update(t, e)["rawInput"] == "[never-synced file]"; redacted != s.never {
			t.Errorf("%s: redacted %v, want %v", s.path, redacted, s.never)
		}
	}
}
