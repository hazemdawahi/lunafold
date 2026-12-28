package agentstate

import (
	"context"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What stays on this computer (keep-here.md). SpaceOf, Private and LocalSpace.Outside are the questions; here is who asks
// them for everything that this package sends or writes.

// errPrivate: the session stays on this computer. Whatever sends a file or an event of it ends with this one.
var errPrivate = contract.NewError(contract.CodeInvalidState, "agent state: this session stays on this computer")

// ProfileOf is a profile that knows only the spaces, for LinkedOf, SpaceOf and Private.
func ProfileOf(spaces []contract.LocalSpace) contract.PathProfile {
	p := contract.PathProfile{Spaces: make(map[string]string, len(spaces))}
	for _, sp := range spaces {
		p.Spaces[sp.SpaceID] = sp.Path
		if sp.Kept != nil {
			p.Kept = sp.Kept
		}
	}
	return p
}

// locals is ListLocal, and with worked every session says in which folders it worked.
func locals(ctx context.Context, a contract.AgentAdapter, worked bool) ([]contract.LocalSession, error) {
	if w, ok := a.(WorkLister); ok && worked {
		return w.ListWorked(ctx)
	}
	return a.ListLocal(ctx)
}

// KeepsAny is false on a device of which every folder syncs.
func KeepsAny(p contract.PathProfile) bool {
	list, ok := p.Kept.(interface{ Any(spaceID string) bool })
	if !ok {
		return p.Kept != nil
	}
	for id := range p.Spaces {
		if list.Any(id) {
			return true
		}
	}
	return false
}

// folders is one look at the folders of many sessions: it asks the disk for each of them once.
type folders struct {
	p     contract.PathProfile
	looks map[string]func(rel string, dir bool) contract.KeepState // by space
	at    map[string]folderSeen                                    // by folder, as it was typed
}

type folderSeen struct {
	space, rel string
	linked     bool
	state      contract.KeepState
}

func foldersOf(p contract.PathProfile) *folders {
	return &folders{p: p, looks: map[string]func(string, bool) contract.KeepState{}, at: map[string]folderSeen{}}
}

func (f *folders) of(dir string) folderSeen {
	at, known := f.at[dir]
	if known {
		return at
	}
	if at.space, at.rel, at.linked = LinkedOf(f.p.Spaces, dir); at.linked {
		at.state = f.state(at.space, at.rel)
	}
	f.at[dir] = at
	return at
}

func (f *folders) state(space, rel string) contract.KeepState {
	if f.looks[space] == nil {
		f.looks[space] = contract.LocalSpace{SpaceID: space, Path: f.p.Spaces[space], Kept: f.p.Kept}.Look()
	}
	return f.looks[space](rel, true)
}

// private is the question of Private. lasting: also what comes for the session stays away, which is not so yet while the
// click only stops its folder.
func (f *folders) private(ls contract.LocalSession) (yes, lasting bool) {
	if f.p.Kept == nil {
		return false, false
	}
	stopping, kept := false, false
	see := func(dir string) folderSeen {
		at := f.of(dir)
		stopping, kept = stopping || at.state == contract.KeepStopping, kept || at.state == contract.KeepKept
		return at
	}
	for _, dir := range []string{ls.StartAbs, ls.CwdAbs} {
		yes = see(dir).state != contract.KeepNone || yes
	}
	var worked []contract.KeptWork
	for dir, ms := range ls.WorkedIn {
		if at := see(dir); at.linked {
			worked = append(worked, contract.KeptWork{SpaceID: at.space, Root: f.p.Spaces[at.space], Rel: at.rel, At: ms})
		}
	}
	yes = f.p.Kept.Private(ls.SessionID, worked) || yes // asked in any case: a yes for a kept folder stays
	return yes, yes && (kept || !stopping)
}

// private is Private for the session sid with its transcript as it is on the disk now. One that cannot be looked at sends
// nothing either.
func (s *Sync) private(ctx context.Context, sid string) bool {
	if s.tok == nil || s.tok.Profile().Kept == nil {
		return false
	}
	p := s.tok.Profile()
	ls, err := s.localSession(ctx, sid)
	if contract.IsCode(err, contract.CodeNotFound) {
		ls, err = contract.LocalSession{SessionID: sid, CwdAbs: s.session(sid).Cwd}, nil
	}
	return err != nil || Private(p, ls)
}

func (s *Sync) localSession(ctx context.Context, sid string) (contract.LocalSession, error) {
	if a, ok := s.adapter.(SessionLooker); ok {
		return a.LocalSession(ctx, sid)
	}
	all, err := s.adapter.ListLocal(ctx)
	for _, ls := range all {
		if ls.SessionID == sid {
			return ls, nil
		}
	}
	if err == nil {
		err = contract.Errorf(contract.CodeNotFound, "no session %s on this device", sid)
	}
	return contract.LocalSession{}, err
}

// maySend is nil when the session files among paths may go up now (paths of the namespace, also of copies put aside).
func (s *Sync) maySend(ctx context.Context, paths ...string) error {
	if !s.heard() {
		return errUnheard
	}
	asked := map[string]bool{}
	for _, lp := range paths {
		rest, session := strings.CutPrefix(strings.TrimPrefix(lp, "conflicts/"), "sessions/")
		sid, _, _ := strings.Cut(rest, "/")
		if !session || asked[sid] {
			continue
		}
		asked[sid] = true
		if s.private(ctx, sid) {
			return errPrivate
		}
	}
	return nil
}

// errUnheard: another computer may have closed a folder while this device was away, and the welcome says so. Until this
// connection has one, nothing goes up and nothing comes (keep-here.md §6).
var errUnheard = contract.NewError(contract.CodeUnavailable, "agent state: not connected to the router yet")

func (s *Sync) heard() bool {
	if s.tok == nil || s.tok.Profile().Kept == nil || s.deps.Router == nil {
		return true
	}
	_, ok := s.deps.Router.Welcome()
	return ok
}

// memoryFolder is the project of a path below memory/: its space, and its folder in there ("" for the space's own).
func memoryFolder(lp string) (space, rel string, ok bool) {
	parts := strings.SplitN(lp, "/", 4)
	if len(parts) != 4 || parts[0] != "memory" {
		return "", "", false
	}
	if parts[2] == "_root" {
		return parts[1], "", true
	}
	rel, err := url.PathUnescape(parts[2])
	return parts[1], rel, err == nil
}

// sharedState is what the click did to a path of the shared class: only the memory of a project belongs to a folder.
func (f *folders) sharedState(lp string) contract.KeepState {
	if space, rel, ok := memoryFolder(lp); ok && f.p.Spaces[space] != "" {
		return f.state(space, rel)
	}
	return contract.KeepNone
}

// leadsToKept: the link at dp names a place in a kept folder as its target, or another link to one.
func (s *Sync) leadsToKept(dp, target string) bool {
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(dp), target)
	}
	look := foldersOf(s.tok.Profile())
	real, err := filepath.EvalSymlinks(target)
	return look.of(target).state != contract.KeepNone || err == nil && look.of(real).state != contract.KeepNone
}

// staysHere is what a pass does for a private session: nothing of it goes, and the status says nothing about it. What it
// has by then goes through the filter for older sessions, should its folder sync again: nobody looked at it before.
func (s *Sync) staysHere(ls contract.LocalSession, lasting bool) error {
	r := s.session(ls.SessionID)
	r.Cwd, r.Behind = ls.CwdAbs, false
	s.mu.Lock()
	delete(s.unsent, ls.SessionID)
	s.warnings = slices.DeleteFunc(s.warnings, func(w contract.Warning) bool { return w.Details["sessionId"] == ls.SessionID })
	s.mu.Unlock()
	if !lasting || r.Filtered || s.deps.Role != contract.DeviceLaptop {
		return nil
	}
	return s.filterFromNow(ls.SessionID)
}

// setupSpaces are the spaces for the parts of the setup file lp. What it asks about a folder is noted.
func (s *Sync) setupSpaces(lp string) []contract.LocalSpace {
	spaces := s.spaces()
	for i := range spaces {
		if spaces[i].Kept != nil {
			spaces[i].Kept = notedKept{spaces[i].Kept, func(folder string, kept bool) { s.keptParts.Store(lp+" "+folder, kept) }}
		}
	}
	return spaces
}

type notedKept struct {
	contract.KeptFolders
	note func(folder string, kept bool)
}

func (n notedKept) Look(spaceID, root string) func(rel string, dir bool) contract.KeepState {
	look := n.KeptFolders.Look(spaceID, root)
	return func(rel string, dir bool) contract.KeepState {
		st := look(rel, dir)
		n.note(spaceID+"/"+rel, st != contract.KeepNone)
		return st
	}
}

// lookAgain has a setup file made again that did not change itself, but has a part of a folder that was closed or that
// syncs again.
func (s *Sync) lookAgain() {
	look := foldersOf(s.tok.Profile())
	s.keptParts.Range(func(key, was any) bool {
		lp, folder, _ := strings.Cut(key.(string), " ")
		space, rel, _ := strings.Cut(folder, "/")
		if now := look.state(space, rel) != contract.KeepNone; now != was.(bool) {
			s.keptParts.Delete(key)
			delete(s.rewritten, lp)
		}
		return true
	})
}
