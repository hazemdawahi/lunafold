// Package serverpower is a computer's part in stopping and starting the owner's servers (power.md §8.6, §10.2, §13): it
// adopts the servers that it can show to be his, runs the router's orders with the provider's own tool, each once and none
// too late, and makes start keys. Everything outside comes in through Options.
package serverpower

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wakelan"
)

// Options is what a Service needs from the daemon.
type Options struct {
	// Dir is ~/.lunafold/state, for power.json and power-orders.json.
	Dir string
	// Environ, Linked and Redact are those of machinepower.Options.
	Environ []string
	Linked  func() []string
	Redact  func(string) string
	// Reached gives the public addresses at which this computer itself reached a server of the owner's (the function
	// Reached). The router has no part in them.
	Reached func(context.Context) []netip.Addr
	// Offset is the router's time less this computer's wall clock, from the last welcome; false before the first one, and
	// then every order is too late.
	Offset func() (time.Duration, bool)
	// Send answers the router with a contract.PowerOrderResult or a contract.KeyOrderResult.
	Send func(any) error
	// Adopted gets the whole list of adopted plans on each change. It must not call the Service.
	Adopted func([]contract.PowerAdopted)
	// PutKey hands a machine's start key to the router, and KeyState asks what the router has.
	PutKey   func(ctx context.Context, machineID string, key contract.StartKeyRequest) error
	KeyState func(ctx context.Context, machineID string) (contract.StartKeyStatus, error)
	Log      *slog.Logger
	Now      func() time.Time
}

// Service is safe for concurrent use.
type Service struct {
	o      Options
	runner *machinepower.Runner
	wake   func(context.Context, contract.HostCard, time.Time) error // wakelan.Send
	atHome func(contract.HostCard) wakelan.Where                     // wakelan.Same
	kick   chan struct{}
	// askEvery and askFor: how often and how long the router is asked for a key whose answer was lost.
	askEvery, askFor time.Duration

	mu      sync.Mutex
	servers []contract.PowerServer // the last machine.plans; nil before the first one
	jobs    map[*job]struct{}
	sleptAt time.Time
	gates   map[string]chan struct{}

	bookMu sync.Mutex // guards power-orders.json and active
	active map[string]bool

	looked map[string]look // by the plan's hash, or the id of a removed machine; only Run uses it

	toldMu sync.Mutex
	told   []contract.PowerAdopted
}

// New makes a Service; Run has to go for it to look for servers by itself.
func New(o Options) *Service {
	s := &Service{
		o: o, wake: wakelan.Send, atHome: wakelan.Same, kick: make(chan struct{}, 1),
		// The router checks a new key with a few calls to the provider before it stores it.
		askEvery: contract.StartKeyRetryMs * time.Millisecond, askFor: contract.PowerCommandTimeoutMs * time.Millisecond,
		jobs: map[*job]struct{}{}, gates: map[string]chan struct{}{}, active: map[string]bool{}, looked: map[string]look{},
	}
	s.runner = machinepower.New(machinepower.Options{
		File: s.planFile(), Environ: o.Environ, Linked: o.Linked, Redact: o.Redact, Log: o.Log, Now: o.Now,
		Wake: func(ctx context.Context, card contract.HostCard, notAfter time.Time) error {
			err := s.wake(ctx, card, notAfter)
			if err != nil && ctx.Err() != nil {
				return contract.PowerError{Class: contract.PowerTimeout}
			}
			return err
		},
		SeenAtHome: func(card contract.HostCard) bool { return s.atHome(card) == wakelan.Yes },
	})
	s.told = s.Adopted()
	return s
}

func (s *Service) planFile() string { return filepath.Join(s.o.Dir, "power.json") }

// Run looks in the background for the servers that this computer has not adopted, and takes the tags of removed ones off.
// It returns at ctx's end, after it ended what still ran.
func (s *Service) Run(ctx context.Context) {
	for {
		s.update()
		again := time.NewTimer(s.lookForAll(ctx))
		select {
		case <-again.C:
		case <-s.kick:
		case <-ctx.Done():
			end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*contract.PowerKillGraceMs*time.Millisecond)
			defer cancel()
			s.BeforeSleep(end)
			return
		}
		again.Stop()
	}
}

// Servers takes the router's list of all servers with a plan (machine.plans). A server that is not in it stays adopted
// here. removed are the machines that this computer adopted and that the owner removed: from now on nothing runs for them,
// and their tags come off (power.md §13).
func (s *Service) Servers(list []contract.PowerServer, removed []string) {
	valid := []contract.PowerServer{}
	for _, p := range list {
		if err := p.Plan.Check(); err != nil {
			s.o.Log.Warn("a server's plan is not valid", "err", err)
			continue
		}
		valid = append(valid, p)
	}
	s.mu.Lock()
	s.servers = valid
	s.mu.Unlock()
	known := s.runner.Known()
	for _, id := range removed {
		if _, ok := known[id]; !ok {
			continue
		}
		if err := s.runner.Forget(id); err != nil {
			s.o.Log.Error("a removed server is not forgotten", "machineId", id, "err", err)
		}
	}
	s.tell()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *Service) list() []contract.PowerServer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.servers
}

// update takes over what changed about the adopted servers while they stayed the same ones.
func (s *Service) update() {
	kept := s.plans()
	for _, p := range s.list() {
		if old, ok := kept[p.Plan.MachineID]; ok && old.Plan.Hash() == p.Plan.Hash() && !reflect.DeepEqual(old.Plan, p.Plan) {
			if err := s.runner.Update(p.Plan); err != nil {
				s.o.Log.Warn("a server's new facts are not kept", "machineId", p.Plan.MachineID, "err", err)
			}
		}
	}
}

// Order runs one order of the router's (machine.power) and answers it with Send.
func (s *Service) Order(o contract.PowerOrder) {
	s.once(o.OrderID, func(ctx context.Context, err error) record {
		var res contract.PowerResult
		var until time.Time
		if err == nil {
			until, err = s.mayBegin(ctx, o.NotAfter)
		}
		if err == nil {
			s.update() // the facts that came before this order
			var release func()
			if release, err = s.hold(ctx, o.MachineID); err == nil {
				res = s.runner.Do(ctx, machinepower.Order{
					MachineID: o.MachineID, Action: o.Action, PlanHash: o.PlanHash, EraseOK: o.EraseOK, NotAfter: until,
				})
				release()
			}
		}
		if err != nil {
			e := powerError(err)
			s.o.Log.Info("an order for a server did not run", "machineId", o.MachineID, "action", o.Action, "class", e.Class)
			res = contract.PowerResult{
				MachineID: o.MachineID, Action: o.Action, Class: e.Class, State: contract.ServerUnknown, Message: e.Message,
				At: s.o.Now().UnixMilli(),
			}
		}
		return record{Power: &contract.PowerOrderResult{OrderID: o.OrderID, Result: res}}
	})
}

// mayBegin turns an order's end, which is by the router's clock, into this computer's time. An error says that the order
// comes too late.
func (s *Service) mayBegin(ctx context.Context, notAfter int64) (time.Time, error) {
	offset, ok := s.o.Offset()
	until := time.UnixMilli(notAfter).Add(-offset)
	switch {
	case ctx.Err() != nil:
		return until, contract.PowerError{Class: contract.PowerTimeout, Message: "the computer goes to sleep"}
	case !ok || !s.o.Now().Round(0).Before(until): // Round drops the clock that stands still in a sleep
		return until, contract.PowerError{Class: contract.PowerTimeout, Message: "the order came too late"}
	}
	return until, nil
}

// job is something that may run a tool, so it has to end before this computer sleeps.
type job struct {
	cancel context.CancelFunc
	ended  chan struct{}
}

// begin registers a job; its context has ended already while the computer goes to sleep. The caller calls done.
func (s *Service) begin(parent context.Context) (ctx context.Context, done func()) {
	ctx, cancel := context.WithCancel(parent)
	j := &job{cancel, make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Nobody says when a sleep was called off, so this ends with the time that the system leaves for one.
	if d := s.o.Now().Round(0).Sub(s.sleptAt); d >= 0 && d < contract.SleepFlushBudgetMs*time.Millisecond {
		cancel()
	}
	s.jobs[j] = struct{}{}
	return ctx, func() {
		cancel()
		s.mu.Lock()
		delete(s.jobs, j)
		s.mu.Unlock()
		close(j.ended)
	}
}

// BeforeSleep ends every tool that runs and drops what has not begun, so that nothing goes out when the lid opens hours
// later (power.md §5.3, rule 10). It returns when the last answer was given to Send, or at ctx's end.
func (s *Service) BeforeSleep(ctx context.Context) {
	s.mu.Lock()
	s.sleptAt = s.o.Now().Round(0)
	var ended []chan struct{}
	for j := range s.jobs {
		j.cancel()
		ended = append(ended, j.ended)
	}
	s.mu.Unlock()
	for _, e := range ended {
		select {
		case <-e:
		case <-ctx.Done():
			return
		}
	}
}

// hold waits until nothing else runs for what key names: one command at a time per machine, those for a start key too.
func (s *Service) hold(ctx context.Context, key string) (release func(), err error) {
	s.mu.Lock()
	gate := s.gates[key]
	if gate == nil {
		gate = make(chan struct{}, 1)
		s.gates[key] = gate
	}
	s.mu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, contract.PowerError{Class: contract.PowerTimeout}
	}
}

// powerError is any error as the contract's, PowerOK for none. Words of an error that is not one stay here.
func powerError(err error) contract.PowerError {
	if err == nil {
		return contract.PowerError{Class: contract.PowerOK}
	}
	if e, ok := errors.AsType[contract.PowerError](err); ok {
		return e
	}
	return contract.PowerError{Class: contract.PowerFailed}
}
