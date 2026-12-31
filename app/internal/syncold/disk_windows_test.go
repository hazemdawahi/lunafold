package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A virtual disk stands for a USB stick and for a Dev Drive (D-421). Only an administrator can make one.

// testDisk is a virtual disk with a letter.
type testDisk struct {
	t      *testing.T
	file   string
	letter string // such as `X:`
}

func (d *testDisk) diskpart(lines ...string) (string, error) {
	script := filepath.Join(filepath.Dir(d.file), "script.txt")
	if err := os.WriteFile(script, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o644); err != nil {
		return "", err
	}
	out, err := exec.Command("diskpart", "/s", script).CombinedOutput()
	return string(out), err
}

// newTestDisk makes a disk of up to mb megabytes and formats it with format, a command line without the drive.
func newTestDisk(t *testing.T, mb int, format ...string) *testDisk {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an administrator can make a virtual disk")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir()) // DiskPart finds an attached disk by the long name of its file alone
	if err != nil {
		t.Fatal(err)
	}
	d := &testDisk{t: t, file: filepath.Join(dir, "disk.vhdx")}
	drives, err := windows.GetLogicalDrives()
	if err != nil {
		t.Fatal(err)
	}
	for l := 'Z'; l > 'F' && d.letter == ""; l-- {
		if drives&(1<<(l-'A')) == 0 {
			d.letter = string(l) + ":"
		}
	}
	out, err := d.diskpart(fmt.Sprintf(`create vdisk file="%s" maximum=%d type=expandable`, d.file, mb), fmt.Sprintf(`select vdisk file="%s"`, d.file),
		"attach vdisk", "create partition primary", "assign letter="+d.letter[:1])
	if err != nil {
		t.Skipf("this machine makes no virtual disk: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		_, _ = d.diskpart(fmt.Sprintf(`select vdisk file="%s"`, d.file), "detach vdisk")
	})
	if out, err := exec.Command("cmd", append([]string{"/c", "format", d.letter}, format...)...).CombinedOutput(); err != nil {
		t.Skipf("this Windows does not format a disk with %q: %v\n%s", format, err, out)
	}
	return d
}

func (d *testDisk) pull() {
	if out, err := d.diskpart(fmt.Sprintf(`select vdisk file="%s"`, d.file), "detach vdisk"); err != nil {
		d.t.Errorf("detach: %v\n%s", err, out)
	}
}

func (d *testDisk) putBack() {
	out, err := d.diskpart(fmt.Sprintf(`select vdisk file="%s"`, d.file), "attach vdisk")
	if err != nil {
		d.t.Errorf("attach: %v\n%s", err, out)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(d.letter + `\`); err == nil {
			return
		} else if time.Now().After(end) {
			d.t.Errorf("the disk did not come back: %v", err)
			return
		}
	}
}

// The disk goes away in the middle of a rescan and is back after a second, while the scan still runs, or
// after five, when it is over. Nothing is deleted on the hub, nothing goes up as new, and an edit made
// afterwards does go up.
func TestWindowsDiskIsPulledDuringARescan(t *testing.T) {
	disk := newTestDisk(t, 100, "/FS:NTFS", "/Q", "/Y", "/V:STICK")
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("d%d/f%d.txt", i%5, i)] = fmt.Sprint("content ", i)
	}
	for _, tc := range []struct {
		name  string
		away  time.Duration
		still bool // the scan waits for the disk
		at    string
	}{
		{"back after 1 s, the scan still runs", time.Second, true, "f22.txt"},
		{"back after 5 s", 5 * time.Second, false, "f22.txt"},
		{"at the first folder", 5 * time.Second, false, "d0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var due atomic.Bool
			back := make(chan struct{})
			old := statEntry
			statEntry = func(fd dirHandle, name string) (localStat, error) {
				if name == tc.at && due.CompareAndSwap(true, false) {
					disk.pull()
					put := func() { time.Sleep(tc.away); disk.putBack(); close(back) }
					if tc.still {
						put()
					} else {
						go put()
					}
				}
				return old(fd, name)
			}
			t.Cleanup(func() { statEntry = old })
			c := newCluster(t)
			d := c.device("PC", contract.DeviceLaptop, withRoot(disk.letter+`\`+strings.ReplaceAll(tc.name, " ", "-")), withFiles(files))
			before, commits := c.remotePaths(""), len(d.st.requests())
			if len(before) != 45 {
				t.Fatalf("remote paths %q", before)
			}
			same := func(when string) {
				t.Helper()
				if got := c.remotePaths(""); !slices.Equal(got, before) || len(d.st.requests()) != commits {
					t.Fatalf("%s: remote paths %q, want %q; commits %+v", when, got, before, d.st.requests()[commits:])
				}
			}
			due.Store(true)
			t.Logf("the rescan: %v", d.s.Rescan(testCtx(t), testNS))
			same("after the rescan")
			for waiting := true; waiting; {
				select {
				case <-back:
					waiting = false
				case <-time.After(200 * time.Millisecond):
					_ = d.s.Rescan(testCtx(t), testNS)
					same("while the disk is away")
				}
			}
			if t.Failed() {
				return
			}
			eventually(t, 10*time.Second, "a rescan of the disk that is back", func() bool { return d.s.Rescan(testCtx(t), testNS) == nil })
			same("with the disk back")
			d.write("d1/f1.txt", "edited")
			d.rescan()
			if got := c.remoteContent("d1/f1.txt"); got != "edited" || !slices.Equal(c.remotePaths(""), before) {
				t.Fatalf("after an edit: %q, remote paths %q", got, c.remotePaths(""))
			}
		})
	}
}

// ReFS, which a Dev Drive has: IDs of 128 bits, the rename that replaces an open file, the folder flush, and
// a space on it.
func TestWindowsOnReFS(t *testing.T) {
	disk := newTestDisk(t, 60000, "/DevDrv", "/Q", "/Y")
	root := disk.letter + `\space`
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	var kind [32]uint16
	name, _ := windows.UTF16PtrFromString(disk.letter + `\`)
	if err := windows.GetVolumeInformation(name, nil, 0, nil, nil, nil, &kind[0], uint32(len(kind))); err != nil {
		t.Fatal(err)
	}
	t.Logf("STATUS file system %s", windows.UTF16ToString(kind[:]))
	fs, err := openRoot(root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	seen := map[uint64]string{}
	for i := range 50 {
		for _, p := range []string{fmt.Sprintf("d%d/f.txt", i), fmt.Sprintf("d%d", i)} {
			if !strings.Contains(p, "/") {
				if _, err := fs.mkdir(p); err != nil {
					t.Fatal(err)
				}
			} else if _, err := fs.writeFile(p, false, 0, writeString("x"), nil); err != nil {
				t.Fatal(err)
			}
			st, err := fs.lstat(p)
			if err != nil || st.Ino == 0 || seen[st.Ino] != "" {
				t.Fatalf("%s: %+v %v, the same as %q", p, st, err, seen[st.Ino])
			}
			seen[st.Ino] = p
		}
	}
	p := filepath.Join(root, "d1", "f.txt")
	reader := holdOpen(t, p, windows.GENERIC_READ, shareAll)
	_, werr := fs.writeFile("d1/f.txt", false, 0, writeString("two"), nil)
	b, rerr := io.ReadAll(reader)
	t.Logf("STATUS replace an open file: %s; its reader sees %q %v", statusOf(werr), b, rerr)
	if werr != nil && !errors.Is(werr, errInUse) || rerr != nil || string(b) != "x" {
		t.Errorf("replace %v, reader %q %v", werr, b, rerr)
	}
	reader.Close()
	busy := holdOpen(t, p, windows.GENERIC_READ, windows.FILE_SHARE_READ)
	_, werr = fs.writeFile("d1/f.txt", false, 0, writeString("three"), nil)
	derr := fs.remove("d1/f.txt", false)
	t.Logf("STATUS a file that shares no deletes, replace: %s; delete: %s", statusOf(werr), statusOf(derr))
	if !errors.Is(werr, errInUse) || !errors.Is(derr, errInUse) {
		t.Errorf("replace %v, delete %v", werr, derr)
	}
	busy.Close()
	d, err := fs.openDir("d1", false)
	if err != nil {
		t.Fatal(err)
	}
	h, err := ntOpen(d, "", windows.FILE_GENERIC_WRITE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err == nil {
		err = windows.FlushFileBuffers(h)
		windows.CloseHandle(h)
	}
	t.Logf("STATUS the folder flush: %v", err)
	if err := flushDir(d); err != nil {
		t.Errorf("the folder flush: %v", err)
	}
	closeDir(d)

	c := newCluster(t)
	pc := c.device("PC", contract.DeviceLaptop, withRoot(disk.letter+`\other`), withFiles(map[string]string{"a/x.txt": "x", "b.txt": "b"}))
	moved := c.mustEntry("a/x.txt")
	if err := os.Rename(pc.abs("a"), pc.abs("moved")); err != nil {
		t.Fatal(err)
	}
	pc.rescan()
	pc.restart()
	if got := c.remotePaths(""); !slices.Equal(got, []string{"b.txt", "moved", "moved/x.txt"}) || c.mustEntry("moved/x.txt").ContentID != moved.ContentID {
		t.Fatalf("remote paths %q", got)
	}
}

// What the flush of a folder does on the disk that Windows itself is on.
func TestWindowsFlushesAFolder(t *testing.T) {
	fs, _ := openTestRoot(t)
	h, err := ntOpen(fs.fd, "", windows.FILE_GENERIC_WRITE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err == nil {
		err = windows.FlushFileBuffers(h)
		windows.CloseHandle(h)
	}
	t.Logf("STATUS the folder flush: %v", err)
	if err != nil {
		t.Errorf("Windows flushes no folder: %v", err)
	}
}

// journalNumber is the number of the last entry about the file in its volume's change journal.
func journalNumber(t *testing.T, name string) int64 {
	t.Helper()
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, shareAll, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	const readFileUsnData = 0x900eb // FSCTL_READ_FILE_USN_DATA; its answer is a USN_RECORD_V2, with the number at 24
	var record [128]int64
	var n uint32
	if err := windows.DeviceIoControl(h, readFileUsnData, nil, 0, (*byte)(unsafe.Pointer(&record)), uint32(unsafe.Sizeof(record)), &n, nil); err != nil {
		t.Logf("the journal's number: %v", err)
	}
	return record[3]
}

// A program that writes over one page of a big file and keeps the file open: when Windows says that the
// file changed, and that a full look takes the change up. A write through a mapping moves no time, not even
// when the program ends: the PC does not see it, but no version of another device takes its place.
func TestWindowsPageOfAnOpenFile(t *testing.T) {
	const size, page = 10 << 20, 4096
	for _, mapped := range []bool{false, true} {
		t.Run(fmt.Sprintf("mapped=%v", mapped), func(t *testing.T) {
			c := newCluster(t)
			d := c.device("PC", contract.DeviceLaptop, withFiles(map[string]string{"big.db": strings.Repeat("0", size), "a.txt": "a"}))
			fs := d.s.engine(testNS).fs
			old, err := fs.lstat("big.db")
			if err != nil {
				t.Fatal(err)
			}
			f := holdOpen(t, d.abs("big.db"), windows.GENERIC_READ|windows.GENERIC_WRITE, shareAll)
			write := func(b byte, at int64) {
				t.Helper()
				if _, err := f.WriteAt([]byte(strings.Repeat(string(b), page)), at); err != nil {
					t.Fatal(err)
				}
			}
			release := func() { f.Close() }
			if mapped {
				m, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READWRITE, 0, 0, nil)
				if err != nil {
					t.Fatal(err)
				}
				view, err := windows.MapViewOfFile(m, windows.FILE_MAP_WRITE, 0, 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				data := unsafe.Slice(*(**byte)(unsafe.Pointer(&view)), size)
				write = func(b byte, at int64) {
					for i := range page {
						data[at+int64(i)] = b
					}
				}
				release = func() {
					_ = windows.UnmapViewOfFile(view)
					windows.CloseHandle(m)
					f.Close()
				}
			}
			journal := journalNumber(t, d.abs("big.db"))
			seen := func(when string) bool {
				t.Helper()
				st, err := fs.lstat("big.db")
				if err != nil {
					t.Fatal(err)
				}
				number := journalNumber(t, d.abs("big.db"))
				t.Logf("STATUS mapped=%v, %s: the time moved %v (%v), the journal's number %v", mapped, when, st.MtimeNs != old.MtimeNs,
					time.Duration(st.MtimeNs-old.MtimeNs), number != journal)
				journal = number
				return st.MtimeNs != old.MtimeNs
			}
			onHub := func(when string) bool {
				t.Helper()
				got, err := os.ReadFile(d.abs("big.db"))
				if err != nil {
					t.Fatal(err)
				}
				same := c.remoteContent("big.db") == string(got)
				t.Logf("STATUS mapped=%v, %s: the hub has what the file holds: %v", mapped, when, same)
				return same
			}
			time.Sleep(50 * time.Millisecond)
			write('1', 5<<20)
			moved := seen("right after the write")
			time.Sleep(2 * time.Second)
			later := seen("two seconds later")
			d.rescan()
			if up := onHub("rescan, the file still open"); up != (moved || later) {
				t.Errorf("the time moved %v, uploaded %v", moved || later, up)
			}
			if err := f.Sync(); err != nil {
				t.Fatal(err)
			}
			seen("after a flush")
			d.rescan()
			onHub("rescan after a flush")

			// Two pages that belong together change while a scan reads the file, and while a move sends it.
			stop, done := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
						write(byte('a'+i%26), 0)
						write(byte('a'+i%26), size-page)
						time.Sleep(time.Millisecond)
					}
				}
			}()
			t.Logf("a rescan meanwhile: %v", d.s.Rescan(testCtx(t), testNS))
			_, err = d.s.Flush(testCtx(t), testNS)
			t.Logf("a flush meanwhile: %v", err)
			close(stop)
			<-done
			got := c.remoteContent("big.db")
			t.Logf("STATUS mapped=%v, written over during a scan and a flush: the hub's pages %q and %q", mapped, got[0], got[size-1])
			release()
			seen("closed")
			d.rescan()
			if up := onHub("closed"); up || !mapped {
				if !up {
					t.Error("the change was never uploaded")
				}
				return
			}
			held, err := os.ReadFile(d.abs("big.db"))
			if err != nil {
				t.Fatal(err)
			}
			c.commitAs("dev_mac", "Mac", c.fileChange("big.db", "the Mac's", contract.BaseVersion(c.mustEntry("big.db").Version)))
			d.apply()
			d.flush()
			d.mustRead("big.db", "the Mac's")
			if copies := d.conflictCopies("", "big.db"); len(copies) != 1 || c.remoteContent(copies[0]) != string(held) {
				t.Errorf("what the program wrote is not in a conflict copy: %q", copies)
			}
		})
	}
}

// Names and folders as people have them, on a real disk, and git at work during the scans.
func TestWindowsGitChecksOutDuringScans(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	c := newCluster(t)
	d := c.device("PC", contract.DeviceLaptop, withRoot(filepath.Join(t.TempDir(), "Müller und Söhne")))
	repo := d.abs("Büro projekt")
	input := ""
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(git, append([]string{"-C", repo, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "core.autocrlf=false", "-c", "gc.auto=0"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	d.mkdir("Büro projekt")
	run("init", "-q", "-b", "main")
	write := func(version string) {
		for i := range 60 {
			d.write(fmt.Sprintf("Büro projekt/src/f%02d.txt", i), fmt.Sprint(version, i))
		}
	}
	write("main ")
	run("add", ".")
	run("commit", "-q", "-m", "one")
	run("checkout", "-q", "-b", "other")
	write("other ")
	run("commit", "-q", "-am", "two")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = d.s.Rescan(testCtx(t), testNS)
			}
		}
	}()
	for range 10 {
		run("checkout", "-q", "main") // fails when a scan holds a file or a folder
		run("checkout", "-q", "other")
	}
	run("checkout", "-q", "main")
	run("gc", "-q")
	close(stop)
	<-done
	for range 3 {
		d.rescan()
	}
	for i := range 60 {
		p := fmt.Sprintf("Büro projekt/src/f%02d.txt", i)
		if got, want := c.remoteContent(p), fmt.Sprint("main ", i); got != want {
			t.Fatalf("%s is %q on the hub, want %q", p, got, want)
		}
	}
	for _, p := range c.remotePaths("") {
		if strings.Contains(p, "conflict") {
			t.Errorf("a conflict copy: %s", p)
		}
	}
	run("fsck", "--strict")
	// git makes its objects read-only: another device's gc takes away here too what nothing leads to, a pack and a single object.
	const objects = "Büro projekt/.git/objects"
	old := c.remotePaths(objects)
	input = "in a pack"
	input = run("hash-object", "-w", "--stdin")
	run("pack-objects", "-q", ".git/objects/pack/pack")
	run("prune-packed", "-q")
	input = "a single one"
	run("hash-object", "-w", "--stdin")
	d.rescan()
	var goes []string
	for _, p := range c.remotePaths(objects) {
		if !slices.Contains(old, p) && c.mustEntry(p).Kind == contract.EntryFile {
			goes = append(goes, p)
			c.commitAs("dev_mac", "Mac", contract.Delete(p, contract.BaseVersion(c.mustEntry(p).Version), false))
		}
	}
	if len(goes) < 3 {
		t.Fatalf("no pack and no object: %q", goes)
	}
	// What this PC sent while git was at work comes back to it and waits for up to gitLockRetryMs, and the deletes wait with it.
	for _, p := range goes {
		eventually(t, 20*time.Second, p+" to go", func() bool { d.apply(); return !d.exists(p) })
	}
	run("fsck", "--strict")
}

// How long a first copy and a rescan of many small files take, with Defender's live protection as it is and,
// where the machine lets an administrator change it, the other way: a number for the log, no promise. GitHub's
// machines leave drive C: out of the scan (actions/runner-images), so there "on" says little.
func TestWindowsSpeed(t *testing.T) {
	n := 1000
	if v := os.Getenv("LUNAFOLD_TEST_SPEED_FILES"); v != "" {
		if _, err := fmt.Sscan(v, &n); err != nil {
			t.Fatal(err)
		}
	}
	shell := func(cmd string) string {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", cmd).CombinedOutput()
		if err != nil {
			return fmt.Sprint("failed: ", err)
		}
		return strings.TrimSpace(string(out))
	}
	live := func() string { return shell("(Get-MpComputerStatus).RealTimeProtectionEnabled") }
	measure := func() {
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, true)
		var changes []contract.Change
		for i := range n {
			changes = append(changes, c.fileChange(fmt.Sprintf("d%03d/file %05d.txt", i/100, i), fmt.Sprintf("a small file, number %d\n", i), contract.BaseAbsent()))
		}
		for batch := range slices.Chunk(changes, 500) {
			c.commitAs("dev_mac", "Mac", batch...)
		}
		protection := live()
		start := time.Now()
		d := c.device("PC", contract.DeviceLaptop, withBatch())
		first := time.Since(start) // with a full scan at its end
		if got := len(d.names("d000")); got != min(n, 100) {
			t.Fatalf("%d files in the first folder", got)
		}
		start = time.Now()
		d.rescan()
		rescan := time.Since(start)
		for i := range changes {
			p := changes[i].Path
			changes[i] = c.fileChange(p, "a newer version of "+p, contract.BaseVersion(c.mustEntry(p).Version))
		}
		for batch := range slices.Chunk(changes, 500) {
			c.commitAs("dev_mac", "Mac", batch...)
		}
		start = time.Now()
		d.apply()
		t.Logf("STATUS %d files, live protection %s: first copy %v, rescan %v, a newer version of each %v", n, protection,
			first.Round(time.Millisecond), rescan.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
		d.mustRead("d000/file 00000.txt", "a newer version of d000/file 00000.txt")
	}
	was := live()
	measure()
	if !windows.GetCurrentProcessToken().IsElevated() || !throwaway() || was != "True" && was != "False" {
		return
	}
	t.Cleanup(func() {
		shell("Set-MpPreference -DisableRealtimeMonitoring $" + map[string]string{"True": "false", "False": "true"}[was])
	})
	t.Logf("switching it: %s", shell("Set-MpPreference -DisableRealtimeMonitoring $"+map[string]string{"True": "true", "False": "false"}[was]))
	time.Sleep(3 * time.Second)
	if live() != was {
		measure()
	}
}
