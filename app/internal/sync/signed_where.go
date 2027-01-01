package sync

import (
	"slices"
	"strings"
)

// where says in which folder the files are whose deletes wait, as the line of deletesLine does. place is "" when they are in more
// than one: then folders has the first two that lie right in the space, and count says how many there are.
func (s *stampBook) where() (place string, folders []string, count int64, err error) {
	files, err := s.heldPaths(func(d *heldDelete) bool { return !d.Said && !d.Dir })
	if place = commonFolder(files); err != nil || place != "" {
		return place, nil, 0, err
	}
	for _, p := range files { // sorted, but "a-b/x" stands before "a/x"
		if top, _, in := strings.Cut(p, "/"); in && !slices.Contains(folders, top) {
			folders = append(folders, top)
		}
	}
	return "", folders[:min(len(folders), 2)], int64(len(folders)), nil
}
