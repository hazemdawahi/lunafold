package agentstate

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// What goes up from here cannot wait (state.md §2.5): sessions, memory, and changes to a setup that the router has. Only
// the first copy of the setup can, as the first copy of a project does.

type canWaitKey struct{}

// canWait reports whether the uploads of ctx are of the setup's first copy.
func canWait(ctx context.Context) bool { return ctx.Value(canWaitKey{}) != nil }

// setupWait is what the config class of a laptop knows of its first copy; waits is under Sync.mu.
type setupWait struct {
	hold  *pace.Hold // the device's, which its first copies of projects have too
	waits *contract.SyncWaiting
	seen  int64     // the room when the router refused it
	asked time.Time // and when that was
	// budget is the router's storageBudgetBytes at the refusal: the owner, or a new storage, that changes it ends the wait.
	budget int64
	lacks  int64 // the bytes that the router lacked then
}

func newSetupWait(st contract.Storage) setupWait { return setupWait{hold: lfsync.HoldOf(st)} }

// daySpread is this device's own part of uploadHoldSpreadMs.
func daySpread() time.Duration { return rand.N(contract.UploadHoldSpreadMs * time.Millisecond) }

// roomFor is what uploads that can wait may still store, as the router told last.
func (s *Sync) roomFor() (int64, bool) { return s.room(false) }

// room is what uploads that can wait may still store, or those that cannot (now).
func (s *Sync) room(now bool) (int64, bool) {
	if t, ok := s.deps.Storage.(contract.RoomTeller); ok {
		return t.Room(now)
	}
	return 0, false
}

// setupDue reports whether the config class may go: a first copy that was refused waits for the end of the hold, or for
// more room. A router that tells no room is asked again after uploadHoldRetryMs, whoever else asks it.
func (s *Sync) setupDue() bool {
	now := s.clock.Now()
	if s.setup.waits == nil || !s.st.FirstSetup || s.setup.hold.Ready(now) {
		return true
	}
	if s.setup.hold.Reason() == pace.ReasonDay {
		return false
	}
	if s.lastWelcome().Settings.StorageBudgetBytes != s.setup.budget {
		return true
	}
	free, known := s.roomFor()
	return known && free > s.setup.seen || !known && now.Sub(s.setup.asked) >= contract.UploadHoldRetryMs*time.Millisecond
}

// setupContext marks a pass over the config class whose uploads can wait: the router has no setup of this laptop yet.
// A first copy that was cut goes on as one.
func (s *Sync) setupContext(ctx context.Context) context.Context {
	if !s.st.FirstSetup {
		for lp, r := range s.st.Files {
			if r.Version > 0 && configPath(lp) {
				return ctx
			}
		}
		s.st.FirstSetup = true
	}
	return context.WithValue(ctx, canWaitKey{}, true)
}

// setupHeld is the refusal of a day that is used up, when another part of this device heard it: nobody asks again.
func (s *Sync) setupHeld(ctx context.Context) error {
	now := s.clock.Now()
	if h := s.setup.hold; !canWait(ctx) || h.Ready(now) || h.Reason() != pace.ReasonDay {
		return nil
	}
	err := contract.NewError(contract.CodePlatformQuotaExceeded, "the router's free day is used up")
	err.RetryAfterMs = s.setup.hold.Next().Sub(now).Milliseconds()
	return err
}

// endSetup ends a pass of the setup's first copy with puts. A refusal for the room or the day is no error: the setup
// waits, and the status says so.
func (s *Sync) endSetup(ctx context.Context, puts []put, err error) error {
	if !canWait(ctx) {
		return err
	}
	var w *contract.SyncWaiting
	day := contract.IsCode(err, contract.CodePlatformQuotaExceeded)
	if err == nil {
		s.st.FirstSetup = false
	} else if day || contract.IsRouterFull(err) {
		now, reason, until := s.clock.Now(), pace.ReasonRoom, time.Time{}
		w = &contract.SyncWaiting{For: contract.WaitForRoom}
		var ce *contract.Error
		if day && errors.As(err, &ce) {
			reason, until = pace.ReasonDay, now.Add(time.Duration(ce.RetryAfterMs)*time.Millisecond)
			ms := until.UnixMilli()
			w.For, w.Until = contract.WaitForDay, &ms
		}
		for _, p := range puts {
			if p.content != nil {
				w.Files++
				for _, c := range p.content.chunks {
					w.Bytes += c.Size
				}
			}
		}
		if s.setup.hold.Ready(now) || reason == pace.ReasonRoom {
			s.setup.hold.Refused(reason, now, until)
		}
		s.setup.seen, _ = s.roomFor()
		s.setup.asked, s.setup.budget = now, s.lastWelcome().Settings.StorageBudgetBytes
		err = nil
	}
	s.mu.Lock()
	s.setup.waits = w
	s.mu.Unlock()
	return err
}

// askRoom asks the router for one of the contents srcs of a setup that it refused before: every answer of a router that
// tells its room has it, and all of them are asked for only when they may fit.
func (s *Sync) askRoom(ctx context.Context, srcs map[string]contract.BlobSource) error {
	if _, told := s.roomFor(); !told || !canWait(ctx) || s.setup.lacks == 0 || len(srcs) < 2 {
		return nil
	}
	var all int64
	var one string
	for h, b := range srcs {
		all, one = all+b.Size+contract.BlobOverheadBytes, h
	}
	if _, err := s.deps.Storage.MissingBlobs(ctx, []string{one}); err != nil {
		return err
	}
	return s.fits(ctx, min(all, s.setup.lacks))
}

// fits is the refusal of a router with too little room for the bytes of an upload that can wait: a setup goes up whole
// or waits whole. With no room known the router itself decides.
func (s *Sync) fits(ctx context.Context, bytes int64) error {
	free, known := s.roomFor()
	if !canWait(ctx) || !known || bytes <= max(free, 0) {
		return nil
	}
	return contract.NewError(contract.CodeInsufficientStorage, "the router has no room for the setup").
		WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
}
