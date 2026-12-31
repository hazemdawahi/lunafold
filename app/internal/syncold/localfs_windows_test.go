package sync

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The Windows calls of the file layer (localfs_windows.go) on a real disk. localfs_test.go holds what
// every system's layer has to do.

// holdOpen opens the file or folder p as another program does, with the sharing it asks for.
func holdOpen(t *testing.T, p string, access, share uint32) *os.File {
	t.Helper()
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(h), p)
	t.Cleanup(func() { f.Close() })
	return f
}

func setAttributes(t *testing.T, p string, attrs uint32) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(p)
	if err == nil {
		err = windows.SetFileAttributes(name, attrs)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// makeJunction makes link a junction to the folder target, as mklink /J does; it needs no right.
func makeJunction(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Mkdir(link, 0o755); err != nil {
		t.Fatal(err)
	}
	// A mount point's data: its tag, the length of the rest, the places of the two names, and the
	// names, each with a zero at its end.
	sub, show := windows.StringToUTF16(`\??\`+target), windows.StringToUTF16(target)
	var data []byte
	for _, v := range []uint32{0xA0000003, uint32(8 + 2*len(sub) + 2*len(show)), uint32(2*(len(sub)-1)) << 16,
		uint32(2*len(sub)) | uint32(2*(len(show)-1))<<16} {
		data = binary.LittleEndian.AppendUint32(data, v)
	}
	for _, u := range append(sub, show...) {
		data = binary.LittleEndian.AppendUint16(data, u)
	}
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &n, nil); err != nil {
		t.Fatal(err)
	}
}

func content(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWindowsStat(t *testing.T) {
	fs, dir := openTestRoot(t)
	at := time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.UTC)
	st, err := fs.writeFile("Foo.txt", false, at.UnixMilli(), writeString("hello"), nil)
	if err != nil || st.Kind != kindFile || st.Size != 5 || st.MtimeNs != at.UnixNano() || st.Mode != 0 || st.Ino == 0 || st.Dev == 0 {
		t.Fatalf("%+v %v", st, err)
	}
	// NTFS and ReFS fold: the name opens in any case, and stays as it was written.
	if other, err := fs.lstat("fOO.TXT"); err != nil || other != st {
		t.Fatalf("in another case: %+v %v", other, err)
	}
	if got := listNames(t, fs.root); !slices.Equal(got, []string{"Foo.txt"}) {
		t.Fatalf("names %v", got)
	}
	setAttributes(t, filepath.Join(fs.root, "Foo.txt"), windows.FILE_ATTRIBUTE_READONLY)
	ro, err := fs.lstat("Foo.txt")
	ro.CtimeNs = st.CtimeNs // a change of an attribute moves it
	if err != nil || ro != st {
		t.Fatalf("read-only: %+v %v", ro, err)
	}
	if st, err := fs.mkdir("d"); err != nil || st.Kind != kindDir || st.Size != 0 {
		t.Fatalf("folder %+v %v", st, err)
	}
	for _, p := range []string{"missing", "missing/x", "Foo.txt/x"} {
		st, err := fs.lstat(p)
		var nd *notDirError
		if st.Kind != kindNone || err != nil && !errors.As(err, &nd) {
			t.Errorf("%s: %+v %v", p, st, err)
		}
	}
	if free, err := fs.freeBytes(); err != nil || free <= 0 {
		t.Fatalf("free %d %v", free, err)
	}
	// The root by a junction is the same tree under its own path.
	link := filepath.Join(dir, "way")
	makeJunction(t, fs.root, link)
	by, err := openRoot(link, false)
	if err != nil {
		t.Fatal(err)
	}
	defer by.Close()
	a, _ := fs.identity()
	b, err := by.identity()
	if err != nil || a != b || a.Birth <= 0 || !strings.EqualFold(by.root, fs.root) || by.stale() {
		t.Fatalf("by a junction: %q %+v, itself %q %+v, %v", by.root, b, fs.root, a, err)
	}
	if _, err := openRoot(filepath.Join(fs.root, "none"), false); !isNotExist(err) {
		t.Fatalf("a missing root: %v", err)
	}
}

// Two listings of one folder do not share a position, and a listing starts at the start.
func TestWindowsLists(t *testing.T) {
	fs, _ := openTestRoot(t)
	if _, err := fs.mkdir("d"); err != nil {
		t.Fatal(err)
	}
	var want []string
	for i := range 600 {
		n := fmt.Sprintf("file with a rather long name %04d.txt", i)
		want = append(want, n)
		if err := os.WriteFile(filepath.Join(fs.root, "d", n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d, err := fs.openDir("d", false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir(d)
	first, err := openList(d)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := first.Readdirnames(10); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := readDirNames(d)
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%d names, %v", len(got), err)
		}
	}
}

// The list of a folder says what a plain file and a plain folder in it is. A junction has to be asked itself.
func TestWindowsListTellsPlainEntries(t *testing.T) {
	fs, _ := openTestRoot(t)
	put(t, filepath.Join(fs.root, "runs", "best.pt"))
	put(t, filepath.Join(fs.root, "train.py"))
	makeJunction(t, filepath.Join(fs.root, "runs"), filepath.Join(fs.root, "way"))
	d, err := fs.openDir("", false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir(d)
	names, kinds, err := fs.list(d)
	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{"runs", "train.py", "way"}) || !maps.Equal(kinds, map[string]fileKind{"runs": kindDir, "train.py": kindFile}) {
		t.Fatalf("names %q, kinds %v, %v", names, kinds, err)
	}
}

// What stands at a path, asked of its folder.
func TestWindowsAsksTheFolder(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "runs", "best.pt"))
	w := &treeWatcher{root: root}
	for _, tc := range []struct {
		path      string
		dir, gone bool
	}{{"runs", true, false}, {`runs\best.pt`, false, false}, {`runs\none`, false, true}, {`none\best.pt`, false, true}, {`runs\best.pt\x`, false, true}} {
		if dir, gone := w.isDir(tc.path), isGone(filepath.Join(root, tc.path)); dir != tc.dir || gone != tc.gone {
			t.Errorf("%s: a folder %v, gone %v", tc.path, dir, gone)
		}
	}
}

// A program saves over a file two thousand times while the watcher and its callback ask what stands there: Windows refuses none of the
// saves for that. The test also says what asking the file itself would do: that refuses more than a hundred. A few may fail for another
// reason: one did once on GitHub's Arm PC, and none of 228,000 in a count made for it, on both of GitHub's PCs.
func TestWindowsQuestionsRefuseNoSave(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "best.pt")
	refused := func(ask func()) (n int) {
		stop := make(chan struct{})
		var asking gosync.WaitGroup
		asking.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					ask()
				}
			}
		})
		defer asking.Wait()
		defer close(stop)
		for range 2000 {
			put(t, file+".tmp")
			if os.Rename(file+".tmp", file) != nil {
				n++
			}
		}
		return n
	}
	w := &treeWatcher{root: root}
	nobody := refused(func() { time.Sleep(time.Millisecond) })
	folder := refused(func() { w.isDir("best.pt"); isGone(file) })
	itself := refused(func() { _, _ = os.Lstat(file) })
	t.Logf("STATUS of 2000 saves Windows refused %d while nobody asked, %d while the folder was asked, %d while the file was", nobody, folder, itself)
	if folder > nobody+5 {
		t.Error("a question to the folder makes a save fail")
	}
}

// A junction in the path is refused like a symlink, and what it stands for is neither read nor
// changed.
func TestWindowsRefusesJunctions(t *testing.T) {
	fs, dir := openTestRoot(t)
	outside := filepath.Join(dir, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "victim.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeJunction(t, outside, filepath.Join(fs.root, "way"))
	st, err := fs.lstat("way")
	if err != nil || st.Kind != kindReparse {
		t.Fatalf("a junction is %+v, %v", st, err)
	}
	var unsafe *unsafePathError
	for what, do := range map[string]func() error{
		"write":  func() error { _, err := fs.writeFile("way/victim.txt", false, 0, writeString("no"), nil); return err },
		"mkdir":  func() error { _, err := fs.mkdir("way/new"); return err },
		"remove": func() error { return fs.remove("way/victim.txt", false) },
		"open":   func() error { _, _, err := fs.openFile("way/victim.txt"); return err },
		"stat":   func() error { _, err := fs.lstat("way/victim.txt"); return err },
		"list":   func() error { _, err := fs.openDir("way", false); return err },
		"rename": func() error { return fs.rename("way/victim.txt", "x") },
	} {
		if err := do(); !errors.As(err, &unsafe) {
			t.Errorf("%s through a junction: %v", what, err)
		}
	}
	if got := content(t, filepath.Join(outside, "victim.txt")); got != "keep" || len(listNames(t, outside)) != 1 {
		t.Fatalf("outside changed: %q, %v", got, listNames(t, outside))
	}
}

// Names that Windows takes for something else reach no call (D-423).
func TestWindowsRefusesItsNames(t *testing.T) {
	fs, _ := openTestRoot(t)
	if _, err := fs.writeFile("a", false, 0, writeString("a"), nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a:b", "a::$DATA", "aux.c", "nul", "x.", "x ", "sub./y", "what?"} {
		_, werr := fs.writeFile(p, false, 0, writeString("no"), nil)
		_, serr := fs.lstat(p)
		if !IsUnsafePath(werr) || !IsUnsafePath(serr) || !IsUnsafePath(fs.remove(p, false)) {
			t.Errorf("%q: write %v, stat %v", p, werr, serr)
		}
	}
	if got := listNames(t, fs.root); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("names %v", got)
	}
}

// An 8.3 name that opens an entry with another name is refused by every call: "GIT~1/config" gets
// nobody to .git/config (D-423). An entry whose own name looks like one is like any other.
func TestWindowsRefusesShortNames(t *testing.T) {
	fs, _ := openTestRoot(t)
	for _, p := range []string{"OWN~1.TXT", "OWN~2/f.txt", "long folder name/f.txt", "long file name.txt"} {
		if _, err := fs.writeFile(p, false, 0, writeString(p), nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"OWN~1.TXT", "own~2/f.txt"} {
		if st, err := fs.lstat(p); err != nil || st.Kind != kindFile {
			t.Fatalf("%s by its own name: %+v %v", p, st, err)
		}
	}
	if err := fs.remove("OWN~1.TXT", false); err != nil {
		t.Fatal(err)
	}
	short := func(name string) string {
		long, err := windows.UTF16PtrFromString(filepath.Join(fs.root, name))
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]uint16, windows.MAX_LONG_PATH)
		if _, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf))); err != nil {
			t.Fatal(err)
		}
		return filepath.Base(windows.UTF16ToString(buf))
	}
	dir, file := short("long folder name"), short("long file name.txt")
	if !shortName(dir) || !shortName(file) {
		t.Skipf("this volume makes no short names: %q, %q", dir, file)
	}
	for _, p := range []string{dir, dir + "/f.txt", file} {
		_, serr := fs.lstat(p)
		_, _, oerr := fs.openFile(p)
		_, werr := fs.writeFile(p, false, 0, writeString("no"), nil)
		_, merr := fs.mkdir(p + "/new")
		for what, err := range map[string]error{"stat": serr, "open": oerr, "write": werr, "mkdir": merr,
			"remove": fs.remove(p, false), "rename": fs.rename(p, "moved")} {
			var unsafe *unsafePathError
			if err != nil && (what == "open" && p == dir || what == "mkdir" && p != dir) {
				continue // a folder does not open as a file, and a file holds no folder, whatever their names are
			}
			if !errors.As(err, &unsafe) || unsafe.rule != "windows_short_name" {
				t.Errorf("%s %q: %v", what, p, err)
			}
		}
	}
	if got := listNames(t, fs.root); !slices.Equal(got, []string{"OWN~2", "long file name.txt", "long folder name"}) {
		t.Fatalf("names %q", got)
	}
	for _, p := range []string{"long folder name/f.txt", "long file name.txt"} {
		if got := content(t, filepath.Join(fs.root, p)); got != p {
			t.Fatalf("%s holds %q", p, got)
		}
	}
}

// Paths past 260 characters, below the root and of the root itself.
func TestWindowsLongPaths(t *testing.T) {
	fs, _ := openTestRoot(t)
	seg := strings.Repeat("d", 60)
	deep := strings.Join([]string{seg, seg, seg, seg, seg}, "/")
	if _, err := fs.writeFile(deep+"/f.txt", false, 0, writeString("deep"), nil); err != nil {
		t.Fatal(err)
	}
	if err := fs.rename(deep+"/f.txt", deep+"/g.txt"); err != nil {
		t.Fatal(err)
	}
	if b, err := fs.readFile(deep+"/g.txt", 100); err != nil || string(b) != "deep" {
		t.Fatalf("%q %v", b, err)
	}
	low, err := openRoot(filepath.Join(fs.root, filepath.FromSlash(deep)), false)
	if err != nil {
		t.Fatal(err)
	}
	defer low.Close()
	if len(low.root) < 300 || low.stale() {
		t.Fatalf("root of %d characters, stale %v", len(low.root), low.stale())
	}
	if _, err := low.freeBytes(); err != nil {
		t.Fatal(err)
	}
	if err := fs.remove(deep+"/g.txt", false); err != nil {
		t.Fatal(err)
	}
}

// Another program that shares deletes keeps nobody from replacing or removing the file it has open.
// It goes on reading what it opened, and the name is free at once.
func TestWindowsReplacesAnOpenFile(t *testing.T) {
	fs, _ := openTestRoot(t)
	p := filepath.Join(fs.root, "f.txt")
	write := func(s string) {
		t.Helper()
		if _, err := fs.writeFile("f.txt", false, 0, writeString(s), nil); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	reader := holdOpen(t, p, windows.GENERIC_READ, shareAll)
	write("two")
	if got := content(t, p); got != "two" {
		t.Fatalf("content %q", got)
	}
	if b, err := io.ReadAll(reader); err != nil || string(b) != "one" {
		t.Fatalf("the reader sees %q, %v", b, err)
	}
	holdOpen(t, p, windows.GENERIC_READ, shareAll)
	if err := fs.remove("f.txt", false); err != nil {
		t.Fatal(err)
	}
	write("three")
}

// A program that does not share deletes does: the call fails, the file stays whole, no temp file is
// left, and it works once the program closed the file.
func TestWindowsLeavesABusyFile(t *testing.T) {
	fs, _ := openTestRoot(t)
	p := filepath.Join(fs.root, "f.txt")
	write := func(s string) error {
		_, err := fs.writeFile("f.txt", false, 0, writeString(s), nil)
		return err
	}
	if err := write("one"); err != nil {
		t.Fatal(err)
	}
	busy := holdOpen(t, p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	werr, rerr, merr := write("two"), fs.remove("f.txt", false), fs.rename("f.txt", "g.txt")
	t.Logf("write: %v; remove: %v; rename: %v", werr, rerr, merr)
	if werr == nil || rerr == nil || merr == nil || isNotExist(werr) || isNotExist(rerr) {
		t.Fatalf("write %v, remove %v, rename %v", werr, rerr, merr)
	}
	if got := content(t, p); got != "one" || len(listNames(t, fs.root)) != 1 {
		t.Fatalf("content %q, names %v", got, listNames(t, fs.root))
	}
	busy.Close()
	if err := write("two"); err != nil || content(t, p) != "two" {
		t.Fatalf("after it was closed: %v", err)
	}
}

// A file that its program keeps from being read is there, and still says whether it changed; a folder in
// its place is no such file. A folder that is a program's current one cannot be removed, and the error is
// not that something is in it.
func TestWindowsTellsHeldFromGone(t *testing.T) {
	fs, _ := openTestRoot(t)
	st, err := fs.writeFile(".gitignore", false, 0, writeString("x\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	held := holdOpen(t, filepath.Join(fs.root, ".gitignore"), windows.GENERIC_READ, 0)
	_, rerr := fs.readFile(".gitignore", maxRuleBytes)
	now, lerr := fs.lstat(".gitignore")
	t.Logf("read: %v", rerr)
	if !fs.unread(rerr) || lerr != nil || !now.sameFile(st) {
		t.Fatalf("read %v, stat %+v %v, written %+v", rerr, now, lerr, st)
	}
	held.Close()
	if _, err := fs.mkdir("d"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"d", "none", "d/none", ".gitignore/none"} {
		if _, err := fs.readFile(p, maxRuleBytes); err == nil || fs.unread(err) {
			t.Fatalf("%s counts as a file that cannot be read: %v", p, err)
		}
	}
	d, err := fs.openDir("d", false)
	if err != nil {
		t.Fatal(err)
	}
	if names, err := readDirNames(d); err != nil || len(names) != 0 {
		t.Fatalf("an empty folder: %v %v", names, err)
	}
	closeDir(d)
	if err := reallyEmpty(noDir); err == nil || isNotExist(err) {
		t.Fatalf("no folder at all: %v", err)
	}
	t.Chdir(filepath.Join(fs.root, "d"))
	err = fs.remove("d", true)
	t.Logf("remove: %v", err)
	if err == nil || errors.Is(err, syscall.ENOTEMPTY) {
		t.Fatalf("removing the current folder: %v", err)
	}
	if err := os.Chdir(fs.root); err != nil { // t.Chdir would keep d open to come back to it
		t.Fatal(err)
	}
	if err := fs.remove("d", true); err != nil {
		t.Fatal(err)
	}
}

// What another program does to a file right after it was written is a change for the next scan: the
// stat that comes back is of what was written here. A file nobody touched keeps that stat.
func TestWindowsStatsWhatItWrote(t *testing.T) {
	fs, _ := openTestRoot(t)
	st, err := fs.writeFile("f.txt", false, 0, writeString("one"), func(localStat) error {
		for _, tmp := range listNames(t, fs.root) { // the file under its first name, just before the rename
			f := holdOpen(t, filepath.Join(fs.root, tmp), windows.FILE_APPEND_DATA|windows.SYNCHRONIZE, shareAll)
			if _, err := f.WriteString(" more"); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
		return nil
	})
	if err != nil || st.Size != 3 {
		t.Fatalf("%+v %v", st, err)
	}
	if now, err := fs.lstat("f.txt"); err != nil || now.Size != 8 || now.sameFile(st) {
		t.Fatalf("the change is not seen: %+v, written %+v, %v", now, st, err)
	}
	for _, mtimeMs := range []int64{0, 1_700_000_000_123} {
		st, err := fs.writeFile("g.txt", false, mtimeMs, writeString("two"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if now, err := fs.lstat("g.txt"); err != nil || now != st {
			t.Fatalf("untouched: %+v, written %+v, %v", now, st, err)
		}
	}
}

// git makes its objects read-only; they are replaced and removed like any file. Volumes without POSIX
// semantics take the plain calls.
func TestWindowsReadOnlyFiles(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprintf("plain=%v", plain), func(t *testing.T) {
			noPosix = plain
			t.Cleanup(func() { noPosix = false })
			fs, _ := openTestRoot(t)
			for i, p := range []string{"replaced", "removed", "moved"} {
				if _, err := fs.writeFile(p, false, 0, writeString(p), nil); err != nil {
					t.Fatal(i, err)
				}
				setAttributes(t, filepath.Join(fs.root, p), windows.FILE_ATTRIBUTE_READONLY)
			}
			if _, err := fs.writeFile("replaced", false, 0, writeString("new"), nil); err != nil {
				t.Fatal(err)
			}
			if err := fs.remove("removed", false); err != nil {
				t.Fatal(err)
			}
			if err := fs.rename("moved", "d/moved"); err != nil {
				t.Fatal(err)
			}
			if got := listNames(t, fs.root); !slices.Equal(got, []string{"d", "replaced"}) || content(t, filepath.Join(fs.root, "replaced")) != "new" {
				t.Fatalf("names %v", got)
			}
			if err := fs.rename("replaced", "d/moved"); !errors.Is(err, syscall.EEXIST) {
				t.Fatalf("a move replaced a file: %v", err)
			}
			if err := fs.remove("d", true); !errors.Is(err, syscall.ENOTEMPTY) {
				t.Fatalf("removing a folder with a file: %v", err)
			}
		})
	}
}

// What a lost run wrote is told by the times of its files (state.md §8.2): none is later than the clock that this program
// reads once the one that wrote is gone. One may be: Windows can set its clock back in between.
func TestWindowsNoFileIsLaterThanTheEndOfItsProgram(t *testing.T) {
	dir, late := t.TempDir(), 0
	for range 50 {
		cmd := exec.Command("cmd", "/c", "echo x>f.txt")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		end := time.Now()
		st, err := os.Stat(filepath.Join(dir, "f.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if d := st.ModTime().Sub(end); d > 0 {
			t.Logf("later by %v", d)
			late++
		}
	}
	if late > 1 {
		t.Errorf("%d of 50 files are later than the end of their program", late)
	}
}

// What engine.older (D-712) needs of the disk: whatever is done to an entry gives it a later change time, also when a program
// sets an old time on it, and whatever is done in a folder gives the folder one.
func TestWindowsChangeTimes(t *testing.T) {
	fs, _ := openTestRoot(t)
	at := func(name string) string { return filepath.Join(fs.root, filepath.FromSlash(name)) }
	put := func(name, text string) func() error {
		return func() error { return os.WriteFile(at(name), []byte(text), 0o600) }
	}
	if err := errors.Join(os.Mkdir(at("d"), 0o755), put("d/a.txt", "a")()); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		what, before, after string
		do                  func() error
	}{
		{"a new file", "d", "d", put("d/b.txt", "b")},
		{"other text", "d/b.txt", "d/b.txt", put("d/b.txt", "bb")},
		{"an old time", "d/b.txt", "d/b.txt", func() error { return os.Chtimes(at("d/b.txt"), old, old) }},
		{"a rename, for the file", "d/b.txt", "d/c.txt", func() error { return os.Rename(at("d/b.txt"), at("d/c.txt")) }},
		{"a rename, for the folder", "d", "d", func() error { return os.Rename(at("d/c.txt"), at("d/b.txt")) }},
		{"a delete", "d", "d", func() error { return os.Remove(at("d/b.txt")) }},
		{"a move out of it", "d", "d", func() error { return os.Rename(at("d/a.txt"), at("a.txt")) }},
	} {
		before := fs.changeTime(c.before)
		time.Sleep(30 * time.Millisecond) // the clock of the disk goes in steps
		if err := c.do(); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if after := fs.changeTime(c.after); before == 0 || after <= before {
			t.Errorf("%s: the change time was %d and is %d", c.what, before, after)
		}
	}
}

// A plain delete ends when the last program closes the file. Until then nobody can open the name, and
// it counts as gone.
func TestWindowsPendingDeleteIsGone(t *testing.T) {
	noPosix = true
	t.Cleanup(func() { noPosix = false })
	fs, _ := openTestRoot(t)
	if _, err := fs.writeFile("f.txt", false, 0, writeString("x"), nil); err != nil {
		t.Fatal(err)
	}
	reader := holdOpen(t, filepath.Join(fs.root, "f.txt"), windows.GENERIC_READ, shareAll)
	if err := fs.remove("f.txt", false); err != nil {
		t.Fatal(err)
	}
	if st, err := fs.lstat("f.txt"); err != nil || st.Kind != kindNone {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := fs.readFile("f.txt", 10); !isNotExist(err) || fs.unread(err) {
		t.Fatalf("reading it: %v", err)
	}
	reader.Close()
	if _, err := fs.writeFile("f.txt", false, 0, writeString("y"), nil); err != nil {
		t.Fatal(err)
	}
}

// A rename that changes only the case of a name goes through, and a file written again at once under
// another case of its name has the case it was written with.
func TestWindowsCaseOfNames(t *testing.T) {
	fs, _ := openTestRoot(t)
	if _, err := fs.writeFile("Readme.md", false, 0, writeString("x"), nil); err != nil {
		t.Fatal(err)
	}
	if err := fs.rename("Readme.md", "README.md"); err != nil {
		t.Fatal(err)
	}
	if got := listNames(t, fs.root); !slices.Equal(got, []string{"README.md"}) {
		t.Fatalf("after the rename: %v", got)
	}
	if err := fs.remove("README.md", false); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.writeFile("readme.md", false, 0, writeString("y"), nil); err != nil {
		t.Fatal(err)
	}
	if got := listNames(t, fs.root); !slices.Equal(got, []string{"readme.md"}) {
		t.Fatalf("written again in another case: %v", got)
	}
}

// Reading a file or having its folder open keeps nobody from replacing, renaming or deleting it.
func TestWindowsOpensShareDeletes(t *testing.T) {
	fs, dir := openTestRoot(t)
	if _, err := fs.writeFile("d/f.txt", false, 0, writeString("x"), nil); err != nil {
		t.Fatal(err)
	}
	f, st, err := fs.openFile("d/f.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Remove(filepath.Join(fs.root, "d", "f.txt")); err != nil {
		t.Fatalf("the file is held: %v", err)
	}
	if b, err := io.ReadAll(f); err != nil || string(b) != "x" || st.Size != 1 {
		t.Fatalf("%q %v", b, err)
	}
	if after, err := statHandle(dirHandle(f.Fd())); err != nil || !after.sameFile(st) {
		t.Fatalf("by the handle: %+v, %+v, %v", after, st, err)
	}
	f.Close()
	if err := os.Rename(fs.root, filepath.Join(dir, "moved")); err != nil {
		t.Fatalf("the linked folder is held: %v", err)
	}
	if !fs.stale() {
		t.Fatal("a moved root is not stale")
	}
}

// A transcript is appended to in place, but not through a symlink or a hard link.
func TestWindowsOpensInPlace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "conf")
	d, err := OpenConfinedDir(root, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.WriteFile("a/log.jsonl", []byte("one\n"), false); err != nil {
		t.Fatal(err)
	}
	f, err := d.OpenRW("a/log.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("two\n"), 4); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := content(t, filepath.Join(root, "a", "log.jsonl")); got != "one\ntwo\n" {
		t.Fatalf("%q", got)
	}
	if err := os.Link(filepath.Join(root, "a", "log.jsonl"), filepath.Join(root, "second")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OpenRW("a/log.jsonl"); !IsUnsafePath(err) {
		t.Fatalf("a file with two links: %v", err)
	}
	if err := d.SyncDir("a"); err != nil {
		t.Fatalf("flushing a folder: %v", err)
	}
	holdOpen(t, filepath.Join(root, "a"), windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ)
	if err := d.SyncDir("a"); err != nil {
		t.Fatalf("flushing a folder that another program keeps from writes: %v", err)
	}
}

// What a private root makes belongs to its user and the system only, whatever list its folder hands
// down.
func TestWindowsPrivateFolders(t *testing.T) {
	root := filepath.Join(t.TempDir(), "conf")
	d, err := OpenConfinedDir(root, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.WriteFile("a/x", []byte("x"), false); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(filepath.Join(root, "a"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, cerr := sd.Control()
	dacl, _, derr := sd.DACL()
	if cerr != nil || derr != nil || control&windows.SE_DACL_PROTECTED == 0 || dacl.AceCount != 2 {
		t.Fatalf("access list %s, %v %v", sd, cerr, derr)
	}
}

// A symlink keeps its target, for a file and for a folder, and is replaced like any entry.
func TestWindowsSymlinks(t *testing.T) {
	fs, dir := openTestRoot(t)
	if _, err := fs.writeFile("docs/a.txt", false, 0, writeString("a"), nil); err != nil {
		t.Fatal(err)
	}
	st, err := fs.writeSymlink("file", "docs/a.txt", nil)
	if errors.Is(err, syscall.EPERM) {
		t.Skip("this user may not make symlinks (Developer Mode is off)")
	}
	if err != nil || st.Kind != kindSymlink || content(t, filepath.Join(fs.root, "file")) != "a" {
		t.Fatalf("%+v %v", st, err)
	}
	for _, tc := range []struct{ rel, target string }{
		{"folder", "docs"}, {"folder", "docs/a.txt"}, {"folder", "docs"}, // a folder's link over a file's and back
		{"docs/up", "../docs/a.txt"}, {"dangling", "no/such"}, {"out", "../elsewhere"}, {"rooted", "/Users/sam/x"},
	} {
		if st, err := fs.writeSymlink(tc.rel, tc.target, nil); err != nil || st.Kind != kindSymlink {
			t.Fatalf("%s to %s: %+v %v", tc.rel, tc.target, st, err)
		}
		if got, err := fs.readlink(tc.rel); err != nil || got != tc.target {
			t.Fatalf("%s: %q %v, want %q", tc.rel, got, err, tc.target)
		}
	}
	if got := listNames(t, filepath.Join(fs.root, "folder")); !slices.Contains(got, "a.txt") {
		t.Fatalf("through the folder's link: %v", got)
	}
	if _, err := fs.writeFile("folder", false, 0, writeString("a file now"), nil); err != nil {
		t.Fatal(err)
	}
	if err := fs.remove("file", false); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"C:/x", "//srv/share/x"} {
		if _, err := fs.writeSymlink("bad", target, nil); !errors.Is(err, errLocalTarget) {
			t.Fatalf("%s: %v", target, err)
		}
	}
	makeSymlink(t, filepath.Join(dir, "elsewhere"), filepath.Join(fs.root, "drive"))
	_, err = fs.readlink("drive")
	if st, serr := fs.lstat("drive"); !errors.Is(err, errLocalTarget) || serr != nil || st.Kind != kindReparse {
		t.Fatalf("a link to a drive: %v, %+v %v", err, st, serr)
	}
	if got := listNames(t, fs.root); slices.ContainsFunc(got, func(n string) bool { return strings.HasPrefix(n, tmpPrefix) }) {
		t.Fatalf("temp files left: %v", got)
	}
}

// A link of another device whose target would name a drive or a server here is not made, and stays
// there. TestWindowsDiskKeepsALinkToADrive has the other way round.
func TestWindowsLeavesOutALinkToADrive(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", contract.PutSymlink("drive", contract.BaseAbsent(), "C:/tools", 1000),
		contract.PutSymlink("server", contract.BaseAbsent(), "//srv/share/x", 1000))
	d := c.device("PC", contract.DeviceLaptop)
	d.rescan()
	if got := d.refusals(); !slices.Equal(got, []string{"drive symlink_unsupported", "server symlink_unsupported"}) {
		t.Fatalf("warnings %q", got)
	}
	if got := c.remotePaths(""); !slices.Equal(got, []string{"drive", "server"}) || len(d.names("")) != 0 || len(d.st.requests()) != 0 {
		t.Fatalf("the space has %v, the PC %v, commits %+v", got, d.names(""), d.st.requests())
	}
}
