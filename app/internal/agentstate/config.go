package agentstate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The shared class syncs both ways with CAS and conflict copies; the config class goes from the
// laptop to the cloud: the laptop uploads it sanitized (laptop wins, base any, deletes propagate),
// the machine materializes it and merges settings.json and claude.json into its own copies
// (state.md §8, §13.1, §14).

const redactionsLP = "config/redactions.json"

// generatedPaths are config-class files without a device path that only their generator writes.
var generatedPaths = map[string]bool{redactionsLP: true, "tooling/manifest.json": true}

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
func (s *Sync) syncSharedAndConfig(ctx context.Context) error {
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
	if s.deps.Role == contract.DeviceLaptop {
		err = s.uploadConfig(ctx, config)
	} else {
		err = s.applyConfig(ctx)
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
		if info, err := s.devLstat(dp); err == nil && !copied[lp] && !sameStat(info, rec, dp) {
			f := contract.StateFile{LogicalPath: lp, DevicePath: dp, Class: contract.ClassShared}
			p, _, err := s.filePut(f, contract.BaseAbsent())
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if p != nil {
				if err := s.conflictCopy(ctx, *p); err != nil {
					errs = append(errs, err)
					continue
				}
			}
		}
		if err := s.materializeFile(ctx, e, dp); err != nil {
			errs = append(errs, err)
		}
	}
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
	s.noteName()
	if n := s.name.Load(); n != nil {
		return *n
	}
	return "device"
}

// noteName keeps the device name of the current welcome (every pass and every use).
func (s *Sync) noteName() {
	if s.deps.Router != nil {
		if w, ok := s.deps.Router.Welcome(); ok && w.DeviceName != "" {
			s.name.Store(&w.DeviceName)
		}
	}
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

// uploadConfig commits the laptop's config class: sanitized (fail closed), tokenized, base any;
// entries no longer present are deleted; redactions.json lists what the sanitizer removed.
func (s *Sync) uploadConfig(ctx context.Context, files []contract.StateFile) error {
	var puts []put
	var errs []error
	var items []contract.Redaction
	listed := map[string]bool{}
	for _, f := range files {
		listed[f.LogicalPath] = true
		if f.DevicePath == "" {
			if f.LogicalPath != redactionsLP {
				if p, err := s.generatedPut(ctx, f.LogicalPath); err != nil {
					errs = append(errs, err)
				} else if p != nil {
					puts = append(puts, *p)
				}
			}
			continue
		}
		p, red, err := s.configPut(f)
		if err != nil {
			errs = append(errs, err) // never uploaded unsanitized; the stored copy stays
			continue
		}
		items = append(items, red...)
		if p != nil {
			puts = append(puts, *p)
		}
	}
	if listed[redactionsLP] {
		p, err := s.redactionsPut(items)
		if err != nil {
			errs = append(errs, err)
		} else if p != nil {
			puts = append(puts, *p)
		}
	}
	for _, lp := range sortedRemote(s.remote, configPath) {
		if listed[lp] || generatedPaths[lp] || !isContent(s.remote[lp]) {
			continue
		}
		lp := lp
		puts = append(puts, put{change: contract.Delete(lp, contract.BaseAny(), false),
			done: func(*contract.Entry) { delete(s.st.Files, lp); delete(s.st.Redact, lp); delete(s.remote, lp) }})
	}
	auto := true
	if err := s.commit(ctx, puts, nil, &contract.CommitOptions{AutoParents: &auto}, ""); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// configPut is the put of a changed config file (nil when the stored copy is current) and the
// file's redactions.
func (s *Sync) configPut(f contract.StateFile) (*put, []contract.Redaction, error) {
	lp := f.LogicalPath
	info, err := s.devLstat(f.DevicePath)
	if errors.Is(err, fs.ErrNotExist) || unsafePath(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	rec := s.st.Files[lp]
	if e, ok := s.remote[lp]; ok && sameStat(info, rec, f.DevicePath) && e.ContentID == rec.ContentID {
		return nil, s.st.Redact[lp], nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		p, _, err := s.filePut(f, contract.BaseAny())
		return p, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, nil
	}
	data, err := s.devReadFile(f.DevicePath)
	if err != nil {
		return nil, nil, contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	data, red, err := s.adapter.Sanitize(lp, data)
	if err != nil {
		return nil, nil, err
	}
	if f.Tokenize {
		if data, err = s.tok.TokenizeFile(lp, data); err != nil {
			return nil, nil, err
		}
	}
	c := memContent(data)
	cid := c.contentID()
	record := func(e *contract.Entry) {
		nr := &fileRec{DevicePath: f.DevicePath, ContentID: cid, LocalSize: info.Size(), LocalMtime: info.ModTime().UnixNano()}
		if e != nil {
			nr.Version = e.Version
		}
		s.st.Files[lp] = nr
		s.st.Redact[lp] = red
	}
	if e, ok := s.remote[lp]; ok && e.ContentID == cid {
		record(&e)
		return nil, red, nil
	}
	exec := info.Mode()&0o111 != 0
	ch := contract.PutFile(lp, contract.BaseAny(), c.chunks, contract.CRC32Hex(c.crc), info.ModTime().UnixMilli(), exec)
	return &put{change: ch, content: c, done: record}, red, nil
}

// generatedPut is the put of a generated file the adapter produces (nil when unchanged or none).
func (s *Sync) generatedPut(ctx context.Context, lp string) (*put, error) {
	g, ok := s.adapter.(Generator)
	if !ok {
		return nil, nil
	}
	data, ok, err := g.Generate(ctx, lp)
	if err != nil || !ok {
		return nil, err
	}
	c := memContent(data)
	if e, has := s.remote[lp]; has && e.ContentID == c.contentID() {
		return nil, nil
	}
	return &put{change: putContent(lp, contract.BaseAny(), c, s.clock.Now().UnixMilli()), content: c}, nil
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
	if _, ok := s.remote[redactionsLP]; ok && s.st.RedactionsHash == sum {
		return nil, nil
	}
	data, err := contract.Marshal(contract.Redactions{GeneratedAt: s.clock.Now().UnixMilli(), Items: items})
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "redactions: %v", err)
	}
	c := memContent(data)
	return &put{change: putContent(redactionsLP, contract.BaseAny(), c, s.clock.Now().UnixMilli()), content: c,
		done: func(*contract.Entry) { s.st.RedactionsHash = sum }}, nil
}

// applyConfig materializes the config class on the machine; settings.json and claude.json are
// merged into the machine's own copies, deleted entries are removed.
func (s *Sync) applyConfig(ctx context.Context) error {
	var errs []error
	for _, lp := range sortedRemote(s.remote, configPath) {
		e := s.remote[lp]
		if !isContent(e) {
			continue
		}
		dp := s.placeShared(lp)
		if dp == "" {
			continue
		}
		if rec := s.st.Files[lp]; rec != nil && rec.ContentID == e.ContentID && rec.DevicePath == dp {
			if _, err := s.devLstat(dp); err == nil {
				continue
			}
		}
		if err := s.materializeConfig(ctx, e, dp); err != nil {
			errs = append(errs, err)
		}
	}
	for lp, rec := range s.st.Files {
		if !configPath(lp) || rec.DevicePath == "" {
			continue
		}
		if _, ok := s.remote[lp]; ok {
			continue
		}
		if err := s.devRemove(rec.DevicePath); err != nil {
			if !unsafePath(err) {
				errs = append(errs, contract.Errorf(contract.CodeInternal, "delete %s: %v", rec.DevicePath, err))
			}
			continue
		}
		delete(s.st.Files, lp)
	}
	return errors.Join(errs...)
}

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
	local, err := s.devReadFile(dp)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return materializeErr(dp, err)
	}
	merged, err := merger.MergeConfig(e.Path, data, local, contract.HistoryRetentionDays)
	if err != nil {
		return err
	}
	if err := s.devWrite(dp, merged, false); err != nil {
		return materializeErr(dp, err)
	}
	info, err := s.devLstat(dp)
	if err != nil {
		return materializeErr(dp, err)
	}
	s.st.Files[e.Path] = &fileRec{DevicePath: dp, Version: e.Version, ContentID: e.ContentID, LocalSize: info.Size(),
		LocalMtime: info.ModTime().UnixNano()}
	return nil
}
