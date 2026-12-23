package sync

import (
	"context"
	"errors"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// OwnRules answers for single paths what a walk of a DataTree says about the files that it finds. A version that comes from
// elsewhere, or that somebody asks for, is held against it (data.md §3): the rules of the other device are not this one's.
type OwnRules struct {
	w *dataWalk
	// way are the folders on the way to the last path, the root first: paths come in their order, so each folder is read once.
	way []ownDir
}

// ownDir is the folder seg of the one before it. in: a walk goes into it.
type ownDir struct {
	dataDir
	seg string
	in  bool
}

// OpenOwnRules opens the rules of a space, as its looks use them.
func OpenOwnRules(ctx context.Context, o DataTreeOptions) (*OwnRules, error) {
	t, err := OpenDataTree(o)
	if err != nil {
		return nil, err
	}
	r := &OwnRules{w: t.walk(ctx, nil, nil)}
	root := ownDir{dataDir: dataDir{opens: true, frame: &frame{fold: t.fold}}, in: true}
	if err := r.enter(&root); err != nil {
		t.Close()
		return nil, err
	}
	r.way = []ownDir{root}
	return r, nil
}

func (r *OwnRules) Close() error { return r.w.t.Close() }

// Takes reports whether a data set may have a file of size bytes at a space path: a walk that found one there that is data
// already would call it data. A path that a rule leaves out, that git ignores and no name says is data, or that git tracks, is
// not the data layer's. What is there stays there, and a new name for it would take it out of its rule (state.md §8.1). An
// index that cannot be read for certain keeps nothing away: it is often one that is still on its way here.
func (r *OwnRules) Takes(p string, size int64) (bool, error) {
	if err := r.w.ctx.Err(); err != nil {
		return false, err
	}
	if err := validRel(p); err != nil || p == "" {
		return false, err
	}
	segs := strings.Split(p, "/")
	folders, store := segs[:len(segs)-1], slices.Index(segs, ".git")
	if store >= 0 { // the rule names what counts in there
		folders = segs[:store]
	}
	d, err := r.folder(folders)
	if err != nil || !d.in {
		return false, err
	}
	f := contract.DataFacts{Path: p, Size: size}
	if store >= 0 {
		if _, ok := r.w.into(d.dataDir, d.below(".git"), ".git"); !ok {
			return false, nil
		}
	} else {
		c := d.below(segs[len(segs)-1])
		if f = r.w.judge(d.dataDir, c, size, r.w.isLFS(d.dataDir, c), true); f.Git == contract.DataGitUnsure {
			f.Git = contract.DataGitUntracked
		}
	}
	_, class := contract.DataRule(f)
	return class == contract.DataYes || class == contract.DataNeeded, nil
}

// folder is the folder with these names as a walk comes to it.
func (r *OwnRules) folder(segs []string) (ownDir, error) {
	n := 0
	for n < len(segs) && n+1 < len(r.way) && r.way[n+1].seg == segs[n] {
		n++
	}
	r.way = r.way[:n+1]
	for _, seg := range segs[n:] {
		d := ownDir{seg: seg}
		if up := r.way[len(r.way)-1]; up.in {
			if d.dataDir, d.in = r.w.into(up.dataDir, up.below(seg), seg); d.in {
				if err := r.enter(&d); err != nil {
					return d, err
				}
			}
		}
		r.way = append(r.way, d)
	}
	return r.way[len(r.way)-1], nil
}

// enter reads what a folder says about what is in it. One that is not there yet, or that is something else, says nothing.
func (r *OwnRules) enter(d *ownDir) error {
	var names []string
	fd, err := r.w.t.fs.openDir(d.name, false)
	if err == nil {
		names, err = readDirNames(fd)
		unix.Close(fd)
	}
	var up *unsafePathError
	var nd *notDirError
	if err != nil && !isNotExist(err) && !errors.As(err, &up) && !errors.As(err, &nd) {
		return err
	}
	d.dataDir = r.w.ruled(d.dataDir, names)
	return nil
}

// below is the entry name of folder d, which need not be there.
func (d dataDir) below(name string) dataDir {
	d.name, d.nfc = joinPath(d.name, name), joinPath(d.nfc, nfc(name))
	return d
}
