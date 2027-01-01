package sync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// fillUp writes until the small disk has less than leave bytes free. It refuses any disk that is not a small image.
func fillUp(t *testing.T, dir string, leave uint64) (free func()) {
	t.Helper()
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil || st.Blocks*uint64(st.Bsize) > 1<<30 {
		t.Fatalf("%s is on no small disk (%v)", dir, err)
	}
	name := filepath.Join(dir, "filler")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	block := make([]byte, 64<<10)
	more := func() (some bool) {
		for range (1 << 30) / len(block) {
			if err := unix.Statfs(dir, &st); err != nil {
				t.Fatal(err)
			}
			if st.Bavail*uint64(st.Bsize) < leave {
				break
			}
			if _, err := f.Write(block); err != nil {
				break
			}
			some = true
		}
		return some
	}
	// APFS sets more aside for a write than it needs and gives that back a moment later: full is a disk that stays full.
	for calm := 0; calm < 5; time.Sleep(100 * time.Millisecond) {
		if calm++; more() {
			calm = 0
		}
		_ = f.Sync()
	}
	return func() {
		full := st.Bavail
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		eventually(t, 20*time.Second, "the disk to have its room again", func() bool { // APFS gives it back a moment later
			return unix.Statfs(dir, &st) == nil && (st.Bavail-full)*uint64(st.Bsize) > 8<<20 && st.Bavail > full
		})
	}
}

// On a full disk nothing is kept, so nothing may be replaced, and no half of a file is left. With room again it works.
func TestKeptFilesOnAFullDisk(t *testing.T) {
	d := newMacDisk(t)
	dir := filepath.Join(d.on, "dev")
	if err := errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(filepath.Join(dir, "a.txt"), []byte("small"), 0o644),
		os.WriteFile(filepath.Join(dir, "big.bin"), []byte(strings.Repeat("0123456789abcdef", 256<<10)), 0o644)); err != nil {
		t.Fatal(err)
	}
	root, err := openRoot(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	k := &keptFiles{dir: filepath.Join(d.on, "kept", "files"), clock: fakes.NewClock(time.Now())}
	free := fillUp(t, d.on, 1<<20)
	if place, err := k.put(root, "a.txt", "big.bin"); !errors.Is(err, syscall.ENOSPC) || place != "" {
		t.Fatal(place, err)
	}
	if left, _ := os.ReadDir(k.dir); len(left) != 0 {
		t.Fatal("a part is left:", left)
	}
	free()
	place, err := k.put(root, "a.txt", "big.bin")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(place, "big.bin")); err != nil || st.Size() != 4<<20 {
		t.Fatal(st, err)
	}
}

// A save that finds no room changes nothing of what is stored: K does not go down, not even for a program that starts anew.
func TestKOnAFullDisk(t *testing.T) {
	d := newMacDisk(t)
	s := fakeStamps(t, filepath.Join(d.on, "state"))
	if _, err := s.take("a", known{Stamp: 100, By: macID}); err != nil {
		t.Fatal(err)
	}
	if err := saveStamps(t, s, map[string]*record{"a": {Version: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	free := fillUp(t, d.on, 1<<20)
	many := map[string]*record{"a": {Version: 2}}
	if _, err := s.take("a", known{Stamp: 200, By: pcID}); err != nil {
		t.Fatal(err)
	}
	for i := range 12000 {
		p := fmt.Sprintf("work/project/folder/file-%06d.txt", i)
		many[p] = &record{Version: 2}
		if _, err := s.take(p, known{Stamp: 200, By: pcID, Sum: "abcdefghijklmnopqrstuv"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveStamps(t, s, many, nil); err == nil {
		t.Fatal("the disk was not full")
	} else {
		t.Log(err)
	}
	wantK(t, newStamps(s.db, s.space), "a", known{Stamp: 100, By: macID})
	wantK(t, s, "a", known{Stamp: 200, By: pcID})
	if recs, _, _, err := s.db.load(s.space); err != nil || len(recs) != 1 || recs["a"].Version != 1 {
		t.Fatal(len(recs), err)
	}
	free()
	if err := saveStamps(t, s, many, nil); err != nil || s.unsaved() {
		t.Fatal(err)
	}
	s = reopen(t, s)
	defer s.db.close() // before the disk goes
	wantK(t, s, "a", known{Stamp: 200, By: pcID})
}

// Without room in kept/files a change that needs it waits, and what is here stays as it is. With room again it is kept, and the change lands.
func TestSignedInWaitsWhenNothingCanBeKept(t *testing.T) {
	disk := newMacDisk(t)
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a.txt": "one", "work/b.txt": "b"}))
	a.flush()
	mine := strings.Repeat("0123456789abcdef", 256<<10)
	m := c.device("Box", contract.DeviceMachine, withBefore(func(d *device) { // its kept folder is on the small disk
		on := filepath.Join(disk.on, "kept")
		if err := errors.Join(os.Mkdir(on, 0o755), os.MkdirAll(d.stateDir, 0o755), os.Symlink(on, filepath.Join(d.stateDir, "kept"))); err != nil {
			t.Fatal(err)
		}
	}))
	m.apply()
	hidden := c.base.Copy()
	a.on(hidden)
	m.write("work/a.txt", mine)
	m.flush()
	// Alpha's numbers are the higher ones, as in TestSignedInAHiddenStepIsKeptFirst: else neither saw the other, and the text of the server goes
	// beside that of Alpha, which needs no room on the small disk.
	time.Sleep(time.Until(time.UnixMilli(m.knows("work/a.txt").Stamp + 1)))
	for _, s := range []string{"first", "second"} {
		a.write("work/a.txt", s)
		a.flush()
	}
	brings(t, hidden, c.base, "work/a.txt")
	free := fillUp(t, disk.on, 1<<20)
	c.commitAs("dev_alpha", "Alpha", c.fileChange("work/b.txt", "b2", contract.BaseAny()))
	_, _ = m.s.Apply(testCtx(t), testNS)
	if got, there := m.read("work/a.txt"); got != mine {
		t.Fatalf("the text was replaced on a full disk: %d bytes are there (%v), %d copies of it are kept, and %d lie beside (%q)",
			len(got), there, m.keptIn()[mine], textsIn(t, m.abs("work"))[mine], m.names("work"))
	}
	m.mustRead("work/b.txt", "b2")
	if got := m.keptIn(); len(got) != 0 {
		t.Error("a part was kept")
	}
	free()
	m.rescan()
	m.apply()
	m.mustRead("work/a.txt", "second")
	if got := m.keptIn(); got[mine] != 1 {
		t.Error("the text of the server is not in kept/files")
	}
}
