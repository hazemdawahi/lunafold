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
	}
	_ = f.Sync()
	return func() {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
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
