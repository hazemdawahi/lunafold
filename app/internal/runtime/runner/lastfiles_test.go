package runner

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hoststop"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// lastOnes is a server's big files: what a look finds, and what the router says of it since the look.
type lastOnes struct {
	node.BigFiles // what a stop does not ask
	looks         atomic.Int64
	moved         atomic.Int64
	only          func(since time.Duration) (contract.DataOnly, error)
	look          func(ctx context.Context) error
	began         time.Time
}

func (b *lastOnes) LookNow(ctx context.Context, _ string) error {
	if b.looks.Add(1) == 1 {
		b.began = time.Now()
	}
	if b.look != nil {
		return b.look(ctx)
	}
	return nil
}
func (b *lastOnes) Only(context.Context) (contract.DataOnly, error) {
	return b.only(time.Since(b.began))
}
func (b *lastOnes) Moved() int64 { return b.moved.Load() }

// oneFolder is a server with one space, of which the file sync has sent everything.
type oneFolder struct{ l *lastFiles }

func (oneFolder) List() []hoststop.Folder { return []hoststop.Folder{{Name: "demo", NS: "spc_1"}} }
func (o oneFolder) Flush(ctx context.Context, ns string) error {
	return o.l.save(ctx, ns)
}
func (o oneFolder) Pending(ns string) ([]hoststop.File, bool) { return o.l.join(ns, nil, true) }

func TestAStopAndTheBigFiles(t *testing.T) {
	const size = 100 << 20
	final := contract.DataOnlyFile{SpaceID: "spc_1", Path: "train/checkpoints/final.pt", Size: size}
	says := func(change func(*contract.DataOnlyFile)) contract.DataOnly {
		f := final
		change(&f)
		return contract.DataOnly{Files: []contract.DataOnlyFile{f}}
	}
	coming := says(func(f *contract.DataOnlyFile) { f.Coming = true })
	name := "demo/" + final.Path
	for _, c := range []struct {
		name  string
		big   *lastOnes
		word  contract.OffWord
		names []string
		least time.Duration
		most  time.Duration
	}{
		{"it goes home, however long that takes", &lastOnes{}, contract.OffSaved, nil, 10 * time.Minute, 11 * time.Minute},
		{"no computer is awake", &lastOnes{only: func(time.Duration) (contract.DataOnly, error) {
			return says(func(f *contract.DataOnlyFile) { f.Why, f.Device = contract.DataWhyAsleep, "dev_mac" }), nil
		}}, contract.OffStalled, []string{name}, 0, time.Second},
		{"nobody asked for it", &lastOnes{only: func(time.Duration) (contract.DataOnly, error) { return says(func(*contract.DataOnlyFile) {}), nil }},
			contract.OffStalled, []string{name}, 0, time.Second},
		{"the computer goes to sleep in the middle", &lastOnes{only: func(since time.Duration) (contract.DataOnly, error) {
			if since < 30*time.Second {
				return coming, nil
			}
			return says(func(f *contract.DataOnlyFile) { f.Why = contract.DataWhyAsleep }), nil
		}}, contract.OffStalled, []string{name}, 30 * time.Second, 40 * time.Second},
		{"the router hears late that the work has ended", &lastOnes{only: func(since time.Duration) (contract.DataOnly, error) {
			if since < 5*time.Second {
				return says(func(f *contract.DataOnlyFile) { f.Why = contract.DataWhyPaced }), nil
			}
			return contract.DataOnly{}, nil
		}}, contract.OffSaved, nil, 5 * time.Second, 10 * time.Second},
		{"nothing moves", &lastOnes{only: func(time.Duration) (contract.DataOnly, error) { return coming, nil }}, contract.OffStalled, []string{name}, 45 * time.Second, time.Minute},
		{"more than the router names", &lastOnes{only: func(time.Duration) (contract.DataOnly, error) {
			only := says(func(f *contract.DataOnlyFile) { f.Why = contract.DataWhyAsleep })
			only.More = true
			return only, nil
		}}, contract.OffStalled, []string{"demo/", name}, 0, time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if c.big.only == nil { // 100 MB in ten minutes, and the line stands still for 40 seconds at a time
					c.big.only = func(since time.Duration) (contract.DataOnly, error) {
						c.big.moved.Store(int64(since/(40*time.Second)) * size / 15)
						if since >= 10*time.Minute {
							return contract.DataOnly{}, nil
						}
						return coming, nil
					}
				}
				l := &lastFiles{big: c.big, every: 2 * time.Second, last: map[string][]hoststop.File{}}
				m := hoststop.NewMeter(&slowHub{BatchStorage: fakes.NewBatchStorage(fakes.NewStorage(powerDevice, "m", nil)), hold: pace.NewHold(time.Minute, 0)})
				m.Big = c.big.Moved
				start := time.Now()
				word, left, err := hoststop.Save(t.Context(), oneFolder{l}, m, func(contract.PowerLeft) {})
				if took := time.Since(start); err != nil || word != c.word || !slices.Equal(left.Names, c.names) || took < c.least || took > c.most {
					t.Fatalf("%s with %v after %s (%v), want %s with %v after %s to %s", word, left.Names, took, err, c.word, c.names, c.least, c.most)
				}
			})
		})
	}
}

// A look that takes long reads the disk, and that is no standstill. One of a server without big files is none.
func TestAStopWaitsForTheLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		big := &lastOnes{only: func(time.Duration) (contract.DataOnly, error) { return contract.DataOnly{}, nil }}
		big.look = func(ctx context.Context) error {
			for range 100 {
				select {
				case <-time.After(3 * time.Second):
				case <-ctx.Done():
					return ctx.Err()
				}
				big.moved.Add(1 << 30)
			}
			return nil
		}
		m := hoststop.NewMeter(&slowHub{BatchStorage: fakes.NewBatchStorage(fakes.NewStorage(powerDevice, "m", nil)), hold: pace.NewHold(time.Minute, 0)})
		m.Big = big.Moved
		word, left, err := hoststop.Save(t.Context(), oneFolder{&lastFiles{big: big, every: time.Second, last: map[string][]hoststop.File{}}}, m, nil)
		if err != nil || word != contract.OffSaved || left.Files != 0 {
			t.Fatalf("%s, %+v, %v", word, left, err)
		}
		if err := (&lastFiles{}).save(t.Context(), "spc_1"); err != nil {
			t.Fatal(err)
		}
	})
}
