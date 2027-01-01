package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const (
	historyUsage = "history [file or folder] [--all] [--json]"
	restoreUsage = "restore <file or folder> [version | --all] [--yes] [--json]"
)

// past is one path of the linked folder with what the hub has of it (files-api.md §8.11).
type past struct {
	e     *Env
	api   *routerapi.Client
	files contract.Storage
	back  lfsync.Past
	space contract.LocalSpace
	arg   string          // as the person wrote it: what we print works in the same terminal
	rel   string          // as this disk spells it
	asked string          // as the person spelled it
	here  os.FileInfo     // what lies there on this computer; nil: nothing
	repos map[string]bool // by .git folder: whether it is a repository on this computer (gitsOwn)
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
	gone  *contract.ChangeSigned // of a delete
}

// pastDelete is a row of what was deleted in a folder, and pastChange one of the files that changed in it. Version is the commit of
// the delete: with it `restore` brings back what went then.
type pastDelete struct {
	Path    string `json:"path"`
	Version int64  `json:"version"`
	At      int64  `json:"at"`
	Device  string `json:"device"`
	Folder  bool   `json:"folder"`
	Files   int    `json:"files"`
	Size    int64  `json:"size"`

	first int64 // the oldest delete that counts to it
}

type pastChange struct {
	Path    string `json:"path"`
	Version int64  `json:"version"`
	At      int64  `json:"at"`
	Device  string `json:"device"`
	Size    int64  `json:"size"`

	entry *contract.Entry
}

type leftRow struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

const noValues = "its values are never in the file history, so your hub cannot bring it back. If another computer of yours has it, copy it from there"

const hubAway = "Your hub does not answer, so nothing was changed. Look at your connection, then run this again."

// pastErr says a refusal in one sentence. name is what it is about.
func pastErr(err error, name string) error {
	if errors.Is(err, lfsync.ErrNotSigned) {
		return fmt.Errorf("no machine on your list signed this version of %s, so nothing was changed", statustext.Safe(name))
	}
	if errors.Is(err, lfsync.ErrNoRows) {
		return fmt.Errorf("your hub does not have the newest rows of this version of %s, so nothing was changed. Take another version: lunafold history %s", statustext.Safe(name), shellWord(name))
	}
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
	case contract.CodeForbidden:
		return fmt.Errorf("the answer of your hub is not about %s, so nothing was changed", statustext.Safe(name))
	case contract.CodeLocked:
		if db, ok := ce.Details["rowsOf"].(string); ok {
			return fmt.Errorf("%s has old rows of the database %s, which is here, and beside it they would damage it. Nothing was changed. `lunafold history` of the database lists its own versions, and each comes with its rows",
				statustext.Safe(name), statustext.Safe(path.Base(db)))
		}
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

// shellWord is a word that the shells of this system take as it is.
func shellWord(s string) string { return shellWordOn(runtime.GOOS, s) }

func shellWordOn(goos, s string) string {
	if strings.HasPrefix(s, "-") {
		s = "./" + s
	}
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._/:+-", r) || goos != "windows" && strings.ContainsRune("%@,", r)
	}
	switch {
	case strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0:
	case goos != "windows":
		s = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	case strings.ContainsAny(s, "$`"): // PowerShell reads these between double quotes, and cmd.exe knows no other ones
		s = "'" + strings.ReplaceAll(s, "'", "''") + "'"
	default:
		s = `"` + s + `"` // both, and no name there has one
	}
	return statustext.Safe(s)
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
	p := &past{e: e, api: api, arg: filepath.ToSlash(filepath.Clean(arg)), repos: map[string]bool{}}
	if p.space, p.asked, err = goneAt(cfg.Spaces, arg); err != nil {
		return nil, err
	}
	p.back = lfsync.Past{NS: p.space.SpaceID, Root: p.space.Path, DeviceName: cfg.DeviceName, Now: e.Now, InUse: inuse.Look(-1, -1), StateDir: e.paths().StateDir}
	d := signing.Open(p.back.StateDir)
	if err := listed(d); err == nil {
		p.back.Book = d
	} else if e.backgroundOnly() || !errors.Is(d.Problem(), signing.ErrNoList) {
		return nil, err
	}
	if p.rel, err = p.back.Held(p.asked); err != nil {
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
		return nil, fmt.Errorf("%s: %s", name, noValues)
	case contract.IsNeverSyncedHere(p.rel):
		return nil, fmt.Errorf("%s never syncs, so your hub has no versions of it", name)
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

// signedBy is which machine signed the version en, and when. A listing names no pieces, and those are signed, so it asks for them.
func (p *past) signedBy(ctx context.Context, en contract.Entry) (m contract.Machine, at int64, err error) {
	if en.Kind == contract.EntryFile {
		id := en.ContentID
		if en, err = p.files.EntryAt(ctx, p.space.SpaceID, en.Path, en.Version); err != nil {
			return m, 0, err
		}
		if en.ContentID != id {
			return m, 0, lfsync.ErrNotSigned
		}
	}
	return lfsync.SignedVersion(p.back.Book, p.space.SpaceID, en.Path, &en, nil)
}

// from writes over the hub's word who made a version, or the delete that gone signed, and when: with a list the signature says it.
func (p *past) from(ctx context.Context, rel string, en *contract.Entry, gone *contract.ChangeSigned, name *string, at *int64) error {
	if p.back.Book == nil {
		return nil
	}
	var m contract.Machine
	var stamp int64
	var err error
	if en != nil {
		m, stamp, err = p.signedBy(ctx, *en)
	} else {
		m, stamp, err = lfsync.SignedVersion(p.back.Book, p.space.SpaceID, rel, nil, gone)
	}
	switch {
	case contract.IsCode(err, contract.CodeUnavailable) || ctx.Err() != nil:
		return err
	case err != nil:
		*name = notByYours
	default:
		*name, *at = m.Name, stamp
	}
	return nil
}

const notByYours = "not signed by a machine of yours"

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
			if p.within(en.Path) {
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
	list, more, err = p.versionsOf(ctx, p.rel, enough)
	if err != nil || p.asked == p.rel {
		return list, more, err
	}
	// To this disk both spellings are one file: what the hub has of the other one is from before its case changed.
	other, rest, err := p.versionsOf(ctx, p.asked, enough)
	for _, v := range other {
		if v.Current = false; v.entry != nil {
			list = append(list, v)
		}
	}
	slices.SortStableFunc(list, func(a, b pastVersion) int { return cmp.Compare(b.Version, a.Version) })
	return list, more || rest, err
}

// notAsked: a hub that answers with another file than the one asked for is not believed.
func notAsked() error {
	return contract.NewError(contract.CodeForbidden, "the entry of another path")
}

func (p *past) versionsOf(ctx context.Context, name string, enough func([]pastVersion) bool) (list []pastVersion, more bool, err error) {
	opts := contract.HistoryOptions{Path: name}
	for {
		page, err := p.files.History(ctx, p.space.SpaceID, opts)
		if err != nil {
			return nil, false, err
		}
		for _, v := range page.Versions {
			row := pastVersion{Version: v.Seq, At: v.CommittedAt, Device: v.DeviceName, Deleted: v.Entry == nil, Current: len(list) == 0 && v.Entry != nil, entry: v.Entry, gone: v.Signed}
			if v.Entry != nil {
				if v.Entry.Path != name {
					return nil, false, notAsked()
				}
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
	if len(list) == 0 && name == p.rel { // nobody changed it for a long time, so only the index has it (state.md §7.2)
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

// name is what a sentence calls it: "." says nothing.
func (p *past) name() string {
	name := p.arg
	if b := path.Base(name); b == "." || b == ".." {
		name = filepath.Base(filepath.Join(p.space.Path, filepath.FromSlash(p.rel)))
	}
	return statustext.Safe(name)
}

func (p *past) none() error {
	if p.rel == "" {
		return errors.New("your hub has nothing of your workspace yet")
	}
	up := path.Dir(p.rel)
	if up == "." {
		up = ""
	}
	return fmt.Errorf("your hub has no version of %s. It has only what syncs, and capital letters count. `lunafold history %s` lists what was deleted there", p.name(), shellWord(p.shown(up)))
}

// within reports whether rel is the path or below it.
func (p *past) within(rel string) bool {
	return p.rel == "" || rel == p.rel || strings.HasPrefix(rel, p.rel+"/")
}

// lies reports whether something is at rel on this computer.
func (p *past) lies(rel string) bool {
	_, err := os.Lstat(filepath.Join(p.space.Path, filepath.FromSlash(rel)))
	return err == nil
}

// gitsOwn reports whether rel is in the .git folder, git, of a repository that is here. Git itself deletes such files all the time,
// and one by one they never come back (D-1403).
func (p *past) gitsOwn(rel string) (git string, own bool) {
	at, _, in := strings.Cut("/"+rel+"/", "/.git/")
	if !in {
		return "", false
	}
	git = strings.TrimPrefix(at+"/.git", "/")
	here, known := p.repos[git]
	if !known {
		here = p.lies(git + "/HEAD")
		p.repos[git] = here
	}
	return git, here
}

// eachDeleted goes through what was deleted at and below the path, the newest first, until fn says that it is enough. The -wal of a
// database that is here is left out: SQLite deleted it, and its rows are in the database.
func (p *past) eachDeleted(ctx context.Context, chunks bool, fn func(contract.DeletedItem) bool) error {
	opts := contract.DeletedOptions{Prefix: p.rel, Limit: contract.PageMax, Chunks: chunks}
	for {
		page, err := p.files.Deleted(ctx, p.space.SpaceID, opts)
		if err != nil {
			return err
		}
		for _, it := range page.Items {
			if !p.within(it.Path) || it.LastEntry.Path != it.Path {
				return notAsked()
			}
			if p.back.RowsHere(it.Path) {
				continue
			}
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
	if len(pos) == 0 {
		pos = []string{"."}
	}
	if len(pos) != 1 {
		return usageError{"expected one file or folder. A name with a space needs quotes"}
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
		for i, v := range list {
			if err := p.from(ctx, p.rel, v.entry, v.gone, &list[i].Device, &list[i].At); err != nil {
				return err
			}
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
	changed, missing := []pastChange{}, 0
	room := contract.HistoryListRows - len(rows)
	if all || room > 0 {
		now, err := p.current(ctx, false)
		if err != nil {
			return err
		}
		for _, en := range now {
			if en.Kind == contract.EntryDir || strings.Contains("/"+en.Path, "/.git/") {
				continue
			}
			changed = append(changed, pastChange{en.Path, en.Version, en.CommittedAt, en.DeviceName, en.Size, &en})
			if !p.lies(en.Path) {
				missing++
			}
		}
	} else {
		more = true // nobody looked
	}
	slices.SortStableFunc(changed, func(a, b pastChange) int { return cmp.Compare(b.Version, a.Version) })
	if !all && len(changed) > room {
		changed, more = changed[:room], true
	}
	for i, c := range changed {
		if err := p.from(ctx, c.Path, c.entry, nil, &changed[i].Device, &changed[i].At); err != nil {
			return err
		}
	}
	if asJSON {
		return e.printJSON(struct {
			Path    string       `json:"path"`
			Deleted []pastDelete `json:"deleted"`
			Changed []pastChange `json:"changed"`
			Missing int          `json:"missing"`
			More    bool         `json:"more"`
		}{p.rel, rows, changed, missing, more})
	}
	if len(rows)+len(changed) == 0 {
		return p.none()
	}
	w := e.words()
	t := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	if len(rows) > 0 {
		fmt.Fprintf(t, "Deleted\tVersion\tWhen\tFrom\tSize\n")
	}
	for _, r := range rows {
		name, size := statustext.Safe(p.shown(r.Path)), diskText(r.Size)
		if r.Folder {
			name, size = name+"/", filesText(r.Files, r.Size)
		}
		fmt.Fprintf(t, "%s\t%d\t%s\t%s\t%s\n", name, r.Version, w.At(r.At), statustext.Safe(r.Device), size)
	}
	if len(changed) > 0 {
		fmt.Fprintf(t, "Changed\tVersion\tWhen\tFrom\tSize\n")
	}
	for _, c := range changed {
		fmt.Fprintf(t, "%s\t%d\t%s\t%s\t%s\n", statustext.Safe(p.shown(c.Path)), c.Version, w.At(c.At), statustext.Safe(c.Device), diskText(c.Size))
	}
	t.Flush()
	if more {
		e.printf("More: lunafold history %s --all\n", shellWord(p.arg))
	}
	if len(rows) > 0 {
		e.printf("Bring a deleted one back: lunafold restore %s\n", shellWord(p.shown(rows[0].Path)))
	}
	if len(rows) > 1 {
		e.printf("Bring back all that was deleted together: lunafold restore %s <version>\n", shellWord(p.arg))
	}
	if missing > 0 {
		e.printf("%s here now, and your hub still has %s: lunafold restore %s\n", statustext.Count(int64(missing), "file is not", "files are not"), map[bool]string{true: "it", false: "them"}[missing == 1], shellWord(p.arg))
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
	err = p.eachDeleted(ctx, false, func(it contract.DeletedItem) bool {
		if _, own := p.gitsOwn(it.Path); own {
			return true
		}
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
			rows = append(rows, pastDelete{Path: it.Path, Version: it.DeletedSeq, At: it.DeletedAt, Device: it.DeviceName, Folder: dir, first: it.DeletedAt})
			_ = p.from(ctx, it.Path, nil, it.Signed, &rows[i].Device, &rows[i].At) // nothing is asked for a delete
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

// runRestore is `lunafold restore <file or folder> [version | --all]`.
func runRestore(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f, "yes", "json", "all")
	}
	if err != nil {
		return err
	}
	var version int64
	if len(pos) == 2 {
		if version, err = strconv.ParseInt(pos[1], 10, 64); err != nil || version < 1 {
			return usageError{"a version is a number of the list of `lunafold history`. A name with a space needs quotes"}
		}
	} else if len(pos) != 1 {
		return usageError{"expected one file or folder, and a version if you want an older one. A name with a space needs quotes"}
	}
	ctx = lfsync.WithRetryLimit(ctx, contract.OfflineAfterMs*time.Millisecond)
	p, err := e.openPast(ctx, pos[0])
	if err != nil {
		return err
	}
	_, yes := f["yes"]
	_, all := f["all"]
	_, asJSON := f["json"]
	if all && version > 0 {
		return usageError{"--all brings back every delete, so it takes no version"}
	}
	var list []pastVersion
	if p.here == nil || !p.here.IsDir() {
		if p.here != nil && version == 0 {
			return usageError{fmt.Sprintf("%s is there. Choose a version: lunafold history %s", statustext.Safe(p.arg), shellWord(p.arg))}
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
	if i := slices.IndexFunc(list, func(v pastVersion) bool { return v.Version == version }); p.folder(list) && (i < 0 || list[i].entry == nil) {
		return p.restoreFolder(ctx, version, yes, asJSON, all)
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
	Earlier bool      `json:"earlier,omitempty"`
}

func (p *past) restoreFile(ctx context.Context, list []pastVersion, version int64, asJSON bool) error {
	e, name := p.e, statustext.Safe(p.arg)
	if len(list) == 0 {
		return p.none()
	}
	i := slices.IndexFunc(list, func(v pastVersion) bool { return v.Version == version || version == 0 && v.entry != nil })
	if i >= 0 && list[i].entry == nil { // a delete: the version that it took away
		if n := slices.IndexFunc(list[i:], func(v pastVersion) bool { return v.entry != nil }); n > 0 {
			i += n
		}
	}
	switch {
	case i < 0:
		return fmt.Errorf("%s has no version %d. `lunafold history %s` lists them", name, version, shellWord(p.arg))
	case list[i].entry == nil:
		return fmt.Errorf("version %d is the delete of %s, and your hub has no older one", version, name)
	case list[i].entry.Kind == contract.EntryDir:
		return fmt.Errorf("%s was a folder in version %d, and a folder comes back only as it was deleted", name, version)
	}
	v := list[i]
	var now *contract.Entry
	if n := slices.IndexFunc(list, func(v pastVersion) bool { return v.Current }); n >= 0 {
		now = list[n].entry
	}
	kept, same, err := p.back.File(ctx, p.rel, *v.entry, v.Version, now)
	if errors.Is(err, lfsync.ErrNotSigned) && kept != "" {
		return fmt.Errorf("No machine on your list signed this version. It is not in your folder. Look at it here: %s", p.beside(kept))
	}
	if err != nil {
		if kept != "" {
			fmt.Fprintf(e.Stderr, "A copy of what was there is %s.\n", statustext.Safe(p.beside(kept)))
		}
		return pastErr(err, p.arg)
	}
	if err := p.from(ctx, p.rel, v.entry, nil, &v.Device, &v.At); err != nil {
		v.Device = "another machine" // it checked out a moment ago, and only its name is missing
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
		if filepath.IsAbs(kept) {
			e.printf("What was there is in %s, for %d days.\n", p.beside(kept), contract.SetupKeptDays)
		} else {
			e.printf("What was there is %s now.\n", statustext.Safe(p.beside(kept)))
		}
	}
	return nil
}

// beside is a path in the folder of the one that was asked for, or one in kept/files/, which is absolute.
func (p *past) beside(at string) string {
	if filepath.IsAbs(at) {
		return p.e.words().Folder(at)
	}
	return path.Join(path.Dir(p.arg), path.Base(at))
}

// comeback is what `restore` brings back of a folder.
type comeback struct {
	items []lfsync.PastItem
	// first and last are when the delete of them began and ended, and device made its end; 0: the hub still has some of them.
	first, last int64
	device      string
	earlier     bool     // more was deleted in the folder before that
	gits        []string // the repositories that are here: what was deleted in them at that time stays away
	inGits      bool     // something was deleted in one, at any time
	older       []string // whoever deleted it had seen a newer version than the hub shows as the last one
}

// comesBack is one delete in the folder: the last one, or the one with that version, all: every one. Without a version, what the hub still has and
// this computer does not comes first: its delete has not gone up, or waits for a yes.
func (p *past) comesBack(ctx context.Context, version int64, all bool) (c comeback, err error) {
	at, unsent := int64(-1), false // when the item before was deleted
	newest := at                   // when the first one was
	gits := map[string][]int64{}   // when something was deleted in a repository that is here
	if version == 0 {
		now, err := p.current(ctx, false)
		if err != nil {
			return c, err
		}
		for _, en := range now {
			if _, own := p.gitsOwn(en.Path); !own && !p.lies(en.Path) && !p.back.RowsHere(en.Path) {
				c.items = append(c.items, lfsync.PastItem{Entry: en, Seq: en.Version})
				unsent = unsent || en.Kind != contract.EntryDir // an empty folder that stayed says nothing about when its files went
			}
		}
		if unsent {
			at = p.e.Now().UnixMilli()
			newest = at
		}
	}
	err = p.eachDeleted(ctx, true, func(it contract.DeletedItem) bool {
		git, own := p.gitsOwn(it.Path)
		switch {
		case at < 0 && version > 0 && it.DeletedSeq > version, it.LastEntry.Kind == contract.EntryDir && p.lies(it.Path):
			return true
		case own:
			gits[git] = append(gits[git], it.DeletedAt)
			return true
		case at < 0 && version > 0 && it.DeletedSeq < version:
			return false
		case !all && at >= 0 && at-it.DeletedAt > contract.RestoreGapMs:
			c.earlier = true
			return false
		}
		if c.last == 0 && !unsent {
			c.last, c.device = it.DeletedAt, it.DeviceName
			var signed int64                                             // the gap is between the times of the hub
			_ = p.from(ctx, it.Path, nil, it.Signed, &c.device, &signed) // nothing is asked for a delete
		}
		if at = it.DeletedAt; !unsent {
			c.first = at
		}
		newest = max(newest, at)
		if s := it.LastEntry.Signed; s != nil && it.Signed != nil && s.Stamp < it.Signed.Before && it.LastEntry.Kind != contract.EntryDir {
			c.older = append(c.older, it.Path)
		}
		c.items = append(c.items, lfsync.PastItem{Entry: it.LastEntry, Seq: it.DeletedSeq - 1})
		return true
	})
	for _, git := range slices.Sorted(maps.Keys(gits)) {
		c.inGits = true
		if all || slices.ContainsFunc(gits[git], func(when int64) bool {
			return when-newest <= contract.RestoreGapMs && at-when <= contract.RestoreGapMs
		}) {
			c.gits = append(c.gits, git)
		}
	}
	return c, err
}

// when says when it was deleted, so that a person sees whether it is the delete that he means.
func (c *comeback) when(w statustext.Words) string {
	if c.last == 0 {
		return ""
	}
	at := w.At(c.last)
	if first := w.At(c.first); first != at {
		at = "from " + first + " to " + at
	}
	return ", deleted " + at + " on " + statustext.Safe(c.device)
}

func (p *past) restoreFolder(ctx context.Context, version int64, yes, asJSON, all bool) error {
	e, name := p.e, p.name()
	var c comeback
	var risky []lfsync.PastItem
	servers := map[string]string{}
	err := e.waits(func() (err error) {
		if c, err = p.comesBack(ctx, version, all); err != nil {
			return err
		}
		if p.space.Kept != nil {
			c.items = slices.DeleteFunc(c.items, func(it lfsync.PastItem) bool {
				return p.space.Kept.Outside(p.space.SpaceID, p.space.Path, it.Entry.Path)
			})
		}
		// A file that can run programs here and that a server wrote last (D-1404).
		var isServer map[string]bool
		for _, it := range c.items {
			if it.Entry.Kind == contract.EntryDir || !contract.IsProtectedFold(it.Entry.Path, contract.FoldWide) {
				continue
			}
			if isServer == nil {
				if isServer, err = p.servers(ctx); err != nil {
					return err
				}
			}
			by := cmp.Or(it.Entry.BytesFrom, it.Entry.DeviceID)
			mine, known := isServer[by]
			risk, name := strings.HasPrefix(by, contract.IDPrefixDevice) && (mine || !known), it.Entry.DeviceName
			if p.back.Book != nil {
				if m, _, err := p.signedBy(ctx, it.Entry); err != nil {
					risk, name = true, notByYours
				} else {
					risk, name = risk || m.Kind == contract.KindServer, m.Name
				}
			}
			if risk {
				risky = append(risky, it)
				servers[it.Entry.Path] = name
			}
		}
		return nil
	})
	if err != nil {
		return pastErr(err, p.arg)
	}
	items := c.items
	switch {
	case len(items) > 0:
	case version > 0 && p.here != nil:
		return fmt.Errorf("%s is a folder now, and nothing in it was deleted in version %d. `lunafold history %s` lists what was", name, version, shellWord(p.arg))
	case version > 0:
		return fmt.Errorf("nothing in %s was deleted in version %d. `lunafold history %s` lists what was", name, version, shellWord(p.arg))
	case c.inGits:
		return fmt.Errorf("nothing was deleted in %s in the days that your hub keeps, but for files in the .git of a repository that is there, where git itself deletes all the time. An older .git comes back as a whole once you have moved that one away", name)
	default:
		return fmt.Errorf("nothing was deleted in %s in the days that your hub keeps", name)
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
	what, when := filesText(files, size), c.when(e.words())
	if files == 0 {
		what = statustext.Count(int64(len(items)), "empty folder", "empty folders")
	}
	if c.earlier && !asJSON {
		fmt.Fprintf(e.Stderr, "More was deleted in %s before that. All of it, with the version of each delete: lunafold history %s\n", name, shellWord(p.arg))
	}
	for _, at := range c.older {
		fmt.Fprintf(e.Stderr, "Your hub does not show the newest version of %s, only an older one.\n", statustext.Safe(p.shown(at)))
	}
	left := []leftRow{}
	switch {
	case !yes && (!e.Interactive || asJSON):
		return fmt.Errorf("this brings %s back to %s%s. Run it again with --yes", what, name, when)
	case !yes:
		for _, it := range risky {
			fmt.Fprintf(e.Stderr, "%s can run programs on this computer, and %s wrote it.\n", statustext.Safe(p.shown(it.Entry.Path)), statustext.Safe(servers[it.Entry.Path]))
		}
		answer, err := e.ask(fmt.Sprintf("Bring %s back to %s%s? [y/N] ", what, name, when))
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
	if !asJSON {
		fmt.Fprintf(e.Stderr, "Fetching %s. Nothing changes until all are here.\n", what)
	}
	not, err := p.back.Folder(ctx, items)
	if err != nil {
		return pastErr(err, p.arg)
	}
	for _, l := range not {
		left = append(left, leftRow{l.Path, p.leftWhy(l)})
		items = slices.DeleteFunc(items, func(it lfsync.PastItem) bool {
			return it.Entry.Path == l.Path || strings.HasPrefix(it.Entry.Path, l.Path+"/")
		})
	}
	for _, git := range c.gits {
		left = append(left, leftRow{git, "the repository that is there stays as it is"})
	}
	left = append(left, p.valuesLeft(ctx, items)...)
	files, size = count()
	if asJSON {
		err = e.printJSON(restored{Path: p.rel, Files: files, Size: size, Left: left, Earlier: c.earlier})
	} else {
		switch {
		case files > 0:
			e.printf("%s (%s) %s back in %s%s.\n", statustext.Count(int64(files), "file", "files"), diskText(size), map[bool]string{true: "is", false: "are"}[files == 1], name, when)
		case len(items) > 0:
			e.printf("%s back in %s%s.\n", statustext.Count(int64(len(items)), "empty folder is", "empty folders are"), name, when)
		}
		for _, l := range left {
			e.printf("Not back: %s: %s.\n", statustext.Safe(p.shown(l.Path)), l.Why)
		}
	}
	if err == nil && len(items) == 0 {
		return errSilent
	}
	return err
}

// valuesLeft names the environment files of the folders that came back: the hub knows that they were there, and has no values to
// bring (D-1403). When it does not say, nothing is named.
func (p *past) valuesLeft(ctx context.Context, items []lfsync.PastItem) (left []leftRow) {
	came := map[string]bool{}
	for _, it := range items {
		came[path.Dir(it.Entry.Path)] = true
	}
	view, err := p.api.Values(ctx)
	if err != nil {
		return nil
	}
	for _, f := range view.Files {
		if at := path.Join(f.Root, f.Name); f.SpaceID == p.space.SpaceID && came[path.Dir(at)] && p.within(at) && !p.lies(at) {
			left = append(left, leftRow{at, noValues})
		}
	}
	return left
}

func (p *past) leftWhy(l lfsync.PastLeft) string {
	switch {
	case l.There:
		return "something is there now, and it stays"
	case l.As != "":
		return "this disk takes its name for the one of a newer file, so its text is " + statustext.Safe(p.shown(l.As)) + " now"
	case contract.IsCode(l.Err, contract.CodeInvalidPath) || lfsync.NoLink(l.Err):
		return "this PC cannot have it. Bring it back on another computer"
	case errors.Is(l.Err, lfsync.ErrNotSigned):
		return "no machine on your list signed it. To look at it: lunafold restore " + shellWord(p.shown(l.Path))
	case errors.Is(l.Err, lfsync.ErrNoRows):
		return "your hub does not have its newest rows. Other versions of it: lunafold history " + shellWord(p.shown(l.Path))
	case contract.IsCode(l.Err, contract.CodeForbidden):
		return "it never syncs"
	case contract.IsCode(l.Err, contract.CodeLocked):
		return "it has rows of an older version of the database, which came without them"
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
