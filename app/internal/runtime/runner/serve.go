package runner

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

func hostArch() contract.Arch {
	if runtime.GOARCH == "arm64" {
		return contract.ArchARM64
	}
	return contract.ArchAMD64
}

func (r *runner) stopBudget() time.Duration {
	if r.o.StopBudget > 0 {
		return r.o.StopBudget
	}
	return time.Duration(contract.MachineStopTimeoutS-5) * time.Second
}

// serve runs the machine.md §1.5 lifecycle: connect, set up after the first welcome, serve, and
// stop on SIGTERM (ctx), an acked idle exit or a terminal router stop.
func (r *runner) serve(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var loops sync.WaitGroup
	defer func() {
		cancel()
		loops.Wait() // no health write after Run returns
		r.bg.Wait()
	}()
	r.health.set(StateStarting)
	loops.Add(1)
	go func() {
		defer loops.Done()
		r.healthLoop(runCtx)
	}()
	stopNode, nodeDone := r.startNode(runCtx)
	for welcomed := false; !welcomed; {
		select {
		case <-r.n.Welcomed():
			welcomed = true
		case <-r.rebuild:
			// The first welcome moved the agent's HOME (mirror mode): the adapter and the agent
			// state are rebuilt for it before anything runs.
			stopNode()
			<-nodeDone
			if err := r.build(r.tok); err != nil {
				r.health.set(StateError)
				return err
			}
			stopNode, nodeDone = r.startNode(runCtx)
		case <-ctx.Done():
			return r.stop(stopNode, nodeDone, "shutdown")
		case err := <-nodeDone:
			r.health.set(StateError)
			return fmt.Errorf("%w: %v", ErrStopped, err)
		}
	}
	r.setUp(runCtx, ctx)
	if ctx.Err() != nil {
		return r.stop(stopNode, nodeDone, "shutdown")
	}
	r.health.set(StateReady)
	r.log.Info("runner ready")

	idle := make(chan struct{})
	if r.env.IdleExit > 0 {
		loops.Add(1)
		go func() {
			defer loops.Done()
			r.idleLoop(runCtx, idle)
		}()
	}
	select {
	case <-ctx.Done():
		return r.stop(stopNode, nodeDone, "shutdown")
	case <-idle:
		r.log.Info("idle exit acknowledged")
		r.health.set(StateDraining)
		stopNode()
		<-nodeDone
		return nil
	case err := <-nodeDone:
		r.health.set(StateError)
		return fmt.Errorf("%w: %v", ErrStopped, err)
	}
}

// startNode runs the current node until stop is called.
func (r *runner) startNode(ctx context.Context) (stop context.CancelFunc, done chan error) {
	nctx, stop := context.WithCancel(ctx)
	done = make(chan error, 1)
	n := r.n
	go func() { done <- n.Run(nctx) }()
	return stop, done
}

// setUp is step 2: mirror paths, sync, the agent config and shared classes, the Claude version. SIGTERM (stop) ends
// its wait for the agent software, and a runner that is stopping does not rotate its token.
func (r *runner) setUp(ctx, stop context.Context) {
	if err := makeDirs(r.layoutNow(), r.pathRoot(), r.owner()); err != nil {
		r.log.Error("mirror paths not created", "error", logsafe.Err(err))
		r.log.Debug("mirror paths not created", "error", err.Error())
	}
	if err := r.n.StartSync(ctx); err != nil {
		r.log.Error("file sync did not start", "code", string(contract.CodeOf(err)))
	}
	r.mu.Lock()
	r.syncedUp, r.changed = true, false
	r.mu.Unlock()
	if err := r.n.Agent.SyncConfig(ctx); err != nil {
		r.log.Warn("agent config sync failed", "code", string(contract.CodeOf(err)))
	} else {
		r.setUpTools(ctx)
	}
	if err := r.versions.Prepare(stop); err != nil && stop.Err() == nil {
		r.log.Warn("claude code version not aligned", "code", string(contract.CodeOf(err)))
	}
	if stop.Err() != nil {
		return
	}
	r.rotateToken(ctx)
	r.n.Engine.RefreshStatus()
}

// setUpTools runs the agent's tool setup (agents.md §5) once per process, in the background after
// the first agent config sync so it never delays hello or grants; never with the test agent. It
// waits for the start's first agent software install attempt, so machine-setup.sh finds claude.
func (r *runner) setUpTools(ctx context.Context) {
	ts, ok := r.n.Adapter.(contract.ToolSetup)
	if !ok || r.env.TestAgentCommand != nil {
		return
	}
	n := r.n
	tried := r.installTried
	r.tools.Do(func() {
		r.bg.Add(1)
		go func() {
			defer r.bg.Done()
			if tried != nil {
				select {
				case <-tried:
				case <-ctx.Done():
					return
				}
			}
			warns := ts.SetupTools(ctx)
			r.mu.Lock()
			r.toolWarns = warns
			r.mu.Unlock()
			n.Engine.RefreshStatus()
		}()
	})
}

// rotateToken rotates the machine's token once after enrollment or a start with the environment
// token, then reconnects with it (auth.md §11, SHOULD). The new token lives only on the /data volume.
func (r *runner) rotateToken(ctx context.Context) {
	rotated, err := r.tok.rotateOnce(ctx, r.n.DeviceID(), r.n.API.RotateToken)
	if err != nil {
		r.log.Warn("device token not rotated", "code", string(contract.CodeOf(err)))
		return
	}
	if rotated {
		r.n.WS.Reconnect()
	}
}

// stop releases every lease within machineStopTimeoutS − 5 s (continuation shutdown), then ends.
func (r *runner) stop(cancel context.CancelFunc, nodeDone chan error, reason string) error {
	r.log.Info("runner stopping", "reason", reason)
	r.health.set(StateDraining)
	r.n.Engine.Sleep(contract.ContinuationShutdown, "shutdown", r.stopBudget())
	cancel()
	<-nodeDone
	return nil
}

func (r *runner) healthLoop(ctx context.Context) {
	every := r.o.HealthEvery
	if every <= 0 {
		every = HealthInterval
	}
	t := r.clock.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			r.health.write()
		}
	}
}

// idleLoop sends presence.sleeping {reason: shutdown} after LUNAFOLD_IDLE_EXIT seconds without a
// lease, agent, grant or drain; machine_busy (or no ack) starts the count again (machine.md §1.6).
func (r *runner) idleLoop(ctx context.Context, exit chan<- struct{}) {
	every := r.o.IdleCheck
	if every <= 0 {
		every = time.Second
	}
	t := r.clock.NewTicker(every)
	defer t.Stop()
	since := r.clock.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
		now := r.clock.Now()
		if r.n.Engine.Busy() || r.n.WS.State() != contract.ConnReady {
			since = now
			continue
		}
		if now.Sub(since) < r.env.IdleExit {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, time.Duration(contract.AckTimeoutMs)*time.Millisecond)
		_, err := r.n.WS.Call(cctx, &contract.PresenceSleepingMsg{Reason: "shutdown", FlushBudgetMs: r.stopBudget().Milliseconds()})
		cancel()
		if err == nil {
			close(exit)
			return
		}
		r.log.Info("idle exit refused", "code", string(contract.CodeOf(err)))
		since = r.clock.Now()
	}
}
