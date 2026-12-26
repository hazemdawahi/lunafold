package sync

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// WalkIn is a Walk that goes only to these space paths, and to all that is below them. What the folders on the way say about them
// counts as in a Walk. An entry of a data folder's Folder is the same as there, but nobody hears of the files beside.
func (t *DataTree) WalkIn(ctx context.Context, paths []string, known func(path string) bool, fn func(DataEntry) error) error {
	if t.fs.stale() {
		return errRootMissing
	}
	w := t.walk(ctx, known, fn)
	t.over = map[string]bool{}
	var to way
	for _, p := range paths {
		to.add(t.Key(p))
	}
	err := w.toward(dataDir{opens: true, frame: &frame{fold: t.fold}}, &to)
	if t.indexes == nil {
		t.indexes = map[string]readIndex{}
	}
	maps.Copy(t.indexes, w.indexes)
	return err
}

// way is where a WalkIn goes from a folder: to all of it, or to what these names lead to (as DataTree.Key has them).
type way struct {
	all bool
	to  map[string]*way
}

func (y *way) add(p string) {
	for seg := range strings.SplitSeq(p, "/") {
		if y.all {
			return
		}
		if seg == "" {
			break
		}
		next := y.to[seg]
		if next == nil {
			if y.to == nil {
				y.to = map[string]*way{}
			}
			next = &way{}
			y.to[seg] = next
		}
		y = next
	}
	y.all, y.to = true, nil
}

// toward goes through folder d as far as to leads. Without an own look at an error: dir meets the same one.
func (w *dataWalk) toward(d dataDir, to *way) error {
	if to.all {
		return w.dir(d)
	}
	fd, err := w.t.fs.openDir(d.name, false)
	if err != nil {
		return w.dir(d)
	}
	defer closeDir(fd)
	names, err := readDirNames(fd)
	if err != nil {
		return w.dir(d)
	}
	if d.name == "" {
		w.t.empty = len(names) == 0
	}
	if d = w.ruled(d, names); d.stays {
		return w.dir(d)
	}
	if !d.ignored && d.name != "" && w.known != nil && w.known(d.nfc) {
		w.t.over[d.nfc] = true
	}
	type kid struct {
		name, order string
		st          localStat
		to          *way
	}
	var kids []kid
	for _, n := range names {
		next := to.to[w.t.Key(n)]
		if next == nil {
			continue
		}
		if st, err := statAt(fd, n); err == nil && st.Kind == kindFile {
			kids = append(kids, kid{n, n, st, next})
		} else if err == nil && st.Kind == kindDir {
			kids = append(kids, kid{n, n + "/", st, next})
		}
	}
	slices.SortFunc(kids, func(a, b kid) int { return strings.Compare(a.order, b.order) })
	for _, k := range kids {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		c := d.child(fd, k.name, k.st)
		if k.st.Kind == kindFile {
			err = w.file(fd, d, c, k.name, k.st)
		} else if k.name == ".git" || k.to.all {
			err = w.sub(d, c, k.name)
		} else if c, ok := w.into(d, c, k.name); ok {
			err = w.toward(c, k.to)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Stays reports which of these files, data that is there with its size, the rules leave on this device now: a line of
// .lunafoldignore, or a private name (data.md §2.1, rows 1 and 8). A file that is an ordinary one by now is none of them.
func (t *DataTree) Stays(ctx context.Context, files map[string]int64) (map[string]bool, error) {
	r := &OwnRules{w: t.walk(ctx, nil, nil)}
	root := ownDir{dataDir: dataDir{opens: true, frame: &frame{fold: t.fold}}, in: true}
	if err := r.enter(&root); err != nil {
		return nil, err
	}
	r.way = []ownDir{root}
	out := map[string]bool{}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		f, ok, err := r.facts(p, files[p], true)
		if err != nil {
			return nil, err
		}
		if row, class := contract.DataRule(f); !ok || row == 1 || class == contract.DataStays {
			out[p] = true
		}
	}
	return out, nil
}
