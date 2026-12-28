package datasync

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What comes to a Windows PC for a start (data.md §5.3, §5.4).

// counted has the PC count the pieces that come from now on.
func (k *pcPair) counted() func() int {
	n := 0 // under mu
	k.pc.end()
	k.pc.taken = func() { k.mu.Lock(); n++; k.mu.Unlock() }
	k.pc.up()
	k.pc.online()
	return func() int { k.mu.Lock(); defer k.mu.Unlock(); return n }
}

// Both computers have the folder but for one file. That one comes, and the disk needs no room for the others.
func TestOnlyWhatThePCDoesNotHaveComes(t *testing.T) {
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("data/%02d.bin", i)] = noise(uint64(i), mib)
	}
	const one = "data/07.bin"
	for name, change := range map[string]func(k *pcPair) error{
		"one is gone": func(k *pcPair) error { // he had it from Lunafold, and made room
			k.both("data", files)
			return os.Remove(k.pc.path(one))
		},
		"one differs": func(k *pcPair) error { // he copied the folder himself, and changed a file there
			for p, text := range files {
				k.mac.write(p, text)
				k.pc.write(p, text)
			}
			k.pc.write(one, noise(99, mib))
			k.knows(k.mac)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := newPCPair(t)
			if err := change(k); err != nil {
				t.Fatal(err)
			}
			k.pc.mu.Lock()
			k.pc.free = contract.DiskReserve(1024*gib) + 10*mib
			k.pc.mu.Unlock()
			came := k.counted()
			k.job(JobWaits, time.Time{})
			k.looks()
			k.bring("data", k.mac, k.pc)
			if n := came(); n != 1 {
				t.Errorf("%d pieces came for one file", n)
			}
			for p, text := range files {
				if k.pc.read(p) != text {
					t.Errorf("%s has other bytes", p)
				}
			}
		})
	}
}

// A link stands where a folder has to be: no byte comes, nothing is made behind it, and the start can name it. Once it is a folder
// the files come.
func TestALinkOnThePCIsNamed(t *testing.T) {
	for _, link := range []string{"data", "data/raw"} {
		t.Run(link, func(t *testing.T) {
			k, elsewhere := newPCPair(t), t.TempDir()
			files := many("data/raw", 30)
			for p, text := range files {
				k.mac.write(p, text)
			}
			if err := os.MkdirAll(filepath.Dir(k.pc.path(link)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, k.pc.path(link)); err != nil {
				if runtime.GOOS == "windows" {
					t.Skip("this user may make no link: ", err)
				}
				t.Fatal(err)
			}
			k.knows(k.mac)
			came := k.counted()
			k.job(JobWaits, time.Time{})
			k.looks()
			set, _ := k.hub.Hub.Get(spaceID, "data")
			for range 2 {
				id := k.order(set, k.mac, k.pc)
				k.until("the transfer ended", func() bool { return k.pc.ended(id) })
				if name, is := k.pc.loop.refused(spaceID, "data"); name != link || !is {
					t.Errorf("in the way is %q, a link: %v", name, is)
				}
			}
			if list, err := os.ReadDir(elsewhere); err != nil || len(list) > 0 || came() > 0 {
				t.Errorf("%d pieces came, and behind the link are %d entries, %v", came(), len(list), err)
			}
			if err := os.Remove(k.pc.path(link)); err != nil {
				t.Fatal(err)
			}
			k.bring("data", k.mac, k.pc)
			k.until("nothing is in the way", func() bool { name, _ := k.pc.loop.refused(spaceID, "data"); return name == "" })
			for p, text := range files {
				if k.pc.read(p) != text {
					t.Errorf("%s has other bytes", p)
				}
			}
		})
	}
}

// A command runs, and the next start waits for a newer version of a folder that both have: what is new comes meanwhile, no file
// of the folder is opened for it, and it gets its place when the command ended.
func TestANewerVersionComesWhileACommandRuns(t *testing.T) {
	k := newPCPair(t)
	k.both("data", many("data", 30))
	came := k.counted()
	k.mac.write("data/0003.txt", "changed")
	k.mac.write("data/new.txt", "new")
	k.knows(k.mac)
	k.looks()
	set, _ := k.hub.Hub.Get(spaceID, "data")
	k.job(JobRuns, time.Now())
	k.opens()
	id := k.order(set, k.mac, k.pc)
	k.until("it waits for its place", func() bool {
		k.pc.loop.mu.Lock()
		defer k.pc.loop.mu.Unlock()
		m := k.pc.loop.moves[id]
		return m != nil && m.state == contract.DataLater
	})
	for _, p := range k.opens("data") {
		if p != "data" {
			t.Errorf("while the command ran it opened %s", p)
		}
	}
	if here, _ := k.pc.layer.Here(spaceID, "data"); came() != 2 || here.Version != set.Version-1 {
		t.Errorf("%d pieces came, and version %d is there", came(), here.Version)
	}
	k.job("", time.Time{})
	k.bring("data", k.mac, k.pc)
	if k.pc.read("data/0003.txt") != "changed" || k.pc.read("data/new.txt") != "new" || came() != 2 {
		t.Errorf("the PC has another folder, and %d pieces came", came())
	}
}
