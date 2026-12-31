package sync

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// hubWith is a hub with a bucket, so its room for first copies is the budget less what is used.
func hubWith(room, used int64) contract.DeploymentStatus {
	return contract.DeploymentStatus{Settings: contract.Settings{StorageBudgetBytes: room + used}, Caps: contract.Caps{Plan: contract.PlanFree},
		Storage: &contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: used}, Spaces: []contract.Space{{SpaceID: testNS, TotalBytes: used}}}
}

func checkRoom(t *testing.T, space contract.LocalSpace, hub contract.DeploymentStatus, there map[string]contract.Entry) contract.RoomCheck {
	t.Helper()
	c, err := CheckRoom(testCtx(t), space, hub, func(context.Context) (map[string]contract.Entry, error) {
		if there == nil {
			t.Error("the router was asked for its files")
		}
		return there, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func waiters(c contract.RoomCheck) (names []string) {
	for _, w := range c.Waiting {
		names = append(names, w.Path)
	}
	return names
}

// What the check says before the first byte is what the sync then does: the same projects wait, with as many files, and the
// status names them.
func TestTheRoomCheckSaysWhatWillWait(t *testing.T) {
	for name, tc := range map[string]struct {
		room  int64
		files func(d *device)
	}{
		"eight": {3 * gb, eight},
		"one larger than the room": {3 * gb, func(d *device) {
			d.project("huge", 5*gb, 1)
			d.project("work/small", gb, 2)
			d.project("work/old", gb, 3)
			d.write("work/notes.txt", "outside of them")
		}},
		"files that git ignores do not count": {3 * gb, func(d *device) {
			d.project("app", gb, 1)
			d.write("app/.gitignore", "out/\n")
			d.write("app/out/big", text("big", 5*gb))
			d.write("app/node_modules/x/big", text("mod", 5*gb))
			d.write("loose.txt", "in the folder itself")
		}},
		// The router of these tests does not count blobOverheadBytes, so an old one is larger than what that makes of forty projects.
		"the oldest wait, and they are not among the largest": {30 * gb, func(d *device) {
			for i := range contract.SetupKeepListMax {
				d.project(fmt.Sprintf("new%02d", i), 30*gb/contract.SetupKeepListMax-5*contract.BlobOverheadBytes, i+1)
			}
			for i := range 5 {
				d.project(fmt.Sprintf("old%d", i), gb/2, 100+i)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			var said contract.RoomCheck
			r, _ := newFullRig(t, tc.room, func(d *device) {
				tc.files(d)
				said = checkRoom(t, contract.LocalSpace{SpaceID: testNS, Path: d.root}, hubWith(tc.room, 0), nil)
			})
			var got contract.SyncWaiting
			if w := r.d.waiting(); w != nil {
				got = *w
			}
			var count int64
			for _, p := range said.Projects {
				if slices.Contains(waiters(said), p.Path) {
					count += p.Files
				}
			}
			if want := waiters(said); !slices.Equal(got.Names, want) || said.More == 0 && got.Files != count || said.Fits != (len(want) == 0) {
				t.Errorf("the check said %+v, and then %+v waited", said, got)
			}
		})
	}
}

// The router counts blobOverheadBytes for each chunk, so a file of five that would fit with one of them has no room.
func TestTheRoomCheckCountsEachChunk(t *testing.T) {
	big := make([]byte, 20*gb)
	_, _ = rand.Read(big)
	room := int64(len(big)) + 2*contract.BlobOverheadBytes
	var said contract.RoomCheck
	r, _ := newFullRig(t, room, func(d *device) {
		d.write("video/clip.mov", string(big))
		said = checkRoom(t, contract.LocalSpace{SpaceID: testNS, Path: d.root}, hubWith(room, 0), nil)
	})
	if got := r.d.waiting(); got == nil || said.Fits || !slices.Equal(waiters(said), got.Names) {
		t.Errorf("the check said %+v, and then %+v waited", said, got)
	}
}

func TestTheRoomCheckOfAFolder(t *testing.T) {
	c := newCluster(t)
	root := t.TempDir()
	d := &device{t: t, c: c, root: root}
	d.project("shop", 8000, 1)
	d.project("video", 40_000, 2)
	d.write("notes/a.txt", "a plain folder")
	d.write("top.txt", "in the folder itself")
	space := contract.LocalSpace{SpaceID: testNS, Path: root}

	all := checkRoom(t, space, hubWith(gb, 0), nil)
	var names []string
	for _, p := range all.Projects {
		names = append(names, p.Path)
	}
	if !all.Fits || all.Days || all.Files != 10 || !slices.Equal(names, []string{"video", "shop", "", "notes"}) || *all.RoomBytes != gb || all.Storage != contract.StorageR2 {
		t.Fatalf("all of it: %+v", all)
	}
	if want := all.Projects[1].Bytes; want != 8000+40+41+4*contract.BlobOverheadBytes {
		t.Errorf("shop takes %d", want)
	}

	// A file over the limit is no part of the sum, and it is named.
	if err := os.WriteFile(d.abs("video/raw.mov"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(d.abs("video/raw.mov"), contract.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	big := checkRoom(t, space, hubWith(gb, 0), nil)
	if big.Fits || big.Bytes != all.Bytes || len(waiters(big)) != 0 || !slices.Equal(big.TooLarge, []contract.RoomFile{{Path: "video/raw.mov", Bytes: contract.MaxFileBytes + 1}}) {
		t.Errorf("with a file over the limit: %+v", big)
	}

	// What stays on this computer does not count.
	list, err := keephere.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := list.Keep(root, keephere.Folder{SpaceID: testNS, Path: "video", State: contract.KeepStopping}); err != nil {
		t.Fatal(err)
	}
	space.Kept = list
	if kept := checkRoom(t, space, hubWith(gb, 0), nil); !kept.Fits || kept.Files != 6 || len(kept.TooLarge) != 0 {
		t.Errorf("without video: %+v", kept)
	}
	space.Kept = nil

	// A computer that comes back: what the router has takes no more room. A file of the same size with another time can be another text.
	at := func(p string, size, later int64) contract.Entry {
		info, err := os.Stat(d.abs(p))
		if err != nil {
			t.Fatal(err)
		}
		return contract.Entry{Path: p, Size: size, MtimeMs: info.ModTime().UnixMilli() + later}
	}
	there := map[string]contract.Entry{"video/a.txt": at("video/a.txt", 20_000, 0), "video/src/b.txt": at("video/src/b.txt", 20_000, 0),
		"shop/a.txt": at("shop/a.txt", 7, 0), "shop/src/b.txt": at("shop/src/b.txt", 4000, 1)}
	if again := checkRoom(t, space, hubWith(30_000, 50_000), there); again.Files != 8 || len(waiters(again)) != 0 {
		t.Errorf("with files at the router: %+v", again)
	}
	if _, err := CheckRoom(testCtx(t), space, hubWith(10, 50_000), func(context.Context) (map[string]contract.Entry, error) { return nil, errors.New("no answer") }); err == nil {
		t.Error("a router that does not list its files is no answer")
	}

	// A router that does not tell its room: nobody knows, so it does not fit.
	if old := checkRoom(t, space, contract.DeploymentStatus{}, nil); old.Fits || old.RoomBytes != nil || len(waiters(old)) != 0 {
		t.Errorf("a router that says nothing: %+v", old)
	}
	if _, err := CheckRoom(testCtx(t), contract.LocalSpace{SpaceID: testNS, Path: d.abs("gone")}, hubWith(gb, 0), nil); err == nil {
		t.Error("a folder that is gone has an answer")
	}
}

// Whoever keeps a plain folder here keeps the projects in it too, so the answer counts them.
func TestTheRoomCheckCountsWhatIsInAPlainFolder(t *testing.T) {
	d := &device{t: t, c: newCluster(t), root: t.TempDir()}
	d.write("work/video.bin", text("v", gb))
	d.project("work/shop", 9000, 1)
	d.project("work/shop/part", 9000, 1)
	d.project("work/api", 8000, 2)
	d.project("works", 7000, 3)
	got := map[string]int{}
	for _, p := range checkRoom(t, contract.LocalSpace{SpaceID: testNS, Path: d.root}, hubWith(4*gb, 0), nil).Projects {
		if got[p.Path] = 0; p.Inside != nil {
			got[p.Path] = *p.Inside
		}
	}
	if want := map[string]int{"work": 2, "work/shop": 0, "work/api": 0, "works": 0}; !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// A file of dataMinBytes or more goes alone and last, and a .git with one in it goes whole after the projects: the code has the room
// first, whatever was used last. What a project takes on the screen is all of it.
func TestTheRoomCheckOfBigFiles(t *testing.T) {
	d := &device{t: t, c: newCluster(t), root: t.TempDir()}
	d.project("film", gb, 1)
	d.project("shop", gb, 30)
	d.project("api", gb, 40)
	big := []string{"film/clip.mov", "shop/.git/objects/pack/pack-1.pack", "loose.mov"}
	for _, p := range big {
		d.write(p, "")
		if err := os.Truncate(d.abs(p), contract.DataMinBytes); err != nil {
			t.Fatal(err)
		}
	}
	space := contract.LocalSpace{SpaceID: testNS, Path: d.root}
	c := checkRoom(t, space, hubWith(4*gb, 0), nil)
	if want := []string{"shop/.git", "film/clip.mov", "loose.mov"}; !slices.Equal(waiters(c), want) || c.Fits {
		t.Errorf("%q wait, want %q", waiters(c), want)
	}
	if p := c.Projects[0]; p.Path != "film" || p.Files != 5 || p.Bytes < contract.DataMinBytes+gb {
		t.Errorf("the largest is %+v", p)
	}
	// There is room for one of them: the one that was used last.
	d.setMtime("loose.mov", time.Now().Add(time.Hour))
	if c = checkRoom(t, space, hubWith(contract.DataMinBytes+4*gb, 0), nil); !slices.Equal(waiters(c), []string{"shop/.git", "film/clip.mov"}) {
		t.Errorf("%q wait", waiters(c))
	}
}

// With such files, too, what the look names is what the sync then lets wait, in the same order, and what is too large.
func TestTheRoomCheckNamesTheBigFilesThatWait(t *testing.T) {
	tiny(t, 2*gb, 4*gb)
	var said contract.RoomCheck
	r, _ := newFullRig(t, 5*gb+gb/2, func(d *device) {
		d.project("film", gb, 1)
		d.project("shop", gb, 30)
		d.project("api", gb, 40)
		for i, p := range []string{"film/a.mov", "loose.mov", "film/b.mov", "shop/.git/objects/pack/pack-1.pack"} {
			d.write(p, text(p, 2*gb+100*i))
			d.setMtime(p, time.Now().Add(-time.Duration(i+1)*time.Hour))
		}
		d.write("film/all.mov", text("all", 5*gb))
		said = checkRoom(t, contract.LocalSpace{SpaceID: testNS, Path: d.root}, hubWith(5*gb+gb/2, 0), nil)
	})
	want := []string{"shop/.git", "film/b.mov", "loose.mov"}
	if got := r.d.waiting(); got == nil || !slices.Equal(got.Names, want) || !slices.Equal(waiters(said), want) || said.Fits {
		t.Errorf("the look named %q, and then %+v waited", waiters(said), got)
	}
	if there := r.d.stays(); len(said.TooLarge) != 1 || said.TooLarge[0].Path != "film/all.mov" || there["film/all.mov"].Details["rule"] != "maxFileBytes" {
		t.Errorf("too large: %+v, and then %+v", said.TooLarge, there)
	}
	for _, p := range []string{"film/a.txt", "film/a.mov", "shop/a.txt", "api/a.txt"} {
		if _, ok := r.c.entry(p); !ok {
			t.Errorf("%s had room and is not at the router", p)
		}
	}
}

// The room of a hub: its own storage keeps a part for what cannot wait, and a full one has none.
func TestFirstRoom(t *testing.T) {
	own := &contract.StorageStatus{Kind: contract.StorageOwn, UsedBytes: 1_000_000_000}
	budget := contract.Settings{StorageBudgetBytes: contract.StorageBudgetBytes}
	for name, tc := range map[string]struct {
		hub  contract.DeploymentStatus
		want int64
	}{
		"own storage": {contract.DeploymentStatus{Settings: budget, Storage: own}, contract.DoRoomBytes - contract.DoRoomReserveBytes - 1_000_000_000},
		"a bucket":    {hubWith(5, 3), 5},
		"a bucket that was just added": {contract.DeploymentStatus{Settings: contract.Settings{StorageBudgetBytes: contract.DoRoomBytes},
			Storage: &contract.StorageStatus{Kind: contract.StorageOwn, Own: true}}, contract.StorageBudgetBytes},
		"over it":          {contract.DeploymentStatus{Settings: contract.Settings{StorageBudgetBytes: 1}, Storage: own}, 0},
		"a use below zero": {contract.DeploymentStatus{Settings: contract.Settings{StorageBudgetBytes: 5}, Storage: &contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: -100}}, 5},
		"full":             {contract.DeploymentStatus{Settings: budget, Storage: &contract.StorageStatus{Kind: contract.StorageR2, Full: true}}, 0},
	} {
		if got, known := tc.hub.FirstRoom(); got != tc.want || !known {
			t.Errorf("%s: %d, %v", name, got, known)
		}
	}
}

// The free day: about a row for each file, and what is left of a day after the parts that are kept.
func TestAFirstUploadOfDays(t *testing.T) {
	for files, want := range map[int64]bool{53_000: false, 55_000: true} {
		c := &roomCount{files: files}
		if got := c.answer(hubWith(gb, 0), gb, true); got.Days != want {
			t.Errorf("%d files: days %v", files, got.Days)
		}
		paid := hubWith(gb, 0)
		paid.Caps.Plan = "paid"
		if c.answer(paid, gb, true).Days {
			t.Error("the paid plan has no such day")
		}
	}
}
