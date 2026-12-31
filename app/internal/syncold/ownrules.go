package sync

import (
	"context"
	"errors"
	"slices"
	"strings"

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
// already would call it data. A path that a rule leaves out, that git ignores and no name says is data, or that git tracks as an
// ordinary file, is not the data layer's. What is there stays there, and a new name for it would take it out of its rule
// (state.md §8.1). An index that cannot be read for certain keeps nothing away: it is often one that is still on its way here.
func (r *OwnRules) Takes(p string, size int64) (bool, error) {
	f, ok, err := r.facts(p, size, true)
	if f.Git == contract.DataGitUnsure {
		f.Git = contract.DataGitUntracked
	}
	return ok && isData(f), err
}

func isData(f contract.DataFacts) bool {
	_, class := contract.DataRule(f)
	return class == contract.DataYes || class == contract.DataNeeded
}

// facts are what the rule asks about a file of size bytes at a space path; ok is false where a walk does not look. known: it is
// data already.
func (r *OwnRules) facts(p string, size int64, known bool) (f contract.DataFacts, ok bool, err error) {
	if err := r.w.ctx.Err(); err != nil {
		return f, false, err
	}
	if err := validRel(p); err != nil || p == "" || windowsGit(p) || r.w.t.o.elsewhere(p, false) {
		return f, false, err
	}
	segs := strings.Split(p, "/")
	folders, store := segs[:len(segs)-1], slices.Index(segs, ".git")
	if store >= 0 { // the rule names what counts in there
		folders = segs[:store]
	}
	d, err := r.folder(folders)
	if err != nil || !d.in {
		return f, false, err
	}
	if store >= 0 {
		_, ok := r.w.into(d.dataDir, d.below(".git"), ".git")
		return contract.DataFacts{Path: p, Size: size}, ok, nil
	}
	c := d.below(segs[len(segs)-1])
	return r.w.judge(d.dataDir, c, size, r.w.isLFS(d.dataDir, c), known), true, nil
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
		closeDir(fd)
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
