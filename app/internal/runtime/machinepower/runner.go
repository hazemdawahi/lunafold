// Package machinepower stops and starts an own machine with its provider's own tool on this computer (power.md §5). The
// owner's sign-in in that tool does the work: Lunafold builds every argument list itself, from a plan that this
// computer keeps, and lets nothing out but a class and a few of the tool's words.
package machinepower

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Options is what a Runner needs from the daemon.
type Options struct {
	// File holds the adopted plans: state/power.json (config.md §1). Only the daemon writes it.
	File string
	// Environ is the daemon's own environment. A tool gets a few names of it.
	Environ []string
	// Linked are the linked folders. Other machines write there, so no tool in them runs; asked at every run.
	Linked func() []string
	// Wake starts a server at home (wakelan.Send), and SeenAtHome says that this computer is on that server's own network
	// for sure (wakelan.Same: Yes).
	Wake       func(ctx context.Context, card contract.HostCard, notAfter time.Time) error
	SeenAtHome func(contract.HostCard) bool
	// Redact takes the secrets out of a text (agentstate.RedactText).
	Redact func(string) string
	Log    *slog.Logger
	Now    func() time.Time
}

// Runner runs the commands of this computer's machines, one at a time per machine. Its errors are contract.PowerErrors.
type Runner struct {
	o                              Options
	readLimit, commandLimit, grace time.Duration // powerReadTimeoutMs, powerCommandTimeoutMs, powerKillGraceMs

	mu    sync.Mutex // guards the file and gates
	gates map[string]chan struct{}
}

// New makes a Runner; it reads nothing yet.
func New(o Options) *Runner {
	return &Runner{
		o: o, gates: map[string]chan struct{}{}, readLimit: contract.PowerReadTimeoutMs * time.Millisecond,
		commandLimit: contract.PowerCommandTimeoutMs * time.Millisecond, grace: contract.PowerKillGraceMs * time.Millisecond,
	}
}

// SignIn is a provider's tool and the name of a sign-in in it, "" for the tool's default. At home both are empty.
type SignIn struct {
	Tool string `json:"tool,omitempty"` // an absolute path
	Name string `json:"signIn,omitempty"`
}

// Find looks for the sign-in that sees the plan's server: the tool's default first, then each name that the tool lists
// (power.md §5.2). Nobody is asked for it.
func (r *Runner) Find(ctx context.Context, p contract.PowerPlan) (SignIn, View, error) {
	if err := p.Check(); err != nil {
		return SignIn{}, View{}, contract.PowerError{Class: contract.PowerFailed, Message: err.Error()}
	}
	if p.Provider == contract.HostHome {
		return SignIn{}, View{State: contract.ServerUnknown}, nil
	}
	tool, err := r.look(p.Provider)
	if err != nil {
		return SignIn{}, View{}, err
	}
	return r.search(ctx, p, tool)
}

// signIns are the tool's default sign-in and then, when nobody has enough yet, each name that it lists: at most
// powerSignInsMax in all.
func (r *Runner) signIns(ctx context.Context, p contract.PowerPlan, tool string) iter.Seq[SignIn] {
	return func(yield func(SignIn) bool) {
		if !yield(SignIn{Tool: tool}) || signInOption[p.Provider] == "" {
			return
		}
		list, _ := r.run(ctx, p.Provider, listSignIns, tool, arguments(p, "", listSignIns))
		names := signInNames(list)
		for _, name := range names[:min(len(names), contract.PowerSignInsMax-1)] {
			if !yield(SignIn{tool, name}) {
				return
			}
		}
	}
}

// telling are the errors that another sign-in may not have, the one that helps the owner most first.
var telling = []contract.PowerClass{
	contract.PowerNotSignedIn, contract.PowerNotAllowed, contract.PowerNotFound, contract.PowerFailed,
}

// search gives the first sign-in of a tool that sees the plan's server, else the most telling error.
func (r *Runner) search(ctx context.Context, p contract.PowerPlan, tool string) (SignIn, View, error) {
	best, most := len(telling), error(nil)
	for s := range r.signIns(ctx, p, tool) {
		v, err := r.read(ctx, p, s)
		if err == nil {
			return s, v, nil
		}
		i := slices.Index(telling, classOf(err))
		if i < 0 && s.Name == "" {
			return SignIn{}, View{}, err // every other one would have the same trouble
		}
		if i >= 0 && i < best {
			best, most = i, err
		}
	}
	return SignIn{}, View{}, most
}

// Proof is what shows that a plan's server is the one that the owner means (power.md §5.1). The plan's ids come from the
// server itself, and one that somebody took over, or that was made from an image, can name another server of his.
type Proof struct {
	// Seen are the public addresses at which this computer itself reached it. The one that it connects to the router from
	// is none: only the router says that one.
	Seen []netip.Addr
	// Name is the server's name at the provider (View.Name), once the owner said that it is this one.
	Name string
	// Gone is the machine whose tag the server still carries (View.Tag), once that machine is gone.
	Gone string
}

// Adopt tags the plan's server as this machine's, reads the tag back and keeps the plan. From then on Do runs commands
// for it. The tag of this very machine is a proof too, from another computer of the owner's, unless it was made for another
// server, whose copy this one is (copiesTags), or this computer keeps another plan for the machine. Without a proof nothing
// is changed: PowerNotAdopted has the server's name in its words, to ask the owner about, and PowerNotTagged the machine
// that it belongs to. At home this computer has to be on the server's own network, since a rented server can look like one
// at home.
func (r *Runner) Adopt(ctx context.Context, p contract.PowerPlan, s SignIn, proof Proof) error {
	if err := p.Check(); err != nil {
		return contract.PowerError{Class: contract.PowerFailed, Message: err.Error()}
	}
	release, err := r.hold(ctx, p.MachineID)
	if err != nil {
		return err
	}
	defer release()
	if slices.Contains(r.Forgotten(), p.MachineID) {
		return contract.PowerError{Class: contract.PowerNotAdopted, Message: "the owner removed this machine"}
	}
	keep := func() error {
		return r.change(func(machines map[string]entry) { machines[p.MachineID] = entry{Plan: p, SignIn: s} })
	}
	if p.Provider == contract.HostHome {
		if !r.o.SeenAtHome(*p.Card) {
			return contract.PowerError{Class: contract.PowerUnreachable, Message: "this computer is not on the server's own network, as far as it can tell"}
		}
		return keep()
	}
	v, err := r.read(ctx, p, s)
	kept := r.Known()[p.MachineID]
	tagged := v.Tag == p.MachineID && (kept == "" || kept == p.Hash()) &&
		(v.Server == p.ServerTag() || !slices.Contains(copiesTags, p.Provider))
	switch {
	case err != nil:
		return err
	case v.Tag != "" && v.Tag != p.MachineID && v.Tag != proof.Gone:
		return contract.PowerError{Class: contract.PowerNotTagged, Message: "the server belongs to the machine " + v.Tag}
	case !tagged && !SameServer(v, proof.Seen) && v.Name != proof.Name:
		return contract.PowerError{Class: contract.PowerNotAdopted, Message: "nothing shows that " + v.Name + " is this server"}
	}
	tag := func(s SignIn) error {
		_, err := r.run(ctx, p.Provider, tagServer, s.Tool, arguments(p, s.Name, tagServer))
		return err
	}
	if err = tag(s); classOf(err) == contract.PowerNotAllowed {
		// The first sign-in that sees the server may only look: another one of the owner's may do more.
		for other := range r.signIns(ctx, p, s.Tool) {
			if other != s && tag(other) == nil {
				s, err = other, nil
				break
			}
		}
	}
	if err != nil {
		return err
	}
	// A provider may show a new tag only a moment later: it is read until it is there, for the time of one read.
	ctx, end := context.WithTimeout(ctx, r.readLimit)
	defer end()
	for {
		v, err := r.read(ctx, p, s)
		switch {
		case err == nil && v.Tag == p.MachineID:
			return keep()
		case ctx.Err() != nil:
			return contract.PowerError{Class: contract.PowerNotTagged}
		case err != nil:
			return err
		}
	}
}

// Order is one thing to do with one machine's server.
type Order struct {
	MachineID string
	Action    contract.PowerAction
	// PlanHash names the server that whoever asks has in mind (contract.PowerPlan.Hash).
	PlanHash string
	// EraseOK is the owner's yes to a stop that erases local disks.
	EraseOK bool
	// NotAfter is when a start or a stop comes too late, by the wall clock. A computer can go to sleep in the middle of
	// one: every other clock of this program stands still then, and so do its time limits. A zero time is too late.
	NotAfter time.Time
}

// Do reads, starts or stops one machine. It runs only for a plan that this computer adopted and that the order names, so
// that nothing from the router changes what runs here, and only while the server carries the machine's tag.
func (r *Runner) Do(ctx context.Context, o Order) contract.PowerResult {
	state, err := r.do(ctx, o)
	res := contract.PowerResult{MachineID: o.MachineID, Action: o.Action, Class: classOf(err), State: state, At: r.o.Now().UnixMilli()}
	if failed, ok := errors.AsType[contract.PowerError](err); ok {
		res.Message = failed.Message
	}
	r.o.Log.Info("power of a machine", "machineId", o.MachineID, "action", o.Action, "class", res.Class, "state", state)
	return res
}

func (r *Runner) do(ctx context.Context, o Order) (contract.ServerState, error) {
	const unknown = contract.ServerUnknown
	if _, err := r.adopted(o.MachineID, o.PlanHash); err != nil {
		return unknown, err
	}
	release, err := r.hold(ctx, o.MachineID)
	if err != nil {
		return unknown, err
	}
	defer release()
	e, err := r.adopted(o.MachineID, o.PlanHash) // again: it may have changed while another command ran
	rules, runs := settled[o.Action]
	stop := o.Action == contract.PowerStop
	// Round drops the clock that stands still in a sleep.
	late := func() bool { return runs && !r.o.Now().Round(0).Before(o.NotAfter) }
	tooLate := contract.PowerError{Class: contract.PowerTimeout, Message: "the order came too late"}
	switch {
	case err != nil:
		return unknown, err
	case !runs && o.Action != contract.PowerRead: // an action of a later version
		return unknown, contract.PowerError{Class: contract.PowerNoWay}
	case late():
		return unknown, tooLate
	case e.Plan.Provider == contract.HostHome:
		return unknown, r.home(ctx, e.Plan, o)
	case stop && e.Plan.LocalDisks != contract.LocalDisksNo && !o.EraseOK:
		return unknown, contract.PowerError{Class: contract.PowerWouldErase}
	}
	s, v, err := r.see(ctx, e)
	if err != nil {
		return unknown, err
	}
	class, ends := rules[v.State]
	switch {
	case v.Tag != o.MachineID && v.State != contract.ServerGone:
		return v.State, contract.PowerError{Class: contract.PowerNotTagged}
	case ends && !(v.State == contract.ServerStopped && slices.Contains(stopsAgain, e.Plan.Provider)):
		return v.State, contract.PowerError{Class: class}
	case !runs:
		return v.State, nil
	case stop && v.Grouped:
		return v.State, contract.PowerError{Class: contract.PowerNoWay, Message: "its group at the provider would replace it"}
	case stop && v.Size != e.Plan.Size && !o.EraseOK: // the new size can have brought local disks
		return v.State, contract.PowerError{Class: contract.PowerWouldErase}
	case late():
		return unknown, tooLate
	}
	args := arguments(e.Plan, s.Name, o.Action)
	if stop && o.EraseOK && e.Plan.Provider == contract.HostGCP {
		args = append(args, "--discard-local-ssd=true") // Google asks for this word itself
	}
	_, err = r.run(ctx, e.Plan.Provider, o.Action, s.Tool, args)
	switch class := classOf(err); {
	case class == contract.PowerTimeout, class == contract.PowerUnreachable:
		return unknown, err // the order may have reached the provider
	case err != nil:
		return v.State, err
	case o.Action == contract.PowerStart:
		return contract.ServerStarting, nil
	case v.State == contract.ServerStopped:
		return v.State, contract.PowerError{Class: contract.PowerAlready}
	}
	return contract.ServerStopping, nil
}

// home is a machine without a provider: a packet starts it, and only the helper on the server stops it (power.md §7).
func (r *Runner) home(ctx context.Context, p contract.PowerPlan, o Order) error {
	switch o.Action {
	case contract.PowerStart:
		return r.o.Wake(ctx, *p.Card, o.NotAfter)
	case contract.PowerStop:
		return contract.PowerError{Class: contract.PowerNoWay}
	}
	return nil
}

// see reads the server with the tool and the sign-in that saw it at the adoption. Both can have changed: the tool may
// lie in another folder since it was installed again, and the owner may have switched its default sign-in to another
// account. Then they are looked for again, by the same rules, and kept.
func (r *Runner) see(ctx context.Context, e entry) (s SignIn, v View, err error) {
	s = e.SignIn
	if _, err = r.program(s.Tool); err != nil {
		if s.Tool, err = r.look(e.Plan.Provider); err != nil {
			return s, v, err
		}
	}
	if s.Name == "" {
		s, v, err = r.search(ctx, e.Plan, s.Tool)
	} else {
		v, err = r.read(ctx, e.Plan, s)
	}
	if err == nil && s != e.SignIn {
		_ = r.change(func(machines map[string]entry) { // not kept: found again the next time
			if kept, ok := machines[e.Plan.MachineID]; ok {
				kept.SignIn = s
				machines[e.Plan.MachineID] = kept
			}
		})
	}
	return s, v, err
}

func (r *Runner) read(ctx context.Context, p contract.PowerPlan, s SignIn) (View, error) {
	out, err := r.run(ctx, p.Provider, contract.PowerRead, s.Tool, arguments(p, s.Name, contract.PowerRead))
	if err != nil {
		return View{}, err
	}
	return parse(p, out)
}

// Tool is the provider's tool with one sign-in, for making a start key (startkey.Make): it runs the arguments it is
// given and returns what the tool printed, which can hold the new secret.
func (r *Runner) Tool(p contract.PowerPlan, s SignIn) func(ctx context.Context, args ...string) ([]byte, error) {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		if s.Name != "" {
			args = append(slices.Clone(args), signInOption[p.Provider], s.Name)
		}
		return r.run(ctx, p.Provider, makeKey, s.Tool, args)
	}
}

// hold waits until no other command runs for the machine; release lets the next one go.
func (r *Runner) hold(ctx context.Context, machineID string) (release func(), err error) {
	r.mu.Lock()
	gate := r.gates[machineID]
	if gate == nil {
		gate = make(chan struct{}, 1)
		r.gates[machineID] = gate
	}
	r.mu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, contract.PowerError{Class: contract.PowerTimeout}
	}
}

// classOf is the class of an error of this package, PowerOK for none.
func classOf(err error) contract.PowerClass {
	if err == nil {
		return contract.PowerOK
	}
	if failed, ok := errors.AsType[contract.PowerError](err); ok {
		return failed.Class
	}
	return contract.PowerFailed
}
