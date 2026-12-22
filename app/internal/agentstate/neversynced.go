package agentstate

import (
	"slices"
	"strings"
	"unicode"
)

// NamesPrivate reports whether an ACP tool call names a file whose contents must stay on this device: one of the never-synced
// list, by the rule by which events lose them (stream.md §8.7), or one that private knows. It looks at the title too, since
// an agent can say there alone which command it runs, and takes "HEAD:.env" apart. An adapter that writes a record of its
// own asks before it writes.
func NamesPrivate(update map[string]any, private func(path string) bool) bool {
	if namesNeverSynced(update) {
		return true
	}
	var looks func(v any, key string) bool
	looks = func(v any, key string) bool {
		switch x := v.(type) {
		case string:
			return !contentKeys[key] && key != "oldText" && key != "newText" && slices.ContainsFunc(strings.FieldsFunc(x, func(r rune) bool {
				return unicode.IsSpace(r) || strings.ContainsRune("\"'`;|&<>(){}=,:", r)
			}), func(word string) bool { return neverSyncedPath(word) || private(word) })
		case []any:
			return slices.ContainsFunc(x, func(e any) bool { return looks(e, key) })
		case map[string]any:
			for k, e := range x {
				if looks(e, k) {
					return true
				}
			}
		}
		return false
	}
	return looks(update, "")
}
