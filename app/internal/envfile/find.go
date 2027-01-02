package envfile

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Found is an environment file of a project: its path there, its text and the names of its values.
type Found struct {
	Name  string
	Text  []byte
	Names []string
	// Stat is the file that was read, from right before that: another one can stand there by now.
	Stat fs.FileInfo
}

// Left is an environment file that is left out.
type Left struct{ Name, Why string }

// Why a file is left out (values.md §4.1).
const (
	WhyTracked    = "tracked"    // git carries it
	WhyTooLarge   = "too_large"  // above ValueFileMaxBytes
	WhyNotText    = "not_text"   // it holds a NUL byte
	WhyLink       = "link"       // a symlink
	WhyUnreadable = "unreadable" // no regular file, or it cannot be read
	WhyTooMany    = "too_many"   // past ValueFilesPerProjectMax
	WhyInner      = "inner"      // it goes as the file of a place inside this project (values.md §4.4)
)

// scanMax is how many files and folders Find looks at (tests lower it).
var scanMax = contract.ValueScanEntriesMax

// ErrLeftOut: the file sync leaves the project's folder out, so no other device has it.
var ErrLeftOut = errors.New("the file sync leaves this folder out (.gitignore or .lunafoldignore), so no machine has it")

// Look is what the caller of Find knows; the zero value: nothing.
type Look struct {
	// Inner says whether a folder keeps its environment files for itself although it is no repository.
	Inner func(folder string) bool
	// Met are the environment files of the space as the file sync has them, nil before its first look.
	Met []string
}

// Find looks through the project at root, a folder of the space, for its environment files (values.md §4.1): upper
// folders first, at most ValueScanEntriesMax files and folders. Further down it takes those that the file sync met; cut says that
// nobody knows of these. It enters no folder that the file sync leaves out, no symlink and no project inside this one: inner are
// those, as folders of the space. Of the space's own folder it takes only what lies right in it, unless that is a repository: a file
// further down goes with a folder there (values.md §4.5). Names are spelled as the disk spells them, in NFC.
func Find(ctx context.Context, space *os.Root, root string, know Look) (found []Found, left []Left, inner []string, cut bool, err error) {
	disk, err := onDisk(space, root)
	if err != nil {
		return nil, nil, nil, false, err
	}
	rules, err := rulesAbove(space, disk)
	if err != nil {
		return nil, nil, nil, false, err
	}
	type folder struct {
		disk  string
		rules lfsync.FolderRules // of the folder above
		other bool               // its files go with a place inside the project
	}
	// enter opens a folder that is no project inside this one, else dir is nil.
	enter := func(at string) (dir *os.Root, git bool, err error) {
		if dir, err = openPath(space, at); err != nil {
			return nil, false, err
		}
		// Asked by its name: a list that is cut short may lack it, and then another project's files would be this one's.
		_, err = dir.Lstat(".git")
		if git = !errors.Is(err, fs.ErrNotExist); git && at != disk {
			if dir.Close(); err == nil && !slices.Contains(inner, nfc(at)) {
				inner = append(inner, nfc(at))
			}
			return nil, true, nil
		}
		return dir, git, nil
	}
	below := func(f folder, name string, in lfsync.FolderRules) (next folder, ok bool) {
		at := join(f.disk, name)
		return folder{at, in, f.other || know.Inner != nil && know.Inner(nfc(at))}, name != ".git" && !in.LeavesOut(nfc(at))
	}
	take := func(f folder, in lfsync.FolderRules, dir *os.Root, e os.DirEntry) {
		p := nfc(join(f.disk, e.Name()))
		if !contract.IsValuesFile(p) || lfsync.BuiltIn(p) || in.Names(p) {
			return
		}
		name := strings.TrimPrefix(strings.TrimPrefix(p, nfc(disk)), "/")
		if f.other { // nobody reads it for this project, and it does not count here
			left = append(left, Left{name, WhyInner})
			return
		}
		text, st, why := readText(dir, e)
		if why == "" {
			why = whyNot(space, f.disk, e.Name(), len(found))
		}
		if why != "" {
			left = append(left, Left{name, why})
			return
		}
		found = append(found, Found{Name: name, Text: text, Names: Parse(text).Names(), Stat: st})
	}
	top := folder{disk: disk, rules: rules}
	room, seen, flat := scanMax, map[string]bool{}, false
	for queue := []folder{top}; len(queue) > 0 && !cut; queue = queue[1:] {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, false, err
		}
		f := queue[0]
		dir, git, err := enter(f.disk)
		if err != nil && f.disk == disk {
			return nil, nil, nil, false, err
		}
		if dir == nil {
			continue // another project, gone, or a link by now
		}
		flat = f.disk == "" && !git
		entries, more := list(dir, room)
		room, cut = room-len(entries), more
		in, err := rulesIn(f.rules, dir, nfc(f.disk))
		if err != nil {
			dir.Close()
			return nil, nil, nil, false, err
		}
		for _, e := range entries {
			if cut && know.Met != nil {
				break // not all of its files are on this list
			}
			if !e.IsDir() {
				take(f, in, dir, e)
			} else if next, ok := below(f, e.Name(), in); ok && !flat {
				queue = append(queue, next)
			}
		}
		dir.Close()
		seen[nfc(f.disk)] = !cut
	}
	if !cut || know.Met == nil {
		return found, left, inner, cut, nil
	}
	for _, p := range know.Met { // in the folders that it did not come to
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, false, err
		}
		if dir := parent(p); seen[dir] || disk != "" && !strings.HasPrefix(p, nfc(disk)+"/") || flat && dir != "" {
			continue
		}
		at, err := onDisk(space, p)
		if err != nil {
			continue // gone
		}
		for f, ok := top, true; ok; {
			dir, _, err := enter(f.disk)
			if err != nil || dir == nil {
				break
			}
			in, err := rulesIn(f.rules, dir, nfc(f.disk))
			name, _, further := strings.Cut(strings.TrimPrefix(at[len(f.disk):], "/"), "/")
			if st, lerr := dir.Lstat(name); err == nil && !further && lerr == nil && !st.IsDir() {
				take(f, in, dir, fs.FileInfoToDirEntry(st))
			}
			if dir.Close(); err != nil {
				return nil, nil, nil, false, err
			}
			if f, ok = below(f, name, in); !further {
				break
			}
		}
	}
	return found, left, inner, false, nil
}

// whyNot says why a file that can be read is left out all the same, "" when it is not. found is how many there are by now.
func whyNot(space *os.Root, dir, name string, found int) string {
	is, err := tracked(space, dir, name)
	switch {
	case err != nil || !lfsync.ValidPath(nfc(join(dir, name))):
		return WhyUnreadable
	case is:
		return WhyTracked
	case found == contract.ValueFilesPerProjectMax:
		return WhyTooMany
	}
	return ""
}

// Synced is a folder of the space as the disk spells it, in NFC; ErrLeftOut for one that the file sync leaves out.
func Synced(space *os.Root, folder string) (string, error) {
	disk, err := onDisk(space, folder)
	if err == nil {
		_, err = rulesAbove(space, disk)
	}
	return nfc(disk), err
}

// rulesAbove are the rules of the folders above disk, as the disk spells it; ErrLeftOut when they leave it out.
func rulesAbove(space *os.Root, disk string) (lfsync.FolderRules, error) {
	rules := lfsync.NewFolderRules()
	for at := ""; at != disk; {
		dir, err := openPath(space, at)
		if err != nil {
			return rules, err
		}
		rules, err = rulesIn(rules, dir, nfc(at))
		dir.Close()
		if err != nil {
			return rules, err
		}
		next, _, _ := strings.Cut(strings.TrimPrefix(disk[len(at):], "/"), "/")
		if at = join(at, next); rules.LeavesOut(nfc(at)) {
			return rules, ErrLeftOut
		}
	}
	return rules, nil
}

// ProjectRoot is the project of a folder (values.md §1): the closest folder at or above it, inside the space, with a .git,
// else the folder itself; spelled as the disk spells it, in NFC.
func ProjectRoot(space *os.Root, folder string) (string, error) {
	disk, err := onDisk(space, folder)
	if err != nil {
		return "", err
	}
	for at := disk; ; at = parent(at) {
		dir, err := openPath(space, at)
		if err != nil {
			return "", err
		}
		_, err = dir.Lstat(".git")
		dir.Close()
		switch {
		case err == nil:
			return nfc(at), nil
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		case at == "":
			return nfc(disk), nil
		}
	}
}

// rulesIn adds the rule files of the folder at p, which is open as dir, to the rules of the folder above it. One that
// cannot be read is an error: what it leaves out is not known then. A link or a folder at its name says nothing.
func rulesIn(rules lfsync.FolderRules, dir *os.Root, p string) (_ lfsync.FolderRules, unread error) {
	read := func(dir *os.Root, name string) []byte {
		data, _, _, err := readFile(dir, name, contract.TrustFileMaxBytes)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			if at, lerr := dir.Lstat(name); lerr != nil || at.Mode().IsRegular() {
				unread = err
			}
		}
		return data
	}
	var exclude []byte
	if info, err := openPath(dir, ".git/info"); err == nil {
		exclude = read(info, "exclude")
		info.Close()
	}
	return rules.In(p, read(dir, ".gitignore"), read(dir, ".lunafoldignore"), exclude), unread
}

// readText reads an environment file, or says why it is left out.
func readText(dir *os.Root, e os.DirEntry) (text []byte, st fs.FileInfo, why string) {
	if e.Type()&fs.ModeSymlink != 0 {
		return nil, nil, WhyLink
	}
	text, st, whole, err := readFile(dir, e.Name(), contract.ValueFileMaxBytes)
	switch {
	case err != nil:
		return nil, nil, WhyUnreadable
	case !whole:
		return nil, nil, WhyTooLarge
	case bytes.IndexByte(text, 0) >= 0:
		return nil, nil, WhyNotText
	}
	return text, st, ""
}

// readFile reads the regular file name in dir, at most limit bytes of it; whole: that is all of it. st is the file as it was
// opened.
func readFile(dir *os.Root, name string, limit int64) (data []byte, st fs.FileInfo, whole bool, err error) {
	f, err := openFile(dir, name)
	if err != nil {
		return nil, nil, false, err
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil {
		return nil, nil, false, err
	}
	data, err = io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, nil, false, err
	}
	return data[:min(int64(len(data)), limit)], st, int64(len(data)) <= limit, nil
}

// os.Root keeps every path inside the space, but it follows links in there, and a server can put one at any place. So a
// folder or file is opened one name at a time, and only counts when that name still is no link and stands for what was
// opened. A pipe or a device is never read, and opening one does not block.

func openFile(dir *os.Root, name string) (*os.File, error) {
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = &fs.PathError{Op: "open", Path: name, Err: errors.New("not a regular file")}
	}
	if err == nil {
		err = standsAt(dir, name, st)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func openDir(dir *os.Root, name string) (*os.Root, error) {
	d, err := dir.OpenRoot(name + "/.") // so that name is opened as a folder: a pipe there does not block
	if err != nil {
		return nil, err
	}
	st, err := d.Stat(".")
	if err == nil {
		err = standsAt(dir, name, st)
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func standsAt(dir *os.Root, name string, opened fs.FileInfo) error {
	at, err := dir.Lstat(name)
	if err == nil && !os.SameFile(at, opened) {
		err = &fs.PathError{Op: "open", Path: name, Err: errors.New("a link")}
	}
	return err
}

// openPath opens the folder at a path below dir ("": dir itself), spelled as the disk spells it.
func openPath(dir *os.Root, p string) (*os.Root, error) {
	d, err := dir.OpenRoot(".")
	for name := range strings.SplitSeq(p, "/") {
		if err != nil || name == "" {
			break
		}
		next, nerr := openDir(d, name)
		d.Close()
		d, err = next, nerr
	}
	return d, err
}

// list reads the entries of a folder, by name and at most limit; more: there are others.
func list(dir *os.Root, limit int) (entries []os.DirEntry, more bool) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, false
	}
	defer d.Close()
	for len(entries) <= limit {
		part, err := d.ReadDir(limit + 1 - len(entries))
		entries = append(entries, part...)
		if err != nil || len(part) == 0 {
			break
		}
	}
	if more = len(entries) > limit; more {
		entries = entries[:limit]
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, more
}

// onDisk spells the folder p as the disk does. A disk that folds names opens it by other spellings too, and p may be in
// NFC where the disk has another form.
func onDisk(space *os.Root, p string) (string, error) {
	at := ""
	for name := range strings.SplitSeq(p, "/") {
		if name == "" {
			break
		}
		dir, err := openPath(space, at)
		if err != nil {
			return "", err
		}
		d, err := dir.Open(".")
		dir.Close()
		if err != nil {
			return "", err
		}
		names, err := d.Readdirnames(-1)
		d.Close()
		if err != nil {
			return "", err
		}
		i := slices.Index(names, name)
		if key := contract.APFSKey(name); i < 0 {
			i = slices.IndexFunc(names, func(n string) bool { return contract.APFSKey(n) == key })
		}
		if i < 0 {
			return "", &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
		}
		at = join(at, names[i])
	}
	return at, nil
}

func nfc(s string) string { return norm.NFC.String(s) }

func parent(p string) string { return p[:max(0, strings.LastIndexByte(p, '/'))] }

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}
