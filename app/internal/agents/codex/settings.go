package codex

import (
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// settings are Lunafold's settings for a Codex that starts in cwd, as the JSON text of CODEX_CONFIG (agents.md §8.2).
// codex-acp gives them to Codex above the owner's and the project's files, and no file changes. key: Codex signs in with a
// key of this machine's, which no command that it runs may see.
func (a *Adapter) settings(cwd string, key bool) string {
	set := map[string]any{
		"features":                       map[string]any{"goals": false},
		"check_for_update_on_startup":    false,
		"project_doc_fallback_filenames": a.settingsFallbacks(cwd),
		"projects":                       a.trustedProjects(cwd), // the gate of agents.md §8.9 came before
	}
	if key {
		set["shell_environment_policy"] = map[string]any{"inherit": "core", "ignore_default_excludes": false}
	}
	text, _ := contract.Marshal(set)
	return string(text)
}

// settingsFallbacks are the names of the files that Codex reads in a folder without AGENTS.md: those of the nearest
// project settings that name some, else the owner's, then CLAUDE.md. A list in CODEX_CONFIG takes the place of every other.
func (a *Adapter) settingsFallbacks(cwd string) (names []string) {
	projects, _ := a.trustProjects(cwd)
	var all []map[string]any
	for _, dir := range projects[0].dirs {
		set, _ := readTOML(filepath.Join(dir, ".codex", "config.toml")) // of one that cannot be read Codex says itself what is wrong
		all = append(all, set)
	}
	for _, set := range append(all, a.trustOwn()) {
		list, ok := set["project_doc_fallback_filenames"].([]any)
		if !ok {
			continue
		}
		for _, v := range list {
			if name, ok := v.(string); ok && name != "CLAUDE.md" {
				names = append(names, name)
			}
		}
		break
	}
	return append(names, "CLAUDE.md")
}
