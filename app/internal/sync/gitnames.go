package sync

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Files that git tracks although their names are on the never-synced list, such as .npmrc (state.md §12.4). They do not sync, and their
// texts are in the repository, which does. So the device where another index lands makes them from there, as git does.

// ruleOnlyGit is the unsafe_path rule of such a file that this device leaves to git.
const ruleOnlyGit = "only_git"

// giveListed makes the files with a name of the never-synced list what the index says that is about to land with j. old is the index in
// its place, nil for none. A file goes, or gets another text, only when it holds what the old index has for it, and a copy is kept of each.
// Every other one is this device's own. The files come before the index, so whoever is killed in between does the same again. An error
// means that the index waits too.
func (e *engine) giveListed(j *dlJob, old []byte) error {
	top, ok := e.workTreeOf(parentOf(j.it.path))
	now, was := listGitIndex(j.data), &gitIndex{}
	if old != nil {
		was = listGitIndex(old)
	}
	if !ok || now == nil || was == nil {
		return nil // nobody knows for certain what git tracks there
	}
	key := func(name string) string { return name }
	if f := e.diskFold(); f != contract.FoldNone {
		key = func(name string) string { return ignoreKey(name, f) }
	}
	g := &gitGiver{e: e, j: j, repo: e.repoIn(j.it.path), now: now, key: key}
	defer g.close()
	trees := newGitIndexes(e)
	gives := func(p string) bool { // a repository inside this one has an index of its own
		return e.rules.listed(p) && e.givesGit(p, true) && trees.tree(parentOf(p)) == workTree{top, parentOf(j.it.path)}
	}
	had, has := map[string][]gitItem{}, map[string]bool{}
	for _, it := range was.items {
		had[it.name] = append(had[it.name], it)
	}
	for _, gave := range e.gave {
		// What this device did for an index that did not stay, since git wrote another one in that moment, is no person's. And what waited for
		// the commit that takes it out of git is in the index before that no more.
		it := gave.it
		if gave.index == j.it.path && !slices.ContainsFunc(had[it.name], func(old gitItem) bool { return old.id == it.id }) && (had[it.name] != nil || gave.first || gave.goes) {
			had[it.name] = append(had[it.name], it)
		}
	}
	for _, it := range now.items {
		has[key(it.name)] = true
	}
	for _, name := range slices.Sorted(maps.Keys(had)) {
		// A folder of a sparse index hides what is in it.
		if p := joinPath(top, name); !has[key(name)] && !(&gitIndex{sparse: now.sparse}).tracks(name) && gives(p) {
			if err := g.take(p, had[name]); err != nil {
				return err
			}
		}
	}
	for _, it := range now.items {
		before := had[it.name]
		same := len(before) == 1 && before[0].stage == 0 && !before[0].aside && before[0].id == it.id
		if p := joinPath(top, it.name); !same && it.stage == 0 && !it.aside && it.mode&gitTypeMask == gitFile && gives(p) {
			if err := g.give(p, it, before); err != nil {
				return err
			}
		}
	}
	return nil
}

// giveMoved is giveListed for the worktrees whose folder git finds only now: at its new place, since `git worktree move` changes no index, or
// for the first time, when the index came before the files that say where the folder is.
func (e *engine) giveMoved() {
	done := map[string]bool{}
	for _, it := range e.moved {
		part := parentOf(it.path)
		if baseOf(it.path) == ".git" { // the file in the folder, which says where the index is
			part = e.leadsIn(it.path)
		}
		if part == "" || done[part] {
			continue
		}
		done[part] = true
		index := joinPath(part, "index")
		data, err := e.fs.readFile(e.localPath(index), maxIndexBytes)
		if err == nil {
			err = e.giveListed(&dlJob{it: applyItem{path: index, ofServer: it.ofServer}, data: data}, nil)
		}
		if err != nil && !isNotExist(err) {
			e.log.Warn("files that git tracks are missing in a worktree", "index", index, "err", err)
		}
	}
	e.moved = nil
}

// workTreeOf is the folder whose files the index in part is about: a .git, the repository of a submodule or what git keeps about a linked
// worktree. ok is false where that is not certain.
func (e *engine) workTreeOf(part string) (top string, ok bool) {
	if baseOf(part) == ".git" {
		top = parentOf(part)
		data, err := e.fs.readFile(e.localPath(joinPath(part, "config")), maxGitConfigBytes)
		if c, read := readGitConfig(data); err != nil && !isNotExist(err) || !read || c.last("worktree") != "" {
			return "", false
		}
	} else if link, _ := e.linkOf(part); link != "" {
		top = parentOf(link)
	} else {
		return "", false
	}
	return top, newGitIndexes(e).tree(top) == workTree{top, part}
}

// givesGit reports whether p, a path of a work tree, is one that the never-synced list alone keeps out of the sync, by its own name or that
// of a folder around it. With tracked what git ignores counts for nothing, since git tracks the file.
func (e *engine) givesGit(p string, tracked bool) bool {
	key := ignoreKey(p, contract.FoldWide)
	if _, _, in := gitDirOf(key); in || pathRule(p) != "" || windowsGit(p) || slices.Contains(strings.Split(key, "/"), ".lunafold-keep-here") {
		return false // no index of git's names such a path, and that mark would keep a folder here (keep-here.md §3)
	}
	v := &ruleView{e: e, down: true, noGit: tracked}
	f, listed := e.rootFrame(), false
	f.down = true
	for at, rest := "", p; ; {
		if f = v.childFrame(f, at, nil); f == nil {
			return false
		}
		name, more, isDir := strings.Cut(rest, "/")
		at, rest = joinPath(at, name), more
		d := e.rules.decide(f, at, isDir)
		if d.excluded && (d.reason != "never_synced" || d.earlier) {
			return false
		}
		if listed = listed || d.excluded; !isDir {
			r := e.recs[p]
			return listed && !(r != nil && e.rules.overrideEntry(d, r.NSO))
		}
	}
}

// gitGiver does the work of giveListed for one index.
type gitGiver struct {
	e      *engine
	j      *dlJob
	repo   string
	now    *gitIndex
	key    func(string) string
	walk   *gitWalk
	refs   *gitWalk // went through all that the refs lead to (committed)
	filter *gitFilters
}

func (g *gitGiver) close() {
	for _, w := range []*gitWalk{g.walk, g.refs} {
		if w != nil {
			w.close()
		}
	}
}

// here is what the disk has at p. holds says whose text of ids it is, -1 for none of them: then it is this device's own, or no file.
func (g *gitGiver) here(p string, ids ...gitItem) (st localStat, holds int, err error) {
	if st, err = g.e.lstatPath(p); err != nil || st.Kind != kindFile {
		return st, -1, err
	}
	data, err := g.e.fs.readFile(g.e.localPath(p), maxGitNames)
	if err != nil {
		if g.e.fs.unread(err) {
			return st, -1, err
		}
		return st, -1, nil
	}
	return st, slices.IndexFunc(ids, func(it gitItem) bool { return sameAsObject(data, it.id, g.e.fs.windows) }), nil
}

// take removes the file at p, which git does not track any more, when a commit took it out of git. It stays where somebody may want to go on
// with it: git ignores it now, or the commit that had it was undone.
func (g *gitGiver) take(p string, had []gitItem) error {
	e, name := g.e, g.e.localPath(p)
	st, holds, err := g.here(p, had...)
	if err != nil {
		return g.failed(p, err, false)
	}
	env := contract.IsValuesFile(fold(p))
	switch {
	case holds < 0 || contract.IsProtectedFold(p, e.ruleFold()):
		return nil
	case env && e.laptop(): // the owner works with it, and .gitignore often comes a commit later
		return nil
	case !env && !e.givesGit(p, false): // on a server an old .env that stays would count as its own, before the owner's values (values.md §6.2)
		return nil
	case !g.now.whole: // `git rm --cached`: the commit comes later, and the .gitignore with it
		e.gives(p, gaveText{index: g.j.it.path, it: had[holds], goes: true})
		return nil
	case !g.committed(had[holds].id):
		return nil
	}
	if err := g.keep(name); err != nil {
		return g.failed(p, err, false)
	}
	err = e.fs.removeOld(name, st, false)
	e.markDirty(p)
	if err != nil {
		return g.failed(p, err, false)
	}
	e.gives(p, gaveText{index: g.j.it.path, it: gitItem{name: had[0].name, aside: true}})
	for d := parentOf(p); e.recs[d].left() && e.removeDir(e.localPath(d)) == nil; d = parentOf(d) { // as in applyDelete
		e.delRec(d)
	}
	return nil
}

// committed reports whether a commit that a ref here leads to has the text id: one that only an index had goes with the next `git gc`.
func (g *gitGiver) committed(id string) bool {
	if g.refs == nil {
		w, err := lookTwice(func() (*gitWalk, error) {
			w, err := g.e.walkGit(g.repo, nil)
			if err = errors.Join(err, w.from(true, false)); err == nil {
				err = w.run(context.Background())
			}
			if err != nil {
				w.close()
			}
			return w, err
		})
		if err != nil {
			g.e.log.Warn("nobody knows which texts the commits here have", "repository", g.repo, "err", err)
			return false
		}
		g.refs = w
	}
	p, at := findIn(g.refs.packs, id)
	return g.refs.loose[id] || p != nil && p.met[at]
}

// give writes the text of it at p, where nothing is or a text of had.
func (g *gitGiver) give(p string, it gitItem, had []gitItem) error {
	e, name := g.e, g.e.localPath(p)
	st, holds, err := g.here(p, append([]gitItem{it}, had...)...)
	if err != nil {
		return g.failed(p, err, true)
	}
	if holds == 0 || holds < 0 && st.Kind != kindNone {
		return nil
	}
	env := contract.IsValuesFile(fold(p))
	owners := env && st.Kind != kindNone && e.laptop() && g.j.it.ofServer // no server puts another text in the place of the one that a person has
	if owners || contract.IsProtectedFold(p, e.ruleFold()) || g.filtered(it.name) {
		e.leaveToGit(p)
		return nil
	}
	text, err := g.text(it.id)
	if err != nil || lfsPointer(text) {
		if err != nil {
			e.log.Warn("the text of a file that git tracks cannot be read here", "path", p, "err", err)
		}
		e.leaveToGit(p)
		return nil
	}
	// The file gets the time that it has where somebody gave it to git, or now when it takes the place of another one (§5.4). An environment
	// file never looks newer than it is: once git lets go of it, the newest one goes to the servers (values.md §4.4).
	mtime := min(it.mtimeMs, e.clock().Now().UnixMilli())
	if st.Kind == kindFile {
		if !env {
			mtime = 0
		}
		if err := g.keep(name); err != nil {
			return g.failed(p, err, true)
		}
	}
	_, err = e.fs.writeFile(name, it.mode == gitExec, mtime, func(w ioWriter) error { _, err := downloadWriter(w).Write(text); return err }, func(cur localStat) error {
		if cur.Kind != st.Kind || cur.Kind != kindNone && (!unchanged(cur, st) || !e.fs.windows && cur.CtimeNs != st.CtimeNs) {
			return errLocalChanged
		}
		return nil
	})
	if e.markDirty(p); err != nil {
		return g.failed(p, err, true)
	}
	e.gives(p, gaveText{index: g.j.it.path, it: gitItem{name: it.name, id: it.id, aside: true}, first: st.Kind == kindNone})
	return nil
}

// gaveText is a file as giveListed left it for an index that was about to land. It is known until that index has been in its place for
// gitLockRetryMs, or the program ends: a git command that read the one before can put its own there until then.
type gaveText struct {
	index string
	it    gitItem   // without an id when the file went
	first bool      // nothing was in its place
	goes  bool      // nothing was done yet: the file goes when the index of a commit without it lands
	there time.Time // since when the index says the same
}

func (e *engine) gives(p string, t gaveText) {
	if e.gave == nil {
		e.gave = map[string]gaveText{}
	}
	e.gave[p] = t
}

// settleGiven gives each of these files what the index here says, when the one that it was made for did not stay.
func (e *engine) settleGiven() {
	x, anew, now := gitSame{fs: e.fs}, map[string]map[string]gaveText{}, e.clock().Now()
	for p, t := range e.gave {
		if _, waits := e.deferred[t.index]; waits || e.indexLocked(parentOf(t.index)) {
			continue
		}
		name := e.localPath(p)
		it, known := x.item(name)
		st, err := e.fs.lstat(name)
		stays := !t.there.IsZero() && now.Sub(t.there) >= contract.GitLockRetryMs*time.Millisecond
		switch {
		case !known || err != nil:
		case t.goes && it.id == "" && x.holds(name, t.it):
		case t.goes, stays, t.it.id == "" && st.Kind != kindNone, t.it.id != "" && !x.holds(name, t.it):
			delete(e.gave, p) // from here on it is like every other file
		case it.id != t.it.id:
			if anew[t.index] == nil {
				anew[t.index] = map[string]gaveText{}
			}
			anew[t.index][p] = t
		case t.there.IsZero():
			t.there = now
			e.gave[p] = t
		}
	}
	for index, files := range anew {
		data, err := e.fs.readFile(e.localPath(index), maxIndexBytes)
		if err != nil {
			continue
		}
		it := applyItem{path: index}
		if r := e.recs[index]; r != nil {
			it.ofServer = r.OfServer
		}
		if err = e.giveListed(&dlJob{it: it, data: data}, data); err != nil {
			e.log.Warn("files that git tracks wait for the next look", "index", index, "err", err)
			continue
		}
		for p, was := range files {
			if t := e.gave[p]; t == was || t.goes { // the person here did that with git, and wants the file as it is
				delete(e.gave, p)
			}
		}
	}
}

// keep puts a copy of what is at name into kept/files before it goes. Git can have it in no commit, and nobody can say so for certain.
func (g *gitGiver) keep(name string) error {
	_, err := g.e.keptFiles.put(g.e.fs, name)
	return err
}

// failed says what an error at p means: nil when the index can land without that file, which is named then if it should be here (comes).
func (g *gitGiver) failed(p string, err error, comes bool) error {
	var up *unsafePathError
	var nd *notDirError
	never := errors.As(err, &up) || errors.As(err, &nd) || errors.Is(err, syscall.EILSEQ) || errors.Is(err, syscall.ENAMETOOLONG) ||
		errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS)
	switch {
	case errors.Is(err, errLocalChanged):
		return nil // somebody wrote it in this moment, and that is this device's own
	case noSpace(err), !never && g.j.it.tries+1 < applyTriesMax:
		return err
	}
	g.e.log.Warn("a file that git tracks stays as it is", "path", p, "err", err)
	if comes {
		g.e.leaveToGit(p)
	}
	return nil
}

// text is the text with that id in the repository. Git can move an object while somebody looks for it.
func (g *gitGiver) text(id string) ([]byte, error) {
	return lookTwice(func() (text []byte, err error) {
		if g.walk == nil {
			if g.walk, err = g.e.walkGit(g.repo, nil); err != nil {
				return nil, errors.Join(err, g.anew())
			}
		}
		if text, err = g.walk.text(id); err != nil {
			err = errors.Join(err, g.anew())
		}
		return text, err
	})
}

func (g *gitGiver) anew() error {
	g.close()
	g.walk = nil
	return nil
}

// gitFilters are the lines of the .gitattributes that give files to a filter, those of info/attributes apart: they count more.
type gitFilters struct {
	info, lines []lfsLine
	unread      bool
}

// filtered reports whether git writes the file name through a filter, such as git-crypt: its text in the repository is not that of the file.
// The .gitattributes are those of the index, as for git in a checkout. One that cannot be read may say anything.
func (g *gitGiver) filtered(name string) bool {
	if g.filter == nil {
		g.filter = &gitFilters{}
		macros, any := map[string]bool{}, func(filter string) bool { return filter != "" }
		for _, it := range g.now.items { // the one in the top folder first, and each before those below it
			if dir := parentOf(it.name); baseOf(it.name) == gitattributesName && it.stage == 0 {
				text, err := g.text(it.id)
				g.filter.unread = g.filter.unread || err != nil
				g.filter.lines = append(g.filter.lines, parseFilterLines(text, g.key(dir), dir == "", macros, g.key, any)...)
			}
		}
		info, err := g.e.fs.readFile(g.e.localPath(joinPath(g.repo, "info/attributes")), maxRuleBytes)
		g.filter.unread = g.filter.unread || err != nil && !notThere(err)
		g.filter.info = parseFilterLines(info, "", true, macros, g.key, any)
	}
	filtered, ok := lfsSays(g.filter.info, g.key(name))
	if !ok {
		filtered, _ = lfsSays(g.filter.lines, g.key(name))
	}
	return filtered || g.filter.unread
}

// leaveToGit names a file that git tracks and that this device does not write.
func (e *engine) leaveToGit(p string) {
	e.warn(contract.WarnUnsafePath, p, skipMessages[ruleOnlyGit], map[string]any{"path": p, "rule": ruleOnlyGit})
}

// endOnlyGit takes back what leaveToGit said once git brought the file, or does not track it any more.
func (e *engine) endOnlyGit() {
	x := gitSame{fs: e.fs}
	for _, p := range e.warnedKeys(contract.WarnUnsafePath) {
		if e.unsafeRule(p) != ruleOnlyGit {
			continue
		}
		if it, known := x.item(e.localPath(p)); known && (it.id == "" || x.holds(e.localPath(p), it)) {
			e.clearWarn(contract.WarnUnsafePath, p)
		}
	}
}

// hasObjectID reports whether git gives a file with this text the object id, in raw bytes of SHA-1 or SHA-256.
func hasObjectID(text []byte, id string) bool {
	h := sha1.New()
	if len(id) == sha256.Size {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", len(text))
	h.Write(text)
	return string(h.Sum(nil)) == id
}

// sameAsObject reports whether text is that of the object id, on a PC also with the ends of lines that git gives it there (core.autocrlf).
func sameAsObject(text []byte, id string, windows bool) bool {
	return hasObjectID(text, id) || windows && hasObjectID(bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")), id)
}

// gitSame reads what the indexes around files say of them, each once. Names are those on the disk.
type gitSame struct {
	fs    *localFS
	repos map[string]*gitSameRepo // by the folder that a file is in
}

type gitSameRepo struct {
	top    string
	name   string // the index
	st     localStat
	items  map[string]gitItem // read with the first question
	unread bool               // nobody knows what it tracks
}

// repo is the repository around folder dir, nil for none.
func (x *gitSame) repo(dir string) *gitSameRepo {
	if r, ok := x.repos[dir]; ok {
		return r
	}
	var r *gitSameRepo
	at := joinPath(dir, ".git")
	if st, err := x.fs.lstat(at); err == nil && st.Kind == kindNone {
		if dir != "" {
			r = x.repo(parentOf(dir))
		}
	} else {
		git, ok := (&dataWalk{t: &DataTree{fs: x.fs}}).gitDir(&dataRepo{git: at})
		r = &gitSameRepo{top: dir, name: joinPath(git, "index")}
		if ok {
			r.st, err = x.fs.lstat(r.name)
		}
		r.unread = !ok || err != nil
	}
	if x.repos == nil {
		x.repos = map[string]*gitSameRepo{}
	}
	x.repos[dir] = r
	return r
}

// item is what the index around the file name says of it, without an id when git does not track it. known is false when that cannot be read.
func (x *gitSame) item(name string) (it gitItem, known bool) {
	r := x.repo(parentOf(name))
	if r == nil || !r.unread && r.st.Kind == kindNone {
		return it, true
	}
	if r.items == nil && !r.unread {
		data, err := x.fs.readFile(r.name, maxIndexBytes)
		list := listGitIndex(data)
		if r.unread = err != nil || list == nil; !r.unread {
			r.items = map[string]gitItem{}
			for _, it := range list.items {
				r.items[it.name] = it
			}
		}
	}
	return r.items[strings.TrimPrefix(strings.TrimPrefix(name, r.top), "/")], !r.unread
}

// holds reports whether the file name has the text of it.
func (x *gitSame) holds(name string, it gitItem) bool {
	st, err := x.fs.lstat(name)
	if err != nil || st.Kind != kindFile {
		return false
	}
	data, err := x.fs.readFile(name, maxGitNames)
	return err == nil && sameAsObject(data, it.id, x.fs.windows) && !lfsPointer(data)
}

// inGitNow is what asInGit found last, by the stats of the file and of the index.
type inGitNow struct {
	mu   gosync.Mutex
	seen map[string]inGitSeen
}

type inGitSeen struct {
	file, index localStat
	same        bool
}

// asInGit are the files of e.home in folder that stay here for their names and are exactly as git's index has them: the other machines
// make them from there (giveListed), so nothing of them is on this device alone.
func (e *engine) asInGit(folder string) map[string]bool {
	e.mu.Lock()
	var files []string
	for p, why := range e.home {
		if why == contract.HomePrivate && !strings.HasSuffix(p, "/") && (folder == "" || isUnder(p, folder)) && !contract.IsProtectedFold(p, contract.FoldWide) {
			files = append(files, p)
		}
	}
	e.mu.Unlock()
	if len(files) == 0 {
		return nil
	}
	l, err := openRoot(filepath.Clean(e.root), false)
	if err != nil {
		return nil
	}
	defer l.Close()
	x, same := gitSame{fs: l}, map[string]bool{}
	e.inGitNow.mu.Lock()
	defer e.inGitNow.mu.Unlock()
	seen := map[string]inGitSeen{}
	for _, p := range files {
		r := x.repo(parentOf(p))
		st, err := l.lstat(p)
		if r == nil || err != nil {
			continue
		}
		now, ok := e.inGitNow.seen[p]
		if !ok || !now.file.sameFile(st) || !now.index.sameFile(r.st) {
			it, _ := x.item(p)
			now = inGitSeen{st, r.st, it.id != "" && it.stage == 0 && !it.aside && it.mode&gitTypeMask == gitFile && x.holds(p, it)}
		}
		seen[p], same[p] = now, now.same
	}
	for p, was := range e.inGitNow.seen {
		if folder != "" && !isUnder(p, folder) { // nobody asked about it now
			seen[p] = was
		}
	}
	e.inGitNow.seen = seen
	return same
}
