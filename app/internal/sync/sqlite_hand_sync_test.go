//go:build darwin || linux

package sync_test

import (
	"os"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A database whose -wal is a big file, or the other way round, when the hub has no room for big files: two ways lead to the
// other device, and nothing holds the two halves together on them. So this one sends no half of it, until the -wal is empty.
func TestDBTwoCarriers(t *testing.T) {
	w, lap, gpu := pair(t)
	w.roomBig(0)
	w.repo(lap)
	x := "SQLite format 3\x00" + strings.Repeat("\x00", 4096-16)
	lap.write("p/small.db", x)
	lap.write("p/small.db-wal", "rows")
	ok(t, os.Truncate(lap.abs("p/small.db-wal"), contract.DataMinBytes))
	lap.write("p/large.db", x)
	ok(t, os.Truncate(lap.abs("p/large.db"), contract.DataMinBytes))
	lap.write("p/large.db-wal", "rows")
	w.settle()
	for _, p := range []string{"p/small.db", "p/large.db-wal"} {
		if en, has := w.st.Entry(handNS, p); has {
			t.Errorf("%s was sent without its other half: %+v", p, en)
		}
	}
	ok(t, os.Remove(lap.abs("p/small.db-wal")))
	ok(t, os.Truncate(lap.abs("p/large.db-wal"), 0))
	w.settle()
	w.isOrdinary("p/small.db")
	w.isData("p/large.db")
	gpu.has("p/small.db", x)
	if _, has := w.st.Entry(handNS, "p/large.db-wal"); has {
		t.Error("an empty -wal was sent")
	}
}

// While the hub has room, both halves are ordinary files, however big they are, and go as one.
func TestDBBigWithRoom(t *testing.T) {
	w, lap, gpu := pair(t)
	w.roomBig(1 << 40)
	w.repo(lap)
	x := "SQLite format 3\x00" + strings.Repeat("\x00", 4096-16)
	lap.write("p/small.db", x)
	lap.write("p/small.db-wal", "rows")
	ok(t, os.Truncate(lap.abs("p/small.db-wal"), contract.DataMinBytes))
	w.settle()
	w.isOrdinary("p/small.db")
	w.isOrdinary("p/small.db-wal")
	gpu.has("p/small.db", x)
}
