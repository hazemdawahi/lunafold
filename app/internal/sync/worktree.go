package sync

import (
	"bytes"
	"context"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A git worktree is one more folder of a repository, and git keeps an entry for each in .git/worktrees/<name>, which names
// the folder by its whole path. The entry goes only where the files of the worktree go (state.md §12.1, D-1070). Most tools
// make theirs outside the linked folder, so the files stay on the computer that made them. On another computer that path
// leads nowhere: a `git worktree prune` there would take the entry away, and here an agent would stand in a folder that is
// no repository any more.

// treeNotes is what the engine remembers about worktrees between two looks. Nothing of it has to outlive the process.
type treeNotes struct {
	left  map[string]bool      // the .git folders that another device deleted and that stay here for what is in them
	came  map[string]*cameGit  // the .git folders that came to the place of another one
	again bool                 // there is a new one in left, or a new place for what is in them
	scans int                  // the full look that went through left last
	repos []string             // the .git folders here (gitDirs)
	stays map[string]treeStays // the answers of staysHere, until the rules are read anew
	texts map[string]treeText  // what the router has in the files gitdir (gitdirThere)
}

// cameGit is when a .git folder came to the place of another one, and whether the entries in it wait for a look (settleTrees).
type cameGit struct {
	at    time.Time
	check bool
}

// treeEntry is the entry .git/worktrees/<name> that p is, or is in; "" for any other path.
func treeEntry(p string) string {
	if !strings.Contains(p, ".git/worktrees/") {
		return "" // nearly every path of a scan
	}
	g, inner, _ := gitDirOf(p)
	rest, ok := strings.CutPrefix(inner, "worktrees/")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, "/")
	return joinPath(g, "worktrees/"+name)
}

// treeFolder is the folder of the worktree whose entry, name on the disk of l, has the text gitdir, and its path in the
// linked folder when it lies there. own: git here wrote the text. It has the path as that was then: a link may stand on the
// way by now, and a disk that folds names takes other letters for the same. A path that another device wrote is only compared
// with the linked folder, as it was typed and as it is, and never looked up: a PC would call the computer that it names.
func treeFolder(l *localFS, name string, gitdir []byte, folds, own bool) (dir, p string, inside bool) {
	if len(gitdir) > 4*contract.PathMaxBytes {
		return "", "", false // no path of a computer
	}
	at := filepath.FromSlash(strings.TrimSpace(string(gitdir)))
	if !filepath.IsAbs(at) { // worktree.useRelativePaths
		at = filepath.Join(l.root, filepath.FromSlash(name), at)
	}
	root := l.configured
	if dir = filepath.Dir(at); own {
		dir, root = resolved(dir), resolved(l.root)
	}
	if p, inside = below(l.root, dir, folds); !inside {
		p, inside = below(root, dir, folds)
	}
	return dir, p, inside
}

// resolved is dir with no link on the way. What is not there any more keeps its name.
func resolved(dir string) string {
	for up, rest := dir, ""; ; up, rest = filepath.Dir(up), filepath.Join(filepath.Base(up), rest) {
		if real, err := filepath.EvalSymlinks(up); err == nil {
			return filepath.Join(real, rest)
		} else if up == filepath.Dir(up) {
			return dir
		}
	}
}

// below gives dir as a space path from the folder root, when it is root or lies in it.
func below(root, dir string, folds bool) (p string, ok bool) {
	parts := func(s string) []string {
		return strings.FieldsFunc(nfc(filepath.ToSlash(s)), func(r rune) bool { return r == '/' })
	}
	r, d := parts(root), parts(dir)
	if len(d) < len(r) {
		return "", false
	}
	for i := range r {
		if r[i] != d[i] && !(folds && strings.EqualFold(r[i], d[i])) {
			return "", false
		}
	}
	return strings.Join(d[len(r):], "/"), true
}

// syncs reports whether the files of a worktree go to the other devices. gitdir is the text of the file gitdir in its entry:
// <the worktree's folder>/.git. own: it is the one on this disk. The rules are those of rules: what is sent and what comes are not
// asked alike, since nothing new is sent from a folder whose rule file is still to come (D-1368).
func (e *engine) syncs(entry string, gitdir []byte, own bool, rules *ruleView) bool {
	dir, p, inside := treeFolder(e.fs, e.localPath(entry), gitdir, e.diskFold() != contract.FoldNone, own)
	if !inside {
		return dir != "" && e.inSpaces(dir) // of another workspace on this computer
	}
	if p == "" {
		return true
	}
	// git makes none in a .git: the path of another system ends up there.
	_, _, in := gitDirOf(p)
	return !in && pathRule(p) == "" && !rules.decide(p, true).excluded
}

// treeStays is what the file gitdir of an entry said when it was read last: its content, "" when it does not say where the
// folder is, and whether that folder syncs: by the rules for what is sent, and by those for what comes.
type treeStays struct {
	st                   localStat
	text                 string
	syncs, comes, tables bool
}

// staysHere reports whether entry is of a worktree whose files do not sync from here, so nothing of it is sent. An entry that
// does not say where its folder is, because git is just making it, is not sent before it does. It is asked for every path in
// the entry, so the answer stands while the file gitdir and the rules do.
func (e *engine) staysHere(entry string) bool { return e.staysBy(entry, false) }

// staysBy is staysHere, for what comes from another device too.
func (e *engine) staysBy(entry string, comes bool) bool {
	comes = comes && !zzMut("2")
	where := joinPath(entry, "gitdir")
	st, err := e.lstatPath(where)
	t, known := e.trees.stays[entry]
	if !known || err != nil || !unchanged(st, t.st) {
		t = treeStays{st: st, tables: e.reftable(parentOf(parentOf(entry)))}
		data, err2 := e.fs.readFile(e.localPath(where), maxRuleBytes)
		if len(bytes.TrimSpace(data)) > 0 {
			t.text = digestBytes(data).ContentID
			t.syncs, t.comes = e.syncs(entry, data, true, e.upRules), e.syncs(entry, data, true, e.downRules)
		}
		if e.trees.stays == nil {
			e.trees.stays = map[string]treeStays{}
		}
		if err == nil && (err2 == nil || st.Kind == kindNone) { // else a program on a PC keeps the file to itself for a moment
			e.trees.stays[entry] = t
		}
	}
	r := e.recs[where]
	switch {
	case t.tables:
		return false
	case t.text == "":
		return !r.observed() // else git is taking it away, and that goes on
	case r.remote() && !r.observed() && r.Writer != e.deviceID() && r.ContentID != t.text:
		return true // the hub has another device's worktree with this name: two stay two
	}
	return !t.syncs && !(comes && t.comes)
}

// reftable reports whether .git directory g has its refs in git's newer format, tables. What is written there about worktrees and
// their branches is not known here, so all of it syncs as every other file does.
func (e *engine) reftable(g string) bool {
	st, err := e.lstatPath(joinPath(g, "reftable"))
	return err == nil && st.Kind == kindDir
}

// staysHere is engine.staysHere for the folder that Measure counts: p is a path in the space, name the same on the disk.
func (m *measure) staysHere(p, name string) bool {
	if entry := treeEntry(p); entry == "" || entry != p {
		return false // below an entry that counts, or none
	}
	if st, err := m.fs.lstat(joinPath(parentOf(parentOf(name)), "reftable")); err == nil && st.Kind == kindDir {
		return false // as engine.reftable
	}
	data, err := m.fs.readFile(joinPath(name, "gitdir"), maxRuleBytes)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return true
	}
	fold := m.rules.fold()
	_, at, inside := treeFolder(m.fs, name, data, fold != contract.FoldNone, true)
	if at == "" {
		return !inside
	}
	if _, _, in := gitDirOf(at); in || pathRule(at) != "" {
		return true
	}
	f, dir := &frame{fold: fold}, ""
	for _, part := range strings.Split(at, "/") {
		f = f.child(m.rule(dir, gitignoreName), m.rule(dir, lunafoldignoreName), m.rule(dir, gitExcludeRel), dir)
		if dir = joinPath(dir, part); m.rules.decide(f, dir, true).excluded {
			return true
		}
	}
	return false
}

// leadsAway reports whether the entry that p is in, from another device, has no place here: its folder is none that syncs
// here, or a worktree here has that name. It is recorded and not written, as the `.git` file of such a worktree
// (gitdirInside). en is what comes to p.
func (e *engine) leadsAway(ctx context.Context, p string, en *contract.Entry) (bool, error) {
	entry := treeEntry(p)
	if entry == "" || e.reftable(parentOf(parentOf(entry))) {
		return false, nil
	}
	where := joinPath(entry, "gitdir")
	r := e.recs[where]
	here, err := e.fs.readFile(e.localPath(where), maxRuleBytes)
	switch {
	case err == nil && e.staysBy(entry, true):
		return true, nil
	case p == where:
	case r.remote():
		// As the file gitdir: synced, or git here just took it away, or it led away. When it is here, it leads to a folder that syncs.
		return !r.observed() && (err != nil || zzMut("2")), nil
	default:
		en = nil
	}
	there, err2 := e.gitdirThere(ctx, entry, en)
	if err2 != nil || there == nil { // not all of the entry is at the hub: the rest comes with this file
		return !r.observed(), err2
	}
	rules := e.downRules
	if zzMut("2") {
		rules = e.upRules
	}
	if !e.syncs(entry, there, false, rules) || err == nil && !(r.remote() && r.observed()) && !bytes.Equal(here, there) {
		return true, nil
	}
	if p == where && !r.observed() {
		for q, qr := range e.recs {
			if q != where && treeEntry(q) == entry && qr.remote() && !qr.observed() {
				e.refetch[q] = false
			}
		}
	}
	return false, nil
}

// withLinks adds to deletes what this device only recorded of the worktrees that another one made in the linked folder, at a path
// that is not here (leadsAway, gitdirInside): the entry goes with its repository, also when another clone is in that place, and the
// `.git` file with the folder around it. Else a project that is deleted here comes back everywhere with nothing else in it. Only an
// entry that keeps the name of a commit in another repository here stays: the project was renamed or copied (treeElsewhere). What is on
// its way here stays too, and with the file gitdir the whole entry: this device asked for it, since it holds work that the delete had not
// seen (deletedHere).
func (e *engine) withLinks(out *scanOut, deletes []change) []change {
	phases, stays := map[string]int{}, map[string]bool{}
	for d := range out.left {
		phases[d] = phaseMain
	}
	for _, c := range deletes {
		if c.kind == contract.EntryDir {
			phases[c.path] = c.phase
		}
	}
	for p, r := range e.recs {
		if len(phases) == 0 {
			break
		}
		entry, d, with := treeEntry(p), parentOf(p), p
		if entry != "" {
			d, with = parentOf(parentOf(entry)), joinPath(entry, "gitdir")
		} else if baseOf(p) != ".git" || r.Kind != contract.EntryFile {
			continue
		}
		if phase, gone := phases[d]; gone && !e.comesLater(p) && !e.comesLater(with) && r.remote() && !r.observed() && out.items[p] == nil && !e.reviewHeld(p) {
			if _, known := stays[entry]; !known {
				stays[entry] = entry != "" && e.namedElsewhere(out, entry)
			}
			if !stays[entry] {
				deletes = append(deletes, deleteChange(p, r, phase))
			}
		}
	}
	return deletes
}

// namedElsewhere reports whether another repository on this disk has the ref that the computer of the worktree gave to its commit:
// it has no branch, and that ref goes when the entry goes (nameCommits).
func (e *engine) namedElsewhere(out *scanOut, entry string) bool {
	head := e.recs[joinPath(entry, "HEAD")]
	if !head.remote() {
		return false
	}
	repos := slices.Clone(e.gitDirs())
	for p, it := range out.items {
		if baseOf(p) == ".git" && it.st.Kind == kindDir {
			repos = append(repos, p)
		}
	}
	return slices.ContainsFunc(repos, func(g string) bool {
		id, err := e.commitOf(g, joinPath(treeRefs, head.Writer+"/"+treeRefName(baseOf(entry))))
		return !isUnder(entry, g) && (id != "" || err != nil)
	})
}

// treeText is what the router had in the file gitdir of an entry when it was asked last.
type treeText struct {
	data []byte
	at   time.Time
}

// gitdirThere is the text of the file gitdir that the router has in entry; nil when it has none. The files of an entry come
// together, so one answer stands for all of them for a moment. en is the version of that file that comes now, if it does.
func (e *engine) gitdirThere(ctx context.Context, entry string, en *contract.Entry) ([]byte, error) {
	t, now := e.trees.texts[entry], e.clock().Now()
	if t.data != nil && (en == nil && now.Sub(t.at) < gitRetry || en != nil && digestBytes(t.data).ContentID == en.ContentID) {
		return t.data, nil
	}
	where := joinPath(entry, "gitdir")
	var err error
	if comes := e.coming[where]; en == nil && comes != nil {
		if en, _, err = e.counts(where, comes, nil); err != nil {
			return nil, err
		}
	}
	if en == nil {
		if en, _, err = e.hubNow(ctx, where); err != nil {
			return nil, err
		}
	}
	data, err := e.content(ctx, en)
	if err == nil && data != nil {
		if e.trees.texts == nil {
			e.trees.texts = map[string]treeText{}
		}
		e.trees.texts[entry] = treeText{data, now}
	}
	return data, err
}

// stored is the content of the small file that the router has at p now; nil when it has none.
func (e *engine) stored(ctx context.Context, p string) ([]byte, error) {
	en, _, err := e.hubNow(ctx, p)
	if err != nil {
		return nil, err
	}
	return e.content(ctx, en)
}

// content is what the small file en holds; nil for any other entry.
func (e *engine) content(ctx context.Context, en *contract.Entry) ([]byte, error) {
	if en == nil || en.Kind != contract.EntryFile || en.Size > maxRuleBytes {
		return nil, nil
	}
	var buf bytes.Buffer
	err := e.writeChunks(ctx, &buf, en.Chunks)
	return append([]byte{}, buf.Bytes()...), err
}

// gitLeft notes that .git directory g, which another device deleted, stays here for what is in it.
func (e *engine) gitLeft(g string) {
	if e.trees.left != nil {
		e.trees.left[g] = true
	}
	e.trees.again, e.trees.repos = true, nil
}

// gitCame notes that another device wrote the entry en of .git directory g, which was r here until now. A new version of it says
// that another repository came to this place (replaced).
func (e *engine) gitCame(g string, r *record, en *contract.Entry) {
	e.trees.again, e.trees.repos = true, nil
	if r.left() || r.observed() && r.Version != en.Version {
		if e.trees.came == nil {
			e.trees.came = map[string]*cameGit{}
		}
		e.trees.came[g] = &cameGit{at: e.clock().Now(), check: true}
		e.markDirty(g)
	}
}

// justCame reports whether another .git came to the place of g a moment ago: nothing is written into it yet.
func (e *engine) justCame(g string) bool {
	c := e.trees.came[g]
	return c != nil && e.clock().Now().Sub(c.at) < contract.GitLockMaxWaitMs*time.Millisecond
}

// settleTrees finds a place for the entries that stayed here when another device renamed, moved or deleted their repository, or
// cloned it again (D-1073). A rename goes up as a new folder, in many commits, and says nothing about them: the repository that
// has the commit of a worktree now is the one that it belongs to. In a new clone without that commit the entry goes aside, or
// `git fetch` fails there. In the worktree itself nothing changes: `git worktree repair` connects it again.
func (e *engine) settleTrees() {
	t := &e.trees
	if t.left == nil { // after the start
		t.left = map[string]bool{}
		for p, r := range e.recs {
			if r.left() && baseOf(p) == ".git" {
				t.left[p] = true
			}
		}
	}
	maps.DeleteFunc(t.texts, func(entry string, x treeText) bool { // that of a worktree which is not here stays (wantingToo)
		r := e.recs[joinPath(entry, "gitdir")]
		return e.clock().Now().Sub(x.at) >= gitRetry && (!r.remote() || r.observed())
	})
	if t.again || t.scans != e.scans {
		t.again, t.scans, t.repos = false, e.scans, nil
		for g := range t.left {
			d := joinPath(g, "worktrees")
			if !e.recs[g].left() {
				delete(t.left, g)
			} else if e.moveTrees(g, false); !e.recs[d].remote() {
				for rest := true; rest && e.removeDir(e.localPath(d)) == nil; rest = e.recs[d].left() {
					e.delRec(d)
					d = parentOf(d)
				}
			}
		}
	}
	for g, c := range t.came {
		if c.check && (e.recs[g].left() || len(e.dirNames(joinPath(g, "worktrees"))) == 0 || e.allHere(g) && e.moveTrees(g, true)) {
			c.check = false
		}
	}
}

// allHere reports whether .git directory g, which another device writes, is complete: the commit that is checked out there comes
// after all objects, and what git deleted comes at last.
func (e *engine) allHere(g string) bool {
	objects := joinPath(g, "objects")
	for p := range e.deferred {
		if isUnder(p, objects) {
			return false
		}
	}
	for p := range e.refetch {
		if isUnder(p, objects) {
			return false
		}
	}
	if e.isStill(g) {
		return false // nothing moves there now
	}
	id := e.checkedOut(g)
	return id != "" && e.gitHasObjects(g, []string{id})
}

// moveTrees moves each entry of a worktree in .git directory g whose commits are not there to the repository here that has them. One
// whose commits are nowhere goes aside when a new clone is in this place, and stays when nothing is. It is false when one could
// not be moved now.
func (e *engine) moveTrees(g string, clone bool) bool {
	trees, err := e.treesOf(g)
	if st, err2 := e.lstatPath(joinPath(g, "objects/info/alternates")); err != nil || err2 != nil || st.Kind != kindNone {
		return err == nil && err2 == nil // some of its objects are in another folder
	}
	all := true
	for _, n := range trees {
		entry := joinPath(g, "worktrees/"+n)
		ids := e.treeCommits(entry)
		if ids[0] == "" || clone && (!e.staysHere(entry) || e.gitHasObjects(g, ids)) {
			continue
		}
		to := e.aside(entry)
		if home := e.homeOf(entry, ids); home != "" {
			to = joinPath(home, "worktrees/"+n)
		} else if !clone {
			continue
		}
		err := e.wholePath(entry)
		if err == nil {
			err = e.fs.rename(e.localPath(entry), e.localPath(to))
		}
		if err != nil {
			e.log.Warn("the entry of a worktree stays in a repository that another device took away", "worktree", entry, "to", to, "err", err)
			all = false
			continue
		}
		e.log.Info("the entry of a worktree goes where its repository is", "worktree", entry, "now", to)
		e.markDirty(parentOf(to))
	}
	return all
}

// checkedOut is the commit that the HEAD in dir names, a .git directory or the entry of a worktree; "" when it names none.
func (e *engine) checkedOut(dir string) string {
	head := e.headOf(dir)
	if isObjectID(head) {
		return head
	}
	g, _, _ := gitDirOf(dir)
	id, _ := e.commitOf(g, strings.TrimPrefix(head, "ref: "))
	return id
}

// treeCommits are the commit that the worktree of entry is at, "" when nothing says it, and the ones that it was made on in there. They
// are the last ones in git's own log of the worktree: its branch can be gone or on another commit by now.
func (e *engine) treeCommits(entry string) (ids []string) {
	log, _ := e.fs.readFile(e.localPath(joinPath(entry, "logs/HEAD")), maxRefBytes)
	for _, l := range slices.Backward(strings.Split(strings.TrimSpace(string(log)), "\n")) {
		f := strings.SplitN(l, " ", 3) // as in wentOn
		if len(f) < 3 || !isObjectID(f[1]) {
			break
		}
		ids = append(ids, f[1])
		if _, did, _ := strings.Cut(f[2], "\t"); drops(did, true) {
			break
		}
	}
	if head := e.headOf(entry); len(ids) == 0 || isObjectID(head) && head != ids[0] {
		return []string{e.checkedOut(entry)}
	}
	return ids
}

// homeOf is the .git directory that the worktree of entry belongs to since the one that it is in went away: it has the commits ids,
// the branch when there is one, and no other worktree of that name. Of several it is the one that came last.
func (e *engine) homeOf(entry string, ids []string) (home string) {
	ref, on := strings.CutPrefix(e.headOf(entry), "ref: ")
	for _, g := range e.gitDirs() {
		r := e.recs[g]
		if !r.remote() || isUnder(entry, g) || home != "" && r.Version < e.recs[home].Version || !e.gitHasObjects(g, ids) {
			continue
		}
		branch, err := e.commitOf(g, ref)
		same, err2 := e.lstatPath(joinPath(g, "worktrees/"+baseOf(entry)))
		if err == nil && err2 == nil && same.Kind == kindNone && (!on || branch != "") {
			home = g
		}
	}
	return home
}

// gitDirs are the .git directories on this disk.
func (e *engine) gitDirs() []string {
	if e.trees.repos == nil {
		e.trees.repos = []string{}
		for p, r := range e.recs {
			if baseOf(p) == ".git" && r.Local.Kind == kindDir {
				e.trees.repos = append(e.trees.repos, p)
			}
		}
	}
	return e.trees.repos
}

// wholePath makes the path in the file gitdir of entry an absolute one, so that it still leads there when the entry moves.
func (e *engine) wholePath(entry string) error {
	name := e.localPath(joinPath(entry, "gitdir"))
	data, err := e.fs.readFile(name, maxRuleBytes)
	dir, _, _ := treeFolder(e.fs, e.localPath(entry), data, false, true)
	if err != nil && !isNotExist(err) {
		return err
	} else if len(data) == 0 || dir == "" || filepath.IsAbs(filepath.FromSlash(strings.TrimSpace(string(data)))) {
		return nil
	}
	_, err = e.fs.writeFile(name, false, 0, func(w io.Writer) error {
		_, err := io.WriteString(w, filepath.ToSlash(filepath.Join(dir, ".git"))+"\n")
		return err
	}, nil)
	return err
}

// treeElsewhere reports whether the worktree that the ref of this device for name (treeRefName) stands for in .git directory g is
// in another one here: somebody renames the project, and the entry has not come along yet.
func (e *engine) treeElsewhere(g, name string) bool {
	id, _ := e.commitOf(g, joinPath(treeRefs, e.deviceID()+"/"+name))
	if id == "" {
		return false
	}
	for _, other := range e.gitDirs() {
		for _, n := range e.dirNames(joinPath(other, "worktrees")) {
			if other == g || treeRefName(n) != name {
				continue
			}
			entry := joinPath(other, "worktrees/"+n)
			log, _ := e.fs.readFile(e.localPath(joinPath(entry, "logs/HEAD")), maxRefBytes)
			if e.headOf(entry) == id || bytes.Contains(log, []byte(id)) {
				return true
			}
		}
	}
	return false
}
