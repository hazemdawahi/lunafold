package sync

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The rules of a Windows PC's disk (D-423, D-425), on every system: the device's disk refuses what
// Windows refuses, says nothing about the executable bit, and git's small files stand for symlinks.

// refusals lists a device's unsafe_path warnings as "path rule".
func (d *device) refusals() []string {
	var out []string
	for _, w := range d.warnings(contract.WarnUnsafePath) {
		out = append(out, fmt.Sprint(w.Details["path"], " ", w.Details["rule"]))
	}
	slices.Sort(out)
	return out
}

// What the disk of a PC cannot hold is named, and is no part of what still comes: a computer that joins would wait for it for ever.
func TestNothingWaitsForANameThatTheDiskCannotHold(t *testing.T) {
	c := newCluster(t)
	for _, p := range []string{"src/aux.c", "src/ok.c", "con/deep/f.txt", "con/g.txt"} {
		c.commitAs("dev_mac", "Mac", c.fileChange(p, "a", contract.BaseAbsent()))
	}
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk()) // on a real clock: a count is a second older than the next
	var got []contract.ProjectRestore
	eventually(t, 10*time.Second, "all that can come is counted as here", func() bool {
		projects, listed := pc.s.RestoreProjects()
		got = projects
		return listed && len(projects) == 2 && !slices.ContainsFunc(projects, func(p contract.ProjectRestore) bool { return p.Here != p.Files || p.Left != 0 })
	})
	for _, p := range got {
		want, files := []string(nil), int64(1)
		if p.Path == "" {
			want, files = []string{"con", "src/aux.c"}, 0
		}
		if p.Files != files || !slices.Equal(p.Refused, want) {
			t.Errorf("%+v", p)
		}
	}
}

func TestWindowsDiskSkipsNamesItCannotHold(t *testing.T) {
	refused := map[string]string{"src/aux.c": "a", "a:b.txt": "stream", "x.": "dot", "sp ": "space", "con/deep/f.txt": "f", "con/g.txt": "g"}
	files := map[string]string{"src/ok.c": "ok", "top.txt": "t", "node_modules/aux.js": "ignored"}
	for p, content := range refused {
		files[p] = content
	}
	c := newCluster(t)
	mac := func(changes ...contract.Change) { c.commitAs("dev_mac", "Mac", changes...) }
	for p, content := range files {
		mac(c.fileChange(p, content, contract.BaseAbsent()))
	}
	r := newRetryRigIn(t, c, "PC", contract.DeviceLaptop, onWindowsDisk())
	before := c.remotePaths("")
	secret := map[string]bool{}
	for p := range refused {
		secret[c.mustEntry(p).Chunks[0].SHA256] = true
	}
	var mu gosync.Mutex
	fetched := 0
	r.d.st.mu.Lock()
	r.d.st.onGetBlob = func(sha string) error {
		mu.Lock()
		defer mu.Unlock()
		if secret[sha] {
			fetched++
		}
		return nil
	}
	r.d.st.mu.Unlock()
	want := []string{"a:b.txt windows_char", "con windows_reserved", "sp  windows_trailing", "src/aux.c windows_reserved", "x. windows_trailing"}
	check := func(when string) {
		t.Helper()
		if got := r.d.refusals(); !slices.Equal(got, want) {
			t.Fatalf("%s: warnings %q, want %q", when, got, want)
		}
		if got := c.remotePaths(""); !slices.Equal(got, before) {
			t.Fatalf("%s: remote paths %v, want %v", when, got, before)
		}
		if got := r.d.names(""); !slices.Equal(got, []string{"src", "top.txt"}) {
			t.Fatalf("%s: on the disk %q", when, got)
		}
		r.d.mustRead("src/ok.c", "ok")
		if head := c.base.Head(testNS); r.d.s.AppliedSeq(testNS) != head {
			t.Fatalf("%s: applied %d of %d", when, r.d.s.AppliedSeq(testNS), head)
		}
		if fetched != 0 || len(r.d.st.requests()) != 0 {
			t.Fatalf("%s: %d downloads of what cannot be written, commits %+v", when, fetched, r.d.st.requests())
		}
	}
	check("after the first copy")
	index := r.d.st.indexCalls()
	r.d.rescan()
	r.d.rescan()
	if got := r.d.st.indexCalls(); got != index {
		t.Fatalf("%d index requests for names that cannot change", got-index)
	}
	check("after two rescans")
	r.d.restart()
	check("after a restart")

	// A new version is not written either, and is no reason to delete anything.
	changed := c.fileChange("src/aux.c", "changed on the Mac", contract.BaseVersion(c.mustEntry("src/aux.c").Version))
	secret[changed.Chunks[0].SHA256] = true
	mac(changed)
	r.d.apply()
	r.d.rescan()
	check("after a new version")

	// The PC deletes the folder: what it never had stays, and its owner is told.
	r.d.remove("src")
	r.d.rescan()
	c.noEntry("src/ok.c")
	if got := c.remoteContent("src/aux.c"); got != "changed on the Mac" {
		t.Fatalf("src/aux.c is %q", got)
	}
	if w := r.d.warnings(contract.WarnDeleteKept); len(w) != 1 || w[0].Details["reason"] != "not_synced" {
		t.Fatalf("delete_kept warnings %+v", w)
	}

	// Deleted or renamed where it can be: the warnings go.
	mac(contract.Delete("src/aux.c", contract.BaseVersion(c.mustEntry("src/aux.c").Version), false))
	mac(contract.Delete("con", contract.BaseVersion(c.mustEntry("con").Version), true))
	mac(contract.Delete("a:b.txt", contract.BaseVersion(c.mustEntry("a:b.txt").Version), false), c.fileChange("a-b.txt", "stream", contract.BaseAbsent()))
	r.d.apply()
	r.d.mustRead("a-b.txt", "stream")
	if got := r.d.refusals(); !slices.Equal(got, []string{"sp  windows_trailing", "x. windows_trailing"}) {
		t.Fatalf("warnings %q", got)
	}
}

// Some programs make such a name on the PC all the same. It stays there, with a warning that goes
// with it, and never reaches the disk calls.
func TestWindowsDiskKeepsItsOwnRefusedNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.WriteFile cannot make these names there")
	}
	c := newCluster(t)
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{
		"nul.txt": "n", "aux/x.txt": "x", "ok.txt": "o", ".gitignore": "*.log\n", "con.log": "ignored"}))
	c.mustEntry("ok.txt")
	for _, p := range []string{"nul.txt", "aux", "aux/x.txt", "con.log"} {
		c.noEntry(p)
	}
	if got := d.refusals(); !slices.Equal(got, []string{"aux windows_reserved", "nul.txt windows_reserved"}) {
		t.Fatalf("warnings %q", got)
	}
	d.remove("nul.txt")
	d.rescan()
	if got := d.refusals(); !slices.Equal(got, []string{"aux windows_reserved"}) {
		t.Fatalf("warnings %q", got)
	}
	// Another device has something of that name: neither side touches the other's.
	c.commitAs("dev_other", "Other", c.fileChange("aux/y.txt", "elsewhere", contract.BaseAbsent()))
	d.apply()
	d.rescan()
	d.mustRead("aux/x.txt", "x")
	c.mustEntry("aux/y.txt")
	c.noEntry("aux/x.txt")
	if d.exists("aux/y.txt") {
		t.Fatal("written below a refused name")
	}
}

func TestWindowsDiskRefusesNamesBeforeACall(t *testing.T) {
	fs, _ := openTestRoot(t)
	fs.windows = true
	for _, p := range []string{"a:b", "d/aux", "x.", `d\e`} {
		_, werr := fs.writeFile(p, false, 0, writeString("no"), nil)
		_, lerr := fs.writeSymlink(p, "t", nil)
		_, merr := fs.mkdir(p + "/x")
		_, serr := fs.lstat(p)
		_, _, oerr := fs.openFile(p)
		_, rerr := fs.readlink(p)
		for _, err := range []error{werr, lerr, merr, serr, oerr, rerr, fs.remove(p, false), fs.rename("q", p)} {
			if !IsUnsafePath(err) {
				t.Errorf("%q: %v", p, err)
			}
		}
	}
	if got := listNames(t, fs.root); len(got) != 0 {
		t.Fatalf("on the disk: %q", got)
	}
}

// The file layer refuses a name by which Windows opens another entry, its short name ("GIT~1" for
// .git). What has that name stays on the other devices until the name is free.
func TestWindowsDiskReportsAShortName(t *testing.T) {
	const short = "LONGNA~1.TXT"
	var taken atomic.Bool
	taken.Store(true)
	old := statEntry
	statEntry = func(d dirHandle, name string) (localStat, error) {
		if taken.Load() && name == short {
			return localStat{}, &unsafePathError{path: name, rule: "windows_short_name"}
		}
		return old(d, name)
	}
	t.Cleanup(func() { statEntry = old })
	c := newCluster(t)
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"long name.txt": "long", "a.txt": "a"}))
	c.commitAs("dev_mac", "Mac", c.fileChange(short, "short", contract.BaseAbsent()))
	d.apply()
	d.rescan()
	if got := d.refusals(); !slices.Equal(got, []string{short + " windows_short_name"}) || !slices.Equal(d.names(""), []string{"a.txt", "long name.txt"}) {
		t.Fatalf("warnings %q, on the disk %q", got, d.names(""))
	}
	if got := c.remoteContent(short); got != "short" {
		t.Fatalf("remote %q", got)
	}
	taken.Store(false)
	d.remove("long name.txt")
	d.rescan()
	d.mustRead(short, "short")
	if got := d.refusals(); len(got) != 0 {
		t.Fatalf("warnings %q", got)
	}
}

// Two names that the disk of a PC folds into one are two entries of the space. The PC holds one and
// leaves the other where it is, also with the same content: one file taken for both would be missing
// under the other name at the next scan, and deleted on every device.
func TestWindowsDiskKeepsNamesItFoldsTogether(t *testing.T) {
	if fold, _ := probeFold(t.TempDir()); !fold {
		t.Skip("the test's temp folder does not fold names")
	}
	setup := func() (*cluster, func(files map[string]string)) {
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, false)
		return c, func(files map[string]string) {
			for _, p := range slices.Sorted(maps.Keys(files)) {
				c.commitAs("dev_linux", "Linux", c.fileChange(p, files[p], contract.BaseAbsent()))
			}
		}
	}
	keeps := func(c *cluster, d *device, before []string) {
		t.Helper()
		for range 2 {
			d.rescan()
			d.flush()
		}
		if got := c.remotePaths(""); !slices.Equal(got, before) || len(d.st.requests()) != 0 {
			t.Fatalf("remote paths %q, want %q; commits %+v", got, before, d.st.requests())
		}
	}

	c, linux := setup()
	id := objectID("commit")
	sha := id + "\n"
	held := map[string]string{"docs/README.md": "same", "docs/Notes.txt": "one", "src/a.txt": "a",
		".git/HEAD": "ref: refs/heads/Fix\n", objectPath(id): "a commit", ".git/refs/heads/Fix": sha}
	linux(held)
	d := c.device("PC", contract.DeviceLaptop, withCaseSensitiveSpace(), onWindowsDisk())
	linux(map[string]string{"docs/readme.md": "same", "docs/notes.txt": "two", "SRC/b.txt": "b", ".git/refs/heads/fix": sha})
	d.apply()
	keeps(c, d, c.remotePaths(""))
	for p, s := range held {
		d.mustRead(p, s)
	}
	want := []string{".git/refs/heads/fix name_collision", "SRC name_collision", "SRC/b.txt name_collision",
		"docs/notes.txt name_collision", "docs/readme.md name_collision"}
	if got := d.refusals(); !slices.Equal(got, want) {
		t.Fatalf("warnings %q, want %q", got, want)
	}
	// The name is free: the other file takes it.
	c.commitAs("dev_linux", "Linux", contract.Delete("docs/README.md", contract.BaseVersion(c.mustEntry("docs/README.md").Version), false))
	d.apply()
	d.rescan()
	d.mustRead("docs/readme.md", "same")
	if got := d.names("docs"); !slices.Equal(got, []string{"Notes.txt", "readme.md"}) || !slices.Equal(d.refusals(), want[:4]) {
		t.Fatalf("on the disk %q, warnings %q", got, d.refusals())
	}

	// Both names come with the first copy, whose files are written at the same time.
	c, linux = setup()
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("d/Name%02d.txt", i)] = "same"
		files[fmt.Sprintf("d/name%02d.txt", i)] = []string{"same", "other"}[i%2]
	}
	linux(files)
	d = c.device("PC2", contract.DeviceLaptop, withCaseSensitiveSpace(), onWindowsDisk())
	keeps(c, d, c.remotePaths(""))
	if n, w := len(d.names("d")), len(d.refusals()); n != 40 || w != 40 {
		t.Fatalf("%d files on the disk and %d warnings, want 40 and 40", n, w)
	}
	for _, n := range d.names("d") {
		d.mustRead("d/"+n, files["d/"+n])
	}
}

// A new file never takes the place of one that came after the look at its name.
func TestWindowsDiskLeavesWhatCameSince(t *testing.T) {
	fs, _ := openTestRoot(t)
	fs.windows = true
	put := func(rel string, write func(check func(localStat) error) error) {
		t.Helper()
		err := write(func(cur localStat) error {
			if cur.Kind != kindNone {
				t.Fatalf("%s: %+v", rel, cur)
			}
			return os.WriteFile(filepath.Join(fs.root, rel), []byte("came since"), 0o644)
		})
		if !errors.Is(err, errLocalChanged) {
			t.Fatalf("%s: %v", rel, err)
		}
		if b, err := os.ReadFile(filepath.Join(fs.root, rel)); err != nil || string(b) != "came since" {
			t.Fatalf("%s: %q %v", rel, b, err)
		}
	}
	put("file", func(check func(localStat) error) error {
		_, err := fs.writeFile("file", false, 0, writeString("late"), check)
		return err
	})
	put("link", func(check func(localStat) error) error {
		_, err := fs.writeSymlink("link", "file", check)
		if errors.Is(err, syscall.EPERM) {
			t.Skip("this user may not make symlinks (Developer Mode is off)")
		}
		return err
	})
	if got := listNames(t, fs.root); !slices.Equal(got, []string{"file", "link"}) {
		t.Fatalf("left behind: %q", got)
	}
}

// A program wrote into files through a memory mapping, which moves no time on Windows, so the PC does not know. Another
// device's version, delete or folder in the file's place still costs nothing of it.
func TestWindowsDiskKeepsWhatAProgramWroteUnseen(t *testing.T) {
	c := newCluster(t)
	unseen := []string{"new.db", "same.db", "gone.db", "folder.db"}
	files := map[string]string{"calm.db": "one", "calm-gone.db": "one"}
	for _, p := range unseen {
		files[p] = "one"
	}
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(files))
	d.flush()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(t), func(context.Context) error {
		for _, p := range unseen {
			d.write(p, "two")
			r := *e.recs[p]
			st, err := e.lstatPath(p)
			if err != nil {
				return err
			}
			r.Local = st // as if no time had moved
			e.setRec(p, &r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.rescan()
	d.flush()
	base := func(p string) *contract.Base {
		if got := c.remoteContent(p); got != "one" {
			t.Fatalf("%s: the space has %q", p, got)
		}
		return contract.BaseVersion(c.mustEntry(p).Version)
	}
	c.commitAs("dev_mac", "Mac", c.fileChange("new.db", "the Mac's", base("new.db")), c.fileChange("same.db", "two", base("same.db")),
		c.fileChange("calm.db", "the Mac's", base("calm.db")), contract.Delete("calm-gone.db", base("calm-gone.db"), false),
		contract.Delete("gone.db", base("gone.db"), false), contract.Delete("folder.db", base("folder.db"), false))
	c.commitAs("dev_mac", "Mac", contract.Mkdir("folder.db", contract.BaseAbsent(), time.Now().UnixMilli()))
	d.apply()
	d.flush()
	for p, want := range map[string]string{"new.db": "the Mac's", "same.db": "two", "calm.db": "the Mac's", "gone.db": "two"} {
		d.mustRead(p, want)
		if got := c.remoteContent(p); got != want {
			t.Errorf("%s: the space has %q, want %q", p, got, want)
		}
	}
	for p, want := range map[string]int{"new.db": 1, "folder.db": 1, "same.db": 0, "calm.db": 0, "calm-gone.db": 0, "gone.db": 0} {
		copies := d.conflictCopies("", p)
		if len(copies) != want || want > 0 && c.remoteContent(copies[0]) != "two" {
			t.Errorf("%s: conflict copies %q", p, copies)
		}
	}
	if d.exists("calm-gone.db") || c.mustEntry("folder.db").Kind != contract.EntryDir {
		t.Error("a file that nobody wrote into stayed, or the folder did not come")
	}
}

// gitIndexOf is a git index of the given version that lists modes by path; git writes the entries
// in the order of their paths.
func gitIndexOf(version uint32, modes map[string]uint32) []byte {
	paths := make([]string, 0, len(modes))
	for p := range modes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	be := binary.BigEndian
	b := be.AppendUint32([]byte("DIRC"), version)
	b = be.AppendUint32(b, uint32(len(paths)))
	prev := ""
	for i, p := range paths {
		start := len(b)
		b = append(b, make([]byte, 24)...)
		b = be.AppendUint32(b, modes[p])
		b = append(b, make([]byte, 12+20)...)
		flags := uint16(min(len(p), 0xfff))
		extended := version >= 3 && i%2 == 0
		if extended {
			flags |= 0x4000
		}
		b = be.AppendUint16(b, flags)
		if extended {
			b = be.AppendUint16(b, 0)
		}
		if version < 4 {
			b = append(b, p...)
			b = append(b, make([]byte, 8-(len(b)-start)%8)...)
			continue
		}
		same := 0
		for same < min(len(p), len(prev)) && p[same] == prev[same] {
			same++
		}
		b = append(b, offsetVarint(len(prev)-same)...)
		b = append(b, p[same:]...)
		b = append(b, 0)
		prev = p
	}
	return append(b, make([]byte, 20)...)
}

// offsetVarint is git's encoding of how much of the previous path an entry of version 4 drops.
func offsetVarint(n int) []byte {
	out := []byte{byte(n & 0x7f)}
	for n >>= 7; n > 0; n >>= 7 {
		n--
		out = append([]byte{byte(n&0x7f) | 0x80}, out...)
	}
	return out
}

func TestGitIndexModes(t *testing.T) {
	long := strings.Repeat("deep/", 60)
	want := map[string]uint32{"CLAUDE.md": gitLink, "a.txt": 0o100644, "bin/run.sh": gitExec, "bin/run2.sh": 0o100644,
		long + "x": gitExec, long + "y.sh": gitExec, "vendor/lib": gitSub, "z": 0o100644}
	listed := maps.Clone(want)
	listed[strings.Repeat("deep/", 210)+"x"] = gitExec // no space has a path this long
	for _, version := range []uint32{2, 3, 4} {
		data := gitIndexOf(version, listed)
		got := indexModes(data)
		if len(got) != len(want) {
			t.Fatalf("version %d: %d entries, want %d: %v", version, len(got), len(want), got)
		}
		for p, m := range want {
			if got[p] != m {
				t.Errorf("version %d: %s has mode %o, want %o", version, p, got[p], m)
			}
		}
		if n := len(indexObjects(data)); n != len(listed)-1 {
			t.Errorf("version %d: %d objects", version, n)
		}
		for n := range data { // cut off anywhere: what is there, and no crash
			for p, m := range indexModes(data[:n]) {
				if want[p] != m {
					t.Fatalf("version %d cut at %d: %q %o", version, n, p, m)
				}
			}
		}
	}
	if !bytes.Equal(offsetVarint(300), []byte{0x81, 0x2c}) || len(indexModes([]byte("garbage"))) != 0 {
		t.Error("encoding")
	}
	// The file may come from another device: a length past any number ends in no crash either.
	data := gitIndexOf(4, map[string]uint32{"ab": gitExec, "ac": gitExec})
	at := len(data) - 20 - len("c\x00") - 1 // the length in the second entry
	for _, n := range [][]byte{bytes.Repeat([]byte{0xff}, 10), append(bytes.Repeat([]byte{0xfe}, 9), 0)} {
		if got := indexModes(slices.Concat(data[:at], n, data[at+1:])); got["ab"] != gitExec {
			t.Errorf("the entry before a broken one: %v", got)
		}
	}
}

// remoteLink is the target of the remote symlink p.
func (c *cluster) remoteLink(p string) string {
	c.t.Helper()
	e := c.mustEntry(p)
	if e.Kind != contract.EntrySymlink {
		c.t.Fatalf("%s is a %s", p, e.Kind)
	}
	return e.Target
}

func (d *device) chmod(rel string, mode os.FileMode) {
	d.t.Helper()
	if err := os.Chmod(d.abs(rel), mode); err != nil {
		d.t.Fatal(err)
	}
}

func TestWindowsDiskHasNoExecutableBit(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", execChange(c, "run.sh", "v1", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	d.mustRead("run.sh", "v1")
	d.chmod("run.sh", 0o644) // what the disk says does not count, whatever it is
	d.rescan()
	if n := len(d.st.requests()); n != 0 {
		t.Fatalf("%d commits for a bit the disk does not have", n)
	}
	d.write("run.sh", "v2")
	d.write("new.sh", "#!/bin/sh\n")
	d.chmod("new.sh", 0o755)
	d.flush()
	if e := c.mustEntry("run.sh"); !e.Exec || c.remoteContent("run.sh") != "v2" {
		t.Fatalf("run.sh lost its bit: %+v", e)
	}
	if e := c.mustEntry("new.sh"); e.Exec {
		t.Fatal("new.sh is executable outside a repository")
	}
	// The bit changes elsewhere, and the PC keeps the change.
	e := c.mustEntry("new.sh")
	c.commitAs("dev_mac", "Mac", execChange(c, "new.sh", "#!/bin/sh\n", contract.BaseVersion(e.Version)))
	d.apply()
	d.write("new.sh", "#!/bin/sh\necho\n")
	n := len(d.st.requests())
	d.flush()
	d.rescan()
	if !c.mustEntry("new.sh").Exec || len(d.st.requests()) != n+1 {
		t.Fatalf("new.sh %+v after %d commits", c.mustEntry("new.sh"), len(d.st.requests())-n)
	}
}

// What the disk of a PC cannot say is no change: a script without its bit, and the small file that stands for a link, are
// as they were synced. Nobody names them as unsent when something touched them.
func TestWindowsDiskHasSentWhatItKeepsInItsOwnWay(t *testing.T) {
	noLinks(t)
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", execChange(c, "run.sh", "v1", contract.BaseAbsent()), contract.PutSymlink("CLAUDE.md", contract.BaseAbsent(), "AGENTS.md", 1000))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), onlyFlushes)
	d.chmod("run.sh", 0o644)
	touch := func() { d.s.engine(testNS).notify([]string{"run.sh", "CLAUDE.md"}, false) }
	touch()
	if got := d.unsentNames(); len(got) != 0 {
		t.Fatalf("unsent %q", got)
	}
	d.write("run.sh", "v2")
	touch()
	if got := d.unsentNames(); !slices.Equal(got, []string{"run.sh"}) {
		t.Fatalf("unsent %q after an edit", got)
	}
	d.flush()
	touch()
	if got := d.unsentNames(); len(got) != 0 || !c.mustEntry("run.sh").Exec {
		t.Fatalf("unsent %q, and %+v", got, c.mustEntry("run.sh"))
	}
}

// A script changes while it is sent: the new bytes go up as one reading, and with the bit that its disk does not have.
func TestWindowsDiskKeepsTheBitOfAFileThatIsReadAgain(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", execChange(c, "run.sh", "v1", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), onlyFlushes)
	d.write("run.sh", "v2")
	d.chmod("run.sh", 0o644)
	once := false
	d.onMissingCheck(func() {
		if !once {
			once = true
			d.write("run.sh", "v3, longer")
		}
	})
	d.flush()
	if e := c.mustEntry("run.sh"); !once || !e.Exec || c.remoteContent("run.sh") != "v3, longer" {
		t.Fatalf("run.sh is %+v with %q", e, c.remoteContent("run.sh"))
	}
	if got := d.unsentNames(); len(got) != 0 {
		t.Fatalf("unsent %q", got)
	}
}

// Somebody gives a script, a link and a folder with both another name on the PC, and does not tell git. What its disk
// cannot say of them comes along, also when Lunafold did not run then (D-996).
func TestWindowsDiskKeepsTheBitOfAFileThatMoved(t *testing.T) {
	noLinks(t)
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("off: %v", off), func(t *testing.T) {
			c := newCluster(t)
			c.commitAs("dev_mac", "Mac", execChange(c, "tools/run.sh", "#!/bin/sh\necho hi\n", contract.BaseAbsent()), c.fileChange("tools/a.txt", "a", contract.BaseAbsent()),
				contract.PutSymlink("tools/CLAUDE.md", contract.BaseAbsent(), "AGENTS.md", 1000), execChange(c, "one.sh", "#!/bin/sh\necho one\n", contract.BaseAbsent()))
			d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
			move := func(from, to string) {
				if off {
					d.stop()
					defer d.start()
				}
				if err := renameDir(d.abs(from), d.abs(to)); err != nil {
					t.Fatal(err)
				}
			}
			move("tools", "scripts")
			move("one.sh", "two.sh")
			d.write("new.sh", "#!/bin/sh\necho new\n")
			d.rescan()
			d.flush()
			for p, want := range map[string]bool{"scripts/run.sh": true, "two.sh": true, "scripts/a.txt": false, "new.sh": false} {
				if got := c.mustEntry(p).Exec; got != want {
					t.Errorf("%s is executable: %v", p, got)
				}
			}
			if got := c.remoteLink("scripts/CLAUDE.md"); got != "AGENTS.md" {
				t.Errorf("the link goes to %q", got)
			}

			// The Mac takes the bit away. The file's last place says so, and not the one before.
			c.commitAs("dev_mac", "Mac", c.fileChange("two.sh", "#!/bin/sh\necho one\n", contract.BaseVersion(c.mustEntry("two.sh").Version)))
			d.apply()
			move("two.sh", "three.sh")
			d.rescan()
			d.flush()
			if c.mustEntry("three.sh").Exec {
				t.Error("three.sh got a bit that was taken away")
			}
		})
	}
}

// A branch or a tag of the Mac has a name that this disk cannot hold, so git here does not know that something names its
// commits. What git cleans up here stays for the others, in a pack or not, also when the commit was made here (D-996).
func TestWindowsDiskKeepsTheCommitsOfABranchItCannotHold(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil || runtime.GOOS == "windows" {
		t.Skip("no git, or no disk for the Mac's branch")
	}
	t.Setenv("GIT_OPTIONAL_LOCKS", "0")
	for _, how := range []string{"loose", "packed", "made on the PC"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			c.gitAuth = "dev_mac"
			mac := c.device("Mac", contract.DeviceLaptop, withBefore(func(d *device) {
				d.mkdir("web")
				d.gitIn("web", "init", "-q", "-b", "main", "--template=")
				d.write("web/a.txt", "a\n")
				d.gitIn("web", "add", "-A")
				d.gitIn("web", "commit", "-q", "-m", "first")
			}))
			mac.flush()
			pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
			from := mac
			if how == "made on the PC" {
				from = pc
			}
			from.write("web/b.txt", "only on this branch\n")
			from.gitIn("web", "add", "-A")
			from.gitIn("web", "commit", "-q", "-m", "work")
			from.flush()
			mac.apply()
			mac.gitIn("web", "branch", "aux")
			mac.gitIn("web", "reset", "-q", "--hard", "HEAD~1")
			mac.gitIn("web", "reflog", "expire", "--expire=now", "--all")
			if how == "packed" {
				mac.gitIn("web", "repack", "-a", "-d", "-q")
			}
			mac.rescan()
			mac.flush()
			pc.apply()
			if got := pc.gitIn("web", "branch", "--format=%(refname:short)"); got != "main" {
				t.Fatalf("git on the PC has the branches %q", got)
			}
			pc.gitIn("web", "reflog", "expire", "--expire=now", "--all")
			pc.gitIn("web", "gc", "-q", "--prune=now")
			pc.rescan()
			pc.flush()
			pc.flush()
			mac.apply()
			if out := mac.gitIn("web", "log", "--format=%s", "aux"); out != "work\nfirst" {
				t.Errorf("the branch on the Mac: %q", out)
			}
			mac.gitIn("web", "fsck", "--full")
		})
	}
}

func execChange(c *cluster, p, content string, base *contract.Base) contract.Change {
	ch := c.fileChange(p, content, base)
	yes := true
	ch.Exec = &yes
	return ch
}

// git clone on the PC writes the files first and its index last; checkout does the same. What the
// index says of new files holds on every device.
func TestWindowsDiskTakesModesFromGitsIndex(t *testing.T) {
	files := map[string]string{"repo/run.sh": "#!/bin/sh\n", "repo/CLAUDE.md": "AGENTS.md", "repo/AGENTS.md": "rules\n",
		"repo/lib/up": "../AGENTS.md", "repo/note.txt": "n"}
	modes := map[string]uint32{"run.sh": gitExec, "CLAUDE.md": gitLink, "AGENTS.md": 0o100644, "lib/up": gitLink, "note.txt": 0o100644}
	for _, order := range []string{"index first", "index last", "index last, seen by the watcher"} {
		t.Run(order, func(t *testing.T) {
			c := newCluster(t)
			r := newRetryRigIn(t, c, "PC", contract.DeviceLaptop, onWindowsDisk())
			writeIndex := func() { r.d.write("repo/.git/index", string(gitIndexOf(2, modes))) }
			if order == "index first" {
				writeIndex()
			}
			r.d.write("repo/.git/HEAD", "ref: refs/heads/main\n")
			for p, content := range files {
				r.d.write(p, content)
			}
			r.d.flush()
			if order != "index first" {
				if e := c.mustEntry("repo/run.sh"); e.Exec || c.mustEntry("repo/CLAUDE.md").Kind != contract.EntryFile {
					t.Fatal("nothing said so yet")
				}
				writeIndex()
				if order == "index last" {
					r.d.flush()
				} else {
					r.e.notify([]string{"repo/.git/index"}, false)
					r.until("the bit to be corrected", 100*time.Millisecond, 10*time.Second, func() bool { return c.mustEntry("repo/run.sh").Exec })
				}
			}
			if !c.mustEntry("repo/run.sh").Exec || c.mustEntry("repo/note.txt").Exec || c.mustEntry("repo/AGENTS.md").Exec {
				t.Fatal("the executable bits are not the index's")
			}
			if a, b := c.remoteLink("repo/CLAUDE.md"), c.remoteLink("repo/lib/up"); a != "AGENTS.md" || b != "../AGENTS.md" {
				t.Fatalf("links to %q and %q", a, b)
			}
			n := len(r.d.st.requests())
			r.d.rescan()
			r.d.restart()
			r.d.setMtime("repo/CLAUDE.md", time.Now().Add(-time.Hour)) // touched, not changed
			r.d.setMtime("repo/run.sh", time.Now().Add(-time.Hour))
			r.d.rescan()
			if got := r.d.st.requests()[n:]; len(got) != 0 {
				t.Fatalf("commits for what did not change: %+v", got)
			}
			mac := c.device("Mac", contract.DeviceLaptop)
			mac.mustLink("repo/CLAUDE.md", "AGENTS.md")
			if fi, err := os.Stat(mac.abs("repo/run.sh")); err != nil || fi.Mode()&0o100 == 0 && runtime.GOOS != "windows" {
				t.Fatalf("on the Mac: %v %v", fi, err)
			}
		})
	}
}

// The PC's git changes branches: a link gets another target, another becomes a file, a file becomes a
// link. The small files tell each from the other through the index.
func TestWindowsDiskFollowsGitThroughBranches(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac",
		contract.PutSymlink("CLAUDE.md", contract.BaseAbsent(), "AGENTS.md", 1000), contract.PutSymlink("docs", contract.BaseAbsent(), "doc", 1000),
		c.fileChange("AGENTS.md", "rules\n", contract.BaseAbsent()), c.fileChange("old.txt", "text\n", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	standIn := func(rel, target string) { // git removes an entry and writes its small file
		d.remove(rel)
		d.write(rel, target)
	}
	d.write(".git/index", string(gitIndexOf(2, map[string]uint32{"CLAUDE.md": gitLink, "docs": gitLink, "AGENTS.md": 0o100644, "old.txt": 0o100644})))
	standIn("CLAUDE.md", "AGENTS.md")
	standIn("docs", "doc")
	d.flush()
	if a, b := c.remoteLink("CLAUDE.md"), c.remoteLink("docs"); a != "AGENTS.md" || b != "doc" {
		t.Fatalf("git's small files went up: %q %q", a, b)
	}
	n := len(d.st.requests())
	d.rescan()
	if len(d.st.requests()) != n {
		t.Fatal("a commit for small files that stand for their links")
	}

	d.write(".git/index", string(gitIndexOf(2, map[string]uint32{"CLAUDE.md": gitLink, "docs": 0o100644, "AGENTS.md": 0o100644, "old.txt": gitLink})))
	standIn("CLAUDE.md", "docs/RULES.md")
	standIn("docs", "now a file\n")
	standIn("old.txt", "AGENTS.md")
	d.flush()
	if got := c.remoteLink("CLAUDE.md"); got != "docs/RULES.md" {
		t.Fatalf("CLAUDE.md points to %q", got)
	}
	if got := c.remoteContent("docs"); got != "now a file\n" {
		t.Fatalf("docs holds %q", got)
	}
	if got := c.remoteLink("old.txt"); got != "AGENTS.md" {
		t.Fatalf("old.txt points to %q", got)
	}
}

// A pull on the PC gives a script its bit: git writes the file again, and only its index says why.
func TestWindowsDiskTakesABitThatGitPulled(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", c.fileChange("run.sh", "x", contract.BaseAbsent()), c.fileChange("other.sh", "y", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	d.write(".git/index", string(gitIndexOf(2, map[string]uint32{"run.sh": gitExec, "other.sh": 0o100644})))
	d.remove("run.sh")
	d.write("run.sh", "x")
	d.write("other.sh", "y, edited")
	d.flush()
	if !c.mustEntry("run.sh").Exec || c.mustEntry("other.sh").Exec {
		t.Fatalf("run.sh %+v, other.sh %+v", c.mustEntry("run.sh"), c.mustEntry("other.sh"))
	}
	n := len(d.st.requests())
	d.rescan()
	if len(d.st.requests()) != n {
		t.Fatal("committed again")
	}
}

// The folder was there before it was linked, as git left it on the PC: a small file for the link and a
// script without its bit are what the space has, and stay so.
func TestWindowsDiskTakesACheckoutAsItIs(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", contract.PutSymlink("CLAUDE.md", contract.BaseAbsent(), "AGENTS.md", 1000),
		execChange(c, "run.sh", "#!/bin/sh\n", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"CLAUDE.md": "AGENTS.md", "run.sh": "#!/bin/sh\n"}))
	d.rescan()
	// The Mac made CLAUDE.md a link and has not told git: the index still lists a file.
	d.write(".git/index", string(gitIndexOf(2, map[string]uint32{"CLAUDE.md": 0o100644, "run.sh": 0o100644})))
	d.flush()
	d.rescan()
	for _, p := range d.st.committedPaths() {
		if p != ".git" && p != ".git/index" {
			t.Fatalf("a commit of %s", p)
		}
	}
	if got := d.names(""); !slices.Equal(got, []string{".git", "CLAUDE.md", "run.sh"}) {
		t.Fatalf("on the disk %q", got)
	}
	d.mustRead("CLAUDE.md", "AGENTS.md")
	if !c.mustEntry("run.sh").Exec || c.remoteLink("CLAUDE.md") != "AGENTS.md" {
		t.Fatal("the space changed")
	}
}

// noLinks makes every device of the test one whose user may not make symlinks.
func noLinks(t *testing.T) {
	old := makeLink
	makeLink = func(_ *localFS, rel, _ string, _ func(localStat) error) (localStat, error) {
		return localStat{}, &os.PathError{Op: "symlink", Path: rel, Err: syscall.EPERM}
	}
	t.Cleanup(func() { makeLink = old })
}

// Windows lets this user make no symlinks: git's small file stands for one, its owner is told, and nobody
// uploads it as a file, not after a restart either. It follows the link's changes on the other devices.
func TestWindowsDiskWritesASmallFileForALink(t *testing.T) {
	noLinks(t)
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", contract.PutSymlink("CLAUDE.md", contract.BaseAbsent(), "AGENTS.md", 1000),
		contract.PutSymlink("sub/docs", contract.BaseAbsent(), "../doc", 1000), c.fileChange("AGENTS.md", "rules\n", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	check := func(when string, names, refusals []string) {
		t.Helper()
		if got := d.names(""); !slices.Equal(got, names) {
			t.Fatalf("%s: on the disk %q", when, got)
		}
		if got := d.refusals(); !slices.Equal(got, refusals) {
			t.Fatalf("%s: warnings %q", when, got)
		}
		if got := d.st.requests(); len(got) != 0 {
			t.Fatalf("%s: commits %+v", when, got)
		}
	}
	all, both := []string{"AGENTS.md", "CLAUDE.md", "sub"}, []string{"CLAUDE.md symlink_unsupported", "sub/docs symlink_unsupported"}
	check("after the first copy", all, both)
	d.mustRead("CLAUDE.md", "AGENTS.md")
	d.mustRead("sub/docs", "../doc")
	index := d.st.indexCalls()
	d.rescan()
	d.rescan()
	if got := d.st.indexCalls(); got != index {
		t.Fatalf("%d index requests for small files that stand", got-index)
	}
	d.restart()
	check("after a restart", all, both)

	c.commitAs("dev_mac", "Mac", contract.PutSymlink("CLAUDE.md", contract.BaseVersion(c.mustEntry("CLAUDE.md").Version), "docs/RULES.md", 2000),
		c.fileChange("sub/docs", "a file now", contract.BaseVersion(c.mustEntry("sub/docs").Version)))
	d.apply()
	d.rescan()
	d.mustRead("CLAUDE.md", "docs/RULES.md")
	d.mustRead("sub/docs", "a file now")
	check("after the Mac's changes", all, both[:1])
	c.commitAs("dev_mac", "Mac", contract.Delete("CLAUDE.md", contract.BaseVersion(c.mustEntry("CLAUDE.md").Version), false))
	d.apply()
	d.rescan()
	check("after the Mac's delete", []string{"AGENTS.md", "sub"}, nil)
}

// Someone writes into the small file that stands for a link: his text is kept as a copy beside it, and
// the link stays a link on every device.
func TestWindowsDiskNeverPutsAFileOverALink(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", contract.PutSymlink("CLAUDE.md", contract.BaseAbsent(), "AGENTS.md", 1000),
		c.fileChange("AGENTS.md", "rules\n", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	d.remove("CLAUDE.md")
	d.write("CLAUDE.md", "AGENTS.md")
	d.flush()
	version := c.mustEntry("CLAUDE.md").Version
	d.write("CLAUDE.md", "# My own rules\nUse tabs.\n")
	d.flush()
	if e := c.mustEntry("CLAUDE.md"); e.Kind != contract.EntrySymlink || e.Version != version {
		t.Fatalf("the link became %+v", e)
	}
	copies := d.conflictCopies("", "CLAUDE.md")
	if len(copies) != 1 || c.remoteContent(copies[0]) != "# My own rules\nUse tabs.\n" {
		t.Fatalf("copies %v", copies)
	}
	if !d.mustLink("CLAUDE.md", "AGENTS.md") {
		return
	}
	// Where links are links, a file in the place of one is what its owner wanted.
	d.remove("CLAUDE.md")
	d.write("CLAUDE.md", "a file now\n")
	d.flush()
	if got := c.remoteContent("CLAUDE.md"); got != "a file now\n" {
		t.Fatalf("%q", got)
	}
}

// A script that is just as another device wrote it has the bit that device gave it, also when the index
// says otherwise: its owner may not have committed the change.
func TestWindowsDiskLeavesOtherDevicesBits(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", c.fileChange("run.sh", "x", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	d.write(".git/index", string(gitIndexOf(2, map[string]uint32{"run.sh": gitExec})))
	d.flush()
	d.rescan()
	if e := c.mustEntry("run.sh"); e.Exec || e.DeviceID != "dev_mac" {
		t.Fatalf("%+v", e)
	}
}

// A submodule's .git is a file that names its directory, whose index lists the submodule's files.
func TestWindowsDiskReadsASubmodulesIndex(t *testing.T) {
	c := newCluster(t)
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	d.write("app/.git/index", string(gitIndexOf(4, map[string]uint32{"lib": gitSub, "run.sh": 0o100644})))
	d.write("app/lib/.git", "gitdir: ../.git/modules/lib\n")
	d.write("app/.git/modules/lib/index", string(gitIndexOf(2, map[string]uint32{"bin/run.sh": gitExec})))
	d.write("app/lib/bin/run.sh", "x")
	d.write("app/run.sh", "x")
	d.write("other/.git", "gitdir: /Users/sam/elsewhere/.git\n") // on another disk: no index here
	d.write("other/run.sh", "x")
	d.flush()
	for p, want := range map[string]bool{"app/lib/bin/run.sh": true, "app/run.sh": false, "other/run.sh": false} {
		if got := c.mustEntry(p).Exec; got != want {
			t.Errorf("%s executable: %v", p, got)
		}
	}
}

// A laptop's own version of a protected file, taken when it rejects a machine's change, has the same
// bit and the same type as one its scans upload.
func TestWindowsDiskRejectsAChangeWithItsOwnVersion(t *testing.T) {
	c := newCluster(t)
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	c.mu.Lock()
	c.kinds["dev_vm"] = contract.DeviceMachine
	c.mu.Unlock()
	c.commitAs("dev_mac", "Mac", execChange(c, ".claude/hook.sh", "v1", contract.BaseAbsent()))
	c.mu.Lock()
	c.kinds["dev_mac"] = contract.DeviceLaptop
	c.mu.Unlock()
	d.apply()
	d.chmod(".claude/hook.sh", 0o644)
	e := c.mustEntry(".claude/hook.sh")
	c.commitAs("dev_vm", "VM", c.fileChange(".claude/hook.sh", "the machine's", contract.BaseVersion(e.Version)))
	d.apply()
	if err := d.s.RejectReview(testCtx(t), testNS, ".claude/hook.sh"); err != nil {
		t.Fatal(err)
	}
	if e := c.mustEntry(".claude/hook.sh"); !e.Exec || c.remoteContent(".claude/hook.sh") != "v1" {
		t.Fatalf("%+v", e)
	}
}

// A link that names a drive works on this PC only (D-425). It stays where it is, and the space keeps
// the link it has at that path, also when that one changes.
func TestWindowsDiskKeepsALinkToADrive(t *testing.T) {
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) { // what a PC says of such a link (handleInfo)
		st, err := old(fd, name)
		if st.Kind == kindSymlink {
			target, _ := readlinkAt(fd, name)
			if _, lerr := linkTarget(linkBytes(target, target, linkRelative)); lerr == errLocalTarget {
				st.Kind = kindReparse
			}
		}
		return st, err
	}
	t.Cleanup(func() { statEntry = old })
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"f.txt": "f"}))
	link := func(rel, target string) {
		t.Helper()
		r.d.remove(rel)
		makeSymlink(t, target, r.d.abs(rel))
	}
	target := func(rel string) string {
		t.Helper()
		got, err := os.Readlink(r.d.abs(rel))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	link("link", "f.txt")
	r.d.rescan()
	commits := len(r.d.st.requests())
	kept := func(when, want string) {
		t.Helper()
		if got := r.c.remotePaths(""); !slices.Equal(got, []string{"f.txt", "link"}) || r.c.remoteLink("link") != want || len(r.d.st.requests()) != commits {
			t.Fatalf("%s: the space has %v, link to %q; commits %+v", when, got, r.c.remoteLink("link"), r.d.st.requests()[commits:])
		}
		if got := r.d.names(""); !slices.Equal(got, []string{"f.txt", "link", "new"}) || target("link") != `C:\tools\f.txt` {
			t.Fatalf("%s: the PC has %v, link to %q", when, got, target("link"))
		}
		if got := r.d.refusals(); !slices.Equal(got, []string{"link not_syncable", "new not_syncable"}) {
			t.Fatalf("%s: warnings %v", when, got)
		}
	}
	link("link", `C:\tools\f.txt`)
	link("new", `Z:\new`)
	r.e.notify([]string{"link", "new"}, false)
	r.advance(time.Second, 100*time.Millisecond)
	kept("after the watcher's scan", "f.txt")
	index := r.d.st.indexCalls()
	r.d.rescan()
	r.d.rescan()
	kept("after two full scans", "f.txt")
	if got := r.d.st.indexCalls(); got != index {
		t.Fatalf("%d index requests for links that still stand", got-index)
	}
	r.c.commitAs("dev_mac", "Mac", contract.PutSymlink("link", contract.BaseVersion(r.c.mustEntry("link").Version), "other.txt", 1000))
	r.d.apply()
	r.d.rescan()
	kept("after a change on the Mac", "other.txt")

	r.d.remove("link")
	link("new", "f.txt") // a target that every computer can follow
	r.d.rescan()
	if got := r.d.refusals(); got != nil || target("link") != "other.txt" || r.c.remoteLink("new") != "f.txt" {
		t.Fatalf("warnings %v, link to %q, the space's new link to %q", got, target("link"), r.c.remoteLink("new"))
	}
}

// A disk that is pulled out while a scan walks it looks to Go like one with empty folders. Nothing of
// what is missing then is taken for a delete.
func TestWindowsDiskGoesAwayDuringAScan(t *testing.T) {
	var root string
	var pull atomic.Bool
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) {
		if name == "a.txt" && pull.CompareAndSwap(true, false) {
			if err := os.RemoveAll(root + "/z"); err != nil {
				t.Error(err)
			}
			if err := renameDir(root, root+" gone"); err != nil {
				t.Error(err)
			}
		}
		return old(fd, name)
	}
	t.Cleanup(func() { statEntry = old })
	c := newCluster(t)
	d := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"a.txt": "a", "z/b.txt": "b", "z/c.txt": "c"}))
	before, commits := c.remotePaths(""), len(d.st.requests())
	root = d.root
	pull.Store(true)
	if err := d.s.Rescan(testCtx(t), testNS); err == nil {
		t.Fatal("the scan of a disk that is gone went through")
	}
	if got := c.remotePaths(""); !slices.Equal(got, before) || len(d.st.requests()) != commits {
		t.Fatalf("remote paths %v, want %v", got, before)
	}
	_ = d.s.Rescan(testCtx(t), testNS)
	if rep := d.report(); rep.State != contract.SyncPausedRootMissing {
		t.Fatalf("state %s", rep.State)
	}
}

// On a PC a folder that another device deleted waits while the delete of a file in it does (D-424). What somebody saves in the folder
// meanwhile waits for nothing, and nothing of the rest comes back (D-1733).
func TestWindowsDiskSendsWhatIsNewInAFolderThatWaits(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop, withFiles(map[string]string{"docs/deep/shut/old.txt": "old", "docs/deep/a.txt": "a", "top.txt": "t"}))
	mac.flush()
	r := newRetryRigIn(t, c, "PC", contract.DeviceLaptop, onWindowsDisk())
	pc := r.d
	pc.apply()
	pc.readOnly("docs/deep/shut")
	mac.remove("docs")
	mac.flush()
	pc.apply()
	r.advance(10*time.Second, time.Second)
	pc.mustRead("docs/deep/shut/old.txt", "old")
	if got := c.remotePaths("docs"); len(got) != 0 {
		t.Fatalf("the hub has %q", got)
	}
	r.edit("docs/deep/new.txt", "new")
	r.until("what is new to be at the hub", time.Second, time.Minute, func() bool { return r.committed("docs/deep/new.txt") })
	mac.apply()
	if got, want := mac.names("docs/deep"), []string{"new.txt"}; !slices.Equal(got, want) {
		t.Errorf("the Mac has %q, want %q", got, want)
	}
	pc.mustRead("docs/deep/shut/old.txt", "old")
	if err := setWritable(pc.abs("docs/deep/shut"), true); err != nil {
		t.Fatal(err)
	}
	r.advance(10*time.Second, time.Second)
	pc.flush()
	mac.apply()
	for _, d := range []*device{pc, mac} {
		if got, want := d.names("docs/deep"), []string{"new.txt"}; !slices.Equal(got, want) {
			t.Errorf("%s: the folder has %q in the end, want %q", d.name, got, want)
		}
	}
}

// commitWhere makes a commit on main whose object git puts in a folder that d has and that where takes.
func (d *device) commitWhere(where func(dir string) bool) string {
	d.t.Helper()
	head, tree, file := d.git("rev-parse", "HEAD"), d.git("rev-parse", "HEAD^{tree}"), filepath.Join(d.t.TempDir(), "commit")
	for at := 1_700_000_000; ; at++ {
		text := fmt.Sprintf("tree %s\nparent %s\nauthor A <a@example.com> %d +0000\ncommitter A <a@example.com> %d +0000\n\nhere\n", tree, head, at, at)
		id := objectID(fmt.Sprintf("commit %d\x00%s", len(text), text))
		if dir := parentOf(objectPath(id)); !d.exists(dir) || !where(dir) {
			continue
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			d.t.Fatal(err)
		}
		if got := d.git("hash-object", "-t", "commit", "-w", file); got != id {
			d.t.Fatalf("git calls it %s, want %s", got, id)
		}
		d.git("update-ref", "refs/heads/main", id)
		return id
	}
}

// Another device packs the repository and commits, and somebody commits on a PC. The PC's commit lies in a folder that is deleted
// elsewhere: it goes up with the next rounds, not after the ten minutes for which a branch waits for its commit (D-1733).
func TestWindowsDiskSendsACommitWhileAnotherDevicePacks(t *testing.T) {
	r := newRepo(t, "Mac", "Mac")
	pc := r.c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	r.devs = append(r.devs, pc)
	mac := r.devs[0]
	for i := range 4 {
		mac.commit(fmt.Sprint("m", i))
	}
	r.settle()
	mac.git("gc", "-q", "--prune=now")
	theirs := mac.commit("mac")
	mac.flush()
	mine := pc.commitWhere(func(dir string) bool { _, there := r.c.entry(dir); return !there })
	pc.apply()
	r.settle()
	r.want(map[string]string{"main": theirs, from("main", "PC", mine): mine})
	r.told(from("main", "PC", mine))
}

func TestLongestPath(t *testing.T) {
	c := newCluster(t)
	cjk := "文/" + strings.Repeat("字", 40) + ".txt" // more bytes, fewer characters
	d := c.device("PC", contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a", "deep/" + strings.Repeat("x", 60): "x", cjk: "z"}))
	want := filepath.Join(d.s.engine(testNS).fs.root, "deep", strings.Repeat("x", 60))
	if got := d.s.LongestPath(testCtx(t), testNS); got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := d.s.LongestPath(testCtx(t), "spc_none"); got != "" {
		t.Errorf("an unknown space: %q", got)
	}
}
