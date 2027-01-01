package sync

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (e *engine) deviceName() string {
	if e.signs() {
		if name := e.listName(e.book.Me()); name != goneName {
			return name // the one that every machine makes such a name with
		}
	}
	_, name := e.s.id.id()
	return name
}

// deviceID is who this device is: with a Book by its list, and while that one does not say it, whose records these are. The welcome is
// not signed.
func (e *engine) deviceID() string {
	if e.signs() {
		return cmp.Or(e.book.Me(), e.meta.Device)
	}
	id, _ := e.s.id.id()
	return id
}

// noteConflictCopy remembers that copy is a conflict copy of orig: its put carries conflictOf
// (state.md §8).
func (e *engine) noteConflictCopy(copyPath, orig string) {
	e.noteCopyFrom(copyPath, orig, e.deviceName())
}

// noteCopyFrom is noteConflictCopy for the version that device wrote.
func (e *engine) noteCopyFrom(copyPath, orig, device string) {
	if e.meta.ConflictOf == nil {
		e.meta.ConflictOf = map[string]contract.ConflictOf{}
	}
	e.meta.ConflictOf[copyPath] = contract.ConflictOf{Path: orig, DeviceName: device, At: e.s.id.now().UnixMilli()}
	e.metaDirty = true
	e.markDirty(copyPath)
	e.owe(copyPath)
}

// noteAside remembers that another device's version has the name orig now, and this one's is copyPath (Syncer.Conflicts). kept: it is
// the other way round (placeBeside).
func (e *engine) noteAside(orig, copyPath string, kept bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.asides = append(e.asides, contract.FlushConflict{Path: orig, Copy: copyPath, Kept: kept})
	e.asides = e.asides[max(0, len(e.asides)-contract.PendingPathsMax):]
}

// Conflicts is contract.SyncerConflicts.
func (s *Syncer) Conflicts(ns string) []contract.FlushConflict {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := slices.Clone(e.asides)
	slices.Reverse(out)
	return out
}

// conflictCopyLocal renames local path p to its conflict-copy name, so the remote version can take
// p; the next scan commits the copy with base absent and conflictOf (state.md §8, §8.1). When
// keepRule names a reason to leave the local entry as it is, it warns unsafe_path {path, rule} and
// returns a keepLocalError: a remote change at p is then not materialized (full rescans retry it).
func (e *engine) conflictCopyLocal(p string) (string, error) {
	if e.laptop() && isRuleFile(p) {
		return e.setAside(p, e.ownRuleLeaves)
	}
	return e.setAside(p, nil)
}

// setAside is conflictCopyLocal. leaves, if any, runs right before the rename of p to its copy, which an error of it prevents.
func (e *engine) setAside(p string, leaves func(p, cp string) error) (string, error) {
	e.zz(p, "setAside")
	if e.isStill(p) {
		return "", errInUse // the command may have it open (state.md §8.4)
	}
	if cp, done, err := e.copySet(p); done {
		return cp, err
	}
	rule, err := e.keepRule(p)
	if err != nil {
		return "", err
	}
	if rule != "" {
		e.warn(contract.WarnUnsafePath, p, keepMessages[rule], map[string]any{"path": p, "rule": rule})
		return "", &keepLocalError{path: p, rule: rule}
	}
	at := e.s.id.now()
	taken := func(q string) bool {
		if e.recs[q] != nil {
			return true
		}
		st, _ := e.lstatPath(q)
		return st.Kind != kindNone
	}
	cp, device, there := conflictPath(p, e.deviceName(), at, taken), e.deviceName(), false
	if e.copyOf.is() {
		if cp, device, there = e.signedCopy(p, e.copyOf); there {
			return cp, nil
		}
	}
	own, kept := e.meta.OwnRules[p]
	if leaves != nil {
		if err := leaves(p, cp); err != nil {
			return "", err
		}
	}
	if err := e.fs.rename(e.localPath(p), e.localPath(cp)); err != nil {
		if leaves != nil && kept {
			e.setOwnRule(p, own)
		} else if leaves != nil { // the file is still there, and says it itself
			delete(e.meta.OwnRules, p)
			e.metaDirty = true
		}
		return "", err
	}
	if _, waits := e.meta.Reviews[p]; leaves != nil && !waits { // until another version is there (afterApply)
		e.addReview(applyItem{path: p, op: contract.OpDelete, writer: e.deviceID()}, reviewRules)
	}
	e.noteCopyFrom(cp, p, device)
	e.paid(p)
	e.noteAside(p, cp, false)
	if r := e.recs[p]; r != nil && r.observed() {
		c := *r
		c.Local, c.LocalName = localStat{}, ""
		e.setRec(p, &c)
	}
	return cp, nil
}

// errNameTaken ends a round of uploads: a folder has the capitals of the hub now, so the disk is looked at again.
var errNameTaken = errors.New("sync: a folder has the name of the hub now")

// takesName gives the folder here at p, or above it, the capitals of existing, which the hub has in its place. This disk takes the two for one, so they
// are one folder, in which another device had something new when this one renamed it (state.md §5.3). Not a folder of refs: no branch is renamed. And
// not by the hub's word alone (§18.5).
func (e *engine) takesName(p, existing string) bool {
	a, b := strings.Split(p, "/"), strings.Split(existing, "/")
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	if n == len(a) || n == len(b) {
		return false
	}
	p, existing = strings.Join(a[:n+1], "/"), strings.Join(b[:n+1], "/")
	st, err := e.lstatPath(p)
	at, err2 := e.lstatPath(existing)
	if err != nil || err2 != nil || inGit(p) || st.Kind != kindDir || at.Kind != kindDir || st.Ino != at.Ino || e.signs() && e.recs[existing] == nil {
		return false
	}
	zzok := !e.itself(existing) && e.fs.rename(e.localPath(p), e.localPath(existing)) == nil && e.itself(existing)
	e.zzAll("takesName %s -> %s: %v", p, existing, zzok)
	return zzok
}

// keepLocalError: conflictCopyLocal left the local entry at path as it is (keepRule).
type keepLocalError struct{ path, rule string }

func (e *keepLocalError) Error() string {
	return "sync: the local entry at " + e.path + " stays as it is (" + e.rule + ")"
}

// kept reports a keepLocalError.
func kept(err error) bool {
	var k *keepLocalError
	return errors.As(err, &k)
}

var keepMessages = map[string]string{
	"name_collision": "the local disk holds this path under another name, which the space keeps apart from it; the remote change was not materialized",
	"kept_local":     "the local entry at this path, or a file in it, stays on this device (never synced, ignored, or a settings file with a secret or a typo); the remote change was not materialized",
	ruleNotSyncable:  "what stands here on this device cannot be synced: a socket, a junction, a link to a drive, a file kept in the cloud, or something that cannot be read; your other devices keep what they have",
}

// keepRule names why the local entry at space path p must not become a conflict copy ("" = it may):
//   - name_collision: the disk holds p, or a folder on the way, under a name the space tells apart
//     from p's (state.md §5.3), a fold alias such as "notes.txt" for "noteſ.txt" on APFS or
//     ".docker" for ".DOCKER" in a case-sensitive space. That entry belongs to another path:
//     renaming it would delete that path everywhere, or take what is inside out of its rules.
//   - not_syncable: the entry is no file, folder or symlink; it counts like an ignored one (D-422).
//   - kept_local: the entry, or something in the folder, stays on this device (keptLocal), and a
//     conflict-copy name would take it out of the rule that keeps it local and upload it.
func (e *engine) keepRule(p string) (string, error) {
	space, local, kind, collision, err := e.diskName(p)
	switch {
	case err != nil || kind == kindNone:
		return "", err
	case collision:
		return "name_collision", nil
	case !kind.syncs():
		return ruleNotSyncable, nil
	case e.keptLocal(space, local, kind):
		return "kept_local", nil
	}
	return "", nil
}

// diskName walks space path p on the local disk. kind is what the disk opens at p (kindNone:
// nothing); space and local are the space and local spellings of the names it holds there.
// collision reports that it holds p, or a folder on the way, under a name the space tells apart
// from p's (state.md §5.3): a fold alias such as "notes.txt" for "noteſ.txt" on APFS or ".docker"
// for ".DOCKER" in a case-sensitive space; local then ends in the disk's name when one is found.
func (e *engine) diskName(p string) (space, local string, kind fileKind, collision bool, err error) {
	return e.walkDisk(p, false)
}

// diskPath is the space spelling of the names the disk holds for p, past the names it holds under
// another spelling ("ios/Runner" for "ioſ/Runner" on APFS), and an error when p is not on the disk.
func (e *engine) diskPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	space, _, kind, _, err := e.walkDisk(p, true)
	if err == nil && kind == kindNone {
		err = fs.ErrNotExist
	}
	return space, err
}

// folderNames is what this disk calls a folder (held), and the names in it. Each folder is read once while one phase is applied: on a PC every
// delete would read all of it, and with many folders beside each other each of them would read the list of all.
type folderNames struct {
	held  string
	names map[string]bool
}

// otherName is what this disk calls the entry that it opens at p, when that is not p: one that knows no capitals opens "Work/x" at
// "work/x", and that is another path of the space (state.md §5.3). "": it is p, or nothing is there. err: the disk does not say it now.
func (e *engine) otherName(p string) (string, error) {
	if e.diskFold() == contract.FoldNone {
		return "", nil
	}
	name := e.localPath(p)
	cur, err := e.lstatPath(p)
	if err != nil || cur.Kind == kindNone || !e.foldWide && !cur.Mounted && cur.Kind == kindFile && e.fs.spelledSo(name) {
		return "", err
	}
	in, err := e.listOf(parentOf(p))
	if err != nil {
		return "", err
	}
	other := joinPath(in.held, baseOf(p))
	if !in.names[baseOf(name)] {
		if other, err = e.diskPath(p); err != nil {
			return "", err
		}
	}
	if other == p {
		return "", nil
	}
	return other, nil
}

// listOf are the names in the folder dir. They are kept as long as listed is there.
func (e *engine) listOf(dir string) (folderNames, error) {
	if in, ok := e.listed[dir]; ok {
		return in, nil
	}
	in := folderNames{names: map[string]bool{}}
	if dir != "" {
		up, err := e.listOf(parentOf(dir))
		if err != nil {
			return in, err
		}
		if in.held = joinPath(up.held, baseOf(dir)); !up.names[baseOf(e.localPath(dir))] {
			if in.held, err = e.diskPath(dir); err != nil {
				return in, err
			}
		}
	}
	for _, n := range e.dirNames(dir) {
		in.names[n] = true
	}
	if e.listed != nil {
		e.listed[dir] = in
	}
	return in, nil
}

// walkDisk is diskName; through goes on past a collision with the name the disk holds.
func (e *engine) walkDisk(p string, through bool) (space, local string, kind fileKind, collision bool, err error) {
	ci := e.s.id.caseInsensitive(e.ns)
	for _, seg := range strings.Split(p, "/") {
		fd, err := e.fs.openDir(local, false)
		if err != nil {
			return "", "", kindNone, false, err
		}
		var exact bool
		var names []string
		st, err := statEntry(fd, seg)
		if err == nil && st.Kind != kindNone {
			exact, names, err = findName(fd, seg)
		}
		if err != nil || st.Kind == kindNone {
			closeDir(fd)
			return "", "", kindNone, false, err
		}
		held := ""
		if exact {
			held = seg
		}
		for _, n := range names {
			if held != "" {
				break
			}
			if c := nfc(n); c == seg {
				held = n
			}
		}
		if held == "" && ci {
			fs := fold(seg)
			for _, n := range names {
				if fold(nfc(n)) == fs {
					held = n
					break
				}
			}
		}
		if held == "" {
			held = seg
			for _, n := range names {
				if o, err := statAt(fd, n); err == nil && o.Ino == st.Ino && o.Dev == st.Dev {
					held = n
					break
				}
			}
			collision = true
			if !through {
				closeDir(fd)
				return joinPath(space, nfc(held)), joinPath(local, held), st.Kind, true, nil
			}
		}
		closeDir(fd)
		space, local, kind = joinPath(space, nfc(held)), joinPath(local, held), st.Kind
	}
	return space, local, kind, collision, nil
}

// findName reports whether directory fd holds name byte for byte, reading its listing only up to
// that name: a conflict copy among thousands in one folder looks its path up without reading the
// whole folder for every segment. When the name is not there, names is the whole listing.
func findName(fd dirHandle, name string) (exact bool, names []string, err error) {
	f, err := openList(fd)
	if err != nil {
		return false, nil, err
	}
	defer f.Close()
	for {
		batch, err := f.Readdirnames(256)
		if slices.Contains(batch, name) {
			return true, nil, nil
		}
		names = append(names, batch...)
		if errors.Is(err, io.EOF) {
			return false, names, nil
		}
		if err != nil {
			return false, nil, err
		}
	}
}

// ownVersion reports whether the local entry at p is this device's version of p, which its scans
// upload: not when nothing is there, when the disk holds p under a name the space tells apart (the
// entry is another path's) or when the entry stays on this device (never synced, ignored, a Claude
// settings file that holds a secret or does not parse). override: a never-synced path uploaded under
// this laptop's override.
func (e *engine) ownVersion(p string) (own, override bool, err error) {
	space, local, kind, collision, err := e.diskName(p)
	if err != nil || collision || !kind.syncs() {
		return false, false, err
	}
	e.upRules.reset() // the owner may have saved a rule since the last scan
	d := e.upRules.decide(space, kind == kindDir)
	if d.excluded || kind == kindFile && e.settingsSecret(space, local) {
		return false, false, nil
	}
	return true, d.override, nil
}

// keptLocal reports whether the local entry at space path p (local name local) stays on this
// device: a rule excludes it (under a conflict-copy name even a built-in default would not), it is
// a Claude settings file that holds a secret or does not parse (state.md §10.3), or it is a folder
// with such a file inside, or with an entry the never-synced list or the ignore files exclude. Only
// the built-in defaults, which match a name at any depth, still hold inside a renamed folder, and so
// does what never syncs inside a .git (§12.1) when that .git keeps its name.
func (e *engine) keptLocal(p, local string, kind fileKind) bool {
	if e.sideRules(p).decide(p, kind == kindDir).excluded {
		return true
	}
	switch kind {
	case kindFile:
		return e.settingsSecret(p, local)
	case kindDir:
		_, _, git := gitDirOf(p)
		return e.keptInside(p, local, git)
	}
	return false
}

// keptInside is keptLocal for what is in a folder. git: the folder that gets another name is a .git, or lies in one.
func (e *engine) keptInside(dir, local string, git bool) bool {
	fd, err := e.fs.openDir(local, false)
	if err != nil {
		return true
	}
	names, err := readDirNames(fd)
	kinds := make([]fileKind, len(names))
	for i, n := range names {
		st, serr := statEntry(fd, n)
		if serr != nil {
			err = serr // what stands there is not known, so it stays where it is
		}
		kinds[i] = st.Kind
	}
	closeDir(fd)
	if err != nil {
		return true
	}
	for i, n := range names {
		p, l := joinPath(dir, nfc(n)), joinPath(local, n)
		switch d := e.sideRules(dir).decide(p, kinds[i] == kindDir); {
		case d.excluded && (d.reason == "builtin" || d.reason == "git_internal" && !git):
		case d.excluded:
			return true
		case kinds[i] == kindDir && e.keptInside(p, l, git), kinds[i] == kindFile && e.settingsSecret(p, l):
			return true
		}
	}
	return false
}

// fileNames are the spellings under which the secret rules look at p. The linked folder's own name comes
// first in them: it may be a .claude folder itself.
func (e *engine) fileNames(p string) []string {
	return ruleNames(joinPath(filepath.Base(e.fs.root), p), e.ruleFold())
}

// agentSettings reports whether p, or the file that p is a copy of, is an agent's settings file (state.md §10.3).
func (e *engine) agentSettings(p string) bool {
	return settingsFile(e.fileNames(p)...)
}

// settingsFile is agentSettings for these spellings of a path.
func settingsFile(names ...string) bool {
	return slices.ContainsFunc(names, isClaudeSettings)
}

// settingsSecret reports a Claude settings file that secretsOK keeps local: it holds a secret, or nobody
// can tell (state.md §10.3).
func (e *engine) settingsSecret(p, local string) bool {
	if !e.agentSettings(p) {
		return false
	}
	data, _ := e.fs.readFile(local, 4*maxRuleBytes)
	keys, whole := settingsSecretKeys(data)
	return !whole || len(keys) > 0
}

// errDetails returns an error's details (nil when none).
func errDetails(err error) map[string]any {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Details
	}
	return nil
}

func detailString(d map[string]any, key string) string {
	s, _ := d[key].(string)
	return s
}

// decodeDetail converts a detail value (decoded JSON, or a Go value from an in-process store) into
// out through JSON.
func decodeDetail(v any, out any) bool {
	if v == nil {
		return false
	}
	b, err := contract.Marshal(v)
	if err != nil || string(b) == "null" {
		return false
	}
	return json.Unmarshal(b, out) == nil
}

// conflictItem is one entry of `details.conflicts` (state.md §4.2 step 6).
type conflictItem struct {
	Path    string          `json:"path"`
	Current *contract.Entry `json:"current"`
	// Authority is the git authority of the repository, for a path inside .git (state.md §12.3); a
	// router from before D-400 names none.
	Authority string `json:"authorityDeviceId"`
	// Data: the path has a big file (data-moves.md §4.5).
	Data bool `json:"data"`
	// Gone: there is no entry, and the last signed delete there is newer than what the change names (files-api.md §8.10).
	Gone *contract.SignedGone `json:"gone"`
}

func conflictItems(err error) []conflictItem {
	var items []conflictItem
	decodeDetail(errDetails(err)["conflicts"], &items)
	return items
}

// ConflictPath names the conflict copy of p in its folder (state.md §8).
func ConflictPath(p, device string, at time.Time, taken func(string) bool) string {
	return conflictPath(p, device, at, taken)
}

// IsConflictPath reports whether p has a name that ConflictPath gives a copy of orig, whose name it can have cut short.
func IsConflictPath(p, orig string) bool {
	stem, _ := splitExt(baseOf(orig))
	front, _, ok := strings.Cut(baseOf(p), " (conflict from ")
	return ok && parentOf(p) == parentOf(orig) && strings.HasPrefix(stem, front)
}
