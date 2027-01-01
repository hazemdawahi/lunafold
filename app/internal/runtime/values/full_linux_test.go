package values

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A disk that is full at each step of a take: the file is the one from before or the new one, never empty, and the next try ends it.
// LUNAFOLD_TEST_SMALL_DISK is a folder on a small disk, such as a tmpfs, with TMPDIR and GOTMPDIR on it too. LUNAFOLD_TEST_ROOM is one on a
// disk with room.
func TestAFullDiskAtEachStepOfATake(t *testing.T) {
	top, big, moved := os.Getenv("LUNAFOLD_TEST_SMALL_DISK"), os.Getenv("LUNAFOLD_TEST_ROOM"), 0
	if top == "" || big == "" {
		t.Skip("no small disk, or none with room beside it")
	}
	for _, dir := range []string{top, t.TempDir()} { // this test fills it
		var st syscall.Statfs_t
		if err := syscall.Statfs(dir, &st); err != nil || int64(st.Blocks)*int64(st.Bsize) > 1<<30 {
			t.Fatalf("%s is on a disk of %d blocks, %v", dir, st.Blocks, err)
		}
	}
	fill := func(free int64) (empty func()) {
		f, err := os.Create(filepath.Join(top, "filler"))
		if err != nil {
			t.Fatal(err)
		}
		var size int64
		for page := make([]byte, 4096); ; {
			n, err := f.Write(page)
			size += int64(n)
			if err != nil {
				break
			}
		}
		if err := f.Truncate(max(0, size-free)); err != nil {
			t.Fatal(err)
		}
		return func() { f.Close(); os.Remove(f.Name()) }
	}
	// away puts a folder on the disk with room, and leaves a link: only the other half is full then.
	away := func(t *testing.T, dir string) {
		moved++
		to := filepath.Join(big, fmt.Sprintf("%d-%d", os.Getpid(), moved))
		if err := errors.Join(os.CopyFS(to, os.DirFS(dir)), os.RemoveAll(dir), os.Symlink(to, dir)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(to) })
	}
	// roomy is a space on the disk with room.
	roomy := func(t *testing.T, text string) string {
		moved++
		to := filepath.Join(big, fmt.Sprintf("%d-%d", os.Getpid(), moved))
		if err := errors.Join(os.MkdirAll(filepath.Join(to, "shop"), 0o755), os.MkdirAll(filepath.Join(to, "bank"), 0o755)); err != nil {
			t.Fatal(err)
		}
		if text != "" {
			if err := os.WriteFile(filepath.Join(to, "shop/.env"), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { os.RemoveAll(to) })
		return to
	}
	shop, stops := placeOf("shop", ".env"), map[string]int{}
	for _, half := range []string{"files", "state"} {
		t.Run("server, only the disk of its "+half, func(t *testing.T) {
			s := newStage(t)
			c := s.sealed(mac, gpu, shop, 9, keyIs(stageText, "s3cret-new"))
			if half == "files" {
				away(t, s.M[gpu].Dir)
				s.m = NewMachine(s.m.d)
				s.m.PublicKey()
			} else {
				s.space = roomy(t, stageFile)
				s.look()
				s.is("the start on the other disk", stageFile)
			}
			empty := fill(0)
			for i := range 4 {
				if i == 2 {
					s.m = NewMachine(s.m.d)
					s.m.PublicKey()
				}
				s.hands(c, "shop")
				if data, err := os.ReadFile(filepath.Join(s.space, "shop/.env")); string(data) != stageFile {
					t.Errorf("%s %d: %q %v", half, i, data, err)
				}
			}
			t.Logf("%s: warnings %+v", half, s.m.Warnings())
			empty()
			s.hands(c, "shop")
			s.look()
			s.is(half+" with room again", keyIs(stageFile, "s3cret-new"))
		})
		t.Run("computer, only the disk of its "+half, func(t *testing.T) {
			v := newVictim(t)
			v.gives(v.sealed(mac, air, shop, 9, "KEY=s3cret-new\nNEW=s3cret-n\n"))
			v.writes("shop/.env", stageFile, time.Now().Add(-time.Hour))
			if half == "files" {
				away(t, v.M[air].Dir)
			} else {
				v.dev = roomy(t, "")
				v.writes("shop/.env", stageFile, time.Now().Add(-time.Hour))
			}
			want := stageFile + "# From computer-1 (Lunafold)\nNEW=s3cret-n\n"
			empty := fill(0)
			for i := range 4 {
				if i == 2 {
					v.start()
				}
				_, err := v.c.Take(t.Context(), v.projects(), v.spaces())
				v.sends()
				if data, _ := os.ReadFile(filepath.Join(v.dev, "shop/.env")); string(data) != stageFile || err == nil {
					t.Errorf("%s %d: %q %v", half, i, data, err)
				}
			}
			empty()
			v.takes()
			v.holds(half+" with room again", want)
		})
	}
	for free := int64(0); free <= 16*4096; free += 4096 {
		t.Run(fmt.Sprint("server ", free), func(t *testing.T) {
			s := newStage(t)
			c := s.sealed(mac, gpu, shop, 9, keyIs(stageText, "s3cret-new"))
			empty := fill(free)
			for i := range 3 {
				if i == 2 {
					s.m = NewMachine(s.m.d)
					s.m.PublicKey()
				}
				s.hands(c, "shop")
				data, err := os.ReadFile(filepath.Join(s.space, "shop/.env"))
				if string(data) != stageFile && string(data) != keyIs(stageFile, "s3cret-new") {
					t.Errorf("%d: %q %v", i, data, err)
				}
				if string(data) == stageFile {
					stops["server"]++
				}
			}
			empty()
			s.hands(c, "shop")
			s.look()
			s.is("with room again", keyIs(stageFile, "s3cret-new"))
		})
		t.Run(fmt.Sprint("computer ", free), func(t *testing.T) {
			v := newVictim(t)
			v.gives(v.sealed(mac, air, shop, 9, "KEY=s3cret-new\nNEW=s3cret-n\n"))
			v.writes("shop/.env", stageFile, time.Now().Add(-time.Hour))
			want := stageFile + "# From computer-1 (Lunafold)\nNEW=s3cret-n\n"
			empty := fill(free)
			for i := range 3 {
				if i == 2 {
					v.start()
				}
				v.takes()
				v.sends()
				data, err := os.ReadFile(filepath.Join(v.dev, "shop/.env"))
				if string(data) != stageFile && string(data) != want {
					t.Errorf("%d: %q %v", i, data, err)
				}
				if string(data) == stageFile {
					stops["computer"]++
				}
			}
			empty()
			v.takes()
			v.holds("with room again", want)
		})
		t.Run(fmt.Sprint("code ", free), func(t *testing.T) {
			v := newVictim(t)
			v.hub.mine, v.hub.copy = contract.MyValuesResponse{}, nil
			private, err := v.Code.SealPrivate()
			if err != nil {
				t.Fatal(err)
			}
			v.hub.pages = onePage(v.recovery(mac, placeOf("bank", ".env"), 1798600000000, "BANK=s3cret-b\n"))
			empty := fill(free)
			came, err := v.c.Recover(t.Context(), private)
			if err == nil && (came.Files != 1 || len(v.kept()) != 1) || err != nil && strings.Contains(err.Error(), "s3cret") {
				t.Errorf("%+v %v kept %q", came, err, v.kept())
			}
			if err != nil {
				stops["code"]++
			}
			v.takes()
			data, rerr := os.ReadFile(filepath.Join(v.dev, "bank/.env"))
			if rerr == nil && string(data) != "BANK=s3cret-b\n" || rerr != nil && err == nil && len(v.kept()) != 1 {
				t.Errorf("%q %v, kept %q", data, rerr, v.kept())
			}
			empty()
			if err != nil {
				if _, err := v.c.Recover(t.Context(), private); err != nil {
					t.Error(err)
				}
			}
			v.takes()
			if data, err := os.ReadFile(filepath.Join(v.dev, "bank/.env")); string(data) != "BANK=s3cret-b\n" {
				t.Errorf("with room again %q %v, kept %q", data, err, v.kept())
			}
		})
	}
	t.Logf("tries that the full disk stopped: %v", stops)
	if stops["server"] == 0 || stops["computer"] == 0 || stops["code"] == 0 {
		t.Error("the disk was never full: this test says nothing")
	}
}
