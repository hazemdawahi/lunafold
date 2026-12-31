package sync

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// hubWith is a hub with a bucket, so its room for first copies is the budget less what is used.
func hubWith(room, used int64) contract.DeploymentStatus {
	return contract.DeploymentStatus{Settings: contract.Settings{StorageBudgetBytes: room + used}, Caps: contract.Caps{Plan: contract.PlanFree},
		Storage: &contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: used}, Spaces: []contract.Space{{SpaceID: testNS, TotalBytes: used}}}
}

func checkRoom(t *testing.T, space contract.LocalSpace, hub contract.DeploymentStatus, there map[string]int64) contract.RoomCheck {
	t.Helper()
	c, err := CheckRoom(testCtx(t), space, hub, func(context.Context) (map[string]int64, error) {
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
	for _, p := range c.Projects {
		if p.Waits {
			names = append(names, p.Path)
		}
	}
	return names
}

// What the check says before the first byte is what the sync then does: the same projects wait, with as many files, and the
// status names them.
func TestTheRoomCheckSaysWhatWillWait(t *testing.T) {
	for name, files := range map[string]func(d *device){
		"eight": eight,
		"one larger than the room": func(d *device) {
			d.project("huge", 5*gb, 1)
			d.project("work/small", gb, 2)
			d.project("work/old", gb, 3)
			d.write("work/notes.txt", "outside of them")
		},
		"files that git ignores do not count": func(d *device) {
			d.project("app", gb, 1)
			d.write("app/.gitignore", "out/\n")
			d.write("app/out/big", text("big", 5*gb))
			d.write("app/node_modules/x/big", text("mod", 5*gb))
			d.write("loose.txt", "in the folder itself")
		},
	} {
		t.Run(name, func(t *testing.T) {
			var said contract.RoomCheck
			r, _ := newFullRig(t, 3*gb, func(d *device) {
				files(d)
				said = checkRoom(t, contract.LocalSpace{SpaceID: testNS, Path: d.root}, hubWith(3*gb, 0), nil)
			})
			var got contract.SyncWaiting
			if w := r.d.waiting(); w != nil {
				got = *w
			}
			var count int64
			for _, p := range said.Projects {
				if p.Waits {
					count += p.Files
				}
			}
			if want := waiters(said); !slices.Equal(got.Names, want) || got.Files != count || said.Fits != (len(want) == 0) {
				t.Errorf("the check said %+v, and then %+v waited", said, got)
			}
		})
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

	// A computer that comes back: what the router has with the same size takes no more room.
	there := map[string]int64{"video/a.txt": 20_000, "video/src/b.txt": 20_000, "shop/a.txt": 7}
	if again := checkRoom(t, space, hubWith(30_000, 50_000), there); again.Files != 8 || len(waiters(again)) != 0 {
		t.Errorf("with files at the router: %+v", again)
	}
	if _, err := CheckRoom(testCtx(t), space, hubWith(10, 50_000), func(context.Context) (map[string]int64, error) { return nil, errors.New("no answer") }); err == nil {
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
		"over it": {contract.DeploymentStatus{Settings: contract.Settings{StorageBudgetBytes: 1}, Storage: own}, 0},
		"full":    {contract.DeploymentStatus{Settings: budget, Storage: &contract.StorageStatus{Kind: contract.StorageR2, Full: true}}, 0},
	} {
		if got, known := tc.hub.FirstRoom(); got != tc.want || !known {
			t.Errorf("%s: %d, %v", name, got, known)
		}
	}
}

// The free day: about a row for each file, and what is left of a day after the parts that are kept.
func TestAFirstUploadOfDays(t *testing.T) {
	for files, want := range map[int64]bool{53_000: false, 55_000: true} {
		c := &roomCount{files: files, units: map[string]*roomUnit{}}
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
