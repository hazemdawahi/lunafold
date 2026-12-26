package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// moveExample reads a valid example of data-moves.
func moveExample(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(contractsDir, "examples", "data-moves", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

// contracts/ts/test/data-moves.test.ts has the same two vectors.
func TestDataMoveDigests(t *testing.T) {
	var hold, nothing DataHold
	moveExample(t, "DataHold.json", &hold)
	moveExample(t, "DataHold.nothing.json", &nothing)
	held := []DataHeldVersion{
		{Path: "train/data", Version: 1, ManifestID: "bcb1154d0628c4e96ea296dcd022859421a4f023edad809e1bbaffd41631963a"},
		{Path: "train/data/train.bin", Version: 1, ManifestID: "7e9437349427180262300a5b7ca7578cb970b57fd7e9603b92549382b0640683"},
	}
	if got := DataHoldDigest(held); got != hold.Digest {
		t.Errorf("DataHoldDigest = %s, the example has %s", got, hold.Digest)
	}
	if got := DataHoldDigest(nil); got != nothing.Digest {
		t.Errorf("DataHoldDigest of nothing = %s, the example has %s", got, nothing.Digest)
	}
	held[1].Version = 2
	if DataHoldDigest(held) == hold.Digest {
		t.Error("another version has the same digest")
	}
	held[1].Version, held[1].ManifestID = 1, held[0].ManifestID
	if DataHoldDigest(held) == hold.Digest {
		t.Error("other bytes under the same number have the same digest")
	}

	var o DataTransferOrder
	moveExample(t, "DataTransferOrder.together.json", &o)
	pack := DataSet{Path: "train/data", ManifestID: "bcb1154d0628c4e96ea296dcd022859421a4f023edad809e1bbaffd41631963a"}
	if got := DataTogetherID([]DataSet{pack, o.Transfer.Set}); got != o.Together.ID {
		t.Errorf("DataTogetherID = %s, the example has %s", got, o.Together.ID)
	}
}

func TestDataFolderIn(t *testing.T) {
	for _, tt := range []struct {
		root, path string
		kind       DataKind
		want       string
	}{
		{"train", "train/data/train.bin", DataFileSet, "train/data"},
		{"train", "train/data", DataPack, "train/data"},
		{"train", "train/Data/deep/models/x.bin", DataFileSet, "train/Data"}, // the outermost, in any case
		{"train", "train/big.bin", DataFileSet, ""},
		{"train", "train/src/runs/1/last.pt", DataFileSet, "train/src/runs"},
		{"data", "data/big.bin", DataFileSet, ""}, // the project's own folder has the name
		{"data", "data/runs/last.pt", DataFileSet, "data/runs"},
		{"", "data/big.bin", DataFileSet, "data"},
		{"", "data", DataFileSet, ""}, // a file with the name
		{"train", "training/data/x.bin", DataFileSet, "training/data"},
	} {
		if got := DataFolderIn(tt.root, DataSet{Path: tt.path, Kind: tt.kind}); got != tt.want {
			t.Errorf("DataFolderIn(%q, %s %s) = %q, want %q", tt.root, tt.kind, tt.path, got, tt.want)
		}
	}
}

func TestIsDatabaseFolder(t *testing.T) {
	for _, tt := range []struct {
		what  string
		names []string
		want  bool
	}{
		{"PostgreSQL", []string{"PG_VERSION", "base", "global", "pg_wal"}, true},
		{"MySQL, MariaDB", []string{"ibdata1", "mysql", "undo_001"}, true},
		{"MongoDB", []string{"WiredTiger", "WiredTiger.wt", "collection-0.wt"}, true},
		{"Redis with its log", []string{"appendonlydir", "dump.rdb"}, true},
		{"a copy of Redis, which is whole", []string{"dump.rdb"}, false},
		{"a dataset", []string{"base", "train.bin", "README.md"}, false},
		{"nothing", nil, false},
	} {
		if got := IsDatabaseFolder(tt.names); got != tt.want {
			t.Errorf("%s: IsDatabaseFolder = %v", tt.what, got)
		}
	}
	if DataStoppedDatabasesTravel {
		t.Error("the folder of a stopped database travels: data-moves.md §11 and config.md say that it does not")
	}
}

func TestDatabasePart(t *testing.T) {
	for p, want := range map[string]string{"data/dev.db-wal": "data/dev.db", "data/dev.db-shm": "data/dev.db", "a-journal": "a",
		"data/-wal": "", "-wal": "", "data/dev.db": "", "data/dev.db-wal2": "", "data/journal": "", "data-wal/x": ""} {
		if db, ok := DatabasePart(p); db != want || ok != (want != "") {
			t.Errorf("DatabasePart(%q) = %q, %v", p, db, ok)
		}
	}
	changes, rest := DatabaseParts("d/x")
	for _, p := range append(changes, rest) {
		if db, _ := DatabasePart(p); db != "d/x" {
			t.Errorf("%q is no part of d/x", p)
		}
	}
}
