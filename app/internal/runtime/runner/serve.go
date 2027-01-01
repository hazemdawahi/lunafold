package runner

import (
	"context"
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
		if r.agents != nil {
			r.agents.Close()
		}
	}()
	r.health.set(StateStarting)
	loops.Add(1)
	go func() {
		defer loops.Done()
		r.healthLoop(runCtx)
	}()
	loops.Add(1)
	go func() {
		defer loops.Done()
		r.gpu.watch(runCtx)
	}()
	ports := []func(context.Context) error{r.watcher.Run, r.tunnels.Run}
	if !r.o.Sleeping.Awake(contract.FeaturePorts) {
		ports = nil
	}
	for _, run := range ports {
		loops.Add(1)
		go func() {
			defer loops.Done()
			_ = run(runCtx)
		}()
	}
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
			if err := r.build(ctx, r.tok); err != nil {
				r.health.set(StateError)
				return err
			}
			stopNode, nodeDone = r.startNode(runCtx)
		case <-ctx.Done():
			return r.stop(stopNode, nodeDone, "shutdown")
		case err := <-nodeDone:
			return r.stoppedBy(err)
		}
	}
	loops.Add(1)
	go func() {
		defer loops.Done()
		r.watchPower(runCtx)
	}()
	loops.Add(1)
	go func() {
		defer loops.Done()
		r.watchBringBack(runCtx)
	}()
	r.setUp(runCtx, ctx)
	if ctx.Err() != nil {
		return r.stop(stopNode, nodeDone, "shutdown")
	}
	r.setupDone.Store(true)
	if r.agents != nil {
		r.agents.Start()
	}
	r.health.set(StateReady)
	r.log.Info("runner ready")
	loops.Add(1)
	go func() {
		defer loops.Done()
		r.commands.run(runCtx)
	}()
	// A stop signal ends the announcing, and so does this function's return (before the loops are waited for).
	awake, announced := context.WithCancel(ctx)
	defer announced()
	loops.Add(1)
	go func() {
		defer loops.Done()
		r.announceReady(awake)
	}()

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
	case err := <-r.fatal:
		// File sync could not move to new space folders (restartSync): stop as at a shutdown and end with the error.
		_ = r.stop(stopNode, nodeDone, "file_sync_failed")
		r.health.set(StateError)
		return err
	case err := <-nodeDone:
		return r.stoppedBy(err)
	}
}

// startNode runs the current node until stop is called.
func (r *runner) startNode(ctx context.Context) (stop context.CancelFunc, done chan error) {
	nctx, stop := context.WithCancel(ctx)
	done = make(chan error, 1)
	n, power := r.n, r.powerStop()
	if power != nil {
		go power.send(nctx, n)
	}
	go func() {
		err := n.Run(nctx)
		if power != nil {
			power.Close()
		}
		done <- err
	}()
	return stop, done
}

// setUp is step 2: mirror paths, sync, values, the agent's own part (setUpAgent) and the token rotation. Sync runs under
// ctx until the node stops. The token rotation runs under stop, which SIGTERM ends, so a stop never waits behind it
// (D-135); a runner that is stopping does not rotate its token.
func (r *runner) setUp(ctx, stop context.Context) {
	if err := r.makeDirs(); err != nil {
		r.log.Error("mirror paths not created", "error", logsafe.Err(err))
		r.log.Debug("mirror paths not created", "error", err.Error())
	}
	if err := r.n.StartSync(ctx); err != nil {
		r.log.Error("file sync did not start", "code", string(contract.CodeOf(err)))
	}
	r.mu.Lock()
	r.syncedUp, r.changed = true, false
	r.mu.Unlock()
	r.startValues(ctx, stop)
	if !r.o.BackgroundOnly { // else nothing of an agent is here (machine.md §1.10)
		r.setUpAgent(ctx, stop)
	}
	if stop.Err() != nil {
		return
	}
	if r.book.Me() == "" { // else its key gets it a token, and the hub gives none in exchange (trust.md §10.2)
		r.rotateToken(stop)
	}
	r.n.Engine.RefreshStatus()
}

// setUpAgent brings the agent config and shared classes, the tool setup and the Claude version, and ends a login that an
// API key replaced. The first config sync and the waits for the agent software run under stop as well (D-135); a runner
// that is stopping starts no tool setup.
func (r *runner) setUpAgent(ctx, stop context.Context) {
	if err := r.n.Agent.SyncConfig(stop); err == nil {
		r.writeGitAuthor()
		r.setUpTools(ctx, stop)
	} else if stop.Err() == nil {
		r.log.Warn("agent config sync failed", "code", string(contract.CodeOf(err)))
	}
	if stop.Err() != nil {
		return
	}
	if err := r.versions.Prepare(stop); err != nil && stop.Err() == nil {
		r.log.Warn("claude code version not aligned", "code", string(contract.CodeOf(err)))
	}
	if stop.Err() != nil {
		return
	}
	r.keyEndsLogin(stop)
}

// announceReady sends presence.awake until one is acked or ctx ends (a stop signal, serve's return): the runner's
// set-up has ended, and the router calls the machine ready (stream.md §5, D-133). The socket bounds each try by
// ackTimeoutMs. A hello sent from now on says setup done, so a try lost to a reconnect costs nothing.
func (r *runner) announceReady(ctx context.Context) {
	ready := make(chan struct{}, 1)
	defer r.n.WS.OnState(func(s contract.ConnState) {
		if s == contract.ConnReady {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	})()
	retry := r.clock.NewTicker(time.Duration(contract.ReconnectBaseMs) * time.Millisecond)
	defer retry.Stop()
	for {
		if r.n.WS.State() == contract.ConnReady {
			_, err := r.n.WS.Call(ctx, &contract.PresenceAwakeMsg{})
			if err == nil || ctx.Err() != nil {
				return
			}
			r.log.Info("presence.awake not acked", "code", string(contract.CodeOf(err)))
		}
		select {
		case <-ctx.Done():
			return
		case <-ready:
		case <-retry.C():
		}
	}
}

// setUpTools runs the agent's tool setup (agents.md §5) once per process, in the background after
// the first agent config sync so it never delays hello or grants; never with the test agent. It
// waits for the start's first agent software install attempt, so machine-setup.sh finds claude.
// SIGTERM (stop) ends that wait and that attempt, and the tool setup then does not start (D-135).
func (r *runner) setUpTools(ctx, stop context.Context) {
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
				case <-stop.Done():
					return
				}
			}
			if stop.Err() != nil {
				return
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

// stop releases every lease within machineStopTimeoutS − 5 s (continuation shutdown), then ends. In the middle of a stop of
// the whole server the rest of that time saves files (saveRest).
func (r *runner) stop(cancel context.CancelFunc, nodeDone chan error, reason string) error {
	r.log.Info("runner stopping", "reason", reason)
	if reason == "shutdown" {
		r.commands.stopping() // before anything slow: the next start of the server does not begin what waits now
	}
	r.health.set(StateDraining)
	began := time.Now()
	go r.n.StopData(context.Background())      // nor a big file
	r.projects.rest(context.Background())      // no install takes time from the sessions
	budget := r.projects.leave(r.stopBudget()) // the databases end last, once no agent is left
	ctx, over := context.WithTimeout(context.Background(), budget)
	defer over()
	jobs := r.jobsAtStop(ctx, reason)
	r.n.Engine.Sleep(contract.ContinuationShutdown, "shutdown", budget)
	jobs.Wait() // what they wrote at their end is saved too
	r.saveRest(budget - time.Since(began))
	r.projects.Stop()
	cancel()
	<-nodeDone
	return nil
}

// jobsAtStop is this process's part in the end of the jobs at a stop signal, beside that of the sessions. The outer process
// asks them all at the same signal, as the machine. When the owner stops this server his word counts more, and it comes from
// here: only this process knows of his order (jobs.md §8). After any other end of the runner the jobs go on.
func (r *runner) jobsAtStop(ctx context.Context, reason string) *sync.WaitGroup {
	parts := new(sync.WaitGroup)
	if reason != "shutdown" {
		return parts
	}
	parts.Go(func() { r.lastWords(ctx) })
	if r.resting() && r.o.Executable != "" {
		parts.Go(func() {
			if err := stopJobs(ctx, r.o.Executable, jobsDir(r.data), r.fileOwner(), contract.JobStopperOwner); err != nil {
				r.log.Warn("the jobs were not all stopped", "error", err)
			}
		})
	}
	return parts
}

// healthLoop rewrites health.json every runnerHealthIntervalMs. A sign-in since the last time ends the state of a failed
// one and sends device.status, so the router runs the prompt that waited (agents.md §3.10).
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
			if !r.o.BackgroundOnly {
				if r.signedIn() {
					e := r.node().Engine
					e.ClearAuthFailure()
					e.RefreshStatus()
				}
				r.writeGitAuthor()
			}
			r.gpu.read()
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
		if r.n.Engine.Busy() || r.jobsBusy() || r.projects.busy() || r.n.WS.State() != contract.ConnReady {
			since = now
			continue
		}
		if now.Sub(since) < r.env.IdleExit {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, time.Duration(contract.AckTimeoutMs)*time.Millisecond)
		_, err := r.n.WS.Call(cctx, &contract.PresenceSleepingMsg{Reason: "shutdown", FlushBudgetMs: r.projects.leave(r.stopBudget()).Milliseconds()})
		cancel()
		if err == nil {
			close(exit)
			return
		}
		r.log.Info("idle exit refused", "code", string(contract.CodeOf(err)))
		since = r.clock.Now()
	}
}
