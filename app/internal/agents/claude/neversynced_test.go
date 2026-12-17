package claude

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Files on the never-synced list stay out of the agent namespace too (README §7, state.md §10.3).
func TestMapsSkipNeverSyncedFiles(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	ctx := context.Background()
	p := e.writeTranscript(t, testSID, e.space, userPrompt(t, "u1", e.space, "hi", 0))
	sdir := filepath.Join(filepath.Dir(p), testSID)
	for _, f := range []string{
		filepath.Join(e.cfg, "skills", "deploy", "SKILL.md"),
		filepath.Join(e.cfg, "skills", "deploy", ".env"),
		filepath.Join(e.cfg, "skills", "deploy", ".env.example"),
		filepath.Join(e.cfg, "plugins", "cache", "p", "certs", "server.pem"),
		filepath.Join(e.cfg, "agent-memory", "ops", ".ssh", "config"),
		filepath.Join(e.cfg, "plans", "secrets.json"),
		filepath.Join(sdir, "tool-results", "r1.txt"),
		filepath.Join(e.cfg, "uploads", testSID, "credentials.json"),
		filepath.Join(e.a.TmpRoot(), e.a.ProjectDirName(e.space), testSID, "scratchpad", ".envrc"),
	} {
		writeFile(t, f, "x")
	}
	shared, err := e.a.SharedAndConfigMap(ctx, []contract.LocalSpace{{SpaceID: "spc_a", Path: e.space, Name: "app"}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := e.a.StateMap(ctx, testSID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range append(shared, session...) {
		got = append(got, f.LogicalPath)
		if contract.IsNeverSynced(f.LogicalPath) {
			t.Errorf("never-synced file listed: %s", f.LogicalPath)
		}
	}
	for _, want := range []string{"config/skills/deploy/SKILL.md", "config/skills/deploy/.env.example",
		"sessions/" + testSID + "/dir/tool-results/r1.txt"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s not listed: %v", want, got)
		}
	}
}
