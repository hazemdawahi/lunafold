package events

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// NeverSyncedText replaces tool fields that name a never-synced path (stream.md §8.7, SEC-2).
const NeverSyncedText = "[never-synced file]"

// Redactor makes display copies of tool calls safe before they are sent.
type Redactor struct {
	mu     sync.RWMutex
	home   string
	spaces []spaceRule
	// Text, when set, redacts value detectors and the device's own secrets in every string
	// (state.md §14.3, §15.1; the detectors live with A2).
	Text func(string) string
	// Open, when set, is how many bytes at the end of a text could be the beginning of one of the device's own secrets.
	Open func(string) int
}

type spaceRule struct {
	root      string
	overrides gitignore.Matcher
}

// NewRedactor uses the spaces' roots and neverSyncOverrides; home scopes paths outside spaces.
func NewRedactor(home string, spaces []contract.LocalSpace) *Redactor {
	r := &Redactor{home: filepath.Clean(home)}
	r.SetSpaces(spaces)
	return r
}

// SetSpaces replaces the space list (paths as on this device).
func (r *Redactor) SetSpaces(spaces []contract.LocalSpace) {
	rules := make([]spaceRule, 0, len(spaces))
	for _, s := range spaces {
		var ps []gitignore.Pattern
		for _, p := range s.NeverSyncOverrides {
			ps = append(ps, gitignore.ParsePattern(p, nil))
		}
		rules = append(rules, spaceRule{root: filepath.Clean(s.Path), overrides: gitignore.NewMatcher(ps)})
	}
	r.mu.Lock()
	r.spaces = rules
	r.mu.Unlock()
}

// NeverSynced reports whether an absolute (or space-relative) path is on the never-synced list
// and not overridden by its space.
func (r *Redactor) NeverSynced(p string) bool {
	if p == "" {
		return false
	}
	clean := filepath.Clean(p)
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, s := range r.spaces {
		if rel, ok := under(s.root, clean); ok {
			if !contract.IsNeverSyncedHere(rel) {
				return false
			}
			return !s.overrides.Match(strings.Split(rel, "/"), false)
		}
	}
	if rel, ok := under(r.home, clean); ok {
		return contract.IsNeverSyncedHere(rel)
	}
	return contract.IsNeverSyncedHere(strings.TrimPrefix(filepath.ToSlash(clean), "/"))
}

func under(root, p string) (string, bool) {
	if root == "" || root == "." {
		return "", false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// ToolCall redacts one tool_call / tool_call_update object; ok is false when nothing changed.
func (r *Redactor) ToolCall(raw json.RawMessage) (json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	if !r.namesNeverSynced(m) {
		return nil, false
	}
	marker, _ := contract.Marshal(NeverSyncedText)
	for _, k := range []string{"rawInput", "rawOutput", "content"} {
		if _, ok := m[k]; ok {
			m[k] = marker
		}
	}
	out, err := contract.Marshal(m)
	if err != nil {
		return nil, false
	}
	return out, true
}

func (r *Redactor) namesNeverSynced(m map[string]json.RawMessage) bool {
	var locs []struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(m["locations"], &locs) == nil {
		for _, l := range locs {
			if r.NeverSynced(l.Path) {
				return true
			}
		}
	}
	var content []struct {
		Type string `json:"type"`
		Path string `json:"path"`
	}
	if json.Unmarshal(m["content"], &content) == nil {
		for _, c := range content {
			if c.Type == "diff" && r.NeverSynced(c.Path) {
				return true
			}
		}
	}
	var input map[string]any
	if json.Unmarshal(m["rawInput"], &input) == nil {
		for _, k := range pathKeys() {
			if s, ok := input[k].(string); ok && r.NeverSynced(s) {
				return true
			}
		}
	}
	return false
}

// pathKeys are the keys of a tool's input that hold a path, of every agent with a profile, and one that agents without a
// profile use.
var pathKeys = sync.OnceValue(func() []string {
	keys := []string{"filePath"}
	for _, p := range contract.AgentProfiles() {
		keys = append(keys, p.ToolPathKeys...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
})

// redactData applies tool-call and text redaction to canonical event data.
func (s *Sink) redactData(t contract.EventType, data json.RawMessage) (json.RawMessage, bool) {
	r := s.cfg.Redact
	if r == nil {
		return nil, false
	}
	changed := false
	switch t {
	case contract.EventACPUpdate:
		var d contract.AcpUpdateData
		if json.Unmarshal(data, &d) == nil {
			if k := updateKind(d.Update); k == "tool_call" || k == "tool_call_update" {
				if u, ok := r.ToolCall(json.RawMessage(d.Update)); ok {
					d.Update = contract.AcpSessionUpdate(u)
					if out, err := contract.Marshal(&d); err == nil {
						data, changed = out, true
					}
				}
			}
		}
	case contract.EventPermissionRequested:
		var d contract.PermissionRequestedData
		if json.Unmarshal(data, &d) == nil {
			if u, ok := r.ToolCall(json.RawMessage(d.ToolCall)); ok {
				d.ToolCall = contract.AcpToolCallUpdate(u)
				if out, err := contract.Marshal(&d); err == nil {
					data, changed = out, true
				}
			}
		}
	}
	if r.Text != nil {
		var v any
		if json.Unmarshal(data, &v) == nil {
			if nv, ok := mapStrings(v, r.Text); ok {
				if out, err := contract.Marshal(nv); err == nil {
					data, changed = out, true
				}
			}
		}
	}
	return data, changed
}

// mapStrings applies fn to every string in v; ok reports a change.
func mapStrings(v any, fn func(string) string) (any, bool) {
	switch x := v.(type) {
	case string:
		y := fn(x)
		return y, y != x
	case []any:
		changed := false
		for i, e := range x {
			if ne, ok := mapStrings(e, fn); ok {
				x[i], changed = ne, true
			}
		}
		return x, changed
	case map[string]any:
		changed := false
		for k, e := range x {
			if ne, ok := mapStrings(e, fn); ok {
				x[k], changed = ne, true
			}
		}
		return x, changed
	}
	return v, false
}
