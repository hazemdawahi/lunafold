package agentstate

import (
	"encoding/binary"
	"sort"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Config-class filters (state.md §13.5, D-138): in the trees of the config class a path is skipped
// when a folder on it is a cache folder (cache_dir), a segment is .git (git_dir), the file starts
// with a Mach-O magic (mac_binary) or it is larger than configFileMaxBytes (too_large). The laptop
// applies them before it uploads, the machine to what is stored. The single config files are never
// filtered.

const skippedLP = "config/skipped.json"

// machOHeadBytes is how much of a file the mac_binary rule reads.
const machOHeadBytes = 8

// skippedWarnPaths is how many paths the warning config_files_skipped lists.
const skippedWarnPaths = 20

// configTrees are the filtered trees, each with its trailing slash.
var configTrees = []string{"config/rules/", "config/skills/", "config/commands/", "config/agents/",
	"config/output-styles/", "config/workflows/", "config/plugins/cache/", "config/plugins/marketplaces/"}

// cacheDirs are the folder names of rule cache_dir.
var cacheDirs = map[string]bool{"node_modules": true, ".venv": true, "venv": true, "__pycache__": true}

// treeRest splits a logical path into its config tree and the path below it (ok false outside the
// trees).
func treeRest(lp string) (tree, rest string, ok bool) {
	for _, t := range configTrees {
		if strings.HasPrefix(lp, t) && len(lp) > len(t) {
			return t, lp[len(t):], true
		}
	}
	return "", "", false
}

func inConfigTree(lp string) bool {
	_, _, ok := treeRest(lp)
	return ok
}

// pathSkip applies the two path rules to a path of the config trees: the reason and the logical
// path the rule names (the cache folder; the .git folder, file or symlink), by the first segment
// below the tree that matches.
func pathSkip(lp string) (reason contract.SkipReason, at string, ok bool) {
	tree, rest, in := treeRest(lp)
	if !in {
		return "", "", false
	}
	segs := strings.Split(rest, "/")
	for i, seg := range segs {
		switch {
		case cacheDirs[seg] && i < len(segs)-1:
			return contract.SkipCacheDir, tree + strings.Join(segs[:i+1], "/"), true
		case seg == ".git":
			return contract.SkipGitDir, tree + strings.Join(segs[:i+1], "/"), true
		}
	}
	return "", "", false
}

// entrySkip is what the machine decides from a stored entry alone, its path and size.
func entrySkip(e contract.Entry) (contract.SkippedItem, bool) {
	if reason, at, ok := pathSkip(e.Path); ok {
		return contract.SkippedItem{Path: at, Reason: reason}, true
	}
	if e.Kind == contract.EntryFile && e.Size > contract.ConfigFileMaxBytes && inConfigTree(e.Path) {
		size := e.Size
		return contract.SkippedItem{Path: e.Path, Reason: contract.SkipTooLarge, Bytes: &size}, true
	}
	return contract.SkippedItem{}, false
}

// isMachO reports whether a file that starts with head is a Mach-O file: a thin one in either byte
// order, or a universal one, whose architecture count follows the magic as a big-endian number. A
// Java class file starts with the same four bytes as a universal binary and has its version there,
// 45 or more.
func isMachO(head []byte) bool {
	if len(head) < 4 {
		return false
	}
	switch binary.BigEndian.Uint32(head) {
	case 0xFEEDFACE, 0xFEEDFACF, 0xCEFAEDFE, 0xCFFAEDFE:
		return true
	case 0xCAFEBABE, 0xCAFEBABF:
		if len(head) < 8 {
			return false
		}
		n := binary.BigEndian.Uint32(head[4:])
		return n >= 1 && n <= 44
	}
	return false
}

// sortSkipped orders items by path and drops a path listed twice.
func sortSkipped(items []contract.SkippedItem) []contract.SkippedItem {
	sort.SliceStable(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	out := items[:0]
	for _, it := range items {
		if len(out) == 0 || out[len(out)-1].Path != it.Path {
			out = append(out, it)
		}
	}
	return out
}

// reportSkipped raises warning config_files_skipped for items, or clears it when there are none.
func (s *Sync) reportSkipped(items []contract.SkippedItem) {
	if len(items) == 0 {
		s.clearWarn(contract.WarnConfigFilesSkipped)
		return
	}
	var bytes int64
	reasons := map[string]any{}
	paths := []string{}
	for _, it := range items {
		if it.Bytes != nil {
			bytes += *it.Bytes
		}
		n, _ := reasons[string(it.Reason)].(int)
		reasons[string(it.Reason)] = n + 1
		if len(paths) < skippedWarnPaths {
			paths = append(paths, it.Path)
		}
	}
	s.warn(contract.Warning{Code: contract.WarnConfigFilesSkipped,
		Message: "Some files of the Claude setup are not synced: .git folders, caches, Mac programs and files over the size limit.",
		Details: map[string]any{"count": len(items), "bytes": bytes, "reasons": reasons, "paths": paths}})
}
