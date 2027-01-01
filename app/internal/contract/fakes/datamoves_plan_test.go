package fakes

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	movesSpace = "spc_01jx0000000000000000000000"
	movesMac   = "dev_01jx0000000000000000000001"
	movesAir   = "dev_01jx0000000000000000000002"
	movesGPU   = "dev_01jx0000000000000000000003"
)

// movesDevice takes each transfer and says at once that it has it in place, or its folder once that is whole.
type movesDevice struct {
	*DataMember
	got    []string
	folder []string // the transfers of a folder that came
	busy   bool     // a program holds the place of the folder
}

func (d *movesDevice) OnTransfer(_ context.Context, o contract.DataTransferOrder) (contract.DataTransferResult, error) {
	if t := o.Transfer; t.To == d.id {
		say, whole := []string{t.TransferID}, true
		note := fmt.Sprintf("%s v%d", t.Set.Path, t.Set.Version)
		if o.Together != nil {
			note += fmt.Sprintf(" of %d", o.Together.Count)
			d.folder = append(d.folder, t.TransferID)
			if whole = int64(len(d.folder)) == o.Together.Count; whole {
				say = d.folder
			}
		}
		d.got = append(d.got, note)
		go func() {
			w := contract.DataMoved{State: contract.DataPlaced}
			if !whole {
				w.State = contract.DataWhole
			} else if o.Together != nil && d.busy {
				w.State, w.Code = contract.DataLater, contract.CodeLocked
			}
			for _, w.TransferID = range say {
				_ = d.Moved(context.Background(), w)
			}
		}()
	}
	return contract.DataTransferResult{}, nil
}
func (d *movesDevice) OnCancel(string) {}
func (d *movesDevice) OnChanged(c contract.DataChanged) {
	for _, n := range c.Sets {
		d.got = append(d.got, fmt.Sprintf("%s v%d from %q deleted %v", n.Set.Path, n.Set.Version, n.From, n.Set.DeletedAt != nil))
	}
}

func (d *movesDevice) on(reach ...string) {
	d.Connect(d)
	r := contract.DataReport{}
	for _, id := range reach {
		r.Reach = append(r.Reach, contract.DataReach{DeviceID: id})
	}
	_ = d.Report(context.Background(), r)
	d.settle()
}

func (d *movesDevice) settle() { time.Sleep(time.Second); synctest.Wait() }

func (d *movesDevice) change(t *testing.T, op contract.DataOp, path, from string, base int64, text string) contract.DataAnswer {
	t.Helper()
	size, files := int64(len(text)), int64(1)
	c := contract.DataChange{SpaceID: movesSpace, Path: path, From: from, Kind: contract.DataFileSet, Op: op, Base: base}
	if op == contract.DataPut || op == contract.DataMove {
		c.ManifestID, c.Size, c.Files = contract.SHA256Hex([]byte(text)), &size, &files
	}
	as, err := d.Say(context.Background(), []contract.DataChange{c})
	if err != nil {
		t.Fatal(err)
	}
	d.settle()
	return as[0]
}

func (d *movesDevice) want(t *testing.T, want ...string) {
	t.Helper()
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	if !slices.Equal(d.got, want) {
		t.Errorf("%s got %q, want %q", d.kind, d.got, want)
	}
	d.got = nil
}

func movesWorld(t *testing.T, fn func(t *testing.T, m *DataMoves, mac, air, gpu *movesDevice)) {
	synctest.Test(t, func(t *testing.T) {
		m := NewDataMoves(nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); synctest.Wait() }()
		go m.Run(ctx)
		mac, air := &movesDevice{DataMember: m.Member(movesMac, contract.DeviceLaptop, movesSpace)}, &movesDevice{DataMember: m.Member(movesAir, contract.DeviceLaptop, movesSpace)}
		gpu := &movesDevice{DataMember: m.Member(movesGPU, contract.DeviceMachine, movesSpace)}
		mac.on(movesGPU)
		air.on(movesGPU)
		gpu.on()
		fn(t, m, mac, air, gpu)
	})
}

func TestDataMovesPlans(t *testing.T) {
	movesWorld(t, func(t *testing.T, m *DataMoves, mac, air, gpu *movesDevice) {
		mac.change(t, contract.DataPut, "runs/a", "", 0, "one")
		gpu.want(t, "runs/a v1")
		air.want(t, "runs/a v1") // two laptops have no path, so it came over the server
		mac.change(t, contract.DataMove, "runs/b", "runs/a", 1, "one")
		gpu.want(t, `runs/b v2 from "runs/a" deleted false`)
		air.want(t, `runs/b v2 from "runs/a" deleted false`)
		mac.want(t)

		gpu.Disconnect()
		mac.change(t, contract.DataPut, "data/x", "", 0, "x")
		mac.change(t, contract.DataPut, "data/y", "", 0, "y")
		gpu.on()
		gpu.want(t, "data/x v1 of 2", `runs/b v2 from "runs/a" deleted false`, "data/y v1 of 2")
		if n := len(m.Transfers()); n != 0 {
			t.Errorf("%d transfers go on", n)
		}
	})
}

// A program holds the folder's place, and the owner deletes one of its files: the other comes alone.
func TestDataMovesAFolderThatWaits(t *testing.T) {
	movesWorld(t, func(t *testing.T, m *DataMoves, mac, _, gpu *movesDevice) {
		gpu.busy = true
		gpu.Disconnect()
		mac.change(t, contract.DataPut, "data/x", "", 0, "x")
		mac.change(t, contract.DataPut, "data/y", "", 0, "y")
		gpu.on()
		gpu.want(t, "data/x v1 of 2", "data/y v1 of 2")
		mac.change(t, contract.DataDelete, "data/y", "", 1, "y")
		gpu.want(t, "data/x v1")
		if n := len(m.Transfers()); n != 0 {
			t.Errorf("%d transfers go on", n)
		}
	})
}

func TestDataMovesLoses(t *testing.T) {
	movesWorld(t, func(t *testing.T, m *DataMoves, mac, _, gpu *movesDevice) {
		var loss atomic.Int64 // the devices read it on their own time
		loss.Store(int64(DataUnheard))
		m.Lose = func(string, string) DataLoss { return DataLoss(loss.Load()) }
		one := []contract.DataChange{{SpaceID: movesSpace, Path: "runs/a", Kind: contract.DataFileSet, Op: contract.DataPut, ManifestID: contract.SHA256Hex(nil), Size: new(int64), Files: new(int64)}}
		*one[0].Files = 1
		for _, heard := range []bool{false, true} {
			if _, err := mac.Say(context.Background(), one); !contract.IsCode(err, contract.CodeUnavailable) {
				t.Errorf("a lost answer is %v", err)
			}
			if _, ok := m.Hub.Get(movesSpace, "runs/a"); ok != heard {
				t.Errorf("the router has it: %v", ok)
			}
			loss.Store(int64(DataUnanswered))
		}
		loss.Store(int64(DataHeard))
		gpu.Disconnect()
		if err := gpu.Report(context.Background(), contract.DataReport{}); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("a device that is away is heard: %v", err)
		}
	})
}

func TestDataMovesOfAVersionThatNobodyHas(t *testing.T) {
	movesWorld(t, func(t *testing.T, m *DataMoves, mac, air, gpu *movesDevice) {
		mac.change(t, contract.DataPut, "runs/a", "", 0, "one")
		air.Disconnect()
		mac.Disconnect()
		gpu.change(t, contract.DataPut, "runs/a", "", 1, "two")
		gpu.change(t, contract.DataDelete, "runs/a", "", 2, "")
		mac.on(movesGPU)
		held := []contract.DataHeldVersion{{Path: "runs/a", Version: 1, ManifestID: contract.SHA256Hex([]byte("one"))}}
		h := contract.DataHold{SpaceID: movesSpace, Count: 1, Digest: contract.DataHoldDigest(held)}
		if r, err := mac.Hold(context.Background(), h); err != nil || !r.More {
			t.Fatalf("%+v, %v", r, err)
		}
		h.Held, h.Last = held, true
		if r, err := mac.Hold(context.Background(), h); err != nil || !slices.Equal(r.Unknown, []string{"runs/a"}) {
			t.Fatalf("%+v, %v", r, err)
		}
		if a := mac.change(t, contract.DataPut, "runs/a", "", 0, "one"); a.Error != nil || a.Set.Version != 3 {
			t.Errorf("the version that is left is not taken: %+v", a)
		}
	})
	movesWorld(t, func(t *testing.T, m *DataMoves, mac, air, gpu *movesDevice) {
		gpu.change(t, contract.DataPut, "runs/a", "", 0, "one")
		gpu.change(t, contract.DataPut, "runs/a", "", 1, "two")
		held := []contract.DataHeldVersion{{Path: "runs/a", Version: 1, ManifestID: contract.SHA256Hex([]byte("one"))}} // the server did not hear the last answer
		air.want(t, "runs/a v1", "runs/a v2")
		var r contract.DataHoldResult
		for _, h := range []contract.DataHold{{SpaceID: movesSpace, Count: 1}, {SpaceID: movesSpace, Count: 1, Held: held, Last: true}} {
			var err error
			if r, err = gpu.Hold(context.Background(), h); err != nil {
				t.Fatal(err)
			}
		}
		if v := m.Hub.Holders(movesSpace, "runs/a")[movesGPU]; v != 1 || len(r.Unknown) > 0 { // the page is the truth, and the laptop has version 2
			t.Errorf("the server has version %d for the router, which asks for %q again", v, r.Unknown)
		}
		gpu.change(t, contract.DataPut, "runs/a", "", 2, "three")
		late := m.Hub.Transfer(contract.DataSet{SpaceID: movesSpace, Path: "runs/a", Kind: contract.DataFileSet, Version: 2, ManifestID: contract.SHA256Hex([]byte("two")), Files: 1}, movesMac, movesGPU)
		m.mu.Lock()
		m.rows[late.TransferID] = &dataRow{order: contract.DataTransferOrder{Transfer: late}, receiver: movesGPU, took: map[string]bool{}}
		m.mu.Unlock()
		if err := gpu.Moved(context.Background(), contract.DataMoved{TransferID: late.TransferID, State: contract.DataPlaced}); err != nil {
			t.Fatal(err)
		}
		if v := m.Hub.Holders(movesSpace, "runs/a")[movesGPU]; v != 3 {
			t.Errorf("a word that comes late says that the server has version %d", v)
		}
	})
}
