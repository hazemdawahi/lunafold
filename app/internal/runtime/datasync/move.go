package datasync

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// move is a transfer that this device gives or takes.
type move struct {
	id    string
	order contract.DataTransferOrder
	set   contract.DataSet
	takes bool // this device is the receiver
	// needed: git is not whole without it (Loop.Needed).
	needed bool

	state contract.DataMoveState
	code  contract.ErrorCode
	// news: the router has to hear the state. words counts its changes, and said is when the router heard of it last.
	news  bool
	words int
	said  time.Time
	// gone: the router ended it.
	gone bool
	// given is when this laptop had given all of it: a little later nobody needs it any more.
	given time.Time

	pieces, bytes, left int64
	heard               int64 // the bytes of the last word that the router got
	// open counts its open sinks and sources, and working their calls that run now. last is when something of it moved, and
	// flowed when a piece did.
	open, working int
	last, flowed  time.Time
	still         int                // Runs that ended because nothing moved
	cancel        context.CancelFunc // ends what carries it, on a laptop
	hangUp        func()             // of a relay: closes its tunnel
}

// over reports a transfer of which nothing more comes.
func (m *move) over() bool {
	return m.gone || m.state == contract.DataPlaced || m.state == contract.DataFailed
}

// final are the refusals after which the same transfer cannot succeed: the router plans another one (data-moves.md §5.4).
var final = []contract.ErrorCode{contract.CodeConflict, contract.CodeForbidden, contract.CodeInsufficientStorage, contract.CodeInvalidPath,
	contract.CodeNeverSyncedPath, contract.CodeProtectedPath, contract.CodeNotFound, contract.CodeNotSupported, contract.CodeUnsupportedVersion,
	contract.CodeCaseConflict, contract.CodeParentNotDir}

// OnTransfer takes a transfer that the router ordered (data-moves.md §3.5). The caller must not hold up the answers of the router
// meanwhile. The order comes twice when its answer was lost.
func (l *Loop) OnTransfer(_ context.Context, o contract.DataTransferOrder) (contract.DataTransferResult, error) {
	t := o.Transfer
	if (t.From == l.o.Self) == (t.To == l.o.Self) || t.Set.DeletedAt != nil {
		return contract.DataTransferResult{}, contract.NewError(contract.CodeInvalidRequest, "this is no transfer of this device")
	}
	other := t.From
	if other == l.o.Self {
		other = t.To
	}
	if !contract.IsDeviceID(other) {
		return contract.DataTransferResult{}, contract.NewError(contract.CodeInvalidRequest, "the other side is no device")
	}
	if o.Relay {
		if l.o.Relay == nil {
			return contract.DataTransferResult{}, contract.NewError(contract.CodeUnavailable, "this device has no way to another computer")
		}
	} else if l.o.Pipe != nil && !slices.ContainsFunc(l.o.Reach(), func(r contract.DataReach) bool { return r.DeviceID == other }) {
		return contract.DataTransferResult{}, contract.NewError(contract.CodeUnavailable, "this laptop has no key for the machine")
	}
	if err := t.Set.Check(); err != nil {
		return contract.DataTransferResult{}, err
	}
	if !slices.Contains(l.o.Spaces(), t.Set.SpaceID) {
		return contract.DataTransferResult{}, contract.NewError(contract.CodeNotFound, "this device does not have the workspace")
	}
	if l.staysOut(t.Set, t.To == l.o.Self) {
		return contract.DataTransferResult{}, contract.NewError(contract.CodeUnavailable, "this folder stays on one computer")
	}
	m := &move{id: t.TransferID, order: o, set: t.Set, takes: t.To == l.o.Self, state: contract.DataMoving, left: t.Set.Size}
	m.needed = m.takes && l.needed(t.Set)

	l.reporting.Lock()
	defer l.reporting.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx == nil {
		return contract.DataTransferResult{}, contract.NewError(contract.CodeUnavailable, "this device does not run")
	}
	if l.paused[m.set.SpaceID] {
		return contract.DataTransferResult{}, contract.NewError(contract.CodeUnavailable, "the workspace is paused on this device")
	}
	if known := l.moves[m.id]; known != nil {
		return contract.DataTransferResult{Whole: known.takes && known.state != contract.DataMoving && known.state != contract.DataFailed}, nil
	}
	m.last = l.o.Clock.Now()
	m.flowed = m.last
	l.moves[m.id] = m
	l.spot(m.set.SpaceID)
	defer l.tell()
	if m.takes {
		for n := range l.needs {
			n.add(m)
		}
		if l.hasWhole(m) {
			return contract.DataTransferResult{Whole: true}, nil
		}
	}
	if carry := l.carry; o.Relay || l.o.Pipe != nil {
		ctx, cancel := context.WithCancel(l.ctx)
		m.cancel = cancel
		if o.Relay {
			carry = l.relay
		}
		l.wg.Go(func() {
			defer cancel()
			carry(ctx, m)
		})
	}
	return contract.DataTransferResult{}, nil
}

// hasWhole takes a version that is whole here for the one of m: it waits for its place, or is in it. l.mu is held.
func (l *Loop) hasWhole(m *move) bool {
	k := key{m.set.SpaceID, m.set.Path}
	if j := l.jobs[todo{k, opPlace}]; j != nil && j.set.DeletedAt == nil && j.set.ManifestID == m.set.ManifestID && j.set.Version <= m.set.Version && !l.putting[k] {
		if j.move != nil && j.move != m {
			delete(l.moves, j.move.id)
		}
		m.left = 0
		*j = job{set: m.set, move: m, again: true}
		l.word(m, contract.DataWhole, "")
		return true
	}
	if h, ok := l.o.Layer.Here(k.spaceID, k.path); ok && h.Version == m.set.Version && h.ManifestID == m.set.ManifestID {
		m.left = 0
		delete(l.torn, k) // no transfer brings what a program changed here, and nobody waits for it
		l.word(m, contract.DataPlaced, "")
		l.holds[k.spaceID] = true
		return true
	}
	return false
}

// word gives a transfer another state, which the router hears next. l.mu is held.
func (l *Loop) word(m *move, state contract.DataMoveState, code contract.ErrorCode) {
	if m.over() || m.state == state && m.code == code {
		return
	}
	m.state, m.code, m.news = state, code, true
	m.words++
	if m.takes && code == contract.CodeInsufficientStorage {
		l.short, l.stale = true, true
	}
	if m.over() && m.cancel != nil {
		m.cancel()
	}
	l.tell()
}

// OnCancel ends a transfer that nobody wants any more. What came stays, and the router hears how much that was.
func (l *Loop) OnCancel(transferID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.moves[transferID]
	if m == nil || m.gone {
		return
	}
	if m.takes && m.bytes > m.heard {
		l.word(m, contract.DataFailed, contract.CodeUnavailable)
	} else {
		delete(l.moves, transferID)
	}
	m.gone = true
	if m.cancel != nil {
		m.cancel()
	}
	k := key{m.set.SpaceID, m.set.Path}
	if j := l.jobs[todo{k, opPlace}]; j != nil && j.move == m && !l.putting[k] {
		j.move, j.idle = nil, true // the router may want it again, such as with another folder
	}
	for n := range l.needs {
		if n.spaceID == k.spaceID && n.want[k.path].ManifestID == m.set.ManifestID {
			delete(n.want, k.path)
		}
	}
	l.tell()
}

// OnChanged follows deletes and moves of other devices (data-moves.md §3.6), and lets go what is an ordinary file by now.
func (l *Loop) OnChanged(c contract.DataChanged) {
	c.Sets = slices.DeleteFunc(slices.Clone(c.Sets), func(n contract.DataNews) bool { return l.leavesOut(n.Set.SpaceID, n.Set.Path, n.From) })
	for _, n := range c.Sets {
		if n.Set.DeletedAt == nil {
			continue
		}
		if n.Set.Entry != nil {
			l.ordinary(n.Set)
		} else if _, ok := l.o.Layer.Here(n.Set.SpaceID, n.Set.Path); !ok {
			l.o.Told(n.Set.SpaceID, []contract.DataSet{n.Set})
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, n := range c.Sets {
		if n.Set.Entry != nil {
			continue
		}
		if n.From != "" && n.Set.DeletedAt == nil {
			l.jobs[todo{key{n.Set.SpaceID, n.Set.Path}, opMove}] = &job{set: n.Set, from: n.From}
		} else if n.Set.DeletedAt != nil {
			l.put(&job{set: n.Set})
		}
	}
	l.tell()
}

// ordinary takes a record that ended since its file is an ordinary one: nothing of it is placed any more, and the file sync hears of
// its entry. The copy here stays until that asks for it (Release).
func (l *Loop) ordinary(set contract.DataSet) {
	l.mu.Lock()
	l.put(&job{set: set})
	l.mu.Unlock()
	l.o.Told(set.SpaceID, []contract.DataSet{set})
}

// Release is SyncData.Release: locked while something of the file goes on here.
func (l *Loop) Release(ctx context.Context, spaceID, path string, ended int64) (contract.DataStat, error) {
	k := key{spaceID, path}
	l.mu.Lock()
	if l.ctx == nil || l.has(k) {
		l.mu.Unlock()
		return contract.DataStat{}, contract.NewError(contract.CodeLocked, "the big file is on its way here, or changes now")
	}
	l.putting[k] = true
	l.mu.Unlock()
	was, err := l.o.Layer.Release(ctx, spaceID, path, ended)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.replaced(k)
	l.putOver()
	if err == nil { // what a look found there before is no change any more
		l.touch(spaceID, path)
		l.pending[spaceID] = slices.DeleteFunc(slices.Clone(l.pending[spaceID]), func(c contract.DataChange) bool { return c.Path == path || c.From == path })
		delete(l.stuck, k)
	}
	l.tell()
	return was, err
}

// has reports whether something of the data set at k is said, placed or taken now, or waits for its place. l.mu is held.
func (l *Loop) has(k key) bool {
	for t, j := range l.jobs {
		if t.spaceID == k.spaceID && (t.path == k.path || j.from == k.path) && !j.idle {
			return true
		}
	}
	for _, m := range l.moves {
		if m.takes && !m.over() && m.set.SpaceID == k.spaceID && m.set.Path == k.path {
			return true
		}
	}
	return l.saying[k] || l.putting[k]
}

// Lookup is what the machine's end of the data pipe asks for a transfer (datapipe.Server.Transfer).
func (l *Loop) Lookup(transferID string) (contract.DataTransfer, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if m := l.moves[transferID]; m != nil && !m.over() && !l.paused[m.set.SpaceID] {
		return m.order.Transfer, true
	}
	return contract.DataTransfer{}, false
}

// ---------------------------------------------------------------------------------------------
// A laptop carries
// ---------------------------------------------------------------------------------------------

type lineOf struct {
	machineID  string
	background bool
}

// line is a laptop's connection to a machine. One transfer at a time has it.
type line struct {
	busy chan struct{}
	pipe Pipe               // nil: not opened yet. Whoever has busy sets it, under Loop.mu
	stop context.CancelFunc // ends the Run on it, nil for none
	l    *Loop
}

func (ln *line) close() {
	ln.l.mu.Lock()
	p := ln.pipe
	ln.l.mu.Unlock()
	if p != nil {
		_ = p.Close()
	}
}

// carry does a transfer until it is over: again after a wait that grows, and at once after a wake or a new connection.
func (l *Loop) carry(ctx context.Context, m *move) {
	at := lineOf{m.order.Transfer.From, m.order.Background}
	if !m.takes {
		at.machineID = m.order.Transfer.To
	}
	l.mu.Lock()
	ln := l.lines[at]
	if ln == nil {
		ln = &line{busy: make(chan struct{}, 1), l: l}
		l.lines[at] = ln
	}
	l.mu.Unlock()
	l.staysAwake(ctx, m)
	var pause time.Duration
	var until time.Time // it does not go on before then, but for a wake or a new connection
	again := -1
	for {
		l.mu.Lock()
		for l.halts(m) || l.again == again && (l.asleep || l.o.Clock.Now().Before(until)) {
			news, due := l.news, until
			if l.halts(m) {
				due = time.Time{} // when the network is another one, or the owner resumes
			}
			l.mu.Unlock()
			if l.wait(ctx, news, due) != nil {
				return
			}
			l.mu.Lock()
		}
		if l.again != again {
			pause = 0
		}
		l.mu.Unlock()
		select {
		case ln.busy <- struct{}{}:
		case <-ctx.Done():
			return
		}
		l.mu.Lock()
		before := m.bytes
		again = l.again
		l.mu.Unlock()
		err := l.ride(ctx, ln, at, m)
		<-ln.busy

		l.mu.Lock()
		now := l.o.Clock.Now()
		if ctx.Err() != nil || m.over() || m.state != contract.DataMoving {
			l.mu.Unlock()
			return
		}
		if err == nil { // the other side has it whole, and says so itself
			m.given = now
			l.mu.Unlock()
			return
		}
		if code := contract.CodeOf(err); slices.Contains(final, code) {
			l.word(m, contract.DataFailed, code)
			l.mu.Unlock()
			return
		}
		if m.bytes > before {
			pause = 0
		}
		pause = longer(pause)
		until = now.Add(pause)
		l.o.Logger.Debug("a transfer of a big file goes on later", "transferId", m.id, "code", contract.CodeOf(err), "wait", pause)
		l.mu.Unlock()
	}
}

// halts reports a transfer that does not go on now: the owner paused the workspace, or this network costs money and nobody asked
// for the file. The laptop sees to that by itself, since the router can be out of reach there (data-moves.md §3.5). l.mu is held.
func (l *Loop) halts(m *move) bool {
	return l.paused[m.set.SpaceID] || l.facts.costly && !m.order.Asked
}

// relay does this side of a transfer between two computers, once: after a cut the router tells a new one, from the last whole
// piece (data-moves.md §5.8). Only the receiver says that it ended, since the router knows from it alone what came.
func (l *Loop) relay(ctx context.Context, m *move) {
	l.staysAwake(ctx, m)
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	limit := contract.DataStandstillMs * time.Millisecond
	if !m.takes {
		limit <<= 10 // the receiver reads its disk; when it is gone, the router ends the transfer
	}
	l.mu.Lock()
	if m.hangUp = func() { stop(nil) }; l.asleep {
		stop(nil)
	}
	l.mu.Unlock()
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		l.watch(ctx, m, limit, stop)
	}()
	err := l.o.Relay(ctx, m.order.Transfer, l.Served())
	stop(nil)
	<-watched
	l.mu.Lock()
	defer l.mu.Unlock()
	if m.hangUp = nil; !m.takes {
		m.given = l.o.Clock.Now()
		return
	}
	if err == nil || m.state != contract.DataMoving {
		return
	}
	code := contract.CodeOf(err)
	if !slices.Contains(final, code) {
		code = contract.CodeUnavailable
	}
	l.o.Logger.Debug("a transfer from another computer ended", "transferId", m.id, "code", contract.CodeOf(err))
	l.word(m, contract.DataFailed, code)
}

// endRelays closes the tunnels to other computers. l.mu is held.
func (l *Loop) endRelays() {
	for _, m := range l.moves {
		if m.hangUp != nil {
			m.hangUp()
		}
	}
}

// staysAwake holds this computer awake while it gives what a session or a start waits for.
func (l *Loop) staysAwake(ctx context.Context, m *move) {
	if !m.takes && !m.order.Background && l.o.Awake != nil { // only this laptop has it
		release := l.o.Awake()
		l.wg.Go(func() { l.keepAwake(ctx, m, release) })
	}
}

// keepAwake keeps this laptop, which is held awake until release, from going to sleep by itself while pieces of m move
// (data-moves.md §9).
func (l *Loop) keepAwake(ctx context.Context, m *move, release func()) {
	defer func() { release() }()
	for awake := true; ; {
		l.mu.Lock()
		news, until := l.news, m.flowed.Add(contract.DataStandstillMs*time.Millisecond)
		l.mu.Unlock()
		if moves := l.o.Clock.Now().Before(until); !moves {
			until = time.Time{} // flows says when one moves again
			release()
			release, awake = func() {}, false
		} else if !awake {
			release, awake = l.o.Awake(), true
		}
		if l.wait(ctx, news, until) != nil {
			return
		}
	}
}

// flows notes a piece of m that moved. l.mu is held.
func (l *Loop) flows(m *move) {
	now := l.o.Clock.Now()
	if now.Sub(m.flowed) >= contract.DataStandstillMs*time.Millisecond {
		l.tell()
	}
	m.flowed = now
}

// What ends a Run: nothing moves, or it may not go on (halts).
var errStill, errHalts = errors.New("nothing moved"), errors.New("paused, or the network costs money")

// ride is one Run on a line.
func (l *Loop) ride(ctx context.Context, ln *line, at lineOf, m *move) error {
	if ln.pipe == nil {
		p, err := l.o.Pipe(at.machineID, at.background, l.Served())
		if err != nil {
			return contract.NewError(contract.CodeUnavailable, "no line to the machine: "+err.Error())
		}
		l.mu.Lock()
		ln.pipe = p
		l.mu.Unlock()
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	l.mu.Lock()
	m.last = l.o.Clock.Now()
	limit := contract.DataStandstillMs * time.Millisecond << min(m.still, 10)
	ln.stop = func() { stop(nil) }
	l.mu.Unlock()
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		l.watch(ctx, m, limit, stop)
	}()
	err := ln.pipe.Run(ctx, m.order.Transfer)
	l.mu.Lock()
	ln.stop = nil
	if context.Cause(ctx) == errStill {
		m.still++
	}
	l.mu.Unlock()
	stop(nil)
	<-watched
	return err
}

// watch ends a Run that may not go on (halts), and one in which nothing moves for limit, while
// this device's own disk is not at work. What came stays, so nothing is lost by it, and the next limit is twice as long: the other
// side can be reading its disk for hours before it asks for a piece.
func (l *Loop) watch(ctx context.Context, m *move, limit time.Duration, stop context.CancelCauseFunc) {
	for {
		l.mu.Lock()
		news, until := l.news, m.last.Add(limit)
		now := l.o.Clock.Now()
		if m.working > 0 {
			until = now.Add(limit)
		}
		halts := l.halts(m)
		l.mu.Unlock()
		if halts {
			stop(errHalts)
			return
		}
		if !now.Before(until) {
			stop(errStill)
			return
		}
		if l.wait(ctx, news, until) != nil {
			return
		}
	}
}
