package agentstate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/kept"
	"github.com/hazemdawahi/lunafold/app/internal/setupmerge"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The setup of the other computers comes to this one, merged (state.md §13.7, D-874 to D-876). This file decides when, and
// merges the files that have parts (setupmerge). config_receive.go takes the whole files.

// setupTurn is what the merge keeps in memory. Sync.work guards it, but for older and clashes, which Sync.mu does.
type setupTurn struct {
	on     bool
	known  bool              // the devices were read once
	looked time.Time         // when they are asked for again; zero: now
	lists  bool              // the router has a list of tools for each computer
	union  bool              // a device reads only the one list of all
	others bool              // another computer has the setup too
	names  map[string]string // of the devices, by their ids
	olds   map[string]bool   // the computers from before D-874 that this process saw
	older  *contract.Device  // the one that holds the setup up; nil: none
	// clashes are the warnings setup_conflict by path.
	clashes map[string]clashNote

	paths   []string // the files of the last listing that have no tree
	noLists bool     // the router took none of them
	// listsAgain is when a list of this computer that is stored no more goes up again, by path.
	listsAgain map[string]time.Time

	metFirst bool                // the first meeting was looked at in this process
	quick    bool                // the next pass makes no list: that takes a program, and a new computer waits for its files
	deleted  map[string]string   // what the others deleted, by path with its content id, until the first meeting is over
	texts    map[string]textNote // stored texts, by path
	pending  map[string]bool     // files that are still to be written, though their record says that nothing changed
	refused  map[string]string   // changes that the router refused, by path with the version they were for
	wrote    map[string]*wroteNote
	failed   map[string]*hold     // files that could not be written
	kept     map[string]string    // the files that have a copy, by path with their size and time
	sets     map[string]*kept.Set // the copies of this minute, by the other computer's name
	swept    time.Time
	gone     map[string]string // who deleted a stored file, by path
	again    map[string]int64  // an old computer's put of its old copy, by path with its version: this one's goes up again
	clashed  map[string]bool   // whole files that both sides changed
	left     map[string]string // stored files that this computer does not take, by path with their content id
}

type clashNote struct {
	contract.Warning
	at time.Time
}

type textNote struct {
	id   string
	text []byte
}

// wroteNote is the last write of a file that its agent writes too.
type wroteNote struct {
	at     time.Time
	before []byte // the shared form of what was there
	n      int
}

// note sets a value in a map that may not be there yet.
func note[V any](m *map[string]V, key string, v V) {
	if *m == nil {
		*m = map[string]V{}
	}
	(*m)[key] = v
}

// setupMerger is the adapter of a laptop whose agent's setup goes from computer to computer; nil: it does not.
func (s *Sync) setupMerger() SetupMerger {
	m, ok := s.adapter.(SetupMerger)
	if !ok || s.deps.Role != contract.DeviceLaptop {
		return nil
	}
	return m
}

// setupMerges says whether this computer takes the setup of the others now: the router tells the capabilities of its
// devices, and no older computer is at work. It asks at the start, once an hour, and after s.merge.looked was cleared. An
// error means that nobody can tell yet; later the last answer stands.
func (s *Sync) setupMerges(ctx context.Context) (bool, error) {
	l, ok := s.deps.Storage.(contract.DeviceLister)
	if !ok || s.setupMerger() == nil {
		return false, nil
	}
	now, t := s.clock.Now(), &s.merge
	if t.known && now.Before(t.looked) {
		return t.on, nil
	}
	devices, err := l.Devices(ctx)
	if err != nil {
		if t.looked = now.Add(contract.SetupAskAgainMs * time.Millisecond); !t.known && tryAgain(err) {
			return false, err
		}
		return t.on, nil // a router that does not tell this device is an older one
	}
	was := t.on
	t.known, t.on, t.lists, t.union, t.others, t.looked = true, false, false, false, false, now.Add(contract.SetupDevicesMs*time.Millisecond)
	var older *contract.Device
	for i := range devices {
		d := &devices[i]
		note(&t.names, d.DeviceID, d.Name)
		t.lists = t.lists || d.Capabilities != nil
		t.others = t.others || d.DeviceID != s.id && d.Kind == contract.DeviceLaptop && d.RevokedAt == nil
		can := slices.Contains(d.Capabilities, contract.CapabilitySetupSync)
		switch {
		case d.DeviceID == s.id:
			t.on = can
			continue
		case can:
			continue
		case d.Kind == contract.DeviceLaptop:
			note(&t.olds, d.DeviceID, true)
			seen := d.LastSeenAt != nil && s.routerNow().Sub(time.UnixMilli(*d.LastSeenAt)) < contract.SetupHeldMs*time.Millisecond
			if d.RevokedAt == nil && (d.Presence == contract.PresenceOnline || seen) {
				older = d
			}
		}
		t.union = t.union || d.RevokedAt == nil
	}
	if !t.on {
		older = nil // an older router, or one that has not heard from this version yet
		if t.lists {
			t.looked = now.Add(contract.SetupAskAgainMs * time.Millisecond)
		}
	}
	t.on = t.on && older == nil
	s.mu.Lock()
	t.older = older
	s.mu.Unlock()
	if t.on != was {
		s.logf().Info("the setup of the other computers", "namespace", s.ns, "comes", t.on)
	}
	return t.on, nil
}

// setupWarnings are setup_held while it holds, and the clashes of a day. The caller holds mu.
func (s *Sync) setupWarnings() []contract.Warning {
	var out []contract.Warning
	if d := s.merge.older; d != nil {
		out = append(out, contract.Warning{Code: contract.WarnSetupHeld,
			Message: "The setup of the other computers waits: " + d.Name + " has an older Lunafold.",
			Details: map[string]any{"reason": "old_computer", "deviceId": d.DeviceID, "deviceName": d.Name}})
	}
	for _, lp := range slices.Sorted(maps.Keys(s.merge.clashes)) {
		if c := s.merge.clashes[lp]; s.clock.Now().Sub(c.at) < contract.SetupConflictShownMs*time.Millisecond {
			out = append(out, c.Warning)
		}
	}
	return out
}

// noteClash tells that lp was changed here and on the computer from in different ways: that one's version stands, and the
// file as it was here is kept. places are key paths or lines, never values.
func (s *Sync) noteClash(lp, from string, places []string) {
	details := map[string]any{"path": lp, "deviceName": from}
	if len(places) > 0 {
		details["places"] = places
	}
	if set := s.merge.sets[from]; set != nil && set.Dir != "" {
		details["keptAt"] = s.tok.TokenizeString(set.Dir)
	}
	s.logf().Info("this computer and another one changed the same part of the setup", "path", lp, "places", places)
	s.mu.Lock()
	defer s.mu.Unlock()
	note(&s.merge.clashes, lp, clashNote{contract.Warning{Code: contract.WarnSetupConflict,
		Message: path.Base(lp) + " was different on " + from + ". That version is used now, and yours is kept.",
		Details: details}, s.clock.Now()})
}

// mergeSpec is how the config file lp merges by its parts; nil: it is one value.
func (s *Sync) mergeSpec(lp string) *setupmerge.Spec {
	m := s.setupMerger()
	if m == nil || !strings.HasPrefix(lp, "config/") || inConfigTree(lp) || strings.HasPrefix(lp, deviceLists) {
		return nil
	}
	return m.SetupMerge(lp, s.setupSpaces(lp), s.ownValue)
}

// ownValue reports whether text has a value of this computer's .env files in it.
func (s *Sync) ownValue(text string) bool {
	r, ok := s.tok.(SecretRedactor)
	return ok && r.RedactOwnSecrets(text) != text
}

func (s *Sync) spaceIDs() []string {
	var ids []string
	for _, sp := range s.spaces() {
		ids = append(ids, sp.SpaceID)
	}
	return ids
}

// mergesFile reports whether the config file lp is one of the merge now: with it on, or when the merge met the file before,
// since its record is then about the merged version.
func (s *Sync) mergesFile(lp string) bool {
	rec := s.st.Files[lp]
	return (s.merge.on || rec != nil && rec.Met) && s.mergeSpec(lp) != nil
}

// mergedPaths are the files that the merge looks at.
func (s *Sync) mergedPaths() []string {
	all := map[string]bool{}
	add := func(lp string) {
		if configPath(lp) && !inConfigTree(lp) && s.mergesFile(lp) {
			all[lp] = true
		}
	}
	for lp := range s.st.Files {
		add(lp)
	}
	for lp, e := range s.remote {
		if isContent(e) {
			add(lp)
		}
	}
	for _, lp := range s.merge.paths {
		add(lp)
	}
	return slices.Sorted(maps.Keys(all))
}

// storedText is the text of e. The last one of each path stays in memory.
func (s *Sync) storedText(ctx context.Context, e contract.Entry) ([]byte, error) {
	if t, ok := s.merge.texts[e.Path]; ok && t.id == e.ContentID {
		return t.text, nil
	}
	text, err := s.download(ctx, e)
	if err == nil {
		note(&s.merge.texts, e.Path, textNote{e.ContentID, text})
	}
	return text, err
}

// mergeBase is the base of a merged file on this disk (state.md §13.7), tokenized. Disk is the shared form of what this
// disk held when it was last read or written, Stored the stored version that went with it.
type mergeBase struct {
	Disk   *string `json:"disk"`
	Stored *string `json:"stored"`
	// Sent, Over and Mine are of a commit that may have reached the router before this computer stopped: when the content id
	// Sent was stored after the version Over, both parts are Mine.
	Sent string `json:"sent,omitempty"`
	Over int64  `json:"over,omitempty"`
	Mine string `json:"mine,omitempty"`
}

func (s *Sync) mergeBasePath(lp string) string { return s.configBasePath(lp) + ".merge" }

func (s *Sync) readMergeBase(ctx context.Context, lp string, stored *contract.Entry) (setupmerge.Base, error) {
	data, err := os.ReadFile(s.mergeBasePath(lp))
	if errors.Is(err, fs.ErrNotExist) {
		return setupmerge.Base{}, nil
	}
	var b mergeBase
	if err == nil && json.Unmarshal(data, &b) != nil {
		return setupmerge.Base{}, nil // as if this disk never held the file: nothing is lost by that
	}
	text := func(p *string) []byte {
		if p == nil {
			return nil
		}
		return []byte(*p)
	}
	base := setupmerge.Base{Disk: text(b.Disk), Stored: text(b.Stored)}
	if err != nil || b.Sent == "" || stored == nil || stored.Version <= b.Over {
		return base, err // the last list of the router says nothing yet about a commit that was cut
	}
	reached, err := s.wasStored(ctx, *stored, b.Over, b.Sent)
	if err != nil {
		return base, err
	}
	if reached {
		base = setupmerge.Base{Disk: []byte(b.Mine), Stored: []byte(b.Mine)}
	}
	return base, s.keepMergeBase(lp, base, nil) // the note is about that commit, and not about what is stored later
}

// wasStored reports whether the content id was stored at the path of e after the version over, also when e came over it.
func (s *Sync) wasStored(ctx context.Context, e contract.Entry, over int64, id string) (bool, error) {
	if e.ContentID == id {
		return true, nil
	}
	page, err := s.deps.Storage.History(ctx, s.ns, contract.HistoryOptions{Path: e.Path, BeforeSeq: e.Version, Limit: contract.HistoryPageMax})
	if err != nil && !contract.IsCode(err, contract.CodeNotFound) {
		return false, err
	}
	return slices.ContainsFunc(page.Versions, func(v contract.HistoryVersion) bool {
		return v.Entry != nil && v.Entry.Version > over && v.Entry.ContentID == id
	}), nil
}

// keepMergeBase makes b the base of lp. sent: the version that is committed next, made from mine; nil: none.
func (s *Sync) keepMergeBase(lp string, b setupmerge.Base, sent *mergeStep) error {
	text := func(p []byte) *string {
		if p == nil {
			return nil
		}
		t := string(p)
		return &t
	}
	file := mergeBase{Disk: text(b.Disk), Stored: text(b.Stored)}
	if sent != nil {
		file.Sent, file.Mine = memContent(sent.merged).contentID(), string(sent.mine)
		if sent.stored != nil {
			file.Over = sent.stored.Version
		}
	}
	trace("mergebase", lp)
	data, err := json.Marshal(file)
	if err == nil {
		err = writeAtomic(s.mergeBasePath(lp), data, 0o600)
	}
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "base of %s: %v", lp, err)
	}
	return nil
}

// firstBase is the base of a file that the merge did not meet before. A record of a version that only sent says what this
// disk had sent last, and while that is stored it is the base. Without one, or with another computer's version over it,
// both sides meet for the first time. same: the file is as its record has it.
func (s *Sync) firstBase(ctx context.Context, lp string, rec *fileRec, same bool, form func() ([]byte, error)) (setupmerge.Base, error) {
	if rec == nil || rec.Own != "" || rec.Version == 0 {
		return setupmerge.Base{}, nil
	}
	e, stored := s.remote[lp]
	if stored && e.Version > rec.Version && e.DeviceID != s.id {
		return setupmerge.Base{}, nil // a version that only sent never saw what another computer stored
	}
	if !stored || e.Version != rec.Version {
		var err error
		if e, err = s.deps.Storage.EntryAt(ctx, s.ns, lp, rec.Version); contract.IsCode(err, contract.CodeNotFound) {
			return setupmerge.Base{}, nil
		} else if err != nil {
			return setupmerge.Base{}, err
		}
	}
	if e.Kind != contract.EntryFile {
		return setupmerge.Base{}, nil
	}
	text, err := s.download(ctx, e)
	if err != nil {
		return setupmerge.Base{}, err
	}
	b := setupmerge.Base{Disk: text, Stored: text}
	if same {
		b.Disk, err = form()
	}
	return b, err
}

// mergeStep is what one look at a merged file found.
type mergeStep struct {
	lp, dp  string
	spec    setupmerge.Spec
	tok     contract.Tokenizer
	info    fs.FileInfo       // of the file that was read; nil: there is none
	file    []byte            // it, tokenized; nil: there is none
	keys    map[string]string // the values of it that stand in file as placeholders, by placeholder
	base    setupmerge.Base
	mine    []byte // the shared form of it
	merged  []byte
	next    []byte // what the file has to be
	clashes []setupmerge.Clash
	send    bool // merged is not the stored one
	broken  bool // the file cannot be read as what it is: it is not written
	old     bool // it is the copy that a program had from before the last write
	reset   bool // a program made it again
	stored  *contract.Entry
	from    string // the computer that stored the version merged with
}

// lasting reports whether a file that says that it has no rules says so for fileSyncDebounceMs: an editor empties a file
// before it writes it.
func (s *Sync) lasting(lp string) bool {
	now := s.clock.Now()
	since, known := s.noRules[lp]
	if !known {
		s.noRules[lp] = now
	}
	return known && now.Sub(since) >= contract.FileSyncDebounceMs*time.Millisecond
}

// lookAt reads the file of lp here and merges it with the stored one. nil: there is nothing to do. write: this computer
// takes what the others changed; else only a change over its own version goes on.
func (s *Sync) lookAt(ctx context.Context, lp string, write bool) (*mergeStep, []contract.Redaction, error) {
	m, rec, t := s.setupMerger(), s.st.Files[lp], &s.merge
	st := &mergeStep{lp: lp, dp: s.placeShared(lp), spec: *s.mergeSpec(lp)}
	if st.dp == "" {
		return nil, nil, nil
	}
	if stays, _ := m.SetupHere(lp, st.dp); stays {
		note(&t.left, lp, "")
		return nil, nil, nil
	}
	delete(t.left, lp)
	if e, ok := s.remote[lp]; ok && isContent(e) {
		if e.Kind != contract.EntryFile || !write && !s.ownConfig(e) {
			return nil, s.st.Redact[lp], nil
		}
		st.stored, st.from = &e, e.DeviceName
	}
	info, err := s.devLstat(st.dp)
	switch {
	case unsafePath(err), err == nil && !info.Mode().IsRegular():
		return nil, nil, nil
	case err == nil:
		st.info = info
	case !errors.Is(err, fs.ErrNotExist):
		return nil, s.st.Redact[lp], contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	same := st.info != nil && rec != nil && rec.Own == "" && sameStat(info, rec, st.dp)
	version := int64(0)
	if st.stored != nil {
		version = st.stored.Version
	}
	if same {
		s.cfgHeld = s.cfgHeld || inConfigDir(lp)
		if rec.Met && rec.Version == version && s.rewritten[lp] && !t.pending[lp] {
			delete(s.noRules, lp)
			return nil, s.st.Redact[lp], nil
		}
	}
	red, unread := s.readMerged(st)
	if unread != nil && !contract.IsCode(unread, contract.CodeInvalidRequest) {
		return nil, s.st.Redact[lp], unread
	}
	anew := rec != nil && rec.DevicePath == "" && st.info != nil // there again in an emptied folder (evict)
	switch {
	case rec != nil && rec.Met:
		if st.base, err = s.readMergeBase(ctx, lp, st.stored); anew && !setupmerge.Edited(st.file, st.base, st.spec) {
			st.base = setupmerge.Base{} // it meets the stored one for the first time
		}
	case !anew:
		st.base, err = s.firstBase(ctx, lp, rec, same && unread == nil, func() ([]byte, error) {
			return setupmerge.Shared(st.file, setupmerge.Base{}, st.spec)
		})
	}
	if err != nil {
		return nil, red, err
	}
	if unread == nil {
		unread = s.findMine(st, rec)
	}
	if errors.Is(unread, errNotYet) {
		return nil, red, nil
	}
	if unread != nil {
		// No JSON: what allows goes all the same when that lasts (D-906), and the file stays as it is. What is stored may
		// be another computer's too, and a comma too many here takes nothing from it.
		if !s.joins(lp) || len(st.base.Disk) == 0 || t.others || !s.lasting(lp) {
			return nil, red, unread
		}
		if st.mine, err = s.adapter.(ConfigMerger).WithoutRules(lp, st.base.Disk, true); err != nil {
			return nil, red, unread
		}
		st.broken = true
	}
	if err := s.mayGo(lp, st.mine); err != nil {
		return nil, red, err
	}
	var stored, theirs []byte
	if st.stored != nil {
		if stored, err = s.storedText(ctx, *st.stored); err != nil {
			return nil, red, err
		}
		if theirs, err = m.CleanSetup(lp, stored, s.spaceIDs()); err != nil {
			return nil, red, err
		}
		if st.spec.Text {
			theirs = s.withoutKeys(theirs)
		}
		if t.again[lp] == version && version > 0 {
			theirs = st.base.Stored // an old computer put its old copy there
		}
	}
	if st.merged, st.clashes, err = setupmerge.Merge(st.base, st.mine, theirs, st.spec); err != nil {
		return nil, red, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", lp, err)
	}
	if st.merged == nil {
		return nil, red, unread
	}
	st.send = st.stored == nil && (st.spec.Text || strings.HasPrefix(lp, "config/plugins/") || !emptyJSON.Match(st.merged) || hasPermissions(st.merged)) ||
		st.stored != nil && !bytes.Equal(st.merged, stored)
	if st.stored == nil && !st.send {
		return nil, red, unread
	}
	if st.send && t.refused[lp] == refusal(st.merged, version) {
		return nil, red, unread
	}
	file := st.next // findMine put the values of the base back into it
	if st.broken || !write {
		st.next = st.file
	} else if st.next, err = setupmerge.WriteBack(file, st.merged, st.spec); err != nil {
		return nil, red, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", lp, err)
	}
	return st, red, unread
}

// refusal names a change that the router refused.
func refusal(merged []byte, version int64) string {
	return fmt.Sprintf("%s@%d", contract.SHA256Hex(merged), version)
}

// readMerged reads the file of st, tokenized. invalid_request: it is no JSON.
func (s *Sync) readMerged(st *mergeStep) ([]contract.Redaction, error) {
	tok, err := NewTokenizer(s.setupMerger().SetupProfile(st.lp, s.tok.Profile()))
	if err != nil {
		return nil, err
	}
	st.tok = tok
	if st.info == nil {
		return nil, nil
	}
	raw, err := s.devReadFile(st.dp)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "%s: %v", st.lp, err)
	}
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	if st.file = []byte{}; !st.spec.Text && len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil // a write that was cut leaves it so: it has no value, like a missing one
	}
	_, red, err := s.adapter.Sanitize(st.lp, raw)
	if err != nil {
		return nil, err
	}
	s.st.Redact[st.lp] = red
	st.file = raw
	if st.spec.Text {
		st.file = s.withoutKeys(raw)
		st.keys = keysIn(string(raw), string(st.file))
	}
	if tokenizedPath(st.lp) {
		if st.file, err = tok.TokenizeFile(st.lp, raw); err != nil {
			return red, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", st.lp, err)
		}
		if _, places, err := s.setupMerger().SetupKeys(st.lp, st.file, s.setupSpaces(st.lp), s.ownValue); err == nil {
			red = withPlaces(red, places)
			s.st.Redact[st.lp] = red
		}
	}
	if st.file == nil {
		st.file = []byte{}
	}
	return red, nil
}

// errNotYet: whether a file was emptied or is being written shows later.
var errNotYet = errors.New("a setup file without what it had")

// findMine finds the shared form of the file of st, and the file that the merged version is written into. A file that a
// program made again, or that is gone, is no change: it is filled from the base (state.md §13.7). The rules that allow
// something come back only when the whole folder or the disk lost the file.
func (s *Sync) findMine(st *mergeStep, rec *fileRec) (err error) {
	st.next = st.file
	if w := s.merge.wrote[st.lp]; w != nil && st.info != nil && s.clock.Now().Sub(w.at) < contract.SetupOldCopyMs*time.Millisecond && w.n < contract.SetupMergeRetriesMax {
		if form, err := setupmerge.Shared(st.file, setupmerge.Base{}, st.spec); err == nil && bytes.Equal(form, w.before) && !bytes.Equal(form, st.base.Disk) {
			st.mine, st.old = st.base.Disk, true
			return nil
		}
	}
	disk := st.base.Disk
	if st.reset, err = st.refill(disk); err != nil {
		return err
	}
	if !st.reset {
		delete(s.noRules, st.lp)
	} else if rec == nil || rec.DevicePath != "" && (st.info != nil || !s.lost(st.lp, rec)) {
		if !s.lasting(st.lp) {
			return errNotYet
		}
		if s.joins(st.lp) {
			if disk, err = s.adapter.(ConfigMerger).WithoutRules(st.lp, disk, true); err != nil {
				return err
			}
			if _, err := st.refill(disk); err != nil {
				return err
			}
		}
	}
	if st.next == nil && st.reset {
		st.mine = disk
		return nil
	}
	if st.mine, err = setupmerge.Shared(st.next, setupmerge.Base{Disk: disk, Stored: st.base.Stored}, st.spec); err != nil {
		return contract.Errorf(contract.CodeInvalidRequest, "%s: %v", st.lp, err)
	}
	return nil
}

// refill makes next the file with the values of disk that it lost when a program made it again; again: it did.
func (st *mergeStep) refill(disk []byte) (again bool, err error) {
	st.next = st.file
	if st.spec.Text {
		if again = st.info == nil && disk != nil; again {
			st.next = disk
		}
		return again, nil
	}
	filled, places, err := setupmerge.Refill(st.file, setupmerge.Base{Disk: disk, Stored: st.base.Stored}, st.spec)
	if err != nil {
		return false, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", st.lp, err)
	}
	if len(places) > 0 {
		st.next = filled
	}
	return len(places) > 0, nil
}

// mayGo is the last look at a shared form before it leaves this computer: an error when a value in it should stay.
func (s *Sync) mayGo(lp string, form []byte) error {
	clean, err := s.setupMerger().CleanSetup(lp, form, s.spaceIDs())
	if err != nil {
		return err
	}
	own := false
	if spans, json := scanJSON(form); json {
		for _, sp := range spans { // decoded: a quote in a value stands there as two characters
			own = own || s.ownValue(decodeJSONString(form[sp.start:sp.end], sp.escaped))
		}
	} else {
		own = s.ownValue(string(form))
	}
	if own || !bytes.Equal(clean, form) {
		return contract.Errorf(contract.CodeInternal, "%s has a value that stays on this computer: nothing of it is sent", lp)
	}
	return nil
}

// withPlaces is red with the places that it does not name yet. The two write the folder of a project in different ways.
func withPlaces(red, places []contract.Redaction) []contract.Redaction {
	place := func(p string) string { return p[max(0, strings.Index(p, "/mcpServers/")):] }
	for _, r := range places {
		if !slices.ContainsFunc(red, func(o contract.Redaction) bool { return o.File == r.File && place(o.KeyPath) == place(r.KeyPath) }) {
			red = append(red, r)
		}
	}
	return red
}

// withoutKeys is a text of the setup as others may have it: a placeholder stands for each value of this computer's .env
// files, and for what has the form of a key (state.md §13.7). One that is there already is text like any other.
func (s *Sync) withoutKeys(text []byte) []byte {
	t := string(text)
	if r, ok := s.tok.(SecretRedactor); ok {
		t = r.RedactOwnSecrets(t)
	}
	if t, _ = ReplaceKeysText(t); t == string(text) {
		return text
	}
	return []byte(t)
}

// hasKey reports whether a key stands in text, the file of the setup at lp. A plugin is what anybody can get, with keys
// that are examples: there only a value of this computer's .env files counts.
func (s *Sync) hasKey(lp string, text []byte) bool {
	if r, ok := s.tok.(SecretRedactor); ok && strings.HasPrefix(lp, "config/plugins/") {
		return r.RedactOwnSecrets(string(text)) != string(text)
	}
	return !bytes.Equal(s.withoutKeys(text), text)
}

// keysIn are the values that stand in text where clean, the same text withoutKeys, has their placeholders.
func keysIn(text, clean string) map[string]string {
	keys := map[string]string{}
	for {
		i := strings.Index(clean, secretTokenPre)
		if i < 0 || len(clean) < i+secretTokenLen || len(text) < i {
			return keys
		}
		token := clean[i : i+secretTokenLen]
		text, clean = text[i:], clean[i+secretTokenLen:]
		if rest, same := strings.CutPrefix(text, token); same {
			text = rest
			continue
		}
		n := valueOf(token, clean, text)
		if n < 0 {
			return keys
		}
		keys[token], text = text[:n], text[n:]
	}
}

var secretToken = regexp.MustCompile(regexp.QuoteMeta(secretTokenPre) + `[0-9a-f]{8}@@`)

// withKeys is form, a text of the setup, for this computer's own file: with keys, its values, and with those of its .env
// files. The placeholder of a value that only another computer has stays.
func (s *Sync) withKeys(form []byte, keys map[string]string) []byte {
	return secretToken.ReplaceAllFunc(form, func(token []byte) []byte {
		if v, ok := keys[string(token)]; ok {
			return []byte(v)
		}
		return []byte(s.tok.DetokenizeString(string(token)))
	})
}

// mergeFiles looks at every merged file, commits the ones that changed here, and then writes the ones that the others
// changed (state.md §13.7, "The steps"). A commit that lost to another computer's is made again from what that one stored.
func (s *Sync) mergeFiles(ctx context.Context) (map[string]joinedFile, error) {
	found, write := map[string]joinedFile{}, s.merge.on
	if s.away() {
		return found, nil
	}
	if s.emptied || s.wiped() {
		if err := s.evict(); err != nil {
			return found, err
		}
	}
	now := s.clock.Now()
	for try := 0; ; try++ {
		var steps []*mergeStep
		var puts []put
		for _, lp := range s.mergedPaths() {
			st, red, err := s.lookAt(ctx, lp, write)
			found[lp] = joinedFile{red: red, err: err}
			if st == nil {
				continue
			}
			if !st.send {
				steps = append(steps, st)
				continue
			}
			if now.Before(s.cfgDue) || now.Before(s.joinHold.until) {
				if err == nil {
					found[lp] = joinedFile{red: red, err: s.joinHold.err}
				}
				continue // committed first, then written
			}
			if err := s.keepMergeBase(lp, st.base, st); err != nil {
				found[lp] = joinedFile{red: red, err: err}
				continue
			}
			steps, puts = append(steps, st), append(puts, s.mergedPut(st))
		}
		var err error
		if len(puts) > 0 {
			s.tryNow() // a rule that was taken back does not wait until the router may have room again (noteRoom)
			err = s.commitMerged(ctx, puts)
			if contract.IsCode(err, contract.CodeConflict) && try < contract.SetupMergeRetriesMax {
				if err = s.pull(ctx, true); err == nil {
					continue
				}
			}
			s.joinHold.end(ctx, now, err)
			if err == nil {
				s.spendCommit(now)
			}
		}
		errs := []error{err}
		for _, st := range steps {
			if !st.send || s.committed(st) {
				errs = append(errs, s.settle(ctx, st))
			}
		}
		return found, errors.Join(errs...)
	}
}

// mergedPut is the put of the merged version of st.
func (s *Sync) mergedPut(st *mergeStep) put {
	base := contract.BaseAbsent()
	if st.stored != nil {
		base = contract.BaseVersion(st.stored.Version)
	}
	mtime := s.clock.Now().UnixMilli()
	if st.info != nil {
		mtime = st.info.ModTime().UnixMilli()
	}
	c := memContent(st.merged)
	return put{change: putContent(st.lp, base, c, mtime), content: c, done: func(e *contract.Entry) { st.stored = e }}
}

// commitMerged commits puts together, or one by one when the router refuses them: a refused one is not sent again until it
// or the stored version changes, and holds back no other.
func (s *Sync) commitMerged(ctx context.Context, puts []put) error {
	auto := true
	err := s.commit(ctx, puts, nil, &contract.CommitOptions{AutoParents: &auto}, setupMessage)
	switch code := contract.CodeOf(err); code {
	case contract.CodeParentNotDir, contract.CodeInvalidPath, contract.CodeInvalidAgentPath, contract.CodeNeverSyncedPath,
		contract.CodeInvalidRequest:
		if len(puts) > 1 {
			var errs []error
			for _, p := range puts {
				errs = append(errs, s.commitMerged(ctx, []put{p}))
			}
			return errors.Join(errs...)
		}
		lp, version := puts[0].change.Path, int64(0)
		if v := puts[0].change.Base.Version; v != nil {
			version = *v
		}
		note(&s.merge.refused, lp, refusal(puts[0].content.data, version))
		s.logf().Warn("the router refused a merged setup file", "path", lp, "code", string(code))
		return nil
	}
	return err
}

// committed reports whether the merged version of st is the stored one now.
func (s *Sync) committed(st *mergeStep) bool {
	e, ok := s.remote[st.lp]
	return ok && st.stored != nil && e.Version == st.stored.Version && e.ContentID == memContent(st.merged).contentID()
}

// settle does what follows once the merged version of st is stored: the base, a copy after a clash, and the file.
func (s *Sync) settle(ctx context.Context, st *mergeStep) error {
	lp, t := st.lp, &s.merge
	delete(t.again, lp)
	delete(t.refused, lp)
	record := func(info fs.FileInfo) {
		rec := &fileRec{DevicePath: st.dp, Version: st.stored.Version, ContentID: st.stored.ContentID, Met: true}
		switch {
		case st.broken:
			rec.LocalSize = noAllowsHere
		case info == nil:
			rec.LocalSize = noRulesHere
		default:
			rec.LocalSize, rec.LocalMtime = info.Size(), info.ModTime().UnixNano()
			rec.LocalCtime = lfsync.Ctime(info)
		}
		s.st.Files[lp] = rec
	}
	if st.send || len(st.clashes) > 0 {
		if len(st.clashes) > 0 && st.info != nil {
			if err := s.keep(lp, st.dp, st.info, st.from, false); err != nil {
				return err
			}
			s.noteClash(lp, st.from, places(st.clashes))
		}
		// What a person types before the file is written is measured against his own words.
		if err := s.keepMergeBase(lp, setupmerge.Base{Disk: st.mine, Stored: st.mine}, nil); err != nil {
			return err
		}
		note(&t.pending, lp, true)
		record(st.info)
	}
	if st.broken {
		return nil
	}
	if !t.on { // what the others changed waits
		if bytes.Equal(st.merged, st.mine) || bytes.Equal(st.mine, st.base.Disk) && bytes.Equal(st.merged, st.base.Stored) {
			delete(t.pending, lp)
			record(st.info)
			s.rewritten[lp] = true
		}
		return nil
	}
	if st.reset {
		s.logf().Info("a setup file that was made again has what it had; lunafold back --undo takes that back", "path", lp)
	}
	info := st.info
	// Where no value is stored, no JSON file is made: its program could not read an empty one.
	if none := !st.spec.Text && len(bytes.TrimSpace(st.next)) == 0; !none && (!bytes.Equal(st.next, st.file) || st.info == nil) {
		h := t.failed[lp]
		if s.setupMerger().SetupHeld(lp) || h != nil && s.clock.Now().Before(h.until) {
			note(&t.pending, lp, true)
			return nil
		}
		var err error
		if info, err = s.writeMerged(st); err != nil || info == nil {
			note(&t.pending, lp, true)
			if h == nil {
				h = &hold{}
				note(&t.failed, lp, h)
			}
			h.end(ctx, s.clock.Now(), err)
			return err
		}
		delete(t.failed, lp)
	}
	disk, err := setupmerge.Shared(st.next, setupmerge.Base{}, st.spec)
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	if next := (setupmerge.Base{Disk: disk, Stored: st.merged}); st.send || len(st.clashes) > 0 || !bytes.Equal(next.Disk, st.base.Disk) ||
		!bytes.Equal(next.Stored, st.base.Stored) || s.st.Files[lp] == nil || !s.st.Files[lp].Met {
		if err := s.keepMergeBase(lp, next, nil); err != nil {
			return err
		}
	}
	record(info)
	delete(t.pending, lp)
	s.rewritten[lp] = true
	return nil
}

// writeMerged writes the merged version over the file of st, after a copy of that one. nil: the file changed since it was
// read, and the next pass merges again.
func (s *Sync) writeMerged(st *mergeStep) (fs.FileInfo, error) {
	data := st.next
	if st.spec.Text {
		data = s.withKeys(data, st.keys)
	}
	if tokenizedPath(st.lp) {
		var err error
		if data, err = st.tok.DetokenizeFile(st.lp, data); err != nil {
			return nil, err
		}
	}
	if st.info != nil {
		if err := s.keep(st.lp, st.dp, st.info, st.from, false); err != nil {
			return nil, err
		}
	}
	if !s.asRead(st.dp, st.info) {
		return nil, nil
	}
	trace("mergewrite", st.lp)
	ok := false
	err := s.writeOnDevice(st.dp, func(d *lfsync.ConfinedDir, rel string) (err error) {
		ok, err = d.WriteFileOver(rel, data, false, st.info)
		return err
	})
	if err != nil {
		return nil, materializeErr(st.dp, err)
	}
	if !ok {
		return nil, nil
	}
	info, err := s.devLstat(st.dp)
	if err != nil {
		return nil, materializeErr(st.dp, err)
	}
	if s.setupMerger().SetupWriter(st.lp) && st.info != nil {
		w := &wroteNote{at: s.clock.Now()}
		w.before, _ = setupmerge.Shared(st.file, setupmerge.Base{}, st.spec)
		if last := s.merge.wrote[st.lp]; st.old && last != nil {
			w.n, w.before = last.n+1, last.before
		}
		note(&s.merge.wrote, st.lp, w)
	}
	return info, nil
}

// asRead reports whether the file at dp is still the one with info (nil: there was none).
func (s *Sync) asRead(dp string, info fs.FileInfo) bool {
	now, err := s.devLstat(dp)
	if info == nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return err == nil && now.Size() == info.Size() && now.ModTime().Equal(info.ModTime())
}

// places are where the clashes are: key paths, or lines.
func places(clashes []setupmerge.Clash) []string {
	var out []string
	for _, c := range clashes {
		switch {
		case c.Path != "":
			out = append(out, c.Path)
		case c.From > 0:
			out = append(out, fmt.Sprintf("lines %d to %d", c.From, c.To))
		}
	}
	return out
}

// away reports that the config dir is not there though this computer had one: it has it elsewhere for a while, and nothing
// is made in its place (state.md §13.1).
func (s *Sync) away() bool {
	_, err := s.configDir()
	return err != nil && s.st.ConfigDir != ""
}

// keep copies the file at dp before another computer's version, from, replaces or removes it (D-876). A file that has a
// copy as it is gets no second one.
func (s *Sync) keep(lp, dp string, info fs.FileInfo, from string, removed bool) error {
	t, now := &s.merge, s.clock.Now()
	id := fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
	if t.kept[lp] == id && !removed {
		return nil
	}
	set := t.sets[from]
	if set == nil || now.Sub(set.At) >= time.Minute || slices.ContainsFunc(set.Items, func(i kept.Item) bool { return i.LogicalPath == lp }) {
		set = s.keptStore().Begin(s.adapter.Kind(), from)
		note(&t.sets, from, set)
	}
	if err := s.keptStore().Keep(set, lp, dp, removed); err != nil {
		return contract.Errorf(contract.CodeInternal, "a copy of %s before it is replaced: %v", lp, err)
	}
	note(&t.kept, lp, id)
	return nil
}

func (s *Sync) keptStore() *kept.Store {
	return kept.New(filepath.Join(filepath.Dir(s.deps.StateDir), "kept"), s.clock)
}
