package sync

import (
	"bytes"
	"context"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// DataTree is a space's folder as the data layer reads it (data.md §2), by the rules and through the handles of the scan:
// no link is followed, and nothing is written. One goroutine uses it.
type DataTree struct {
	o  DataTreeOptions
	fs *localFS
	// dev is the device number of the root, which can change at each start of the computer.
	dev uint64
	// disk is how the disk of the root compares names, fold the same with the volumes mounted below it as the last walk found
	// them (engine.diskFold).
	disk, fold contract.RuleFold
	// indexes are the git indexes the last walk asked, by their name on the disk.
	indexes map[string]readIndex
	// empty: the last walk found nothing at all in the root.
	empty bool
	// over are the folders that the last walk found at the path of a data file, where the file sync has them.
	over map[string]bool

	// May and Moved are what a look on a Windows PC says to a walk (data.md §5.2). nil: everything may be opened, at any time.
	//
	// May reports whether a file or a folder may be opened now; ignored: git ignores it. Not ok: the walk gives one Unknown entry for
	// path and opens nothing at or below it. A file that the disk last changed before since, in nanoseconds since 1970, is Unknown
	// too, unless it Moved.
	May func(path string, ignored bool) (since int64, ok bool)
	// Moved reports whether this very file, by its ID, size and time, was at another path: a program that moves a folder changes no
	// file in it.
	Moved func(path string, st contract.DataStat) bool
	// left is what the last walk left out as no part of the projects here: names by their folder, all as the disk has them. lie are
	// the files in there, nil until Gone asks for them.
	left map[string][]string
	lie  map[fileNumber]bool
}

// fileNumber is what a file keeps when a program moves it. The device number is none of it: it can change at each start of the
// computer.
type fileNumber struct {
	ino     uint64
	birthNs int64
	mounted bool
}

// DataTreeOptions say where a space's folder is and how its paths compare.
type DataTreeOptions struct {
	Root string
	// Strict is set on a machine: only trusted symlinks lead to the root (SEC-9).
	Strict bool
	// CaseInsensitive is the space's flag.
	CaseInsensitive bool
	// OwnRule is a laptop's own copy of a rule file that another writer changed (state.md §10.1): ok false when there is none,
	// data nil when the laptop had no such file. A laptop cannot do without: a rule file that a machine changed would say what
	// leaves it. On a server it is the text of one that went with its folder (server-projects.md §3). nil: the files on the disk count.
	OwnRule func(path string) (data []byte, ok bool)
	// Leaves says which files are data only since the router has no room for them (contract.SyncerData.Leaves). nil: none.
	Leaves func(path string, size int64) bool
	// Kept is contract.LocalSpace.Look: each walk takes a new look. Nothing of a folder that is kept on one computer is data, and
	// of one that is stopping only what was before. nil: none is kept.
	Kept func() func(rel string, dir bool) contract.KeepState
	// KeptHere are those folders, and New reports a folder that the file sync has no record of (contract.SyncerNew). Such a one can be a
	// copy of a kept folder whose mark comes last: its big files wait as the others do there (keep-here.md §3). nil: none waits.
	KeptHere func() []string
	New      func(path string) bool
	// Now is the time by the clock of this computer, which gives the files theirs. nil: time.Now.
	Now func() time.Time
	// Elsewhere reports a path that is no part of this server's projects (contract.SyncerData). A walk leaves it out, and a file that
	// lies there now is not gone. nil: everything is here.
	Elsewhere func(path string, dir bool) bool
	// Waits reports a path in a folder that a program took to such a place (contract.SyncerData). A walk leaves out what is there
	// by now, and no file of it is gone. nil: nothing waits.
	Waits func(path string) bool
	// fold is how the disk compares names. nil: a file that is made in the root for a moment tells it.
	fold func() contract.RuleFold
}

func (o DataTreeOptions) elsewhere(p string, dir bool) bool {
	return o.Elsewhere != nil && o.Elsewhere(nfc(p), dir)
}

func (o DataTreeOptions) waits(p string) bool { return o.Waits != nil && o.Waits(nfc(p)) }

// DataEntry is a data file that a walk found.
type DataEntry struct {
	// Path is its space path, below its data folder with the names the disk has, as a pack lists them.
	Path string
	// Own is its path as a data set of its own: Path in NFC, "" when the disk does not open the file by that.
	Own string
	// Folder is its data folder, "" for none.
	Folder string
	Class  contract.DataClass // DataYes or DataNeeded
	Stat   contract.DataStat
	// CtimeNs is when the disk last changed the file (DataTree.WentBack). With Unknown it is set only for a folder that cannot be
	// read.
	CtimeNs int64
	// Rule is the rule of state.md §5.1 that its name breaks, so that no manifest can hold it.
	Rule string
	// Unknown is set for an entry that is no file to take: nobody can say what is data at or below Path (a folder that cannot be
	// read, a repository with an index that cannot, a Git LFS pointer whose content is elsewhere).
	Unknown bool
	// Waits is set with Unknown for a folder that may be a copy of a kept one (DataTreeOptions.New): when a look can say more.
	Waits time.Time
}

// OpenDataTree opens the folder of a space. It never makes one.
func OpenDataTree(o DataTreeOptions) (*DataTree, error) {
	fs, err := openRoot(o.Root, o.Strict)
	if err != nil {
		return nil, err
	}
	root, err := fs.lstat("")
	if err != nil {
		fs.Close()
		return nil, err
	}
	t := &DataTree{o: o, fs: fs, dev: root.Dev, left: map[string][]string{}}
	if o.fold != nil {
		t.disk = o.fold()
	} else if detectFold(fs.root) {
		t.disk = contract.FoldWide
		if volumeType(fs.root) == "apfs" {
			t.disk = contract.FoldAPFS
		}
	}
	t.fold = t.disk
	return t, nil
}

// Close closes the folder.
func (t *DataTree) Close() error { return t.fs.Close() }

// Root is the absolute path of the folder, symlinks resolved.
func (t *DataTree) Root() string { return t.fs.root }

// Identity names the tree (state.md §9): another one after the folder was replaced or restored, and the same one after a
// restart of the computer.
func (t *DataTree) Identity() (string, error) { return t.fs.dataTree() }

// Key is the form in which the disk compares a path: two paths with one key are one file.
func (t *DataTree) Key(p string) string {
	if p = nfc(p); t.fold == contract.FoldNone {
		return p
	}
	return ignoreKey(p, t.fold)
}

// IsDatabase reports whether the file at a space path is a SQLite database.
func (t *DataTree) IsDatabase(p string) bool {
	f, _, err := t.fs.openFile(p)
	if err != nil {
		return false
	}
	defer f.Close()
	return contract.IsDatabase(f)
}

// Empty reports whether the last walk found nothing at all in the root: then the disk may only not be there (state.md §9).
func (t *DataTree) Empty() bool { return t.empty }

// Gone reports whether a program removed the file at a space path that was there with the stat was: nothing is there now, or a
// folder that the file sync does not have (it says itself what it puts at a big file's path). An error means that nobody can
// say: the path leads through a link, or the folder is on another file system than the file was, so a disk that is no longer
// mounted takes nothing with it (data.md §4.3). Or the file lies outside the projects of this server now.
func (t *DataTree) Gone(p string, was contract.DataStat) (bool, error) {
	st, err := t.fs.lstat(p)
	var nd *notDirError
	switch {
	case err != nil && !errors.As(err, &nd):
		return false, err
	case t.o.waits(p):
		return false, errElsewhere
	case st.Kind != kindNone && (st.Kind != kindDir || t.over[p]) && !t.o.elsewhere(p, false):
		return false, nil
	case t.liesElsewhere(was):
		return false, errElsewhere
	}
	for dir := parentOf(p); ; dir = parentOf(dir) {
		st, err := t.fs.lstat(dir)
		switch {
		case err != nil && !errors.As(err, &nd):
			return false, err
		case st.Kind != kindDir:
			continue
		case (st.Dev != t.dev) != was.Mounted:
			return false, errRootMissing
		}
		return true, nil
	}
}

var errElsewhere = errors.New("sync: the file lies outside the projects of this server")

// liesElsewhere reports whether this very file is in what the last walk left out.
func (t *DataTree) liesElsewhere(was contract.DataStat) bool {
	if t.lie == nil {
		t.lie = map[fileNumber]bool{}
		for dir, names := range t.left {
			t.note(dir, names)
		}
	}
	return t.lie[fileNumber{was.Ino, was.BirthNs, was.Mounted}]
}

// note takes down the files of a folder, and of the folders in it: those with these names, nil for all.
func (t *DataTree) note(dir string, names []string) {
	fd, err := t.fs.openDir(dir, false)
	if err != nil {
		return
	}
	defer closeDir(fd)
	if names == nil {
		names, _ = readDirNames(fd)
	}
	for _, n := range names {
		switch f, err := dataFileAt(fd, n, t.dev); {
		case err != nil:
		case f.kind == kindDir:
			t.note(joinPath(dir, n), nil)
		case f.kind == kindFile:
			t.lie[fileNumber{f.stat.Ino, f.stat.BirthNs, f.stat.Mounted}] = true
		}
	}
}

// WentBack reports whether the file at p, which is not as it was, says that the disk went back to an older state (state.md §9,
// D-712): ctime is when the disk had last changed the file (0: not known), and nobody did anything to it, or in the folder it lay
// in, since then. An older folder that somebody moved into place can look the same: then this device only has no copy.
func (t *DataTree) WentBack(p string, was contract.DataStat, ctime int64) bool {
	if _, err := t.Gone(p, was); err != nil || ctime == 0 {
		return false
	}
	st, err := t.fs.lstat(p)
	switch {
	case err == nil && st.Kind == kindFile && st.Ino == was.Ino:
		return st.CtimeNs < ctime || st.CtimeNs == ctime && st.Size < was.Size // the rest of its text did not reach the disk
	case err == nil && st.Kind != kindNone && st.CtimeNs >= ctime:
		return false
	}
	return t.fs.lost(p, ctime)
}

// Walk calls fn with every data file, in the order of the space's folders. known tells which files are data already.
func (t *DataTree) Walk(ctx context.Context, known func(path string) bool, fn func(DataEntry) error) error {
	if t.fs.stale() {
		return errRootMissing
	}
	t.left, t.lie = map[string][]string{}, nil
	w := t.walk(ctx, known, fn)
	t.over = map[string]bool{}
	if _, ok, err := w.may(dataDir{}, false); !ok {
		return err
	}
	err := w.dir(dataDir{opens: true, frame: &frame{fold: t.fold}})
	t.indexes = w.indexes
	return err
}

// may asks DataTree.May about an entry. When nobody may open it, fn hears that it is unknown.
func (w *dataWalk) may(c dataDir, ignored bool) (since int64, ok bool, err error) {
	if w.t.May == nil {
		return 0, true, nil
	}
	if since, ok = w.t.May(c.nfc, ignored); !ok {
		err = w.fn(DataEntry{Path: c.path(), Unknown: true})
	}
	return since, ok, err
}

// moved asks DataTree.Moved about a file, by what its folder says of it.
func (w *dataWalk) moved(c dataDir, st localStat) bool {
	return w.t.Moved != nil && w.t.Moved(c.path(), contract.DataStat{Size: st.Size, MtimeNs: st.MtimeNs, Ino: st.Ino, Mounted: st.Dev != w.t.dev})
}

// names lists the folder open as fd. With DataTree.May folders are those of them that are one, by the list alone: on Windows to
// ask an entry what it is costs time, and some of them have to be opened for it (statByName).
func (w *dataWalk) names(fd dirHandle) (names []string, folders map[string]bool, err error) {
	if w.t.May == nil {
		names, err = readDirNames(fd)
		return names, nil, err
	}
	f, err := openList(fd)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	list, err := f.ReadDir(-1)
	if err == nil && len(list) == 0 {
		err = reallyEmpty(fd)
	}
	folders = map[string]bool{}
	for _, e := range list {
		names = append(names, e.Name())
		folders[e.Name()] = e.IsDir()
	}
	return names, folders, err
}

// dataKid is an entry of a folder, with what is wanted of it (WalkIn).
type dataKid struct {
	name, order string
	st          localStat
	to          *way
}

// kids are the files and folders among these names of folder d, open as fd, that may be opened, and that to leads to; nil: all.
func (w *dataWalk) kids(d dataDir, fd dirHandle, names []string, folders map[string]bool, to *way) ([]dataKid, error) {
	kids := make([]dataKid, 0, len(names))
	for _, n := range names {
		k := dataKid{name: n, order: n}
		if to != nil {
			if k.to = to.to[w.t.Key(n)]; k.to == nil {
				continue
			}
		}
		c := d.below(n)
		since := int64(0)
		if w.t.May != nil {
			var ok bool
			var err error
			if since, ok, err = w.may(c, d.ignored || w.ignores(d.frame, c.nfc, folders[n])); err != nil {
				return nil, err
			} else if !ok {
				continue
			}
		}
		st, err := w.t.fs.statIn(fd, c.name)
		switch k.st = st; {
		case err != nil:
		case st.Kind == kindFile && st.CtimeNs < since && !w.moved(c, st):
			if err := w.fn(DataEntry{Path: c.path(), Unknown: true}); err != nil {
				return nil, err
			}
		case st.Kind == kindFile:
			kids = append(kids, k)
		case st.Kind == kindDir:
			k.order = n + "/" // so files come in the byte order of their whole paths
			kids = append(kids, k)
		}
	}
	slices.SortFunc(kids, func(a, b dataKid) int { return strings.Compare(a.order, b.order) })
	return kids, nil
}

// ignores reports whether git ignores the entry p of a folder with frame f, whatever else leaves it out.
func (w *dataWalk) ignores(f *frame, p string, dir bool) bool {
	git := *f
	git.lunafold, git.lunafoldKey, git.lunafoldDiff = nil, nil, nil
	d := w.rules.decide(&git, p, dir)
	return d.reason == "gitignore" || d.earlier
}

// Ignored reports which of these paths git ignores, whatever is there. It opens no folder that git ignores.
func (t *DataTree) Ignored(ctx context.Context, paths []string) (map[string]bool, error) {
	r := &OwnRules{w: t.walk(ctx, nil, nil)}
	type level struct {
		ownDir
		ignored bool
	}
	dirs := map[string]level{}
	var at func(dir string) (level, error)
	at = func(dir string) (level, error) {
		l, ok := dirs[dir]
		if ok {
			return l, nil
		}
		l.dataDir = dataDir{opens: true, frame: &frame{fold: t.fold}}
		if dir != "" {
			up, err := at(parentOf(dir))
			if err != nil {
				return l, err
			}
			l.dataDir = up.below(baseOf(dir))
			l.ignored = up.ignored || r.w.ignores(up.frame, dir, true)
		}
		if !l.ignored {
			if err := r.enter(&l.ownDir); err != nil {
				return l, err
			}
		}
		dirs[dir] = l
		return l, nil
	}
	out := map[string]bool{}
	for _, name := range paths {
		p := nfc(name)
		up, err := at(parentOf(p))
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		out[name] = up.ignored || r.w.ignores(up.frame, p, false)
	}
	return out, nil
}

// walk prepares a walk, which compares names as the disk does now.
func (t *DataTree) walk(ctx context.Context, known func(path string) bool, fn func(DataEntry) error) *dataWalk {
	t.fold = t.disk
	for _, v := range mountsBelow(t.fs.root) {
		if v.probe != nil {
			v.fold = v.probe()
		}
		if v.fold && v.kind != "apfs" {
			t.fold = contract.FoldWide
		} else if v.fold {
			t.fold = max(t.fold, contract.FoldAPFS)
		}
	}
	w := &dataWalk{t: t, ctx: ctx, known: known, fn: fn, indexes: map[string]readIndex{}, rules: newRules(nil, false)}
	fold := t.fold
	if fold == contract.FoldNone && t.o.CaseInsensitive {
		fold = contract.FoldSpace
	}
	w.rules.fold = func() contract.RuleFold { return fold }
	w.takeKept()
	return w
}

// dataWalk is one walk of a DataTree.
type dataWalk struct {
	t       *DataTree
	ctx     context.Context
	known   func(string) bool
	fn      func(DataEntry) error
	rules   *rules
	indexes map[string]readIndex
	kept    func(rel string, dir bool) contract.KeepState // nil: none is
	private []string                                      // the kept folders, for copying
}

// dataDir is a folder on the way, and what the folders above it say about it.
type dataDir struct {
	name string // on the disk, from the root
	nfc  string // the same in NFC: the space path
	// opens: the disk opens the folder by its NFC name too.
	opens bool
	frame *frame
	// ignored: git ignores the folder and all that is in it.
	ignored bool
	// folder is the data folder it is in, a space path, whose name on the disk has cut bytes; lost: that path does not open it.
	folder string
	cut    int
	lost   bool
	repo   *dataRepo
	lfs    []lfsLine // of its repository, from the top folder down
	// stays: it is, or is in, the folder of a database that does not travel.
	stays bool
}

// dataRepo is a git repository.
type dataRepo struct {
	outer *dataRepo // the one its folder is in
	path  string
	key   string
	git   string // its .git on the disk
	// macros and lfs are what the [attr] lines, and info/attributes, say about filter.
	macros map[string]bool
	lfs    []lfsLine
	told   bool // fn knows that the index cannot be read
}

// readIndex is an index as it was read; index nil: for certain it was not.
type readIndex struct {
	st    localStat
	fold  contract.RuleFold
	index *gitIndex
}

// child is the entry name of folder d, open as fd.
func (d dataDir) child(fd dirHandle, name string, st localStat) dataDir {
	c := d
	c.name = joinPath(d.name, name)
	c.nfc = c.name
	if n := nfc(name); n != name || d.name != d.nfc {
		c.nfc = joinPath(d.nfc, n)
		if n != name {
			same, err := statAt(fd, n)
			c.opens = d.opens && err == nil && same.Ino == st.Ino && same.Dev == st.Dev
		}
	}
	return c
}

// path is its path for a manifest: the space path, below a data folder with the disk's own names.
func (d dataDir) path() string {
	if d.folder == "" {
		return d.nfc
	}
	return d.folder + d.name[d.cut:]
}

// databasesTravel is the one switch for the files of a stopped database below an ignored data folder (data-moves.md §11); tests
// have it the other way.
var databasesTravel = contract.DataStoppedDatabasesTravel

const gitattributesName = ".gitattributes"

// dir looks into a folder.
func (w *dataWalk) dir(d dataDir) error {
	fd, err := w.t.fs.openDir(d.name, false)
	var names []string
	var folders map[string]bool
	if err == nil {
		defer closeDir(fd)
		names, folders, err = w.names(fd)
	}
	if err != nil {
		var up *unsafePathError
		var nd *notDirError
		switch {
		case d.name == "":
			return err
		case isNotExist(err), errors.As(err, &up), errors.As(err, &nd):
			return nil // removed or replaced since its folder was read
		}
		st, _ := w.t.fs.lstat(d.name)
		return w.fn(DataEntry{Path: d.path(), CtimeNs: st.CtimeNs, Unknown: true})
	}
	if d.name == "" {
		w.t.empty = len(names) == 0
	}
	d = w.ruled(d, names)
	if d.stays {
		if w.stopping(d.nfc) {
			return nil
		}
		return w.fn(DataEntry{Path: d.path(), Rule: contract.DataLeftDatabase}) // the page names it
	}
	if !d.ignored && d.name != "" && w.known != nil && w.known(d.nfc) {
		w.t.over[d.nfc] = true
	}

	kids, err := w.kids(d, fd, names, folders, nil)
	if err != nil {
		return err
	}
	for _, k := range kids {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		c := d.child(fd, k.name, k.st)
		switch dir := k.st.Kind == kindDir; {
		case w.t.o.elsewhere(c.nfc, dir), w.t.o.waits(c.nfc):
			w.t.left[d.name] = append(w.t.left[d.name], k.name)
		case dir:
			err = w.sub(d, c, k.name)
		default:
			err = w.file(fd, d, c, k.name, k.st)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ruled is folder d, which has these names in it, with what its own files say about them: the rule files and .gitattributes.
func (w *dataWalk) ruled(d dataDir, names []string) dataDir {
	if !databasesTravel && d.ignored && contract.IsDatabaseFolder(names) {
		d.stays = true
	}
	held := map[string]bool{}
	for _, n := range names {
		switch n {
		case ".git", gitignoreName, lunafoldignoreName, gitattributesName:
			held[n] = true
		}
	}
	if held[".git"] && !d.ignored {
		// A project of its own, whatever the folder is called.
		d.repo = &dataRepo{outer: d.repo, path: d.nfc, key: w.t.Key(d.nfc), git: joinPath(d.name, ".git"), macros: map[string]bool{}}
		d.folder, d.cut, d.lost, d.lfs = "", 0, false, nil
	}
	if held[gitattributesName] && d.repo != nil {
		if b, err := w.t.fs.readFile(joinPath(d.name, gitattributesName), maxRuleBytes); err == nil {
			d.lfs = append(slices.Clip(d.lfs), parseLFSLines(b, w.t.Key(d.nfc), d.nfc == d.repo.path, d.repo.macros, w.t.Key)...)
		}
	}
	if held[".git"] && !d.ignored {
		if b, err := w.t.fs.readFile(d.repo.git+"/info/attributes", maxRuleBytes); err == nil {
			d.repo.lfs = parseLFSLines(b, d.repo.key, true, d.repo.macros, w.t.Key)
		}
	}
	var gitignore, exclude []byte
	if !d.ignored {
		gitignore, exclude = w.rule(d, gitignoreName, held[gitignoreName]), w.rule(d, gitExcludeRel, held[".git"])
	}
	d.frame = d.frame.child(gitignore, w.rule(d, lunafoldignoreName, held[lunafoldignoreName]), exclude, d.nfc)
	return d
}

// rule reads a rule file of folder d: the laptop's own copy when it has one, else the one the folder holds.
func (w *dataWalk) rule(d dataDir, name string, held bool) []byte {
	if own := w.t.o.OwnRule; own != nil {
		if data, ok := own(joinPath(d.nfc, name)); ok {
			return data
		}
	}
	if !held {
		return nil
	}
	b, err := w.t.fs.readFile(joinPath(d.name, name), maxRuleBytes)
	if err != nil {
		return nil
	}
	return b
}

// sub goes into folder c of d, unless nothing below it can be data.
func (w *dataWalk) sub(d, c dataDir, name string) error {
	c, ok := w.into(d, c, name)
	switch {
	case !ok:
		return nil
	case name != ".git":
		if waits, err := w.copying(d, c, name); waits {
			return err
		}
		return w.dir(c)
	}
	// Of git's own files only these are ever data: the store of Git LFS, and packs over the limit.
	lfs, packs := c, c
	lfs.name, lfs.nfc = c.name+"/lfs/objects", c.nfc+"/lfs/objects"
	lfs.folder, lfs.cut, lfs.lost = lfs.nfc, len(lfs.name), !lfs.opens
	packs.name, packs.nfc = c.name+"/objects/pack", c.nfc+"/objects/pack"
	if err := w.dir(lfs); err != nil {
		return err
	}
	return w.dir(packs)
}

// into is folder c of d for whoever goes into it; ok is false when nothing below it can be data.
func (w *dataWalk) into(d, c dataDir, name string) (_ dataDir, ok bool) {
	dec := w.rules.decide(d.frame, c.nfc, true)
	ignored := dec.reason == "gitignore"
	switch {
	case dec.excluded && !ignored:
		return c, false
	case name == ".git":
		return c, !ignored && !d.ignored
	case ignored:
		if !contract.IsDataFolder(name) && (slices.Contains(toolFolders, strings.ToLower(name)) || !w.ignoredAsData(d, c)) {
			return c, false
		}
		// git's lines say nothing more in there: every file counts as ignored.
		c.ignored = true
		c.frame = &frame{fold: d.frame.fold, lunafold: d.frame.lunafold, lunafoldKey: d.frame.lunafoldKey, lunafoldDiff: d.frame.lunafoldDiff}
	}
	if c.folder == "" && contract.IsDataFolder(name) {
		c.folder, c.cut, c.lost = c.nfc, len(c.name), !c.opens
	}
	return c, true
}

// toolFolders are folders that tools fill. One that git ignores is no data, also in a data folder that git does not ignore
// (packages/models/dist).
var toolFolders = []string{"bin", "build", "coverage", "dist", "env", "obj", "out", "target"}

// ignoredAsData reports whether git ignores folder c for the data folder it is in: by a line in there, or one that names it
// (data/*, data/raw/). A line such as logs/ is about every folder of that name.
func (w *dataWalk) ignoredAsData(d, c dataDir) bool {
	if d.folder == "" {
		return false
	}
	elsewhere := joinPath(parentOf(d.folder), "?") + strings.TrimPrefix(c.nfc, d.folder)
	return w.rules.decide(d.frame, elsewhere, true).reason != "gitignore"
}

// file tells fn about file c of folder d, open as fd, when it is data.
func (w *dataWalk) file(fd dirHandle, d, c dataDir, name string, st localStat) error {
	e := DataEntry{Path: c.path(), Folder: d.folder}
	if c.opens {
		e.Own = c.nfc
	}
	lfs := w.isLFS(d, c)
	known := w.known(e.Path) || e.Own != e.Path && w.known(e.Own)
	if !known && w.stopping(c.nfc) {
		return nil
	}
	if d.folder == "" && !lfs && !known && contract.IsSmallDataFile(name, st.Size) {
		return nil // no row makes it data: most files end here
	}
	f := w.judge(d, c, st.Size, lfs, known)
	_, class := contract.DataRule(f)
	if f.Git == contract.DataGitUnsure && !d.repo.told {
		d.repo.told = true
		if err := w.fn(DataEntry{Path: d.repo.path, Unknown: true}); err != nil {
			return err
		}
	}
	if class != contract.DataYes && class != contract.DataNeeded {
		return nil
	}
	if f.Git == contract.DataGitLFS && w.isPointer(c.name, st.Size) {
		return w.fn(DataEntry{Path: e.Path, Unknown: true})
	}
	at, err := dataFileAt(fd, name, w.t.dev)
	if err != nil || at.kind != kindFile {
		return nil // removed or replaced a moment ago
	}
	e.Stat, e.CtimeNs, e.Class, e.Rule = at.stat, st.CtimeNs, class, dataPathRule(e.Path)
	if e.Rule == "" && (d.lost || d.folder == "" && !c.opens) {
		e.Rule = "nfc"
	}
	return w.fn(e)
}

// isLFS reports whether .gitattributes gives file c of folder d to Git LFS.
func (w *dataWalk) isLFS(d, c dataDir) bool {
	if d.repo == nil || len(d.lfs)+len(d.repo.lfs) == 0 {
		return false
	}
	key := w.t.Key(c.nfc)
	lfs, ok := lfsSays(d.repo.lfs, key)
	if !ok {
		lfs, _ = lfsSays(d.lfs, key)
	}
	return lfs
}

// judge finds out what the rule asks about file c of folder d; Git only where it counts.
func (w *dataWalk) judge(d, c dataDir, size int64, lfs, known bool) contract.DataFacts {
	dec := w.rules.decide(d.frame, c.nfc, false)
	ignored := d.ignored || dec.reason == "gitignore"
	f := contract.DataFacts{Path: c.path(), Size: size, Excluded: dec.excluded && dec.reason != "gitignore" || windowsGit(c.nfc) || d.stays, Ignored: ignored,
		InDataFolder: d.folder != "", Known: known, NoRoom: w.t.o.Leaves != nil && w.t.o.Leaves(c.nfc, size)}
	// What git tracks can take a file out of the data, and make data of one that git does not ignore. It never makes data of
	// an ignored file that would stay here: every writer can change the index and .gitattributes (state.md §10.1).
	if row, class := contract.DataRule(f); row > 3 && (class == contract.DataYes || lfs && !ignored) {
		f.Git = w.git(d.repo, w.t.Key(c.nfc), lfs)
	}
	return f
}

// windowsGit reports a path with a folder that Windows opens as .git and no other system does, such as ".git." or "git~1"
// (is_ntfs_dotgit of git's path.c). Nothing there is ever a big file: a device would steer git with it on another one.
func windowsGit(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		name, _, stream := strings.Cut(seg, ":")
		trimmed := strings.TrimRight(name, ". ")
		if key := strings.ToLower(trimmed); key == "git~1" || key == ".git" && (stream || trimmed != name) {
			return true
		}
	}
	return false
}

// dataPathRule is pathRule for a path that need not be NFC.
func dataPathRule(p string) string {
	if len(p) > contract.PathMaxBytes {
		return "pathMaxBytes"
	}
	for seg := range strings.SplitSeq(p, "/") {
		if len(seg) > contract.SegmentMaxBytes {
			return "segmentMaxBytes"
		}
	}
	return pathRule(nfc(p))
}

// isPointer reports whether a Git LFS file is only the pointer that git keeps for it
// (https://github.com/git-lfs/git-lfs/blob/main/docs/spec.md): its content is not on this device.
func (w *dataWalk) isPointer(name string, size int64) bool {
	if size >= 1024 {
		return false
	}
	b, err := w.t.fs.readFile(name, 1024)
	return err == nil && lfsPointer(b)
}

func lfsPointer(b []byte) bool {
	return bytes.HasPrefix(b, []byte("version https://git-lfs.github.com/spec/")) || bytes.HasPrefix(b, []byte("version https://hawser.github.com/spec/"))
}

// git is how git knows the file with this key in repository r. A file that a repository around r tracks stays git's as well.
func (w *dataWalk) git(r *dataRepo, key string, lfs bool) contract.DataGit {
	for at := r; at != nil; at = at.outer {
		x := w.index(at)
		switch {
		case x == nil && at == r:
			return contract.DataGitUnsure
		case x == nil || !x.tracks(strings.TrimPrefix(strings.TrimPrefix(key, at.key), "/")):
		case lfs && at == r:
			return contract.DataGitLFS
		default:
			return contract.DataGitTracked
		}
	}
	return contract.DataGitUntracked
}

// maxIndexBytes bounds the index files that are read: about two million files.
const maxIndexBytes = 256 << 20

// index reads what a repository tracks, once for each change of the file; nil: it cannot be read for certain.
func (w *dataWalk) index(r *dataRepo) *gitIndex {
	dir, ok := w.gitDir(r)
	if !ok {
		return nil
	}
	name := dir + "/index"
	if x, ok := w.indexes[name]; ok {
		return x.index
	}
	st, err := w.t.fs.lstat(name)
	x := readIndex{st: st, fold: w.t.fold}
	switch old, ok := w.t.indexes[name]; {
	case err != nil:
	case st.Kind == kindNone:
		// git makes the index with the first file it tracks. An index that is missing beside objects is on its way or lost.
		if w.noObjects(dir) {
			x.index = &gitIndex{}
		}
	case ok && old.fold == w.t.fold && old.st.sameFile(st):
		x = old
	default:
		if b, err := w.t.fs.readFile(name, maxIndexBytes); err == nil {
			x.index = parseGitIndex(b, w.t.Key)
		}
	}
	w.indexes[name] = x
	return x.index
}

// gitDir is where a repository keeps its index, on the disk: .git, or for a worktree or a submodule the folder that the file
// .git names. That one is followed only inside the space.
func (w *dataWalk) gitDir(r *dataRepo) (string, bool) {
	st, err := w.t.fs.lstat(r.git)
	if err != nil || st.Kind == kindDir {
		return r.git, err == nil
	}
	b, err := w.t.fs.readFile(r.git, 4096)
	to, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok {
		return "", false
	}
	if filepath.IsAbs(to) {
		to, ok = strings.CutPrefix(path.Clean(to), w.t.fs.root+"/")
	} else {
		to = path.Join(parentOf(r.git), to)
	}
	return to, ok && to != "." && validRel(to) == nil
}

// noObjects reports whether a git folder is one that git init just made. One that is still coming from another device has no HEAD: it is
// written after the objects (git.go).
func (w *dataWalk) noObjects(dir string) bool {
	if st, err := w.t.fs.lstat(dir + "/HEAD"); err != nil || st.Kind == kindNone {
		return false
	}
	for _, sub := range []struct {
		name string
		want int
	}{{"/objects", 2}, {"/objects/info", 0}, {"/objects/pack", 0}} {
		fd, err := w.t.fs.openDir(dir+sub.name, false)
		if err != nil {
			return false
		}
		names, err := readDirNames(fd)
		closeDir(fd)
		if err != nil || len(names) != sub.want {
			return false
		}
	}
	return true
}
