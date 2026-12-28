package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/serverpower"
)

// servers is this computer's part in the stop and the start of the owner's servers (power.md §10.2, §13).
type servers struct {
	*serverpower.Service
	d       *Daemon
	answers chan contract.Message

	mu sync.Mutex
	// adopted is what the next device.status says, and told what the last one said.
	adopted, told []contract.PowerAdopted
}

// newServers makes d's servers; d.Node is there.
func newServers(d *Daemon) *servers {
	n := d.Node
	// An answer that finds no room is kept on the disk, and the router asks for it with the same order again.
	s := &servers{d: d, answers: make(chan contract.Message, 64)}
	s.Service = serverpower.New(serverpower.Options{
		Dir: d.opts.Paths.StateDir, Environ: d.env(), Linked: d.linkedFolders,
		Redact: func(text string) string { text, _ = agentstate.RedactText(text); return text },
		Reached: func(ctx context.Context) []netip.Addr {
			return serverpower.Reached(ctx, filepath.Join(filepath.Dir(d.opts.Paths.ConfigFile), "setup-state.json"), net.DefaultResolver)
		},
		Offset: n.Offset, Send: s.answer, Adopted: s.keep, PutKey: n.API.PutStartKey, KeyState: n.API.StartKey,
		Log: d.log.With("component", "servers"), Now: d.clockNow,
	})
	s.adopted = s.Service.Adopted()
	take := func(kind string, do func(contract.Message)) {
		n.WS.Handle(kind, func(_ context.Context, m contract.Message) (any, error) { do(m); return nil, nil })
	}
	take(contract.TypeMachinePlans, func(m contract.Message) {
		if m, ok := m.(*contract.MachinePlansMsg); ok {
			s.Servers(m.Servers, m.Removed)
		}
	})
	take(contract.TypeMachinePower, func(m contract.Message) {
		if m, ok := m.(*contract.MachinePowerMsg); ok {
			s.Order(m.Order)
		}
	})
	take(contract.TypeMachineKey, func(m contract.Message) {
		if m, ok := m.(*contract.MachineKeyMsg); ok {
			s.Key(m.Order)
		}
	})
	d.Hub.Subscribe(func(ev contract.PowerEvent) {
		if ev.Kind != contract.PowerWillSleep && ev.Kind != contract.PowerWillShutdown {
			return
		}
		defer ev.Allow()
		s.endAll()
	})
	return s
}

// endAll ends each tool that runs, within the time that a sleep has.
func (s *servers) endAll() {
	ctx, cancel := context.WithTimeout(context.Background(), s.d.sleepBudget())
	defer cancel()
	s.BeforeSleep(ctx)
}

// run works until ctx ends.
func (s *servers) run(ctx context.Context) {
	go s.send(ctx)
	s.Run(ctx)
}

// answer queues the end of an order. It does not wait: a sleep waits for it.
func (s *servers) answer(result any) error {
	var m contract.Message
	switch r := result.(type) {
	case contract.PowerOrderResult:
		m = &contract.MachinePowerResultMsg{Result: r}
	case contract.KeyOrderResult:
		m = &contract.MachineKeyResultMsg{Result: r}
	default:
		return fmt.Errorf("no message for a %T", result)
	}
	select {
	case s.answers <- m:
		return nil
	default:
		return errors.New("too many answers wait")
	}
}

// send gives the router the answers, one after the other. One that a sleep or a lost connection held up goes out after the
// next welcome.
func (s *servers) send(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-s.answers:
			for {
				_, err := s.d.Node.WS.Call(ctx, m)
				if err == nil || !contract.IsCode(err, contract.CodeUnavailable) {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(contract.ReconnectBaseMs * time.Millisecond):
				}
			}
		}
	}
}

// keep takes a new list of adopted servers for the next device.status.
func (s *servers) keep(list []contract.PowerAdopted) {
	s.mu.Lock()
	s.adopted = list
	s.mu.Unlock()
	s.d.Node.Engine.RefreshStatus()
}

// powers is the list for a device.status that leaves now.
func (s *servers) powers() []contract.PowerAdopted {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.told = s.adopted
	return slices.Clone(s.adopted)
}

func (s *servers) find(id string) (contract.PowerServer, error) {
	if contract.HostOS() == contract.OSWindows { // D-762
		return contract.PowerServer{}, contract.NewError(contract.CodeNotSupported, "a Windows PC cannot stop or start a server: use the app, or a Mac or Linux computer")
	}
	list := s.List()
	if i := slices.IndexFunc(list, func(p contract.PowerServer) bool { return p.Plan.MachineID == id }); i >= 0 {
		return list[i], nil
	}
	if list == nil {
		return contract.PowerServer{}, contract.NewError(contract.CodeUnavailable, "this computer has not heard from your hub yet")
	}
	return contract.PowerServer{}, contract.NewError(contract.CodeNotFound, "no such server")
}

// whose is GET /v1/servers/{id}/whose: it adopts the server, or says how its provider names it.
func (s *servers) whose(ctx context.Context, id string) (control.Whose, error) {
	p, err := s.find(id)
	if err != nil {
		return control.Whose{}, err
	}
	q, err := s.Say(ctx, p)
	if err != nil {
		return control.Whose{}, asRefusal(err)
	}
	if q.Provider != "" {
		if q.Name == "" {
			q.Name = p.Plan.ID
		}
		return control.Whose{Name: q.Name, Place: q.Place}, nil
	}
	return control.Whose{}, s.known(ctx, p)
}

// confirm is POST /v1/servers/{id}/whose.
func (s *servers) confirm(ctx context.Context, id string, saw control.Whose) error {
	p, err := s.find(id)
	if err != nil {
		return err
	}
	if err := s.Confirm(ctx, p, serverpower.Question{Name: saw.Name, Place: saw.Place}); err != nil {
		return asRefusal(err)
	}
	return s.known(ctx, p)
}

// known waits until the router knows that this computer has adopted p: it takes a stop or a start of no other computer.
// Nothing answers a device.status, so this asks what the router shows after one. It does not always name this computer as a
// way: a server at home goes off by itself, and a stop can belong to another computer. Then an answer after powerTellMs
// is enough.
func (s *servers) known(ctx context.Context, p contract.PowerServer) error {
	ctx, cancel := context.WithTimeout(ctx, contract.PowerReadTimeoutMs*time.Millisecond)
	defer cancel()
	mine := contract.PowerAdopted{MachineID: p.Plan.MachineID, PlanHash: p.Plan.Hash()}
	told := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Contains(s.told, mine)
	}
	if told() {
		return nil
	}
	var since time.Time
	for {
		if told() {
			if since.IsZero() {
				since = time.Now()
			}
			st, err := s.d.Node.API.Status(ctx)
			if err == nil {
				m := st.Server(p.Plan.MachineID)
				if time.Since(since) > contract.PowerTellMs*time.Millisecond || m != nil && m.Power != nil && slices.Contains(m.Power.By, contract.PowerByComputer) {
					return nil
				}
			}
			if err != nil && !routerapi.Unreachable(err) && ctx.Err() == nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return contract.NewError(contract.CodeUnavailable, "your hub does not know yet that this computer may stop and start it: try again")
		case <-time.After(contract.PowerTellMs / 10 * time.Millisecond):
		}
	}
}

// asRefusal is a contract.PowerError for the control socket (config.md §3).
func asRefusal(err error) error {
	pe, ok := errors.AsType[contract.PowerError](err)
	if !ok {
		return err
	}
	return contract.NewError(contract.CodeInvalidRequest, "this computer cannot stop or start the server").
		WithDetails(map[string]any{"class": string(pe.Class), "message": pe.Message})
}

// linkedFolders are the folders of all workspaces, those that do not sync here too: other machines write there.
func (d *Daemon) linkedFolders() []string {
	d.reloadSpaces()
	d.cmu.Lock()
	defer d.cmu.Unlock()
	var out []string
	for _, s := range d.cfg.Spaces {
		out = append(out, s.Path)
	}
	return out
}

// checks are the lines of `lunafold doctor` about servers. A server that this computer cannot stop is no fault of
// Lunafold's, so none is an error.
func (s *servers) checks(ctx context.Context) []contract.DoctorCheck {
	list := s.List()
	out := make([]contract.DoctorCheck, len(list))
	ctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
	defer cancel()
	var all sync.WaitGroup
	for i, p := range list {
		all.Go(func() { out[i] = serverCheck(p, s.Check(ctx, p)) })
	}
	all.Wait()
	return out
}

func serverCheck(p contract.PowerServer, err error) contract.DoctorCheck {
	row, _ := contract.PowerProviderOf(p.Plan.Provider)
	name := strings.Join(strings.Fields(handover.Clean(p.Name)), " ")
	var class contract.PowerClass
	if err != nil {
		class = contract.PowerFailed
		if pe, ok := errors.AsType[contract.PowerError](err); ok {
			class = pe.Class
		}
	}
	home := p.Plan.Provider == contract.HostHome
	says, fix := "", ""
	switch {
	case err == nil && home && p.Plan.Card.Wake != contract.WakeOn:
		says, fix = "its network card is not set to wake it, so a start may do nothing", "connect it again: "+contract.SetupCommand("add user@server")
	case err == nil && home:
		says = "this computer can start it"
	case err == nil:
		says = "this computer can stop and start it"
	case class == contract.PowerNoTool:
		says, fix = "this computer does not have the "+row.Tool+" tool", "install "+row.Tool+" and sign in to "+row.Name
	case class == contract.PowerNotSignedIn:
		says, fix = "this computer is not signed in to "+row.Name, "sign in with "+row.Tool
	case class == contract.PowerNotTagged:
		says, fix = "its tag at "+row.Name+" is gone or names another machine, so it is not stopped or started", "connect it again: "+contract.SetupCommand("add user@server")
	case class == contract.PowerNotAdopted:
		says, fix = "this computer does not know yet that it is yours", "the next lunafold stop or lunafold start asks you"
	case class == contract.PowerNotFound:
		says, fix = "there is no such server at "+row.Name+" any more", "remove it in the app"
	case class == contract.PowerNotAllowed:
		says, fix = "your sign-in at "+row.Name+" may not see it", "sign in with "+row.Tool+" as somebody who may"
	case class == contract.PowerUnreachable && home:
		says, fix = "this computer is not in its network", "connect to the network that the server is in"
	default:
		says, fix = "there was no good answer from "+row.Name, "check the connection, then run lunafold doctor again"
	}
	c := contract.DoctorCheck{ID: "server", OK: fix == "", Severity: "info", Message: name + ": " + says}
	if fix != "" {
		c.Severity, c.Fix = "warn", &fix
	}
	return c
}
