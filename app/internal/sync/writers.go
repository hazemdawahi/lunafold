package sync

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var _ contract.ProjectFilesTeller = (*Syncer)(nil)

var (
	errIndexOld = errors.New("sync: the index of the space was not read, or is older than what is asked")
	errNoFolder = errors.New("sync: the folder is a link or a file, or lies behind one")
)

// ProjectFiles implements contract.ProjectFilesTeller (environment.md §11.3).
func (s *Syncer) ProjectFiles(ctx context.Context, ns, folder string, seq int64) (files []contract.ProjectFile, known bool) {
	e := s.engine(ns)
	if e == nil {
		return nil, false
	}
	var writers [][2]string // of each file, and whose bytes it has
	err := e.call(ctx, func(context.Context) error {
		if !e.meta.Materialized || e.appliedSeq() < seq {
			return errIndexOld
		}
		// The names on this disk, as it compares them.
		disk := e.diskFold()
		in := contract.DiskKey(folder, disk)
		for p, r := range e.recs {
			// The record of a file whose change waits for review is still that of the version on the disk.
			if !r.observed() || !r.remote() || r.Kind == contract.EntryDir {
				continue
			}
			name := cmp.Or(r.LocalName, p)
			key := contract.DiskKey(name, disk)
			if folder != "" && isUnder(in, key) {
				return errNoFolder
			}
			if !isUnder(key, in) {
				continue
			}
			if _, _, git := gitDirOf(p); git {
				continue
			}
			files = append(files, contract.ProjectFile{Path: p, Name: name, Kind: r.Kind, Exec: r.Exec,
				Size: r.Size, Version: r.Version, ContentID: r.ContentID, Target: r.Target})
			writers = append(writers, [2]string{r.Writer, r.maker()})
		}
		return nil
	})
	if err != nil {
		return nil, false
	}
	self, _ := s.id.id()
	if s.deps.Book != nil {
		self = s.deps.Book.Me() // the welcome is not signed
	}
	own := map[string]bool{} // here, since the first question about a new device asks the router
	for i, by := range writers {
		for _, w := range by {
			if _, asked := own[w]; !asked {
				if own[w], known = s.devices.computer(ctx, w, self); !known {
					return nil, false
				}
			}
			files[i].Strange = files[i].Strange || !own[w]
		}
	}
	slices.SortFunc(files, func(a, b contract.ProjectFile) int { return cmp.Compare(a.Path, b.Path) })
	return files, true
}

// CopyFiles implements contract.ProjectFilesTeller (environment.md §11.3).
func (s *Syncer) CopyFiles(ctx context.Context, ns, folder, into string, files []contract.ProjectFile) error {
	e := s.engine(ns)
	if e == nil {
		return errIndexOld
	}
	var disk *localFS
	if err := e.call(ctx, func(context.Context) error { disk = e.fs; return nil }); err != nil || disk == nil {
		return cmp.Or(err, errIndexOld)
	}
	root, err := os.OpenRoot(into)
	if err != nil {
		return err
	}
	defer root.Close()
	above := 0
	if folder != "" {
		above = strings.Count(folder, "/") + 1
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		to := strings.Join(strings.Split(f.Name, "/")[above:], "/")
		if err := root.MkdirAll(path.Dir(to), 0o700); err != nil {
			return err
		}
		if err := copyExact(disk, root, f, to); err != nil {
			return err
		}
	}
	return nil
}

// copyExact copies one file or link of disk, and fails when it is not the one that f names.
func copyExact(disk *localFS, root *os.Root, f contract.ProjectFile, to string) error {
	if f.Kind == contract.EntrySymlink {
		if target, err := disk.readlink(f.Name); err != nil || target != f.Target {
			return cmp.Or(err, errFileChanged)
		}
		return root.Symlink(f.Target, to)
	}
	from, st, err := disk.openFile(f.Name)
	if err != nil {
		return err
	}
	defer from.Close()
	mode := os.FileMode(0o600)
	if f.Exec {
		mode = 0o700
	}
	out, err := root.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	d, err := digestReader(io.TeeReader(from, out), st.Size)
	if err == nil && d.ContentID != f.ContentID {
		err = errFileChanged
	}
	return cmp.Or(err, out.Close())
}

// nameWriters says of each file of batch whose bytes it has, when another device wrote the same ones and this computer
// renamed, copied or only touched them (state.md §4.1). Of all that have them the oldest counts, and before that a file
// that this computer wrote itself. What a server sends is a server's. With a list of its projects it says this too, of those
// files of git's alone where it counts once a program moved their repository (makerCounts).
func (e *engine) nameWriters(batch []change) {
	if !e.laptop() && e.mine() == nil {
		return
	}
	self, same := e.deviceID(), map[string]*record{}
	for _, c := range batch {
		if c.op == contract.OpPut && (c.kind == contract.EntrySymlink || c.digest.Size > 0) && (e.laptop() || makerCounts(c.path)) {
			same[c.contentID()] = nil
		}
	}
	age := func(r *record) int64 {
		if r.Writer == self && r.BytesFrom == "" {
			return 0
		}
		return r.Version
	}
	look := func(r *record) {
		if old, ok := same[r.ContentID]; ok && r.remote() && (old == nil ||
			cmp.Or(cmp.Compare(age(r), age(old)), cmp.Compare(r.BytesFrom, old.BytesFrom), cmp.Compare(r.Writer, old.Writer)) < 0) {
			same[r.ContentID] = r
		}
	}
	if len(same) > 0 {
		for _, r := range e.recs {
			look(r)
		}
		for _, r := range e.former {
			look(r.record)
		}
	}
	for i, c := range batch {
		batch[i].bytesFrom = ""
		if r := same[c.contentID()]; c.op == contract.OpPut && r != nil && age(r) > 0 {
			batch[i].bytesFrom = r.maker()
		}
	}
}
