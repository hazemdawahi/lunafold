package data

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/maphash"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/text/unicode/norm"
)

// Look is what a look at a space found out.
type Look struct {
	// Changes are all that the record keeper has not answered yet: the moves, then the rest, each by path.
	Changes []contract.DataChange
	// Needed are the files a session waits for (data.md §2.1, rows 3 and 5).
	Needed []string
	// Waiting counts the files that changed and are not settled. Look again at Next when there are any, which is when the youngest
	// of them has rested.
	Waiting int
	Next    time.Time
	// Open: a database waits for the program that has it open, and nothing on the disk changes when that one closes it (settle). So
	// somebody looks again.
	Open bool
	// Again are the paths that the next look goes to as well, whatever changed until then (How.Paths).
	Again []string
	// Part are the data sets whose next version lacks files that could not be read yet.
	Part []string
	// Fresh are the files and the data sets of which this look cannot say how they are: those that Waiting counts, those that
	// Lunafold itself changes now, and those of Left that it went to.
	Fresh []contract.FreshFile
	// Left are the files that no manifest can hold, with the rule their name breaks, and those that cannot be read. A folder that
	// cannot be read ends in "/".
	Left map[string]string
	// Ordinary are the files of data sets here that the rule does not call data any more. The records keep them, so nobody
	// takes them for deleted: the file sync has to have them first, and the answer to a drop then ends the record.
	Ordinary []string
	// Ran are the projects, as folders of the space, in which a command ran at some moment of this look (Job): it may not have
	// seen all that is there.
	Ran []string
	// Other: the folder is another one than the records were about, so a file here can come from no version of theirs (data.md §4.3).
	Other bool
}

// sight is what the last look at a space saw: when, and by a hash of their path the files whose time alone does not say that
// they are settled, and since when each file that is not settled has been waiting.
type sight struct {
	at    time.Time
	whole time.Time // when the last one began that went everywhere
	waits map[uint64]wait
	late  map[uint64]time.Time
	// left and needed are those of the Look.
	left   map[string]string
	needed []string
}

// wait is how such a file looked, and since when. unseen is when the last look at everything began that did not see it like this, the
// zero value when this process had none: a look at some paths says nothing of the others.
type wait struct {
	stat          uint64
	since, unseen time.Time
}

var seed = maphash.MakeSeed()

// view is one look at a space.
type view struct {
	l   *Layer
	id  string
	t   *lfsync.DataTree
	k   contract.DataKeeper
	how How
	now time.Time
	// scope is where the look goes (How.Paths), nil for everywhere.
	scope map[string]bool
	last  *sight // nil: the first look of this process
	look  Look

	// recs, steps, copies and files are the records as the look began; files are sorted by path.
	recs   map[string]*set
	let    map[string]letGo
	steps  map[string]contract.DataStep
	copies map[string]contract.ConflictOf
	files  []file
	// fresh: no look saw this tree yet, so what is missing in it was not deleted (state.md §9). other: the records are of
	// another tree, and nothing here comes from the versions they name.
	fresh, other bool
	// differs are the recorded files that the walk found changed; aged those that are recorded without the time of WentBack.
	differs []*file
	aged    []stat
	// Of the commands (How.Job): ran are the projects in which one ran at some moment of this look, ends those in which the last one
	// had ended when the look came there, with Job.Ended. told has, by project, the end after which a look has said what was gone.
	// byFile are the recorded files by themselves (same); nil: not needed yet.
	ran    map[string]bool
	ends   map[string]int64
	told   map[string]int64
	byFile map[contract.DataStat]*file

	sets    map[string]*found
	loose   map[string][]lfsync.DataEntry // the small files of a data folder that are in no data set yet, by path
	small   map[string]int                // all small files of a data folder
	unknown map[string]bool               // nobody can say what is at or below these paths
	names   map[string]bool               // the new files, by DataTree.Key; nil: not needed yet
	waits   map[uint64]wait
	late    map[uint64]time.Time

	open  map[string]bool // files open for writing, by DataTree.Key; nil: not asked yet
	mute  bool            // it was asked, and nobody can say
	queue []saving
	read  int64 // bytes read for what is in queue
}

type stat struct {
	path string
	st   contract.DataStat
	// ctime is DataEntry.CtimeNs, 0 for a file that Lunafold placed and no look saw since.
	ctime int64
}

// file is a file as the records have it.
type file struct {
	stat
	set  string
	seen bool // by the walk
	// Of a file that the walk did not find: hidden, nobody may look for it, or could. asked: only whether it is still there. drops:
	// when it is gone, this device only has no copy (Job). counts: when it is gone, a command deleted it, and gone: it is.
	hidden, asked, drops, counts, gone bool
}

// found is what a look found of one data set.
type found struct {
	path    string
	kind    contract.DataKind
	rec     *set // nil: a new one
	files   int  // recorded files
	changed []lfsync.DataEntry
	gone    []*file
	left    []*file           // they have a data set of their own from now on, or a rule keeps them here
	out     []string          // files of a pack that are in it no more: the file sync has them, or a data set of their own had
	shut    []string          // on a server: lines whose files this device gives to nobody any more (data.md §3)
	alone   map[string]alone  // of those, what the data sets of their own had
	of      string            // the text that this file had in its pack, from which it grew
	same    *contract.DataSet // the one changed file has the bytes of this version
	saved   bool              // the records follow what was found
}

// alone is a file with a data set of its own that went, while its folder's pack has a line of that path.
type alone struct {
	at    int64    // its time, in milliseconds
	texts []string // when it was made here: what it had in it, by content ids
}

// other reports whether that line is somebody else's file, and no older text of this one: it is newer, or this one never had its text.
func (a alone) other(line contract.DataFile) bool {
	return a.at > 0 && line.MtimeMs > a.at || a.texts != nil && !slices.Contains(a.texts, line.ContentID())
}

// saving is a change of the records of the data sets at paths.
type saving struct {
	paths []string
	fn    func(r *records) error
}

// How says how a look looks. The zero value goes through all of the folder, and a file counts once it settled.
type How struct {
	// Now takes a file as it is: nothing works in the space any more, as when its server is about to stop. One that a program
	// still has open waits as ever, and so does a delete, by which nothing is lost.
	Now bool
	// Paths are what changed since the last look, as space paths of files and folders, together with the Again of that look: this
	// one goes only there. None: anything. The first look, and one at another tree, goes everywhere too.
	Paths []string
	// Job says what the commands of the owner's other computers do in the project of a space path, on a Windows PC, as it is at that
	// moment. nil: everything may be opened, at any time.
	Job func(path string) Job
}

// Job says when a file that git ignores may be opened on a Windows PC (data.md §5.2): no program there can put a new file in the
// place of one that is open. Its times are in nanoseconds since 1970.
type Job struct {
	State JobState
	// Root is the project that State is of, as a folder of the space.
	Root string
	// Since is when the command began that ended first: only what the disk changed since counts. Ended is when the last one ended:
	// what is gone in the first whole look after that is what they deleted, and what goes later the person removed.
	Since, Ended int64
	// Waits: the start of a command waits, also beside one that ended.
	Waits bool
	// Results: the path is in a folder for results, of which a start does not wait for what is new there.
	Results bool
}

type JobState int

const (
	NoJob    JobState = iota
	JobWaits          // the start of a command waits
	JobEnded          // and its results are not all told yet
	JobRuns
)

// May is DataTree.May.
func (j Job) May(ignored bool) (since int64, ok bool) {
	switch {
	case j.State == JobRuns:
		return 0, false
	case !ignored:
		return 0, true
	}
	return j.Since, j.State == JobEnded || j.State == JobWaits && !j.Results
}

// Look finds what changed in a space's data since the last look, reads what settled, and returns all that the record keeper
// has to hear. A file whose size, time and inode are the recorded ones is not read.
func (l *Layer) Look(ctx context.Context, spaceID string, t *lfsync.DataTree, k contract.DataKeeper) (Look, error) {
	return l.LookAs(ctx, spaceID, t, k, How{})
}

// LookAs is a Look as how says.
func (l *Layer) LookAs(ctx context.Context, spaceID string, t *lfsync.DataTree, k contract.DataKeeper, how How) (_ Look, failed error) {
	l.looking.Lock()
	defer l.looking.Unlock()
	tree, err := t.Identity()
	if err != nil {
		return Look{}, err
	}
	l.mu.Lock()
	touched := l.touched[spaceID]
	delete(l.touched, spaceID)
	l.mu.Unlock()
	defer func() {
		if failed != nil {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.touch(spaceID, touched...)
		}
	}()
	if len(how.Paths) > 0 {
		how.Paths = slices.Concat(how.Paths, touched)
	}
	v, err := l.walk(ctx, spaceID, t, k, tree, false, how)
	if err == nil && !v.other && v.wentBack() {
		l.o.Logger.Warn("the disk went back to an older state, so what is missing on it was not deleted", "space", spaceID)
		how.Paths = nil
		v, err = l.walk(ctx, spaceID, t, k, tree, true, how)
	}
	if err != nil {
		return Look{}, err
	}
	for _, st := range v.steps {
		v.unsaid(st.Set.Path, st.Set.Size, v.now.UnixNano())
	}
	if err := v.missing(ctx); err != nil {
		return Look{}, err
	}
	if err := v.split(); err != nil {
		return Look{}, err
	}
	v.packMoves()
	v.group()
	v.fileMoves()
	// Packs first: a file that grew out of one is a data set of its own only after its line went.
	for _, s := range slices.SortedFunc(maps.Values(v.sets), func(a, b *found) int {
		return cmp.Or(strings.Compare(string(b.kind), string(a.kind)), strings.Compare(a.path, b.path))
	}) {
		if stepAt(v.steps, s.path) {
			v.again(s.path)
		} else if err == nil {
			err = cmp.Or(v.settle(ctx, s), ctx.Err())
		}
	}
	if err == nil {
		v.trashLet(ctx)
		v.save(nil, func(r *records) error { return v.finish(r, tree) })
	}
	if ferr := v.flush(); ferr != nil || err != nil {
		return Look{}, cmp.Or(err, ferr)
	}
	l.saw(v)
	v.again(v.look.Ordinary...)
	v.look.Ran = slices.Sorted(maps.Keys(v.ran))

	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.o.Clock.Now()
	if v.look.Other = v.other; v.other {
		clear(l.steps[spaceID]) // as finish did
	}
	for _, moves := range []bool{true, false} {
		for _, path := range slices.Sorted(maps.Keys(l.sets[spaceID])) {
			if moves && l.sets[spaceID][path].Part {
				v.look.Part = append(v.look.Part, path)
			}
			c, ok := l.sets[spaceID][path].change(spaceID, path, now)
			if ok && (c.Op == contract.DataMove) == moves && !stepAt(l.steps[spaceID], path) {
				v.look.Changes = append(v.look.Changes, c)
			}
		}
	}
	return v.look, nil
}

// saw notes what a look found, for the next one. One that went only to some paths says nothing of the others.
func (l *Layer) saw(v *view) {
	s := &sight{at: v.now, whole: v.now, waits: v.waits, late: v.late, left: v.look.Left}
	if last := l.seen[v.id]; v.scope != nil {
		s.whole = last.whole
		s.waits, s.late, s.left = maps.Clone(last.waits), maps.Clone(last.late), maps.Clone(last.left)
		maps.Copy(s.waits, v.waits)
		maps.Copy(s.late, v.late)
		maps.DeleteFunc(s.left, func(p, _ string) bool { return v.inside(p) })
		maps.Copy(s.left, v.look.Left)
		v.look.Left = maps.Clone(s.left)
		v.look.Needed = append(v.look.Needed, slices.DeleteFunc(slices.Clone(last.needed), v.inside)...)
		slices.Sort(v.look.Needed)
	}
	s.needed = slices.Clone(v.look.Needed)
	l.seen[v.id] = s
}

// again has the next look go to these paths too.
func (v *view) again(paths ...string) { v.look.Again = append(v.look.Again, paths...) }

// inside reports whether this look goes to a space path.
func (v *view) inside(p string) bool {
	if v.scope == nil {
		return true
	}
	for p = norm.NFC.String(p); p != "" && !v.scope[p]; {
		p = p[:max(0, strings.LastIndexByte(p, '/'))]
	}
	return p != ""
}

// scoped finds out where a look for changes at these paths has to go; nil: everywhere.
func (v *view) scoped(paths []string) map[string]bool {
	if len(paths) == 0 || v.last == nil || v.fresh {
		return nil
	}
	files := map[string]bool{}
	for i := range v.files {
		files[v.files[i].set] = true
	}
	for path, s := range v.recs {
		if !s.empty() && !s.gone() && !s.Bare && !files[path] {
			return nil // the records of its files are lost
		}
	}
	scope := map[string]bool{}
	for _, p := range paths {
		p, ok := ruledBy(norm.NFC.String(p))
		if !ok {
			continue
		} else if p == "" {
			return nil
		}
		if db, ok := contract.DatabasePart(p); ok {
			scope[db] = true // it may be whole now
		}
		// Whether the small files of a data folder are one pack is a matter of all of them. One that is a pack stays one.
		if folder := contract.DataFolderIn("", contract.DataSet{Path: p, Kind: contract.DataPack}); folder != "" && !v.packed(p) {
			p = folder
		}
		scope[p] = true
	}
	for p := range v.copies { // what Lunafold put beside a file that it placed
		scope[p] = true
	}
	return scope
}

// packed reports whether a path is a pack's, or is in one.
func (v *view) packed(p string) bool {
	for ; p != ""; p = p[:max(0, strings.LastIndexByte(p, '/'))] {
		if s := v.recs[p]; s != nil && s.Kind == contract.DataPack && !s.gone() && !s.empty() {
			return true
		}
	}
	return false
}

// ruledBy is where a change at a path can change what is data: the folder of a rule file, the repository of an index, or the path
// itself. ok is false for what git has for itself.
func ruledBy(p string) (_ string, ok bool) {
	if p == "" {
		return p, false // of the folder itself: what is in it has events of its own
	}
	dir := p[:max(0, strings.LastIndexByte(p, '/'))]
	switch p[strings.LastIndexByte(p, '/')+1:] {
	case ".gitignore", ".lunafoldignore", ".gitattributes":
		return dir, true
	}
	repo, git, in := strings.Cut("/"+p+"/", "/.git/")
	if repo = strings.TrimPrefix(repo, "/"); !in {
		return p, true
	}
	switch git = strings.TrimSuffix(git, "/"); {
	case git == "", git == "index", git == "info/attributes", git == "info/exclude":
		return repo, true
	case git == "lfs", isUnder(git, "lfs/objects"), isUnder(git, "objects/pack"):
		return strings.TrimPrefix(repo+"/.git", "/"), true
	}
	return "", false
}

// walk begins a look: it reads the records and goes through the folder. older: this very folder is at an older state.
func (l *Layer) walk(ctx context.Context, spaceID string, t *lfsync.DataTree, k contract.DataKeeper, tree string, older bool, how How) (*view, error) {
	v := &view{l: l, id: spaceID, t: t, k: k, how: how, now: l.o.Clock.Now(), last: l.seen[spaceID], look: Look{Left: map[string]string{}},
		unknown: map[string]bool{}, sets: map[string]*found{}, loose: map[string][]lfsync.DataEntry{}, small: map[string]int{}, waits: map[uint64]wait{},
		late: map[uint64]time.Time{}, ran: map[string]bool{}, ends: map[string]int64{}, told: map[string]int64{}}
	if err := v.load(tree, older); err != nil {
		return nil, err
	}
	if how.Job != nil {
		t.May = func(path string, ignored bool) (int64, bool) { return v.job(path).May(ignored) }
		t.Moved = func(path string, st contract.DataStat) bool { f := v.same(st); return f != nil && f.path != path }
	}
	known := func(p string) bool {
		return v.file(p) != nil || l.o.Known != nil && l.o.Known(spaceID, p) && !v.asLetGo(p)
	}
	var err error
	if v.scope = v.scoped(how.Paths); v.scope == nil {
		err = t.Walk(ctx, known, v.entry)
	} else {
		for i := range v.files { // nothing says that these changed
			v.files[i].seen = !v.inside(v.files[i].path)
		}
		err = t.WalkIn(ctx, slices.Collect(maps.Keys(v.scope)), known, v.entry)
	}
	if err == nil {
		err = v.hide(ctx)
	}
	if err == nil && v.scope != nil {
		v.movedAway()
	}
	if err == nil && t.Empty() && len(v.files) > 0 {
		err = contract.NewError(contract.CodeInvalidState, "the workspace's folder is suddenly empty") // a disk that is not there (state.md §9)
	}
	return v, err
}

// job is How.Job, and every question of a look goes through it: it notes ran and ends.
func (v *view) job(path string) Job {
	if v.how.Job == nil {
		return Job{}
	}
	j := v.how.Job(path)
	if j.State == JobRuns {
		v.ran[j.Root] = true
	} else if _, ok := v.ends[j.Root]; !ok && j.State == JobEnded {
		v.ends[j.Root] = j.Ended
	}
	return j
}

// same is the recorded file that is this very one, by its ID, size and time, wherever it lay; nil for none.
func (v *view) same(st contract.DataStat) *file {
	key := func(st contract.DataStat) contract.DataStat {
		return contract.DataStat{Size: st.Size, MtimeNs: st.MtimeNs, Ino: st.Ino, Mounted: st.Mounted}
	}
	if v.byFile == nil {
		v.byFile = make(map[contract.DataStat]*file, len(v.files))
		for i := range v.files {
			v.byFile[key(v.files[i].st)] = &v.files[i]
		}
	}
	return v.byFile[key(st)]
}

// runs reports whether a command runs in the project of a path now.
func (v *view) runs(path string) bool { return v.job(path).State == JobRuns }

// hide finds out of which recorded files that the walk did not find nobody can say how they are. On a Windows PC those are the
// files that nobody may ask for now, also when their folder is gone, and after the first look that follows a command those that
// the person removed. One that has another name now counts in every look.
func (v *view) hide(ctx context.Context) error {
	var ask []string
	var came map[contract.DataStat]bool
	if v.how.Job != nil {
		came = v.came()
	}
	for i := range v.files {
		f := &v.files[i]
		if f.seen && (v.scope == nil || v.how.Job == nil) {
			continue
		}
		for p := f.path; !f.hidden; p = p[:max(0, strings.LastIndexByte(p, '/'))] {
			if f.hidden = v.unknown[p]; p == "" {
				break
			}
		}
		if v.how.Job == nil {
			continue
		}
		switch j := v.job(f.path); {
		case j.State == JobRuns:
			f.hidden = true
		case j.State == JobEnded && v.scope == nil && v.told[j.Root] != j.Ended:
			f.counts = true
		case j.State == JobEnded && came[f.st]:
		default:
			ask = append(ask, f.path)
		}
	}
	if len(ask) == 0 {
		return nil
	}
	ignored, err := v.t.Ignored(ctx, ask)
	if err != nil {
		return err
	}
	for _, p := range ask {
		f, job := v.file(p), v.job(p)
		switch {
		case !ignored[p]:
		case job.State != JobWaits && !job.Waits:
			f.hidden = true
		default:
			if f.drops = true; job.State == JobWaits && job.Results {
				f.hidden, f.asked = false, true
			}
		}
	}
	return nil
}

// came are the files that the walk found at a path where the records have none.
func (v *view) came() map[contract.DataStat]bool {
	new := map[contract.DataStat]bool{}
	note := func(e lfsync.DataEntry) {
		if v.file(e.Path) == nil {
			new[e.Stat] = true
		}
	}
	for _, files := range v.loose {
		for _, e := range files {
			note(e)
		}
	}
	for _, s := range v.sets {
		for _, e := range s.changed {
			note(e)
		}
	}
	return new
}

// movedAway finds the files that this look did not go to and that are gone, since a new one is the same file: only one end of a
// rename was in How.Paths. They count as every file that is gone, and with them the others of their pack.
func (v *view) movedAway() {
	new := v.came()
	if len(new) == 0 {
		return
	}
	from := map[string]bool{}
	for i := range v.files {
		f := &v.files[i]
		from[f.set] = from[f.set] || f.seen && !f.hidden && new[f.st] && !v.inside(f.path) && !v.has(f.path)
	}
	for i := range v.files {
		if f := &v.files[i]; from[f.set] && !f.hidden && !v.inside(f.path) && !v.has(f.path) {
			f.seen = false
		}
	}
}

// wentBack reports whether the disk forgot what was recorded (DataTree.WentBack). Of the files that are gone from one folder, the
// one that came last says it for all.
func (v *view) wentBack() bool {
	gone := map[string]*file{}
	for i := range v.files {
		f := &v.files[i]
		dir := f.path[:max(0, strings.LastIndexByte(f.path, '/'))]
		if last := gone[dir]; !f.seen && !(f.hidden && v.how.Job != nil) && (last == nil || f.ctime > last.ctime) {
			gone[dir] = f
		}
	}
	return slices.ContainsFunc(slices.AppendSeq(v.differs, maps.Values(gone)), func(f *file) bool {
		return !stepAt(v.steps, f.path) && !v.runs(f.path) && v.t.WentBack(f.path, f.st, f.ctime)
	})
}

// load reads the records of the space.
func (v *view) load(tree string, older bool) error {
	v.l.mu.Lock()
	defer v.l.mu.Unlock()
	v.recs, v.steps, v.copies = maps.Clone(v.l.sets[v.id]), maps.Clone(v.l.steps[v.id]), map[string]contract.ConflictOf{}
	v.let = maps.Clone(v.l.let[v.id])
	return v.l.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(v.id))
		if b == nil {
			return nil
		}
		was := b.Get(keyTree)
		v.fresh = older || was == nil || !v.l.sameTree(b, tree)
		if v.other = v.fresh && was != nil; v.other {
			v.steps = nil // they were of the old tree, and none begins in this one before the look is over (InTree)
		}
		if t := b.Bucket([]byte("told")); t != nil {
			if err := t.ForEach(func(k, ended []byte) error {
				v.told[string(k[1:])] = int64(binary.BigEndian.Uint64(ended))
				return nil
			}); err != nil {
				return err
			}
		}
		if err := b.Bucket([]byte("copies")).ForEach(func(k, c []byte) error {
			var of contract.ConflictOf
			err := json.Unmarshal(c, &of)
			v.copies[string(k)] = of
			return err
		}); err != nil {
			return err
		}
		return b.Bucket([]byte("files")).ForEach(func(k, r []byte) error {
			path := string(k)
			if set, st, ctime, ok := unpackFile(path, r); ok && v.recs[set] != nil {
				v.files = append(v.files, file{stat: stat{path, st, ctime}, set: set})
			}
			return nil
		})
	})
}

// file is the recorded file at a path, nil for none.
func (v *view) file(path string) *file {
	i, ok := slices.BinarySearchFunc(v.files, path, func(f file, p string) int { return strings.Compare(f.path, p) })
	if !ok {
		return nil
	}
	return &v.files[i]
}

// unchanged reports a file that nothing wrote since (state.md §8.1), and that has the same mode.
func unchanged(a, b contract.DataStat) bool { return a.SameFile(b) && a.Exec == b.Exec }

func isSmall(e lfsync.DataEntry) bool {
	return e.Folder != "" && contract.IsSmallDataFile(e.Path, e.Stat.Size)
}

// have is what this look found of the data set at a path so far. When one of the other kind is recorded there, that one has
// to go first: what is found of the new one counts only after its delete is answered.
func (v *view) have(path string, kind contract.DataKind) *found {
	if s := v.sets[path]; s != nil && s.kind == kind {
		return s
	}
	s := &found{path: path, kind: kind, rec: v.recs[path]}
	if s.rec == nil || s.rec.Kind == kind || s.rec.empty() {
		v.sets[path] = s
	}
	return s
}

// entry takes a data file from the walk to its data set (data.md §2.3).
func (v *view) entry(e lfsync.DataEntry) error {
	switch {
	case e.Unknown:
		v.unknown[e.Path] = true
		if e.CtimeNs != 0 { // a folder that cannot be read
			v.stays(e, e.Path+"/", contract.DataLeftUnreadable)
		}
		if !e.Waits.IsZero() { // also when nothing is written there any more, so that no event asks for the next look
			v.look.Waiting++
			v.again(e.Path)
			if e.Waits.After(v.look.Next) {
				v.look.Next = e.Waits
			}
		}
		return nil
	case e.Rule != "":
		if !strings.HasSuffix(e.Path, "Icon\r") { // the picture that a Mac gave a folder is no data
			v.stays(e, e.Path, e.Rule)
		}
		return nil
	case stepAt(v.steps, e.Path):
		return nil
	}
	if v.how.Job != nil { // the disk of a PC has no such bit (D-425): a file keeps its own, and one that is written anew that of its path
		of := cmp.Or(v.same(e.Stat), v.file(e.Path), v.file(e.Own))
		e.Stat.Exec = of != nil && of.st.Exec
	}
	if db, ok := contract.DatabasePart(e.Path); ok && v.has(db) {
		// It goes nowhere without its database, and that one goes only while it is whole by itself (data-moves.md §11).
		if r := v.file(e.Path); r != nil {
			r.seen = true
		}
		return nil
	}
	if e.Class == contract.DataNeeded {
		v.look.Needed = append(v.look.Needed, e.Path)
	}
	small := isSmall(e)
	if small {
		v.small[e.Folder]++
	}
	r := v.file(e.Path)
	if r == nil {
		r = v.file(e.Own)
	}
	if s := v.recs[e.Folder]; r == nil && small && s != nil && s.Again && v.recs[e.Own] == nil && v.job(e.Path).State != JobEnded {
		return nil // what is left of a pack that comes again. After a job this one is a result
	}
	// One that was deleted here, and that the others keep or have not heard of, goes on as what it was.
	if _, copied := v.copies[e.Own]; r == nil && small && !copied && v.recs[e.Own] == nil {
		v.loose[e.Folder] = append(v.loose[e.Folder], e)
		return nil
	}
	if r != nil {
		r.seen = true
		s := v.have(r.set, v.recs[r.set].Kind)
		switch {
		case s.kind == contract.DataPack && !small:
			s.left = append(s.left, r) // it grew
			v.own(e)
		case !unchanged(e.Stat, r.st):
			s.changed = append(s.changed, e)
		case r.ctime == 0:
			v.aged = append(v.aged, stat{r.path, r.st, e.CtimeNs})
		}
		if !unchanged(e.Stat, r.st) {
			v.differs = append(v.differs, r)
		}
		return nil
	}
	v.own(e)
	return nil
}

// asLetGo reports whether the file at a path was let go of (Release) and is still the one of then. It is the file sync's, whatever the
// record there says: a program that is stopped in between looks here before the file sync comes to it again. One that somebody changed
// since then is told, for a change of a big file has to reach the others.
func (v *view) asLetGo(path string) bool {
	let, ok := v.let[path]
	if !ok || let.Stat == (contract.DataStat{}) {
		return false
	}
	st, err := lfsync.DataStatAt(v.t.Root() + "/" + path)
	return err == nil && st.SameFile(let.Stat)
}

// has reports whether a file is at a path, and full whether one that is not empty is.
func (v *view) has(path string) bool {
	st, err := lfsync.DataStatAt(v.t.Root() + "/" + path)
	return err == nil && st != contract.DataStat{}
}

func (v *view) full(path string) bool {
	st, err := lfsync.DataStatAt(v.t.Root() + "/" + path)
	return err == nil && st.Size > 0
}

// own makes a file a data set of its own.
func (v *view) own(e lfsync.DataEntry) {
	if e.Own == "" {
		v.stays(e, e.Path, "nfc")
		return
	}
	s := v.have(e.Own, contract.DataFileSet)
	s.changed = append(s.changed, e)
}

// missing looks for the recorded files that the walk did not find.
func (v *view) missing(ctx context.Context) error {
	other := map[string]int64{} // files of packs that are there and no data any more
	for path, rec := range v.recs {
		if rec.empty() {
			continue
		}
		if s := v.have(path, rec.Kind); len(rec.Out) > 0 && s.rec == rec && v.goneCounts(s) {
			s.out = append(s.out, rec.Out...)
		}
	}
	for path, let := range v.let {
		s := v.sets[let.Pack]
		if s == nil || s.rec == nil || s.kind != contract.DataPack || v.file(path) != nil {
			continue
		}
		if v.goneCounts(s) {
			s.out = append(s.out, path)
		} else if !v.fresh {
			s.shut = append(s.shut, path)
		}
	}
	for i := range v.files {
		f := &v.files[i]
		s := v.sets[f.set]
		if s.files++; f.seen || stepAt(v.steps, f.path) {
			continue
		}
		gone, unknown := false, f.hidden || v.runs(f.path)
		if !unknown {
			var err error
			gone, err = v.t.Gone(f.path, f.st)
			unknown = err != nil
		}
		switch {
		case unknown && !v.other: // nobody can say, so it stays as it is
		case f.asked && !unknown && !gone: // whatever it is now
		case unknown || gone || v.respelled(f.path):
			f.gone = true
			if s.gone = append(s.gone, f); f.set == f.path && v.settled(f.path, nil, false) {
				v.outOfPack(f.path)
			}
		case s.kind == contract.DataPack && (v.other || !v.fresh):
			other[f.path] = f.st.Size
		default:
			v.look.Ordinary = append(v.look.Ordinary, f.path)
		}
	}
	return v.leftOut(ctx, other)
}

// outOfPack: the data set of one file goes from its path here, and with it a line that its folder's pack still has of that file. A line
// that is somebody else's file stays: nobody here saw it.
func (v *view) outOfPack(path string) {
	for dir := path; dir != ""; {
		dir = dir[:max(0, strings.LastIndexByte(dir, '/'))]
		s := v.sets[dir]
		if s == nil || !s.rec.isPack() || !v.goneCounts(s) {
			continue
		}
		s.out = append(s.out, path)
		last, a := v.recs[path].whole(), alone{}
		if last == nil {
			continue
		}
		if last.Origin == v.l.o.Self() {
			a.texts = []string{v.recs[path].Of}
		}
		if err := v.k.ReadManifest(*last, func(f contract.DataFile) error {
			if a.at = f.MtimeMs; a.texts != nil {
				a.texts = append(a.texts, f.ContentID())
			}
			return nil
		}); err != nil {
			v.l.o.Logger.Warn("the manifest of a big file that went cannot be read", "err", err)
		}
		if s.alone == nil {
			s.alone = map[string]alone{}
		}
		s.alone[path] = a
	}
}

// leftOut has the files that a rule leaves on this device now leave their packs at once. They were not deleted here, and the
// others move their copies to the trash (data.md §2.1). A rule that leaves out all of a folder says nothing about its pack.
func (v *view) leftOut(ctx context.Context, files map[string]int64) error {
	if len(files) == 0 {
		return nil
	}
	stay, err := v.t.Stays(ctx, files)
	if err != nil {
		return err
	}
	leaves := map[*found][]*file{}
	for p := range files {
		if f := v.file(p); stay[p] {
			leaves[v.sets[f.set]] = append(leaves[v.sets[f.set]], f)
		} else {
			v.look.Ordinary = append(v.look.Ordinary, p)
		}
	}
	for s, files := range leaves {
		all := len(s.changed) == 0 && len(s.gone)+len(s.left)+len(files) == s.files
		if !all && v.goneCounts(s) {
			s.left = append(s.left, files...)
			continue
		}
		for _, f := range files {
			if v.look.Ordinary = append(v.look.Ordinary, f.path); !all {
				s.shut = append(s.shut, f.path)
			}
		}
	}
	slices.Sort(v.look.Ordinary)
	return nil
}

// respelled reports whether a file that is there is one of the new ones: on a disk that folds names data/a.txt opens what is
// called Data/A.txt now.
func (v *view) respelled(path string) bool {
	if v.t.Key("A") == "A" {
		return false
	}
	if v.names == nil {
		v.names = map[string]bool{}
		for _, files := range v.loose {
			for _, e := range files {
				v.names[v.t.Key(e.Path)] = true
			}
		}
		for _, s := range v.sets {
			for _, e := range s.changed {
				if v.file(s.file(e)) == nil {
					v.names[v.t.Key(e.Path)] = true
				}
			}
		}
	}
	return v.names[v.t.Key(path)]
}

// allGone reports a recorded data set of which nothing is left at its path.
func (s *found) allGone() bool {
	return s.rec != nil && len(s.changed) == 0 && len(s.gone)+len(s.left) == s.files
}

// split takes back the moves that nobody answered and that something came between: the data set moved on or went, or another
// one is at the old path. The record keeper hears of two things then that hold whether it knows the move or not: what is
// here is a data set of its own, and at the old path it is gone.
func (v *view) split() error {
	var touched []string
	for path, s := range v.sets {
		if s.rec == nil || s.rec.Op != contract.DataMove || stepAt(v.steps, path) {
			continue
		}
		from, here := s.rec.From, s.rec.Here
		if !s.allGone() && !v.comes(from) {
			continue
		}
		n := *s.rec
		n.anew(path, v.l.o.Self(), v.now)
		n.Said = []string{here.ManifestID}
		v.save([]string{path, from}, func(r *records) error {
			return errors.Join(r.settled(path), r.save(path, &n),
				r.save(from, &set{Kind: s.kind, Here: here, Op: contract.DataDelete, Old: here.ManifestID}))
		})
		touched = append(touched, path, from)
	}
	if err := v.flush(); err != nil {
		return err
	}
	v.l.mu.Lock()
	defer v.l.mu.Unlock()
	for _, path := range touched {
		rec := v.l.sets[v.id][path]
		if rec == nil {
			delete(v.recs, path)
			continue
		}
		v.recs[path] = rec
		v.have(path, rec.Kind).rec = rec
	}
	return nil
}

// comes reports whether something new is at a path: a file, or the small files of a data folder.
func (v *view) comes(path string) bool {
	if s := v.sets[path]; s != nil && len(s.changed) > 0 {
		return true
	}
	for folder, files := range v.loose {
		if _, ok := slices.BinarySearchFunc(files, path, byPath); ok || folder == path {
			return true
		}
	}
	return false
}

func byPath(e lfsync.DataEntry, path string) int { return strings.Compare(e.Path, path) }

// packMoves finds the packs whose folder has another path now: a new data folder has one of their files at the same place
// (data.md §4.3). What else changed in it is for the next look.
func (v *view) packMoves() {
	for path, s := range v.sets {
		if len(v.loose) == 0 {
			return
		}
		if s.kind != contract.DataPack || !s.allGone() || s.rec.Part || stepAt(v.steps, path) {
			continue
		}
		for _, f := range s.gone {
			if to := v.folderWith(f.path[len(path):], f.st); to != "" {
				delete(v.loose, to)
				delete(v.sets, path)
				v.move(s, to)
				break
			}
		}
	}
}

// folderWith is the data folder without a pack that has this very file at rel, "" for none.
func (v *view) folderWith(rel string, st contract.DataStat) string {
	for folder, files := range v.loose {
		i, ok := slices.BinarySearchFunc(files, folder+rel, byPath)
		if rec := v.recs[folder]; ok && (rec == nil || rec.empty() || rec.Kind == contract.DataPack && rec.gone()) && unchanged(files[i].Stat, st) {
			return folder
		}
	}
	return ""
}

// group gives the small files that are in no data set one: the pack of their folder when it has one or enough of them, else
// each its own.
func (v *view) group() {
	for folder, files := range v.loose {
		if rec := v.recs[folder]; v.small[folder] > v.l.packMin || rec != nil && rec.Kind == contract.DataPack && !rec.gone() {
			s := v.have(folder, contract.DataPack)
			s.changed = append(s.changed, files...)
			slices.SortFunc(s.changed, func(a, b lfsync.DataEntry) int { return strings.Compare(a.Path, b.Path) })
			continue
		}
		for _, e := range files {
			v.own(e)
		}
	}
}

// fileMoves finds, by the file itself, the data sets of one file that have another path now, and the new files whose bytes this
// device has read under another name: neither a rename nor a second name reads anything.
func (v *view) fileMoves() {
	of := func(st contract.DataStat) contract.DataStat {
		st.Exec, st.Locked = false, false
		return st
	}
	byID := map[contract.DataStat]*file{}
	for i := range v.files {
		if f := &v.files[i]; f.set == f.path {
			byID[of(f.st)] = f
		}
	}
	for path, s := range v.sets {
		if s.kind != contract.DataFileSet || len(s.changed) != 1 {
			continue
		}
		f := byID[of(s.changed[0].Stat)]
		if f == nil || f.path == path || !unchanged(s.changed[0].Stat, f.st) || stepAt(v.steps, f.path) {
			continue
		}
		from := v.sets[f.path]
		if _, copied := v.copies[path]; s.rec == nil && !copied && from != nil && from.allGone() {
			delete(v.sets, f.path)
			delete(v.sets, path)
			v.outOfPack(f.path)
			v.move(from, path)
			continue
		}
		s.same = v.recs[f.path].last()
	}
}

// move gives a data set its new path. While something about it is not answered, the record keeper hears of a new one there, and
// that the old one is gone.
func (v *view) move(s *found, to string) {
	n, was := *s.rec, v.recs[to]
	v.again(to) // something else can have changed in it too
	var old *set
	if n.Here != nil && len(n.heard()) == 0 && was == nil {
		n.Op, n.From = contract.DataMove, s.path
	} else {
		old = &set{Kind: s.kind, Here: n.Here, Op: contract.DataDelete, Said: n.heard(), Old: n.whole().ManifestID}
		if n.anew(to, v.l.o.Self(), v.now); was != nil {
			n.Here, n.Was, n.Said = was.Here, was.Was, was.heard()
		}
	}
	v.save([]string{s.path, to}, func(r *records) error {
		err := errors.Join(r.move(s.path, to), r.save(s.path, cmp.Or(old, v.l.past(v.id, s.path, s.kind))), r.save(to, &n))
		if old != nil {
			err = errors.Join(err, r.settled(to))
		}
		return err
	})
}

// settle decides what a look says about one data set (data.md §2.4, §4.3).
func (v *view) settle(ctx context.Context, s *found) error {
	// The next version takes what is settled. A file that is not keeps its line, and a new one is left out: one log that a
	// training writes to for a week holds back no other result. Nobody wants half of a dataset, so an input folder waits for
	// all of its files, a day at most for one that never rests.
	waiting, hold := 0, false
	unsettled := func(path string, size, changedNs int64, settled bool) bool {
		if !settled {
			waiting++
			v.again(path)
			v.unsaid(path, size, changedNs)
			hold = hold || s.kind == contract.DataFileSet || contract.IsInputFolder(s.path) && !v.restless(path)
		}
		return !settled
	}
	missing := func(f *file) bool {
		// After a command on a PC there is one look for what it deleted, and no program of it is left that writes a file again.
		settled := v.fresh || f.drops || f.counts || v.settled(f.path, nil, false)
		if !settled && v.how.Now {
			waiting++ // it holds nothing back
			v.again(f.path)
			v.unsaid(f.path, f.st.Size, v.now.UnixNano())
			return true
		}
		return unsettled(f.path, f.st.Size, v.now.UnixNano(), settled)
	}
	all := s.allGone()
	if !all && !v.goneCounts(s) {
		s.gone = nil // their lines stay
	}
	gone := slices.DeleteFunc(slices.Clone(s.gone), missing)
	if all {
		if v.look.Waiting += waiting; waiting > 0 || s.rec.gone() {
			return nil
		}
		// A pack can have files that are data sets of their own here: their lines stay.
		last := s.rec.last()
		switch more := s.kind == contract.DataPack && !v.fresh && last != nil && last.Files > int64(s.files); {
		case more && s.rec.Bare && len(s.out) == 0:
			return nil
		case more && (s.rec.Bare || s.files > 0) && v.goneCounts(s):
			return v.version(ctx, s)
		}
		v.vanish(ctx, s)
		return nil
	}
	if was := v.file(s.path); was != nil && was.set != s.path {
		if pack := v.sets[was.set]; pack == nil || !pack.saved {
			v.look.Waiting++ // its line in the pack has to go first
			v.again(s.path, was.set)
			v.unsaid(s.path, was.st.Size, v.since(s))
			return nil
		}
	}
	if s.gone = gone; slices.ContainsFunc(gone, func(f *file) bool { return f.drops }) && (s.rec.Here != nil || len(s.rec.heard()) > 0) {
		v.comesAgain(s)
		return nil
	}
	s.changed = slices.DeleteFunc(s.changed, func(e lfsync.DataEntry) bool {
		if changes, _ := contract.DatabaseParts(e.Path); slices.ContainsFunc(changes, v.full) {
			// A program that ended without closing the database left a part of it beside it. What changes that is an event, so
			// nobody looks again before.
			v.stays(e, e.Path, contract.DataLeftDatabaseOpen)
			v.look.Fresh[len(v.look.Fresh)-1].Unfinished = v.how.Job == nil && !v.written(ctx, e) && !v.mute
			v.again(e.Path)
			return true
		}
		if v.how.Job == nil && v.t.IsDatabase(e.Path) && v.written(ctx, e) {
			// In SQLite's default mode nothing lies beside it while the program writes nothing, for days. That one closes it without a
			// change on the disk, so somebody looks again.
			v.stays(e, e.Path, contract.DataLeftDatabaseOpen)
			v.again(e.Path)
			v.look.Open = true
			return true
		}
		return unsettled(e.Path, e.Stat.Size, e.CtimeNs, v.rested(e) || v.how.Job == nil && v.settled(e.Path, &e.Stat, !isSmall(e) || v.file(e.Path) != nil) && !v.written(ctx, e))
	})
	if v.look.Waiting += waiting; hold {
		if len(s.changed) > 0 {
			v.unsaid(s.path, 0, v.since(s))
		}
		s.changed, s.gone = nil, nil // but a file that left the pack leaves it now: no file is in two data sets
		v.again(s.path)
	}
	if len(s.changed)+len(s.gone)+len(s.left)+len(s.out) == 0 && !v.shutIn(s) {
		return nil
	}
	return v.version(ctx, s)
}

// shutIn reports whether the version here was made by this device and has a line that it gives to nobody any more: no other device can
// get that version then, nor anything after it. The one that let the file go first has dataSettleMs to say so itself.
func (v *view) shutIn(s *found) bool {
	last := s.rec.last()
	if len(s.shut) == 0 || last == nil || last.Home != v.l.o.Self() {
		return false
	}
	settled := true
	for _, path := range s.shut {
		if !v.settled(path, nil, false) {
			v.again(path)
			settled = false
		}
	}
	return settled || v.how.Now // a server that stops cannot say it later
}

func (v *view) unsaid(path string, size, changedNs int64) {
	v.look.Fresh = append(v.look.Fresh, contract.FreshFile{Path: path, Size: size, ChangedAt: changedNs / 1e6})
}

// stays names a file that never goes by itself.
func (v *view) stays(e lfsync.DataEntry, path, rule string) {
	v.look.Left[path] = rule
	v.look.Fresh = append(v.look.Fresh, contract.FreshFile{Path: path, Size: e.Stat.Size, ChangedAt: v.changedAt(e) / 1e6, Left: true,
		Database: rule == contract.DataLeftDatabase || rule == contract.DataLeftDatabaseOpen})
}

// changedAt is when a file changed last (Unix ns): its last change on the disk, which no program can set back, or its last write
// where the disk does not say the first. An archive can hold any time for the second.
func (v *view) changedAt(e lfsync.DataEntry) int64 { return cmp.Or(e.CtimeNs, e.Stat.MtimeNs) }

// since is when the first of the files changed that nobody has heard of in a data set, now without one: whoever asks what was
// there at a moment goes by it (contracts/jobs.md §13.9). A time that is still to come says that the clock was set back.
func (v *view) since(s *found) int64 {
	var at []int64
	if s.rec != nil && s.rec.Part {
		at = append(at, s.rec.Next.ChangedAt*1e6)
	}
	for _, e := range s.changed {
		at = append(at, v.changedAt(e))
	}
	if len(at) == 0 {
		return v.now.UnixNano()
	}
	return slices.Min(at)
}

// restless reports whether a file that is not settled has not been for dataShortLivedMs, as far as this process knows.
func (v *view) restless(path string) bool {
	key, since := maphash.String(seed, path), v.now
	if v.last != nil {
		if t, ok := v.last.late[key]; ok {
			since = t
		}
	}
	v.late[key] = since
	return v.now.Sub(since) >= contract.DataShortLivedMs*time.Millisecond
}

// goneCounts reports whether a file that is gone from a pack here goes from its next version (data.md §4.3). In another tree
// it does: that version comes from none, so nobody takes it for a delete.
func (v *view) goneCounts(s *found) bool { return v.other || !v.fresh && v.l.counts(s.rec) }

// settled reports whether a file has looked as it does, or has been missing (st nil), for dataSettleMs. dated: its time alone can
// say so. For a small file that is new, it can only when the file was written since the last look: one that comes with an
// older time can be the first of an archive that is being unpacked.
func (v *view) settled(path string, st *contract.DataStat, dated bool) bool {
	if v.how.Now && st != nil {
		return true
	}
	quiet := func(at time.Time) bool { return v.now.Sub(at) >= v.l.o.Settle }
	w, itself := wait{since: v.now}, false
	if st != nil {
		w.stat = maphash.Comparable(seed, *st)
		written := time.Unix(0, st.MtimeNs)
		itself = quiet(written) && dated
		if !itself && !written.After(v.now) && (dated || v.last != nil && !written.Before(v.last.at)) {
			w.since = written
		}
	}
	key := maphash.String(seed, path)
	if v.last != nil {
		w.unseen = v.last.whole
		if old, ok := v.last.waits[key]; ok && old.stat == w.stat {
			w = old
		}
	}
	v.waits[key] = w // also of one that settled: the others of its pack may not have
	if itself {
		return true
	}
	if rested := w.since.Add(v.l.o.Settle); rested.After(v.look.Next) {
		v.look.Next = rested
	}
	return quiet(w.since)
}

// youngest is when the youngest of these files changed on the disk, now with none. The disk's own time says it, which no program
// can set back. The clock can have been set since, so it is never later than now, nor before the last look that did not see the file.
func (v *view) youngest(files []stat) int64 {
	now, at := v.l.o.Clock.Now(), time.Time{}
	for _, f := range files {
		changed := time.Unix(0, cmp.Or(f.ctime, f.st.MtimeNs))
		if unseen := v.waits[maphash.String(seed, f.path)].unseen; !unseen.IsZero() {
			if since := now.Add(-now.Sub(unseen)); since.After(changed) { // now.Sub does not see that the clock was set
				changed = since
			}
		}
		if changed.After(at) {
			at = changed
		}
	}
	if at.IsZero() || at.After(now) {
		at = now
	}
	return at.UnixMilli()
}

// rested is settled on a Windows PC, where nobody can say who writes to a file: its last write and its last change on the disk
// are both that old, whatever file it is.
func (v *view) rested(e lfsync.DataEntry) bool {
	if v.how.Job == nil || v.how.Now {
		return v.how.Job != nil
	}
	now := v.now.UnixNano()
	if e.CtimeNs > now { // the clock went back
		return v.settled(e.Path, &e.Stat, false)
	}
	last := e.CtimeNs
	if e.Stat.MtimeNs <= now {
		last = max(last, e.Stat.MtimeNs)
	}
	rested := time.Unix(0, last).Add(v.l.o.Settle)
	if !rested.After(v.now) {
		return true
	}
	if rested.After(v.look.Next) {
		v.look.Next = rested
	}
	return false
}

// written reports whether a program has a file open for writing. When nobody can say, its rest is enough: a version that was read too
// early is followed by the next one, and a file that waits for the answer could wait for ever.
func (v *view) written(ctx context.Context, e lfsync.DataEntry) bool {
	if v.open == nil {
		v.open = map[string]bool{}
		held, err := v.l.o.Use(ctx, v.t.Root())
		if err != nil {
			v.l.o.Logger.Warn("nobody can say who writes to the big files, so one that rested counts", "err", err)
			v.mute = true
		}
		for _, o := range held {
			if o.Writing {
				v.open[v.t.Key(o.Path)] = true
			}
		}
	}
	// Use names a file as this system does, with \ on Windows.
	return len(v.open) > 0 && v.open[v.t.Key(filepath.Join(v.t.Root(), filepath.FromSlash(e.Path)))]
}

// vanish notes that a data set is gone from its path. It is a delete when a program removed its files, or other data sets here
// have them now. In another tree, or when no record says where they went, this device only has no copy: a drop. What was kept
// of it waits in the trash all the same.
func (v *view) vanish(ctx context.Context, s *found) {
	n := &set{Kind: s.kind, Here: s.rec.Here, Op: contract.DataDrop, Said: s.rec.heard()}
	if removed := len(s.gone) > 0; removed && !v.fresh && !slices.ContainsFunc(s.gone, func(f *file) bool { return f.drops }) || !removed && (len(s.left)+len(s.out) > 0 || v.file(s.path) != nil) {
		n.Op = contract.DataDelete
	}
	if old := s.rec.whole(); old != nil {
		if n.Old = old.ManifestID; !v.past(ctx, s, old, true) {
			return
		}
	}
	s.saved = true
	v.save([]string{s.path}, func(r *records) error {
		went := r.forget
		if n.Here == nil && len(n.Said) == 0 {
			n = v.l.past(v.id, s.path, s.kind) // nobody can have heard of it
		} else if n.Here != nil && n.Op == contract.DataDelete {
			went = r.went
		}
		return errors.Join(went(s.path), r.save(s.path, n), v.outOf(r, s))
	})
}

// comesAgain says of a pack that this device has none any more, since a file of it is gone from before a start: the router sends
// it again. What is left of it here is no version until then (set.Again).
func (v *view) comesAgain(s *found) {
	s.saved = true
	n := &set{Kind: s.kind, Here: s.rec.Here, Op: contract.DataDrop, Said: s.rec.heard(), Again: true}
	v.save([]string{s.path}, func(r *records) error { return errors.Join(r.forget(s.path), r.save(s.path, n), v.outOf(r, s)) })
}

// outOf notes that the pack s is without the files that were let go.
func (v *view) outOf(r *records, s *found) error {
	for _, path := range slices.Concat(s.out, s.shut) {
		b, let := r.let.Get([]byte(path)), letGo{}
		if b == nil {
			continue
		}
		if err := json.Unmarshal(b, &let); err != nil {
			return err
		}
		let.Pack = ""
		if err := r.letGo(path, &let); err != nil {
			return err
		}
	}
	return nil
}

// trashLet puts the versions of the files that were let go into the trash, as far as their bytes were kept.
func (v *view) trashLet(ctx context.Context) {
	for path, let := range v.let {
		if let.Set == nil {
			continue
		}
		if err := v.k.Past(ctx, *let.Set, false); err != nil && !contract.IsCode(err, contract.CodeNotFound) {
			v.l.o.Logger.Warn("a version of a big file did not get into the trash", "err", err)
			continue
		}
		v.save(nil, func(r *records) error {
			var now letGo
			if b := r.let.Get([]byte(path)); b == nil {
				return nil
			} else if err := json.Unmarshal(b, &now); err != nil || now.Set == nil || now.Set.ManifestID != let.Set.ManifestID {
				return err
			}
			now.Set = nil
			return r.letGo(path, &now)
		})
	}
}

// past puts a version that was here into the trash, once. When that fails the records stay as they are, and the next look tries
// again.
func (v *view) past(ctx context.Context, s *found, old *contract.DataSet, deleted bool) bool {
	if old.ManifestID == s.rec.Old {
		return true
	}
	at := *old
	at.Path = s.path
	err := v.k.Past(ctx, at, deleted)
	if err == nil || contract.IsCode(err, contract.CodeNotFound) { // without its manifest it never will
		return true
	}
	v.l.o.Logger.Warn("a version of a big file did not get into the trash", "err", err)
	v.again(s.path)
	v.unsaid(s.path, old.Size, v.since(s))
	return false
}

// version makes the next version of a data set and saves it.
func (v *view) version(ctx context.Context, s *found) error {
	m, read, part, err := v.manifest(ctx, s)
	if part {
		v.look.Waiting++
		v.again(s.path)
		v.unsaid(s.path, m.Size, v.since(s))
	}
	if err == nil && m.Files == 0 && !part && s.allGone() { // every file of the pack was a data set of its own here, and is gone now
		v.vanish(ctx, s)
	}
	if err != nil || m.Files == 0 || part && s.kind == contract.DataFileSet {
		return err
	}
	n := &set{Kind: s.kind}
	back := false // its files were gone
	if s.rec != nil {
		if *n = *s.rec; n.gone() {
			n.Op, back = "", true
		}
		n.Again = false
	}
	n.Kind, n.Out, n.Of = s.kind, nil, cmp.Or(s.of, n.Of)
	here := n.Here
	old := s.rec.whole()
	if v.other {
		n.Was = nil
	}
	switch {
	case old == nil || old.ManifestID == m.ID:
	case v.other:
		// Nothing in another tree comes from the version that was here (state.md §9). The current one is placed first, and what
		// differs is kept beside it.
		if !v.past(ctx, s, old, false) {
			return nil
		}
		n.Old = old.ManifestID
		n.Here, n.Next, n.Said, here = nil, nil, nil, nil
	case !part || old != here:
		// The version before goes to the trash. Here stays kept as long as the record keeper has not answered, so it can wait
		// until the new version is whole.
		if !v.past(ctx, s, old, false) {
			return nil
		}
		if n.Old = old.ManifestID; old != here {
			n.Said = s.rec.heard()
		}
	}
	if n.Old == m.ID {
		n.Old = "" // it is back
	}
	switch {
	case here != nil && here.ManifestID == m.ID && !back && len(n.Said) == 0:
		n.Next, n.Part = nil, false // only times changed
	case n.Next != nil && !n.Part && n.Next.ManifestID == m.ID:
	default:
		next := contract.DataSet{SpaceID: v.id, Path: s.path, Kind: s.kind, ManifestID: m.ID, Size: m.Size, Files: m.Files,
			Origin: v.l.o.Self(), Home: v.l.o.Self(), ChangedAt: v.youngest(read)}
		if len(read) == 0 && v.job(s.path).State == JobWaits { // what this look alone found is no result of the command that comes
			next.ChangedAt = 0
			for i := range v.files {
				if f := &v.files[i]; f.set == s.path && !slices.Contains(s.gone, f) && !slices.Contains(s.left, f) {
					next.ChangedAt = max(next.ChangedAt, f.st.MtimeNs/1e6)
				}
			}
		}
		if n.Next != nil { // nobody heard of that one, or its answer did not come
			next.ChangedAt = max(next.ChangedAt, n.Next.ChangedAt)
		}
		if last := cmp.Or(n.Next, here, n.Was); last != nil {
			next.Origin, next.ConflictOf = last.Origin, last.ConflictOf
		} else if of, ok := v.copies[s.path]; ok {
			next.ConflictOf = &of
		}
		n.Next, n.Part = &next, part
	}
	s.saved = true
	v.save([]string{s.path}, func(r *records) error {
		for _, f := range read {
			set, _, _, ok := unpackFile(f.path, r.files.Get([]byte(f.path)))
			if had := v.file(f.path); ok && set != s.path && (had == nil || had.set != set) {
				return nil // a step put it into another data set since
			}
		}
		differs := here != nil && n.Next != nil
		for _, f := range read {
			if err := r.settle(s.path, f.path, &f.st, f.ctime, differs); err != nil {
				return err
			}
		}
		for _, f := range slices.Concat(s.gone, s.left) {
			if err := r.put(s.path, f.path, nil, 0, differs); err != nil {
				return err
			}
		}
		for _, path := range s.shut {
			if had := v.file(path); had != nil && had.set == s.path {
				if err := r.put(s.path, path, nil, 0, differs); err != nil {
					return err
				}
			}
		}
		if n.Next == nil {
			if err := r.settled(s.path); err != nil {
				return err
			}
		}
		n.Bare = s.kind == contract.DataPack && !r.any(s.path)
		return errors.Join(r.copies.Delete([]byte(s.path)), r.letGo(s.path, nil), v.outOf(r, s), r.save(s.path, n))
	})
	if v.read >= contract.DataBatchBytes || len(read) >= contract.DataBatchPieces {
		return v.flush()
	}
	return nil
}

// later reports what Keep says of a file that another look can read.
func later(err error) bool {
	return contract.IsCode(err, contract.CodeConflict) || contract.IsCode(err, contract.CodeLocked)
}

// manifest saves the text of the next version: the lines of the last one for the files that did not change, and new ones for
// those that did, which are read. A file that has to wait keeps the line it had, if any, and then part is true: nobody hears
// of that version, and the next look goes on from it. Files is 0 when there is nothing to save.
func (v *view) manifest(ctx context.Context, s *found) (m contract.DataManifest, read []stat, part bool, err error) {
	if s.same != nil {
		return contract.DataManifest{ID: s.same.ManifestID, Size: s.same.Size, Files: s.same.Files},
			[]stat{{s.path, s.changed[0].Stat, s.changed[0].CtimeNs}}, false, nil
	}
	// line is the new line of a changed file, old the one it had; nil: none.
	line := func(e lfsync.DataEntry, old *contract.DataFile) *contract.DataFile {
		at := s.file(e)
		f, st, err := contract.DataFile{}, e.Stat, ctx.Err()
		if had := v.file(at); err == nil && old != nil && st.SameFile(had.st) {
			f, f.Exec = *old, st.Exec
		} else if err == nil {
			f, st, err = v.k.Keep(ctx, v.id, at)
			if v.read += st.Size; v.how.Job != nil {
				f.Exec, st.Exec = e.Stat.Exec, e.Stat.Exec // as entry has it
			}
		}
		switch {
		case err == nil && unchanged(st, e.Stat):
			read = append(read, stat{at, st, e.CtimeNs})
			f.Path = s.rel(at)
			return &f
		case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EIO):
			v.stays(e, at, contract.DataLeftUnreadable)
		case s.kind == contract.DataPack && !contract.IsInputFolder(s.path) && ctx.Err() == nil && (err == nil || later(err)):
			v.look.Waiting++ // it changed as it was read, or a command began in its project: one more that is not settled
			v.again(at)
			v.unsaid(at, cmp.Or(st.Size, e.Stat.Size), v.changedAt(e))
		default:
			part = true
			if err != nil && ctx.Err() == nil && !later(err) {
				v.l.o.Logger.Warn("a big file could not be read; the next look tries again", "err", err)
			}
		}
		return old
	}
	// Where a file that is gone does not count, every line stays: nobody takes a version that lacks some (data.md §4.3).
	goes, counts := map[string]bool{}, v.goneCounts(s)
	for _, f := range slices.Concat(s.gone, s.left) {
		goes[f.path] = counts
	}
	// The last manifest is read for the lines that stay.
	stay := s.files - len(goes)
	for _, path := range slices.Concat(s.out, s.shut) {
		goes[path] = true
	}
	for _, e := range s.changed {
		if had := v.file(s.file(e)); had != nil && had.set == s.path && !had.st.SameFile(e.Stat) {
			stay--
		}
	}
	last := s.rec.from()
	if last == nil && s.rec != nil && !counts {
		last = s.rec.Here // it is deleted here alone, and the others keep theirs: what is new goes on from it, as after the answer
	}
	if last != nil && (last.Kind != s.kind || stay == 0 && counts && last.Files <= int64(s.files)) {
		last = nil
	}
	var lost error
	ended := errors.New("SaveManifest takes no more")
	full := false
	m, err = v.k.SaveManifest(func(yield func(contract.DataFile, error) bool) {
		add := func(f *contract.DataFile) {
			if f != nil && !full {
				full = !yield(*f, nil)
			}
		}
		i := 0
		if last != nil {
			lost = v.k.ReadManifest(*last, func(f contract.DataFile) error {
				for ; i < len(s.changed) && s.rel(s.file(s.changed[i])) < f.Path; i++ {
					add(line(s.changed[i], nil))
				}
				path := s.full(f.Path)
				had := v.file(path)
				switch {
				case i < len(s.changed) && s.rel(s.file(s.changed[i])) == f.Path:
					if had == nil || had.set != s.path {
						add(line(s.changed[i], nil))
					} else {
						add(line(s.changed[i], &f))
					}
					i++
				case !goes[path], s.alone[path].other(f):
					add(&f) // also one that is a data set of its own here: whoever made this one has to see that
				case v.sets[path] != nil:
					v.sets[path].of = f.ContentID()
				}
				if full {
					return ended
				}
				return nil
			})
			if lost != nil && !full {
				yield(contract.DataFile{}, lost)
				return
			}
		}
		for ; i < len(s.changed) && !full; i++ {
			add(line(s.changed[i], nil))
		}
	})
	if lost == nil || full {
		if part && len(read) == 0 {
			m.Files = 0
		}
		return m, read, part, err
	}
	v.l.o.Logger.Warn("the manifest of a data set cannot be read; its files are read again", "err", lost)
	v.save([]string{s.path}, func(r *records) error {
		if s.rec.empty() {
			return r.save(s.path, nil) // what is here is new then, and waits for the version that the others have
		}
		for _, f := range r.of(r.files, s.path) {
			_, st, ctime, _ := unpackFile(f.path, f.value)
			st.MtimeNs = -1 // no file looks like that
			if err := r.files.Put([]byte(f.path), packFile(s.path, &st, ctime)); err != nil {
				return err
			}
		}
		return nil
	})
	return contract.DataManifest{}, nil, true, nil
}

// file is the record path of a file of the data set.
func (s *found) file(e lfsync.DataEntry) string {
	if s.kind == contract.DataFileSet {
		return s.path
	}
	return e.Path
}

// rel is a file's name in the manifest, full the way back.
func (s *found) rel(path string) string {
	if s.kind == contract.DataFileSet {
		return "."
	}
	return path[len(s.path)+1:]
}

func (s *found) full(rel string) string {
	return contract.DataSet{Path: s.path, Kind: s.kind}.FilePath(rel)
}

// finish saves that the records are about this tree now. What Lunafold was about to do in another one is over then, and what a
// program deleted there says nothing of what comes here.
func (v *view) finish(r *records, tree string) error {
	if v.other {
		for path := range v.l.steps[v.id] {
			if err := r.steps.Delete([]byte(path)); err != nil {
				return err
			}
		}
		for path, s := range v.recs {
			if _, new := r.changed[path]; s.empty() && !new && v.l.sets[v.id][path] == s {
				if err := r.save(path, nil); err != nil {
					return err
				}
			}
		}
	}
	for _, f := range v.aged {
		if set, st, _, ok := unpackFile(f.path, r.files.Get([]byte(f.path))); ok && st == f.st {
			if err := r.files.Put([]byte(f.path), packFile(set, &st, f.ctime)); err != nil {
				return err
			}
		}
	}
	for root, ended := range v.ends {
		if v.scope != nil || v.told[root] == ended || v.runsAbove(root) || slices.ContainsFunc(v.files, func(f file) bool {
			return f.counts && f.gone && isUnder(f.path, root) && isOf(f.set, f.path, r.files.Get([]byte(f.path)))
		}) {
			continue // one that is gone waits, for the others of its input folder: the next look says it
		}
		if err := r.told.Put([]byte("/"+root), binary.BigEndian.AppendUint64(nil, uint64(ended))); err != nil {
			return err
		}
	}
	return v.l.keepTree(r, tree)
}

// runsAbove reports whether a command ran in a project, or in one around it, at some moment of this look.
func (v *view) runsAbove(root string) bool {
	for at := range v.ran {
		if isUnder(root, at) {
			return true
		}
	}
	return false
}

// save queues a change of the records of the data sets at paths. It is left out when a step or an answer touched one of them
// since the look began: the next look sees what is there then.
func (v *view) save(paths []string, fn func(r *records) error) {
	v.queue = append(v.queue, saving{paths, fn})
}

// flush saves what is queued, in one transaction.
func (v *view) flush() error {
	l := v.l
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(v.queue) == 0 {
		return nil
	}
	err := l.change(v.id, func(r *records) error {
		for _, q := range v.queue {
			if slices.ContainsFunc(q.paths, func(p string) bool {
				return l.sets[v.id][p] != v.recs[p] || !v.other && stepAt(l.steps[v.id], p)
			}) {
				v.again(q.paths...)
				continue
			}
			if err := q.fn(r); err != nil {
				return err
			}
		}
		return nil
	})
	v.queue, v.read = nil, 0
	return err
}
