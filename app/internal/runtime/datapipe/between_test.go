//go:build !windows

package datapipe

import (
	"bytes"
	"context"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var otherID = contract.NewID(contract.IDPrefixDevice, time.Now())

// tunnels joins two computers as the router does: whoever dials waits for the other.
type tunnels struct {
	line func(net.Conn) net.Conn // around the receiver's side; nil: nothing
	came chan net.Conn
}

func (u *tunnels) dial(ctx context.Context, peerID string) (net.Conn, error) {
	mine, theirs := net.Pipe()
	select {
	case u.came <- theirs:
	case mine = <-u.came:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if u.line != nil && peerID == otherID {
		return u.line(mine), nil
	}
	return mine, nil
}

// between runs a transfer from the other computer to the laptop. giver and taker end the two sides.
func between(t *testing.T, u *tunnels, clock contract.Clock, from, to *shelf, set contract.DataSet) (ends func() (gave, took error), giver, taker func()) {
	u.came = make(chan net.Conn)
	tr := contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()), Set: set, From: otherID, To: laptopID, Secret: newChallenge()}
	run := func(self string, s *shelf) (<-chan error, func()) {
		ctx, stop := context.WithCancel(ctxFor(t, time.Minute))
		end := make(chan error, 1)
		go func() { end <- Between{Self: self, Store: s, Dial: u.dial, Clock: clock}.Run(ctx, tr) }()
		return end, stop
	}
	gives, giver := run(otherID, from)
	takes, taker := run(laptopID, to)
	return func() (gave, took error) {
		gave, took = <-gives, <-takes
		if n := from.opened() + to.opened(); n != 0 {
			t.Errorf("%d ends of the stores stay open", n)
		}
		return gave, took
	}, giver, taker
}

// data-moves.md §5.8: the receiver starts, asks for a few pieces at a time, two batches ahead, and has it whole.
func TestBetweenTwoComputers(t *testing.T) {
	for name, v := range map[string]version{
		"a big file":       newVersion(t, "data/train.bin", 1, 61*mib+5),
		"many small files": newVersion(t, "data", 2, append(slices.Repeat([]int{700, 0, 9000}, 1000), 5*mib)...),
		"an empty one":     newVersion(t, "data/none.bin", 3, 0),
	} {
		t.Run(name, func(t *testing.T) {
			from, to := newShelf(v), newShelf()
			to.batch = 4000 // what the disk's store names is far more than a tunnel should carry at once
			var line *tap
			u := &tunnels{line: func(c net.Conn) net.Conn { line = &tap{Conn: c, cutSent: -1, cutG: -1}; return line }}
			ends, _, _ := between(t, u, contract.SystemClock, from, to, v.set)
			if gave, took := ends(); gave != nil || took != nil {
				t.Fatalf("it gave with %v and took with %v", gave, took)
			}
			to.checkWhole(t, v)
			var sums []contract.Chunk
			if _, err := contract.ReadDataManifest(bytes.NewReader(v.text), v.set, func(f contract.DataFile) error {
				sums = append(sums, f.Pieces...)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			next := int64(0)
			for r := bytes.NewReader(line.sent.Bytes()); ; {
				kind, b, err := readFrameOf(r)
				if err != nil {
					break
				}
				m := readMessageOf(t, bytes.NewReader(frameOf(kind, b)))
				if m.Type != contract.DataPipeWant || m.From == nil {
					continue
				}
				size := int64(0)
				for _, p := range sums[*m.From : *m.From+*m.Count] {
					size += p.Size
				}
				if *m.From != next || size > contract.DataRelayBatchBytes {
					t.Errorf("it asked for %d bytes from piece %d on, after %d pieces", size, *m.From, next)
				}
				next += *m.Count
			}
			if next != int64(len(sums)) {
				t.Errorf("it asked for %d of %d pieces", next, len(sums))
			}
		})
	}
}

// A cut ends both sides at once, and nobody dials again: the next transfer goes on from the last whole piece.
func TestACutBetweenTwoComputers(t *testing.T) {
	v := newVersion(t, "data/train.bin", 1, 61*mib+5)
	from, to := newShelf(v), newShelf()
	u := &tunnels{line: func(c net.Conn) net.Conn { return &tap{Conn: c, cutSent: -1, cutG: 10 * mib} }}
	cuts := 0
	for ; ; cuts++ {
		ends, _, _ := between(t, u, quickClock, from, to, v.set)
		gave, took := ends()
		if took == nil {
			break
		}
		if gave == nil || slices.Contains([]contract.ErrorCode{contract.CodeNotFound, contract.CodeConflict}, contract.CodeOf(took)) || cuts > 10 {
			t.Fatalf("after %d cuts: it gave with %v and took with %v", cuts, gave, took)
		}
	}
	to.checkWhole(t, v) // each piece came once
	if cuts < 6 {
		t.Errorf("%d cuts", cuts)
	}
}

// Whoever ends first, or both at the same moment, neither side hangs, and what came is kept.
func TestBothEndBetweenTwoComputers(t *testing.T) {
	v := newVersion(t, "data/train.bin", 1, 41*mib)
	for name, who := range map[string][2]bool{"the giver": {true, false}, "the receiver": {false, true}, "both": {true, true}} {
		t.Run(name, func(t *testing.T) {
			from, to := newShelf(v), newShelf()
			var giver, taker func()
			var ready sync.WaitGroup
			ready.Add(1)
			to.taken = func(n int) error {
				if n == 4 {
					ready.Wait()
					var both sync.WaitGroup
					for i, stop := range []func(){giver, taker} {
						if who[i] {
							both.Go(stop)
						}
					}
					both.Wait()
				}
				return nil
			}
			var ends func() (error, error)
			ends, giver, taker = between(t, &tunnels{}, contract.SystemClock, from, to, v.set)
			ready.Done()
			if gave, took := ends(); gave == nil || took == nil {
				t.Fatalf("it gave with %v and took with %v", gave, took)
			}
			to.taken = nil
			ends, _, _ = between(t, &tunnels{}, contract.SystemClock, from, to, v.set)
			if gave, took := ends(); gave != nil || took != nil {
				t.Fatalf("then it gave with %v and took with %v", gave, took)
			}
			to.checkWhole(t, v)
		})
	}
}

// The receiver waits dataPipeOpenMs for the giver, and the giver as long as the router lets it.
func TestNobodyComesBetweenTwoComputers(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 9)
	alone := func(ctx context.Context, self string) error {
		tr := contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()), Set: v.set, From: otherID, To: laptopID, Secret: newChallenge()}
		u := &tunnels{came: make(chan net.Conn)}
		return Between{Self: self, Store: newShelf(v), Dial: u.dial, Clock: quick{contract.SystemClock}}.Run(ctx, tr)
	}
	if err := alone(ctxFor(t, time.Minute), laptopID); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("the receiver: %v", err)
	}
	if err := alone(ctxFor(t, 2*time.Second), otherID); err != context.DeadlineExceeded {
		t.Errorf("the giver: %v", err)
	}
}
