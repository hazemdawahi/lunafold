package agentstate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The shared class syncs both ways with CAS and conflict copies; the config class goes from the
// laptops to the cloud: each laptop uploads its own changes, sanitized (config_upload.go), the machine
// materializes the class and merges settings.json and claude.json into its own copies (state.md §8,
// §13.1, §13.7, §14).

const redactionsLP = "config/redactions.json"

// emptyJSON is a JSON text without a value: keys, and empty objects and lists.
var emptyJSON = regexp.MustCompile(`^(?:[\s{}\[\],]|"(?:[^"\\]|\\.)*"\s*:)*$`)

// hasPermissions: a settings file that still has the key says that its last rule was taken back (state.md §13.7, D-906).
func hasPermissions(data []byte) bool {
	var f map[string]json.RawMessage
	return json.Unmarshal(data, &f) == nil && f["permissions"] != nil
}

// generatedPaths are config-class files without a device path that only their generator writes.
var generatedPaths = map[string]bool{redactionsLP: true, skippedLP: true, "tooling/manifest.json": true}

func sharedPath(lp string) bool {
	for _, p := range []string{"memory/", "agent-memory/", "plans/", "tasks/", "history/"} {
		if strings.HasPrefix(lp, p) {
			return true
		}
	}
	return false
}

// sharedDeletes: only memory/** and agent-memory/** deletes propagate (state.md §13.1).
func sharedDeletes(lp string) bool {
	return strings.HasPrefix(lp, "memory/") || strings.HasPrefix(lp, "agent-memory/")
}

func configPath(lp string) bool {
	return strings.HasPrefix(lp, "config/") || strings.HasPrefix(lp, "tooling/")
}

func isContent(e contract.Entry) bool {
	return e.Kind == contract.EntryFile || e.Kind == contract.EntrySymlink
}

func sameStat(info fs.FileInfo, rec *fileRec, dp string) bool {
	return rec != nil && rec.DevicePath == dp && rec.LocalSize == info.Size() && rec.LocalMtime == info.ModTime().UnixNano()
}

// syncSharedAndConfig runs the shared class both ways and the config class in this role's direction.
// While a config pass runs with the lock released the config class is skipped (one at a time,
// state.md §13.6), but for what the machine joins (applyJoined); with first the machine copies at most
// the first group of it. Until the stored index was read it does nothing: what is not known to be
// stored is not gone. Nor before the welcome: the state can be another device's (anothers).
func (s *Sync) syncSharedAndConfig(ctx context.Context, first bool) error {
	if id := s.lastWelcome().DeviceID; !s.indexed || s.deps.Router != nil && (id == "" || s.st.Device != id) {
		s.partly = s.indexed // an agent that nobody uses here has no index, and nothing to look at
		return nil
	}
	if !s.heard() {
		return errUnheard
	}
	s.lookAgain()
	files, err := s.adapter.SharedAndConfigMap(ctx, s.spaces())
	if err != nil || len(files) == 0 && s.onNews() {
		return err // an agent whose own setup stays on its device: only its records sync (agent-profiles.md §3)
	}
	var shared, config []contract.StateFile
	for _, f := range files {
		switch f.Class {
		case contract.ClassShared:
			shared = append(shared, f)
		case contract.ClassConfig:
			config = append(config, f)
		}
	}
	var errs []error
	if err := s.syncShared(ctx, shared); err != nil {
		errs = append(errs, err)
	}
	switch {
	case s.cfgBusy && first && s.deps.Role == contract.DeviceMachine:
		err = s.applyJoined(ctx)
	case s.cfgBusy:
		s.partly, err = true, nil
	case s.deps.Role == contract.DeviceLaptop:
		err = s.syncSetup(ctx, config, first)
	default:
		err = s.applyConfig(ctx, first)
	}
	if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// syncShared commits local changes (CAS on the last synced version; a lost race becomes a conflict
// copy) and then applies remote changes, deletes only for memory/** and agent-memory/**. A computer without its
// config dir has it elsewhere for a while: nothing in it changed, and nothing is made in its place.
func (s *Sync) syncShared(ctx context.Context, local []contract.StateFile) error {
	homes := s.homes()
	if _, err := s.configDir(); err != nil && len(homes) > 0 && s.deps.Role == contract.DeviceLaptop {
		return nil
	}
	s.forgetReplaced(homes)
	defer s.noteHomes()
	look := foldersOf(s.tok.Profile())
	byLP := map[string]contract.StateFile{}
	var puts []put
	for _, f := range local {
		if f.DevicePath == "" || look.sharedState(f.LogicalPath) != contract.KeepNone {
			continue
		}
		byLP[f.LogicalPath] = f
		delete(s.cfgGone, f.LogicalPath)
		s.seen[f.LogicalPath] = true
		rec := s.st.Files[f.LogicalPath]
		base := contract.BaseAbsent()
		if e, has := s.remote[f.LogicalPath]; has && rec != nil && rec.Version > 0 && isContent(e) {
			base = contract.BaseVersion(rec.Version)
		}
		if p, _, err := s.filePut(f, base); err == nil && p != nil {
			puts = append(puts, *p)
		}
	}
	for lp, rec := range s.st.Files {
		if !sharedPath(lp) || rec.DevicePath == "" {
			continue
		}
		if _, listed := byLP[lp]; listed {
			continue
		}
		if _, err := s.devLstat(rec.DevicePath); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		e, has := s.remote[lp]
		switch st := look.sharedState(lp); {
		case st == contract.KeepKept:
			delete(s.st.Files, lp) // deleted here while it stays here: no router hears of it, also not later
		case st == contract.KeepStopping:
		case !has || e.ContentID != rec.ContentID:
			// the remote changed or is gone: the remote state wins below
		case s.deps.Role == contract.DeviceMachine && !s.seen[lp]:
			// Lost with the machine's trees (a re-created container, a start that could not mount
			// them) while the record stayed, not deleted by an agent of this start: the record is
			// forgotten and the file materialized again below (state.md §13.6).
			delete(s.st.Files, lp)
		case sharedDeletes(lp):
			deleted, lost := true, false
			if s.deps.Role == contract.DeviceLaptop {
				if !s.gone(lp) {
					continue // it cannot be looked at
				}
				deleted, lost = s.deletedHere(lp, rec)
			}
			switch {
			case lost, deleted && homes[sharedHome(lp, rec.DevicePath)] == "":
				delete(s.st.Files, lp) // nobody deleted the memory: it is materialized again below
			case deleted:
				puts = append(puts, put{change: contract.Delete(lp, contract.BaseVersion(e.Version), false),
					done: func(*contract.Entry) { delete(s.st.Files, lp); delete(s.remote, lp) }})
			}
		default:
			rec.DevicePath = "" // a local eviction (cleanup sweep): never committed, not re-materialized
		}
	}
	var errs []error
	copied := map[string]bool{}
	if err := s.commitShared(ctx, puts, copied); err != nil {
		errs = append(errs, err)
	}
	if len(copied) > 0 {
		if err := s.pull(ctx, true); err != nil {
			errs = append(errs, err)
		}
	}
	if err := s.applyShared(ctx, byLP, copied, look); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// sharedHome is the folder that the shared file lp at dp goes with: the project's own for its memory, else the one of its kind.
func sharedHome(lp, dp string) string {
	n := strings.Count(lp, "/")
	if strings.HasPrefix(lp, "memory/") {
		n-- // memory/<space>/<project>/<file> is memory/<file> in the project's folder
	}
	for range n {
		dp = filepath.Dir(dp)
	}
	return dp
}

// homes are the folders of the recorded shared files with their identities, "" for one that is not there or cannot be looked at.
func (s *Sync) homes() map[string]string {
	out := map[string]string{}
	for lp, rec := range s.st.Files {
		if !sharedPath(lp) || rec.DevicePath == "" {
			continue
		}
		dir := sharedHome(lp, rec.DevicePath)
		if _, looked := out[dir]; !looked {
			out[dir], _ = s.identity(dir)
		}
	}
	return out
}

// forgetReplaced forgets the records of the shared files in a folder that is another one than they were made in: put back,
// or made again after somebody took it away. What lies there did not grow out of the recorded file, so it never replaces the
// stored one (its base is absent), and what is stored comes back there (state.md §13.1).
func (s *Sync) forgetReplaced(homes map[string]string) {
	for lp, rec := range s.st.Files {
		if !sharedPath(lp) || rec.DevicePath == "" {
			continue
		}
		dir := sharedHome(lp, rec.DevicePath)
		if was, now := s.st.Homes[dir], homes[dir]; was != "" && now != "" && !lfsync.SameTree(was, now, s.statePath()) {
			delete(s.st.Files, lp)
		}
	}
}

// noteHomes records the folders that the records are about now. One that is away stays as it was.
func (s *Sync) noteHomes() {
	homes := s.homes()
	for dir, id := range homes {
		if id == "" {
			homes[dir] = s.st.Homes[dir]
		}
	}
	s.st.Homes = homes
}

// inConfigDir reports whether lp is a file of the config dir: ~/.claude.json is not always in it.
func inConfigDir(lp string) bool {
	return strings.HasPrefix(lp, "config/") && lp != "config/claude.json"
}

// commitShared commits puts in one batch; on a conflict it retries them one by one and turns each
// lost race into a conflict copy (recorded in copied).
func (s *Sync) commitShared(ctx context.Context, puts []put, copied map[string]bool) error {
	auto := true
	opts := &contract.CommitOptions{AutoParents: &auto}
	err := s.commit(ctx, puts, nil, opts, "")
	if !contract.IsCode(err, contract.CodeConflict) {
		return err
	}
	var errs []error
	for _, p := range puts {
		err := s.commit(ctx, []put{p}, nil, opts, "")
		if !contract.IsCode(err, contract.CodeConflict) {
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if p.change.Op != contract.OpPut {
			continue // a delete that lost: the remote version is materialized instead
		}
		if err := s.conflictCopy(ctx, p); err != nil {
			errs = append(errs, err)
			continue
		}
		copied[p.change.Path] = true
	}
	return errors.Join(errs...)
}

// applyShared applies remote shared deletes, then materializes remote changes (a delete and a put
// below it in one commit: the put never meets the deleted symlink). A local file changed since its
// record is committed as a conflict copy before it is replaced (CR-12).
func (s *Sync) applyShared(ctx context.Context, byLP map[string]contract.StateFile, copied map[string]bool, look *folders) error {
	var errs []error
	for lp, rec := range s.st.Files {
		if !sharedDeletes(lp) || rec.DevicePath == "" || rec.Version == 0 || look.sharedState(lp) == contract.KeepKept {
			continue
		}
		if e, ok := s.remote[lp]; ok && isContent(e) {
			continue // a file or symlink that became a directory is deleted here first
		}
		info, err := s.devLstat(rec.DevicePath)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			delete(s.st.Files, lp)
		case err == nil && sameStat(info, rec, rec.DevicePath):
			if err := s.devRemove(rec.DevicePath); err != nil {
				if !unsafePath(err) {
					errs = append(errs, contract.Errorf(contract.CodeInternal, "delete %s: %v", rec.DevicePath, err))
				}
				continue
			}
			delete(s.st.Files, lp)
		case unsafePath(err):
		default:
			rec.Version = 0 // changed locally: committed again with base absent (CR-12)
		}
	}
	var changed []contract.Entry
	var dps []string
	held := s.held() != nil
	// A file that may not go up is not replaced either while it has something of its own: no copy of it could go to conflicts/.
	own := func(lp string) bool {
		_, listed := byLP[lp]
		return !listed && (strings.HasPrefix(lp, "plans/") || strings.HasPrefix(lp, "tasks/") || look.sharedState(lp) != contract.KeepNone)
	}
	for _, lp := range sortedRemote(s.remote, sharedPath) {
		e := s.remote[lp]
		if !isContent(e) || look.sharedState(lp) == contract.KeepKept {
			continue
		}
		rec := s.st.Files[lp]
		if rec != nil && rec.ContentID == e.ContentID {
			continue
		}
		dp := ""
		if f, ok := byLP[lp]; ok {
			dp = f.DevicePath
		} else if rec != nil && rec.DevicePath != "" {
			dp = rec.DevicePath
		} else {
			dp = s.placeShared(lp)
		}
		if dp == "" {
			continue
		}
		info, err := s.devLstat(dp)
		if unsafePath(err) {
			continue // refused, such as a name that Windows cannot hold: nothing is fetched for it
		}
		if (held || own(lp)) && err == nil && !copied[lp] && !sameStat(info, rec, dp) {
			continue // its conflict copy finds no room now: the stored version is not fetched before that
		}
		changed, dps = append(changed, e), append(dps, dp)
	}
	// the small files come in groups (state.md §13.6); the lock stays held
	_ = s.withBlobs(ctx, changed, func(int) bool { return true }, func(i int) error {
		e, dp := changed[i], dps[i]
		lp := e.Path
		rec := s.st.Files[lp]
		info, err := s.devLstat(dp)
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !unsafePath(err) {
			errs = append(errs, err) // nobody can tell what is there: the next pass looks again
			return nil
		}
		if err == nil && !copied[lp] && !sameStat(info, rec, dp) {
			if own(lp) {
				return nil
			}
			f := contract.StateFile{LogicalPath: lp, DevicePath: dp, Class: contract.ClassShared}
			p, _, err := s.filePut(f, contract.BaseAbsent())
			if err != nil {
				errs = append(errs, err)
				return nil
			}
			if p != nil {
				if err := s.conflictCopy(ctx, *p); err != nil {
					errs = append(errs, err)
					return nil
				}
			}
		}
		if err := s.materializeFile(ctx, e, dp); err != nil {
			errs = append(errs, err)
		} else {
			s.seen[lp] = true
		}
		return nil
	})
	return errors.Join(errs...)
}

func sortedRemote(remote map[string]contract.Entry, keep func(string) bool) []string {
	var out []string
	for lp := range remote {
		if keep(lp) {
			out = append(out, lp)
		}
	}
	sort.Strings(out)
	return out
}

// conflictCopy commits p's content to the conflict name of its path with base absent and
// conflictOf (state.md §8).
func (s *Sync) conflictCopy(ctx context.Context, p put) error {
	now := s.clock.Now()
	ch := p.change
	ch.Path = s.conflictName(p.change.Path)
	ch.Base = contract.BaseAbsent()
	ch.ConflictOf = &contract.ConflictOf{Path: p.change.Path, DeviceName: s.deviceName(), At: now.UnixMilli()}
	auto := true
	return s.commit(ctx, []put{{change: ch, content: p.content}}, nil, &contract.CommitOptions{AutoParents: &auto},
		"conflict copy")
}

// deviceName is the name in the router's welcome, else the last one this process saw: a device
// that lost its socket (a lease lost at a 4409 or a suspension) still names its conflict copies and
// branches after itself (state.md §8, §13.4).
func (s *Sync) deviceName() string {
	if n := s.lastWelcome().DeviceName; n != "" {
		return n
	}
	return "device"
}

// welcomed is a welcome and how far the router's clock was ahead of this device's when it was first seen.
type welcomed struct {
	contract.DeviceWelcomeMsg
	offset time.Duration
}

// lastWelcome is the current welcome, else the last one this process saw (noted every pass and every use).
func (s *Sync) lastWelcome() welcomed {
	last := s.welcome.Load()
	if s.deps.Router != nil {
		if w, ok := s.deps.Router.Welcome(); ok {
			next := &welcomed{DeviceWelcomeMsg: w}
			if last != nil && last.ServerTime == w.ServerTime && last.DeviceID == w.DeviceID {
				next.offset = last.offset
			} else if w.ServerTime > 0 {
				next.offset = time.UnixMilli(w.ServerTime).Sub(s.clock.Now())
			}
			s.welcome.Store(next)
			last = next
		}
	}
	if last != nil {
		return *last
	}
	return welcomed{}
}

// routerNow is the router's clock as far as this device can tell. It refuses a commit whose key is a day old
// (files-api.md §1), and this device's own clock can be wrong.
func (s *Sync) routerNow() time.Time { return s.clock.Now().Add(s.lastWelcome().offset) }

// safeDeviceName is the device name reduced to [A-Za-z0-9 _-] (other characters removed) and cut
// to deviceNameMaxChars, as conflict copies and conflict branches use it (state.md §8, §13.4).
func (s *Sync) safeDeviceName() string {
	dev := strings.Map(func(r rune) rune {
		if r == ' ' || r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, s.deviceName())
	if len(dev) > contract.DeviceNameMaxChars {
		dev = dev[:contract.DeviceNameMaxChars]
	}
	return dev
}

// conflictName is "<stem> (conflict from <deviceName> <YYYY-MM-DD> <HHMMSS>)<ext>" in the same
// directory, numbered when taken and cut to segmentMaxBytes (state.md §8).
func (s *Sync) conflictName(p string) string {
	dir, base := path.Split(p)
	stem, ext := base, ""
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		stem, ext = base[:i], base[i:]
	}
	dev := s.safeDeviceName()
	stamp := s.clock.Now().UTC().Format("2006-01-02 150405")
	for n := 1; ; n++ {
		suffix := " (conflict from " + dev + " " + stamp
		if n > 1 {
			suffix += " " + strconv.Itoa(n)
		}
		suffix += ")" + ext
		st := stem
		if over := len(st) + len(suffix) - contract.SegmentMaxBytes; over > 0 {
			st = cutUTF8(st, max(len(st)-over, 0))
		}
		name := dir + st + suffix
		if _, taken := s.remote[name]; !taken {
			return name
		}
	}
}

// uploadConfig commits what changed of the config class on this laptop's disk since its records
// (state.md §13.7): sanitized (fail closed), tokenized, with the version it replaces; entries it had
// and no longer has are deleted; redactions.json lists what the sanitizer removed. What the config
// filters skip is not uploaded, its own stored copies are deleted, and skipped.json lists it (§13.5).
// The files that a machine joins go first (sendJoined), and the blobs of the others are uploaded with
// the lock released (§13.6).
func (s *Sync) uploadConfig(ctx context.Context, files []contract.StateFile) error {
	if s.id == "" && s.deps.Router != nil {
		s.partly = true
		return nil // which of the stored files this laptop committed is not known yet
	}
	s.cfgHeld = false
	joined, err := s.sendJoined(ctx)
	if err != nil {
		return err
	}
	if wait, err := s.configWaits(); wait {
		s.oweSetup(ctx, files)
		return err
	}
	lists, held := map[string]generated{}, s.cfgHeld
	if !s.merge.quick {
		s.beside(ctx, func() { lists = s.generate(ctx, files) })
	}
	s.merge.quick = false
	if ctx.Err() != nil {
		return ctxError(ctx)
	}
	if joined, err = s.sendJoined(ctx); err != nil {
		return err
	}
	s.cfgHeld = held // a joined file that was recorded a moment ago is no sign that the folder is the old one
	if wait, err := s.configWaits(); wait {
		s.oweSetup(ctx, files)
		return err
	}
	sctx := s.setupContext(ctx) // the first copy of the setup can wait
	seq := s.st.LastSeq
	var puts []put
	var errs []error
	var items []contract.Redaction
	var skipped []contract.SkippedItem
	listed := map[string]bool{}
	skippedFiles := map[string]bool{}
	for _, f := range files {
		if f.Skip != "" {
			skipped = append(skipped, contract.SkippedItem{Path: f.LogicalPath, Reason: f.Skip})
			continue // a skipped folder: not listed, so its own stored entries are deleted below
		}
		if f.DevicePath == "" {
			listed[f.LogicalPath] = true
			if f.LogicalPath != redactionsLP && f.LogicalPath != skippedLP {
				if p, err := s.generatedPut(ctx, f.LogicalPath, lists[f.LogicalPath]); err != nil {
					errs = append(errs, err)
				} else {
					if p != nil {
						puts = append(puts, *p)
					}
					if l := lists[f.LogicalPath]; s.merge.union && l.ok && s.listPath(f.LogicalPath) != f.LogicalPath && (p != nil || s.st.UnionHash == "") {
						if p, err = s.unionPut(ctx, l.data); err != nil {
							errs = append(errs, err)
						} else if p != nil {
							puts = append(puts, *p)
						}
					}
				}
			}
			continue
		}
		j, done := joined[f.LogicalPath]
		p, red, skip, err := (*put)(nil), j.red, (*contract.SkippedItem)(nil), j.err
		if !done {
			p, red, skip, err = s.configPut(f)
		}
		if skip != nil {
			skipped = append(skipped, *skip)
			skippedFiles[f.LogicalPath] = true
			continue
		}
		listed[f.LogicalPath] = true
		if errors.Is(err, errNoValue) {
			err = nil // as Claude makes a missing one: no change, as if it were missing
		}
		if err != nil {
			errs = append(errs, err) // never uploaded unsanitized; the stored copy and its redactions stay
			items = append(items, s.st.Redact[f.LogicalPath]...)
			continue
		}
		items = append(items, red...)
		if p != nil {
			puts = append(puts, *p)
		}
	}
	for lp := range s.st.Skipped {
		if !skippedFiles[lp] {
			delete(s.st.Skipped, lp)
		}
	}
	skipped = sortSkipped(skipped)
	s.reportSkipped(skipped)
	if listed[redactionsLP] {
		p, err := s.redactionsPut(items)
		if err != nil {
			errs = append(errs, err)
		} else if p != nil {
			puts = append(puts, *p)
		}
	}
	puts = append(s.configDeletes(listed, skippedFiles), puts...)
	s.owe(sctx, puts)
	// The blobs go up with the lock released, so a release flush never waits behind them, nor a rule that was taken
	// back; cfgBusy keeps another pass from uploading the same set meanwhile (state.md §13.6). The commit below then
	// needs no check of its own.
	if err = s.setupHeld(sctx); len(puts) > 0 && err == nil {
		s.beside(ctx, func() { err = s.uploadBlobs(sctx, puts, true) })
	}
	if err == nil {
		err = s.commitConfig(sctx, puts, true)
	}
	if err == nil && listed[skippedLP] {
		err = s.commitSkipped(sctx, skipped)
	}
	waits := err
	if err = s.endSetup(sctx, puts, err); err == nil {
		s.settled(puts) // also what stays here, and a first copy that waits
	}
	if waits != nil && err == nil {
		s.endConfig(ctx, s.st.LastSeq != seq, nil)
		return errors.Join(errs...)
	}
	if err == nil {
		s.merge.deleted = nil // every file has a record now
	}
	s.endConfig(ctx, len(puts) > 0 || s.st.LastSeq != seq, err)
	return errors.Join(append(errs, err)...)
}

// configWaits reports whether the config class is held back now, and why: after a commit that failed, or without a word
// when the commits of the hour are used up or its first copy waits (setupDue).
func (s *Sync) configWaits() (bool, error) {
	now := s.clock.Now()
	if now.Before(s.cfgHold.until) {
		return true, s.cfgHold.err
	}
	return now.Before(s.cfgDue) || !s.setupDue(), nil
}

// beside runs fn, a slow step of the laptop's config class, with the lock released and no other pass over the class
// meanwhile (state.md §13.6). A rule that is taken back in the meantime does not wait for it.
func (s *Sync) beside(ctx context.Context, fn func()) {
	s.cfgBusy, s.cfgDone = true, make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	t := s.clock.NewTicker(contract.FileSyncDebounceMs * time.Millisecond)
	defer t.Stop()
	for busy := true; busy; {
		s.unlocked(func() {
			select {
			case <-done:
				busy = false
			case <-t.C():
			}
		})
		if !busy {
			break
		}
		if _, jerr := s.sendJoined(ctx); jerr != nil {
			s.logf().Warn("settings during a step of the setup", "namespace", s.ns, "err", jerr)
		}
	}
	s.cfgBusy = false
	close(s.cfgDone)
}

// commitSkipped commits config/skipped.json when its items changed (state.md §13.5), in a commit of
// its own: a router from before D-139 refuses the path with invalid_agent_path, and that must not
// fail the config upload. After such a refusal the file is not sent again in this process.
func (s *Sync) commitSkipped(ctx context.Context, items []contract.SkippedItem) error {
	if s.skippedRefused {
		return nil
	}
	if items == nil {
		items = []contract.SkippedItem{}
	}
	key, err := json.Marshal(items)
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "skipped files: %v", err)
	}
	sum, lp := contract.SHA256Hex(key), s.listPath(skippedLP)
	if s.st.SkippedHash == sum && s.listStored(lp) {
		return nil
	}
	now := s.clock.Now().UnixMilli()
	data, err := contract.Marshal(contract.SkippedFiles{GeneratedAt: now, Items: items})
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "skipped files: %v", err)
	}
	c := memContent(data)
	auto := true
	p := put{change: putContent(lp, s.listBase(lp), c, now), content: c,
		done: func(*contract.Entry) { s.st.SkippedHash = sum; s.listSent(lp) }}
	err = s.commit(ctx, []put{p}, nil, &contract.CommitOptions{AutoParents: &auto}, setupMessage)
	switch contract.CodeOf(err) {
	case contract.CodeInvalidAgentPath:
		s.skippedRefused, s.merge.noLists = lp == skippedLP, true
		return nil
	case contract.CodeConflict: // another laptop's list came first: the next pass sends this one over it
		return s.pull(ctx, true)
	}
	return err
}

// configSkip applies the file rules of the config filters to a regular file of the config trees on
// the laptop (state.md §13.5): mac_binary on the first bytes, then too_large on the size. The
// decision is kept while the file's size and modification time stay the same, and a file that
// passed is not read again for it.
func (s *Sync) configSkip(f contract.StateFile, info fs.FileInfo) *contract.SkippedItem {
	lp := f.LogicalPath
	if !info.Mode().IsRegular() || !inConfigTree(lp) {
		return nil
	}
	size, mt := info.Size(), info.ModTime().UnixNano()
	item := func(r contract.SkipReason) *contract.SkippedItem {
		return &contract.SkippedItem{Path: lp, Reason: r, Bytes: &size}
	}
	if sk := s.st.Skipped[lp]; sk != nil && sk.Size == size && sk.Mtime == mt {
		return item(sk.Reason)
	}
	if rec := s.st.Files[lp]; rec != nil && rec.Checked && sameStat(info, rec, f.DevicePath) {
		return nil
	}
	var reason contract.SkipReason
	if head, err := s.devReadHead(f.DevicePath, machOHeadBytes); err == nil && isMachO(head) {
		reason = contract.SkipMacBinary
	} else if size > contract.ConfigFileMaxBytes {
		reason = contract.SkipTooLarge
	} else if s.setupMerger() != nil {
		if text, err := s.devReadFile(f.DevicePath); err == nil && isText(text) && s.hasKey(lp, text) {
			reason = contract.SkipHasKey
		}
	}
	if reason == "" {
		return nil
	}
	s.st.Skipped[lp] = &skipRec{Reason: reason, Size: size, Mtime: mt}
	return item(reason)
}

// configPut is the put of a config file that changed here since its record, or whose own stored copy this
// build sanitizes in another way (nil when there is nothing to send), and the file's redactions, or the
// skipped item of a file the config filters skip. A change over another laptop's version is recorded and
// stays here (state.md §13.7). A file whose shared form holds no value is errNoValue.
func (s *Sync) configPut(f contract.StateFile) (*put, []contract.Redaction, *contract.SkippedItem, error) {
	lp := f.LogicalPath
	info, err := s.devLstat(f.DevicePath)
	if errors.Is(err, fs.ErrNotExist) || unsafePath(err) {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	if skip := s.configSkip(f, info); skip != nil {
		return nil, nil, skip, nil
	}
	checked := info.Mode().IsRegular() && inConfigTree(lp) // the filters passed for this size and mtime
	rec := s.st.Files[lp]
	e, stored := s.storedAt(lp)
	again := stored && e.Path == lp && s.merge.again[lp] == e.Version // an old computer's old copy is stored
	same := !again && sameStat(info, rec, f.DevicePath) && (rec.Own == "" || rec.Version == e.Version)
	// A script gets its right to run some time after it was written: that is a change too.
	was := rec != nil && rec.Exec
	runs := checked && mayRun(info, was || rec == nil && stored && e.Path == lp && e.Exec)
	chmod := checked && runs != was && stored && e.Path == lp && e.Kind == contract.EntryFile && e.Exec != runs && (rec == nil || rec.Own == "")
	if same {
		s.cfgHeld = s.cfgHeld || inConfigDir(lp) // a file as it was shows that the config dir was not wiped
		if !chmod && (!f.Tokenize || s.rewritten[lp]) {
			rec.Checked, rec.LocalCtime, rec.Exec = checked, lfsync.Ctime(info), runs
			return nil, s.st.Redact[lp], nil, nil
		}
		// once after a start its shared form is made again: this build may drop more from it than the last (state.md §14)
	}
	var ch contract.Change
	var c *content
	var red []contract.Redaction
	mtime := info.ModTime().UnixMilli()
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := s.devReadlink(f.DevicePath)
		if err != nil || s.leadsToKept(f.DevicePath, target) {
			return nil, nil, nil, err
		}
		ch = contract.PutSymlink(lp, nil, s.tok.TokenizeString(target), mtime)
	case info.Mode().IsRegular():
		data, err := s.devReadFile(f.DevicePath)
		if err != nil {
			return nil, nil, nil, contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
		}
		if data, red, err = s.adapter.Sanitize(lp, data); err != nil {
			return nil, nil, nil, err
		}
		if spec := s.mergeSpec(lp); spec != nil && spec.Text {
			data = s.withoutKeys(data)
		}
		if f.Tokenize {
			if data, err = s.tok.TokenizeFile(lp, data); err != nil {
				return nil, nil, nil, err
			}
			if m := s.setupMerger(); m != nil { // beside an older computer too, and at an older router
				var places []contract.Redaction
				if data, places, err = m.SetupKeys(lp, data, s.setupSpaces(lp), s.ownValue); err != nil {
					return nil, nil, nil, err
				}
				red = withPlaces(red, places)
			}
			if !same && !strings.HasPrefix(lp, "config/plugins/") && emptyJSON.Match(data) && !hasPermissions(data) {
				return nil, red, nil, errNoValue
			}
		}
		c = memContent(data)
		ch = contract.PutFile(lp, nil, c.chunks, contract.CRC32Hex(c.crc), mtime, runs || !checked && info.Mode()&0o111 != 0)
	default:
		return nil, nil, nil, nil
	}
	record := func(e *contract.Entry) {
		nr := &fileRec{DevicePath: f.DevicePath, ContentID: ch.ContentID, LocalSize: info.Size(),
			LocalMtime: info.ModTime().UnixNano(), LocalCtime: lfsync.Ctime(info), Checked: checked, Exec: runs}
		if e != nil {
			nr.Version = e.Version
		}
		s.st.Files[lp] = nr
		s.st.Redact[lp] = red
		s.rewritten[lp] = true
	}
	stays := rec != nil && rec.Own == ch.ContentID // this content is known to stay here
	switch {
	case stored && e.Path == lp && e.ContentID == ch.ContentID && !chmod:
		record(&e)
	case again, chmod && e.ContentID == ch.ContentID:
		ch.Base = contract.BaseVersion(e.Version)
	case stays && rec.Version == e.Version, rec != nil && rec.DevicePath != "" && rec.Own == "" && rec.ContentID == ch.ContentID,
		same && !(e.Path == lp && s.ownConfig(e)):
		record(nil) // written again with the same content, or unchanged and not the stored one: the rest of the record stays
		nr := s.st.Files[lp]
		nr.Version, nr.ContentID, nr.Own = rec.Version, rec.ContentID, rec.Own
	case !stored && rec == nil && ch.ContentID != "" && s.merge.deleted[lp] == ch.ContentID:
		record(nil)
		s.stayHere(lp, "deleted on another laptop", true) // the first time that this computer meets the stored setup
	case !stored:
		ch.Base = contract.BaseAbsent()
	case e.Path == lp && s.ownConfig(e):
		ch.Base = contract.BaseVersion(e.Version)
	default:
		if s.merge.on && rec != nil && rec.DevicePath != "" && rec.Own == "" && !s.setupMerger().SetupPlugin(lp) {
			note(&s.merge.clashed, lp, true)
		}
		record(nil)
		s.stayHere(lp, "another laptop's version is stored", stays || s.merge.on) // it is written when it is on, after a copy
	}
	if ch.Base == nil {
		return nil, red, nil, nil
	}
	return &put{change: ch, content: c, done: record}, red, nil, nil
}

// generated is one list that the adapter makes (Generator); ok is false when there is none, and unsaid are its fields that
// say nothing of this device (Unsayer).
type generated struct {
	data   []byte
	ok     bool
	err    error
	unsaid []string
}

// generate makes the lists among files. The adapter asks other programs for them, so it runs without the lock.
func (s *Sync) generate(ctx context.Context, files []contract.StateFile) map[string]generated {
	lists := map[string]generated{}
	g, ok := s.adapter.(Generator)
	for _, f := range files {
		if lp := f.LogicalPath; ok && f.DevicePath == "" && f.Skip == "" && lp != redactionsLP && lp != skippedLP {
			var l generated
			l.data, l.ok, l.err = g.Generate(ctx, lp)
			if u, ok := s.adapter.(Unsayer); ok {
				l.unsaid = u.Unsaid(lp)
			}
			lists[lp] = l
		}
	}
	return lists
}

// generatedPut is the put of a list that the adapter made (nil when there is none, or it says
// what this laptop last committed, its generatedAt aside). What it cannot say stays as it is stored.
func (s *Sync) generatedPut(ctx context.Context, lp string, l generated) (*put, error) {
	if l.err != nil {
		// A program of this device gave no list, such as an npm that is broken: the last list stays (state.md §13.6), and
		// no file waits for the router. So it is no error of the namespace, whose status would blame the router (D-680).
		if why := l.err.Error(); s.noList != why {
			s.noList = why
			s.logf().Warn("no new list of this device's tools", "namespace", s.ns, "err", l.err)
		}
		return nil, nil
	}
	s.noList = ""
	if !l.ok {
		return nil, nil
	}
	data := l.data
	sum, err := listSum(lp, data)
	if err != nil {
		return nil, err
	}
	if lp = s.listPath(lp); s.st.ManifestHash == sum && s.listStored(lp) {
		return nil, nil
	}
	if e, ok := s.remote[lp]; ok && isContent(e) && len(l.unsaid) > 0 {
		if data, err = s.keepUnsaid(ctx, e, data, l.unsaid); err != nil {
			return nil, err
		}
	}
	c := memContent(data)
	return &put{change: putContent(lp, s.listBase(lp), c, s.clock.Now().UnixMilli()), content: c,
		done: func(*contract.Entry) { s.st.ManifestHash = sum; s.listSent(lp) }}, nil
}

// keepUnsaid is a list with the fields that say nothing of this device as the stored one has them.
func (s *Sync) keepUnsaid(ctx context.Context, e contract.Entry, data []byte, unsaid []string) ([]byte, error) {
	old, err := s.download(ctx, e)
	if err != nil {
		return nil, err
	}
	var list, stored map[string]json.RawMessage
	if json.Unmarshal(old, &stored) != nil {
		return data, nil // no list of ours
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	for _, field := range unsaid {
		if v, ok := stored[field]; ok {
			list[field] = v
		}
	}
	return contract.Marshal(list)
}

// listBase is the base of a generated list: it replaces whatever list is stored (state.md §13.7).
func (s *Sync) listBase(lp string) *contract.Base {
	if e, ok := s.remote[lp]; ok {
		return contract.BaseVersion(e.Version)
	}
	return contract.BaseAbsent()
}

// redactionsPut is the put of config/redactions.json when its items changed (state.md §14.4).
func (s *Sync) redactionsPut(items []contract.Redaction) (*put, error) {
	if items == nil {
		items = []contract.Redaction{}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.KeyPath != b.KeyPath {
			return a.KeyPath < b.KeyPath
		}
		return a.Reason < b.Reason
	})
	key, err := json.Marshal(items)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "redactions: %v", err)
	}
	sum, lp := contract.SHA256Hex(key), s.listPath(redactionsLP)
	if s.st.RedactionsHash == sum && s.listStored(lp) {
		return nil, nil
	}
	data, err := contract.Marshal(contract.Redactions{GeneratedAt: s.clock.Now().UnixMilli(), Items: items})
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "redactions: %v", err)
	}
	c := memContent(data)
	return &put{change: putContent(lp, s.listBase(lp), c, s.clock.Now().UnixMilli()), content: c,
		done: func(*contract.Entry) { s.st.RedactionsHash = sum; s.listSent(lp) }}, nil
}

// materializeConfig writes one stored config entry at dp; settings.json, claude.json and the plugin
// JSON files are merged into the machine's own copies (state.md §14).
func (s *Sync) materializeConfig(ctx context.Context, e contract.Entry, dp string) error {
	merger, ok := s.adapter.(ConfigMerger)
	if !ok || e.Kind != contract.EntryFile || !tokenizedPath(e.Path) {
		return s.materializeFile(ctx, e, dp)
	}
	data, err := s.download(ctx, e)
	if err != nil {
		return err
	}
	if data, err = s.tok.DetokenizeFile(e.Path, data); err != nil {
		return err
	}
	joins := s.joins(e.Path)
	var local []byte
	info, err := s.devLstat(dp)
	if err == nil && (!joins || info.Mode()&os.ModeSymlink == 0) { // else no copy of this machine's: the file takes the link's place
		local, err = s.devReadFile(dp)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return materializeErr(dp, err)
	}
	var base []byte
	if joins {
		base = s.configBase(e.Path)
	}
	merged, err := merger.MergeConfig(e.Path, data, local, base, contract.HistoryRetentionDays)
	if err != nil {
		return err
	}
	if joins { // gone before the file changes, and written again last: the order is the safety (state.md §14.6, D-907)
		if err := s.dropConfigBase(e.Path); err != nil { // no reason to keep a rule: it counts no more once the record is saved
			s.logf().Warn("the old base of a joined file stays", "path", e.Path, "err", err)
		}
	}
	err = s.devWrite(dp, merged, false)
	if joins && err != nil && !unsafePath(err) {
		err = s.devRewrite(dp, merged, err) // a full disk must not keep a rule that was taken back
	}
	if err != nil {
		return materializeErr(dp, err)
	}
	info, err = s.devLstat(dp)
	if err != nil {
		return materializeErr(dp, err)
	}
	s.st.Files[e.Path] = &fileRec{DevicePath: dp, Version: e.Version, ContentID: e.ContentID, LocalSize: info.Size(),
		LocalMtime: info.ModTime().UnixNano()}
	if !joins {
		return nil
	}
	if err := s.save(); err != nil {
		return err
	}
	return s.keepConfigBase(e, data)
}
