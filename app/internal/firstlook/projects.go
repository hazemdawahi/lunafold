package firstlook

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// Projects are what syncs as one in o.Folder, the last used first (keep-here.md §9). It answers within setupLookMs with what was
// seen by then. The folder itself is none of them: only what lies in it can stay on one computer.
func Projects(ctx context.Context, o Options) (contract.FolderProjects, error) {
	answer, done := context.WithTimeout(ctx, lookEnd)
	defer done()
	look, stop := context.WithTimeout(ctx, lookFor)
	defer stop()
	out, ok := try(answer, func() contract.FolderProjects {
		f := newFinder(o)
		f.sessions(look)
		dir := f.shown(real(o.Folder))
		f.walk(look, []string{dir})
		return f.listed(look, dir)
	})
	if !ok {
		return out, cmp.Or(ctx.Err(), errors.New("the disk does not answer"))
	}
	return out, nil
}

func (f *finder) listed(look context.Context, dir string) contract.FolderProjects {
	out := contract.FolderProjects{Projects: []contract.FolderProject{}, Complete: look.Err() == nil}
	if f.places[dir].repo { // all of it is one
		return out
	}
	for at, used := range f.units(dir, f.tucked...) {
		rel, err := filepath.Rel(dir, at)
		if err != nil {
			continue
		}
		one := contract.FolderProject{Path: norm.NFC.String(filepath.ToSlash(rel)), Name: norm.NFC.String(filepath.Base(at))}
		if _, alone := keephere.WholeOf(dir, one.Path); !alone { // its history lies in another folder of dir
			out.More++
			continue
		}
		if ms := time.Unix(0, used).UnixMilli(); used > 0 {
			one.LastUsedAt = &ms
		} else if ms = changedAt(at); ms > 0 {
			one.LastUsedAt = &ms
		}
		out.Projects = append(out.Projects, one)
	}
	used := func(p contract.FolderProject) int64 {
		if p.LastUsedAt == nil {
			return 0
		}
		return *p.LastUsedAt
	}
	slices.SortFunc(out.Projects, func(a, b contract.FolderProject) int {
		return cmp.Or(cmp.Compare(used(b), used(a)), cmp.Compare(a.Path, b.Path))
	})
	n := min(len(out.Projects), contract.SetupKeepListMax)
	out.More += len(out.Projects) - n
	out.Projects = out.Projects[:n]
	return out
}

// changedAt is when somebody last worked in the folder dir, in milliseconds, as far as the folder itself says it.
func changedAt(dir string) (ms int64) {
	for _, name := range []string{"", ".git/index", ".git/logs/HEAD"} {
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); err == nil && info.ModTime().Before(time.Now()) {
			ms = max(ms, info.ModTime().UnixMilli())
		}
	}
	return ms
}
