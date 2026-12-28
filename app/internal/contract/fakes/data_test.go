package fakes

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// data.md §4.2: every row. A change is "<device> <op> <path>[<-<from>] <base> [<manifest>]"; the laptop is "mac", the two
// machines are "gpu" and "box".
func TestDataHubTable(t *testing.T) {
	size, files := int64(10), int64(1)
	say := func(h *DataHub, line string) (contract.DataSet, contract.ErrorCode) {
		var dev, op, path, manifest string
		c := contract.DataChange{SpaceID: "spc_1", Kind: contract.DataFileSet}
		if n, _ := fmt.Sscan(line, &dev, &op, &path, &c.Base, &manifest); n < 4 {
			t.Fatalf("cannot read %q", line)
		}
		c.Op, c.ManifestID = contract.DataOp(op), manifest
		c.Path, c.From, _ = strings.Cut(path, "<-")
		if c.Op == contract.DataPut || c.Op == contract.DataMove {
			c.Size, c.Files = &size, &files
		}
		kind := contract.DeviceMachine
		if dev == "mac" {
			kind = contract.DeviceLaptop
		}
		set, err := h.Say(dev, kind, c)
		return set, contract.CodeOf(err)
	}
	// text is a record: version, manifest, origin, home, and who holds which version.
	text := func(h *DataHub, path string) string {
		set, ok := h.Get("spc_1", path)
		if !ok {
			return "none"
		}
		s := fmt.Sprintf("v%d %s %s %s", set.Version, set.ManifestID, set.Origin, set.Home)
		if set.DeletedAt != nil {
			s = fmt.Sprintf("v%d deleted by %s", set.Version, set.Home)
		}
		held := h.Holders("spc_1", path)
		for _, dev := range slices.Sorted(maps.Keys(held)) {
			s += fmt.Sprintf(" %s:%d", dev, held[dev])
		}
		return s
	}
	for _, c := range []struct {
		name   string
		before []string
		change string
		code   contract.ErrorCode
		want   map[string]string
	}{
		{"put: there is none", nil, "gpu put a 0 m1", "", map[string]string{"a": "v1 m1 gpu gpu gpu:1"}},
		{"put: it is deleted", []string{"mac put a 0 m1", "mac delete a 1"}, "gpu put a 0 m2", "", map[string]string{"a": "v3 m2 gpu gpu gpu:3"}},
		{"put: the same version", []string{"mac put a 0 m1"}, "gpu put a 0 m1", "", map[string]string{"a": "v1 m1 mac mac gpu:1 mac:1"}},
		{"put: on the current version", []string{"mac put a 0 m1", "gpu put a 0 m1"}, "gpu put a 1 m2", "", map[string]string{"a": "v2 m2 mac gpu gpu:2 mac:1"}},
		{"put: on an older version", []string{"mac put a 0 m1", "gpu put a 0 m1", "gpu put a 1 m2"}, "mac put a 1 m3", contract.CodeConflict,
			map[string]string{"a": "v2 m2 mac gpu gpu:2 mac:1"}},
		{"put: beside an unknown version", []string{"mac put a 0 m1"}, "gpu put a 0 m2", contract.CodeConflict, map[string]string{"a": "v1 m1 mac mac mac:1"}},
		{"delete: a laptop, the current version", []string{"gpu put a 0 m1", "mac put a 0 m1"}, "mac delete a 1", "", map[string]string{"a": "v2 deleted by mac gpu:1"}},
		{"delete: a laptop, an older version", []string{"mac put a 0 m1", "gpu put a 0 m1", "gpu put a 1 m2"}, "mac delete a 1", "",
			map[string]string{"a": "v2 m2 mac gpu gpu:2"}},
		{"delete: a machine, its own file", []string{"gpu put a 0 m1", "mac put a 0 m1"}, "gpu delete a 1", "", map[string]string{"a": "v1 m1 gpu gpu mac:1"}},
		{"delete: a machine, the only copy", []string{"gpu put a 0 m1"}, "gpu delete a 1", "", map[string]string{"a": "v2 deleted by gpu"}},
		{"delete: of nothing", nil, "gpu delete a 0", contract.CodeNotFound, map[string]string{"a": "none"}},
		{"delete: a second time", []string{"mac put a 0 m1", "mac delete a 1"}, "mac delete a 1", "", map[string]string{"a": "v2 deleted by mac"}},
		{"move: a laptop", []string{"gpu put a 0 m1", "mac put a 0 m1"}, "mac move b<-a 1 m1", "",
			map[string]string{"a": "v2 deleted by mac", "b": "v2 m1 gpu mac gpu:1 mac:2"}},
		{"move: the origin", []string{"gpu put a 0 m1", "mac put a 0 m1"}, "gpu move b<-a 1 m1", "",
			map[string]string{"a": "v2 deleted by gpu", "b": "v2 m1 gpu gpu gpu:2 mac:1"}},
		{"move: another machine", []string{"mac put a 0 m1", "gpu put a 0 m1"}, "gpu move b<-a 1 m1", "",
			map[string]string{"a": "v1 m1 mac mac mac:1", "b": "v1 m1 gpu gpu gpu:1"}},
		{"move: an older version", []string{"mac put a 0 m1", "gpu put a 0 m1", "gpu put a 1 m2"}, "mac move b<-a 1 m1", "",
			map[string]string{"a": "v2 m2 mac gpu gpu:2", "b": "v1 m1 mac mac mac:1"}},
		{"move: to a path that is taken", []string{"mac put a 0 m1", "box put b 0 m2"}, "mac move b<-a 1 m1", contract.CodeConflict,
			map[string]string{"a": "v1 m1 mac mac", "b": "v1 m2 box box box:1"}},
		{"move: to a path that was deleted", []string{"mac put b 0 m2", "mac delete b 1", "mac put a 0 m1"}, "mac move b<-a 1 m1", "",
			map[string]string{"a": "v2 deleted by mac", "b": "v3 m1 mac mac mac:3"}},
		{"drop", []string{"gpu put a 0 m1", "mac put a 0 m1"}, "mac drop a 1", "", map[string]string{"a": "v1 m1 gpu gpu gpu:1"}},
	} {
		h := NewDataHub(NewClock(time.UnixMilli(1000)))
		for _, line := range c.before {
			if _, code := say(h, line); code != "" {
				t.Fatalf("%s: %q was refused with %s", c.name, line, code)
			}
		}
		set, code := say(h, c.change)
		if code != c.code {
			t.Errorf("%s: %q, want %q", c.name, code, c.code)
		}
		for path, want := range c.want {
			if got := text(h, path); got != want {
				t.Errorf("%s: %s is %q, want %q", c.name, path, got, want)
			}
		}
		if now, _ := h.Get("spc_1", set.Path); code != contract.CodeNotFound && now != set {
			t.Errorf("%s: answered %+v, has %+v", c.name, set, now)
		}
	}
}

// data-moves.md §4.1: no path of a space gets a number that a forgotten record had.
func TestDataHubForgets(t *testing.T) {
	h, size, files := NewDataHub(nil), int64(10), int64(1)
	say := func(space, path string, op contract.DataOp, base, entry int64) string {
		c := contract.DataChange{SpaceID: space, Path: path, Kind: contract.DataFileSet, Op: op, Base: base}
		if op == contract.DataPut {
			c.ManifestID, c.Size, c.Files = "m", &size, &files
		}
		if entry > 0 {
			c.Entry = &contract.DataEntryRef{Version: entry}
		}
		set, err := h.Say("mac", contract.DeviceLaptop, c)
		return fmt.Sprint(set.Version, " ", contract.CodeOf(err))
	}
	for _, c := range []struct {
		space, path string
		op          contract.DataOp
		base, entry int64
		want        string
	}{
		{"spc_1", "a", contract.DataPut, 0, 0, "1 "},
		{"spc_1", "a", contract.DataDelete, 1, 0, "2 "},
		{"", "a", "", 0, 0, ""}, // it is forgotten
		{"spc_1", "a", contract.DataPut, 0, 0, "3 "},
		{"spc_1", "b", contract.DataPut, 0, 0, "3 "},
		{"spc_2", "b", contract.DataPut, 0, 0, "1 "},
		{"spc_1", "small", contract.DataPut, 2, 0, "0 invalid_state"}, // what it became counts, whatever version a device still has
		{"spc_1", "small", contract.DataPut, 2, 4, "0 invalid_state"},
		{"spc_1", "small", contract.DataPut, 2, 7, "3 "},
	} {
		if c.space == "" {
			h.Forget("spc_1", c.path)
			h.Index("spc_1", "small", 7)
		} else if got := say(c.space, c.path, c.op, c.base, c.entry); got != c.want {
			t.Errorf("%s %s of %s on %d, entry %d: %q, want %q", c.op, c.path, c.space, c.base, c.entry, got, c.want)
		}
	}
}

// data.md §4.1: goneIn is the last version that a laptop or the origin made.
func TestDataHubGoneIn(t *testing.T) {
	h, size, files := NewDataHub(nil), int64(10), int64(2000)
	for i, c := range []struct {
		device string
		kind   contract.DeviceKind
		want   int64
	}{
		{"gpu", contract.DeviceMachine, 1}, // the origin
		{"gpu", contract.DeviceMachine, 2},
		{"box", contract.DeviceMachine, 2},
		{"mac", contract.DeviceLaptop, 4},
		{"box", contract.DeviceMachine, 4},
		{"gpu", contract.DeviceMachine, 6},
	} {
		set, err := h.Say(c.device, c.kind, contract.DataChange{SpaceID: "spc_1", Path: "runs", Kind: contract.DataPack, Op: contract.DataPut,
			Base: int64(i), ManifestID: fmt.Sprint(i), Size: &size, Files: &files})
		if err != nil || set.Version != int64(i)+1 || set.GoneIn != c.want {
			t.Errorf("version %d by %s: %+v, %v; want goneIn %d", i+1, c.device, set, err, c.want)
		}
	}
}

func TestDataHubCopiesAndTransfers(t *testing.T) {
	h := NewDataHub(nil)
	set := contract.DataSet{SpaceID: "spc_1", Path: "a", Version: 3, ManifestID: "m"}
	h.Holds("gpu", set)
	h.Holds("mac", set)
	at := int64(1)
	gone := set
	gone.DeletedAt = &at
	h.Holds("mac", gone)
	if held := h.Holders("spc_1", "a"); !maps.Equal(held, map[string]int64{"gpu": 3}) {
		t.Errorf("held by %v", held)
	}
	a, b := h.Transfer(set, "mac", "gpu"), h.Transfer(set, "mac", "gpu")
	if a.TransferID == b.TransferID || a.Secret == b.Secret || a.Set != set || a.From != "mac" || a.To != "gpu" {
		t.Errorf("%+v and %+v", a, b)
	}
	if _, err := contract.DataPipeMAC(a.Secret, contract.DeviceLaptop, a.TransferID, "", ""); err != nil {
		t.Error(err)
	}
}
