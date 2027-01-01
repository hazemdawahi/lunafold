package sync

import (
	"maps"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The news of `lunafold status` that no other look at the folder can find again: a git branch that was kept, and a delete that did not
// go through. They outlive a restart until the person saw them once (Syncer.Seen).

// isNews reports whether key is that of such a warning.
func isNews(key string) bool {
	code, _, _ := strings.Cut(key, "\x00")
	return code == string(contract.WarnConflictBranch) || code == string(contract.WarnDeleteKept)
}

// noteUnseen writes down which of them wait for the person's eyes.
func (e *engine) noteUnseen() {
	now := map[string]contract.Warning{}
	e.mu.Lock()
	for k, w := range e.st.warnings {
		if isNews(k) && e.seenNews[k] != w.Message {
			now[k] = w
		}
	}
	maps.DeleteFunc(e.seenNews, func(k, _ string) bool { _, there := e.st.warnings[k]; return !there })
	e.mu.Unlock()
	if !maps.EqualFunc(now, e.meta.Unseen, func(a, b contract.Warning) bool { return a.Message == b.Message }) {
		e.meta.Unseen, e.metaDirty = now, true
	}
}

// restoreUnseen raises those of a previous run.
func (e *engine) restoreUnseen() {
	for k, w := range e.meta.Unseen {
		if code, key, ok := strings.Cut(k, "\x00"); ok && isNews(k) {
			e.warn(contract.WarningCode(code), key, w.Message, w.Details)
		}
	}
}

// sawNews says that the person has seen all that there is now.
func (e *engine) sawNews() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seenNews = map[string]string{}
	for k, w := range e.st.warnings {
		if isNews(k) {
			e.seenNews[k] = w.Message
		}
	}
}
