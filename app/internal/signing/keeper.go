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
	Changed func(before, after contract.MachineList)
	Clock   contract.Clock
	Log     *slog.Logger

	mu          sync.Mutex
	busy, again bool

	seeing sync.Mutex
	seen   *contract.MachineList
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

func (k *Keeper) look() {
	k.seeing.Lock()
	defer k.seeing.Unlock()
	if err := k.Disk.Problem(); err != nil && !errors.Is(err, ErrNoList) && !errors.Is(err, ErrTwoLists) {
		return // a file that cannot be read is no other list
	}
	now := k.Disk.List()
	was := k.seen
	k.seen = &now
	if was != nil && k.Changed != nil && !reflect.DeepEqual(*was, now) {
		k.Changed(*was, now)
	}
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
		token, err := Token(ctx, k.Tokens, k.Disk, k.Host, k.Clock.Now().UnixMilli())
		if err == nil {
			err = k.Save(ctx, token)
		}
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
		k.Log.Warn("no token from the hub; asking again later", "error", err.Error(), "waitS", int64(wait/time.Second))
		if !k.wait(ctx, wait) {
			return false
		}
	}
	return false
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
