package sync

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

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
	// landAt is when they are tried next, after landTries tries since the last one came.
	landAt    time.Time
	landTries int
}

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

// comes reports whether r is a result that this disk has yet to get.
func (r *record) comes() bool {
	return r != nil && r.Result && r.remote() && !r.observed() && r.Kind != contract.EntryDir && (r.Got == nil || r.Got.V != r.Version)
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
	}
	return ""
}

// resultFile is one file or link to send.
type resultFile struct {
	path, name string
	st         localStat
}

// resultLook is a look at the named paths, and what is still to send.
type resultLook struct {
	contract.SentResults
	ended int64
	names []string
	todo  []resultFile
	seen  map[string]bool
}

func (l *resultLook) stays(p string, st localStat, why contract.JobResultWhy) {
	f := contract.JobResultFile{Path: p, Why: why}
	if st.Kind == kindDir {
		f.Path += "/"
	} else if st.Kind == kindFile {
		f.Size = &st.Size
	}
	l.Stays = append(l.Stays, f)
}

// has counts a file that the router has as the version v.
func (l *resultLook) has(st localStat, v int64) {
	l.Files, l.Bytes, l.Seq = l.Files+1, l.Bytes+st.Size, max(l.Seq, v)
}

// moves takes a file that did not stand still: one that something went on writing after the end is not waited for.
func (l *resultLook) moves(f resultFile) {
	if min(f.st.MtimeNs, cmp.Or(f.st.CtimeNs, f.st.MtimeNs))/1e6 <= l.ended {
		l.Waits = true
	} else {
		l.stays(f.path, f.st, contract.JobResultUnreadable)
	}
}

// resultWarn is the beginning of the key of a warning about a result: no valid path, so a look at the file does not end it.
const resultWarn = "\x00result\x00"

// SendResults is contract.SyncerResults. What goes up in the meantime goes between two parts of it.
func (s *Syncer) SendResults(ctx context.Context, ns string, paths []string, ended int64) (contract.SentResults, error) {
	e := s.engine(ns)
	if e == nil {
		return contract.SentResults{}, unknownNamespace(ns)
	}
	l := &resultLook{ended: ended, names: paths, seen: map[string]bool{}}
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

var resultWhyOrder = []contract.JobResultWhy{contract.JobResultNoRoom, contract.JobResultTooLarge, contract.JobResultPrivate, contract.JobResultLink,
	contract.JobResultRepository, contract.JobResultUnreadable, contract.JobResultRule}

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
		st, err := e.fs.lstat(name)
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
		fd, err := e.fs.openDir(parentOf(name), false)
		if err != nil {
			continue
		}
		names, _, err := e.fs.list(fd)
		closeDir(fd)
		if err != nil {
			return err
		}
		for _, n := range names {
			cp := joinPath(parentOf(p), nfc(n))
			if !IsConflictPath(cp, p) || contract.WithoutCopyEnding(cp) != p {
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
	if st.Kind == kindNone || l.seen[p] || strings.HasPrefix(baseOf(p), tmpPrefix) {
		return nil
	}
	l.seen[p] = true
	switch why := e.resultRule(p, st.Kind == kindDir); {
	case why == contract.ResultPrivate:
		l.stays(p, st, contract.JobResultPrivate)
		return nil
	case why == contract.ResultGit:
		return nil // its folder is a repository, or it is the project's
	case why != "":
		l.stays(p, st, contract.JobResultRule)
		return nil
	case pathRule(p) != "" || !st.Kind.syncs():
		l.stays(p, st, contract.JobResultUnreadable)
		return nil
	}
	if st.Kind == kindDir {
		fd, err := e.fs.openDir(name, false)
		if err != nil {
			return l.unread(p, st, err, e)
		}
		names, _, err := e.fs.list(fd)
		closeDir(fd)
		if err != nil {
			return l.unread(p, st, err, e)
		}
		if isRepository(names) {
			l.stays(p, st, contract.JobResultRepository)
			return nil
		}
		slices.Sort(names)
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
		if target, err := e.fs.readlink(name); err != nil || leadsOut(p, target, l.names) {
			l.stays(p, st, contract.JobResultLink) // the link goes, and what it stands for does not
		}
	}
	r := e.recs[p]
	switch {
	case !e.upRules.decide(p, false).excluded: // it goes as ever
		if r.observed() && r.remote() {
			l.has(st, r.Version)
		}
	case st.Size > maxFileBytes:
		l.stays(p, st, contract.JobResultTooLarge)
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

// isRepository reports whether a folder with these names is a git repository: what its own rules keep out would not be asked, and its
// commits do not come along.
func isRepository(names []string) bool {
	return slices.Contains(names, ".git") || slices.Contains(names, "HEAD") && slices.Contains(names, "objects") && slices.Contains(names, "refs")
}

// leadsOut reports whether the link at p stands for something that is not below the named paths.
func leadsOut(p, target string, names []string) bool {
	target = strings.ReplaceAll(target, `\`, "/")
	return strings.HasPrefix(target, "/") || strings.Contains(target, ":") || !underAny(path.Join(parentOf(p), target), names)
}

// sendResults sends files in one commit, and those without room or with a fault one by one.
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
			l.has(c.st, seq)
		}
		for _, c := range batch {
			if !slices.ContainsFunc(rest, func(r change) bool { return r.path == c.path }) {
				l.moves(resultFile{c.path, c.name, c.st})
			}
		}
		return nil
	}
	if ctx.Err() != nil || endsRound(err) {
		return err
	}
	if contract.IsCode(err, contract.CodeConflict) && e.takeCurrent(err) {
		l.Waits = true
		return nil
	}
	if len(files) > 1 {
		for _, f := range files {
			if err := e.sendResults(ctx, l, []resultFile{f}); err != nil {
				return err
			}
		}
		return nil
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
	e.log.Warn("a result cannot go", "path", c.path, "err", err)
	l.stays(c.path, c.st, contract.JobResultUnreadable)
	return nil
}

// resultChange reads f and makes its put; ok is false when nothing of it has to go.
func (e *engine) resultChange(l *resultLook, f resultFile) (c change, ok bool, err error) {
	it := &localItem{path: f.path, name: f.name, st: f.st}
	if f.st.Kind == kindSymlink {
		if it.target, err = e.fs.readlink(f.name); err != nil {
			return c, false, l.unread(f.path, f.st, err, e)
		}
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
	}
	r, base := e.recs[f.path], contract.BaseAbsent()
	if r.remote() {
		if r.Result && sameContent(it, r) && (e.fs.windows || it.st.exec() == r.Exec) {
			n := *r
			n.Got = &gotResult{V: r.Version, St: it.st}
			e.setRec(f.path, &n)
			l.has(it.st, r.Version)
			return c, false, nil
		}
		base = contract.BaseVersion(r.Version)
	}
	if c, ok = e.createChange(it, base); ok {
		c.result, c.override = true, false
		ok = e.secretsOK(c) // an agent's settings
		if !ok {
			l.stays(f.path, f.st, contract.JobResultPrivate)
		}
	}
	return c, ok, nil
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
	res, err := e.commit(ctx, batch, false)
	if err != nil {
		return 0, nil, err
	}
	e.committed(batch, res)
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

// takeCurrent takes in what the router has at the paths of a conflict: that lands here first, beside the file of this device.
func (e *engine) takeCurrent(err error) bool {
	items := conflictItems(err)
	for _, ci := range items {
		if ci.Current == nil {
			e.delRec(ci.Path)
			continue
		}
		r := &record{}
		r.setRemote(ci.Current)
		e.setRec(ci.Path, r)
	}
	return len(items) > 0
}

// landResults puts the results that came in their places. One that cannot be there now waits, and holds nothing up: neither the
// applied position nor another file.
func (e *engine) landResults(ctx context.Context) error {
	if len(e.toLand) == 0 || e.clock().Now().Before(e.landAt) {
		return nil
	}
	e.resultRules.reset()
	e.downRules.reset()
	set := func(p, rule string) {
		e.recMu.Lock()
		defer e.recMu.Unlock()
		if _, waits := e.toLand[p]; waits {
			e.toLand[p] = rule
		}
	}
	var due []string
	busy := false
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
		case e.s.deps.Runs != nil && e.s.deps.Runs(e.ns, p): // it can write there now, or read what is there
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
		if en == nil || !en.Result || e.stopping() {
			continue // the feed says it
		}
		if en.Version != e.recs[p].Version {
			r := &record{}
			r.setRemote(en)
			e.setRec(p, r)
		}
		rule, err := e.landResult(ctx, p, en)
		if err != nil {
			return err
		}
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

// landResult puts one in its place, or says why it cannot be there now. What else lies there gets the name of a conflict copy, which
// stays on this device, but for the last result that nobody changed since. An error is one of the router, or of a stop.
func (e *engine) landResult(ctx context.Context, p string, en *contract.Entry) (rule string, err error) {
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
		r.Got = &gotResult{V: en.Version, St: st}
		e.setRec(p, &r)
	}
	if free, ferr := diskFree(e.fs); ferr == nil && en.Size > free {
		return "disk_full", nil
	}
	aside := cur.Kind != kindNone && !e.recs[p].Got.is(cur)
	if aside {
		if same, _ := e.localMatches(name, cur, en); same {
			got(cur)
			return "", nil
		}
		if en.DeviceID == e.deviceID() { // this program was killed before it wrote down that it went: what is here is no older
			got(localStat{})
			return "", nil
		}
	}
	job := &dlJob{it: applyItem{path: p, entry: en, stood: cur.Kind != kindNone}, name: name, expect: cur}
	if aside {
		cp := conflictPath(p, e.deviceName(), e.s.id.now(), func(q string) bool {
			st, _ := e.lstatPath(q)
			return e.recs[q] != nil || st.Kind != kindNone
		})
		if !e.downRules.decide(cp, cur.Kind == kindDir).excluded {
			return "kept_local", nil // it would go to every machine under that name
		}
		if err := e.fs.rename(name, joinPath(parentOf(name), baseOf(cp))); err != nil {
			return e.landRule(p, err)
		}
		e.noteAside(p, cp, false)
		job.expect = localStat{}
	}
	st, err := e.download(ctx, job)
	if err != nil {
		return e.landRule(p, err)
	}
	got(st)
	return "", nil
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
	case errors.As(err, &up), errors.As(err, &nd):
		return "name_collision", nil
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

// ResultsIn is contract.SyncerResults. Somebody who asks wants them, so those that wait are tried again now.
func (s *Syncer) ResultsIn(ns string, paths []string) (m contract.MissingResults) {
	e := s.engine(ns)
	if e == nil {
		return m
	}
	e.recMu.RLock()
	for p, r := range e.recs {
		if !r.remote() || r.observed() || r.Kind == contract.EntryDir || r.Got != nil && r.Got.V == r.Version || !underAny(p, paths) {
			continue
		}
		rule := e.toLand[p]
		if !r.Result {
			rule = string(contract.ResultRule) // git ignores it here, and not on the device that sent it
		}
		m.Count++
		m.Size += r.Size
		if m.Path == "" || (rule != "") != (m.Rule != "") && rule != "" || (rule != "") == (m.Rule != "") && p < m.Path {
			m.Path, m.Rule = p, rule
		}
	}
	e.recMu.RUnlock()
	if m.Count > 0 {
		e.post(func(context.Context) { e.landAt = time.Time{} })
	}
	return m
}

// withResults adds the results that landed here to the deletes of a folder that is gone from this disk with them: else the router
// keeps the folder for them, and it comes back.
func (e *engine) withResults(deletes []change) []change {
	gone := map[string]bool{}
	var dirs []string
	for _, c := range deletes {
		if gone[c.path] = true; c.kind == contract.EntryDir {
			dirs = append(dirs, c.path)
		}
	}
	var add, folders []string
	for p, r := range e.recs {
		if gone[p] || r.observed() || !r.remote() || !underAny(p, dirs) {
			continue
		}
		if r.Kind == contract.EntryDir {
			folders = append(folders, p)
		} else if r.Result && r.Got != nil && r.Got.V == r.Version {
			add = append(add, p)
		}
	}
	if len(add) == 0 {
		return deletes
	}
	take := func(p string) {
		if st, err := e.lstatPath(p); err == nil && st.Kind == kindNone {
			gone[p], deletes = true, append(deletes, deleteChange(p, e.recs[p], phaseMain))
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
