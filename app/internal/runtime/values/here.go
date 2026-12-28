package values

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The other half: what the owner's other computers sealed for this one is written into his projects (values.md §10.5). The
// file that is there is his, so nothing in it changes: names that it lacks stand at its end afterwards.

// hereFile is what came here, in ~/.lunafold/state. It holds places, names and hashes, never a value.
const hereFile = "values-here.json"

type here struct {
	Version  int    `json:"version"` // 1
	DeviceID string `json:"deviceId"`
	// Bring: the owner ran `lunafold values bring` here, so values come although others can read them (values.md §10.4).
	Bring bool   `json:"bring,omitempty"`
	Files []Came `json:"files"`
}

// Came is an environment file that another computer sealed for this one, and what became of it here.
type Came struct {
	contract.ValuesFileRef
	// Taken is the version of the last copy that was taken, and At when the router got that one: the versions of a place can
	// start again. Both are 0 when none came since another project was there.
	Taken int64 `json:"taken"`
	At    int64 `json:"at"`
	// From is the name of the computer that sealed it, "" when nobody knows it.
	From string `json:"from,omitempty"`
	// Differ are the names that have another value here, which stays.
	Differ []string `json:"differ,omitempty"`
	// Why the file was left as it was, "" when it was not.
	Why string `json:"why,omitempty"`
	// Text is the SHA-256 of a text that came whole from other computers: as long as the file has it, nobody here has changed it.
	Text string `json:"text,omitempty"`
	// Past is that of a file which still lies here from the project that was at this place before.
	Past string `json:"past,omitempty"`
}

// Written are those of came that were written.
func Written(came []Came) []contract.ValuesFileRef {
	files := []contract.ValuesFileRef{}
	for _, f := range came {
		if f.Why == "" {
			files = append(files, f.ValuesFileRef)
		}
	}
	return files
}

// Why a file was left as it was, beside those of envfile.
const (
	WhyOpen     = "open"       // a quote in it never ends
	WhyOpenText = "open_text"  // a quote in the text of the other computer never ends
	WhyInTheWay = "in_the_way" // a folder or something else that is no file stands there
	WhyReadOnly = "read_only"
)

// errBusy: a program may write the file just now.
var errBusy = errors.New("an environment file changes just now")

// unlessBusy is err for the owner's command: that a file changes just now is no fault, and what waits for it comes with a
// later look.
func unlessBusy(err error) error {
	if errors.Is(err, errBusy) {
		return nil
	}
	return err
}

func (c *Computer) hereFile() string { return filepath.Join(c.Dir, "state", hereFile) }

// cameHere is values-here.json as this device wrote it. Another device's files, from before this computer joined anew, are
// none of it, but the owner's word is about the computer and stays.
func (c *Computer) cameHere() here {
	var h here
	data, err := ownfile.Read(c.hereFile())
	if err != nil || json.Unmarshal(data, &h) != nil || h.Version != 1 {
		h = here{}
	}
	if h.DeviceID != c.DeviceID {
		h.Files = nil
	}
	h.Version, h.DeviceID = 1, c.DeviceID
	return h
}

func (c *Computer) saveHere(h here) error {
	data, err := contract.Marshal(h)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(c.hereFile(), data, 0o600)
}

// of is the record of a place, an empty one where nothing came.
func (h here) of(ref contract.ValuesFileRef) Came {
	if i := slices.IndexFunc(h.Files, func(f Came) bool { return f.ValuesFileRef == ref }); i >= 0 {
		return h.Files[i]
	}
	return Came{ValuesFileRef: ref}
}

func (h *here) drop(ref contract.ValuesFileRef) {
	h.Files = slices.DeleteFunc(h.Files, func(f Came) bool { return f.ValuesFileRef == ref })
}

// Kept are the files here that are not as they came: a value is another one, or the file was left as it was. One that the
// owner took away since, or a file of an earlier project that he changed, is none.
func (c *Computer) Kept(spaces []contract.LocalSpace) []Came {
	return slices.DeleteFunc(c.cameHere().Files, func(f Came) bool {
		space, ok := placeIn(spaces, f.ValuesFileRef)
		if !ok || len(f.Differ) == 0 && f.Why == "" {
			return true
		}
		at := onDisk(space, f.ValuesFileRef)
		if f.Why == WhyPast {
			return c.read(at) != f.Past
		}
		_, err := os.Lstat(at)
		return errors.Is(err, fs.ErrNotExist) && f.Why != envfile.WhyTracked
	})
}

// Wanted reports whether the owner said here that values may come although others can read them.
func (c *Computer) Wanted() bool { return c.cameHere().Bring }

// Want is that word.
func (c *Computer) Want(ctx context.Context) error {
	l, err := c.look(ctx)
	if err != nil {
		return err
	}
	defer l.release()
	h := c.cameHere()
	h.Bring = true
	return c.saveHere(h)
}

// Take writes the values that the owner's other computers sealed for this one, and returns the files that it wrote or left as
// they were. A file whose place the file sync has not brought waits (waits), and one that fails for now does not keep the
// others. projects is GET /v1/projects. A stop between any two steps costs nothing: the next Take ends the same.
func (c *Computer) Take(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace) (came []Came, err error) {
	came, err = c.take(ctx, projects, spaces, false)
	return came, unlessBusy(err)
}

// take is Take, and errBusy when only that failed. With apart nothing comes here, and it only hears which projects went from
// their places.
func (c *Computer) take(ctx context.Context, projects []contract.Project, spaces []contract.LocalSpace, apart bool) (came []Came, err error) {
	c.waits, c.again = nil, false
	private, _, err := readKey(c.keys())
	if errors.Is(err, ErrNoKey) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	mine, err := c.API.MyValues(ctx, nil) // a computer has every project
	if contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeForbidden) {
		return nil, nil // a router from before this
	}
	if apart {
		mine.Files = nil
	}
	mine.Files = slices.DeleteFunc(mine.Files, func(f contract.MyValuesFile) bool { return outside(spaces, f.ValuesFileRef) })
	mine.Ended = slices.DeleteFunc(mine.Ended, func(f contract.ValuesFileRef) bool { return outside(spaces, f) })
	if err != nil || len(mine.Files)+len(mine.Ended) == 0 {
		return nil, err
	}
	l, err := c.look(ctx)
	if err != nil {
		return nil, err
	}
	defer l.release()
	h := c.cameHere()
	if err := l.end(ctx, &h, mine.Ended, spaces); err != nil || len(mine.Files) == 0 {
		return nil, err
	}
	if l.view, err = c.API.Values(ctx); err != nil {
		return nil, err
	}
	l.heard = c.Now().UnixMilli()
	if l.devices, err = c.API.Devices(ctx); err != nil {
		return nil, err
	}
	// Where two projects name one path, the longer root counts.
	slices.SortStableFunc(mine.Files, func(a, b contract.MyValuesFile) int { return cmp.Compare(len(b.Root), len(a.Root)) })
	var have []contract.ValuesHere
	var failed, busy error
	fail := func(err error) {
		if c.again = c.again || passing(err); errors.Is(err, errBusy) {
			busy = err
		} else {
			failed = errors.Join(failed, err)
		}
	}
	for _, f := range mine.Files {
		if ctx.Err() != nil {
			return came, ctx.Err()
		}
		ref := f.ValuesFileRef
		space, ok := placeIn(spaces, ref)
		if !ok {
			fail(contract.NewError(contract.CodeInvalidPath, "the router named an environment file that has no place here"))
			continue
		}
		was, sealed, version := h.of(ref), l.sealed(ref), f.Version
		done, text := Came{ValuesFileRef: ref}, []byte(nil)
		over := func(o contract.ValuesFileRef) bool {
			return o.SpaceID == ref.SpaceID && len(o.Root) > len(ref.Root) && path.Join(o.Root, o.Name) == path.Join(ref.Root, ref.Name)
		}
		switch {
		case was.Taken >= version && was.At >= sealed.At: // the router did not hear of it, or has an old copy
			if was.Why != WhyOpenText {
				have = append(have, l.says(space, was, version, nil))
			}
			continue
		case slices.ContainsFunc(h.Files, func(o Came) bool { return o.Taken > 0 && over(o.ValuesFileRef) }):
		case slices.ContainsFunc(mine.Files, func(o contract.MyValuesFile) bool { return over(o.ValuesFileRef) }):
			continue // it is not there yet, and comes first
		default:
			if placed := placed(space, ref, projects); !placed() {
				c.waits = append(c.waits, placed)
				continue
			}
			copied, err := c.API.MyValuesCopy(ctx, ref)
			if err == nil && copied.Version != version {
				err = errBusy // a newer one came just now: what the router said of it is about the one before
			}
			if err != nil {
				fail(err)
				continue
			}
			text, err = contract.OpenSealed(private, contract.EnvSealContext(c.DeploymentID, c.DeviceID, ref, version), copied.Sealed)
			if err == nil && (len(text) > contract.ValueFileMaxBytes || bytes.IndexByte(text, 0) >= 0) {
				err = errors.New("no environment file is in it")
			}
			if err != nil { // the router has something else than what was sealed: asking again does not help
				fail(contract.NewError(contract.CodeInvalidRequest, "a sealed environment file does not open here"))
				continue
			}
			c.keepOut(envfile.SecretValues(onDisk(space, ref), text)...) // out of chats before any session can read it
			c.tell()
			wrote := false
			if done, wrote, err = l.bring(space, text, was, sealed); err != nil {
				fail(err)
				continue
			}
			if wrote || done.Why != "" {
				came = append(came, done)
			}
		}
		done.Taken, done.At = version, sealed.At
		h.drop(ref)
		h.Files = append(h.Files, done)
		if err := c.saveHere(h); err != nil {
			return came, err
		}
		if done.Why != WhyOpenText { // the next copy may end the quote
			have = append(have, l.says(space, done, version, text))
		}
	}
	return came, cmp.Or(errors.Join(failed, l.tellHave(ctx, have, nil), l.save()), busy)
}

// says is what the router hears of a file whose copy of this version was taken (values.md §10.5): the names in it now, with
// those that were to come out of text, and when it got what it has. Of one that stayed as it was, or is gone, it hears
// neither.
func (l *look) says(space contract.LocalSpace, f Came, version int64, text []byte) contract.ValuesHere {
	h := contract.ValuesHere{ValuesFileRef: f.ValuesFileRef, Version: &version}
	has, st := l.c.text(onDisk(space, f.ValuesFileRef), false)
	if f.Why != "" || st == nil {
		return h
	}
	now := l.c.Now().UnixMilli()
	l.seen.file(f.ValuesFileRef).has(sumOf(has), min(st.ModTime().UnixMilli(), now), now)
	edited := l.newest(f.ValuesFileRef)
	came := slices.DeleteFunc(envfile.Parse(text).Names(), l.takenOut(f.ValuesFileRef, l.c.DeviceID, has, text))
	h.Names, h.Edited = envfile.Listed(slices.Concat(envfile.Parse(has).Names(), came)), &edited
	return h
}

// takenOut tells which names of text do not go into has, the text of the computer id. The router knows that file, and that it
// had them before, or that the latest edit took them out (values.md §10.5).
func (l *look) takenOut(ref contract.ValuesFileRef, id string, has, text []byte) func(name string) bool {
	on, names := onOf(fileOf(l.view, ref), id), envfile.Listed(envfile.Parse(text).Names())
	knows := on != nil && len(envfile.Listed(envfile.Parse(has).Names())) < contract.ValueNamesMax // else not all names there
	if id != l.c.DeviceID {
		knows = knows && !on.AsIs && l.seen.file(ref).Told == told(names) // text is the file here, and the router heard of it
	}
	return func(name string) bool {
		return knows && slices.Contains(names, name) && !slices.Contains(on.Lacks, name)
	}
}

// end is about places whose project went elsewhere (values.md §10.5). The file sync takes no environment file along, so one can
// still lie there. It is none of the project that comes there next: it never goes out as that one's.
func (l *look) end(ctx context.Context, h *here, ended []contract.ValuesFileRef, spaces []contract.LocalSpace) error {
	if len(ended) == 0 {
		return nil
	}
	for _, ref := range ended {
		was, left := h.of(ref), Came{ValuesFileRef: ref, Why: WhyPast}
		h.drop(ref)
		if space, ok := placeIn(spaces, ref); ok {
			left.Past = l.c.read(onDisk(space, ref))
		}
		if left.Past != "" {
			if was.Text == left.Past {
				left.Text = was.Text
			}
			h.Files = append(h.Files, left)
		}
	}
	if err := l.c.saveHere(*h); err != nil {
		return err
	}
	return l.tellHave(ctx, nil, ended)
}

// placeIn is the space of a place that the router may name at all: a path of an environment file in a linked folder.
func placeIn(spaces []contract.LocalSpace, f contract.ValuesFileRef) (contract.LocalSpace, bool) {
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == f.SpaceID })
	if i < 0 || f.Root != "" && !lfsync.ValidPath(f.Root) || !lfsync.ValidPath(f.Name) || !lfsync.ValidPath(path.Join(f.Root, f.Name)) || !contract.IsValuesFile(f.Name) {
		return contract.LocalSpace{}, false
	}
	return spaces[i], true
}

// placed says whether the file sync has brought the file's place: its folder, and of a repository the .git that says whether
// git tracks the file. The .git of a worktree can name a path of another computer, and never comes then (state.md §12).
func placed(space contract.LocalSpace, f contract.ValuesFileRef, projects []contract.Project) func() bool {
	repository := slices.ContainsFunc(projects, func(p contract.Project) bool {
		return p.SpaceID == f.SpaceID && p.Root == f.Root && p.Kind == contract.ProjectRepository && p.State == contract.ProjectPresent
	})
	return func() bool {
		disk, err := os.OpenRoot(space.Path)
		if err != nil {
			return false
		}
		defer disk.Close()
		return envfile.Placed(disk, f.Root, f.Name, repository)
	}
}

// sealed is what the router says of the copy for this computer: who sealed it, and Edited, when the file got that text there.
func (l *look) sealed(ref contract.ValuesFileRef) (h contract.ValuesCopy) {
	f := fileOf(l.view, ref)
	if i := slices.IndexFunc(f.Copies, func(h contract.ValuesCopy) bool { return h.To == l.c.DeviceID }); i >= 0 {
		h = f.Copies[i]
	}
	edited := h.At
	if h.Edited != nil {
		edited = *h.Edited
	}
	edited, h.By = max(edited, 1), cmp.Or(h.By, f.By)
	h.Edited = &edited
	return h
}

// heading is the line above the names that were added. It is a comment whatever the computer is called.
func heading(from string) string {
	from = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, from)
	return "# From " + cmp.Or(strings.TrimSpace(from), "another computer") + " (Lunafold)"
}

// bring writes one text into its file, of which was is the record: whole where none is; in the place of what is there when all
// of that came from other computers and this is the later edit, with the names that only the file has; else only the names that
// the file lacks. An error is one that may be gone the next time; what stays as it is for good is said in came.
func (l *look) bring(space contract.LocalSpace, text []byte, was Came, sealed contract.ValuesCopy) (came Came, wrote bool, err error) {
	ref, edited := was.ValuesFileRef, *sealed.Edited
	came = Came{ValuesFileRef: ref}
	if i := slices.IndexFunc(l.devices, func(d contract.Device) bool { return d.DeviceID == sealed.By && sealed.By != l.c.DeviceID }); i >= 0 {
		came.From = l.devices[i].Name
	}
	left := func(why string) (Came, bool, error) { came.Why = why; return came, false, nil }
	rel := path.Join(ref.Root, ref.Name)
	d, err := lfsync.OpenConfinedDir(space.Path, false, nil)
	if err != nil {
		return came, false, err
	}
	defer d.Close()
	st, err := d.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		st = nil
		if was.Taken > 0 && was.Why == "" && onOf(fileOf(l.view, ref), l.c.DeviceID) != nil {
			return came, false, nil // it came and was deleted here, and stays deleted
		}
	case lfsync.IsUnsafePath(err) || err == nil && st.Mode()&fs.ModeSymlink != 0:
		return left(envfile.WhyLink)
	case err != nil:
		return came, false, err
	case !st.Mode().IsRegular():
		return left(WhyInTheWay)
	}
	disk, err := os.OpenRoot(space.Path)
	if err != nil {
		return came, false, err
	}
	tracked, err := envfile.TrackedNow(disk, rel)
	disk.Close()
	if err != nil {
		return came, false, err
	}
	if tracked {
		return left(envfile.WhyTracked)
	}
	out, whole, theirs, own, mode := text, true, true, int64(0), fs.FileMode(0)
	if st != nil {
		cur, there, err := read(d, rel)
		switch {
		case errors.Is(err, errTooLarge):
			return left(envfile.WhyTooLarge)
		case lfsync.IsUnsafePath(err):
			return left(envfile.WhyLink)
		case errors.Is(err, fs.ErrPermission):
			return left(WhyReadOnly)
		case err != nil:
			return came, false, err
		case !there:
			return came, false, errBusy
		case bytes.IndexByte(cur, 0) >= 0:
			return left(envfile.WhyNotText)
		}
		sum, s, now := sumOf(cur), l.seen.file(ref), l.c.Now().UnixMilli()
		theirs = sum == was.Text
		if mode = st.Mode().Perm(); s.Comes != nil && s.Comes.Text == sum { // a stop came before the mode was put back
			mode, theirs = cmp.Or(s.Comes.Mode, mode), theirs || bytes.Equal(cur, text)
			if err := keepMode(d, rel, mode); err != nil {
				return came, false, err
			}
		}
		s.has(sum, min(st.ModTime().UnixMilli(), now), now)
		own = l.edited(ref)
		if theirs {
			came.Text = sum
		}
		if whole = theirs && (was.Past != "" || edited > own); !whole {
			out, came.Differ, err = envfile.Add(cur, text, heading(came.From), l.takenOut(ref, l.c.DeviceID, cur, text))
			if errors.Is(err, envfile.ErrOpenText) {
				return left(WhyOpenText)
			} else if err != nil {
				return left(WhyOpen)
			}
			if sum == was.Past {
				came.Past = sumOf(out)
			}
		} else if was.Past == "" {
			// What only the text here has goes along, but for what was taken out where the edit was made.
			out, _, err = envfile.Add(text, cur, heading(was.From), l.takenOut(ref, sealed.By, text, cur))
			if err != nil && !errors.Is(err, envfile.ErrOpenText) {
				return left(WhyOpenText) // the quote is open in the edit, and the next one may end it
			}
			whole = bytes.Equal(out, text)
		}
		if theirs {
			came.Text = sumOf(out)
		}
		if bytes.Equal(out, cur) {
			return came, false, nil
		}
		if !theirs && l.c.Now().Sub(st.ModTime()).Abs() < lookInterval {
			return came, false, errBusy // a program that writes a file empties it first, or writes it in parts
		}
	} else {
		came.Text = sumOf(out)
	}
	l.expect(ref, out, edited, own, mode, whole)
	if err := l.save(); err != nil {
		return came, false, err
	}
	if ok, err := d.WriteFileOver(rel, out, false, st); err != nil || !ok {
		return came, false, cmp.Or(err, errBusy)
	}
	return came, true, errors.Join(keepMode(d, rel, mode), d.SyncDir(parent(rel)))
}

// expect remembers the text that the file gets now with the time of the copy: this write is no edit of the owner. A merge has
// the time of the file here when that is later, and else one before the copy's: it never wins over what it was made of. Its
// newest part is just before the copy, which has that time alone.
func (l *look) expect(ref contract.ValuesFileRef, out []byte, edited, own int64, mode fs.FileMode, whole bool) {
	s, newest := l.seen.file(ref), int64(0)
	if !whole {
		newest = max(edited-1, own, s.Newest)
		edited = max(edited-2*contract.ValuesLookIntervalMs, 1)
	}
	s.Comes = &comes{Text: sumOf(out), Edited: min(edited-(l.now()-l.heard), l.c.Now().UnixMilli()), Came: edited, Newest: newest, Mode: mode}
	if !whole && own > edited {
		s.Comes.Edited, s.Comes.Came = s.Edited, s.Came
	}
}

// keepMode gives the new file the mode of the one before it; 0: there was none.
func keepMode(d *lfsync.ConfinedDir, rel string, mode fs.FileMode) error {
	if mode == 0 || mode == 0o600 || runtime.GOOS == "windows" {
		return nil
	}
	f, err := d.OpenRW(rel)
	if err != nil {
		return err
	}
	return errors.Join(f.Chmod(mode), f.Close())
}

// arrived reports whether something came that Take waits for.
func (c *Computer) arrived() bool {
	return slices.ContainsFunc(c.waits, func(placed func() bool) bool { return placed() })
}
