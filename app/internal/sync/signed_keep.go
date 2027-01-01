package sync

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The engine's side of what goes on around signed changes (state.md §18.7 to §18.13): deletes that wait for the person, signing
// again after a machine left, the comparison with another machine, what is kept, and the lines about it. Without a Book none
// of it does anything.

// signedKeeps is what the engine holds for it in memory. All that has to outlive a restart is in the stampBook.
type signedKeeps struct {
	slow *slowWork // the walk that is under way
	at   time.Time // when to look for the next one
	tip  listTip   // the list that followLists saw last
	said map[string]bool
	// told is what noteSigned made its lines of last, and asked says that nobody could be asked yet.
	told  toldSigned
	asked bool
	// unopened are those of opened, by their path here.
	unopened map[string]unopened
	// looked is the last look at kept/files, for countKept. saidLonger: the log says that some of it stays longer.
	looked     time.Time
	saidLonger bool
	// asks: deletes wait for the person. Guarded by engine.mu.
	asks bool
}

// followLists has to run after the lists were asked for and before a change is looked at. dropped: this machine follows other
// lists than before, so it knows no stamp any more. An error: no change may be used now.
func (e *engine) followLists() (dropped bool, err error) {
	if !e.signs() {
		return false, nil
	}
	list := e.book.List()
	if list.N == 0 || list.N == e.keeps.tip.N && len(e.book.Since(e.keeps.tip.N, e.keeps.tip.Hash)) == 1 {
		return false, nil
	}
	before, err := e.stamps.tip()
	if err != nil {
		return false, err
	}
	lists := e.book.Since(before.N, before.Hash)
	chained := before.Hash != "" && len(lists) > 0
	if !chained {
		if lists = e.book.Since(0, ""); len(lists) == 0 {
			return false, errors.New("the lists of machines cannot be read")
		}
	}
	last := lists[len(lists)-1]
	now := listTip{N: last.N, Hash: last.Hash}
	// One that is new here, or met another chain, saw nobody leave. What those wrote and nobody has signed since is kept here first, too, before
	// a file of this computer goes over it (state.md §18.8).
	whoLeft := func() error {
		if !e.laptop() || len(lists) < 2 {
			return nil
		}
		me := e.book.Me()
		for i, l := range lists[1:] {
			if err := e.stamps.machinesLeft(lists[i].MachineList, l.MachineList, me, chained && l.By == me, e.nowMs()); err != nil {
				return err
			}
		}
		return e.saveStamps()
	}
	if err := whoLeft(); err != nil { // before the list counts as seen: else a stop in between forgets who left
		return false, err
	}
	if dropped, err = e.stamps.follow(now, func(listTip) bool { return chained }); err != nil {
		return false, err
	}
	if dropped { // that went with it
		if err := whoLeft(); err != nil {
			e.log.Warn("sync: who left the list of machines could not be written down", "err", err)
		}
	}
	e.keeps.tip, e.keeps.at = now, time.Time{}
	e.signal()
	return dropped, nil
}

func (e *engine) nowMs() int64 { return e.clock().Now().UnixMilli() }

// saveStamps is persist for one who has to know that it went well.
func (e *engine) saveStamps() error {
	if e.persist(); e.stamps.unsaved() {
		return errors.New("the sync database could not be written")
	}
	return nil
}

// slowWork is a walk through the whole index, or a question to another machine. It runs a piece between two rounds, so files go
// on meanwhile, and only ever on the engine's goroutine. What it asks of the hub is asked beside it (besides).
type slowWork struct {
	next  func() (struct{}, bool)
	stop  func()
	yield func(struct{}) bool
	waits bool // for an answer, which wakes the engine
	until time.Time
	err   error
}

var errWorkStopped = errors.New("sync: the engine stops")

func newSlowWork(run func(w *slowWork) error) *slowWork {
	w := &slowWork{}
	w.next, w.stop = iter.Pull(func(yield func(struct{}) bool) {
		w.yield = yield
		w.err = run(w)
	})
	return w
}

// besides runs fn beside the engine and gives its error once it is done.
func (e *engine) besides(w *slowWork, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(e.runCtx, opTimeout)
	defer cancel()
	if w == nil { // the engine waits for it
		return fn(ctx)
	}
	done := make(chan error, 1)
	go func() {
		done <- fn(ctx)
		e.signal()
	}()
	for {
		select {
		case err := <-done:
			return err
		default:
		}
		w.waits = true
		if !w.yield(struct{}{}) {
			cancel()
			<-done
			return errWorkStopped
		}
		w.waits = false
	}
}

// rest lets the engine go on for d.
func (e *engine) rest(w *slowWork, d time.Duration) error {
	for w.until = e.clock().Now().Add(d); e.clock().Now().Before(w.until); {
		if !w.yield(struct{}{}) {
			return errWorkStopped
		}
	}
	w.until = time.Time{}
	return nil
}

// keepSigned does what is due of all that, a piece in each round, after the pull. What fails waits signAgainWaitMs: it stops no
// file.
func (e *engine) keepSigned(context.Context) error {
	if !e.signs() || e.book.Me() == "" || !e.meta.Materialized {
		return nil
	}
	k := &e.keeps
	now := e.clock().Now()
	if k.slow == nil {
		if now.Before(k.at) {
			return nil
		}
		run, err := e.nextWork(now)
		if err != nil || run == nil {
			return err
		}
		k.slow = newSlowWork(run)
	} else if now.Before(k.slow.until) {
		return nil
	}
	if _, more := k.slow.next(); more {
		return nil
	}
	err := k.slow.err
	k.slow, k.at = nil, time.Time{} // what is next
	if err != nil {
		e.log.Info("signed changes: tried again later", "err", err)
		k.at = now.Add(contract.SignAgainWaitMs * time.Millisecond)
	}
	return nil
}

// stopSigned ends the walk at a stop. It begins again with the next start.
func (e *engine) stopSigned() {
	if e.keeps.slow != nil {
		e.keeps.slow.stop()
		e.keeps.slow = nil
	}
}

// signedDue is when keepSigned has something to do.
func (e *engine) signedDue() time.Time {
	if !e.signs() || e.book.Me() == "" || !e.meta.Materialized {
		return time.Time{}
	}
	switch w := e.keeps.slow; {
	case w == nil:
		return orNow(e.keeps.at, e.clock().Now())
	case w.waits:
		return time.Time{}
	default:
		return orNow(w.until, e.clock().Now())
	}
}

func orNow(at, now time.Time) time.Time {
	if at.IsZero() {
		return now
	}
	return at
}

// nextWork is the next walk that is due; without one it says when to look again.
func (e *engine) nextWork(now time.Time) (func(w *slowWork) error, error) {
	next := now.Add(time.Hour)
	if err := e.sweepKept(now); err != nil {
		return nil, err
	}
	e.keeps.told = toldSigned{} // a line can be over by now
	if e.laptop() {
		e.reviewWarning() // after --recover some can wait
		if due, err := e.stamps.recoverDue(); err != nil {
			return nil, err
		} else if due {
			return func(w *slowWork) error {
				err := e.stamps.takeOver(e.runCtx, &signedHub{e: e, w: w}, e.signed)
				e.reviewWarning()
				return errors.Join(err, e.endRecover())
			}, nil
		}
		if from, err := e.stamps.againDue(now.UnixMilli()); err != nil {
			return nil, err
		} else if e.standsFor {
			return func(w *slowWork) error {
				err := e.signLost(e.runCtx, w)
				if !e.standsFor {
					e.lookAnew() // what comes now is signed by this computer
				}
				return err
			}, nil
		} else if len(e.lost) > 0 {
			// What a lost machine wrote comes first: else an older text of this computer went over it. lostIsRead goes on with this.
		} else if at := now.Add(time.UnixMilli(from).Sub(now)); from > 0 && !now.Before(at) { // by now, so that a clock that is set does not move it
			return func(w *slowWork) error {
				if err := e.stamps.signAgain(e.runCtx, &signedHub{e: e, w: w}, e.signed, e.nowMs()); err != nil {
					return err
				}
				paths, err := e.stamps.forgetLeft()
				for _, p := range paths {
					e.askFor(p)
				}
				return err
			}, nil
		} else if from > 0 {
			next = minTime(next, at)
		}
		if due, err := e.stamps.compareDue(); err != nil {
			return nil, err
		} else if due {
			return e.compareNow, nil
		}
	}
	e.keeps.at = next
	return nil, nil
}

func (e *engine) isHere(p string) bool {
	st, err := e.lstatPath(p)
	return err != nil || st.Kind != kindNone
}

// signedHub is what the walks of signed_again.go need, made of the engine.
type signedHub struct {
	e *engine
	w *slowWork
	// times are the folders in kept/files, once somebody asked.
	times []string
}

func (h *signedHub) page(_ context.Context, cursor string) (items []incoming, next string, err error) {
	var page contract.IndexPage
	err = h.e.besides(h.w, func(ctx context.Context) (err error) {
		page, err = h.e.s.deps.Storage.Index(ctx, h.e.ns, contract.IndexOptions{Cursor: cursor, Limit: contract.PageMax, Within: nil})
		return err
	})
	if err != nil {
		return nil, "", err
	}
	there := map[string]bool{}
	for i := range page.Entries {
		en := &page.Entries[i]
		items, there[en.Path] = append(items, incoming{Path: en.Path, Entry: en, Signed: en.Signed}), true
	}
	for i := range page.Gone {
		if g := &page.Gone[i]; !there[g.Path] { // else it lies below that entry (state.md §18.6)
			items = append(items, incoming{Path: g.Path, Signed: &g.Signed})
		}
	}
	if page.NextCursor != nil {
		next = *page.NextCursor
	}
	return items, next, nil
}

// sign takes out what another change took the place of and sends the rest once more, until the hub has it. Of a database and its -wal it takes
// out both.
func (h *signedHub) sign(_ context.Context, changes []incoming) (map[string]bool, error) {
	refused := map[string]bool{}
	other := map[string]string{}
	for i := range changes {
		if i > 0 && changes[i].Path == walOf(changes[i-1].Path) {
			other[changes[i].Path], other[changes[i-1].Path] = changes[i-1].Path, changes[i].Path
		}
	}
	for {
		req := contract.CommitRequest{IdempotencyKey: contract.NewULID(h.e.s.id.now())}
		for _, c := range changes {
			if refused[c.Path] {
				continue
			}
			base := contract.BaseAbsent()
			if c.Entry != nil {
				base = contract.BaseVersion(c.Entry.Version)
			}
			req.Changes = append(req.Changes, contract.SignAgain(c.Path, base, *c.Signed))
		}
		if len(req.Changes) == 0 {
			return refused, nil
		}
		var res contract.CommitResult
		was := h.e.lastNumber()
		err := h.e.besides(h.w, func(ctx context.Context) (err error) {
			res, err = h.e.s.deps.Storage.Commit(ctx, h.e.ns, req)
			for _, c := range req.Changes {
				zz(h.e, c.Path, "WALK COMMIT %v -> v%d %v", c.Op, res.Seq, err)
			}
			return err
		})
		if err == nil {
			h.e.noteOwnRecord(req.Changes, res, was)
		}
		if !contract.IsCode(err, contract.CodeConflict) {
			return refused, err
		}
		before := len(refused)
		for _, c := range conflictItems(err) {
			for p := c.Path; p != "" && !refused[p]; p = other[p] {
				refused[p] = true
				h.e.refetch[p] = h.e.refetch[p] // the engine meets what is there now
			}
		}
		if len(refused) == before {
			return refused, err // it names none: tried again later
		}
	}
}

func (h *signedHub) save() error { return h.e.saveStamps() }

func (h *signedHub) stands(en contract.Entry) (standing, error) {
	k, err := h.e.stamps.at(en.Path)
	if err != nil {
		return standsNone, err
	}
	is, err := h.e.hereAt(en.Path, k)
	if err != nil {
		return standsNone, err
	}
	switch {
	case is.Is == standsNone:
		return standsNone, nil
	case is.same(&en):
		return standsTaken, nil
	}
	return standsOwn, nil
}

func (h *signedHub) waits(p string) bool { return h.e.reviewHeld(p) }

func (h *signedHub) comes(in incoming) bool {
	_, ok := h.e.cameBefore(in)
	return ok && !(namedByContent(in.Path) && h.e.recs[in.Path].remote()) // an object that is here has no K that says so
}

func (h *signedHub) ever(in incoming) bool { return h.e.book.Ever(h.e.ns, in.entry(), *in.Signed) }

func (h *signedHub) hasKept(p string) bool {
	if h.times == nil {
		h.times = h.e.keptFiles.times()
	}
	return slices.ContainsFunc(h.times, func(dir string) bool {
		_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p)))
		return err == nil
	})
}

// keep puts the text of a machine that left into kept/files, beside the engine: it can be large.
func (h *signedHub) keep(_ context.Context, en contract.Entry) error {
	if !wholeEntry(en) {
		return contract.NewError(contract.CodeDigestMismatch, "the version is not what its content id says")
	}
	return h.e.besides(h.w, func(ctx context.Context) error {
		_, err := h.e.keptFiles.add(en.Path+notSigned, false, en.MtimeMs, func(w io.Writer) error {
			if en.Kind == contract.EntrySymlink {
				_, err := io.WriteString(w, en.Target)
				return err
			}
			for _, c := range en.Chunks {
				if err := copyPiece(ctx, h.e.s.deps.Storage, c, w); err != nil {
					return err
				}
			}
			return nil
		})
		return err
	})
}

// copyPiece writes one piece of a version to w and checks that it is the one that the version names.
func copyPiece(ctx context.Context, from contract.Storage, c contract.Chunk, w io.Writer) error {
	rc, err := from.GetBlob(ctx, c.SHA256, nil)
	if err != nil {
		return err
	}
	defer rc.Close()
	sum := sha256.New()
	if n, err := io.Copy(io.MultiWriter(w, sum), io.LimitReader(rc, c.Size+1)); err != nil {
		return err
	} else if n != c.Size || hex.EncodeToString(sum.Sum(nil)) != c.SHA256 {
		return contract.NewError(contract.CodeDigestMismatch, "a piece is not what its name says")
	}
	return nil
}

func (h *signedHub) over(p string) { h.e.sendAgain(p, nil, nil) }

func (h *signedHub) syncs(p string) bool { return pathRule(p) == "" && !h.e.private(p) }

func (h *signedHub) protected(p string) bool { return contract.IsProtectedFold(p, h.e.ruleFold()) }

func (h *signedHub) fits(_ context.Context, db, wal contract.Entry) (fits bool, err error) {
	newer := false
	err = h.e.besides(h.w, func(ctx context.Context) (err error) {
		fits, newer, err = h.e.walFits(ctx, db.Path, db.Version, db.ContentID, wal.Version)
		return err
	})
	if err == nil && newer {
		err = fmt.Errorf("%s waits: it changed at the hub", db.Path)
	}
	return fits, err
}

func (h *signedHub) land(_ context.Context, en contract.Entry, wal ...contract.Entry) error {
	both := append([]contract.Entry{en}, wal...)
	var items []applyItem
	for i := range both {
		items = append(items, applyItem{seq: both[i].Version, path: both[i].Path, op: opOf(both[i]), entry: &both[i], writer: both[i].DeviceID, trusted: true, refetch: true, force: true})
	}
	if err := h.e.applyItems(h.e.runCtx, items); err != nil {
		return err
	}
	for _, one := range both {
		if !h.e.isHere(one.Path) {
			return fmt.Errorf("%s waits: it could not be written yet", one.Path)
		}
	}
	return nil
}

func opOf(en contract.Entry) contract.CommitOp {
	if en.Kind == contract.EntryDir {
		return contract.OpMkdir
	}
	return contract.OpPut
}

// beside writes the hub's version under the name of a conflict copy, as a file of this computer that the next scan sends, and
// sends the file here too. The same version asked again finds its copy there.
func (h *signedHub) beside(ctx context.Context, en contract.Entry, wal ...contract.Entry) error {
	e := h.e
	p := en.Path
	switch {
	case en.Kind == contract.EntryDir || isObject(p):
	case inGit(p): // nothing may lie beside a file of git's
		for _, one := range append([]contract.Entry{en}, wal...) {
			if err := h.besideGit(one); err != nil {
				return err
			}
		}
	default:
		at := func(q string) ([]contract.Entry, standing, error) { // the copy, and what stands there: standsNone when a part is missing
			is, all := append([]contract.Entry{en}, wal...), standsTaken
			for i := range is {
				is[i].Path, is[i].Version = q+strings.TrimPrefix(is[i].Path, p), en.Version // they are one there, whatever they came with
				switch one, err := h.stands(is[i]); {
				case err != nil || one == standsOwn:
					return is, standsOwn, err
				case one == standsNone:
					all = standsNone
				}
			}
			return is, all, nil
		}
		cp := conflictPath(p, en.DeviceName, time.UnixMilli(en.MtimeMs), func(q string) bool {
			_, there, err := at(q)
			return err != nil || there == standsOwn
		})
		is, there, err := at(cp)
		if err != nil {
			return err
		} else if there == standsNone {
			if err := h.land(ctx, is[0], is[1:]...); err != nil {
				return err
			}
			for _, one := range is {
				e.delRec(one.Path)
			}
		}
		e.markDirty(cp)
	}
	for _, one := range append(wal, en) {
		e.delRec(one.Path)
		e.markDirty(one.Path)
	}
	return nil
}

// besideGit gives the commits that the hub's version of a ref or of packed-refs names a ref of their own in this repository, as for a
// change that hid one (state.md §18.5). Their objects came before it: the index has them first. Any other file goes into kept/files.
func (h *signedHub) besideGit(en contract.Entry) error {
	e := h.e
	g, inner := e.repoPath(en.Path)
	if inner != "packed-refs" && !keepsCommit(inner) || en.Kind != contract.EntryFile || en.Size > maxRefBytes || !wholeEntry(en) {
		return h.keep(e.runCtx, en)
	}
	var data bytes.Buffer
	if err := e.besides(h.w, func(ctx context.Context) error {
		data.Reset()
		for _, c := range en.Chunks {
			if err := copyPiece(ctx, e.s.deps.Storage, c, &data); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	refs := map[string]string{inner: strings.TrimSpace(data.String())}
	if inner == "packed-refs" {
		refs = parsePackedRefs(data.Bytes())
	}
	packed, err := e.packedRefs(g)
	if err != nil {
		return err
	}
	k := known{Stamp: en.MtimeMs, By: en.DeviceID}
	if en.Signed != nil {
		k = known{Stamp: en.Signed.Stamp, By: en.Signed.By}
	}
	for _, ref := range slices.Sorted(maps.Keys(refs)) {
		id := refs[ref]
		if !isObjectID(id) || remoteRef(ref) || packed.refs[ref] == id {
			continue
		}
		if err := e.keepUnseen(false, g, ref, id, k); err != nil {
			return err
		}
	}
	return nil
}

// compareSoon notes that another machine has to be asked: after a first copy, and after the feed was too short.
func (e *engine) compareSoon() {
	if !e.signs() || !e.laptop() {
		return
	}
	if _, can := e.s.deps.Storage.(comparer); !can {
		return
	}
	if err := e.stamps.compareNext(); err != nil {
		e.log.Error("the comparison with another machine", "err", err)
	}
	e.keeps.at, e.keeps.asked = time.Time{}, false
}

// comparer is the hub's route for the question to another machine (state.md §18.10).
type comparer interface {
	Compare(ctx context.Context, deviceID string, q contract.CompareRequest) (contract.Signed, error)
}

var errNobodyThere = errors.New("no other machine answered")

// compareNow asks the other machines which stamps they know, and once more when one knows newer ones. The computer that said yes to
// this one comes first, then the other computers until one answers, then the servers that have the files, whose
// answer does not end the wait for a computer. It writes down what the hub did not give to this computer, and changes nothing.
func (e *engine) compareNow(w *slowWork) error {
	hub, _ := e.s.deps.Storage.(comparer)
	me := e.book.Me()
	first, computers := e.saidYes(me), 0
	rank := func(m contract.Machine) int {
		switch {
		case m.ID == first:
			return 0
		case m.Kind == contract.KindComputer:
			return 1
		}
		return 2
	}
	others := slices.DeleteFunc(slices.Clone(e.book.List().Machines), func(m contract.Machine) bool {
		return m.ID == me || m.Kind != contract.KindComputer && m.Files == ""
	})
	slices.SortStableFunc(others, func(a, b contract.Machine) int { return cmp.Compare(rank(a), rank(b)) })
	answered := hub == nil
	for _, m := range others {
		computer := m.Kind == contract.KindComputer
		if computer {
			computers++
		}
		if hub == nil || computer && answered {
			continue
		}
		behind, err := e.compareWith(w, hub, m.ID)
		if errors.Is(err, errWorkStopped) {
			return err
		} else if err != nil {
			e.log.Debug("no comparison", "machine", m.ID, "err", err)
			continue
		}
		answered = answered || computer
		if err := e.stamps.compared(m.Name, computer, behind); err != nil {
			return err
		}
	}
	if computers == 0 { // there is nobody to wait for
		return e.stamps.compared("", true, nil)
	}
	if !answered {
		e.keeps.asked = true
		return errNobodyThere
	}
	return nil
}

// saidYes is the computer that took this one into the list; "" when nobody did or it cannot be read now.
func (e *engine) saidYes(me string) string {
	for _, l := range e.book.Since(0, "") {
		if slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return m.ID == me }) {
			return l.By
		}
	}
	return ""
}

// compareWith asks one machine, and once more a while later: it can be a moment ahead.
func (e *engine) compareWith(w *slowWork, hub comparer, id string) (map[string]int64, error) {
	ask := func() (map[string]int64, error) {
		return e.stamps.compareWith(e.runCtx, e.book, id, e.private, func(_ context.Context, q contract.CompareRequest) (a contract.Signed, err error) {
			err = e.besides(w, func(ctx context.Context) (err error) {
				a, err = hub.Compare(ctx, id, q)
				return err
			})
			return a, err
		})
	}
	behind, err := ask()
	if err != nil || len(behind) == 0 {
		return nil, err
	}
	e.pullForced = true
	if err := e.rest(w, contract.BusyFileSyncMs*time.Millisecond); err != nil {
		return nil, err
	}
	again, err := ask()
	if errors.Is(err, errWorkStopped) {
		return nil, err
	} else if err == nil {
		behind = again
	}
	return behind, e.dropGiven(w, behind)
}

// dropGiven leaves out of behind what the hub does give, and what this computer did not take for a reason of its own: another line
// says that one.
func (e *engine) dropGiven(w *slowWork, behind map[string]int64) error {
	if len(behind) == 0 {
		return nil
	}
	return walk(e.runCtx, &signedHub{e: e, w: w}, func(items []incoming) error {
		for _, it := range items {
			if s, ok := behind[it.Path]; ok && it.Signed != nil && it.Signed.Stamp >= s && e.signed.check(it).Why == "" {
				delete(behind, it.Path)
			}
		}
		return nil
	})
}
