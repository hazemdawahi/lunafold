package starts

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const keepFor = contract.JobKeepDays * 24 * time.Hour

// look asks for a look at the jobs now.
func (s *Starts) look() {
	select {
	case s.woken <- struct{}{}:
	default:
	}
}

// missed says at how many looks, lookEvery apart, the store did not have a job, or had it as lost, and when the last of them was.
type missed struct {
	looks int
	at    time.Time
}

// follow looks after the jobs that the starts made, until ctx ends: how each ended, and whether its results left this device.
func (s *Starts) follow(ctx context.Context) {
	var watch context.CancelFunc
	broken := make(chan struct{}, 1)
	missing := map[string]missed{}
	for {
		run, late := s.pass(ctx, missing)
		switch {
		case run && watch == nil:
			var w context.Context
			w, watch = context.WithCancel(ctx)
			s.work.Go(func() {
				_ = s.o.Store.Watch(w, s.look)
				broken <- struct{}{}
			})
		case !run && watch != nil:
			watch()
		}
		every := contract.RunFollowMs * time.Millisecond // without a word of the store: a job can go before its first look
		if len(missing) > 0 {
			every = lookEvery
		} else if !run && !late {
			every = time.Hour // only for the notes that are old
		}
		t := s.o.Clock.NewTimer(every)
		select {
		case <-s.woken:
		case <-t.C():
		case <-broken: // it is begun again at the next look, when a job still runs
			watch()
			watch = nil
			if !s.wait(ctx, lookEvery) {
				t.Stop()
				return
			}
		case <-ctx.Done():
			t.Stop()
			if watch != nil {
				watch()
				<-broken
			}
			return
		}
		t.Stop()
	}
}

// pass is one look. It reports whether a job of a start still runs, and whether one that nobody knows of can still begin.
func (s *Starts) pass(ctx context.Context, missing map[string]missed) (run, late bool) {
	spaces := s.o.Spaces()
	here := func(id string) bool { // what a start named in one that is not here any more never goes
		return slices.ContainsFunc(spaces, func(l contract.LocalSpace) bool { return l.SpaceID == id })
	}
	s.mu.Lock()
	var follow []*one
	for _, j := range s.sorted() {
		end := time.UnixMilli(j.EndedAt)
		// Without its note nothing opens the results of a job on a PC any more. So one that was off all the time gets its try.
		untried := s.o.PC && j.State == started && j.EndSeq == 0 && j.triedAt.Sub(end) <= keepFor
		switch {
		case j.EndedAt != 0 && s.now().Sub(end) > keepFor && !untried && !(j.owes() && here(j.SpaceID)):
			delete(s.all, j.JobID)
			_ = os.Remove(s.path(j.JobID))
		case j.State == started && j.EndedAt == 0:
			follow = append(follow, j)
		case j.State == ended && j.Why == unknown:
			follow = append(follow, j)
			late = late || s.now().Sub(time.UnixMilli(j.EndedAt)) < contract.RunUnknownLookMs*time.Millisecond
		case j.State == started && (j.EndSeq == 0 || j.owes()):
			s.prove(j)
		}
	}
	s.mu.Unlock()
	if len(follow) == 0 {
		clear(missing)
		return false, false
	}
	for _, j := range follow {
		s.setBack(j)
	}
	s.seeChanges()
	list, err := s.o.Store.List(ctx)
	if err != nil {
		return true, late
	}
	jobs := map[string]contract.Job{}
	for _, l := range list {
		jobs[l.JobID] = l
	}
	for _, j := range follow {
		l, there := jobs[j.JobID]
		if j.State == ended { // nobody knew whether it began, and now its folder is there
			if there {
				s.started(j, l.StartedAt)
				run = true
			}
			continue
		}
		if !there || l.State == contract.JobLost {
			// A look that comes at once, since the store or another start woke this one, does not count.
			if m, now := missing[j.JobID], s.now(); now.Sub(m.at).Abs() >= lookEvery {
				missing[j.JobID] = missed{m.looks + 1, now}
			}
			// A folder that is there can be read again in a moment, or something took its record away for good. One that looks lost
			// can be just going, when its command takes it away, or its keeper puts its lock back there (D-1198).
			_, err := os.Lstat(filepath.Join(s.o.Dir, j.JobID))
			if n := missing[j.JobID].looks; n < 2 || n < 10 && !errors.Is(err, fs.ErrNotExist) {
				run = true
				continue
			}
		}
		delete(missing, j.JobID)
		if there && l.State == contract.JobRunning {
			run = true
			continue
		}
		s.mu.Lock()
		j.EndedAt = s.now().UnixMilli()
		if l.End != nil {
			j.EndedAt = l.End.EndedAt
		}
		j.Lost, j.Gone = l.End == nil, !there
		j.Well = l.End != nil && l.End.ExitCode != nil && *l.End.ExitCode == 0
		s.prove(j)
		s.changed()
		s.mu.Unlock()
		s.keep(j)
	}
	return run, late
}

// setBack has a command on a PC begin again when the clock was set back behind its beginning: what it writes from then on would
// be older than the command, and nobody would open it (data.md §5.2). The clock can have been set back since the last look.
func (s *Starts) setBack(j *one) {
	s.mu.Lock()
	now := s.now()
	is := s.o.PC && j.State == started && now.Before(time.UnixMilli(j.StartedAt))
	if is {
		j.StartedAt = now.Add(-2 * contract.RunFollowMs * time.Millisecond).UnixMilli()
	}
	s.mu.Unlock()
	if is {
		s.keep(j)
	}
}

// prove looks after the endSeq of a job that ended (jobs.md §13.9), until it is there or the note goes. The caller holds mu.
// Of a job whose keeper went away the command can still run, so nothing is proved of it before the system started anew. On a PC
// it cannot. What the start named goes in each case, and of such a job again and again, as long as its note is there.
func (s *Starts) prove(j *one) {
	proves := s.o.PC || !j.Gone && (!j.Lost || j.BootID != s.o.BootID)
	if j.proving || s.run == nil || !proves && len(j.Results) == 0 {
		return
	}
	j.proving = true
	ctx := s.run
	s.work.Go(func() {
		defer func() {
			s.mu.Lock()
			j.proving = false
			s.mu.Unlock()
		}()
		away := contract.RunFollowMs * time.Millisecond
		for {
			var seq int64
			var stay stays
			var err error
			if proves && s.waits(j) {
				err = errBehind
			} else if proves {
				if seq, stay, err = s.sent(ctx, j); err == nil || errors.Is(err, errBehind) {
					s.leaves(j, stay.list())
				}
			}
			last, waits := s.results(ctx, j, !proves) // behind the others, since it counts those that git does not ignore too
			if err = errors.Join(err, waits); err == nil && !proves {
				err = errGoesOn
			}
			if err == nil {
				s.mu.Lock()
				j.EndSeq = max(seq, last, 1)
				var notes []string
				if len(stay.behind) > 0 || len(stay.dbs) > 0 {
					notes = append(notes, "left")
				}
				if stay.gone {
					notes = append(notes, "deletes")
				}
				if len(notes) > 0 {
					j.setNotes("end", notes)
				}
				if n := len(stay.dbs); n > 0 {
					files := stay.dbs[:min(n, contract.FlushPendingMax)]
					j.Databases = &contract.JobDatabases{Count: int64(n), Files: files, Others: len(stay.behind) > 0,
						Unfinished: slices.DeleteFunc(slices.Clone(files), func(p string) bool { return !stay.killed[p] })}
				}
				s.changed()
				s.mu.Unlock()
				s.keep(j)
				return
			}
			s.o.Logger.Debug("the results of a job are not all sent", "job", j.JobID, "err", err)
			pause := settle()
			if errors.Is(err, errAway) { // mostly the line is back soon, and each try looks at the whole folder
				pause, away = min(pause, away), min(pause, 2*away)
			} else if errors.Is(err, errOpen) || errors.Is(err, errSoon) {
				pause = min(pause, contract.RunFollowMs*time.Millisecond)
			}
			if !s.wait(ctx, pause) || !s.has(j) {
				return
			}
		}
	})
}

// leaves notes what a job wrote and the router does not have (JobRef.Behind).
func (s *Starts) leaves(j *one, behind *contract.JobResultStays) {
	s.mu.Lock()
	other := !reflect.DeepEqual(j.Behind, behind)
	if other {
		j.Behind = behind
		s.changed()
	}
	s.mu.Unlock()
	if other {
		s.keep(j)
	}
}

// owes reports whether results that the start of a job named are still to go.
func (n *note) owes() bool { return n.State == started && len(n.Results) > 0 && !n.Went }

// results sends what the start of a job named (jobs.md §13.12), and writes down what became of it. Without an error nothing of that
// waits, and the router knows it up to the commit seq. goesOn: its command can still run.
func (s *Starts) results(ctx context.Context, j *one, goesOn bool) (seq int64, err error) {
	files, ok := s.o.Sync.(contract.SyncerResults)
	if len(j.Results) == 0 || !ok {
		return 0, nil
	}
	on := s.RunsIn(j.SpaceID, s.project(j.SpaceID, j.Cwd))
	if s.o.PC && on { // nothing is opened there now
		return 0, errors.New("another command runs in the project")
	}
	s.at(j.JobID, results)
	sent, err := files.SendResults(ctx, j.SpaceID, j.Results, contract.ResultsEnd{At: j.EndedAt, Bad: !j.Well, On: on || goesOn})
	if err != nil {
		return 0, err
	}
	s.at(j.JobID, "went")
	is := &contract.JobResults{Named: sent.Named, Files: &sent.Files, Bytes: &sent.Bytes}
	if n := len(sent.Stays); n > 0 {
		is.Stays = &contract.JobResultStays{Count: int64(n), Files: sent.Stays[:min(n, contract.FlushPendingMax)]}
	}
	s.mu.Lock()
	other := j.Went == sent.Waits || !reflect.DeepEqual(j.Sent, is)
	if other {
		j.Sent, j.Went = is, !sent.Waits
		s.changed()
	}
	s.mu.Unlock()
	if other {
		s.keep(j)
	}
	switch {
	case !sent.Waits:
		return sent.Seq, nil
	case slices.ContainsFunc(sent.Stays, func(f contract.JobResultFile) bool { return f.Why.Waits() }):
		return 0, errors.New("the router does not take a result now")
	}
	return 0, errSoon
}

func (s *Starts) has(j *one) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.all[j.JobID] == j
}

var (
	// errAway: the router did not answer, so nobody knows what is missing there.
	errAway = errors.New("the router is not there")
	// errBehind: files are on their way, or wait for the router.
	errBehind = errors.New("a file was not sent yet")
	// errOpen: nothing is missing there but a database that a program here has open.
	errOpen = errors.New("a program has a database open")
	// errSoon: a result is held by a program, or another machine's version of it comes here first.
	errSoon = errors.New("a result was not sent yet")
	// errGoesOn: nobody saw the command end, so it can still write results.
	errGoesOn = errors.New("the command can still run")
)

// stays is what changed since a job began and does not go with its results.
type stays struct {
	behind []contract.JobResultFile
	gone   bool // the deletes of some wait here for the owner's yes, so the others still have them
	// dbs are the databases that a program here has open, then those of killed, then the folders of database servers, which end in "/".
	dbs []string
	// killed are the databases that no program has open, but the command was killed in the middle of a change to them.
	killed map[string]bool
}

// file takes a file that is no database. What is in a .git is named as one, but for a file that is too large.
func (s *stays) file(p string, size int64, why contract.JobResultWhy) {
	f := contract.JobResultFile{Path: lfsync.ShownPath(strings.TrimSuffix(p, "/")), Size: &size, Why: why}
	if strings.HasSuffix(p, "/") {
		f.Path += "/"
	}
	if git := contract.GitFolder(p); git != "" && why != contract.JobResultTooLarge {
		f.Path = git
		if at := slices.IndexFunc(s.behind, func(o contract.JobResultFile) bool { return o.Path == f.Path }); at >= 0 {
			*s.behind[at].Size += size
			return
		}
	}
	s.behind = append(s.behind, f)
}

// waits reports whether one of the files goes by itself later.
func (s *stays) waits() bool {
	return slices.ContainsFunc(s.behind, func(f contract.JobResultFile) bool { return f.Why.Waits() })
}

// list is JobRef.Behind: what waits stands first, then what is too large.
func (s *stays) list() *contract.JobResultStays {
	n := len(s.behind)
	if n == 0 {
		return nil
	}
	for i, f := range s.behind {
		if *f.Size == 0 {
			s.behind[i].Size = nil
		}
		// No branch goes without the objects that it names (state.md §2.5).
		if strings.HasSuffix("/"+f.Path, "/.git/") && slices.ContainsFunc(s.behind, func(o contract.JobResultFile) bool {
			return o.Why == contract.JobResultTooLarge && strings.HasPrefix(o.Path, f.Path)
		}) {
			s.behind[i].Size, s.behind[i].Why = nil, contract.JobResultTooLarge
		}
	}
	slices.SortFunc(s.behind, func(a, b contract.JobResultFile) int {
		order := func(f contract.JobResultFile) int { return slices.Index(contract.JobResultWhys, f.Why) }
		return cmp.Or(cmp.Compare(order(a), order(b)), strings.Compare(a.Path, b.Path))
	})
	return &contract.JobResultStays{Count: int64(n), Files: s.behind[:min(n, contract.FlushPendingMax)]}
}

// add takes a database that changed since the job began.
func (s *stays) add(db string, killed bool) {
	if !slices.Contains(s.dbs, db) {
		s.dbs = append(s.dbs, db)
	}
	if killed {
		if s.killed == nil {
			s.killed = map[string]bool{}
		}
		s.killed[db] = true
	}
}

// sent sends what the project has after the end of a job. Without an error the router knows all of it, up to the commit seq, but
// for what stays. With errBehind stay has the files that wait for the router too.
func (s *Starts) sent(ctx context.Context, j *one) (seq int64, stay stays, err error) {
	root := s.project(j.SpaceID, j.Cwd)
	if s.o.PC && s.RunsIn(j.SpaceID, root) { // nothing is opened there now
		return 0, stays{}, errors.New("another command runs in the project")
	}
	defer func() {
		if err != nil && !errors.Is(err, errAway) && noRoom(err) == "" {
			s.mu.Lock()
			j.triedAt = s.now()
			s.mu.Unlock()
		}
	}()
	seq, behind, stay, err := s.flushed(ctx, j, root)
	if err != nil {
		return 0, stay, err
	}
	ctx, cancel := context.WithTimeout(ctx, contract.RunResultsSendMs*time.Millisecond)
	defer cancel()
	var fresh []contract.FreshFile
	if s.o.Place.Said != nil {
		if fresh, err = s.o.Place.Said(ctx, j.SpaceID, root); err != nil {
			return 0, stays{}, err
		}
	}
	unsettled := false
	for _, f := range fresh {
		delete(behind, f.Path) // the file sync names a big one too until the router has heard of it
		switch {
		case f.Left && f.Database:
			if db := s.wroteDB(j, f.Path); db != "" {
				stay.add(db, f.Unfinished)
			}
		case f.Left && f.ChangedAt >= j.StartedAt:
			stay.file(f.Path, f.Size, contract.JobResultUnreadable)
		case f.Left:
		case s.fromBefore(j.EndedAt, f.ChangedAt):
			unsettled = true
		}
	}
	var dbs, killed, servers []string
	for _, p := range slices.Sorted(slices.Values(stay.dbs)) {
		switch {
		case strings.HasSuffix(p, "/"):
			servers = append(servers, p)
		case stay.killed[p]:
			killed = append(killed, p)
		default:
			dbs = append(dbs, p)
		}
	}
	stay.dbs = slices.Concat(dbs, killed, servers)
	// A program that the command left behind can be about to end, and then its database goes with the rest. So only the second look
	// that finds one open goes on without it.
	open := len(dbs) > 0
	s.mu.Lock()
	first := open && !j.open
	j.open = j.open || open
	s.mu.Unlock()
	switch {
	case unsettled:
		return 0, stays{}, errors.New("a big file did not settle yet")
	case len(behind) > 0 || stay.waits():
		return 0, stay, errBehind
	case first:
		return 0, stays{}, errOpen
	}
	return seq, stay, nil
}

// wroteDB is the name of a database when it changed since a job began, else "": its -wal or its -journal can be all that did. The
// folder of a database server gets a "/".
func (s *Starts) wroteDB(j *one, db string) string {
	space, here := s.space(j.SpaceID)
	if !here {
		return ""
	}
	db = strings.TrimSuffix(db, "/")
	parts, _ := contract.DatabaseParts(db)
	for _, p := range append(parts, db) {
		at := filepath.Join(space, filepath.FromSlash(p))
		written, changed, err := timesOf(at)
		if err != nil || cmp.Or(changed, written) < j.StartedAt {
			continue
		}
		if st, err := os.Lstat(at); p == db && err == nil && st.IsDir() {
			return db + "/"
		}
		return db
	}
	return ""
}

// fromBefore reports whether a file that changed at a time is one from before the end of a job. A time that is still to come says
// that the clock was set back: nobody knows then.
func (s *Starts) fromBefore(end, at int64) bool { return at <= end || at > s.now().UnixMilli() }

// flushed is the part of sent for ordinary files. behind are those from before the end that are still on their way, such as a large
// one; what waits for the router is in stay. On a PC one can wait for days, since a program has it open: when nothing changed it since the
// command began, it is none of its results.
func (s *Starts) flushed(ctx context.Context, j *one, root string) (seq int64, behind map[string]bool, stay stays, err error) {
	select {
	case s.sending <- struct{}{}: // the next flush begins the list of Unsent anew
		defer func() { <-s.sending }()
	case <-ctx.Done():
		return 0, nil, stay, errors.Join(errAway, ctx.Err())
	}
	ctx, cancel := context.WithTimeout(ctx, contract.RunResultsSendMs*time.Millisecond)
	defer cancel()
	seq, err = s.o.Sync.Flush(contract.WithFlushFolder(ctx, root), j.SpaceID) // no other project holds the end up
	short := noRoom(err)                                                      // nothing of the project goes now, and Unsent has what waits
	if err != nil && short == "" {
		return 0, nil, stay, errors.Join(errAway, err)
	}
	space, here := s.space(j.SpaceID)
	if !here {
		return seq, nil, stay, err
	}
	waiting, dbs, whole := contract.StaysHere(s.o.Sync, j.SpaceID)
	if !whole && short == "" {
		return 0, nil, stay, errors.New("not every file was looked at")
	}
	behind = map[string]bool{}
	for p, f := range dbs {
		if f.Command { // it waits for a command and not for a program, and then goes by itself
			waiting[p] = contract.UnsentFile{Path: p, Command: true}
			delete(dbs, p)
		}
	}
	for p, f := range waiting {
		if f.Database {
			dbs[p] = f // the folder of a server
		}
	}
	for p, f := range dbs {
		if concerns(p, root) {
			if db := s.wroteDB(j, p); db != "" {
				stay.add(db, f.Unfinished)
			}
		}
	}
	for p, f := range waiting {
		if f.Database || !concerns(p, root) {
			continue
		}
		if f.Deleted {
			stay.gone = true
			continue
		}
		written, changed, err := timesOf(filepath.Join(space, filepath.FromSlash(p)))
		known := changed != 0
		changed = cmp.Or(changed, written)
		switch {
		case err != nil: // it is not here any more
		case f.Held && changed < j.StartedAt: // none of its results
		case f.Held:
			why := cmp.Or(f.Why, contract.JobResultUnreadable)
			if f.Secret {
				why = contract.JobResultPrivate
			}
			stay.file(p, f.Bytes, why)
		case cmp.Or(f.Why, short) != "" && changed >= j.StartedAt:
			stay.file(p, f.Bytes, cmp.Or(f.Why, short))
		case s.o.PC && known && max(written, changed) < j.StartedAt:
		case s.fromBefore(j.EndedAt, min(written, changed)):
			behind[p] = true
		}
	}
	if of, ok := s.o.Sync.(contract.SyncerPrivate); ok {
		for _, p := range of.Private(j.SpaceID, root) {
			if written, changed, err := timesOf(filepath.Join(space, filepath.FromSlash(p))); err == nil && cmp.Or(changed, written) >= j.StartedAt {
				stay.file(p, 0, contract.JobResultPrivate)
			}
		}
	}
	if short != "" {
		return 0, nil, stay, errors.Join(errBehind, err)
	}
	return seq, behind, stay, nil
}

// noRoom is why the router refused all that was sent: for its room or its day, "" for any other error. A full disk here is none of these.
func noRoom(err error) contract.JobResultWhy {
	switch {
	case contract.IsRouterFull(err):
		return contract.JobResultNoRoom
	case contract.IsCode(err, contract.CodePlatformQuotaExceeded):
		return contract.JobResultDay
	}
	return ""
}

// waits reports whether a file that the last look named still waits for the router: that not all is there is known without another look at
// the whole folder.
func (s *Starts) waits(j *one) bool {
	s.mu.Lock()
	b := j.Behind
	s.mu.Unlock()
	files, _ := s.o.Sync.Unsent(j.SpaceID)
	return b != nil && slices.ContainsFunc(files, func(f contract.UnsentFile) bool {
		return f.Why.Waits() && slices.ContainsFunc(b.Files, func(o contract.JobResultFile) bool {
			p := lfsync.ShownPath(f.Path)
			return o.Why == f.Why && (o.Path == p || strings.HasSuffix(o.Path, "/") && strings.HasPrefix(p, o.Path)) // a .git is one entry
		})
	})
}

// concerns reports whether a path that was not sent is in the project at root. One that ends in "/" is a whole folder.
func concerns(p, root string) bool {
	return root == "" || p == root || isBelow(p, root) || strings.HasSuffix(p, "/") && isBelow(root+"/", strings.TrimSuffix(p, "/"))
}
