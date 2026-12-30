package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const (
	historyUsage = "history <file or folder> [--all] [--json]"
	restoreUsage = "restore <file or folder> [version] [--yes] [--json]"
)

// past is one path of the linked folder with what the hub has of it (files-api.md §8.11).
type past struct {
	e     *Env
	api   *routerapi.Client
	files contract.Storage
	back  lfsync.Past
	space contract.LocalSpace
	arg   string // as the person wrote it: what we print works in the same terminal
	rel   string
	here  os.FileInfo // what lies there on this computer; nil: nothing
}

// pastVersion is a row of `history --json` of a file.
type pastVersion struct {
	Version int64  `json:"version"`
	At      int64  `json:"at"`
	Device  string `json:"device"`
	Size    int64  `json:"size"`
	Deleted bool   `json:"deleted"`
	Current bool   `json:"current"`

	entry *contract.Entry
}

// pastDelete is a row of what was deleted in a folder, and pastChange one of the files that changed in it.
type pastDelete struct {
	Path   string `json:"path"`
	At     int64  `json:"at"`
	Device string `json:"device"`
	Folder bool   `json:"folder"`
	Files  int    `json:"files"`
	Size   int64  `json:"size"`

	first int64 // the oldest delete that counts to it
}

type pastChange struct {
	Path    string `json:"path"`
	Version int64  `json:"version"`
	At      int64  `json:"at"`
	Device  string `json:"device"`
	Size    int64  `json:"size"`
}

type leftRow struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

const hubAway = "Your hub does not answer, so nothing was changed. Look at your connection, then run this again."

// pastErr says a refusal in one sentence. name is what it is about.
func pastErr(err error, name string) error {
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Code {
	case contract.CodeUnavailable:
		return errors.New(hubAway)
	case contract.CodeNotFound, contract.CodeBlobMissing, contract.CodeDigestMismatch:
		return fmt.Errorf("the content of this version of %s is gone from your hub, so nothing was changed. Take another version: lunafold history %s", statustext.Safe(name), shellWord(name))
	case contract.CodeInvalidPath:
		return fmt.Errorf("a Windows PC cannot have a file named %s. Bring it back on another computer", statustext.Safe(name))
	case contract.CodeParentNotDir:
		return fmt.Errorf("a folder on the way to %s is a file or a link now. Move that away, then run this again", statustext.Safe(name))
	case contract.CodeLocked:
		if ce.Details["database"] == true {
			return fmt.Errorf("%s is a database with files beside it (-wal or -journal). Close the programs that use it and move it and those files away, then run this again", statustext.Safe(name))
		}
		return fmt.Errorf("a program has %s open. Close it there, then run this again", statustext.Safe(name))
	case contract.CodeInsufficientStorage:
		return errors.New("this disk has no room for it, so nothing was changed. Make room, then run this again")
	case contract.CodeConflict:
		if ce.Details["folder"] == true {
			return fmt.Errorf("a folder has the name %s now. Rename it, then run this again", statustext.Safe(name))
		}
		return fmt.Errorf("%s changed at this moment, and what is there now stays. Run this again", statustext.Safe(name))
	}
	return err
}

// shellWord is a word that a shell takes as it is.
func shellWord(s string) string {
	if !strings.ContainsAny(s, " \t'\"\\$`!*?[](){}<>|&;#~") && !strings.HasPrefix(s, "-") {
		return statustext.Safe(s)
	}
	if strings.HasPrefix(s, "-") {
		s = "./" + s
	}
	return statustext.Safe("'" + strings.ReplaceAll(s, "'", `'\''`) + "'")
}

// goneAt is the place of a path in the linked folder. Neither the path nor the folders above it have to be there.
func goneAt(spaces []contract.LocalSpace, arg string) (contract.LocalSpace, string, error) {
	at, err := filepath.Abs(arg)
	if err != nil {
		return contract.LocalSpace{}, "", err
	}
	rest := ""
	for {
		// The last part can be a link itself. A folder above it that is one leads to where it is.
		st, err := os.Lstat(at)
		if rest != "" {
			st, err = os.Stat(at)
		}
		if err == nil && st.IsDir() || at == filepath.Dir(at) {
			break
		}
		rest, at = path.Join(filepath.Base(at), rest), filepath.Dir(at)
	}
	s, in, err := spaceOf(spaces, at)
	return s, norm.NFC.String(path.Join(in, rest)), err
}

// openPast finds the path and refuses what has no history here.
func (e *Env) openPast(ctx context.Context, arg string) (*past, error) {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	p := &past{e: e, api: api, arg: filepath.ToSlash(filepath.Clean(arg))}
	if p.space, p.rel, err = goneAt(cfg.Spaces, arg); err != nil {
		return nil, err
	}
	p.back = lfsync.Past{NS: p.space.SpaceID, Root: p.space.Path, DeviceName: cfg.DeviceName, Now: e.Now}
	if p.rel, err = p.back.Held(p.rel); err != nil {
		return nil, err
	}
	name := statustext.Safe(p.arg)
	segs := strings.Split(p.rel, "/")
	git := slices.IndexFunc(segs, func(s string) bool { return strings.EqualFold(s, ".git") })
	switch {
	case p.rel != "" && !lfsync.ValidPath(p.rel):
		return nil, fmt.Errorf("%s is no name that can be in your workspace", name)
	case p.space.Kept != nil && p.space.Kept.Outside(p.space.SpaceID, p.space.Path, p.rel):
		return nil, fmt.Errorf("%s is in a project that stays on this computer only, so your hub has no versions of it", name)
	case git >= 0:
		return nil, fmt.Errorf("%s is git's own, and one old file of it could break the repository. `git reflog` shows the commits that are still there. When all of .git is gone, bring back the folder it was in: lunafold restore %s",
			name, shellWord(p.shown(path.Join(segs[:git]...))))
	case contract.IsValuesFile(p.rel):
		return nil, fmt.Errorf("the values of %s are never in the file history. `lunafold values bring` takes the ones that your other computers have for this one", name)
	}
	if p.files, err = e.Components.Storage(node.StorageOptions{BaseURL: api.BaseURL, UserAgent: api.UserAgent, Token: api.Token, HTTPClient: e.HTTPClient}); err != nil {
		return nil, err
	}
	p.back.Storage = p.files
	if st, err := os.Lstat(filepath.Join(p.space.Path, filepath.FromSlash(p.rel))); err == nil {
		p.here = st
	}
	return p, nil
}

// shown is a path at, below or above the one that was asked for, as this terminal takes it.
func (p *past) shown(rel string) string {
	if rel == p.rel {
		return p.arg
	}
	if in, ok := strings.CutPrefix(rel, p.rel+"/"); ok || p.rel == "" {
		return path.Join(p.arg, cmp.Or(in, rel))
	}
	return filepath.ToSlash(filepath.Join(p.space.Path, filepath.FromSlash(rel)))
}

// current lists what the hub has now at and below the path; first: one page, whose first entry is the path's own.
func (p *past) current(ctx context.Context, first bool) (list []contract.Entry, err error) {
	opts := contract.IndexOptions{Prefix: p.rel}
	if first {
		opts.Limit = 1
	}
	for {
		page, err := p.files.Index(ctx, p.space.SpaceID, opts)
		if err != nil {
			return nil, err
		}
		for _, en := range page.Entries {
			if p.rel == "" || en.Path == p.rel || strings.HasPrefix(en.Path, p.rel+"/") {
				list = append(list, en)
			}
		}
		if page.NextCursor == nil || first {
			return list, nil
		}
		opts.Cursor = *page.NextCursor
	}
}

// versions lists the path's versions, the newest first, until enough says so.
func (p *past) versions(ctx context.Context, enough func([]pastVersion) bool) (list []pastVersion, more bool, err error) {
	opts := contract.HistoryOptions{Path: p.rel}
	for {
		page, err := p.files.History(ctx, p.space.SpaceID, opts)
		if err != nil {
			return nil, false, err
		}
		for _, v := range page.Versions {
			row := pastVersion{Version: v.Seq, At: v.CommittedAt, Device: v.DeviceName, Deleted: v.Entry == nil, Current: len(list) == 0 && v.Entry != nil, entry: v.Entry}
			if v.Entry != nil {
				row.Size = v.Entry.Size
			}
			list = append(list, row)
		}
		if page.NextBeforeSeq == nil {
			break
		}
		if enough(list) {
			return list, true, nil
		}
		opts.BeforeSeq = *page.NextBeforeSeq
	}
	if len(list) == 0 { // nobody changed it for a long time, so only the index has it (state.md §7.2)
		now, err := p.current(ctx, true)
		if err != nil {
			return nil, false, err
		}
		if len(now) > 0 && now[0].Path == p.rel {
			en := now[0]
			list = append(list, pastVersion{Version: en.Version, At: en.CommittedAt, Device: en.DeviceName, Size: en.Size, Current: true, entry: &en})
		}
	}
	return list, false, nil
}

// folder reports whether the path is a folder: the one here, or the newest thing that the hub knows there.
func (p *past) folder(list []pastVersion) bool {
	if p.here != nil {
		return p.here.IsDir()
	}
	i := slices.IndexFunc(list, func(v pastVersion) bool { return v.entry != nil })
	return i >= 0 && list[i].entry.Kind == contract.EntryDir
}

func (p *past) none() error {
	return fmt.Errorf("your hub has no version of %s: nothing with this name was in your workspace in the last days that it keeps", statustext.Safe(p.arg))
}

// eachDeleted goes through what was deleted at and below the path, the newest first, until fn says that it is enough.
func (p *past) eachDeleted(ctx context.Context, fn func(contract.DeletedItem) bool) error {
	opts := contract.DeletedOptions{Prefix: p.rel, Limit: contract.PageMax}
	for {
		page, err := p.files.Deleted(ctx, p.space.SpaceID, opts)
		if err != nil {
			return err
		}
		for _, it := range page.Items {
			if !fn(it) {
				return nil
			}
		}
		if page.NextCursor == nil {
			return nil
		}
		opts.Cursor = *page.NextCursor
	}
}

// runHistory is `lunafold history <file or folder>`.
func runHistory(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f, "all", "json")
	}
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"expected one file or folder"}
	}
	ctx = lfsync.WithRetryLimit(ctx, contract.OfflineAfterMs*time.Millisecond)
	p, err := e.openPast(ctx, pos[0])
	if err != nil {
		return err
	}
	_, all := f["all"]
	_, asJSON := f["json"]
	return pastErr(e.waits(func() error {
		var list []pastVersion
		var more bool
		if p.here == nil || !p.here.IsDir() {
			var err error
			if list, more, err = p.versions(ctx, func(l []pastVersion) bool { return !all && len(l) > contract.HistoryListRows }); err != nil {
				return err
			}
		}
		if p.folder(list) {
			return p.folderHistory(ctx, all, asJSON)
		}
		if len(list) == 0 {
			return p.none()
		}
		if !all && len(list) > contract.HistoryListRows {
			list, more = list[:contract.HistoryListRows], true
		}
		return p.fileHistory(list, more, asJSON)
	}), p.arg)
}

func (p *past) fileHistory(list []pastVersion, more, asJSON bool) error {
	e := p.e
	if asJSON {
		return e.printJSON(struct {
			Path     string        `json:"path"`
			Versions []pastVersion `json:"versions"`
			More     bool          `json:"more"`
		}{p.rel, list, more})
	}
	w := e.words()
	t := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(t, "Version\tWhen\tFrom\tSize\n")
	for _, v := range list {
		id, size := strconv.FormatInt(v.Version, 10), diskText(v.Size)
		if v.Deleted {
			id, size = "", "deleted"
		} else if v.entry.Kind == contract.EntryDir {
			size = "a folder"
		} else if v.Current {
			size += ", now"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", id, w.At(v.At), statustext.Safe(v.Device), size)
	}
	t.Flush()
	if more {
		e.printf("More: lunafold history %s --all\n", shellWord(p.arg))
	}
	how := " <version>"
	if p.here == nil {
		how = ""
	}
	e.printf("Bring one back: lunafold restore %s%s\n", shellWord(p.arg), how)
	return nil
}

func (p *past) folderHistory(ctx context.Context, all, asJSON bool) error {
	e := p.e
	rows, more, err := p.deletedRows(ctx, all)
	if err != nil {
		return err
	}
	changed := []pastChange{}
	if now, err := p.current(ctx, false); err != nil {
		return err
	} else {
		for _, en := range now {
			if en.Kind != contract.EntryDir && !strings.Contains("/"+en.Path, "/.git/") {
				changed = append(changed, pastChange{en.Path, en.Version, en.CommittedAt, en.DeviceName, en.Size})
			}
		}
	}
	slices.SortStableFunc(changed, func(a, b pastChange) int { return cmp.Compare(b.Version, a.Version) })
	if room := contract.HistoryListRows - len(rows); !all && len(changed) > room {
		changed, more = changed[:room], true
	}
	if asJSON {
		return e.printJSON(struct {
			Path    string       `json:"path"`
			Deleted []pastDelete `json:"deleted"`
			Changed []pastChange `json:"changed"`
			More    bool         `json:"more"`
		}{p.rel, rows, changed, more})
	}
	if len(rows)+len(changed) == 0 {
		return p.none()
	}
	w := e.words()
	t := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	if len(rows) > 0 {
		fmt.Fprintf(t, "Deleted\tWhen\tFrom\tSize\n")
	}
	for _, r := range rows {
		name, size := statustext.Safe(p.shown(r.Path)), diskText(r.Size)
		if r.Folder {
			name, size = name+"/", filesText(r.Files, r.Size)
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", name, w.At(r.At), statustext.Safe(r.Device), size)
	}
	if len(changed) > 0 {
		fmt.Fprintf(t, "Changed\tWhen\tFrom\tSize\n")
	}
	for _, c := range changed {
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", statustext.Safe(p.shown(c.Path)), w.At(c.At), statustext.Safe(c.Device), diskText(c.Size))
	}
	t.Flush()
	if more {
		e.printf("More: lunafold history %s --all\n", shellWord(p.arg))
	}
	if len(rows) > 0 {
		e.printf("Bring a deleted one back: lunafold restore %s\n", shellWord(p.shown(rows[0].Path)))
	}
	return nil
}

func filesText(files int, size int64) string {
	return statustext.Count(int64(files), "file", "files") + ", " + diskText(size)
}

// deletedRows are the deletes at and below the path. What went with a folder counts to the folder's row, as `restore` takes it.
func (p *past) deletedRows(ctx context.Context, all bool) (rows []pastDelete, more bool, err error) {
	rows = []pastDelete{}
	folders := map[string]int{} // the row of a deleted folder
	err = p.eachDeleted(ctx, func(it contract.DeletedItem) bool {
		dir, i := it.LastEntry.Kind == contract.EntryDir, -1
		for up := it.Path; up != "." && up != ""; up = path.Dir(up) {
			if at, ok := folders[up]; ok && rows[at].first-it.DeletedAt <= contract.RestoreGapMs {
				i = at // the topmost
			}
		}
		if i < 0 {
			if !all && len(rows) == contract.HistoryListRows {
				more = true
				return false
			}
			i = len(rows)
			rows = append(rows, pastDelete{Path: it.Path, At: it.DeletedAt, Device: it.DeviceName, Folder: dir, first: it.DeletedAt})
		}
		r := &rows[i]
		r.first = min(r.first, it.DeletedAt)
		if dir {
			if _, ok := folders[it.Path]; !ok {
				folders[it.Path] = i
			}
		} else {
			r.Files++
			r.Size += it.LastEntry.Size
		}
		return true
	})
	return rows, more, err
}

// runRestore is `lunafold restore <file or folder> [version]`.
func runRestore(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f, "yes", "json")
	}
	if err != nil {
		return err
	}
	var version int64
	if len(pos) == 2 {
		if version, err = strconv.ParseInt(pos[1], 10, 64); err != nil || version < 1 {
			return usageError{"a version is a number of the list of `lunafold history`"}
		}
	} else if len(pos) != 1 {
		return usageError{"expected one file or folder, and a version if you want an older one"}
	}
	ctx = lfsync.WithRetryLimit(ctx, contract.OfflineAfterMs*time.Millisecond)
	p, err := e.openPast(ctx, pos[0])
	if err != nil {
		return err
	}
	_, yes := f["yes"]
	_, asJSON := f["json"]
	var list []pastVersion
	if p.here == nil || !p.here.IsDir() {
		if p.here != nil && version == 0 {
			return fmt.Errorf("%s is there. `lunafold history %s` lists its versions, and `lunafold restore %s <version>` brings one back", statustext.Safe(p.arg), shellWord(p.arg), shellWord(p.arg))
		}
		err = e.waits(func() (err error) {
			list, _, err = p.versions(ctx, func(l []pastVersion) bool {
				return slices.ContainsFunc(l, func(v pastVersion) bool { return v.entry != nil && (version == 0 || v.Version == version) })
			})
			return err
		})
		if err != nil {
			return pastErr(err, p.arg)
		}
	}
	if version == 0 && p.folder(list) {
		return p.restoreFolder(ctx, yes, asJSON)
	}
	return p.restoreFile(ctx, list, version, asJSON)
}

// restored is what `restore --json` prints.
type restored struct {
	Path    string    `json:"path"`
	Version int64     `json:"version,omitempty"`
	Files   int       `json:"files"`
	Size    int64     `json:"size"`
	Kept    string    `json:"kept,omitempty"`
	Left    []leftRow `json:"left"`
}

func (p *past) restoreFile(ctx context.Context, list []pastVersion, version int64, asJSON bool) error {
	e, name := p.e, statustext.Safe(p.arg)
	if p.here != nil && p.here.IsDir() {
		return fmt.Errorf("%s is a folder now. A folder comes back as it was deleted: lunafold restore %s", name, shellWord(p.arg))
	}
	if len(list) == 0 {
		return p.none()
	}
	i := slices.IndexFunc(list, func(v pastVersion) bool { return v.Version == version || version == 0 && v.entry != nil })
	switch {
	case i < 0:
		return fmt.Errorf("%s has no version %d. `lunafold history %s` lists them", name, version, shellWord(p.arg))
	case list[i].entry == nil:
		return fmt.Errorf("version %d is the delete of %s itself. Take one with a size: lunafold history %s", version, name, shellWord(p.arg))
	case list[i].entry.Kind == contract.EntryDir:
		return fmt.Errorf("%s was a folder in version %d, and a folder comes back only as it was deleted", name, version)
	}
	v := list[i]
	kept, same, err := p.back.File(ctx, *v.entry, v.Version, list[0].entry)
	if err != nil {
		if kept != "" {
			fmt.Fprintf(e.Stderr, "A copy of what was there is %s.\n", statustext.Safe(p.beside(kept)))
		}
		return pastErr(err, p.arg)
	}
	out := restored{Path: p.rel, Version: v.Version, Files: 1, Size: v.Size, Kept: kept, Left: []leftRow{}}
	if asJSON {
		return e.printJSON(out)
	}
	if same {
		e.printf("%s is this version already.\n", name)
		return nil
	}
	e.printf("%s is back, as %s left it (%s).\n", name, statustext.Safe(v.Device), e.words().At(v.At))
	if kept != "" {
		e.printf("What was there is %s now.\n", statustext.Safe(p.beside(kept)))
	}
	return nil
}

// beside is a path in the folder of the one that was asked for.
func (p *past) beside(rel string) string { return path.Join(path.Dir(p.arg), path.Base(rel)) }

// lastDelete is what comes back of a folder: its last delete, and what the hub still has when the folder is gone here only.
func (p *past) lastDelete(ctx context.Context) (items []lfsync.PastItem, err error) {
	last := int64(-1)
	if p.here == nil {
		now, err := p.current(ctx, false)
		if err != nil {
			return nil, err
		}
		for _, en := range now {
			items = append(items, lfsync.PastItem{Entry: en, Seq: en.Version})
		}
		if len(items) > 0 {
			last = p.e.Now().UnixMilli()
		}
	}
	err = p.eachDeleted(ctx, func(it contract.DeletedItem) bool {
		if last >= 0 && last-it.DeletedAt > contract.RestoreGapMs {
			return false
		}
		last = it.DeletedAt
		items = append(items, lfsync.PastItem{Entry: it.LastEntry, Seq: it.DeletedSeq - 1})
		return true
	})
	return items, err
}

func (p *past) restoreFolder(ctx context.Context, yes, asJSON bool) error {
	e, name := p.e, statustext.Safe(p.arg)
	var items, risky []lfsync.PastItem
	servers := map[string]string{}
	err := e.waits(func() (err error) {
		if items, err = p.lastDelete(ctx); err != nil {
			return err
		}
		// A file that can run programs here and that a server wrote last (D-1404).
		var isServer map[string]bool
		for _, it := range items {
			if it.Entry.Kind == contract.EntryDir || !contract.IsProtectedFold(it.Entry.Path, contract.FoldWide) {
				continue
			}
			if isServer == nil {
				if isServer, err = p.servers(ctx); err != nil {
					return err
				}
			}
			by := cmp.Or(it.Entry.BytesFrom, it.Entry.DeviceID)
			if mine, known := isServer[by]; strings.HasPrefix(by, contract.IDPrefixDevice) && (mine || !known) {
				risky = append(risky, it)
				servers[it.Entry.Path] = it.Entry.DeviceName
			}
		}
		return nil
	})
	if err != nil {
		return pastErr(err, p.arg)
	}
	if p.space.Kept != nil {
		items = slices.DeleteFunc(items, func(it lfsync.PastItem) bool {
			return p.space.Kept.Outside(p.space.SpaceID, p.space.Path, it.Entry.Path)
		})
	}
	if len(items) == 0 {
		return fmt.Errorf("nothing was deleted in %s in the days that your hub keeps. A delete of the last seconds may still be on its way: `lunafold status` shows it", name)
	}
	count := func() (files int, size int64) {
		for _, it := range items {
			if it.Entry.Kind != contract.EntryDir {
				files, size = files+1, size+it.Entry.Size
			}
		}
		return files, size
	}
	files, size := count()
	left := []leftRow{}
	switch {
	case !yes && (!e.Interactive || asJSON):
		return fmt.Errorf("this brings %s back to %s. Run it again with --yes", filesText(files, size), name)
	case !yes:
		for _, it := range risky {
			fmt.Fprintf(e.Stderr, "%s can run programs on this computer, and %s wrote it.\n", statustext.Safe(p.shown(it.Entry.Path)), statustext.Safe(servers[it.Entry.Path]))
		}
		answer, err := e.ask(fmt.Sprintf("Bring %s back to %s? [y/N] ", filesText(files, size), name))
		if err != nil {
			return err
		}
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return nil
		}
	case len(risky) > 0:
		items = slices.DeleteFunc(items, func(it lfsync.PastItem) bool { _, ok := servers[it.Entry.Path]; return ok })
		for _, it := range risky {
			left = append(left, leftRow{it.Entry.Path, "it can run programs on this computer, and " + statustext.Safe(servers[it.Entry.Path]) + " wrote it. Run this in a terminal, without --yes, to take it too"})
		}
	}
	not, err := p.back.Folder(ctx, items)
	if err != nil {
		return pastErr(err, p.arg)
	}
	for _, l := range not {
		why := "something is there now, and it stays"
		if !l.There {
			why = leftWhy(l.Err)
		}
		left = append(left, leftRow{l.Path, why})
		items = slices.DeleteFunc(items, func(it lfsync.PastItem) bool {
			return it.Entry.Path == l.Path || strings.HasPrefix(it.Entry.Path, l.Path+"/")
		})
	}
	files, size = count()
	if asJSON {
		err = e.printJSON(restored{Path: p.rel, Files: files, Size: size, Left: left})
	} else {
		if files > 0 || len(left) == 0 {
			e.printf("%s (%s) back in %s.\n", statustext.Count(int64(files), "file is", "files are"), diskText(size), name)
		}
		for _, l := range left {
			e.printf("Not back: %s: %s.\n", statustext.Safe(p.shown(l.Path)), l.Why)
		}
	}
	if err == nil && files == 0 && len(left) > 0 {
		return errSilent
	}
	return err
}

func leftWhy(err error) string {
	if contract.IsCode(err, contract.CodeInvalidPath) || lfsync.NoLink(err) {
		return "this PC cannot have it. Bring it back on another computer"
	}
	return "its content is gone from your hub"
}

// servers says of each device whether it is a server.
func (p *past) servers(ctx context.Context) (map[string]bool, error) {
	list, err := p.api.Devices(ctx)
	if routerapi.Unreachable(err) {
		return nil, contract.NewError(contract.CodeUnavailable, "the hub does not answer")
	}
	is := map[string]bool{}
	for _, d := range list {
		is[d.DeviceID] = d.Kind == contract.DeviceMachine
	}
	return is, err
}
