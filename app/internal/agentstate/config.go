package agentstate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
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
		return nil
	}
	files, err := s.adapter.SharedAndConfigMap(ctx, s.spaces())
	if err != nil {
		return err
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
		err = nil
	case s.deps.Role == contract.DeviceLaptop:
		err = s.uploadConfig(ctx, config)
	default:
		err = s.applyConfig(ctx, first)
	}
	if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// syncShared commits local changes (CAS on the last synced version; a lost race becomes a conflict
// copy) and then applies remote changes, deletes only for memory/** and agent-memory/**.
func (s *Sync) syncShared(ctx context.Context, local []contract.StateFile) error {
	byLP := map[string]contract.StateFile{}
	var puts []put
	for _, f := range local {
		if f.DevicePath == "" {
			continue
		}
		byLP[f.LogicalPath] = f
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
		switch {
		case !has || e.ContentID != rec.ContentID:
			// the remote changed or is gone: the remote state wins below
		case s.deps.Role == contract.DeviceMachine && !s.seen[lp]:
			// Lost with the machine's trees (a re-created container, a start that could not mount
			// them) while the record stayed, not deleted by an agent of this start: the record is
			// forgotten and the file materialized again below (state.md §13.6).
			delete(s.st.Files, lp)
		case sharedDeletes(lp):
			lp := lp
			puts = append(puts, put{change: contract.Delete(lp, contract.BaseVersion(e.Version), false),
				done: func(*contract.Entry) { delete(s.st.Files, lp); delete(s.remote, lp) }})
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
	if err := s.applyShared(ctx, byLP, copied); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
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
func (s *Sync) applyShared(ctx context.Context, byLP map[string]contract.StateFile, copied map[string]bool) error {
	var errs []error
	for lp, rec := range s.st.Files {
		if !sharedDeletes(lp) || rec.DevicePath == "" || rec.Version == 0 {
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
	for _, lp := range sortedRemote(s.remote, sharedPath) {
		e := s.remote[lp]
		if !isContent(e) {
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
		if info, err := s.devLstat(dp); held && err == nil && !copied[lp] && !sameStat(info, rec, dp) {
			continue // its conflict copy finds no room now: the stored version is not fetched before that
		}
		changed, dps = append(changed, e), append(dps, dp)
	}
	// the small files come in groups (state.md §13.6); the lock stays held
	_ = s.withBlobs(ctx, changed, func(int) bool { return true }, func(i int) error {
		e, dp := changed[i], dps[i]
		lp := e.Path
		rec := s.st.Files[lp]
		if info, err := s.devLstat(dp); err == nil && !copied[lp] && !sameStat(info, rec, dp) {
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

// lastWelcome is the current welcome, else the last one this process saw (noted every pass and every use).
func (s *Sync) lastWelcome() contract.DeviceWelcomeMsg {
	if s.deps.Router != nil {
		if w, ok := s.deps.Router.Welcome(); ok {
			s.welcome.Store(&w)
		}
	}
	if w := s.welcome.Load(); w != nil {
		return *w
	}
	return contract.DeviceWelcomeMsg{}
}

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
	s.noteID()
	if s.id == "" && s.deps.Router != nil {
		return nil // which of the stored files this laptop committed is not known yet
	}
	s.cfgHeld = false
	joined, err := s.sendJoined(ctx)
	if err != nil {
		return err
	}
	if now := s.clock.Now(); now.Before(s.cfgHold.until) {
		return s.cfgHold.err
	} else if now.Before(s.cfgDue) {
		return nil
	}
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
				if p, err := s.generatedPut(ctx, f.LogicalPath); err != nil {
					errs = append(errs, err)
				} else if p != nil {
					puts = append(puts, *p)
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
	// The blobs go up with the lock released, so a release flush never waits behind them, nor a rule that was taken
	// back; cfgBusy keeps another pass from uploading the same set meanwhile (state.md §13.6). The commit below then
	// needs no check of its own.
	if len(puts) > 0 {
		s.cfgBusy, s.cfgDone = true, make(chan struct{})
		up := make(chan error, 1)
		go func() { up <- s.uploadBlobs(ctx, puts, true) }()
		for busy := true; busy; {
			t := s.clock.NewTimer(contract.FileSyncDebounceMs * time.Millisecond)
			s.unlocked(func() {
				select {
				case err = <-up:
					busy = false
				case <-t.C():
				}
			})
			t.Stop()
			if !busy {
				break
			}
			if _, jerr := s.sendJoined(ctx); jerr != nil {
				s.logf().Warn("settings during an upload of the setup", "namespace", s.ns, "err", jerr)
			}
		}
		s.cfgBusy = false
		close(s.cfgDone)
	}
	if err == nil {
		err = s.commitConfig(ctx, puts, true)
	}
	if err == nil && listed[skippedLP] {
		err = s.commitSkipped(ctx, skipped)
	}
	s.endConfig(ctx, len(puts) > 0 || s.st.LastSeq != seq, err)
	return errors.Join(append(errs, err)...)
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
	sum := contract.SHA256Hex(key)
	if s.st.SkippedHash == sum {
		return nil
	}
	now := s.clock.Now().UnixMilli()
	data, err := contract.Marshal(contract.SkippedFiles{GeneratedAt: now, Items: items})
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "skipped files: %v", err)
	}
	c := memContent(data)
	auto := true
	p := put{change: putContent(skippedLP, s.listBase(skippedLP), c, now), content: c,
		done: func(*contract.Entry) { s.st.SkippedHash = sum }}
	err = s.commit(ctx, []put{p}, nil, &contract.CommitOptions{AutoParents: &auto}, setupMessage)
	switch contract.CodeOf(err) {
	case contract.CodeInvalidAgentPath:
		s.skippedRefused = true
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
	same := sameStat(info, rec, f.DevicePath) && (rec.Own == "" || rec.Version == e.Version)
	if same {
		// a file as it was shows that the config dir was not wiped (~/.claude.json is not always in it)
		s.cfgHeld = s.cfgHeld || strings.HasPrefix(lp, "config/") && lp != "config/claude.json"
		if !f.Tokenize || s.rewritten[lp] {
			rec.Checked, rec.LocalCtime = checked, lfsync.Ctime(info)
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
		if err != nil {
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
		if f.Tokenize {
			if data, err = s.tok.TokenizeFile(lp, data); err != nil {
				return nil, nil, nil, err
			}
			if !same && !strings.HasPrefix(lp, "config/plugins/") && emptyJSON.Match(data) && !hasPermissions(data) {
				return nil, red, nil, errNoValue
			}
		}
		c = memContent(data)
		ch = contract.PutFile(lp, nil, c.chunks, contract.CRC32Hex(c.crc), mtime, info.Mode()&0o111 != 0)
	default:
		return nil, nil, nil, nil
	}
	record := func(e *contract.Entry) {
		nr := &fileRec{DevicePath: f.DevicePath, ContentID: ch.ContentID, LocalSize: info.Size(),
			LocalMtime: info.ModTime().UnixNano(), LocalCtime: lfsync.Ctime(info), Checked: checked}
		if e != nil {
			nr.Version = e.Version
		}
		s.st.Files[lp] = nr
		s.st.Redact[lp] = red
		s.rewritten[lp] = true
	}
	stays := rec != nil && rec.Own == ch.ContentID // this content is known to stay here
	switch {
	case stored && e.Path == lp && e.ContentID == ch.ContentID:
		record(&e)
	case stays && rec.Version == e.Version, rec != nil && rec.DevicePath != "" && rec.Own == "" && rec.ContentID == ch.ContentID,
		same && !(e.Path == lp && s.ownConfig(e)):
		record(nil) // written again with the same content, or unchanged and not the stored one: the rest of the record stays
		nr := s.st.Files[lp]
		nr.Version, nr.ContentID, nr.Own = rec.Version, rec.ContentID, rec.Own
	case !stored:
		ch.Base = contract.BaseAbsent()
	case e.Path == lp && s.ownConfig(e):
		ch.Base = contract.BaseVersion(e.Version)
	default:
		record(nil)
		s.stayHere(lp, "another laptop's version is stored", stays)
	}
	if ch.Base == nil {
		return nil, red, nil, nil
	}
	return &put{change: ch, content: c, done: record}, red, nil, nil
}

// generatedPut is the put of the tool list the adapter generates (nil when there is none, or it says
// what this laptop last committed, its generatedAt aside).
func (s *Sync) generatedPut(ctx context.Context, lp string) (*put, error) {
	g, ok := s.adapter.(Generator)
	if !ok {
		return nil, nil
	}
	data, ok, err := g.Generate(ctx, lp)
	if err != nil || !ok {
		return nil, err
	}
	var list map[string]json.RawMessage
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	delete(list, "generatedAt")
	key, err := json.Marshal(list)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	sum := contract.SHA256Hex(key)
	if s.st.ManifestHash == sum {
		return nil, nil
	}
	c := memContent(data)
	return &put{change: putContent(lp, s.listBase(lp), c, s.clock.Now().UnixMilli()), content: c,
		done: func(*contract.Entry) { s.st.ManifestHash = sum }}, nil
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
	sum := contract.SHA256Hex(key)
	if s.st.RedactionsHash == sum {
		return nil, nil
	}
	data, err := contract.Marshal(contract.Redactions{GeneratedAt: s.clock.Now().UnixMilli(), Items: items})
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "redactions: %v", err)
	}
	c := memContent(data)
	return &put{change: putContent(redactionsLP, s.listBase(redactionsLP), c, s.clock.Now().UnixMilli()), content: c,
		done: func(*contract.Entry) { s.st.RedactionsHash = sum }}, nil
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
