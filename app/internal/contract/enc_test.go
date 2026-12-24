package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"unicode/utf16"
)

// encName is step 1 of enc (state.md §16): every UTF-16 code unit outside [A-Za-z0-9] becomes "-".
func encName(input string) []byte {
	units := utf16.Encode([]rune(input))
	out := make([]byte, len(units))
	for i, u := range units {
		switch {
		case u >= 'a' && u <= 'z', u >= 'A' && u <= 'Z', u >= '0' && u <= '9':
			out[i] = byte(u)
		default:
			out[i] = '-'
		}
	}
	return out
}

// encRef is a reference implementation of enc used only to keep the normative vectors in
// examples/state/EncVectors.json self-consistent; A2 implements its own and tests it against them.
func encRef(input string) string {
	name := encName(input)
	if len(name) <= 200 {
		return string(name)
	}
	var h int32
	for _, u := range utf16.Encode([]rune(input)) {
		h = h*31 + int32(u)
	}
	abs := int64(h)
	if abs < 0 {
		abs = -abs
	}
	return string(name[:200]) + "-" + strconv.FormatInt(abs, 36)
}

func encLinuxFallbackRef(input string) string {
	sum := sha256.Sum256([]byte(input))
	return string(encName(input)[:126]) + "-" + hex.EncodeToString(sum[:])[:16]
}

func TestEncVectors(t *testing.T) {
	var v EncVectors
	readJSON(t, filepath.Join(contractsDir, "examples", "state", "EncVectors.json"), &v)
	want := map[string]bool{"short": true, "long-ascii-250": true, "e-acute-nfc": true, "e-acute-nfd": true,
		"emoji-non-bmp": true, "hash-min-int32": true}
	for _, vec := range v.Vectors {
		delete(want, vec.Name)
		if got := encRef(vec.Input); got != vec.Output {
			t.Errorf("%s: enc = %q, want %q", vec.Name, got, vec.Output)
		}
		if len(vec.Output) > 143 {
			if got := encLinuxFallbackRef(vec.Input); got != vec.LinuxFallback {
				t.Errorf("%s: linux fallback = %q, want %q", vec.Name, got, vec.LinuxFallback)
			}
		} else if vec.LinuxFallback != "" {
			t.Errorf("%s: linuxFallback given for a short output", vec.Name)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing vectors: %v", want)
	}
}

// TestPathRules: the constants equal examples/state/PathRules.json; the same cases run in TS.
func TestPathRules(t *testing.T) {
	var r PathRules
	readJSON(t, filepath.Join(contractsDir, "examples", "state", "PathRules.json"), &r)
	got := PathRules{NeverSyncedPatterns, NeverSyncedExceptions, ProtectedPatterns, ProtectedExceptions}
	if !reflect.DeepEqual(got, r) {
		t.Errorf("constants differ from PathRules.json:\n%v\n%v", got, r)
	}
	for _, c := range []struct {
		path             string
		neverSynced, pro bool
	}{
		{".env", true, false}, {"app/.env.local", true, false}, {".env.example", false, false},
		{"sub/.aws/config", true, false}, {"x/.git/hooks/pre-commit", true, true}, {"notes/task-sk.md", false, false},
		{".git/config", false, true}, {"lib/.git/objects/ab/cdef", false, false}, {".git/HEAD", false, false},
		{".git/COMMIT_EDITMSG", false, false}, {"app/.git/MERGE_MSG", false, false}, {".git/CHERRY_PICK_HEAD", false, false},
		{".git/info/attributes", false, true}, {".git/rebase-merge/git-rebase-todo", false, true},
		{".claude/settings.json", false, true}, {".claude/memory/notes.md", false, true},
		{"pkg/.claude/agents/x/memory/m.md", false, true}, {".claude/skills/memory/SKILL.md", false, true},
		{".claude/agent-memory/reviewer/MEMORY.md", false, false}, {".mcp.json", false, true},
		{"src/.vscode/tasks.json", false, true}, {"CLAUDE.md", false, false},
		{"sam/.claude/.credentials.json", true, true}, {"box/.credentials.json", true, false},
	} {
		if IsNeverSynced(c.path) != c.neverSynced || IsProtected(c.path) != c.pro {
			t.Errorf("%s: neverSynced %v protected %v", c.path, IsNeverSynced(c.path), IsProtected(c.path))
		}
	}
}
