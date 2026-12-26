package fakes

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestStorageBigFiles: the fake follows data-moves.md §4.5 at a commit, and says which entries are of big files.
func TestStorageBigFiles(t *testing.T) {
	const ns, path = "spc_1", "data/train.bin"
	ctx := context.Background()
	hub := NewDataHub(nil)
	mac := NewStorage("mac", "MacBook Air", func() time.Time { return t0 })
	old := mac.As("old", "an older program")
	mac.SetData(hub)
	mac.KnowsData("mac", contract.DeviceLaptop)
	auto, keys := true, 0
	put := func(s *Storage, base *contract.Base, from int64) (int64, bool, error) {
		keys++
		c := contract.PutFile(path, base, nil, "00000000", t0.UnixMilli(), false)
		if from > 0 {
			c.FromData = &from
		}
		res, err := s.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: fmt.Sprintf("key-%016d", keys), Changes: []contract.Change{c},
			Options: &contract.CommitOptions{AutoParents: &auto}})
		var e *contract.Error
		big := false
		if errors.As(err, &e) && e.Code == contract.CodeConflict {
			item := e.Details["conflicts"].([]any)[0].(map[string]any)
			big = item["data"] == true && item["current"].(*contract.Entry).Data
		}
		return res.Seq, big, err
	}
	marks := func() (index, feed bool) {
		t.Helper()
		page, err := mac.Index(ctx, ns, contract.IndexOptions{Prefix: path})
		changes, err2 := mac.Changes(ctx, ns, 0, contract.ChangesOptions{})
		if err != nil || err2 != nil || len(page.Entries) != 1 {
			t.Fatal(page, err, err2)
		}
		for _, rec := range changes.Changes {
			for _, item := range rec.Items {
				feed = feed || item.Path == path && item.Entry.Data
			}
		}
		return page.Entries[0].Data, feed
	}

	entry, _, err := put(mac, contract.BaseAbsent(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if index, feed := marks(); index || feed {
		t.Error("an ordinary file is called a big one")
	}
	size, files := int64(1), int64(1)
	set, err := hub.Say("mac", contract.DeviceLaptop, contract.DataChange{SpaceID: ns, Path: path, Kind: contract.DataFileSet, Op: contract.DataPut,
		ManifestID: "m", Size: &size, Files: &files, Entry: &contract.DataEntryRef{Version: entry, Same: true}})
	if err != nil {
		t.Fatal(err)
	}
	if index, feed := marks(); !index || !feed {
		t.Errorf("a big file: index %v, feed %v", index, feed)
	}
	if _, big, err := put(mac, contract.BaseVersion(entry), 0); !big {
		t.Errorf("a put that knows nothing of the big file: %v", err)
	}
	entry, _, err = put(old, contract.BaseVersion(entry), 0)
	if index, _ := marks(); err != nil || !index {
		t.Errorf("a put of a device that does not know big files: %v, still marked: %v", err, index)
	}
	if _, big, err := put(mac, contract.BaseVersion(entry), set.Version+1); !big {
		t.Errorf("a put from another version: %v", err)
	}
	back, _, err := put(mac, contract.BaseVersion(entry), set.Version)
	if index, feed := marks(); err != nil || index || feed {
		t.Errorf("handed back: %v, index %v, feed %v", err, index, feed)
	}
	if now, _ := hub.Get(ns, path); now.DeletedAt == nil || now.Entry == nil || *now.Entry != back || len(hub.Holders(ns, path)) > 0 {
		t.Errorf("the record after it: %+v", now)
	}
	if _, _, err := put(mac, contract.BaseVersion(back), 0); err != nil {
		t.Errorf("an ordinary file again: %v", err)
	}
}
