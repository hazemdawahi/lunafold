package sync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The projects that a server has (contracts/server-projects.md). One list on this disk says which (spaceMeta.Used). What is
// not on it has no record here, and what has no record can never become a delete.

// useSet is a list with its questions; it is never changed.
type useSet struct {
	folders []string
	within  *contract.Within
	keys    map[string]bool
	fold    bool
}

// newUseSet makes the list of folders: sorted, and none in another one.
func newUseSet(folders []string, caseInsensitive bool) *useSet {
	u := &useSet{folders: []string{}, keys: map[string]bool{}, fold: caseInsensitive}
	folders = slices.Clone(folders)
	sort.Strings(folders)
	for _, p := range folders { // a folder comes before what is in it
		if !u.covers(p) {
			u.folders, u.keys[u.key(p)] = append(u.folders, p), true
		}
	}
	if caseInsensitive { // "Work/api" comes before "work"
		u.folders = slices.DeleteFunc(u.folders, func(p string) bool {
			delete(u.keys, u.key(p))
			in := u.covers(p)
			if !in {
				u.keys[u.key(p)] = true
			}
			return in
		})
	}
	u.within = contract.NewWithin(u.folders, caseInsensitive)
	return u
}

func (u *useSet) key(p string) string {
	if u.fold {
		return fold(p)
	}
	return p
}

// covers reports whether p is at or below a folder of the list. A folder above one, and the rule files there, are only had.
func (u *useSet) covers(p string) bool {
	for p = u.key(p); !u.keys[p]; p = parentOf(p) {
		if p == "" {
			return false
		}
	}
	return true
}

// has is the rule of the contract. folder: p is a folder, or a delete.
func (u *useSet) has(p string, folder bool) bool { return u.within.Has(p, folder) }

// projectsHere is what the engine knows of the list. Its goroutine owns all but used.
type projectsHere struct {
	// used is the list as the space compares names: by the letter, and folded. nil: this device has the whole linked folder.
	used atomic.Pointer[[2]*useSet]
	// brought are the folders of spaceMeta.Coming of which this process has all entries: they are here, or wait.
	brought map[string]bool

	besideHere // what stands beside the projects here (used_beside.go)
	keptHere   // what went from the projects here, and what waits (used_kept.go)
}

// mine is the list now, nil when this device has the whole linked folder. Any goroutine may ask.
func (e *engine) mine() *useSet {
	both := e.used.Load()
	switch {
	case both == nil:
		return nil
	case e.s.id.caseInsensitive(e.ns):
		return both[1]
	}
	return both[0]
}

// within is the list for a question to the router, nil for everything.
func (e *engine) within() []string {
	if u := e.mine(); u != nil {
		return u.folders
	}
	return nil
}

// Elsewhere is the data layer's question (contract.SyncerData).
func (s *Syncer) Elsewhere(ns, p string, dir bool) bool {
	e := s.engine(ns)
	if e == nil {
		return s.deps.OnlyUsed && s.deps.Role != contract.DeviceLaptop // nobody can say
	}
	return e.notHere(p, dir)
}

// notHere reports a path that is no part of this server's projects. Any goroutine may ask.
func (e *engine) notHere(p string, dir bool) bool {
	u := e.mine()
	return u != nil && !u.has(p, dir)
}

// loadUsed takes the list from the disk as the engine starts. A new server has none of the projects; one that has records and
// no list yet has the whole linked folder.
func (e *engine) loadUsed() {
	e.brought, e.besideHere = map[string]bool{}, besideHere{}
	if !e.s.deps.OnlyUsed || e.laptop() {
		if e.meta.Used != nil { // the sessions were switched on: the rest of the folder comes as in a first copy
			e.meta.Used, e.meta.Coming, e.meta.Materialized, e.metaDirty = nil, nil, false, true
		}
		return
	}
	e.outside.elsewhere = e.notHere
	if e.meta.Used == nil {
		e.meta.Used, e.metaDirty = []string{}, true
		if len(e.recs) > 0 {
			e.meta.Used = []string{""}
		}
	}
	e.shareUsed()
}

func (e *engine) shareUsed() {
	e.used.Store(&[2]*useSet{newUseSet(e.meta.Used, false), newUseSet(e.meta.Used, true)})
}

// setUsed saves the list, and what of it is still to come, before anything goes by it.
func (e *engine) setUsed(used, coming []string) error {
	was, wasComing, wasBeside := e.meta.Used, e.meta.Coming, e.meta.Beside
	ci := e.s.id.caseInsensitive(e.ns)
	e.meta.Used, e.meta.Coming, e.metaDirty = newUseSet(used, ci).folders, newUseSet(coming, ci).folders, true
	e.meta.Beside = slices.DeleteFunc(slices.Clone(wasBeside), func(p string) bool { return !slices.Contains(e.meta.Used, p) })
	if e.persist(); e.metaDirty {
		e.meta.Used, e.meta.Coming, e.meta.Beside = was, wasComing, wasBeside
		return contract.NewError(contract.CodeUnavailable, "sync: the list of the projects on this server could not be saved")
	}
	e.shareUsed()
	e.log.Info("the projects on this server", "projects", e.meta.Used, "coming", e.meta.Coming)
	return nil
}

// The questions to the router.

// readIndex reads the index within a list, page by page, until more says that it has enough. It gives more only what belongs to
// the list, whatever the router sent.
func (e *engine) readIndex(ctx context.Context, within []string, limit int, more func([]contract.Entry) bool) error {
	rule, cursor := contract.NewWithin(within, e.s.id.caseInsensitive(e.ns)), ""
	for {
		page, err := e.hubIndex(ctx, contract.IndexOptions{Cursor: cursor, Limit: limit, Within: within})
		if err != nil {
			return err
		}
		mine := slices.DeleteFunc(slices.Clone(page.Entries), func(en contract.Entry) bool { return !rule.Has(en.Path, en.Kind == contract.EntryDir) })
		if !more(mine) || page.NextCursor == nil || *page.NextCursor == "" || len(page.Entries) == 0 {
			return nil
		}
		cursor = *page.NextCursor
	}
}

// hubName is what the router has under a name.
type hubName struct {
	entry *contract.Entry // nil: nothing
	git   *contract.Entry // the .git in it
}

// inHub asks the router for the name p, in any spelling that is the same one in this space. It asks for the .git in it, so a
// folder with many files costs one short answer: that .git comes after no more than the folders above it and their rule files.
func (e *engine) inHub(ctx context.Context, p string) (h hubName, err error) {
	u := newUseSet([]string{p}, e.s.id.caseInsensitive(e.ns))
	git := joinPath(p, ".git")
	limit := 3*(strings.Count(git, "/")+1) + 3
	err = e.readIndex(ctx, []string{git}, limit, func(entries []contract.Entry) bool {
		for _, en := range entries {
			switch u.key(en.Path) {
			case u.key(p):
				h.entry = &en
			case u.key(git):
				h.git = &en
				return false
			}
		}
		return true
	})
	if err != nil || h.entry != nil {
		return h, err
	}
	// No folder. A file of that name is no folder above the .git, so it has a question of its own.
	err = e.readIndex(ctx, []string{p}, limit, func(entries []contract.Entry) bool {
		for _, en := range entries {
			if u.key(en.Path) == u.key(p) {
				h.entry = &en
			}
		}
		return h.entry == nil
	})
	return h, err
}

// A job brings its project.

// Use brings the project that a folder of a space lies in (contract.Syncer).
func (s *Syncer) Use(ctx context.Context, ns, folder string) error {
	if !s.deps.OnlyUsed || s.deps.Role == contract.DeviceLaptop {
		return ctx.Err()
	}
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	if folder = strings.Trim(folder, "/"); folder == "." {
		folder = ""
	}
	if folder = nfc(folder); folder != "" && pathRule(folder) != "" {
		return contract.NewError(contract.CodeInvalidRequest, "sync: "+folder+" is no folder of the space").WithDetails(map[string]any{"path": folder})
	}
	return e.callFirst(ctx, func(ctx context.Context) error { return e.use(ctx, folder) })
}

func (e *engine) use(ctx context.Context, folder string) error {
	if err := e.checkActive(); err != nil {
		return err
	}
	e.setPulled(false)
	if err := e.ensureRoot(); err != nil {
		return err
	}
	if !e.s.id.known() {
		return errNoWelcome
	}
	if !e.meta.Materialized { // the list and the rule files of the linked folder
		if err := e.materialize(ctx); err != nil {
			return err
		}
	}
	projects, there, err := e.projectsOf(ctx, folder)
	if err != nil {
		return err
	}
	if !there {
		return e.onlyHere(ctx, folder)
	}
	missing := func() []string {
		return slices.DeleteFunc(slices.Clone(projects), func(p string) bool { return e.mine().covers(p) })
	}
	if slices.ContainsFunc(missing(), func(p string) bool { return e.standsHere(p) || e.staysNear(p) != nil }) {
		e.wanted = newUseSet(missing(), e.mine().fold)
		_, err := e.lookAround(ctx)
		if e.wanted = nil; err != nil {
			return err
		}
	}
	for _, p := range missing() {
		if err := e.staysNear(p); err != nil {
			return err
		}
	}
	in := newUseSet(projects, e.mine().fold)
	e.dropLeftRules(in.covers)
	e.retryUnsafeIn(in)
	if n := len(e.meta.Beside); n > 0 { // a job uses them now
		e.meta.Beside = slices.DeleteFunc(slices.Clone(e.meta.Beside), in.covers)
		e.metaDirty = e.metaDirty || len(e.meta.Beside) < n
	}
	if news := missing(); len(news) > 0 {
		var entries []contract.Entry
		if err := e.readIndex(ctx, news, contract.PageMax, func(page []contract.Entry) bool {
			entries = append(entries, page...)
			return true
		}); err != nil {
			return err
		}
		if err := e.fitsHere(folder, entries); err != nil {
			return err
		}
		list := newUseSet(slices.Concat(e.meta.Used, news), e.mine().fold).folders
		if contract.WithinChars(list) > contract.ServerProjectsMaxChars {
			return contract.Errorf(contract.CodeTooLarge, "%s has too many projects to take another one.", e.deviceName()).
				WithDetails(map[string]any{"limitName": "serverProjectsMaxChars"})
		}
		if err := e.setUsed(list, slices.Concat(e.meta.Coming, news)); err != nil {
			return err
		}
		err = e.write(ctx, news, entries)
	} else {
		err = e.bring(ctx)
	}
	if err == nil {
		err = e.whole(ctx, folder, projects)
	}
	if err != nil && !contract.IsCode(err, contract.CodeInsufficientStorage) {
		return err
	}
	return cmp.Or(e.stillComes(folder, in), err)
}

// whole looks for all of the projects on this disk before Use says yes. What was refused or failed too often before is tried now, and
// so is what a program moved to a place that stays out, and what came while a drive was away. A file that a program deleted is its
// work. An error that is not retryable says what somebody has to do here first.
func (e *engine) whole(ctx context.Context, folder string, projects []string) error {
	in := newUseSet(projects, e.mine().fold)
	var gone []string
	for looked := false; ; looked = true {
		if err := e.fetchHeld(in); err != nil {
			return err
		}
		if len(e.refetch) > 0 {
			if err := e.fetchPaths(ctx); err != nil && !contract.IsCode(err, contract.CodeInsufficientStorage) { // stillComes says that
				return err
			}
		}
		if gone = e.absent(in); len(gone) == 0 || looked {
			break
		}
		out, err := e.lookAround(ctx)
		if err == nil && e.suddenlyEmpty(out) {
			err = e.fillAgain()
		}
		if err != nil {
			return err
		}
		moved, came := e.wentApart(), e.cameMeanwhile()
		for _, p := range slices.DeleteFunc(e.absent(in), func(p string) bool {
			r := e.recs[p]
			return r.observed() && !came(p) && (e.away(p, r.Local) || !moved(p) && (e.mine().covers(p) || e.staysOut(p)))
		}) {
			e.fetchAgain(p)
		}
	}
	server, refused := e.deviceName(), e.refusedHere(in)
	stuck := func(p, format string) error {
		return contract.Errorf(contract.CodeInvalidState, format, p, server).WithDetails(map[string]any{"path": p})
	}
	taken := false
	for _, p := range gone {
		at, r := newUseSet([]string{p}, in.fold), e.recs[p]
		project := projects[slices.IndexFunc(projects, func(q string) bool { return newUseSet([]string{q}, in.fold).has(p, true) })]
		switch _, err := e.lstatPath(p); {
		case err != nil: // a link is in the way
			refused = append(refused, p)
		case !r.observed():
			return e.onItsWay(folder)
		case e.away(p, r.Local) && r.Local.Mounted:
			return stuck(project, "%s lies on a disk that is not connected to %s. Connect it there, then start again.")
		case e.away(p, r.Local):
			return stuck(project, "Another disk is mounted over %s on %s. Disconnect it there, then start again.")
		case r.Kind == contract.EntryDir && (at.covers(folder) || at.covers(project)):
			taken = true
		}
	}
	if len(refused) > 0 {
		p := slices.Min(refused)
		return contract.Errorf(contract.CodeInvalidState, "%s cannot write %s: its folder does not allow it. Change that there, then start again.", server, p).
			WithDetails(map[string]any{"path": p})
	}
	if taken {
		return contract.Errorf(contract.CodeUnavailable, "%s is not on %s any more: a program moved or deleted it there.", projectText(folder), server)
	}
	return nil
}

// absent lists what the router has of a list, and what belongs on this disk, that is not there.
func (e *engine) absent(in *useSet) (out []string) {
	names := map[string][]string{}
	for p, r := range e.recs {
		if !r.remote() || !in.has(p, r.Kind == contract.EntryDir) || r.Data && e.handing || !r.observed() && !e.wanting(p, r) {
			continue
		}
		dir := parentOf(p)
		if names[dir] == nil {
			names[dir] = append(e.dirNames(dir), "")
			sort.Strings(names[dir])
		}
		if _, there := slices.BinarySearch(names[dir], baseOf(e.localPath(p))); there {
			continue
		}
		var up *unsafePathError
		if st, err := e.lstatPath(p); (err == nil && st.Kind == kindNone || errors.As(err, &up)) && !e.packedAway(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// cameMeanwhile tells which files and folders that are out of sight came while a drive was away, or while one lay over their folder: a file
// of that folder is in sight and older. Of a folder that went with a drive nobody can say it, since it can be the drive.
func (e *engine) cameMeanwhile() func(p string) bool {
	var oldest map[string]int64 // of the files in sight, by folder
	return func(p string) bool {
		for ; p != ""; p = parentOf(p) {
			r := e.recs[p]
			if e.mine() == nil || !r.observed() || !e.away(p, r.Local) || r.Data && e.handing || r.Kind == contract.EntryDir && r.Local.Mounted {
				return false
			}
			if oldest == nil {
				oldest = map[string]int64{}
				for q, s := range e.recs {
					if s.observed() && s.Kind != contract.EntryDir && !e.away(q, s.Local) {
						d := parentOf(q)
						oldest[d] = min(s.Version, cmp.Or(oldest[d], s.Version))
					}
				}
			}
			if v := oldest[parentOf(p)]; v > 0 && v < r.Version {
				return true
			}
		}
		return false
	}
}

// projectsOf are the project around a folder, as the router spells it, and for a worktree the one that has its repository.
// there is false when the router has no such folder.
func (e *engine) projectsOf(ctx context.Context, folder string) (projects []string, there bool, err error) {
	for next := []string{folder}; len(next) > 0; next = next[1:] {
		p, git, ok, err := e.projectAround(ctx, next[0])
		if err != nil {
			return nil, false, err
		}
		if !ok || slices.Contains(projects, p) {
			if len(projects) == 0 {
				return nil, false, nil
			}
			continue // the repository of a worktree is on another computer only
		}
		projects = append(projects, p)
		if git == nil || git.Kind != contract.EntryFile {
			continue
		}
		text, err := e.syncedText(ctx, git.Path, &record{ContentID: git.ContentID})
		if err != nil {
			return nil, false, err
		}
		if dir, ok := e.gitdir(git.Path, text); ok {
			if at, _, in := gitDirOf(e.spacePath(dir)); in {
				next = append(next, parentOf(at))
			}
		}
	}
	return projects, true, nil
}

// projectAround is the outermost folder at or above folder with a .git, but for the linked folder, or else folder itself.
func (e *engine) projectAround(ctx context.Context, folder string) (p string, git *contract.Entry, there bool, err error) {
	for i := 0; i < len(folder); {
		if n := strings.IndexByte(folder[i:], '/'); n >= 0 {
			i += n
		} else {
			i = len(folder)
		}
		h, err := e.inHub(ctx, folder[:i])
		if err != nil || h.entry == nil || h.entry.Kind != contract.EntryDir {
			return "", nil, false, err
		}
		if p = h.entry.Path; h.git != nil {
			return p, h.git, true, nil
		}
		i++
	}
	return p, nil, true, nil
}

// spacePath is the path in the space of an absolute path on this disk, "" for one outside the linked folder.
func (e *engine) spacePath(abs string) string {
	for _, root := range []string{e.fs.root, e.root} {
		if rel, ok := strings.CutPrefix(filepath.Clean(abs), filepath.Clean(root)+string(filepath.Separator)); ok {
			return nfc(filepath.ToSlash(rel))
		}
	}
	return ""
}

// standsHere reports whether the disk has something of its own at p or in its way, which nobody looked at yet.
func (e *engine) standsHere(p string) bool {
	for i := 0; i <= len(p); i++ {
		if i < len(p) && p[i] != '/' {
			continue
		}
		st, err := e.lstatPath(p[:i])
		if err != nil || st.Kind == kindNone {
			return err != nil
		}
		if st.Kind != kindDir || i > 0 && e.notHere(p[:i], true) {
			return true
		}
	}
	return true
}

// lookAround looks at the whole folder and settles what stands beside the projects. Nothing is sent, so the next round does.
func (e *engine) lookAround(ctx context.Context) (*scanOut, error) {
	clear(e.said) // the router is asked again for each name that is taken
	e.fullDue = true
	for {
		out, err := e.look(true, nil)
		if err != nil {
			return nil, err
		}
		if again, err := e.beside(ctx, out); err != nil || !again {
			return out, err
		}
	}
}

// staysNear is the error for a project when something of its name stays out here.
func (e *engine) staysNear(p string) error {
	in := newUseSet([]string{p}, e.mine().fold)
	for _, q := range slices.Sorted(maps.Keys(e.apart)) {
		if in.covers(q) || newUseSet([]string{q}, in.fold).covers(p) {
			reason, from := e.apart[q].reason, e.cameFrom(q)
			details := map[string]any{"path": q, "reason": reason}
			if from != "" {
				details["from"] = from
			}
			return contract.NewError(contract.CodeAlreadyExists, e.staysText(q, reason, from)).WithDetails(details)
		}
	}
	return nil
}

// onlyHere answers for a folder that the router does not have: a job made it here and it still has to go up, or it is gone.
func (e *engine) onlyHere(ctx context.Context, folder string) error {
	e.pullForced = true
	if err := e.pull(ctx); err != nil { // what another device deleted goes from this disk first
		return err
	}
	out, err := e.lookAround(ctx)
	if err != nil {
		return err
	}
	if err := e.staysNear(folder); err != nil {
		return err
	}
	in := newUseSet([]string{folder}, e.mine().fold)
	for p, it := range out.items {
		if it.st.Kind != kindDir && in.covers(p) {
			return nil
		}
	}
	for p := range out.big {
		if in.covers(p) {
			return nil
		}
	}
	return contract.NewError(contract.CodeNotFound, folder+" is not in your folder any more. Was it renamed?").WithDetails(map[string]any{"path": folder})
}

// lacking are the bytes of the entries that this disk does not have, but for what the data layer brings.
func (e *engine) lacking(entries []contract.Entry) (n int64) {
	for _, en := range entries {
		if e.private(en.Path) {
			continue // it never comes
		}
		if r := e.recs[en.Path]; en.Kind == contract.EntryFile && !(en.Data && e.handing) && !(r.observed() && r.Version == en.Version) {
			n += en.Size - e.partSize(en)
		}
	}
	return n
}

// fitsHere refuses what would take more than machineSpaceMaxPercent of the free space.
func (e *engine) fitsHere(folder string, entries []contract.Entry) error {
	need := e.lacking(entries)
	free, err := diskFree(e.fs)
	if err != nil || need == 0 || need*100 <= free*contract.MachineSpaceMaxPercent {
		return nil
	}
	server := e.deviceName()
	return contract.Errorf(contract.CodeInsufficientStorage,
		"%s has %s. %s has %s free and takes at most %d %% of it. Free room outside your folder on %s, or use another machine.",
		projectText(folder), sizeText(need), server, sizeText(free), contract.MachineSpaceMaxPercent, server).WithDetails(spaceDetails(need, free))
}

func spaceDetails(need, free int64) map[string]any {
	return map[string]any{"spaceBytes": need, "freeBytes": free, "limitName": "machineSpaceMaxPercent"}
}

func projectText(p string) string {
	if p == "" {
		return "Your folder"
	}
	return p
}

// sizeText is a size as a person reads it.
func sizeText(n int64) string {
	size, unit := float64(n), "bytes"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if size < 1000 {
			break
		}
		size, unit = size/1000, u
	}
	if unit == "bytes" || size >= 10 {
		return fmt.Sprintf("%.0f %s", size, unit)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", size, unit), ".0", "", 1)
}

// stillComes is the error while something of the projects waits, one after which the caller asks again.
func (e *engine) stillComes(folder string, in *useSet) error {
	e.settleComing()
	left, full := int64(0), false
	for p := range e.noSpace {
		full = full || in.has(p, true)
	}
	if full {
		for p, it := range e.deferred {
			if in.has(p, true) && it.entry != nil {
				left += it.entry.Size
			}
		}
		free, _ := diskFree(e.fs)
		err := contract.Errorf(contract.CodeInsufficientStorage, "The disk of %s is full, and %s of %s is not there yet. It goes on once there is room.",
			e.deviceName(), sizeText(left), projectText(folder)).WithDetails(spaceDetails(left, free))
		err.Retryable = true
		return err
	}
	if e.waitsIn(in) {
		return e.onItsWay(folder)
	}
	return nil
}

func (e *engine) onItsWay(folder string) error {
	return contract.Errorf(contract.CodeUnavailable, "%s is still on its way to %s.", projectText(folder), e.deviceName())
}

// refusedHere lists the versions for paths of the list that this disk may not write until somebody changes something here.
func (e *engine) refusedHere(in *useSet) []string {
	return slices.DeleteFunc(e.warnedKeys(contract.WarnUnsafePath), func(p string) bool {
		rule := e.unsafeRule(p)
		return !in.has(p, true) || rule != "" && rule != "no_permission"
	})
}

// failedRules are the rules of the warnings for what failed too often. Full scans try it again, as they do with what refusedHere lists.
var failedRules = []string{"write_failed", "blob_missing", "in_use", "git_locked"}

// waitsIn reports whether a version for a path of the list still waits to be written here.
func (e *engine) waitsIn(in *useSet) bool {
	if len(e.refusedHere(in)) > 0 || slices.ContainsFunc(e.warnedKeys(contract.WarnUnsafePath), func(p string) bool {
		return in.has(p, true) && slices.Contains(failedRules, e.unsafeRule(p))
	}) {
		return true
	}
	for p := range e.deferred {
		if in.has(p, true) {
			return true
		}
	}
	for p := range e.refetch {
		if in.has(p, true) {
			return true
		}
	}
	return false
}

// toBring are the projects of which the router was not asked for the entries yet, since this process started.
func (e *engine) toBring() []string {
	return slices.DeleteFunc(slices.Clone(e.meta.Coming), func(p string) bool { return e.brought[p] })
}

// bring goes on with projects that are on the list and not here: a restart or a cut line came in between. No delete is worked out
// from the answer, and the position in the feed stays.
func (e *engine) bring(ctx context.Context) error {
	folders := e.toBring()
	if len(folders) == 0 {
		return nil
	}
	var entries []contract.Entry
	if err := e.readIndex(ctx, folders, contract.PageMax, func(page []contract.Entry) bool {
		entries = append(entries, page...)
		return true
	}); err != nil {
		return err
	}
	return e.write(ctx, folders, entries)
}

// write puts the entries of folders on the disk, as any first copy.
func (e *engine) write(ctx context.Context, folders []string, entries []contract.Entry) error {
	var items []applyItem
	for i := range entries {
		en := &entries[i]
		if r := e.recs[en.Path]; en.Path == "" || r != nil && r.Version == en.Version && (r.Data || !en.Data || !e.handing) {
			continue
		}
		op := contract.OpPut
		if en.Kind == contract.EntryDir {
			op = contract.OpMkdir
		}
		items = append(items, applyItem{seq: en.Version, path: en.Path, op: op, entry: en, writer: en.DeviceID})
	}
	items = slices.DeleteFunc(items, e.skip)
	if err := e.applyItems(ctx, items); err != nil {
		if err = e.waitForRoom(items, err); err != nil {
			return err
		}
	}
	for _, p := range folders {
		e.brought[p] = true
	}
	e.settleComing()
	return nil
}

// waitForRoom has the rest of a project wait when err says that the disk is full, all of it for the room that all of it needs:
// the round goes on, for the other projects. Without the rule files above a project it does not, as nothing may go up then.
func (e *engine) waitForRoom(items []applyItem, err error) error {
	if len(e.meta.Coming) == 0 || !contract.IsCode(err, contract.CodeInsufficientStorage) {
		return err
	}
	var entries []contract.Entry
	for _, it := range items {
		if it.entry != nil {
			entries = append(entries, *it.entry)
		}
	}
	need, next := e.lacking(entries), e.clock().Now().Add(e.s.opts.FullRescanInterval)
	rest := slices.Clone(items)
	for i := range rest {
		if !rest[i].block {
			rest[i].tries, rest[i].next, rest[i].need = max(rest[i].tries, 1), next, need
		}
	}
	e.keepWaiting(rest)
	u := e.mine()
	for p := range e.deferred {
		if isRuleFile(p) && !u.covers(p) {
			return err
		}
	}
	return nil
}

// settleComing takes off the mark of what came: nothing of it waits.
func (e *engine) settleComing() {
	rest := slices.DeleteFunc(slices.Clone(e.meta.Coming), func(p string) bool {
		return e.brought[p] && !e.waitsIn(newUseSet([]string{p}, e.s.id.caseInsensitive(e.ns)))
	})
	if len(rest) == len(e.meta.Coming) {
		return
	}
	for _, p := range e.meta.Coming {
		if !slices.Contains(rest, p) {
			delete(e.brought, p)
		}
	}
	e.meta.Coming, e.metaDirty = rest, true
}

// takesAway reports that with rec another device deleted or moved the folder of a project here, or one above it. The entry of that
// project ends right there, before a new project under the old name comes in the same feed.
func (e *engine) takesAway(rec contract.ChangeRecord) bool {
	u := e.mine()
	return u != nil && rec.DeviceID != e.deviceID() && slices.ContainsFunc(rec.Items, func(it contract.ChangeItem) bool {
		return it.Op == contract.OpDelete && !isRuleFile(it.Path) && u.has(it.Path, true) && !u.covers(parentOf(it.Path))
	})
}

// trimUsed takes the entries off the list of which nothing is left, once the feed is read to its end or up to such a delete (cut): the
// router has nothing there, nothing waits, and nothing that is on this disk would sync. What git ignores stays there. The folders above
// them and the rule files there go from this disk with the last of them. The router keeps those.
func (e *engine) trimUsed(cut bool) {
	if e.fs == nil || !cut && e.feedPos < e.headSeq() {
		return
	}
	e.dropLeftRules(func(p string) bool {
		file, err := e.lstatPath(p)
		dir, err2 := e.lstatPath(ruledBy(p))
		return err == nil && err2 == nil && (file.Kind != kindNone && e.mine() != nil || dir.Kind == kindNone)
	})
	u := e.mine()
	if u == nil {
		return
	}
	e.settleComing()
	gone := map[string]string{}
	for _, p := range u.folders {
		if p != "" && !e.recs[p].remote() && !slices.Contains(e.meta.Coming, p) && !e.waitsIn(newUseSet([]string{p}, u.fold)) {
			gone[u.key(p)] = p
		}
	}
	for p, r := range e.recs {
		for p = u.key(p); len(gone) > 0 && r.remote() && p != ""; p = parentOf(p) {
			delete(gone, p)
		}
	}
	if maps.DeleteFunc(gone, func(_, p string) bool { return !e.nothingSyncs(p) }); len(gone) == 0 {
		return
	}
	left := newUseSet(slices.DeleteFunc(slices.Clone(u.folders), func(p string) bool { return gone[u.key(p)] != "" }), u.fold)
	var off []string
	for p, r := range e.recs {
		if left.has(p, r.Kind == contract.EntryDir) {
			continue
		}
		if st, err := e.lstatPath(p); err != nil || st.Kind != kindNone && r.observed() && !e.staysOut(p) && !e.asSynced(p, st, r) {
			return // changed here: it goes up first
		}
		off = append(off, p)
	}
	e.leaveRulesOf(off)
	if e.setUsed(left.folders, e.meta.Coming) != nil {
		return
	}
	sort.Sort(sort.Reverse(sort.StringSlice(off))) // what is in a folder comes before it
	for _, p := range off {
		name, r := e.localPath(p), e.recs[p]
		switch {
		case !r.observed() || e.staysOut(p):
		case r.Kind != contract.EntryDir:
			_ = e.fs.remove(name, false)
		default:
			if names := e.dirNames(p); !slices.ContainsFunc(names, func(n string) bool { return !disposable(n) }) {
				for _, n := range names {
					_ = e.fs.remove(joinPath(name, n), false)
				}
			}
			_ = e.removeDir(name) // what is not Lunafold's stays, and the folder with it
		}
	}
	for _, p := range off {
		e.delRec(p)
	}
	e.persist()
}

// nothingSyncs reports that no file at or below p would go up: there is none, or a rule leaves it out.
func (e *engine) nothingSyncs(p string) bool {
	st, err := e.lstatPath(p)
	if err != nil || st.Kind == kindNone {
		return err == nil
	}
	fr, out := e.upRules.frame(parentOf(p))
	if e.rulesUnread(parentOf(p)) {
		return false
	}
	if out || e.upRules.decideIn(fr, p, st.Kind == kindDir).excluded {
		return true
	}
	there := e.lookInto(p, e.localPath(p), st, fr)
	known := true
	there.each(func(s *stray) { known = known && !s.unread })
	return known && there.files == 0
}

// What git ignored in a folder that another device deleted stays on this disk, and stays out of the sync: the text of the rule files
// that went with the folder goes on counting for uploads (ruleData), until the folder is gone or something of the space is there again
// (leftout.go). On a server with a list of projects: until a file is there again, or the next job brings a project there.

// ruledBy is the folder that rule file p speaks of.
func ruledBy(p string) string {
	if dir, ok := strings.CutSuffix(p, gitExcludeRel); ok {
		return strings.TrimSuffix(dir, "/")
	}
	return parentOf(p)
}

// leaveRules keeps the text of the rule files whose folder goes with these changes.
func (e *engine) leaveRules(items []applyItem) {
	var dirs, rules, ruled, others []string
	gone, has, with := map[string]bool{}, map[string]bool{}, map[string]bool{} // has: the folders that still have a file of the space after these changes
	for _, it := range items {
		with[it.path] = isRuleFile(it.path) && e.goesWithOthers(it, items)
		if gone[it.path] = it.op == contract.OpDelete; gone[it.path] {
			if dirs = append(dirs, it.path); isRuleFile(it.path) && ruledBy(it.path) != "" {
				rules, ruled = append(rules, it.path), append(ruled, ruledBy(it.path))
			}
		} else if e.replaces(it) {
			others = append(others, it.path)
		}
	}
	if len(others) > 0 {
		for p := range e.recs {
			if isRuleFile(p) && underAny(p, others) {
				dirs = append(dirs, ruledBy(p))
			}
		}
	}
	e.leaveRulesOf(dirs)
	maps.DeleteFunc(with, func(_ string, goes bool) bool { return !goes })
	if len(rules)+len(with) == 0 || e.mine() != nil {
		return
	}
	note := func(p string, kind contract.EntryKind) {
		for d := parentOf(p); kind != contract.EntryDir && !isRuleFile(p) && !gone[p] && d != "" && !has[d]; d = parentOf(d) {
			has[d] = true
		}
	}
	for p, r := range e.recs {
		if r.remote() && underAny(p, ruled) && !e.lineKeeps(p, r.Kind == contract.EntryDir) { // what synced before a line named it is not of the space here any more
			note(p, r.Kind)
		}
	}
	for _, it := range items {
		if it.entry != nil {
			note(it.path, it.entry.Kind)
		}
	}
	// One that goes alone was deleted for itself, and says nothing any more. But a folder can go in several changes, with hours in between,
	// and then its rule files come after every other file in it (shapeDeletes). .git/info/exclude goes with its .git.
	news := false
	for _, p := range rules {
		if gone[p] && (baseOf(p) == baseOf(gitExcludeRel) || !has[ruledBy(p)]) {
			news = e.leaveRule(p) || news
			delete(with, p)
		}
	}
	for p := range with { // all of them first: one can name what is in the folder of another
		news = e.leaveRule(p) || news
	}
	if news {
		e.endLeftRules(func(p string) bool { return with[p] })
		e.persist() // before the files go
	}
}

// goesWithOthers reports whether the rule file of it goes, or has nothing in it any more, together with other files of its folder: another device
// deleted them, or went to another branch. So nobody let in what the rules leave out here, also where something in the folder stays. One
// that had to wait here, or is asked for again, comes after the others, and nobody can say then whether it went alone.
func (e *engine) goesWithOthers(it applyItem, items []applyItem) bool {
	if it.writer == e.deviceID() || !e.comes(it) || it.op != contract.OpDelete && (it.entry == nil || it.entry.Kind != contract.EntryFile || it.entry.Size > 0) {
		return false
	}
	return it.tries > 0 || it.refetch || slices.ContainsFunc(items, func(o applyItem) bool {
		repo, isHead := strings.CutSuffix("/"+o.path, "/.git/HEAD")
		return isHead && o.writer != e.deviceID() && e.comes(o) && isUnder("/"+it.path, repo) ||
			o.op == contract.OpDelete && !isRuleFile(o.path) && !inGit(o.path) && isUnder(o.path, ruledBy(it.path))
	})
}

// leaveRulesOf keeps the text of the rule files in those of paths that are folders here.
func (e *engine) leaveRulesOf(paths []string) {
	news := false
	for _, dir := range paths {
		if r := e.recs[dir]; !r.observed() || r.Kind != contract.EntryDir {
			continue
		}
		for _, name := range []string{gitignoreName, lunafoldignoreName, gitExcludeRel} {
			news = e.leaveRule(joinPath(dir, name)) || news
		}
	}
	if news {
		e.persist() // before the files go
	}
}

// leaveRule keeps the text of rule file p, and reports whether it says anything.
func (e *engine) leaveRule(p string) bool {
	text := e.ruleLooks[p].was // it went a moment ago, in a commit before this one
	if string(text) == unknownRules {
		text = nil
	}
	if e.recs[p].observed() {
		if data, err := e.fs.readFile(e.localPath(p), maxRuleBytes); err == nil {
			text = data
		}
	}
	if len(text) == 0 {
		return false
	}
	if e.meta.LeftRules == nil {
		e.meta.LeftRules = map[string]string{}
	}
	e.meta.LeftRules[p], e.metaDirty = string(text), true
	return true
}

func (e *engine) dropLeftRules(when func(p string) bool) {
	n := len(e.meta.LeftRules)
	maps.DeleteFunc(e.meta.LeftRules, func(p, _ string) bool {
		if !when(p) {
			return false
		}
		delete(e.ruleLooks, p) // what it said before counts no more either (steady)
		return true
	})
	if len(e.meta.LeftRules) < n {
		e.metaDirty = true
		e.rulesChanged()
	}
}

// suddenlyEmpty reports whether a look found nothing at all in the linked folder, and files were in it that nobody deleted (state.md §9).
// Without a look (nil) it reads the names there now.
func (e *engine) suddenlyEmpty(out *scanOut) bool {
	if out == nil {
		names, err := readDirNames(e.fs.fd)
		out = &scanOut{rootSeen: err == nil, rootLen: len(names)}
	}
	return out.rootSeen && out.rootLen == 0 && e.hadFiles() && !e.forceGuard
}

// fillAgain has all that was in the linked folder of a server with a list come again. That is saved before the first file is there: after
// a restart in the middle, the others would look deleted.
func (e *engine) fillAgain() error {
	for p, r := range e.recs {
		if r.observed() && r.remote() && !e.away(p, r.Local) {
			e.fetchAgain(p)
			e.fullDue = true
		}
	}
	if len(e.refetch) == 0 {
		return nil // it is on a drive that is not there
	}
	e.log.Warn("nothing is left in the folder; it is filled again", "root", e.root)
	if e.persist(); len(e.dirtyRecs) > 0 {
		return contract.NewError(contract.CodeUnavailable, "sync: what comes again could not be saved")
	}
	return nil
}

// hadFiles reports whether an empty linked folder is no ordinary one: files were in it that nobody deleted, neither here nor on another device,
// which takes them from the records. A server with a list can take its last project away, and its first one comes long before the next look at
// the whole folder: it asks only its records.
func (e *engine) hadFiles() bool {
	if e.mine() == nil && !e.meta.HadFiles {
		return false
	}
	for _, r := range e.recs {
		if r.observed() && r.remote() && r.Kind != contract.EntryDir {
			return true
		}
	}
	return false
}
