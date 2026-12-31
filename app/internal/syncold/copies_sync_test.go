package sync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A copy has another name than its file, but the rules judge it as that file: a conflict copy, the file a program
// saves through before it renames it, which sometimes stays behind, a backup and a duplicate (state.md §10.3).
func TestCopiesAreJudgedAsTheirFile(t *testing.T) {
	const conflict = " (conflict from MacBook-Pro 2026-12-16 143005)"
	for _, p := range []string{
		".claude/settings.local" + conflict + ".json",
		".claude/settings" + conflict + " (conflict from Alpha 2026-12-17 090000 2).json",
		"pkg/.claude" + conflict + "/settings.json",
		".claude/settings.local.json.tmp.885811.5905ce69eca8",
		".claude/settings.json.sb-1a2b3c4d-XyZabc",
		".claude/.!12345!settings.json",
		".claude/settings.json.bak",
		"secrets" + conflict + ".json",
		"secrets.json.tmp.41.0a1b2c",
		"secrets.json.tmp",
		"secrets.json___jb_tmp___",
		"app/.!12345!secrets.json",
		"secrets.json.bak",
		"secrets.json.old.2",
		"secrets.json.3141592653",
		"secrets_BACKUP_4242.json",
		"secrets copy.json",
		"secrets copy 2.json",
		"secrets (1).json",
		"secrets - Copy (2).json",
		"app/.env copy",
		".aws copy/config",
		".env.example.tmp", // on the list by its own name, though its file is not
		"certs/server.pem.tmp.41.0a1b2c",
		"plans" + conflict + ".txt", // ignored, as plans.txt is
		"plans.txt.tmp.41.0a1b2c",
		"drafts" + conflict + "/a.txt",
	} {
		t.Run(p, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.write(".gitignore", "/plans.txt\ndrafts/\n")
			a.write(p, keyedSettings)
			a.flush()
			c.noEntry(p)
			neverUploaded(c, keyedSettings)
		})
	}
	// Without a secret a copy of a settings file syncs, as the file does, and so does what only looks like a copy.
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	copies := []string{".claude/settings" + conflict + ".json", ".claude/settings.json.bak"}
	for _, p := range copies {
		a.write(p, plainSettings)
	}
	others := []string{"notes (conflict from the meeting).txt", "notes" + conflict + ".txt", "notes.txt.tmp", "a.tmp.d/b.txt",
		"chapter 2.md", "copy 2/secrets of the trade.md", "plans.txt.bak", ".claude/skills/settings/SKILL.md"}
	a.write(".gitignore", "/plans.txt\n") // a backup of an ignored file is a file of its own, as for git
	for _, q := range others {
		a.write(q, "x")
	}
	a.flush()
	for _, q := range append(others, copies...) {
		c.mustEntry(q)
	}
}

// Another device's version arrives, the file has no key, and a program saves it with one before it is renamed to
// its conflict copy: the copy stays here, too.
func TestConflictCopyOfASettingsFileSavedMeanwhile(t *testing.T) {
	const rel, remote = ".claude/settings.local.json", `{"model":"y"}`
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	b.write(rel, remote)
	b.flush()
	a.write(rel, plainSettings)
	a.apply()
	a.mustRead(rel, remote)
	copies := a.conflictCopies(".claude", "settings.local.json")
	if len(copies) != 1 {
		t.Fatalf("copies %q", copies)
	}
	a.write(".claude/"+copies[0], keyedSettings) // the rest of the save lands in the copy
	a.flush()
	neverUploaded(c, keyedSettings)
	if w := a.warnings(contract.WarnSettingsContainsSecret); len(w) != 1 {
		t.Fatalf("warnings %+v, want the copy's", w)
	}
}

// The first copy on a second computer: its own file, which the space's rules keep here, becomes a conflict copy
// before those rules are on its disk. The copy stays.
func TestFirstCopyKeepsWhatTheRulesKeep(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("private.txt", "an old version")
	a.flush()
	a.write(".lunafoldignore", "private.txt\n")
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop, withFiles(map[string]string{"private.txt": privateNotes}))
	b.flush()
	neverUploaded(c, privateNotes)
}

// A secret file the owner allowed for the computers never reaches a server, nor does its conflict copy.
func TestConflictCopyOfAnAllowedSecretFile(t *testing.T) {
	const rel = "my-app/.env.local"
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withOverrides(rel))
	b := c.device("Beta", contract.DeviceLaptop, withOverrides(rel))
	m := c.device("Server", contract.DeviceMachine)
	a.write(rel, "TOKEN=fake-first")
	a.flush()
	b.apply()
	a.write(rel, "TOKEN=fake-alpha")
	a.flush()
	b.write(rel, "TOKEN=fake-beta")
	b.apply()
	b.flush()
	m.apply()
	if m.exists("my-app") && len(m.names("my-app")) > 0 {
		t.Fatalf("the server has %q", m.names("my-app"))
	}
	// The other computer gets both versions, and the copy says for itself that it is no server's.
	a.apply()
	n := a.conflictCopies("my-app", ".env.local")
	if len(n) != 1 || !c.mustEntry("my-app/"+n[0]).NeverSyncOverride {
		t.Fatalf("Alpha has %q, want one conflict copy, marked neverSyncOverride", a.names("my-app"))
	}
}

// The warning about a file that stays here ends with the file: a program renames the file it saved through, and a
// person deletes the settings file.
func TestSecretWarningEndsWithItsFile(t *testing.T) {
	const rel, tmp = ".claude/settings.local.json", ".claude/settings.local.json.tmp.41.0a1b2c"
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write(tmp, keyedSettings)
	a.flush()
	if err := os.Rename(a.abs(tmp), a.abs(rel)); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if w := a.warnings(contract.WarnSettingsContainsSecret); len(w) != 1 || w[0].Details["path"] != rel ||
		w[0].Message != rel+" holds a secret-looking value and is not synced" { // the app shows the text alone
		t.Fatalf("warnings %+v, want one about %s", w, rel)
	}
	if err := os.Remove(a.abs(rel)); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if w := a.warnings(contract.WarnSettingsContainsSecret); len(w) != 0 {
		t.Fatalf("warnings %+v, want none", w)
	}
}

// The linked folder may be a .claude folder itself: its settings files are Claude's, too.
func TestSettingsInALinkedClaudeFolder(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.stop()
	a.root, a.stateDir = filepath.Join(t.TempDir(), ".claude"), t.TempDir()
	if err := os.Mkdir(a.root, 0o755); err != nil {
		t.Fatal(err)
	}
	a.start()
	a.write("settings.json", keyedSettings)
	a.flush()
	neverUploaded(c, keyedSettings)
	a.write("settings.json", plainSettings)
	a.flush()
	c.mustEntry("settings.json")
}
