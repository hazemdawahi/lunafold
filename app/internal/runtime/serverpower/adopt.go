package serverpower

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower"
)

// adopted is a machine's entry in power.json, which only machinepower writes.
type adopted struct {
	Plan contract.PowerPlan `json:"plan"`
	machinepower.SignIn
	Forgotten bool `json:"forgotten"`
}

// plans are the machines that this computer adopted and that the owner did not remove.
func (s *Service) plans() map[string]adopted {
	out := map[string]adopted{}
	raw, err := os.ReadFile(s.planFile())
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.o.Log.Warn("the file of adopted machines is not readable", "err", err)
		return nil
	}
	maps.DeleteFunc(out, func(_ string, a adopted) bool { return a.Forgotten })
	return out
}

// Adopted are the plans for which this computer runs commands (device.status, powers).
func (s *Service) Adopted() []contract.PowerAdopted {
	out := []contract.PowerAdopted{}
	for id, hash := range s.runner.Known() {
		out = append(out, contract.PowerAdopted{MachineID: id, PlanHash: hash})
	}
	slices.SortFunc(out, func(a, b contract.PowerAdopted) int { return cmp.Compare(a.MachineID, b.MachineID) })
	return out
}

func (s *Service) knows(p contract.PowerPlan) bool { return s.runner.Known()[p.MachineID] == p.Hash() }

// tell says what this computer has adopted when that changed.
func (s *Service) tell() {
	s.toldMu.Lock()
	defer s.toldMu.Unlock()
	if now := s.Adopted(); !slices.Equal(now, s.told) {
		s.told = now
		s.o.Adopted(now)
	}
}

// look is how the last look at a server ended that this computer has not adopted, or that it has to take a tag off.
type look struct {
	at    time.Time
	again bool // it can end differently later without the owner
}

const lookAgain = contract.PowerAdoptRetryMs * time.Millisecond

// passing are the ends of a look after which another one makes sense: the owner can sign in or install the tool, and
// another computer of his can write the tag.
var passing = []contract.PowerClass{
	contract.PowerNotSignedIn, contract.PowerNoTool, contract.PowerUnreachable, contract.PowerTimeout,
	contract.PowerNotAdopted, contract.PowerNotTagged,
}

// lookForAll takes the tags of removed machines off and looks at each server that this computer has not adopted, each when
// it is due, and returns when to do it again. The owner has asked for nothing, so nothing here asks him anything.
func (s *Service) lookForAll(ctx context.Context) time.Duration {
	next := lookAgain
	try := func(key string, do func(context.Context) error) (slept bool) {
		if last, ok := s.looked[key]; ok {
			// The wall clock, which goes on in a sleep. Set back, it does not count.
			passed := s.o.Now().Round(0).Sub(last.at)
			if !last.again {
				return false
			}
			if passed >= 0 && passed < lookAgain {
				next = min(next, lookAgain-passed)
				return false
			}
		}
		job, done := s.begin(ctx)
		err := do(job)
		slept = job.Err() != nil
		done()
		if err == nil {
			delete(s.looked, key) // it is known now, and may come back after another plan of this machine
		} else if !slept {
			s.looked[key] = look{s.o.Now().Round(0), slices.Contains(passing, powerError(err).Class)}
		}
		return slept
	}
	const afterSleep = contract.SleepFlushBudgetMs * time.Millisecond
	for _, id := range s.runner.Forgotten() { // first, since he may have added the same server again
		if try(id, func(ctx context.Context) error { return s.runner.Untag(ctx, id) }) {
			return afterSleep
		}
	}
	for _, p := range s.list() {
		if !s.knows(p.Plan) && try(p.Plan.Hash(), func(ctx context.Context) error {
			_, err := s.adopt(ctx, p.Plan, machinepower.Proof{})
			return err
		}) {
			return afterSleep
		}
	}
	return next
}

// adopt finds the plan's server at its provider and adopts it when proof, an address at which this computer reached it, or
// the machine's tag shows that it is the owner's. The view is there also when nothing shows it.
func (s *Service) adopt(ctx context.Context, p contract.PowerPlan, proof machinepower.Proof) (v machinepower.View, err error) {
	defer func() {
		s.o.Log.Info("looked for a server", "machineId", p.MachineID, "provider", p.Provider, "class", powerError(err).Class)
	}()
	signIn, v, err := s.runner.Find(ctx, p)
	if err != nil {
		return v, err
	}
	if p.Provider != contract.HostHome {
		proof.Seen = s.o.Reached(ctx)
	}
	release, err := s.hold(ctx, p.MachineID)
	if err != nil {
		return v, err
	}
	defer release()
	if err = s.runner.Adopt(ctx, p, signIn, proof); err == nil {
		s.tell()
	}
	return v, err
}

// Question is what only the owner can answer: is the server with this name at the provider the one he means?
type Question struct {
	Name string
	// Place tells it from another server of the same name.
	Place    string
	Provider contract.HostProvider
}

// Say gets a server ready for a start or a stop that the owner asked for on this computer: it adopts it when it can. An
// empty Question means that it is adopted. Every error is a contract.PowerError: the tool is missing (PowerNoTool, with
// its name) or signed out, the sign-in may not do it, or the server belongs to another machine.
func (s *Service) Say(ctx context.Context, p contract.PowerServer) (Question, error) {
	if s.knows(p.Plan) {
		return Question{}, nil
	}
	v, err := s.ask(ctx, p.Plan, "")
	if powerError(err).Class == contract.PowerNotAdopted {
		return Question{Name: v.Name, Place: place(p.Plan, v.Name), Provider: p.Plan.Provider}, nil
	}
	return Question{}, err
}

// place says which server of its provider a plan names, beside the server's name: its id and where it is.
func place(p contract.PowerPlan, name string) string {
	id := p.ID
	if p.Provider == contract.HostAzure { // a long path that ends with the name: its resource group says it
		id = strings.Split(p.ID, "/")[4]
	}
	return strings.Join(slices.DeleteFunc([]string{id, p.Region, p.Zone, p.Project}, func(s string) bool { return s == "" || s == name }), ", ")
}

// Confirm adopts the server after the owner's yes to Say's question, on this computer. saw has the Name and the Place that
// he read: since then the plan can have become that of another server with the same name.
func (s *Service) Confirm(ctx context.Context, p contract.PowerServer, saw Question) error {
	if place(p.Plan, saw.Name) != saw.Place {
		return contract.PowerError{Class: contract.PowerNotAdopted, Message: "it is another server by now"}
	}
	_, err := s.ask(ctx, p.Plan, saw.Name)
	return err
}

// ask is adopt for an owner who waits for it. When he removed a machine and added its server again, the server still has
// the old one's tag. The router says that the old one is gone, and that alone shows nothing: the address or his yes to the
// name has to fit as well.
func (s *Service) ask(ctx context.Context, p contract.PowerPlan, name string) (machinepower.View, error) {
	ctx, done := s.begin(ctx)
	defer done()
	proof := machinepower.Proof{Name: name}
	v, err := s.adopt(ctx, p, proof)
	if powerError(err).Class == contract.PowerNotTagged && s.gone(v.Tag) {
		proof.Gone = v.Tag
		v, err = s.adopt(ctx, p, proof)
	}
	return v, err
}

// gone reports whether the router has no such machine any more, as far as it told this computer.
func (s *Service) gone(machineID string) bool {
	list := s.list()
	return machineID != "" && list != nil &&
		!slices.ContainsFunc(list, func(p contract.PowerServer) bool { return p.Plan.MachineID == machineID })
}

// Resolver looks a name up; net.DefaultResolver is one.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// sshProgram is the system's own ssh, never one of PATH.
var sshProgram = "/usr/bin/ssh"

// Reached gives the public addresses of the server that the owner added from this computer (power.md §13): setup keeps the
// name that it used over SSH, and this computer looks it up itself.
func Reached(ctx context.Context, setupState string, r Resolver) []netip.Addr {
	var state struct{ Own struct{ Host string } }
	raw, err := os.ReadFile(setupState)
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Own.Host == "" || strings.HasPrefix(state.Own.Host, "-") {
		return nil
	}
	ctx, end := context.WithTimeout(ctx, contract.PowerReadTimeoutMs*time.Millisecond)
	defer end()
	host := state.Own.Host[strings.LastIndex(state.Own.Host, "@")+1:]
	// The name can be one that only the owner's ssh configuration knows. This connects to nothing.
	cmd := exec.CommandContext(ctx, sshProgram, "-G", "--", state.Own.Host)
	cmd.WaitDelay = contract.PowerKillGraceMs * time.Millisecond
	out, _ := cmd.Output()
	for lines := bufio.NewScanner(bytes.NewReader(out)); lines.Scan(); {
		if name, ok := strings.CutPrefix(lines.Text(), "hostname "); ok {
			host = name
		}
	}
	found, _ := r.LookupNetIP(ctx, "ip", host)
	return slices.DeleteFunc(found, func(a netip.Addr) bool { return !a.IsGlobalUnicast() || a.Unmap().IsPrivate() })
}
