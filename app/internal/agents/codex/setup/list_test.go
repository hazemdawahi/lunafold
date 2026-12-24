package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// put writes files below dir; a value that starts with "-> " makes a link.
func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		if target, link := strings.CutPrefix(text, "-> "); link {
			err = os.Symlink(target, p)
		} else {
			err = os.WriteFile(p, []byte(text), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// listed is List as "path" or "path (reason)", after a check that Place and Roots agree with it.
func listed(t *testing.T, home, codexHome string) []string {
	t.Helper()
	got, err := List(home, codexHome)
	if err != nil {
		t.Fatal(err)
	}
	roots := Roots(home, codexHome)
	var out []string
	for _, f := range got {
		if f.Class != contract.ClassConfig || f.Set != contract.StateSetResume || f.Tokenize != Joins(f.LogicalPath) {
			t.Errorf("%+v", f)
		}
		if f.Skip != "" {
			out = append(out, fmt.Sprintf("%s (%s)", f.LogicalPath, f.Skip))
			continue
		}
		out = append(out, f.LogicalPath)
		at, ok := Place(home, codexHome, f.LogicalPath)
		if at != f.DevicePath || ok != (f.DevicePath != "") {
			t.Errorf("Place(%s) = %q, %v; List says %q", f.LogicalPath, at, ok, f.DevicePath)
		}
		if ok && !slices.ContainsFunc(roots, func(root string) bool { return below(root, at) }) {
			t.Errorf("%s is below none of the roots %v", at, roots)
		}
	}
	return out
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

var generated = []string{"config/redactions.json", "config/skipped.json"}

func TestListTakesOnlyTheSetup(t *testing.T) {
	home := t.TempDir()
	put(t, home, map[string]string{
		".codex/AGENTS.md": "a", ".codex/AGENTS.override.md": "b", ".codex/config.toml": "",
		".codex/rules/default.rules": "", ".codex/rules/team.rules": "", ".codex/prompts/review.md": "p",
		".codex/skills/draw/SKILL.md": "s", ".codex/skills/draw/bin/run": "#!/bin/sh\n",
		".codex/skills/.system/plan/SKILL.md": "Codex's own", ".codex/skills/draw/node_modules/x/index.js": "x",
		".agents/skills/map/SKILL.md": "s", ".agents/skills/map/.git/HEAD": "ref", ".agents/skills/map/again": "-> ..",
		".agents/skills/map/shared": "-> ../../../.codex/auth.json",
		".agents/skills/map/.env":   "KEY=x", ".agents/skills/map/auth.json": "{}", ".agents/skills/round": "-> round",
		// what stays, whatever it is called
		".codex/auth.json": "{}", ".codex/history.jsonl": "", ".codex/sessions/2026/12/24/rollout-x.jsonl": "", ".codex/state_5.sqlite": "",
		".codex/state_5.sqlite-wal": "", ".codex/log/codex-tui.log": "", ".codex/work.config.toml": "", ".codex/hooks.json": "{}",
		".codex/new-thing/x": "", ".codex/version.json": "", ".agents/plugins/x": "", ".agents/notes.md": "",
		// in rules/ Codex reads no other name, no folder and no link
		".codex/rules/default.rules.bak": "", ".codex/rules/default.rules~": "", ".codex/rules/.rules": "", ".codex/rules/README.md": "",
		".codex/rules/old/default.rules": "", ".codex/rules/link.rules": "-> default.rules",
	})
	same(t, "the list", listed(t, home, filepath.Join(home, ".codex")), []string{
		"config/AGENTS.md", "config/AGENTS.override.md",
		"config/config.toml", "config/prompts/review.md", "config/redactions.json", "config/rules/default.rules", "config/rules/team.rules",
		"config/skills/draw/SKILL.md", "config/skills/draw/bin/run", "config/skills/draw/node_modules (cache_dir)",
		"config/skills/map/.git (git_dir)", "config/skills/map/SKILL.md", "config/skills/map/again", "config/skills/map/shared",
		"config/skills/round", "config/skipped.json",
	})
	same(t, "a home without Codex", listed(t, t.TempDir(), filepath.Join(home, "none")), generated)
	if _, err := List("home", ".codex"); err == nil {
		t.Error("a relative home was listed")
	}
}

func TestATreeThatIsALink(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"to the skills of another agent": {map[string]string{".claude/skills/map/SKILL.md": "s", ".agents/skills": "-> ../.claude/skills"},
			[]string{"config/skills/map/SKILL.md"}},
		"to a folder of dotfiles": {map[string]string{"dotfiles/rules/default.rules": "", ".codex/rules": "-> ../dotfiles/rules"},
			[]string{"config/rules/default.rules"}},
		"to Codex's own skills": {map[string]string{".codex/skills/map/SKILL.md": "s", ".codex/skills/.system/x": "", ".agents/skills": "-> ../.codex/skills"},
			[]string{"config/skills/map/SKILL.md"}},
		"the other way round": {map[string]string{".agents/skills/map/SKILL.md": "s", ".codex/skills": "-> ../.agents/skills"},
			[]string{"config/skills/map/SKILL.md"}},
		"to a place for keys":     {map[string]string{".ssh/config": "", ".codex/prompts": "-> ../.ssh"}, nil},
		"to Codex's sessions":     {map[string]string{".codex/sessions/x": "", ".codex/prompts": "-> sessions"}, nil},
		"to CODEX_HOME":           {map[string]string{".codex/auth.json": "", ".codex/prompts": "-> ."}, nil},
		"to the home folder":      {map[string]string{".codex/auth.json": "", ".codex/prompts": "-> .."}, nil},
		"to a file":               {map[string]string{"x": "", ".codex/prompts": "-> ../x"}, nil},
		"to nothing":              {map[string]string{".codex/prompts": "-> ../nothing"}, nil},
		"in a circle":             {map[string]string{".codex/prompts": "-> rules", ".codex/rules": "-> prompts"}, nil},
		"out of the home folder":  {map[string]string{".codex/prompts": "-> " + t.TempDir()}, nil},
		"to a folder of the disk": {map[string]string{".codex/prompts": "-> /etc"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			put(t, home, c.files)
			want := append(slices.Clone(c.want), generated...)
			slices.Sort(want)
			same(t, "the list", listed(t, home, filepath.Join(home, ".codex")), want)
			if at, ok := Place(home, filepath.Join(home, ".codex"), "config/prompts/x.md"); ok && c.want == nil {
				t.Errorf("a refused link is written through: %s", at)
			}
		})
	}
}

func TestPlaceRefuses(t *testing.T) {
	for _, lp := range []string{"", "config", "config/", "config/auth.json", "config/settings.json", "config/redactions.json", "config/skipped.json",
		"config/rules", "config/rules/", "config/rules/.", "config/rules/../auth.json", "config/rules//x.rules", "config/rules/x.rules/", "config/rules/x",
		"config/rules/.rules", "config/rules/x.rules.bak", "config/rules/x/y.rules", "config/skills/.system/x", "config/skills/.System", "config/sessions/x", "sessions/x", "/config/AGENTS.md", "config//AGENTS.md", "AGENTS.md", "rules/x"} {
		if at, ok := Place("/home/me", "/home/me/.codex", lp); ok {
			t.Errorf("Place(%q) = %s", lp, at)
		}
	}
	for lp, want := range map[string]string{"config/AGENTS.md": "/c/AGENTS.md", "config/skills/a/b": "/h/.agents/skills/a/b",
		"config/rules/a.rules": "/c/rules/a.rules", "config/prompts/a.md": "/c/prompts/a.md"} {
		if at, ok := Place("/h", "/c", lp); !ok || at != filepath.FromSlash(want) {
			t.Errorf("Place(%q) = %q, %v", lp, at, ok)
		}
	}
}

// TestASkillHasOnePlace: Codex reads two folders of skills, and takes neither of two skills with one name.
func TestASkillHasOnePlace(t *testing.T) {
	home := t.TempDir()
	put(t, home, map[string]string{".agents/skills/map/SKILL.md": "a", ".codex/skills/map/SKILL.md": "b", ".codex/skills/own/SKILL.md": "c"})
	same(t, "the list", listed(t, home, filepath.Join(home, ".codex")), []string{"config/redactions.json", "config/skills/map/SKILL.md", "config/skills/own/SKILL.md", "config/skipped.json"})
	for lp, want := range map[string]string{"config/skills/map/SKILL.md": ".agents/skills/map/SKILL.md", "config/skills/map/new": ".agents/skills/map/new",
		"config/skills/own/new": ".codex/skills/own/new", "config/skills/new/SKILL.md": ".agents/skills/new/SKILL.md"} {
		if at, ok := Place(home, filepath.Join(home, ".codex"), lp); !ok || at != filepath.Join(home, filepath.FromSlash(want)) {
			t.Errorf("Place(%s) = %s, %v", lp, at, ok)
		}
	}
}

func TestListOfTenThousandFiles(t *testing.T) {
	home := t.TempDir()
	for i := range 100 {
		files := map[string]string{}
		for j := range 100 {
			files[fmt.Sprintf(".agents/skills/s%d/f%d", i, j)] = ""
		}
		put(t, home, files)
	}
	if got := listed(t, home, filepath.Join(home, ".codex")); len(got) != 10000+len(generated) {
		t.Errorf("%d files", len(got))
	}
}
