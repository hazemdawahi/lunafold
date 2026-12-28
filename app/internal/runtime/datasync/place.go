package datasync

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// op is what a job does to this device's copies. The lower one goes first.
type op int

const (
	opMove    op = iota // follow a move
	opPlace             // put a version in place, or follow a delete
	opRestore           // take a version back out of the trash
)

type todo struct {
	key
	op op
}

// job is a change of this device's copies that waits.
type job struct {
	set  contract.DataSet
	from string // of a move
	away bool   // the move leads out of the projects of this server
	move *move  // what brought the version; nil: nothing did
	// again: the router has no transfer of it, so it hears of the version with data.hold.
	again bool

	idle  bool      // whole, and nobody wants it now
	at    time.Time // not before then
	pause time.Duration
	code  contract.ErrorCode // what it waits for
	looks bool               // it waits for a look
	met   bool               // it has waited for one already
}

// together is the folder that a version appears with, nil for none.
func (j *job) together() *contract.DataTogether {
	if j.move == nil {
		return nil
	}
	return j.move.order.Together
}

// put takes a job for the version of its path, unless a newer one has it. l.mu is held.
func (l *Loop) put(j *job) bool {
	t := todo{key{j.set.SpaceID, j.set.Path}, opPlace}
	if old := l.jobs[t]; old != nil {
		if old.set.Version > j.set.Version {
			return false
		}
		if old.move != nil && old.move != j.move {
			l.word(old.move, contract.DataFailed, contract.CodeConflict)
		}
	}
	l.jobs[t] = j
	l.tell()
	return true
}

// arrived says that a version is whole here.
func (l *Loop) arrived(m *move) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if m.over() || m.state != contract.DataMoving {
		return
	}
	m.left = 0
	l.word(m, contract.DataWhole, "")
	if !l.put(&job{set: m.set, move: m}) {
		l.word(m, contract.DataFailed, contract.CodeConflict)
	}
}

// place does the jobs, one after another.
func (l *Loop) place(ctx context.Context) {
	for ctx.Err() == nil { // a job that ctx stopped is still there
		l.mu.Lock()
		what, due := l.ready()
		if len(what) == 0 {
			news := l.news
			l.mu.Unlock()
			if l.wait(ctx, news, due) != nil {
				return
			}
			continue
		}
		var jobs []*job
		var paths []key
		for _, t := range what {
			j := l.jobs[t]
			jobs, paths = append(jobs, j), append(paths, t.key)
			if j.from != "" {
				paths = append(paths, key{t.spaceID, j.from})
				j.away = l.o.Elsewhere(t.spaceID, t.path) // now: a job may have brought the project meanwhile
			}
		}
		for _, k := range paths {
			l.putting[k] = true
		}
		l.mu.Unlock()

		err := l.do(ctx, what[0].op, jobs)

		l.mu.Lock()
		l.replaced(paths...)
		l.putOver()
		if ctx.Err() == nil {
			l.done(what, jobs, err)
		}
		if err == nil { // what a look found at these paths before is of a copy that is gone: the next look says what is new
			for _, k := range paths {
				l.touch(k.spaceID, k.path)
				l.pending[k.spaceID] = slices.DeleteFunc(slices.Clone(l.pending[k.spaceID]), func(c contract.DataChange) bool {
					return c.Path == k.path || c.From == k.path
				})
			}
		}
		l.facts.disks = true
		l.tell()
		l.mu.Unlock()
	}
}

// replaced ends putting. l.mu is held.
func (l *Loop) replaced(paths ...key) {
	for _, k := range paths {
		if delete(l.putting, k); l.asked[k] {
			delete(l.asked, k)
			l.holds[k.spaceID] = true
		}
	}
}

func (l *Loop) do(ctx context.Context, op op, jobs []*job) error {
	set := jobs[0].set
	switch {
	case op == opMove && jobs[0].away: // the copy here goes, as with a delete
		was, here := l.o.Layer.Here(set.SpaceID, jobs[0].from)
		if !here {
			return nil
		}
		was.DeletedAt = &set.ChangedAt
		return l.o.Store.Place(ctx, was)
	case op == opMove:
		return l.o.Store.Move(ctx, set, jobs[0].from)
	case op == opRestore:
		return l.o.Store.Restore(ctx, set)
	case set.DeletedAt != nil:
		if !l.comes(set) { // what came of an older version is of no use any more
			if err := l.o.Store.GiveUp(set.SpaceID, set.Path); err != nil {
				return err
			}
		}
		if set.Entry != nil { // the file here belongs to the file sync
			return nil
		}
		return l.o.Store.Place(ctx, set)
	}
	sets := make([]contract.DataSet, len(jobs))
	for i, j := range jobs {
		sets[i] = j.set
	}
	return l.o.Store.Place(ctx, sets...)
}

// comes reports whether a newer version than set is on its way.
func (l *Loop) comes(set contract.DataSet) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.moves {
		if m.takes && !m.over() && m.set.SpaceID == set.SpaceID && m.set.Path == set.Path && m.set.Version > set.Version {
			return true
		}
	}
	return false
}

// ready is what can be done now: one job, or all of a folder that appears whole. due is when the next one can. l.mu is held.
func (l *Loop) ready() (what []todo, due time.Time) {
	now, folders := l.o.Clock.Now(), map[string][]todo{}
	order := make([]todo, 0, len(l.jobs))
	for t := range l.jobs {
		order = append(order, t)
	}
	slices.SortFunc(order, func(a, b todo) int { return cmp.Or(cmp.Compare(a.op, b.op), cmp.Compare(a.path, b.path)) })
	var after []todo // a move to where a copy still is that moves away as well: it goes last of the moves
	for _, t := range order {
		if t.op != opMove && after != nil {
			break
		}
		j := l.jobs[t]
		if j.idle || j.looks || l.paused[t.spaceID] || l.saying[t.key] || l.saying[key{t.spaceID, j.from}] {
			continue // a look, or an answer, wakes this
		}
		if l.leavesOut(t.spaceID, t.path, j.from) {
			continue // it is there again once the folder syncs again
		}
		if j.at.After(now) {
			due = earlier(due, j.at)
			continue
		}
		if t.op != opMove && j.set.DeletedAt == nil && l.o.Elsewhere(t.spaceID, t.path) {
			due = earlier(due, now.Add(retry)) // its project is not on this server, or not yet
			continue
		}
		f := j.together()
		if t.op == opMove && slices.ContainsFunc(order, func(o todo) bool { return o.op == opMove && o.spaceID == t.spaceID && l.jobs[o].from == t.path }) {
			if after == nil {
				after = []todo{t}
			}
			continue
		}
		if t.op == opPlace && j.set.Kind == contract.DataPack && slices.ContainsFunc(order, func(o todo) bool {
			return o.op == opPlace && o.spaceID == t.spaceID && o.path != t.path && isUnder(o.path, t.path) && l.jobs[o].set.DeletedAt != nil
		}) {
			continue // a file goes from the folder first: the pack can have a new one of that name, and leaves alone what is there
		}
		if f == nil {
			return []todo{t}, time.Time{}
		}
		if folders[f.ID] = append(folders[f.ID], t); int64(len(folders[f.ID])) >= f.Count {
			return folders[f.ID], time.Time{}
		}
	}
	return after, due
}

// done notes how jobs that belong together went. l.mu is held.
func (l *Loop) done(what []todo, jobs []*job, err error) {
	code := contract.CodeOf(err)
	set := jobs[0].set
	switch {
	case err == nil || what[0].op == opRestore && code == contract.CodeNotFound: // of a version without all its bytes the rest came back
		for i, t := range what {
			l.followed(t, jobs[i])
		}
		if set.Entry != nil {
			return // nothing changed on the disk
		}
		if what[0].op == opRestore {
			l.lookNow(set.SpaceID, set.Path)
			return
		}
		// A copy that another version met has another name now, and the change that waited for this one can be said.
		l.lookBy(set.SpaceID, l.o.quiet(contract.DataLookAfterEventMs), set.Path)
		return
	case code == contract.CodeConflict && !jobs[0].met:
		for _, j := range jobs {
			j.looks, j.met = true, true
			l.lookBy(set.SpaceID, 0, j.set.Path)
		}
		return
	case code == contract.CodeInvalidState && what[0].op != opRestore, slices.Contains(final, code) && code != contract.CodeInsufficientStorage,
		code == contract.CodeInvalidRequest:
		// The next transfer brings what is missing, also for a move that this device cannot follow.
		if what[0].op == opMove {
			l.stuck[key{set.SpaceID, jobs[0].from}] = set
			l.holds[set.SpaceID] = true
		}
		for i, t := range what {
			l.refuses(jobs[i].set, err)
			if jobs[i].move != nil {
				l.word(jobs[i].move, contract.DataFailed, code)
			}
			if l.jobs[t] == jobs[i] {
				delete(l.jobs, t)
			}
		}
		return
	}
	if code == contract.CodeUnavailable {
		l.lookBy(set.SpaceID, retry) // the folder may be another one by now
	}
	l.o.Logger.Debug("a big file waits for its place", "path", set.Path, "code", code, "err", err)
	pause := longer(jobs[0].pause)
	for _, j := range jobs {
		j.pause, j.code, j.at = pause, code, l.o.Clock.Now().Add(pause)
		if j.move != nil {
			l.word(j.move, contract.DataLater, code)
		}
	}
}

// followed ends a job that is done, and says so.
func (l *Loop) followed(t todo, j *job) {
	if l.jobs[t] == j {
		delete(l.jobs, t)
	}
	switch {
	case t.op == opRestore:
		return // the next look says it
	case j.set.Entry != nil:
		return // nobody holds it any more, as the router knows
	case j.set.DeletedAt != nil, j.away:
		l.drops = append(l.drops, contract.DataChange{SpaceID: t.spaceID, Path: t.path, Kind: j.set.Kind, Op: contract.DataDrop, Base: j.set.Version})
		return
	}
	l.keeps(t.key)
	if j.move != nil {
		l.word(j.move, contract.DataPlaced, "")
	}
	if j.move == nil || j.again || j.move.gone || len(l.stuck) > 0 {
		l.holds[t.spaceID] = true // not a put: when the data set was deleted meanwhile, that would bring it back for everyone
	}
	for n := range l.needs {
		if n.spaceID == t.spaceID {
			delete(n.want, t.path)
		}
	}
}

// databasesInUse is Device.DatabasesInUse for the project at root. The disk is asked anew, since the last try can be minutes old: what a
// program has closed by now is tried again at once, and counts as something else until it is in place.
func (l *Loop) databasesInUse(ctx context.Context, spaceID, root string) (dbs []contract.UnsentFile, others bool) {
	var locked []string
	l.mu.Lock()
	for t, j := range l.jobs {
		switch {
		case t.spaceID != spaceID || j.idle || !concerns(j.set, root):
		case t.op == opPlace && j.code == contract.CodeLocked && j.together() == nil:
			locked = append(locked, t.path)
		default:
			others = true
		}
	}
	l.mu.Unlock()
	slices.Sort(locked)
	for _, path := range locked {
		f, waits := l.o.Store.OpenDatabase(ctx, spaceID, path)
		if waits {
			dbs = append(dbs, f)
			continue
		}
		if others = true; !f.Database {
			continue
		}
		l.mu.Lock()
		if j := l.jobs[todo{key{spaceID, path}, opPlace}]; j != nil && j.code == contract.CodeLocked {
			j.at = time.Time{}
			l.tell()
		}
		l.mu.Unlock()
	}
	return dbs, others
}

// freed lets what waited for a program try again: some program ended. l.mu is held.
func (l *Loop) freed() {
	for _, j := range l.jobs {
		if j.code == contract.CodeLocked {
			j.at = time.Time{}
		}
	}
	l.tell()
}
