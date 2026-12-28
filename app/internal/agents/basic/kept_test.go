//go:build !windows

package basic

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The record says each folder that the session was in, with the time of the last line that was written there
// (contracts/keep-here.md §2).
func TestTheFoldersASessionWorkedIn(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	a := newAdapter(t, p)
	const sid = "3c1f5a52-7a0e-4a35-9a53-5d8f3a1c0001"
	lines := []string{
		`{"type":"session","at":10,"cwd":"/w/a"}`, `{"type":"prompt","at":11,"id":"p1"}`, `{"type":"end","at":12,"id":"p1","stopReason":"end_turn"}`,
		`{"type":"session","at":20,"cwd":"/w/b"}`, `{"type":"prompt","at":21,"id":"p2"}`, `{"type":"session","at":30,"cwd":"/w/a"}`,
	}
	if err := os.MkdirAll(filepath.Dir(a.recordPath(sid)), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		n    int
		want map[string]int64
	}{{3, map[string]int64{"/w/a": 12}}, {5, map[string]int64{"/w/a": 12, "/w/b": 21}}, {6, map[string]int64{"/w/a": 30, "/w/b": 21}}} {
		if err := os.WriteFile(a.recordPath(sid), []byte(strings.Join(lines[:step.n], "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ls, err := a.LocalSession(t.Context(), sid)
		if err != nil || !maps.Equal(ls.WorkedIn, step.want) || ls.StartAbs != "/w/a" {
			t.Errorf("after %d lines: %+v %v, want %v", step.n, ls, err, step.want)
		}
	}
	if _, err := a.LocalSession(t.Context(), "3c1f5a52-7a0e-4a35-9a53-5d8f3a1c0002"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("a session that is not here: %v", err)
	}
}
