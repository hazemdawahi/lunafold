package fakes

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// SignedHub makes a Storage a hub that has a list of machines (state.md §18.2, router/src/control/files/signed.ts).
type SignedHub struct {
	// List is the newest list; one with N 0: none, and the store is as it was before there were lists.
	List func() contract.MachineList
	// Checks says whether a machine of that list signed what is there. e of a delete has the kind ChangeGone.
	Checks func(ns string, e contract.Entry, s contract.ChangeSigned) bool
	// Server says that a device on no list is a server: it reads nothing then. nil: none is.
	Server func(deviceID string) bool
}

// SetSigned gives the store its lists: from then on it takes signed changes only.
func (s *Storage) SetSigned(h *SignedHub) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.signed = h
}

// Gone is the newest signed delete of a path.
func (s *Storage) Gone(ns, p string) (contract.SignedGone, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.ns(ns).gone[p]
	return g, ok
}

func (s *Storage) machines() (list contract.MachineList, on bool) {
	if h := s.shared.signed; h != nil {
		list = h.List()
	}
	return list, list.N > 0
}

func (s *Storage) machine(list contract.MachineList) *contract.Machine {
	if i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == s.holder.ID }); i >= 0 {
		return &list.Machines[i]
	}
	return nil
}

func hasFiles(m *contract.Machine) bool {
	return m.Kind == contract.KindComputer || m.Files == contract.FilesAll
}

func forbidden(reason string) error {
	return contract.NewError(contract.CodeForbidden, reason).WithDetails(map[string]any{"reason": reason})
}

func invalid(field, reason string) error {
	return contract.NewError(contract.CodeInvalidRequest, field+": "+reason).WithDetails(map[string]any{"field": field, "reason": reason})
}

var (
	sigForm   = regexp.MustCompile(`^[A-Za-z0-9_-]{86}$`)
	chainForm = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// signedForm is parseSigned.
func signedForm(changes []contract.Change) error {
	for i, c := range changes {
		sg, field := c.Signed, fmt.Sprintf("changes[%d].signed", i)
		switch {
		case sg == nil && c.Op == contract.OpSign:
			return invalid(field, "required")
		case sg == nil:
		case sg.Format != contract.SignedFormat || sg.Key != 0:
			return contract.NewError(contract.CodeNotSupported, "the format of the signature").WithDetails(map[string]any{"capability": "signed"})
		case sg.By == "" || sg.List < 0 || !chainForm.MatchString(sg.Chain) || sg.Before < 0 || sg.Stamp < 0 || !sigForm.MatchString(sg.Sig):
			return invalid(field, "shape")
		}
		if c.Result && c.NeverSyncOverride {
			return invalid(fmt.Sprintf("changes[%d].result", i), "only_true")
		}
	}
	return nil
}

// checkSigned is state.md §18.2, steps 1 and 2.
func (s *Storage) checkSigned(changes []contract.Change) error {
	list, on := s.machines()
	if s.shared.unchecked {
		return nil
	}
	is := func(ok func(c contract.Change) bool) bool { return slices.ContainsFunc(changes, ok) }
	if !on {
		if is(func(c contract.Change) bool { return c.Op == contract.OpSign }) {
			return forbidden("rights")
		}
		return nil
	}
	me := s.machine(list)
	if me == nil && !strings.HasPrefix(s.holder.ID, contract.IDPrefixDevice) {
		return forbidden("unsigned")
	}
	if is(func(c contract.Change) bool { return c.Signed != nil && c.Signed.By != s.holder.ID }) {
		return forbidden("writer")
	}
	if me != nil && !hasFiles(me) {
		return forbidden("waits_for_yes") // whole-folder.md §2
	}
	if me == nil {
		return forbidden("rights")
	}
	if me.Kind == contract.KindServer && is(func(c contract.Change) bool { return c.Op == contract.OpSign || c.NeverSyncOverride }) {
		return forbidden("rights")
	}
	if is(func(c contract.Change) bool {
		return c.Signed == nil || c.Op == contract.OpMove || c.Op == contract.OpCopy || c.Recursive != nil && *c.Recursive
	}) {
		return invalid("changes", "unsigned")
	}
	if is(func(c contract.Change) bool {
		return c.Signed.Stamp <= c.Signed.Before || me.Kind == contract.KindServer && c.Signed.Stamp > 2*contract.StampClockMaxMs
	}) {
		return invalid("signed", "stamp")
	}
	return nil
}

// mayRead is checkReads.
func (s *Storage) mayRead() error {
	list, on := s.machines()
	if !on || !strings.HasPrefix(s.holder.ID, contract.IDPrefixDevice) {
		return nil
	}
	me := s.machine(list)
	if me != nil && !hasFiles(me) {
		return forbidden("waits_for_yes")
	}
	if me == nil && s.shared.signed.Server != nil && s.shared.signed.Server(s.holder.ID) {
		return forbidden("rights")
	}
	return nil
}

// unseen says whether the writer of c did not know what is there, and gives the delete that it did not know. What does not
// check out does not count.
func (s *Storage) unseen(n *nsState, ns string, c contract.Change, cur *contract.Entry) (bool, *contract.SignedGone) {
	if c.Signed == nil || s.shared.signed == nil || isGitObject(c.Path) { // an object says itself what it is
		return false, nil
	}
	if cur != nil {
		return cur.Signed != nil && c.Signed.Before < cur.Signed.Stamp && s.shared.signed.Checks(ns, *cur, *cur.Signed), nil
	}
	g, ok := n.gone[c.Path]
	e := contract.Entry{Path: c.Path, Kind: contract.EntryKind(contract.ChangeGone)}
	if !ok || c.Signed.Before >= g.Signed.Stamp || !s.shared.signed.Checks(ns, e, g.Signed) {
		return false, nil
	}
	return true, &g
}

// signAgain puts the signatures of the changes "sign" into work, and gives the items for the feed. No history has them.
func (s *Storage) signAgain(n *nsState, work map[string]contract.Entry, signs []contract.Change) (results []contract.CommitResultItem, items []contract.ChangeItem, err error) {
	for _, c := range signs {
		e, there := work[c.Path]
		if _, gone := n.gone[c.Path]; !there && !gone {
			return nil, nil, contract.NewError(contract.CodeNotFound, c.Path).WithDetails(map[string]any{"path": c.Path})
		}
		res := contract.CommitResultItem{Op: contract.OpSign, Path: c.Path, Affected: 1}
		item := contract.ChangeItem{Path: c.Path, Op: contract.OpDelete, Signed: c.Signed}
		if there {
			was := e
			e.Signed = c.Signed
			work[c.Path] = e
			res.Entry, res.Previous = &e, &was
			item = contract.ChangeItem{Path: c.Path, Op: itemOp(e), Entry: &e}
		}
		results, items = append(results, res), append(items, item)
	}
	return results, items, nil
}

// isGitObject: its name says its content, so the hub keeps no delete of one and looks at no `before` of it. The same rule is in
// router/src/control/files/signed.ts.
func isGitObject(p string) bool {
	return gitObjects.MatchString(p) && !strings.Contains(p, "/pack/multi-pack-index")
}

var gitObjects = regexp.MustCompile(`(^|/)\.git/((worktrees/[^/]+/)?modules/.+/)?objects/([0-9a-f]{2}/([0-9a-f]{38}|[0-9a-f]{62})|pack/\.?[^/.]*-([0-9a-f]{40}|[0-9a-f]{64})\.[^/]+)$`)

// keepGone keeps the signed deletes among the items of a commit.
func (n *nsState) keepGone(items []contract.ChangeItem) {
	for _, it := range items {
		if it.Entry == nil && it.Signed != nil && !isGitObject(it.Path) {
			n.gone[it.Path] = contract.SignedGone{Path: it.Path, Signed: *it.Signed}
		}
	}
}

// indexed are the paths of an index in order: those of the entries, and those of the signed deletes without an entry.
func (n *nsState) indexed() []string {
	paths := slices.Collect(maps.Keys(n.entries))
	for p := range n.gone {
		if _, there := n.entries[p]; !there {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths
}
