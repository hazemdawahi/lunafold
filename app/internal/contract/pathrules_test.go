package contract

import "testing"

// TestPathRulesIn: in a case-insensitive space the lists compare folded (webdav.md §1); the same cases run in TS
// (contracts/ts/test/files-service.test.ts).
func TestPathRulesIn(t *testing.T) {
	for _, c := range []struct {
		path                         string
		neverSynced, pro             bool // case-sensitive namespace
		neverSyncedFolded, proFolded bool // case-insensitive namespace
	}{
		{".ENV", false, false, true, false},
		{"app/.Env.Local", false, false, true, false},
		{".ENV.Example", false, false, false, false},
		{"x/.GIT/HOOKS/pre-commit", false, false, true, true},
		{".VSCODE/tasks.json", false, false, false, true},
		{"proj/.Claude/settings.json", false, false, false, true},
		{".claude/AGENT-MEMORY/x/m.md", false, true, false, false},
		{".claude/agents/x/MEMORY/m.md", false, true, false, true},
		{".git/head", false, true, false, false},
		{".git/Objects/ab/cdef", false, true, false, false},
		{"Keys/Server.PEM", false, false, true, false},
		{"Notes/README.md", false, false, false, false},
		{".env", true, false, true, false},
		{".git/config", false, true, false, true},
	} {
		if got := IsNeverSyncedIn(c.path, false); got != c.neverSynced {
			t.Errorf("%s: IsNeverSyncedIn(case-sensitive) = %v", c.path, got)
		}
		if got := IsProtectedIn(c.path, false); got != c.pro {
			t.Errorf("%s: IsProtectedIn(case-sensitive) = %v", c.path, got)
		}
		if got := IsNeverSyncedIn(c.path, true); got != c.neverSyncedFolded {
			t.Errorf("%s: IsNeverSyncedIn(case-insensitive) = %v", c.path, got)
		}
		if got := IsProtectedIn(c.path, true); got != c.proFolded {
			t.Errorf("%s: IsProtectedIn(case-insensitive) = %v", c.path, got)
		}
	}
}

// TestPathRulesDoNotAllocate: A1 runs the never-synced check on every file of a rescan (A1 report, issue 18).
func TestPathRulesDoNotAllocate(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		IsNeverSynced("src/internal/deep/dir/file.go")
		IsProtected("pkg/.claude/agents/x/memory/m.md")
		IsNeverSyncedIn("src/internal/deep/dir/file.go", true)
		IsProtectedIn(".git/objects/ab/cdef", true)
	})
	if allocs != 0 {
		t.Errorf("path rules allocate %v times per call set", allocs)
	}
}
