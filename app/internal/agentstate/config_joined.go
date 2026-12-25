package agentstate

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The files that a machine joins with its own entries (settings.json, claude.json), on the laptop. What the owner takes
// back in them goes out before everything else, and also when the file says so only by being gone, empty or no JSON
// (state.md §13.7, §14.6).

// errNoValue: the shared form of a setup file holds no value, as that of a file that Claude makes again by itself.
var errNoValue = errors.New("a setup file without a value")

// The size in the record of a joined file that has no rules any more on this laptop, or no JSON: no file has it, so
// whatever comes back counts as changed. The stored version is then without all rules, or without those that allow.
const (
	noRulesHere  = -1
	noAllowsHere = -2
)

// joinedFile is what sendJoined found of one file: what the sanitizer took out of it, and why it was not looked at or sent.
type joinedFile struct {
	red []contract.Redaction
	err error
}

// sendJoined commits what changed in the joined files that this laptop has a record of, in a commit of their own: a rule
// that was taken back waits for no npm, no big upload and no other file that cannot be sent. A commit of theirs that
// failed holds back only them, and they count for the commits an hour as everything does (endConfig).
func (s *Sync) sendJoined(ctx context.Context) (map[string]joinedFile, error) {
	now, found := s.clock.Now(), map[string]joinedFile{}
	if !s.indexed || s.id == "" && s.deps.Router != nil {
		return found, nil
	}
	on, err := s.setupMerges(ctx)
	if err != nil {
		return found, err
	}
	if s.setupMerger() != nil && (on || s.metAny()) {
		if found, err = s.mergeFiles(ctx); on || err != nil {
			return found, err
		}
	}
	if now.Before(s.cfgDue) {
		return found, nil
	}
	var puts []put
	for _, lp := range slices.Sorted(maps.Keys(s.st.Files)) {
		if _, done := found[lp]; done || !s.joins(lp) || s.st.Files[lp].DevicePath == "" {
			continue
		}
		f := joinedFile{red: s.st.Redact[lp], err: s.joinHold.err}
		if !now.Before(s.joinHold.until) {
			var p *put
			if p, f.red, f.err = s.joinedPut(ctx, lp); p != nil {
				puts = append(puts, *p)
			}
		}
		found[lp] = f
	}
	if len(puts) == 0 {
		return found, nil
	}
	s.tryNow() // a rule that was taken back does not wait until the router may have room again (noteRoom); joinHold paces it
	err = s.commitConfig(ctx, puts, false)
	s.joinHold.end(ctx, now, err)
	if err == nil {
		s.spendCommit(now)
	}
	return found, err
}

// metAny reports whether the merge met a file of this laptop.
func (s *Sync) metAny() bool {
	for _, rec := range s.st.Files {
		if rec.Met {
			return true
		}
	}
	return false
}

// joinedPut is configPut for a joined file. One that is gone here, holds no value or is no JSON has no rules any more:
// Claude on this computer asks before everything then. When that lasts (an editor empties a file before it writes it),
// the stored version goes up again without its rules, or without those that allow when the file is no JSON; everything
// else stays as stored, since Claude makes such files again by itself (D-392). The record then says that the file is not
// as it was, so whatever comes back is sent.
func (s *Sync) joinedPut(ctx context.Context, lp string) (*put, []contract.Redaction, error) {
	rec, dp := s.st.Files[lp], s.placeShared(lp)
	var red []contract.Redaction
	var err error
	if !s.gone(lp) {
		var p *put
		p, red, _, err = s.configPut(contract.StateFile{LogicalPath: lp, DevicePath: dp, Class: contract.ClassConfig, Tokenize: true})
		if !errors.Is(err, errNoValue) && !contract.IsCode(err, contract.CodeInvalidRequest) {
			delete(s.noRules, lp)
			return p, red, err
		}
	}
	broken := err != nil && !errors.Is(err, errNoValue)
	if !broken {
		err = nil
	}
	mark := int64(noRulesHere)
	if broken {
		mark = noAllowsHere
	}
	e, stored := s.remote[lp]
	if stored && rec.ContentID == e.ContentID && rec.LocalSize < 0 && rec.LocalSize >= mark {
		return nil, red, err // the stored version is without them
	}
	if s.wiped() || s.gone(lp) && s.lost(lp, rec) {
		rec.DevicePath = "" // gone with the whole folder, or the disk forgot it: nothing was taken back (configDeletes)
		delete(s.noRules, lp)
		return nil, red, err
	}
	now := s.clock.Now()
	since, known := s.noRules[lp]
	if !known {
		s.noRules[lp] = now
		return nil, red, err
	}
	if now.Sub(since) < contract.FileSyncDebounceMs*time.Millisecond || !stored || e.Kind != contract.EntryFile || !s.ownConfig(e) {
		return nil, red, err
	}
	data, derr := s.download(ctx, e)
	if derr == nil {
		data, derr = s.adapter.(ConfigMerger).WithoutRules(lp, data, broken)
	}
	if derr != nil {
		return nil, red, errors.Join(err, derr)
	}
	c := memContent(data)
	p := putContent(lp, contract.BaseVersion(e.Version), c, now.UnixMilli())
	record := func(e *contract.Entry) {
		nr := &fileRec{DevicePath: dp, ContentID: p.ContentID, LocalSize: mark}
		if e != nil {
			nr.Version = e.Version
		}
		s.st.Files[lp] = nr
	}
	if p.ContentID == e.ContentID {
		record(&e) // it had none
		return nil, red, err
	}
	return &put{change: p, content: c, done: record}, red, err
}

// wiped reports whether the config dir is missing, is another one than this laptop's records were made in, or was emptied:
// what is gone then was not taken back. An emptied one has no file as its record has it, and either one beside the joined
// ones is gone, or every conversation. Files that changed beside a conversation that is still there are edits, and so are
// those beside the empty folder of one that was deleted.
func (s *Sync) wiped() bool {
	dir, err := s.configDir()
	if errors.Is(err, fs.ErrNotExist) || err == nil && !s.sameConfigDir(dir) {
		return true
	}
	known, gone, changed := false, false, false
	for lp, rec := range s.st.Files {
		if !inConfigDir(lp) || strings.HasPrefix(lp, deviceLists) || rec.DevicePath == "" {
			continue // the tool lists of the other computers are not in it
		}
		known = true
		switch info, err := s.peek(lp); {
		case errors.Is(err, fs.ErrNotExist), err == nil && info.IsDir():
			gone = gone || !s.joins(lp)
		case err != nil, sameStat(info, rec, rec.DevicePath):
			return false
		default:
			changed = true
		}
	}
	if gone && !changed || !known {
		return gone
	}
	had := false
	for _, r := range s.st.Sessions {
		if dp := r.Transcript.LocalPath; dp != "" {
			if _, err := s.devLstat(dp); !errors.Is(err, fs.ErrNotExist) {
				return false
			}
			if list, err := os.ReadDir(filepath.Dir(dp)); err == nil && len(list) == 0 {
				return false
			}
			had = true
		}
	}
	return gone || had
}
