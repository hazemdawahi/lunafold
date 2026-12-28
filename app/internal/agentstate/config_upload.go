package agentstate

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The config class with several laptops (state.md §13.7): a laptop compares its files with its own records, never with
// what is stored, so another laptop's commit gives it nothing to send. It replaces and deletes only its own versions.

// setupMessage is the message of a laptop's commits of the config class. A laptop from before D-390 sends none, and
// deletes every stored file it does not have.
const setupMessage = "setup"

// pluginLists name the files of the two plugin folders: Claude uses those files only through them.
var pluginLists = map[string]string{"cache": "config/plugins/installed_plugins.json",
	"marketplaces": "config/plugins/known_marketplaces.json"}

// noteID keeps this device's id of the last welcome.
func (s *Sync) noteID() {
	if id := s.lastWelcome().DeviceID; id != "" {
		s.id = id
	}
}

// noteDeletes notes who deleted the stored versions of setup files that this laptop has: the owner on another laptop, or
// a laptop from before D-390 (LostTo). When that one sends a commit with setupMessage it was updated, and what it
// deleted can be sent again.
func (s *Sync) noteDeletes(c contract.ChangeRecord) {
	setup := c.Message != nil && *c.Message == setupMessage
	older := s.merge.older != nil && s.merge.older.DeviceID == c.DeviceID
	if setup && c.DeviceID == s.st.LostTo {
		s.st.LostTo, s.st.NextResend = "", 0
	}
	for _, it := range c.Items {
		if configPath(it.Path) && c.DeviceID != s.id && (!setup || older) {
			s.merge.looked = time.Time{} // an old computer is at work, or the one that held the setup up was updated
		}
		if it.Op == contract.OpDelete && configPath(it.Path) && s.st.Files[it.Path] != nil {
			note(&s.merge.gone, it.Path, c.DeviceName)
		}
		if delete(s.st.OldPuts, it.Path); !setup && c.DeviceID != s.id && it.Entry != nil && configPath(it.Path) && s.st.Files[it.Path] != nil {
			note(&s.st.OldPuts, it.Path, it.Entry.Version)
		}
		switch {
		case it.Op != contract.OpDelete || !configPath(it.Path) || s.st.Files[it.Path] == nil:
		case setup:
			s.deletedByHand(it.Path)
		default:
			s.st.LostTo = c.DeviceID
		}
	}
}

// deletedByHand notes that the stored version of a setup file this laptop has is gone because the owner deleted the file
// on another laptop: the record then names no stored version.
func (s *Sync) deletedByHand(lp string) {
	if rec := s.st.Files[lp]; rec != nil && configPath(lp) && rec.Own == "" {
		rec.Version = 0
	}
}

// forgetLost forgets the records of this laptop's setup files that are stored no more though the owner did not delete
// them, so that this pass sends them as new: once in configLostResendHours, since a laptop from before D-390 beside this
// one deletes them again.
func (s *Sync) forgetLost() {
	now := s.clock.Now().UnixMilli()
	if now < s.st.NextResend || s.deps.Role != contract.DeviceLaptop {
		return
	}
	for lp, rec := range s.st.Files {
		if _, stored := s.remote[lp]; !stored && configPath(lp) && rec.Version > 0 {
			delete(s.st.Files, lp)
			s.st.NextResend = now + contract.ConfigLostResendHours*time.Hour.Milliseconds()
		}
	}
}

// storedAt is the entry stored at lp, or the file or symlink stored where one of lp's folders would be.
func (s *Sync) storedAt(lp string) (contract.Entry, bool) {
	for p := lp; p != "."; p = path.Dir(p) {
		if e, ok := s.remote[p]; ok && (p == lp || isContent(e)) {
			return e, true
		}
	}
	return contract.Entry{}, false
}

// ownConfig reports whether the stored file or symlink e is this laptop's own: it has the content that the record says
// this laptop had, or this laptop committed it (its id on an entry from before this state proves nothing: a laptop that
// takes a deployment over gets the id of the one before it). An old copy that an older laptop put over this one's says
// nothing more than this one's.
func (s *Sync) ownConfig(e contract.Entry) bool {
	rec := s.st.Files[e.Path]
	return isContent(e) && (e.DeviceID == s.id && e.Version > s.st.Since || rec != nil && rec.Own == "" && (rec.ContentID == e.ContentID ||
		s.merge.again[e.Path] == e.Version))
}

// stayHere turns the record just made for lp's file into one of a file that stays on this laptop. known: it stayed here
// with this content before, and that was logged.
func (s *Sync) stayHere(lp, reason string, known bool) {
	rec := s.st.Files[lp]
	e, _ := s.storedAt(lp)
	rec.Own, rec.ContentID, rec.Version = rec.ContentID, e.ContentID, e.Version
	if !known {
		s.cfgStays++
		s.logf().Debug("a setup file stays on this laptop", "path", lp, "reason", reason)
	}
}

// commitConfig commits changes of the config class. A change the router refuses costs the others nothing: they are
// committed without it, and it stays on this laptop until its file changes. stored: the chunks of puts were
// checked and uploaded a moment ago (commitStored).
func (s *Sync) commitConfig(ctx context.Context, puts []put, stored bool) error {
	auto := true
	err := s.commitStored(ctx, puts, nil, &contract.CommitOptions{AutoParents: &auto}, setupMessage, stored)
	code := contract.CodeOf(err)
	switch code {
	case contract.CodeConflict, contract.CodeParentNotDir, contract.CodeInvalidPath, contract.CodeInvalidAgentPath,
		contract.CodeNeverSyncedPath, contract.CodeInvalidRequest:
		s.logf().Warn("the router refused a commit of the setup", "namespace", s.ns, "code", string(code),
			"changes", len(puts))
	default:
		return err // none, or one that is not about single changes
	}
	conflict := code == contract.CodeConflict // another laptop was a moment earlier
	if conflict {
		if err := s.pull(ctx, true); err != nil {
			return err
		}
	}
	refused := func(p put) {
		if lp := p.change.Path; p.change.Op == contract.OpDelete {
			delete(s.st.Files, lp) // what is stored now is not what this laptop had
		} else if strings.HasPrefix(lp, deviceLists) {
			s.merge.noLists = true // the next pass sends it to its old path
		} else if p.done(nil); !generatedPath(lp) {
			s.stayHere(lp, string(code), false)
		}
	}
	var rest []put
	for _, p := range puts {
		e, stored := s.remote[p.change.Path]
		b := p.change.Base
		switch {
		case conflict && p.change.Op == contract.OpDelete: // the next pass looks at it again, with its whole skill
		case p.change.Op == contract.OpPut && stored && e.ContentID == p.change.ContentID:
			p.done(&e) // committed before the refused part, or by another laptop
		case b.Absent && !stored, stored && b.Version != nil && *b.Version == e.Version:
			rest = append(rest, p)
		case !stored, generatedPath(p.change.Path): // the next pass sends the file as a new one, the list over the stored one
		default:
			refused(p)
		}
	}
	switch n := len(rest); {
	case n < len(puts):
		return s.commitConfig(ctx, rest, false)
	case n == 1:
		refused(rest[0])
		return nil
	default:
		return errors.Join(s.commitConfig(ctx, rest[:n/2], false), s.commitConfig(ctx, rest[n/2:], false))
	}
}

// hold keeps a part of the config class back after a commit of it that failed (err), longer with every failure in a row,
// but for a refusal for room.
type hold struct {
	wait  time.Duration
	until time.Time
	err   error
}

// end notes how a commit ended at now. Without a network nothing reached the router, and the next pass tries again.
func (h *hold) end(ctx context.Context, now time.Time, err error) {
	if err == nil || ctx.Err() != nil || contract.IsCode(err, contract.CodeUnavailable) {
		*h = hold{}
		return
	}
	h.wait = min(max(2*h.wait, contract.FileSyncDebounceMs*time.Millisecond), contract.FullRescanIntervalS*time.Second)
	if contract.IsNoRoom(err) {
		h.wait = contract.UploadHoldRetryMs * time.Millisecond // state.md §2.5
	}
	h.until, h.err = now.Add(h.wait), err
}

// endConfig ends a pass over the config class: it logs how many files it found to stay on this laptop, and holds the
// class back after a commit that failed (err), or when passes that sent something used up configCommitsPerHourMax.
func (s *Sync) endConfig(ctx context.Context, sent bool, err error) {
	if s.cfgStays > 0 {
		s.logf().Warn("setup files stay on this laptop: other versions are stored, or the router refused them",
			"namespace", s.ns, "count", s.cfgStays)
		s.cfgStays = 0
	}
	now := s.clock.Now()
	s.cfgHold.end(ctx, now, err)
	if sent && err == nil {
		s.spendCommit(now)
	}
}

// spendCommit takes one of the configCommitsPerHourMax commits an hour; those of a quiet hour are saved up. Until cfgDue
// none is left.
func (s *Sync) spendCommit(now time.Time) {
	if saved := now.Add(-time.Hour); s.cfgDue.Before(saved) {
		s.cfgDue = saved
	}
	s.cfgDue = s.cfgDue.Add(time.Hour / contract.ConfigCommitsPerHourMax)
}

// configDeletes are the deletes of this laptop's own stored entries whose file has been gone from its disk for
// deleteWait, or is one the config filters skip. A config dir that is missing, was replaced or holds no file as this
// laptop recorded it was wiped: what is gone with it is never deleted, it counts as evicted (its record keeps no device
// path). So does a file that the disk lost.
func (s *Sync) configDeletes(listed, skipped map[string]bool) []put {
	dir, err := s.configDir()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil // it cannot be opened: nothing is known to be gone
	}
	wiped := err != nil || !s.cfgHeld || !s.sameConfigDir(dir)
	if err == nil {
		s.st.ConfigDir, s.st.ConfigVolume, _ = strings.Cut(dir, " ")
	}
	del := map[string]bool{}
	var folded map[string]bool // the listed paths in lower case
	for lp, rec := range s.st.Files {
		if !configPath(lp) || rec.DevicePath == "" || s.joins(lp) || generatedPath(lp) || s.mergesFile(lp) {
			continue // what is missing of a joined file is joinedPut's, of a merged one lookAt's
		}
		if wiped {
			if !listed[lp] || s.gone(lp) {
				rec.DevicePath = ""
			}
			continue
		}
		own := false
		if m := s.setupMerger(); m != nil && !listed[lp] {
			stays, sent := m.SetupHere(lp, rec.DevicePath)
			own = stays && !sent
		}
		if listed[lp] || tokenizedPath(lp) || own {
			delete(s.cfgGone, lp)
			continue // there, a file that Claude makes again by itself, or one that is this computer's own by now
		}
		if folded == nil {
			folded = make(map[string]bool, len(listed))
			for p := range listed {
				folded[strings.ToLower(p)] = true
			}
		}
		// a disk that folds names finds a file whose name only changed case under the old name too
		if !folded[strings.ToLower(lp)] && !s.gone(lp) {
			delete(s.cfgGone, lp)
			continue
		}
		deleted, lost := s.deletedHere(lp, rec)
		if lost {
			rec.DevicePath = ""
		}
		if !deleted {
			continue
		}
		if e, stored := s.remote[lp]; stored && s.ownConfig(e) && s.whole(lp, listed) {
			del[lp] = true
		} else {
			delete(s.st.Files, lp) // deleted by another laptop, or its version is stored now
		}
	}
	for lp, e := range s.remote {
		if listed[lp] || !configPath(lp) || !isContent(e) || e.DeviceID != s.id && !s.ownConfig(e) {
			continue
		}
		sk := s.st.Skipped[lp]
		if _, _, never := pathSkip(lp); never || skipped[lp] && !s.merge.on && (sk == nil || sk.Reason != contract.SkipHasKey) {
			del[lp] = true // of a file that got a key the version before it stays
		}
	}
	var out []put
	for _, lp := range slices.Sorted(maps.Keys(del)) {
		out = append(out, put{change: contract.Delete(lp, contract.BaseVersion(s.remote[lp].Version), false),
			done: func(*contract.Entry) { delete(s.st.Files, lp); delete(s.st.Redact, lp); delete(s.remote, lp) }})
	}
	return out
}

// deletedHere says of a file that is gone from this disk, in the folder that its record rec is about, whether the owner
// deleted it: it has been gone for deleteWait (a config dir that is being removed is gone by then), and it is not one
// that the disk forgot (lost). The memory and the setup have this one rule.
func (s *Sync) deletedHere(lp string, rec *fileRec) (deleted, lost bool) {
	now := s.clock.Now()
	since, known := s.cfgGone[lp]
	if !known {
		since = now
		s.cfgGone[lp] = now
	}
	if now.Sub(since) < s.deleteWait {
		return false, false
	}
	lost = s.lost(lp, rec)
	return !lost, lost
}

// whole reports whether the stored file lp may go without breaking what is left: every stored file of its skill is this
// laptop's own, or the stored plugin list that names it is, and is on this laptop's disk.
func (s *Sync) whole(lp string, listed map[string]bool) bool {
	parts := strings.Split(lp, "/")
	if parts[1] == "plugins" {
		list := pluginLists[parts[2]]
		e, stored := s.remote[list]
		return stored && listed[list] && s.ownConfig(e)
	}
	if parts[1] != "skills" || len(parts) < 4 {
		return true
	}
	for p, e := range s.remote {
		if strings.HasPrefix(p, "config/skills/"+parts[2]+"/") && isContent(e) && !s.ownConfig(e) {
			return false
		}
	}
	return true
}

// configDir is the identity of the config dir.
func (s *Sync) configDir() (string, error) {
	return s.identity(filepath.Dir(s.placeShared("config/CLAUDE.md")))
}

// identity names the folder dir itself (state.md §9); one that is missing is fs.ErrNotExist, and is not made.
func (s *Sync) identity(dir string) (string, error) {
	d, err := lfsync.FindConfinedDir(dir, false, nil)
	if err != nil {
		return "", err
	}
	defer d.Close()
	return d.Identity()
}

// sameConfigDir reports whether dir, as configDir names it, is the one that this laptop's records were made in (state.md §9).
func (s *Sync) sameConfigDir(dir string) bool {
	return lfsync.SameTree(s.st.ConfigDir+" "+s.st.ConfigVolume, dir, s.statePath())
}

// gone reports whether the file of the config or memory path lp is not on this disk: nothing is there, or a folder. A path that
// cannot be looked at is not gone.
func (s *Sync) gone(lp string) bool {
	info, err := s.peek(lp)
	return errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir()
}

// peek looks at the file of the config or memory path lp. One behind a link raises no warning: nothing is skipped here.
func (s *Sync) peek(lp string) (info fs.FileInfo, err error) {
	err = s.inRoots(s.devRoots(), s.placeShared(lp), func(d *lfsync.ConfinedDir, rel string) (err error) {
		info, err = d.Lstat(rel)
		return err
	})
	return info, err
}

// lost reports whether the disk forgot the file of the config or memory path lp, recorded as rec, and nobody deleted it: the power was cut
// right after it was made, or an older copy of the disk is there (state.md §9, D-712).
func (s *Sync) lost(lp string, rec *fileRec) (lost bool) {
	_ = s.inRoots(s.devRoots(), s.placeShared(lp), func(d *lfsync.ConfinedDir, rel string) error {
		lost = d.Lost(rel, rec.LocalCtime)
		return nil
	})
	return lost
}
