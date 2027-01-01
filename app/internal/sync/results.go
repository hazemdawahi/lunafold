package sync

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The results of a command that were asked for by their names come home although git ignores them (state.md §10.5). To the scans, the
// diff and the apply they stay what they are, files that git ignores: a record without a local file. Only what is in here sends one,
// when its command has ended (SendResults), and puts one that came in its place (landResults). So no delete and no edit of one ever
// goes up or comes down as that of another file does.

// results is the engine's part of that. The engine goroutine owns it, but for what recMu guards.
type results struct {
	// resultRules are the rules without git's.
	resultRules *ruleView
	// toLand are the results that came and are not on this disk, with why not. recMu guards it.
	toLand map[string]string
	// sideCopies are the conflict copies on this disk (copies.go); false: one that a result made, which has no record. recMu guards it.
	sideCopies map[string]bool
	// seenNews are the news of this run that the person has seen, with their words (unseen.go).
	seenNews map[string]string
	// landAt is when they are tried next, after landTries tries since the last one came.
	landAt    time.Time
	landTries int
	// unsentResults has the contents of those that were read and did not go, for want of room or of a line, so that none is read at each try.
	unsentResults map[string]localItem
}

// resultSettle is how long a file stands still before it goes while something can still write there, and how long before a bad end a file was
// written that can be half of one (a variable so tests need not wait).
var resultSettle = contract.DataSettleMs * time.Millisecond

// gotResult is what this device last had of a result: the version that landed here or went from here, and the file as it was then. A
// zero St is a version that this device made, of which nobody knows how the file was.
type gotResult struct {
	V  int64     `json:"v"`
	St localStat `json:"l"`
}

// is reports whether cur is still that file.
func (g *gotResult) is(cur localStat) bool {
	return g != nil && cur.Kind != kindNone && unchanged(cur, g.St) && (cur.CtimeNs == 0 || g.St.CtimeNs == cur.CtimeNs)
}

// had reports whether this device had the version of the router: only that one it may replace.
func (r *record) had() bool { return r.Got != nil && r.Got.V == r.Version }

// comes reports whether r is a result that this disk has yet to get.
func (r *record) comes() bool {
	return r != nil && (r.Result || r.Named) && r.remote() && !r.observed() && r.Kind != contract.EntryDir && !r.had()
}

// noteResultAt keeps toLand after a change of the record at p. The caller holds recMu.
func (e *engine) noteResultAt(p string, r *record) {
	if !r.comes() {
		delete(e.toLand, p)
	} else if _, known := e.toLand[p]; !known {
		e.toLand[p], e.landAt, e.landTries = "", time.Time{}, 0
	}
}

// resultAt reports whether p is a result, for those who ask from another goroutine.
func (e *engine) resultAt(p string) bool {
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	r := e.recs[p]
	return r != nil && r.Result && !r.observed()
}

// resultRule is why the rules keep p from being a result, "" when they do not. No permission of a laptop counts, and what a program
// calls its keys (PrivatePatterns) counts too: git's line may be there to keep such a file private.
func (e *engine) resultRule(p string, dir bool) contract.ResultRefusal {
	if private := p + strings.Repeat("/x", min(1, len(p))); e.rules.listed(p) || contract.IsPrivateData(p) || dir && (e.rules.listed(private) || contract.IsPrivateData(private)) {
		return contract.ResultPrivate
	}
	for _, seg := range strings.Split(p, "/") {
		if strings.EqualFold(seg, ".git") {
			return contract.ResultGit
		}
	}
	segs := strings.Split(p, "/")
	for i := range segs {
		d := e.resultRules.decide(strings.Join(segs[:i+1], "/"), i < len(segs)-1 || dir)
		switch {
		case !d.excluded:
		case d.reason == "never_synced":
			return contract.ResultPrivate
		case d.reason == "builtin":
			return contract.ResultBuiltin
		default:
			return contract.ResultRule
		}
	}
	if contract.IsProtectedFold(p, e.ruleFold()) || dir && contract.IsProtectedFold(p+"/x", e.ruleFold()) {
		return contract.ResultProtected
	}
	return ""
}

// CheckResult is contract.SyncerResults.
func (s *Syncer) CheckResult(ctx context.Context, ns, project, path string, dir bool) (contract.ResultRefusal, error) {
	e := s.engine(ns)
	if e == nil {
		return "", unknownNamespace(ns)
	}
	said := make(chan contract.ResultRefusal, 1)
	err := e.callFirst(ctx, func(context.Context) error {
		if e.fs == nil {
			return errRootMissing
		}
		said <- e.checkResult(project, path, dir)
		return nil
	})
	if err != nil {
		return "", err
	}
	return <-said, nil
}

func (e *engine) checkResult(project, p string, dir bool) contract.ResultRefusal {
	if p == project || !isUnder(p, project) || pathRule(p) != "" {
		return contract.ResultOutside
	}
	e.resultRules.reset()
	_, _, kind, collision, err := e.diskName(p)
	if why := e.resultRule(p, dir || err == nil && kind == kindDir); why != "" {
		return why
	}
	var up *unsafePathError
	switch {
	case errors.As(err, &up), err == nil && (kind == kindSymlink || kind == kindReparse):
		return contract.ResultLink
	case err == nil && collision: // such as a short name of Windows, which can open a file that has another name
		return contract.ResultOutside
	case err == nil && kind == kindDir:
		if names, err := e.allNames(e.localPath(p)); err == nil && isRepository(names) {
			return contract.ResultRepo
		}
	}
	return ""
}

// allNames lists a folder. A look can miss a file that a program renames in that moment, so a folder that changed meanwhile is looked at
// again, and each name that one of the looks saw counts.
func (e *engine) allNames(dir string) (names []string, err error) {
	for range contract.BlobSendTries {
		was, err := e.fs.lstat(dir)
		if err != nil {
			return nil, err
		}
		fd, err := e.fs.openDir(dir, false)
		if err != nil {
			return nil, err
		}
		more, _, err := e.fs.list(fd)
		closeDir(fd)
		if err != nil {
			return nil, err
		}
		names = append(names, more...)
		if now, err := e.fs.lstat(dir); err == nil && now.MtimeNs == was.MtimeNs {
			break
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// resultFile is one file or link to send.
type resultFile struct {
	path, name string
	st         localStat
}

// resultLook is a look at the named paths, and what is still to send.
type resultLook struct {
	contract.SentResults
	end   contract.ResultsEnd
	names []string
	todo  []resultFile
	seen  map[string]string // the name on this disk of each path that was looked at
}

func (l *resultLook) stays(p string, st localStat, why contract.JobResultWhy) {
	f := contract.JobResultFile{Path: shownPath(p), Why: why}
	if st.Kind == kindDir {
		f.Path += "/"
	} else if st.Kind == kindFile {
		f.Size = &st.Size
	}
	l.Stays = append(l.Stays, f)
}

// ShownPath is shownPath for the list of what a command left behind (jobs.md §13.9).
func ShownPath(p string) string { return shownPath(p) }

// shownPath is p for a list that the router keeps, which takes no path that it could not store: a letter that no path can have becomes a
// "?", and of one that is too long the folder is named.
func shownPath(p string) string {
	p = nfc(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '\\' || r == utf8.RuneError {
			return '?'
		}
		return r
	}, p))
	for p != "" && pathRule(p) != "" {
		p = parentOf(p)
	}
	return p
}

// has counts a file that the router has as the version v.
func (l *resultLook) has(st localStat, v int64) {
	l.Files, l.Bytes, l.Seq = l.Files+1, l.Bytes+st.Size, max(l.Seq, v)
}

// moves takes a file that did not stand still: one that something went on writing after the end is not waited for.
func (l *resultLook) moves(f resultFile) {
	if min(f.st.MtimeNs, cmp.Or(f.st.CtimeNs, f.st.MtimeNs))/1e6 <= l.end.At {
		l.Waits = true
	} else {
		l.stays(f.path, f.st, contract.JobResultUnreadable)
	}
}

// wroteAt is when something was changed in the file.
func wroteAt(st localStat) time.Time { return time.Unix(0, cmp.Or(st.CtimeNs, st.MtimeNs)) }

// resultWarn is the beginning of the key of a warning about a result: no valid path, so a look at the file does not end it.
const resultWarn = "\x00result\x00"

// SendResults is contract.SyncerResults. What goes up in the meantime goes between two parts of it.
func (s *Syncer) SendResults(ctx context.Context, ns string, paths []string, end contract.ResultsEnd) (contract.SentResults, error) {
	e := s.engine(ns)
	if e == nil {
		return contract.SentResults{}, unknownNamespace(ns)
	}
	l := &resultLook{end: end, names: paths, seen: map[string]string{}}
	step := func(fn func(ctx context.Context) error) error {
		return e.call(ctx, func(ctx context.Context) error {
			if err := e.checkActive(); err != nil {
				return err
			}
			if e.fs == nil || !e.s.id.known() {
				return errNoWelcome
			}
			return fn(ctx)
		})
	}
	err := step(func(ctx context.Context) error {
		e.landAt = time.Time{} // what another device sent of these comes first: then both stay
		if err := e.landResults(ctx); err != nil {
			return err
		}
		return e.lookAtResults(l)
	})
	for err == nil && len(l.todo) > 0 {
		err = step(func(ctx context.Context) error {
			n := l.next()
			part := l.todo[:n]
			l.todo = l.todo[n:]
			return e.sendResults(ctx, l, part)
		})
	}
	if err != nil {
		return contract.SentResults{}, err
	}
	// What is named first is what can change, then what has a size.
	slices.SortStableFunc(l.Stays, func(a, b contract.JobResultFile) int {
		order := func(f contract.JobResultFile) int { return slices.Index(resultWhyOrder, f.Why) }
		return cmp.Or(cmp.Compare(order(a), order(b)), strings.Compare(a.Path, b.Path))
	})
	return l.SentResults, nil
}

var resultWhyOrder = []contract.JobResultWhy{contract.JobResultNoRoom, contract.JobResultDay, contract.JobResultTooLarge, contract.JobResultKey, contract.JobResultPrivate, contract.JobResultLink,
	contract.JobResultRepository, contract.JobResultDatabase, contract.JobResultTaken, contract.JobResultUnreadable, contract.JobResultMissing, contract.JobResultRule}

// next is how many files of todo go together: a large one alone, else as many as one commit and one part of a first copy have.
func (l *resultLook) next() int {
	n, size := 0, int64(0)
	for _, f := range l.todo {
		if n > 0 && (f.st.Size >= aloneBytes || n == contract.CommitMaxChanges || size+f.st.Size > firstPutBytes) {
			break
		}
		n, size = n+1, size+f.st.Size
		if f.st.Size >= aloneBytes {
			break
		}
	}
	return n
}

func (e *engine) lookAtResults(l *resultLook) error {
	e.upRules.reset()
	e.resultRules.reset()
	for _, k := range e.warnedKeys(contract.WarnInvalidName) {
		if p, ok := strings.CutPrefix(k, resultWarn); ok && underAny(p, l.names) {
			e.dropWarn(contract.WarnInvalidName, k)
		}
	}
	names := l.names
	l.names = nil
	for _, p := range names {
		if space, _, kind, _, err := e.diskName(p); err == nil && kind != kindNone {
			p = space
		}
		l.names = append(l.names, p)
	}
	for _, p := range l.names {
		name := e.localPath(p)
		st, err := e.lstatPath(p)
		if err == nil && st.Kind == kindDir {
			l.Named = append(l.Named, p+"/")
		} else {
			l.Named = append(l.Named, p)
		}
		if e.rulesUnread(p) {
			l.Waits = true
			continue
		}
		var up *unsafePathError
		switch {
		case errors.As(err, &up), st.Kind == kindSymlink, st.Kind == kindReparse:
			l.stays(p, localStat{}, contract.JobResultLink)
			continue
		case st.Kind == kindNone && (err == nil || isNotExist(err)):
			l.stays(p, st, contract.JobResultMissing)
			continue
		case err != nil:
			if err = l.unread(p, st, err, e); err != nil {
				return err
			}
			continue
		}
		if err := e.lookAtResult(l, p, name, st); err != nil {
			return err
		}
		if st.Kind == kindDir {
			continue
		}
		// What lay at the name when the result of another device came is a copy now, and is meant as well.
		names, err := e.allNames(parentOf(name))
		if err != nil {
			l.Waits = true
			continue
		}
		for _, n := range names {
			cp := joinPath(parentOf(p), nfc(n))
			if !copyOfAny(cp, []string{p}) {
				continue
			}
			at := joinPath(parentOf(name), n)
			if st, err := e.fs.lstat(at); err == nil && st.Kind == kindFile {
				if err := e.lookAtResult(l, cp, at, st); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// unread sorts an error of the disk at p: something that a program holds is tried again.
func (l *resultLook) unread(p string, st localStat, err error, e *engine) error {
	switch {
	case isNotExist(err):
	case e.fs.unread(err):
		l.Waits = true
	case errors.Is(err, fs.ErrPermission):
		l.stays(p, st, contract.JobResultUnreadable)
	default:
		return err
	}
	return nil
}

// lookAtResult takes what is at p, and all below it. No link is followed.
func (e *engine) lookAtResult(l *resultLook, p, name string, st localStat) error {
	if st.Kind == kindNone || strings.HasPrefix(baseOf(p), tmpPrefix) {
		return nil
	}
	if at, seen := l.seen[p]; seen {
		if at != name { // two names on this disk are one in the space
			l.stays(p, st, contract.JobResultUnreadable)
		}
		return nil
	}
	l.seen[p] = name
	r := e.recs[p]
	switch why := e.resultRule(p, st.Kind == kindDir); {
	case why == contract.ResultPrivate:
		l.stays(p, st, contract.JobResultPrivate)
		return nil
	case why == contract.ResultGit, why == contract.ResultBuiltin && st.Kind != kindDir:
		return nil // its folder is a repository, or it is the project's; or no result, such as .DS_Store
	case why != "":
		l.stays(p, st, contract.JobResultRule)
		return nil
	case pathRule(p) != "" || !st.Kind.syncs():
		l.stays(p, st, contract.JobResultUnreadable)
		return nil
	case r.remote() && (r.Kind == contract.EntryDir) != (st.Kind == kindDir) && !r.observed():
		l.stays(p, st, contract.JobResultTaken)
		return nil
	}
	if st.Kind == kindDir {
		names, err := e.allNames(name)
		if err != nil {
			return l.unread(p, st, err, e)
		}
		if isRepository(names) {
			l.stays(p, st, contract.JobResultRepository)
			return nil
		}
		for _, n := range names {
			at := joinPath(name, n)
			st, err := e.fs.lstat(at)
			if err != nil {
				if err := l.unread(joinPath(p, nfc(n)), localStat{}, err, e); err != nil {
					return err
				}
				continue
			}
			if err := e.lookAtResult(l, joinPath(p, nfc(n)), at, st); err != nil {
				return err
			}
		}
		return nil
	}
	if st.Kind == kindSymlink {
		if target, err := e.fs.readlink(name); err != nil || notBelow(p, target, l.names) {
			l.stays(p, st, contract.JobResultLink) // the link goes, and what it stands for does not
		}
	}
	db, part := dbOf(p)
	switch {
	case st.Size > maxFileBytes:
		l.stays(p, st, contract.JobResultTooLarge)
	case !e.upRules.decide(p, false).excluded: // it goes as ever
		if r.observed() && r.remote() {
			l.has(st, r.Version)
		}
	case part != dbMain && e.isDB(db): // its database says it
	case part == dbMain && e.notClosed(p):
		l.stays(p, st, contract.JobResultDatabase)
	case r.comes(): // another device's is to come here first
		switch e.toLand[p] {
		case "", contract.ResultBusy, "disk_full", "in_use", "blob_missing":
			l.Waits = true
		default: // it never will by itself, and this one has nowhere to go then
			l.stays(p, st, contract.JobResultRule)
		}
	case r != nil && r.Result && r.remote() && r.Got.is(st):
		l.has(st, r.Version)
	default:
		l.todo = append(l.todo, resultFile{p, name, st})
	}
	return nil
}

// notClosed reports whether the file p is a database that is not whole by itself: rows of it are still in its -wal, or a change was not
// finished. The next program that opens and closes it puts that right.
func (e *engine) notClosed(p string) bool { return e.restBeside(p) && e.isDB(p) }

// restBeside reports whether a filled -wal or an unfinished -journal lies beside p. The database itself can be gone.
func (e *engine) restBeside(p string) bool {
	w, err := e.lstatPath(walOf(p))
	return err == nil && filled(w) || e.dbUnfinished(e.localPath(p))
}

// isRepository reports whether a folder with these names is a git repository: what its own rules keep out would not be asked, and its
// commits do not come along.
func isRepository(names []string) bool {
	return slices.Contains(names, ".git") || slices.Contains(names, "HEAD") && slices.Contains(names, "objects") && slices.Contains(names, "refs")
}

// notBelow reports whether the link at p stands for something that is not below the named paths.
func notBelow(p, target string, names []string) bool {
	target = strings.ReplaceAll(target, `\`, "/")
	return strings.HasPrefix(target, "/") || strings.Contains(target, ":") || !underAny(path.Join(parentOf(p), target), names)
}

// sendResults sends files in one commit, and without those that have no room or a fault.
func (e *engine) sendResults(ctx context.Context, l *resultLook, files []resultFile) error {
	var batch []change
	for _, f := range files {
		c, ok, err := e.resultChange(l, f)
		if err != nil {
			return err
		}
		if ok {
			batch = append(batch, c)
		}
	}
	if len(batch) == 0 {
		return nil
	}
	seq, rest, err := e.commitResults(contract.WithUpload(ctx, false), batch)
	if err == nil {
		for _, c := range rest {
			delete(e.unsentResults, c.path)
			l.has(c.st, seq)
		}
		for _, c := range batch {
			if !slices.ContainsFunc(rest, func(r change) bool { return r.path == c.path }) {
				l.moves(resultFile{c.path, c.name, c.st})
			}
		}
		return nil
	}
	if contract.IsCode(err, contract.CodePlatformQuotaExceeded) { // nothing more goes today
		for _, c := range batch {
			l.todo = append(l.todo, resultFile{c.path, c.name, c.st})
		}
		for _, f := range l.todo {
			l.stays(f.path, f.st, contract.JobResultDay)
		}
		l.todo, l.Waits = nil, true
		return nil
	}
	if ctx.Err() != nil || endsRound(err) {
		return err
	}
	if contract.IsCode(err, contract.CodeConflict) {
		took, terr := e.takeCurrent(ctx, err, batch)
		if terr != nil {
			return terr
		}
		if took {
			l.Waits = true
			var others []resultFile // they do not wait for what the hub shows at the place of one
			for _, c := range batch {
				if !slices.ContainsFunc(conflictItems(err), func(ci conflictItem) bool { return isUnder(c.path, ci.Path) }) {
					others = append(others, resultFile{c.path, c.name, c.st})
				}
			}
			if len(others) == 0 || len(others) == len(batch) {
				return nil
			}
			return e.sendResults(ctx, l, others)
		}
	}
	if len(batch) > 1 { // by halves, so that one with a fault does not make a commit of each
		var left []resultFile
		for _, c := range batch {
			left = append(left, resultFile{c.path, c.name, c.st})
		}
		if err := e.sendResults(ctx, l, left[:len(left)/2]); err != nil {
			return err
		}
		return e.sendResults(ctx, l, left[len(left)/2:])
	}
	c := batch[0]
	switch {
	case contract.IsRouterFull(err):
		l.Waits = true
		l.stays(c.path, c.st, contract.JobResultNoRoom)
		e.warn(contract.WarnInvalidName, resultWarn+c.path, "the router has no room for it", map[string]any{"path": c.path, "rule": ruleNoRoom,
			"bytes": c.st.Size, "files": 1, "limit": e.settings().StorageBudgetBytes})
		return nil
	case e.retryable(err) || ofDisk(err):
		return err
	}
	e.log.Warn("a result did not go", "path", c.path, "err", err)
	switch contract.CodeOf(err) {
	case contract.CodeParentNotDir:
		l.stays(c.path, c.st, contract.JobResultTaken)
	case contract.CodeNeverSyncedPath, contract.CodeInvalidPath, contract.CodeProtectedPath, contract.CodeCaseConflict:
		l.stays(c.path, c.st, contract.JobResultUnreadable)
	default: // such as a lock, or a piece that the cleanup of the router took meanwhile
		l.Waits = true
	}
	return nil
}

// resultChange reads f and makes its put; ok is false when nothing of it has to go now.
func (e *engine) resultChange(l *resultLook, f resultFile) (c change, ok bool, err error) {
	r := e.recs[f.path]
	if now, err := e.fs.lstat(f.name); r.comes() || r != nil && err == nil && r.Got.is(now) && mark(now) != mark(f.st) {
		l.Waits = true // another device's version came since the look, and the file of this one can have the name of a copy
		return c, false, nil
	}
	if l.end.On && e.clock().Now().Sub(wroteAt(f.st)).Abs() < resultSettle {
		l.moves(f)
		return c, false, nil
	}
	it := &localItem{path: f.path, name: f.name, st: f.st}
	if f.st.Kind == kindSymlink {
		if it.target, err = e.fs.readlink(f.name); err != nil {
			return c, false, l.unread(f.path, f.st, err, e)
		}
	} else if read, known := e.unsentResults[f.path]; known && mark(read.st) == mark(f.st) && read.st.CtimeNs == f.st.CtimeNs {
		it.digest = read.digest
	} else {
		var d Digest
		err = errFileChanged
		for i := 0; i < contract.BlobSendTries && errors.Is(err, errFileChanged); i++ {
			d, it.st, err = e.hashFile(f.name)
		}
		if errors.Is(err, errFileChanged) {
			l.moves(f)
			return c, false, nil
		}
		if err != nil {
			return c, false, l.unread(f.path, f.st, err, e)
		}
		it.digest = &d
		e.unsentResults[f.path] = localItem{st: it.st, digest: &d}
	}
	if _, part := dbOf(f.path); part == dbMain && f.st.Kind == kindFile { // a program can have opened it since the look: what was read is whole only when nothing lies beside it now
		if now, err := e.fs.lstat(f.name); err != nil || !now.sameFile(it.st) {
			l.moves(f)
			return c, false, nil
		} else if e.notClosed(f.path) {
			l.stays(f.path, f.st, contract.JobResultDatabase)
			return c, false, nil
		}
	}
	if f.st.Kind == kindFile && !slices.Contains(l.names, f.path) && !copyOfAny(f.path, l.names) { // only the folder around it was named
		key, err := e.looksLikeKey(f.path, f.name)
		if err != nil {
			return c, false, l.unread(f.path, f.st, err, e)
		}
		if now, err := e.fs.lstat(f.name); err != nil || !now.sameFile(it.st) {
			l.moves(f)
			return c, false, nil
		}
		if key {
			l.stays(f.path, f.st, contract.JobResultKey)
			return c, false, nil
		}
	}
	base := contract.BaseAbsent() // of a version that this device never had: it comes here first (409)
	if r.remote() {
		if r.Result && sameContent(it, r) && (e.fs.windows || it.st.exec() == r.Exec) {
			n := *r
			n.Got = &gotResult{V: r.Version, St: it.st}
			e.setRec(f.path, &n)
			delete(e.unsentResults, f.path)
			l.has(it.st, r.Version)
			return c, false, nil
		}
		if r.had() {
			base = contract.BaseVersion(r.Version)
		}
	}
	if there, again := e.onTop[f.path]; again { // what the hub shows there does not count (takeCurrent)
		base = there.base
	}
	if c, ok = e.createChange(it, base); ok {
		c.result, c.override = true, false
		c.cut = l.end.Bad && wroteAt(it.st).After(time.UnixMilli(l.end.At).Add(-resultSettle))
		ok = e.secretsOK(c) // an agent's settings
		if !ok {
			l.stays(f.path, f.st, contract.JobResultPrivate)
		}
	}
	return c, ok, nil
}

// looksLikeKey reports whether the file p, name on this disk, has a key in its beginning.
func (e *engine) looksLikeKey(p, name string) (bool, error) {
	if e.s.deps.HoldsKey == nil {
		return false, nil
	}
	f, _, err := e.fs.openFile(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, contract.RunResultKeyBytes))
	if err != nil {
		return false, err
	}
	if len(data) > 1 && data[0] == 0xff && data[1] == 0xfe { // what > writes in PowerShell
		text := make([]uint16, len(data)/2)
		for i := range text {
			text[i] = binary.LittleEndian.Uint16(data[2*i:])
		}
		data = []byte(string(utf16.Decode(text)))
	}
	return e.s.deps.HoldsKey(p, string(data)), nil
}

// commitResults sends the contents that the router lacks, then the commit. went are those that did not change meanwhile.
func (e *engine) commitResults(ctx context.Context, batch []change) (seq int64, went []change, err error) {
	for {
		checked := e.clock().Now().Round(0)
		list, err := e.askMissing(ctx, hashesOf(batch))
		if err != nil {
			return 0, nil, err
		}
		if len(list) > 0 {
			missing, cost := map[string]bool{}, int64(0)
			for _, h := range list {
				missing[h] = true
			}
			for _, ch := range chunksOf(batch) {
				if missing[ch.SHA256] {
					cost += ch.Size + contract.BlobOverheadBytes
				}
			}
			if free, known := e.room(false); known && cost > free {
				return 0, nil, routerFull()
			}
			before := batch
			batch, err = e.send(withRetryLimit(ctx, opTimeout), batch, missing)
			e.forgetSent(before)
			if err != nil {
				return 0, nil, err
			}
		}
		if len(batch) == 0 {
			return 0, nil, nil
		}
		if e.clock().Now().Round(0).Sub(checked) < contract.BlobRecheckAfterMs*time.Millisecond {
			break // else the router's cleanup may have taken a piece
		}
	}
	all := e.eachPath(batch) // with the folders above them, each with its own signature
	res, err := e.commit(ctx, all, false)
	if err != nil {
		return 0, nil, err
	}
	e.committed(all, res)
	e.forgetSent(batch)
	e.persist()
	return res.Seq, batch, nil
}

// forgetSent takes the notes back that the upload makes for the next scan: no scan looks at a result.
func (e *engine) forgetSent(batch []change) {
	e.paid(slices.Collect(func(yield func(string) bool) {
		for _, c := range batch {
			delete(e.left, c.path)
			delete(e.inUse, c.path)
			delete(e.wentUp, c.path)
			e.sent(c.path)
			if !yield(c.path) {
				return
			}
		}
	})...)
}

// takeCurrent takes in what the router has at the paths of a conflict: that lands here first, beside the file of this device. With a
// Book the door decides about it (useSigned), and the next look sends on top of what does not count.
func (e *engine) takeCurrent(ctx context.Context, err error, batch []change) (bool, error) {
	items := conflictItems(err)
	for _, ci := range items {
		r := e.recs[ci.Path]
		if e.signs() && !(ci.Current != nil && ci.Current.Kind != contract.EntryDir && e.isKnown(ci.Current) && (r == nil || !r.had())) {
			i := slices.IndexFunc(batch, func(c change) bool { return c.path == ci.Path })
			sent := change{path: ci.Path, name: e.localPath(ci.Path), op: contract.OpMkdir, kind: contract.EntryDir} // a folder above them
			if i >= 0 {
				sent = batch[i]
			} else if ci.Current == nil || ci.Current.Kind != contract.EntryDir { // nothing of the hub's word counts before the door saw it
				delete(e.onTop, ci.Path) // the folder that it was for is gone there
				e.askFor(ci.Path)
				continue
			}
			c, do, _, err := e.signedConflict(ctx, sent, &ci)
			if err != nil {
				return false, err
			}
			if do == conflictAgain {
				e.onTop[ci.Path] = shownThere{base: c.base}
			} else {
				e.askFor(ci.Path)
			}
			continue
		}
		if ci.Current == nil {
			e.delRec(ci.Path)
			continue
		}
		n := &record{Named: true}
		n.setRemote(ci.Current)
		if e.signs() { // this device knows of it and never had it: to know is not to have seen, so it lands here first too
			n.Writer, n.OfServer = ci.Current.Signed.By, r != nil && r.OfServer
		}
		e.setRec(ci.Path, n)
	}
	return len(items) > 0, nil
}

// isResult reports whether what this device knows at p is a result (state.md §10.5).
func (e *engine) isResult(p string) bool {
	r := e.recs[p]
	return r != nil && r.Result && !r.observed()
}

// keepsResult does for the file at a result's place what the door said of the new one, which lands later (landResults). What its
// writer did not see gets another name then, as a file that changed. What has to be kept is copied now. false: it waits.
func (e *engine) keepsResult(it applyItem, was, now *record) bool {
	if !e.signs() || was == nil || was.Got == nil {
		return true
	}
	if it.both {
		now.Got = &gotResult{}
	}
	if it.keep {
		if err := e.keepFirst(e.localPath(it.path)); err != nil {
			e.log.Warn("what is here could not be kept, so the new result waits", "path", it.path, "err", err)
			e.deferItem(e.tryLater(it))
			return false
		}
	}
	return true
}

// landResults puts the results that came in their places. One that cannot be there now waits, and holds nothing up: neither the
// applied position nor another file.
func (e *engine) landResults(ctx context.Context) error {
	if len(e.toLand) == 0 || e.clock().Now().Before(e.landAt) {
		return nil
	}
	e.startDBs() // before a result takes the place of a database that a kill left without what lay beside it
	e.resultRules.reset()
	e.downRules.reset()
	// What is missing in a folder that will be kept on this computer still comes (keep-here.md section 4.1).
	e.resultRules.down = true
	defer func() { e.resultRules.down = false; e.resultRules.reset() }()
	set := func(p, rule string) {
		e.recMu.Lock()
		defer e.recMu.Unlock()
		if _, waits := e.toLand[p]; waits {
			e.toLand[p] = rule
		}
	}
	runs := func(p string) bool { return e.s.deps.Runs != nil && e.s.deps.Runs(e.ns, p) } // it can write there now, or read what is there
	var due []string
	busy, folders := false, map[string]bool{}
	for _, p := range slices.Sorted(maps.Keys(e.toLand)) {
		switch r := e.recs[p]; {
		case !r.comes():
			e.recMu.Lock()
			delete(e.toLand, p)
			e.recMu.Unlock()
		case e.resultRule(p, false) != "":
			set(p, string(contract.ResultRule))
		case !e.downRules.decide(p, false).excluded: // git does not ignore it here: it comes as ever (fetchMissing)
			set(p, "")
		case runs(p):
			set(p, contract.ResultBusy)
			busy = true
		default:
			due = append(due, p)
		}
	}
	entries, err := e.entriesOf(ctx, due)
	if err != nil {
		return err
	}
	for _, p := range due {
		en := entries[p]
		if en == nil || !en.Result && !e.recs[p].Named || en.Kind == contract.EntryDir || e.stopping() {
			continue // the feed says it
		}
		if e.signs() {
			if !e.isKnown(en) || !wholeEntry(*en) { // another one by now: the door looks at it first
				e.askFor(p)
				continue
			}
			by := *en
			by.DeviceID = en.Signed.By // whoever signed it wrote it, whatever the hub says
			en = &by
		}
		if en.Version != e.recs[p].Version {
			r := &record{Named: e.recs[p].Named}
			r.setRemote(en)
			e.setRec(p, r)
		}
		if dir := parentOf(p); !folders[dir] {
			folders[dir] = true
			e.tidyResults(dir) // of a try that was killed
		}
		rule, err := e.landResult(ctx, p, en, func() bool { return runs(p) })
		if err != nil {
			return err
		}
		if e.fs.leftAside(e.localPath(p)) {
			e.tidyResults(parentOf(p))
		}
		busy = busy || rule == contract.ResultBusy
		set(p, rule)
		if rule == "" {
			e.clearWarn(contract.WarnUnsafePath, p)
		} else if message := cmp.Or(skipMessages[rule], keepMessages[rule]); message != "" {
			e.warn(contract.WarnUnsafePath, p, message, map[string]any{"path": p, "rule": rule})
		}
	}
	if e.landTries++; busy {
		e.landTries = 1 // nobody says when the command has ended
	}
	e.landAt = e.clock().Now().Add(e.retryWait(e.landTries))
	return nil
}

// tidyResults settles in the folder dir what a landing left there: no scan walks a folder that git ignores.
func (e *engine) tidyResults(dir string) {
	at := e.localPath(dir)
	fd, err := e.fs.openDir(at, false)
	if err != nil {
		return
	}
	defer closeDir(fd)
	names, _, err := e.fs.list(fd)
	if err != nil {
		return
	}
	e.settleAsides(fd, dir, at, names)
	for _, n := range names {
		if IsTemp(n) {
			if st, err := statAt(fd, n); err == nil {
				e.dropStaleTemp(fd, n, joinPath(at, n), st)
			}
		}
	}
}

// landResult puts one in its place, or says why it cannot be there now. What else lies there gets the name of a conflict copy, which
// stays on this device: a file that changed since the last result landed, that one too when the new one can be half of a file, and a
// database with the rows beside it. An error is one of the router, or of a stop.
func (e *engine) landResult(ctx context.Context, p string, en *contract.Entry, runs func() bool) (rule string, err error) {
	if _, rule := e.fs.refuses(p); rule != "" {
		return rule, nil
	}
	_, _, _, collision, err := e.diskName(p)
	if collision {
		return "name_collision", nil
	}
	var cur localStat
	if err == nil {
		cur, err = e.lstatPath(p)
	}
	if err != nil {
		return e.landRule(p, err)
	}
	name := e.localPath(p)
	got := func(st localStat) {
		r := *e.recs[p]
		r.Got, r.Other = &gotResult{V: en.Version, St: st}, false
		e.setRec(p, &r)
	}
	if free, err := diskFree(e.fs); err == nil {
		if total, err := e.fs.totalBytes(); err == nil && en.Size >= aloneBytes {
			free -= contract.DiskReserve(total) // a large one never takes the last room of this disk
		}
		if en.Size > free {
			return "disk_full", nil
		}
	}
	db, part := dbOf(p)
	if part != dbMain && e.isDB(db) {
		return "kept_local", nil // beside the database here it would give wrong rows
	}
	beside := part == dbMain && e.restBeside(p)
	open := func() bool { // a program here has the database open
		if !e.isDB(p) {
			return false
		}
		locked, err := e.dbLocked(name)
		return locked || err != nil || e.dbHeld(ctx, p, gitRetry)
	}
	switch {
	case runs():
		return contract.ResultBusy, nil
	case open():
		return "in_use", nil
	}
	changed := cur.Kind != kindNone && !e.recs[p].Got.is(cur)
	keeps := changed || beside || en.Cut && cur.Kind != kindNone
	if keeps && cur.Kind != kindNone {
		if same, _ := e.localMatches(name, cur, en); same {
			got(cur)
			return "", nil
		}
	}
	signedAgain := e.signs() && e.laptop() && (e.recs[p].OfServer || e.recs[p].Other) // of another machine, and this computer signed it once more (state.md §18.8)
	if changed && en.DeviceID == e.deviceID() && !signedAgain {                       // this program was killed before it wrote down that it went: what is here is no older
		got(localStat{})
		return "", nil
	}
	job := &dlJob{it: applyItem{path: p, entry: en, stood: cur.Kind != kindNone}, name: name, expect: cur, late: func() bool { return runs() || open() }}
	if !keeps {
		st, err := e.download(ctx, job)
		if err != nil {
			return e.landRule(p, err)
		}
		got(st)
		return "", nil
	}
	cp := conflictPath(p, e.deviceName(), e.s.id.now(), func(q string) bool {
		st, _ := e.lstatPath(q)
		return e.recs[q] != nil || st.Kind != kindNone
	})
	if !e.downRules.decide(cp, cur.Kind == kindDir).excluded {
		return "kept_local", nil // it would go to every machine under that name
	}
	// The new one is here before the old one leaves its name.
	job.name, job.expect = joinPath(parentOf(name), tempName()), localStat{}
	st, err := e.download(ctx, job)
	if err != nil {
		return e.landRule(p, err)
	}
	aside := joinPath(parentOf(name), baseOf(cp))
	if beside {
		e.noteRest(p, cp)
	}
	var moved []string
	for _, end := range dbSuffixes {
		if was, lerr := e.fs.lstat(name + end); end != "" && !beside || lerr == nil && was.Kind == kindNone {
			continue
		}
		if err = e.fs.rename(name+end, aside+end); err != nil {
			break
		}
		moved = append(moved, end)
	}
	if err == nil {
		err = e.fs.rename(job.name, name)
	}
	if err != nil {
		_ = e.fs.remove(job.name, false)
		for _, end := range moved { // a database first, and what lies beside it only with it
			if e.fs.rename(aside+end, name+end) != nil {
				return e.landRule(p, err) // stopped now, the next start does the rest
			}
		}
		e.forgetRest(cp)
		return e.landRule(p, err)
	}
	e.forgetRest(cp)
	if now, err := e.fs.lstat(name); err == nil && mark(now) == mark(st) {
		st = now // the new name is a change of it
	}
	got(st)
	if slices.Contains(moved, "") {
		e.noteResultCopy(cp)
	}
	return "", nil
}

// noteRest saves that what lies beside the database p gets the name of its copy cp: killed between the names, the next start does the rest
// (startDBs). forgetRest: it is done.
func (e *engine) noteRest(p, cp string) {
	if e.meta.ConflictOf == nil {
		e.meta.ConflictOf = map[string]contract.ConflictOf{}
	}
	for _, part := range []dbPart{dbWal, dbJournal} {
		e.meta.ConflictOf[cp+dbSuffixes[part]] = contract.ConflictOf{Path: p + dbSuffixes[part]}
	}
	e.metaDirty = true
	e.persist()
}

func (e *engine) forgetRest(cp string) {
	for _, part := range []dbPart{dbWal, dbJournal} {
		if _, noted := e.meta.ConflictOf[cp+dbSuffixes[part]]; noted {
			delete(e.meta.ConflictOf, cp+dbSuffixes[part])
			e.metaDirty = true
		}
	}
}

// landRule is the rule of the warning about a result that could not land. An error is one of the router, or of a stop.
func (e *engine) landRule(p string, err error) (string, error) {
	var up *unsafePathError
	var nd *notDirError
	switch {
	case e.stopping() || endsRound(err) || errors.Is(err, context.Canceled):
		return "", err
	case errors.Is(err, errLocalChanged):
		return contract.ResultBusy, nil
	case noSpace(err):
		return "disk_full", nil
	case errors.As(err, &up):
		return contract.ResultLinkHere, nil
	case errors.As(err, &nd), errors.Is(err, syscall.ENOTDIR):
		return contract.ResultFileHere, nil
	case e.fs.unread(err), errors.Is(err, errInUse):
		return "in_use", nil
	case contract.IsCode(err, contract.CodeNotFound):
		return "blob_missing", nil
	case e.diskRefused(p, err):
		return e.unsafeRule(p), nil
	}
	e.log.Warn("a result was not written", "path", p, "err", err)
	return "write_failed", nil
}

// copyOfAny reports whether p is a conflict copy of one of these files: with a file that was named its copies go too.
func copyOfAny(p string, files []string) bool {
	of := contract.WithoutCopyEnding(p)
	return of != p && slices.Contains(files, of) && IsConflictPath(p, of)
}

// ResultsIn is contract.SyncerResults. Somebody who asks wants them, so those that wait are tried again now.
func (s *Syncer) ResultsIn(ns string, paths []string, again bool) (m contract.MissingResults) {
	e := s.engine(ns)
	if e == nil {
		return m
	}
	rank := func(rule string) int { // what a person can do something about is named first
		if i := slices.Index([]string{"", contract.ResultDeleted, string(contract.ResultRule)}, rule); i >= 0 {
			return i
		}
		return 3
	}
	take := func(p string, size int64, rule string) {
		if m.Count++; rule == "" {
			m.Coming++
		}
		m.Size += size
		if is, was := rank(rule), rank(m.Rule); m.Path == "" || is > was || is == was && p < m.Path {
			m.Path, m.Rule = p, rule
		}
	}
	landed := map[string]string{} // by path, the place on this disk
	sizes := map[string]int64{}
	e.recMu.RLock()
	for p, r := range e.recs {
		switch {
		case !r.remote() && !r.had() || r.Kind == contract.EntryDir || !underAny(p, paths) && !copyOfAny(p, paths):
		case r.observed():
			m.Here++
		case r.had():
			landed[p], sizes[p] = filepath.Join(e.root, filepath.FromSlash(e.localPath(p))), r.Size
		case !r.Result && !r.Named:
			take(p, r.Size, string(contract.ResultRule)) // git ignores it here, and not on the device that sent it
		default:
			take(p, r.Size, e.toLand[p])
		}
	}
	e.recMu.RUnlock()
	var gone []string
	for p, at := range landed {
		if _, err := os.Lstat(at); err == nil {
			m.Here++
			continue
		}
		gone = append(gone, p)
		take(p, sizes[p], contract.ResultDeleted)
	}
	if m.Count > 0 {
		e.post(func(context.Context) {
			e.landAt = time.Time{}
			for _, p := range gone {
				if r := e.recs[p]; again && r.had() {
					n := *r
					n.Got = &gotResult{} // as if it never came
					e.setRec(p, &n)
				}
			}
		})
	}
	return m
}

// withResults adds the results that landed here to the deletes of a project that is gone from this disk with them: else the router keeps
// the project for them, and it comes back. A folder in a project that goes on, such as one that a command empties, takes none along.
func (e *engine) withResults(deletes []change) []change {
	gone := map[string]bool{}
	var dirs []string
	for _, c := range deletes {
		if gone[c.path] = true; c.kind == contract.EntryDir {
			dirs = append(dirs, c.path)
		}
	}
	var add, folders []string
	projects := e.projects()
	for p, r := range e.recs { // also what the hub lost (lostResult): it can have an older text there, or the folder around it
		if gone[p] || r.observed() || !r.remote() && !r.had() && r.Kind != contract.EntryDir || !underAny(p, dirs) {
			continue
		}
		if r.Kind == contract.EntryDir {
			folders = append(folders, p)
		} else if r.Result && r.had() && gone[projects.of(p, false)] {
			add = append(add, p)
		}
	}
	if len(add) == 0 {
		return deletes
	}
	take := func(p string) {
		if st, err := e.lstatPath(p); err == nil && st.Kind == kindNone {
			c := deleteChange(p, e.recs[p], phaseMain)
			c.base = contract.BaseVersion(max(1, e.recs[p].Version)) // of one that the hub lost the 409 says what is there
			gone[p], deletes = true, append(deletes, c)
		}
	}
	for _, p := range add {
		take(p)
	}
	slices.SortFunc(folders, func(a, b string) int { return cmp.Compare(len(b), len(a)) }) // what is in one comes before it
	for _, p := range folders {
		holds, stays := false, false
		for q := range e.recs {
			if q != p && isUnder(q, p) {
				holds, stays = holds || gone[q], stays || !gone[q]
			}
		}
		if holds && !stays {
			take(p)
		}
	}
	return deletes
}
