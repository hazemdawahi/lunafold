package starts

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
)

// Spans are the projects in which a command of a start has something to do, each once: one that runs comes before one that
// ended and has no endSeq yet, and that before a start that waits. The notes on the disk know it all, so it is right at once
// after a restart of this program. A command that ended meanwhile runs until the first look at the jobs.
func (s *Starts) Spans() []datasync.JobSpan {
	s.mu.Lock()
	type at struct {
		j       *one
		span    datasync.JobSpan
		cwd     string
		project *string
	}
	var in []at
	for _, j := range s.sorted() {
		p := at{j: j, span: datasync.JobSpan{SpaceID: j.SpaceID, State: datasync.JobWaits}, cwd: j.Cwd, project: j.project}
		switch {
		case j.State == waits:
			p.span.Waits = true
		case j.State == launching, j.State == started && j.EndedAt == 0:
			p.span.State, p.span.Began = datasync.JobRuns, time.UnixMilli(j.StartedAt)
		case j.State == started && j.EndSeq == 0:
			p.span.State, p.span.Began, p.span.Ended = datasync.JobEnded, time.UnixMilli(j.StartedAt), time.UnixMilli(j.EndedAt)
		default:
			continue
		}
		if !j.projectAt.IsZero() && s.now().Sub(j.projectAt).Abs() >= lookEvery {
			p.project = nil
		}
		in = append(in, p)
	}
	s.mu.Unlock()

	var out []datasync.JobSpan
	for _, p := range in {
		if p.project == nil { // it is asked for with each file
			root, at := s.project(p.span.SpaceID, p.cwd), time.Time{}
			if p.span.State == datasync.JobWaits { // its files can still come
				at = s.now()
			}
			p.project = &root
			s.mu.Lock()
			p.j.project, p.j.projectAt = &root, at
			s.mu.Unlock()
		}
		p.span.Root = *p.project
		i := slices.IndexFunc(out, func(o datasync.JobSpan) bool { return o.SpaceID == p.span.SpaceID && o.Root == p.span.Root })
		if i < 0 {
			out = append(out, p.span)
			continue
		}
		o := &out[i]
		if o.Began.IsZero() || !p.span.Began.IsZero() && p.span.Began.Before(o.Began) {
			o.Began = p.span.Began
		}
		if p.span.Ended.After(o.Ended) {
			o.Ended = p.span.Ended
		}
		o.Waits = o.Waits || p.span.Waits
		if order(p.span.State) < order(o.State) {
			o.State = p.span.State
		}
	}
	for i := range out {
		if out[i].State != datasync.JobEnded { // the two say more of that state alone
			out[i].Ended, out[i].Waits = time.Time{}, false
		}
	}
	slices.SortFunc(out, func(a, b datasync.JobSpan) int {
		return cmp.Or(strings.Compare(a.SpaceID, b.SpaceID), strings.Compare(a.Root, b.Root))
	})
	return out
}

func order(state string) int {
	return slices.Index([]string{datasync.JobRuns, datasync.JobEnded, datasync.JobWaits}, state)
}

// RunsIn reports whether a command of a start runs in the project at root, or in one below or above it. root can be a file too.
func (s *Starts) RunsIn(spaceID, root string) bool {
	return slices.ContainsFunc(s.Spans(), func(p datasync.JobSpan) bool {
		return p.State == datasync.JobRuns && p.SpaceID == spaceID &&
			(p.Root == root || p.Root == "" || root == "" || isBelow(root, p.Root) || isBelow(p.Root, root))
	})
}
