package sync

import (
	"context"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// rulesFirst applies the rule files of a first copy ahead of all else in phases, the ones of a folder before those below it, and
// takes them out: what they exclude never comes to this disk (state.md §10.1, D-708). A space can have old entries of a folder
// that is ignored by now, also of files that were deleted in there since.
func (e *engine) rulesFirst(ctx context.Context, phases [][]applyItem) error {
	isRule := func(it applyItem) bool {
		return it.initial && it.entry != nil && it.entry.Kind == contract.EntryFile && isRuleFile(it.path)
	}
	above := map[string]bool{} // the folders that they are in
	for _, list := range phases {
		for _, it := range list {
			for d := it.path; isRule(it) && d != ""; {
				d = parentOf(d)
				above[d] = true
			}
		}
	}
	if len(above) == 0 {
		return nil
	}
	var first [][]applyItem // by depth: a folder is judged by the rules of those above it
	for ph, list := range phases {
		var rest []applyItem
		for _, it := range list {
			at := strings.Count(it.path, "/")
			if it.isDir() && above[it.path] {
				at++
			} else if !isRule(it) {
				rest = append(rest, it)
				continue
			}
			first = append(first, make([][]applyItem, max(0, at+1-len(first)))...)
			first[at] = append(first[at], it)
		}
		phases[ph] = rest
	}
	for _, list := range first {
		if err := e.applyPhase(ctx, applyMain, list); err != nil {
			return err
		}
	}
	return nil
}
