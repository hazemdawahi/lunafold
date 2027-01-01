package runner

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hoststop"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// This file joins the server's half of a stop (package hoststop, power.md §10.3) to the runner: what is saved, who tells
// the router, and what device.status says about the host.

// powerStop is the stop of the current node. Its order, and what it saved, end with the node.
type powerStop struct {
	*hoststop.Stopper
	folders *synced
	tell    chan contract.OffState
}

// newPowerStop takes the router's orders for n; nil when n's storage cannot tell what gets through (tests).
func (r *runner) newPowerStop(n *node.Node) *powerStop {
	if n.Meter == nil {
		return nil
	}
	agents := n.Engine.Agents
	if r.o.BackgroundOnly { // their state never started here, and one that is asked to save itself would hold every stop up
		agents = func() []engine.Agent { return nil }
	}
	p := &powerStop{folders: &synced{n: n, big: newLastFiles(n), spaces: r.spaces, agents: agents}, tell: make(chan contract.OffState, 16)}
	p.Stopper = hoststop.New(hoststop.Options{Folders: p.folders, Meter: n.Meter, ControlDir: r.controlDir(), Offset: n.Offset,
		Tell: p.queue,
		Drain: func(ctx context.Context) {
			over := r.projects.rest(ctx)
			r.jobs.Refresh(ctx)      // the last look can be from before a job that has just begun
			runs, _ := r.jobs.Runs() // no job that a session starts on its way out: Programs names it
			n.Engine.EndSessions(ctx, contract.ContinuationShutdown, contract.RevokeDeadlineMs*time.Millisecond)
			r.endJobs(ctx, runs)
			over()
		},
		Resume: func() {
			r.projects.resume()
			n.Engine.TakeWork()
		},
		Programs: func() []contract.PowerProgram { return r.programs(n) },
		Log:      r.log.With("component", "power")})
	if known := r.report.Load(); known != nil {
		p.Allow(*known)
	}
	n.WS.Handle(contract.TypeDevicePoweroff, func(_ context.Context, m contract.Message) (any, error) {
		order, ok := m.(*contract.DevicePoweroffMsg)
		if !ok {
			return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
		}
		p.Order(order.Order)
		return nil, nil
	})
	return p
}

// queue never waits. When the line is so slow that the queue is full, the oldest word makes room: each later one says
// more, and the router asks again after the next hello.
func (p *powerStop) queue(st contract.OffState) {
	for {
		select {
		case p.tell <- st:
			return
		default:
		}
		select {
		case <-p.tell:
		default:
		}
	}
}

// send tells the router the queued states, one after the other, until ctx ends. One that is lost with its connection goes
// out again after the next one, unless there is a newer word: only how far the saving is may get lost (stream.md §5).
func (p *powerStop) send(ctx context.Context, n *node.Node) {
	for {
		select {
		case <-ctx.Done():
			return
		case st := <-p.tell:
			for {
				if st.State == contract.OffSaved {
					n.Engine.TellRest(ctx)
				}
				_, err := n.WS.Call(ctx, &contract.DevicePoweroffStateMsg{State: st})
				if err == nil || !contract.IsCode(err, contract.CodeUnavailable) || st.State == contract.OffSaving || len(p.tell) > 0 {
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

// controlDir is the helper's folder. The local runner, which runs without a container, has it in its data folder.
func (r *runner) controlDir() string {
	if r.env.Provider == "local" {
		return filepath.Join(r.data, "host")
	}
	return filepath.Join(r.pathRoot(), hosthelper.Dir)
}

// watchPower finds out what this host is, says it with the next device.status, and then looks for what an agent left
// running. It runs beside the start and ends with ctx.
func (r *runner) watchPower(ctx context.Context) {
	if r.env.Provider == "fly" || !r.o.Sleeping.Awake(contract.FeaturePower) {
		return
	}
	n := r.node()
	report := hoststop.Facts(ctx, n.DeviceID(), func(name string) string { return r.env.Host[name] })
	if ctx.Err() != nil {
		return
	}
	if p := r.powerStop(); p != nil {
		p.Allow(report)
	}
	report.Programs = r.left(n)
	r.report.Store(&report)
	n.Engine.RefreshStatus()
	t := time.NewTicker(contract.PowerProgramsEveryMs * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.programs(n)
		}
	}
}

// left are the programs that an agent left running, and the jobs. The databases that Lunafold started for a project are none
// of them: they end with the runner, and the next session finds them again (environment.md §7).
func (r *runner) left(n *node.Node) []contract.PowerProgram {
	jobs, own := r.jobPrograms()
	maps.Copy(own, projectenv.Databases(r.data))
	found := append(hoststop.Programs(n.Engine.Replies(), n.Engine.Told(), own), jobs...)
	slices.SortFunc(found, func(a, b contract.PowerProgram) int {
		return cmp.Or(cmp.Compare(a.Since, b.Since), cmp.Compare(a.Name, b.Name))
	})
	return found[:min(len(found), contract.PowerProgramsMax)]
}

// programs looks at what an agent left running. device.status says it from here on, so that no report is older than the
// word of a stop that these programs held up (power.md §11.5).
func (r *runner) programs(n *node.Node) []contract.PowerProgram {
	found := r.left(n)
	r.mu.Lock()
	said := r.report.Load()
	news := said != nil && !slices.Equal(found, said.Programs)
	if news {
		report := *said
		report.Programs = found
		r.report.Store(&report)
	}
	r.mu.Unlock()
	if news {
		n.Engine.RefreshStatus()
	}
	return found
}

func (r *runner) powerStop() *powerStop {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.power
}

// resting reports whether this server saves for a stop or goes off: then it installs nothing.
func (r *runner) resting() bool {
	n := r.node()
	return n != nil && n.Engine.Resting()
}

// saveRest is for a stop signal in the middle of a stop: what is not with the router yet goes up for as long as the end of
// a container leaves. A server that is not being stopped keeps its files on its disk, as always. The big files have stopped by now.
func (r *runner) saveRest(budget time.Duration) {
	p := r.powerStop()
	if p == nil || !r.resting() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	rest := &synced{n: r.node(), big: &lastFiles{}, spaces: r.spaces, agents: p.folders.agents}
	word, left, err := hoststop.Save(ctx, rest, r.node().Meter, nil)
	if err != nil {
		word = contract.OffStalled // the time ended
	}
	r.log.Info("saved for the end of the runner", "word", string(word), "files", left.Files)
}

// synced are the folders that a stop saves: every synced one, and each agent's conversations, with the settings of the one
// whose settings sync.
type synced struct {
	n      *node.Node
	big    *lastFiles
	spaces func() []contract.LocalSpace
	agents func() []engine.Agent

	mu  sync.Mutex
	off map[string]bool // the agents' namespaces whose last Flush did not save everything
}

func (s *synced) List() []hoststop.Folder {
	var out []hoststop.Folder
	for _, sp := range s.spaces() {
		// Nothing of a space that is too large for this disk was ever here, and no agent worked in it. Of one that is here
		// the status says the same while the disk is full.
		if spaceTooLarge(s.n, sp.SpaceID) == nil || len(s.n.Syncer.PendingPaths(sp.SpaceID)) > 0 || hasFiles(sp.Path) {
			out = append(out, hoststop.Folder{Name: sp.Name, NS: sp.SpaceID})
		}
	}
	for i, a := range s.agents() {
		what := "conversations and settings of "
		if i > 0 { // the first agent is that of the node; the settings of the others stay on each machine (agents.md §3.12)
			what = "conversations of "
		}
		out = append(out, hoststop.Folder{Name: what + contract.AgentName(a.Kind()), NS: contract.AgentNamespace(a.Kind())})
	}
	return out
}

// hasFiles reports whether something is in dir, or that nobody can tell.
func hasFiles(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return !errors.Is(err, io.EOF)
}

func (s *synced) Flush(ctx context.Context, ns string) error {
	kind, ofAgent := strings.CutPrefix(ns, contract.IDPrefixAgentNamespace)
	if !ofAgent {
		if _, err := s.n.Syncer.Flush(ctx, ns); err != nil {
			return err
		}
		return s.big.save(ctx, ns)
	}
	agents := s.agents()
	i := slices.IndexFunc(agents, func(a engine.Agent) bool { return a.Kind() == kind })
	if i < 0 { // the owner removed it just now: its sessions went back with all they had
		s.saved(ns, true)
		return nil
	}
	all, ok := agents[i].State.(interface{ FlushAll(context.Context) error })
	if !ok {
		s.saved(ns, false)
		return contract.NewError(contract.CodeNotSupported, "the agent state cannot be saved as a whole")
	}
	err := all.FlushAll(ctx)
	s.saved(ns, err == nil)
	return err
}

// saved notes whether the router has the whole state of an agent.
func (s *synced) saved(ns string, whole bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.off == nil {
		s.off = map[string]bool{}
	}
	s.off[ns] = !whole
}

func (s *synced) Pending(ns string) ([]hoststop.File, bool) {
	if strings.HasPrefix(ns, contract.IDPrefixAgentNamespace) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return nil, !s.off[ns] // it names no files
	}
	files, whole := s.n.Syncer.Unsent(ns)
	return s.big.join(ns, files, whole)
}
