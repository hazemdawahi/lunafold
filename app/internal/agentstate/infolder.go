package agentstate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// InFolder says what the router has of a folder of a space (contract.AgentStateSync). It asks the router anew where its
// sessions are at work: one may have gone into the folder since the last time.
func (s *Sync) InFolder(ctx context.Context, spaceID, folder string) (known, coming bool, err error) {
	if err := s.lockCtx(ctx); err != nil {
		return false, false, err
	}
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return false, false, err
	}
	if !s.heard() {
		return false, false, errUnheard
	}
	if err := s.pull(ctx, true); contract.IsCode(err, contract.CodeNotFound) {
		return false, false, nil // nobody ever stored anything of this agent
	} else if err != nil {
		return false, false, err
	}
	in := below(spaceID, folder)
	talks, err := s.talksIn(ctx, in)
	if err != nil {
		return false, false, err
	}
	known = len(talks) > 0
	for lp, e := range s.remote {
		if space, rel, ok := memoryFolder(lp); ok && isContent(e) && in(space, rel) {
			known, coming = true, coming || s.memoryComes(lp)
		}
	}
	if !known {
		known, err = s.setupHas(ctx, in)
	}
	if _, ok := s.adapter.(Placer); err != nil || coming || !ok || s.deps.Role != contract.DeviceLaptop {
		return known, coming, err
	}
	for _, x := range s.comes(ctx) {
		if space, rel, _ := strings.Cut(x.Project, "/"); !in(space, rel) || s.leftAlone(x.ID) {
			continue // what cannot come now does not keep the folder open: the router has it
		}
		left := s.filesOf(x.ID, func(lp string) bool { return !s.has(lp) })
		te := s.remote[transcriptLP(x.ID)]
		if r := s.st.Sessions[x.ID]; r == nil || r.Transcript.RemoteCID != te.ContentID {
			left = append(left, te)
		}
		if len(s.mayPlace(ctx, x.ID, left)) > 0 {
			return true, true, nil
		}
	}
	return known, false, nil
}

// below says of a folder of a space whether it is folder or lies in it.
func below(spaceID, folder string) func(space, rel string) bool {
	key := contract.WideKey(folder)
	return func(space, rel string) bool {
		rel = contract.WideKey(rel)
		return space == spaceID && (key == "" || rel == key || strings.HasPrefix(rel, key+"/"))
	}
}

// Opens forgets the memory files of a folder that are not on the disk (contract.AgentStateSync). They were deleted while the
// folder was closed: the next pass would take that for a delete of now, and other computers would lose them.
func (s *Sync) Opens(ctx context.Context, spaceID, folder string) error {
	if err := s.lockCtx(ctx); err != nil {
		return err
	}
	defer s.work.Unlock()
	in := below(spaceID, folder)
	for lp, rec := range s.st.Files {
		if space, rel, ok := memoryFolder(lp); !ok || !in(space, rel) || rec.DevicePath == "" {
			continue
		}
		if _, err := s.devLstat(rec.DevicePath); errors.Is(err, fs.ErrNotExist) {
			delete(s.st.Files, lp)
		}
	}
	return s.save()
}

// talksIn are the stored conversations that worked in a folder that in takes: as the router says it, and as the lines of
// the copies here do.
func (s *Sync) talksIn(ctx context.Context, in func(space, rel string) bool) (map[string]bool, error) {
	out, stored := map[string]bool{}, false
	for lp := range s.remote {
		sid, rest, _ := strings.Cut(strings.TrimPrefix(lp, "sessions/"), "/")
		stored = stored || strings.HasPrefix(lp, "sessions/") && rest == "transcript.jsonl" && sid != ""
	}
	if !stored {
		return nil, nil
	}
	if l, ok := s.deps.Storage.(sessionLister); ok {
		list, err := l.ListSessions(ctx)
		if err != nil {
			return nil, err
		}
		s.older.asked = s.clock.Now()
		s.tookPlaces(list)
	}
	locals, err := locals(ctx, s.adapter, true)
	if err != nil {
		return nil, err
	}
	look := foldersOf(s.tok.Profile())
	see := func(sid, dir string) {
		if at := look.of(dir); at.linked && in(at.space, at.rel) {
			out[sid] = true
		}
	}
	for _, ls := range locals {
		see(ls.SessionID, ls.StartAbs)
		see(ls.SessionID, ls.CwdAbs)
		for dir := range ls.WorkedIn {
			see(ls.SessionID, dir)
		}
	}
	for sid, r := range s.st.Sessions {
		see(sid, r.Cwd)
	}
	for sid, place := range s.older.places {
		if space, rel, ok := strings.Cut(place, "/"); ok && in(space, rel) {
			out[sid] = true
		}
	}
	for sid := range out {
		if e, ok := s.remote[transcriptLP(sid)]; !ok || !isContent(e) {
			delete(out, sid)
		}
	}
	return out, nil
}

// memoryComes reports whether the stored memory file lp is to be written here still (applyShared).
func (s *Sync) memoryComes(lp string) bool {
	if s.has(lp) {
		return false
	}
	rec, dp := s.st.Files[lp], s.placeShared(lp)
	if dp == "" {
		return false
	}
	info, err := s.devLstat(dp)
	return errors.Is(err, fs.ErrNotExist) || err == nil && sameStat(info, rec, dp)
}

// setupHas reports whether the stored settings have an entry of a project that in takes.
func (s *Sync) setupHas(ctx context.Context, in func(space, rel string) bool) (bool, error) {
	for lp, e := range s.remote {
		if !strings.HasPrefix(lp, "config/") || inConfigDir(lp) || !isContent(e) {
			continue // only the file beside the agent's folder has entries of projects
		}
		text, err := s.storedText(ctx, e)
		if err != nil {
			return false, err
		}
		var file struct {
			Projects map[string]json.RawMessage `json:"projects"`
		}
		if json.Unmarshal(text, &file) != nil {
			continue // no computer reads an entry out of it
		}
		for key := range file.Projects {
			tok, rel, _ := strings.Cut(key, "/")
			for id := range s.tok.Profile().Spaces {
				if tok == contract.PathTokenSpace(id) && in(id, rel) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}
