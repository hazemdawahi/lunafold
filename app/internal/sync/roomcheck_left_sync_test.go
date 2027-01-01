//go:build darwin || linux

package sync

import (
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What stays on this computer for another reason than its size is named before the first upload, with the reason, and the sync then
// leaves out the same. A socket or a pipe holds nothing, and what a rule leaves out is what the person wants.
func TestTheRoomCheckNamesWhatStaysHere(t *testing.T) {
	var said contract.RoomCheck
	r, _ := newFullRig(t, 8*gb, func(d *device) {
		d.project("shop", gb, 1)
		d.write("shop/.gitignore", "ignored/\n")
		for _, p := range []string{"closed/thesis.txt", "names/thesis.txt", "shop/ignored/a.txt", "shop/secret.txt", "shop/bad\nname.txt", "shop/pg/base/1", "shop/pg/global/pg_control", "shop/pg/PG_VERSION"} {
			d.write(p, "years of work")
		}
		if err := unix.Mkfifo(d.abs("shop/pipe"), 0); err != nil {
			t.Fatal(err)
		}
		d.mode("closed", 0)
		d.mode("names", 0o400)
		d.mode("shop/ignored", 0)
		d.mode("shop/secret.txt", 0)
		said = checkRoom(t, contract.LocalSpace{SpaceID: testNS, Path: d.root}, hubWith(8*gb, 0), nil)
	})
	want := []contract.RoomLeft{{Path: "closed", Why: contract.RoomUnreadable}, {Path: "names", Why: contract.RoomUnreadable}, {Path: "shop/bad\nname.txt", Why: contract.RoomName},
		{Path: "shop/pg", Why: contract.RoomDatabase}, {Path: "shop/secret.txt", Why: contract.RoomUnreadable}}
	if said.Fits || !slices.Equal(said.Left, want) || said.Files != 5 || len(said.Waiting) != 0 {
		t.Errorf("the look: %+v", said)
	}
	for _, w := range want {
		warned := slices.ContainsFunc(r.d.warnings(contract.WarnInvalidName), func(o contract.Warning) bool { return o.Details["path"] == w.Path })
		if there := len(r.c.remotePaths(w.Path+"/")) > 0; there || !warned && w.Why != contract.RoomDatabase {
			t.Errorf("%s: at the router %v, a warning %v", w.Path, there, warned)
		}
	}
}
