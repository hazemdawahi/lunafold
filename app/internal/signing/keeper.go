package signing

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Keeper keeps the list of a running program at the newest one (trust.md §3.2), and its token (§10.2).
type Keeper struct {
	Disk   *Disk
	Tokens TokenAPI
	// Host is the hub's, as its address has it.
	Host string
	// Save keeps a new token. The program uses it from then on.
	Save func(ctx context.Context, token string) error
	// Changed runs, one at a time, after the list on the disk became another one, whichever program of this machine took it.
	// before is the last one that both have: not one of this computer that was thrown away (Disk.Undone).
	Changed func(before, after contract.MachineList)
	Clock   contract.Clock
	Log     *slog.Logger

	mu          sync.Mutex
	busy, again bool

	seeing sync.Mutex
	seen   *state
	got    time.Time // of the last token
}

// Start notes the list of now: Changed tells what is different from it.
func (k *Keeper) Start() { k.look() }

// Ask gets the newest lists, and gives the hub what it has not got. It returns at once; one that comes while another one is
// under way is asked after it.
func (k *Keeper) Ask(ctx context.Context) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.busy {
		k.again = true
		return
	}
	k.busy = true
	go func() {
		for {
			if err := k.Disk.Fresh(ctx); err != nil && !errors.Is(err, ErrNoList) && ctx.Err() == nil {
				k.Log.Warn("the list of machines is as before", "error", err.Error())
			}
			k.look()
			k.mu.Lock()
			if !k.again || ctx.Err() != nil {
				k.busy = false
				k.mu.Unlock()
				return
			}
			k.again = false
			k.mu.Unlock()
		}
	}()
}

// Hand gives the hub what it has not got, also a list that another program of this computer made: again and again with a growing
// wait, since a removal must not wait for the next connection (trust.md §11.3). It ends with ctx.
func (k *Keeper) Hand(ctx context.Context) {
	const first, most = contract.ReconnectMaxMs * time.Millisecond, contract.TrustAskAgainMs * time.Millisecond
	for wait := first; k.wait(ctx, wait); {
		if !k.Disk.Unsent() {
			wait = first
			continue
		}
		k.Ask(ctx)
		wait = min(2*wait, most)
	}
}

func (k *Keeper) look() {
	k.seeing.Lock()
	defer k.seeing.Unlock()
	now, err := k.Disk.load()
	if err != nil {
		return // a file that cannot be read is no other list
	}
	was := k.seen
	k.seen = now
	if was != nil && k.Changed != nil && !reflect.DeepEqual(was.here, now.here) {
		k.Changed(was.both(now), now.here)
	}
}

// both is the newest list here that now has too. What came after it was thrown away, so no other computer changed that.
func (s *state) both(now *state) contract.MachineList {
	n := 0
	for n < min(len(s.chain), len(now.chain)) && s.chain[n].hash == now.chain[n].hash {
		n++
	}
	if n == 0 || n == len(s.chain) {
		return s.here
	}
	l := s.chain[n-1].MachineList
	l.Machines = without(l.Machines, now.kept.Dropped)
	return l
}

// Unauthorized is for a program whose token the hub refuses, or that has none: it signs for a new one, and waits and asks
// again until it has one. false: this machine is on no list, a signed list took it off, or ctx ended. Nothing that the hub
// says here takes a file, a value, a key or the token away.
func (k *Keeper) Unauthorized(ctx context.Context) bool {
	soon := time.Duration(contract.ReconnectMaxMs) * time.Millisecond
	if !k.got.IsZero() && k.Clock.Now().Sub(k.got) < soon && !k.wait(ctx, soon) {
		return false
	}
	for k.Disk.Me() != "" {
		err := Renew(ctx, k.Tokens, k.Disk, k.Host, k.Clock.Now().UnixMilli(), k.Save)
		if err == nil {
			k.Disk.refused.Store(false)
			k.got = k.Clock.Now()
			return true
		}
		wait := soon
		var e *contract.Error
		if errors.As(err, &e) && !e.Retryable {
			wait = contract.TrustAskAgainMs * time.Millisecond
			if lists := listsOf(e); len(lists) > 0 {
				had := k.Disk.List().N
				_ = k.Disk.Take(lists)
				k.look()
				if k.Disk.List().N > had {
					continue // there may be more of them, up to the one without this machine
				}
			}
			k.Disk.refused.Store(true)
		}
		// The error itself, not its words: the log then says why too, such as a name that does not resolve.
		k.Log.Warn("no token from the hub; asking again later", "error", err, "waitS", int64(wait/time.Second))
		if !k.wait(ctx, wait) {
			return false
		}
	}
	return false
}

// Wait waits as long as between two tries for a token that need not wait longer. false: ctx ended.
func (k *Keeper) Wait(ctx context.Context) bool {
	return k.wait(ctx, contract.ReconnectMaxMs*time.Millisecond)
}

func (k *Keeper) wait(ctx context.Context, d time.Duration) bool {
	t := k.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C():
		return true
	}
}

// listsOf are the lists in the answer to a machine that is on none any more.
func listsOf(e *contract.Error) (lists []contract.Signed) {
	b, err := json.Marshal(e.Details["lists"])
	if err != nil || json.Unmarshal(b, &lists) != nil {
		return nil
	}
	return lists
}
