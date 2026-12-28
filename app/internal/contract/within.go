package contract

import (
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// WithinCases is examples/state/WithinCases.json: the rule of server-projects.md §1 by its cases. Go and TypeScript run them all.
type WithinCases struct {
	Cases []WithinCase `json:"cases"`
}

// WithinCase is one of them.
type WithinCase struct {
	Name   string   `json:"name"`
	Within []string `json:"within"`
	Path   string   `json:"path"`
	// Kind is an EntryKind, or "delete" for a change that does not say what it deletes.
	Kind            string `json:"kind"`
	CaseInsensitive bool   `json:"caseInsensitive"`
	In              bool   `json:"in"`
}

// Within answers which paths of a space belong to a server with a list of projects (server-projects.md §1).
type Within struct {
	all, fold bool
	at, above map[string]bool
}

// NewWithin takes the list of a server: nil stands for the whole linked folder, an empty one for no project. caseInsensitive is
// the space's flag.
func NewWithin(list []string, caseInsensitive bool) *Within {
	w := &Within{all: list == nil, fold: caseInsensitive, at: map[string]bool{}, above: map[string]bool{"": true}}
	for _, p := range list {
		p = w.key(p)
		w.at[p], w.all = true, w.all || p == ""
		for d := folderOf(p); d != ""; d = folderOf(d) {
			w.above[d] = true
		}
	}
	return w
}

func (w *Within) key(p string) string {
	if w.fold {
		return strings.ToLower(p) // fold(p) of state.md §5.3
	}
	return p
}

// Has reports whether path p belongs to it. folder: p is a folder, or a delete, which does not say what it deletes.
func (w *Within) Has(p string, folder bool) bool {
	if w.all {
		return true
	}
	p = w.key(p)
	for q := p; q != ""; q = folderOf(q) {
		if w.at[q] {
			return true
		}
	}
	if folder && w.above[p] {
		return true
	}
	dir := folderOf(p)
	name := strings.TrimPrefix(p[len(dir):], "/")
	return (name == ".gitignore" || name == ".lunafoldignore") && w.above[dir]
}

// folderOf is the folder that p lies in, "" for the linked one.
func folderOf(p string) string { return p[:max(0, strings.LastIndexByte(p, '/'))] }

// WithinText is a list as the query `within` has it (files-api.md §7.1), and WithinChars its length in the address, which
// ServerProjectsMaxChars bounds.
func WithinText(list []string) string {
	if list == nil {
		list = []string{}
	}
	b, _ := json.Marshal(list)
	return string(b)
}

func WithinChars(list []string) int { return len(url.QueryEscape(WithinText(list))) }

// WithinLists are the lists of a server's spaces by their ids, as the query `within` of the question for environment values
// has them (values.md §6.1). A space that does not fit any more is left out: the router then names no project of it.
func WithinLists(lists map[string][]string) string {
	fit := map[string]json.RawMessage{}
	text := "{}"
	for _, ns := range slices.Sorted(maps.Keys(lists)) {
		fit[ns] = json.RawMessage(WithinText(lists[ns]))
		b, _ := json.Marshal(fit)
		if len(url.QueryEscape(string(b))) > 2*ServerProjectsMaxChars {
			delete(fit, ns)
			continue
		}
		text = string(b)
	}
	return text
}
