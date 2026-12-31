package values

import (
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// OwnIn are the environment files of the project of the folder cwd in which this machine keeps another value of a name than the one
// that it was given last (values.md §6.2). A value that Lunafold made here for itself is none.
func (m *Machine) OwnIn(spaceID, cwd string) (files []string) {
	project, err := m.projectIn(spaceID, cwd)
	store, ok := m.records()
	if err != nil || !ok {
		return nil
	}
	recs, err := store.load()
	if err != nil {
		m.d.Logger.Warn("nobody knows which values this machine keeps", "err", err)
	}
	for ref, r := range recs {
		if ref.ValuesProject != project || r.Ended || len(r.Given) == 0 || r.Seen == nil {
			continue
		}
		given := r.Given[0]
		for name, line := range envfile.OwnOf(r.Seen, given, given) {
			if line != nil && !strings.HasPrefix(strings.TrimSpace(*line), envfile.Mark) && names(given, name) {
				files = append(files, ref.Name)
				break
			}
		}
	}
	slices.Sort(files)
	return files
}

func names(text []byte, name string) bool {
	_, ok := envfile.Parse(text).Get(name)
	return ok
}
