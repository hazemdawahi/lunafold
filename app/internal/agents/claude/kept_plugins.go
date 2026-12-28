package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The plugins of a kept folder (state.md §13.7). Claude Code copies a plugin from where it lies into its own config dir, and
// its two lists and the settings say where that was.

// settingsPlugins are the keys of settings.json whose keys are names of plugins or marketplaces.
var settingsPlugins = []string{"enabledPlugins", "extraKnownMarketplaces", "additionalMarketplaces"}

// keptPlugins says of a marketplace's name, or a plugin's such as "lint@mine", whether it belongs to a kept folder: its entry
// names a place in one, or its marketplace's does. known are the marketplaces in this computer's list.
func (a *Adapter) keptPlugins(spaces []contract.LocalSpace) (kept func(name string) bool, known map[string]bool) {
	roots, looks := map[string]string{}, map[string]func(string, bool) contract.KeepState{}
	for _, sp := range spaces {
		roots[sp.SpaceID], looks[sp.SpaceID] = sp.Path, sp.Look()
	}
	var in func(v *jvalue) bool
	in = func(v *jvalue) bool {
		switch v.kind {
		case 's':
			id, rel, ok := agentstate.LinkedOf(roots, strings.TrimPrefix(v.str, "file://"))
			return ok && looks[id](rel, true) != contract.KeepNone
		case 'a':
			return slices.ContainsFunc(v.arr, in)
		case 'o':
			return slices.ContainsFunc(v.obj, func(f jfield) bool { return in(f.val) })
		}
		return false
	}
	file := func(name string) *jvalue {
		data, _ := os.ReadFile(filepath.Join(a.opts.ConfigDir, filepath.FromSlash(name)))
		return parseObject(data)
	}
	markets, settings := file("plugins/known_marketplaces.json").fields(), file("settings.json")
	names, known := map[string]bool{}, map[string]bool{}
	for _, f := range markets {
		known[f.key] = true
	}
	entries := slices.Concat(markets, file("plugins/installed_plugins.json").get("plugins").fields())
	for _, key := range settingsPlugins {
		entries = append(entries, settings.get(key).fields()...)
	}
	for _, f := range entries {
		names[f.key] = names[f.key] || in(f.val)
	}
	return func(name string) bool { return names[name] || names[name[strings.LastIndexByte(name, '@')+1:]] }, known
}

// keptPluginsNow is keptPlugins for the spaces of the last SharedAndConfigMap.
func (a *Adapter) keptPluginsNow() func(name string) bool {
	a.mu.Lock()
	spaces := a.spaces
	a.mu.Unlock()
	kept, _ := a.keptPlugins(spaces)
	return kept
}

// keptPluginFile: lp is a file of a marketplace that belongs to a kept folder.
func (a *Adapter) keptPluginFile(lp string) bool {
	segs := strings.Split(lp, "/")
	if len(segs) < 5 || !strings.HasPrefix(lp, setupPluginCache) && !strings.HasPrefix(lp, setupClones) {
		return false
	}
	a.mu.Lock()
	kept := a.keptMarket
	a.mu.Unlock()
	return kept != nil && kept(segs[3])
}

// without takes the names that kept takes out of an object.
func (v *jvalue) without(kept func(name string) bool) {
	if v.isObj() && kept != nil {
		v.obj = slices.DeleteFunc(v.obj, func(f jfield) bool { return kept(f.key) })
	}
}

// sanitizePlugins is one of the two lists without the names that kept takes, and without what is secret.
func sanitizePlugins(lp string, data []byte, kept func(name string) bool) ([]byte, error) {
	root, err := parseJSON(data)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", lp, err)
	}
	if lp == setupPlugins {
		root.get("plugins").without(kept)
	} else {
		root.without(kept)
	}
	r := &redactor{} // these files have no redactions.json entries (state.json Redaction.file)
	r.scan(root, "")
	return root.encode(), nil
}
