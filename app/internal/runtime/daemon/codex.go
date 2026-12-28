package daemon

import (
	"context"
	"log/slog"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// codexConversations: the conversations that a person types with Codex sync (agents.md §8.5). Off, no conversation of Codex
// is opened and no program of it runs. On Windows it waits for the package's tests on a real one.
const codexConversations = runtime.GOOS != "windows"

// foundAgent takes Codex in while this computer has one whose sessions can sync, and lets it go when that ends. Nobody adds it.
type foundAgent struct {
	ad      *codex.Adapter
	clock   contract.Clock
	program func() string // the codex that a terminal finds, "" for none
	inside  func(cwd string) bool
	add     func(contract.AgentAdapter) error
	remove  func(kind string) error
	changed func()
	log     *slog.Logger

	on bool // the node has it

	mu   sync.Mutex
	stay *contract.DaemonStaying // nil: none of its sessions stays here
}

// makeFound makes Codex's adapter while there are no sessions of our own. followFound has its conversations sync, and
// keepOut its sign-in stay here, whatever codexConversations says: any agent can print that file.
func (d *Daemon) makeFound(clock contract.Clock) {
	if !d.opts.BackgroundOnly {
		return
	}
	env := func(name string) string {
		value := ""
		for _, kv := range d.env() {
			if v, ok := strings.CutPrefix(kv, name+"="); ok {
				value = v
			}
		}
		return value
	}
	log := d.log.With("component", "codex")
	// A background program does not have the variables of the person's shell: one who moved the folder there sees no session.
	ad, err := codex.New(codex.Options{Role: contract.DeviceLaptop, BackgroundOnly: true, Home: d.opts.Home, CodexHome: env("CODEX_HOME"),
		LunafoldDir: d.opts.Paths.Root, Environ: d.env, Clock: clock, Logger: log})
	if err != nil {
		log.Warn("the sessions of Codex do not sync", "err", logsafe.Err(err))
		return
	}
	d.found = &foundAgent{ad: ad, clock: clock, add: d.Node.AddAgent, remove: d.Node.RemoveAgent, changed: d.watch.notify, log: log,
		program: func() string {
			var roots []string
			for _, s := range d.spaces() {
				roots = append(roots, s.Path)
			}
			p, _ := profiles.ProgramIn(d.opts.Home, codex.Kind, env("PATH"), roots) // without one the folder of the locks decides
			return p
		},
		inside: func(cwd string) bool {
			for _, s := range d.spaces() {
				if _, _, ok := agentstate.SpaceOf(map[string]string{s.SpaceID: s.Path}, cwd); ok {
					return true
				}
			}
			return false
		}}
	d.keepSignIn() // the first title can go up before a pass
}

// followFound looks for Codex now and every agentScanMs until ctx ends; wait returns once the last look has.
func (d *Daemon) followFound(ctx context.Context) (wait func()) {
	c := d.found
	if !codexConversations || c == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := c.clock.NewTicker(contract.AgentScanMs * time.Millisecond)
		defer tick.Stop()
		for c.look(ctx); ; c.look(ctx) {
			select {
			case <-ctx.Done():
				return
			case <-tick.C():
			}
		}
	}()
	return func() { <-done }
}

// look is one look. What it cannot find out leaves everything as it is until the next one.
func (c *foundAgent) look(ctx context.Context) {
	on, old, err := c.ad.Here(ctx, c.program())
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		c.log.Info("Codex did not say its version", "err", logsafe.Err(err))
		return
	}
	if on != c.on {
		if on {
			err = c.add(c.ad)
		} else {
			err = c.remove(codex.Kind)
		}
		if err != nil {
			c.log.Warn("the sync of Codex's sessions did not change", "on", on, "err", logsafe.Err(err))
			return
		}
		c.on = on
		c.log.Info("the sessions of Codex", "sync", on, "tooOld", old)
	}
	var stay *contract.DaemonStaying
	if old {
		stay = &contract.DaemonStaying{Agent: codex.Kind, TooOld: true}
	} else if on {
		n, err := c.ad.Stay(ctx, c.inside)
		if err != nil {
			return
		}
		if n > 0 {
			stay = &contract.DaemonStaying{Agent: codex.Kind, Sessions: &n}
		}
	}
	c.mu.Lock()
	same := reflect.DeepEqual(stay, c.stay)
	c.stay = stay
	c.mu.Unlock()
	if !same {
		c.changed()
	}
}

// staying is DaemonStatus.Staying.
func (c *foundAgent) staying() []contract.DaemonStaying {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stay == nil {
		return nil
	}
	return []contract.DaemonStaying{*c.stay}
}
