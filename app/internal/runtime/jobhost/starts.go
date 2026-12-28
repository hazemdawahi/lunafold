package jobhost

import "github.com/hazemdawahi/lunafold/app/internal/runtime/starts"

// ForStarts is h as the starts of other devices use it (jobs.md §13); the zero value for nil.
func (h *Host) ForStarts() starts.Host {
	if h == nil {
		return starts.Host{}
	}
	return starts.Host{Dir: h.Dir, Store: h.Store, Shell: h.Shell, Changed: h.Changed, Running: h.Running}
}
