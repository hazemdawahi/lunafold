package hoststop

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"
)

// Options are what a Stopper works with.
type Options struct {
	Folders Folders
	Meter   *Meter
	// ControlDir is the helper's folder (hosthelper.Dir).
	ControlDir string
	// Offset is the router's clock less this one, from welcome.serverTime; false: not known yet, and nothing goes off.
	Offset func() (time.Duration, bool)
	// Tell sends device.poweroff_state. It must not wait for the router, and not call the Stopper.
	Tell func(contract.OffState)
	// Drain ends the sessions, so that no agent writes any more, and returns when they have ended or when ctx ends. The
	// router waited for their replies before it orders to save. Once ctx has ended it begins nothing.
	Drain func(ctx context.Context)
	// Resume takes work again, once a stop is taken back, also while Drain runs under a ctx that has ended. It must not call
	// the Stopper.
	Resume func()
	// Programs are what the end of this server would end, and what the end of its sessions does.
	Programs func() []contract.PowerProgram
	Log      *slog.Logger
}

// Stopper does the steps of a stop that the router orders (power.md §10.3), one at a time. It keeps nothing on the disk:
// after a new start of the runner nothing is saved, so nothing goes off.
type Stopper struct {
	o Options

	mu           sync.Mutex
	run          *run      // the last step
	saved        string    // the order that this process said "saved" for
	savedAt      time.Time // and when
	known        bool      // Allow was called
	off, restart bool
}

// run is one step of an order.
type run struct {
	order  contract.OffOrder
	said   *contract.OffState // the last thing told
	ended  bool
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns a Stopper that may neither power the host off nor restart it until Allow says so.
func New(o Options) *Stopper {
	o.Log = cmp.Or(o.Log, slog.New(slog.DiscardHandler))
	return &Stopper{o: o}
}

// Allow takes what this start found out about the host (Facts). The helper decides by its own copy too.
func (s *Stopper) Allow(r contract.PowerReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.known, s.off, s.restart = true, r.Off, r.Restart
}

// allows is whether the host lets this server do verb. known is false while this start still finds that out.
func (s *Stopper) allows(verb string) (yes, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if verb == "restart" {
		return s.restart, s.known
	}
	return s.off, s.known
}

// Order takes one step and returns at once. The same step again only tells its state again.
func (s *Stopper) Order(o contract.OffOrder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.run
	if old != nil && old.order.OrderID == o.OrderID && old.covers(o) {
		if old.said != nil {
			s.o.Tell(*old.said)
		}
		return
	}
	if o.Step == contract.OffBack && old != nil && old.order.OrderID > o.OrderID && old.order.Step != contract.OffBack {
		return // it takes back an older stop, and this is a new one: an order id has its time in it
	}
	if o.Step == contract.OffBack || o.Step == contract.OffSave {
		s.saved = ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{order: o, cancel: cancel, done: make(chan struct{})}
	s.run = r
	if old != nil {
		old.cancel()
	}
	if o.Step == contract.OffBack {
		// At once: the router's first grants come right behind this order, and Drain may have a while to go.
		s.o.Resume()
	}
	go func() {
		defer close(r.done)
		defer cancel()
		if old != nil {
			<-old.done
		}
		switch o.Step {
		case contract.OffSave:
			s.save(ctx, r)
		case contract.OffOff:
			s.ask(ctx, r, "poweroff")
		case contract.OffRestart:
			s.ask(ctx, r, "restart")
		}
		s.mu.Lock()
		r.ended = true
		s.mu.Unlock()
	}()
}

// Close ends the step that runs, for the end of the runner: nothing is asked of the helper any more, and no work is taken.
func (s *Stopper) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = ""
	if s.run != nil {
		s.run.cancel()
	}
}

// covers reports whether r is the step that o asks for. A "save" that comes late never takes back a host that goes down.
func (r *run) covers(o contract.OffOrder) bool {
	if r.order.Step == o.Step {
		return r.order.LeftOK == o.LeftOK && r.order.EndPrograms == o.EndPrograms
	}
	going := r.order.Step == contract.OffOff || r.order.Step == contract.OffRestart
	return o.Step == contract.OffSave && going &&
		(!r.ended || r.said != nil && (r.said.State == contract.OffGoing || r.said.State == contract.OffRestarting))
}

// say tells the state of a step. "saved" opens the way to "off" for its order.
func (s *Stopper) say(ctx context.Context, r *run, st contract.OffState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	goes := st.State == contract.OffGoing || st.State == contract.OffRestarting
	if ctx.Err() != nil && !goes { // taken back
		return
	}
	st.OrderID, st.Step = r.order.OrderID, r.order.Step
	if st.State == contract.OffSaved && s.run == r {
		s.saved, s.savedAt = st.OrderID, time.Now()
	}
	if st.State != contract.OffSaving {
		s.o.Log.Info("a step of a stop", "order", st.OrderID, "step", string(st.Step), "state", string(st.State), "reasons", strings.Join(st.Reasons, " "))
	}
	r.said = &st
	s.o.Tell(st)
}

// save ends nothing before the owner agreed to the end of what an agent left running: the end of its session can end that.
func (s *Stopper) save(ctx context.Context, r *run) {
	if programs := s.o.Programs(); len(programs) > 0 && !r.order.EndPrograms {
		s.say(ctx, r, contract.OffState{State: contract.OffBusy, Programs: programs})
		return
	}
	// A session sends its files before it ends, so what is left is told from here on.
	quiet := report(s.o.Folders, func(left contract.PowerLeft) {
		s.say(ctx, r, contract.OffState{State: contract.OffSaving, Left: &left})
	})
	dctx, cancel := context.WithTimeout(ctx, contract.RevokeDeadlineMs*time.Millisecond)
	s.o.Drain(dctx)
	cancel()
	word, left, err := s.saveAll(ctx)
	quiet()
	if err != nil {
		return
	}
	st := contract.OffState{State: word}
	if left.Files > 0 {
		st.Left = &left
		if ok := r.order.LeftOK; ok == contract.LeftAny || ok == left.Digest {
			st.State = contract.OffSaved
		}
	}
	if st.State == contract.OffSaved {
		st.Programs = s.o.Programs()
	}
	s.say(ctx, r, st)
}

// saveAll saves until the router has everything or refuses the rest. One that is away may be back in a moment: it gives up
// on this stop after the same time.
func (s *Stopper) saveAll(ctx context.Context) (contract.OffWord, contract.PowerLeft, error) {
	var away time.Time
	for {
		word, left, err := Save(ctx, s.o.Folders, s.o.Meter, nil)
		if err != nil || word != Gone {
			return word, left, err
		}
		if away.IsZero() {
			away = time.Now()
		}
		if time.Since(away) >= contract.PowerOffWaitMs*time.Millisecond {
			return contract.OffStalled, left, nil
		}
	}
}

// ask has the helper power the host off, or restart it. When it said yes the system ends this container like any other.
func (s *Stopper) ask(ctx context.Context, r *run, verb string) {
	s.mu.Lock()
	saved, savedAt := s.saved == r.order.OrderID, s.savedAt
	s.mu.Unlock()
	tell := func(word contract.OffWord, reasons ...string) {
		s.say(ctx, r, contract.OffState{State: word, Reasons: reasons})
	}
	when := "any"
	if r.order.Idle {
		when = "idle"
	}
	for {
		if ctx.Err() != nil {
			return
		}
		yes, known := s.allows(verb)
		if saved && known && !yes {
			tell(contract.OffRefused)
			return
		}
		if !saved || time.Since(savedAt) > saveStall { // since then a program can have written something new
			tell(contract.OffNotSaved)
			return
		}
		offset, clock := s.o.Offset()
		if !clock || r.order.NotAfter == nil || time.Now().Add(offset).UnixMilli() > *r.order.NotAfter {
			tell(contract.OffLate)
			return
		}
		if !known {
			pause(ctx, 100*time.Millisecond)
			continue
		}
		a, err := hosthelper.Ask(ctx, s.o.ControlDir, verb, when)
		switch {
		case errors.Is(err, hosthelper.ErrNoHelper):
			s.o.Log.Warn("the helper on the host did not answer", "error", err.Error())
			tell(contract.OffNoHelper)
			return
		case err != nil:
			return // taken back
		case a.Word != string(contract.OffBusy):
			tell(contract.OffWord(a.Word)) // off, restarting or refused
			return
		case slices.ContainsFunc(a.Reasons, func(w string) bool { return w != "shutdown_lock" }):
			tell(contract.OffBusy, a.Reasons...)
			return
		}
		// Packages are being installed. That ends, so it is no answer yet: the router would take it for one.
		pause(ctx, contract.PowerLockRetryMs*time.Millisecond)
	}
}
