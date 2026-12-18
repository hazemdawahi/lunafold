package sync

import (
	"context"
	"sort"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Review kinds.
const (
	// reviewProtected: a machine's change to a protected path, not materialized (state.md §10.4).
	reviewProtected = "protected"
	// reviewRules: another principal's rule-file change, materialized; uploads keep the laptop's
	// own rules until accepted (state.md §10.1).
	reviewRules = "rules"
)

// ReviewItem is a remote change waiting for `lunafold review` on a laptop.
type ReviewItem struct {
	Namespace string
	Path      string
	Kind      string // "protected" or "rules"
	Writer    string // device id of the writer
	Seq       int64
	// Entry is the remote entry; nil when the change deletes the path.
	Entry *contract.Entry
}

func (e *engine) addReview(it applyItem, kind string) {
	if e.meta.Reviews == nil {
		e.meta.Reviews = map[string]reviewItem{}
	}
	e.meta.Reviews[it.path] = reviewItem{Path: it.path, Kind: kind, Entry: it.entry, Writer: it.writer, Seq: it.seq}
	e.metaDirty = true
	e.reviewWarning()
}

func (e *engine) dropReview(p string) {
	if _, ok := e.meta.Reviews[p]; ok {
		delete(e.meta.Reviews, p)
		e.metaDirty = true
		e.reviewWarning()
	}
}

// reviewHeld reports a protected path whose remote change waits for review: local changes to it
// wait too (a commit would silently overwrite the pending change).
func (e *engine) reviewHeld(p string) bool {
	r, ok := e.meta.Reviews[p]
	return ok && r.Kind == reviewProtected
}

// reviewWarning keeps warning protected_change_pending {paths} in step with the queue.
func (e *engine) reviewWarning() {
	var paths []string
	for p, r := range e.meta.Reviews {
		if r.Kind == reviewProtected {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		e.clearWarn(contract.WarnProtectedChangePending, "")
		return
	}
	sort.Strings(paths)
	e.warn(contract.WarnProtectedChangePending, "", "changes to protected files wait for `lunafold review`",
		map[string]any{"namespace": e.ns, "paths": paths})
}

func (e *engine) reviewList() []ReviewItem {
	out := make([]ReviewItem, 0, len(e.meta.Reviews))
	for _, r := range e.meta.Reviews {
		out = append(out, ReviewItem{Namespace: e.ns, Path: r.Path, Kind: r.Kind, Writer: r.Writer, Seq: r.Seq, Entry: r.Entry})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (e *engine) reviewItem(p string) (reviewItem, error) {
	r, ok := e.meta.Reviews[p]
	if !ok {
		return reviewItem{}, contract.NewError(contract.CodeNotFound, "no review is pending for "+p).WithDetails(map[string]any{"path": p})
	}
	return r, nil
}

// acceptReview applies a held change: a protected path is materialized (or deleted); a rule file's
// change now also governs uploads.
func (e *engine) acceptReview(ctx context.Context, p string) error {
	r, err := e.reviewItem(p)
	if err != nil {
		return err
	}
	if err := e.ensureRoot(); err != nil {
		return err
	}
	if r.Kind == reviewRules {
		delete(e.meta.OwnRules, p)
		e.dropReview(p)
		e.rulesChanged()
		return nil
	}
	it := applyItem{seq: r.Seq, path: p, op: contract.OpDelete, entry: r.Entry, writer: r.Writer, force: true, refetch: true}
	if r.Entry != nil {
		it.op = contract.OpPut
		if r.Entry.Kind == contract.EntryDir {
			it.op = contract.OpMkdir
		}
	}
	if err := e.applyItems(ctx, []applyItem{it}); err != nil {
		return err
	}
	e.dropReview(p)
	return nil
}

// rejectReview keeps the laptop's version: it is committed again with the held version as base
// (state.md §10.4); a rule file gets the laptop's own copy back.
func (e *engine) rejectReview(ctx context.Context, p string) error {
	r, err := e.reviewItem(p)
	if err != nil {
		return err
	}
	if err := e.ensureRoot(); err != nil {
		return err
	}
	if r.Kind == reviewRules {
		if own, ok := e.meta.OwnRules[p]; ok {
			if err := e.restoreOwnRule(p, own); err != nil {
				return err
			}
		}
		delete(e.meta.OwnRules, p)
		e.dropReview(p)
		e.rulesChanged()
		e.markDirty(p)
		return e.scanAndUpload(ctx, false, nil, stepRescan)
	}
	base := contract.BaseAbsent()
	if r.Entry != nil {
		base = contract.BaseVersion(r.Entry.Version)
	}
	st, err := e.lstatPath(p)
	if err != nil {
		return err
	}
	var c change
	switch {
	case st.Kind == kindNone:
		if r.Entry == nil {
			e.dropReview(p)
			return nil
		}
		c = change{path: p, name: e.localPath(p), op: contract.OpDelete, kind: r.Entry.Kind, base: base, phase: phaseMain}
	default:
		it := &localItem{path: p, name: e.localPath(p), st: st}
		switch st.Kind {
		case kindFile:
			d, hst, err := e.hashFile(it.name)
			if err != nil {
				return err
			}
			it.digest, it.st = &d, hst
		case kindSymlink:
			t, err := e.fs.readlink(it.name)
			if err != nil {
				return err
			}
			it.target = t
		}
		var ok bool
		if c, ok = e.createChange(it, base); !ok {
			return contract.NewError(contract.CodeInternal, "sync: cannot read "+p)
		}
	}
	if !e.s.id.known() {
		return errNoWelcome
	}
	e.dropReview(p)
	if err := e.commitBatch(ctx, []change{c}, false, stepRescan); err != nil {
		e.addReview(applyItem{seq: r.Seq, path: p, entry: r.Entry, writer: r.Writer}, reviewProtected)
		return err
	}
	return nil
}

// restoreOwnRule writes the laptop's own rule file content back (or removes the file).
func (e *engine) restoreOwnRule(p string, own ownRule) error {
	name := e.localPath(p)
	if own.Absent {
		return e.fs.remove(name, false)
	}
	_, err := e.fs.writeFile(name, false, 0, func(w ioWriter) error {
		_, err := w.Write([]byte(own.Data))
		return err
	}, nil)
	return err
}

// Reviews lists the remote changes of ns waiting for `lunafold review`.
func (s *Syncer) Reviews(ns string) []ReviewItem {
	if e := s.engine(ns); e != nil {
		return e.report().Reviews
	}
	return nil
}

// AcceptReview applies a held change of ns at path.
func (s *Syncer) AcceptReview(ctx context.Context, ns, path string) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	return e.callFirst(ctx, func(ctx context.Context) error { return e.acceptReview(ctx, path) })
}

// RejectReview keeps this laptop's version of path and commits it over the held change.
func (s *Syncer) RejectReview(ctx context.Context, ns, path string) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	return e.callFirst(ctx, func(ctx context.Context) error { return e.rejectReview(ctx, path) })
}
