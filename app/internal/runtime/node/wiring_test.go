package node

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// slowStop is an AgentStateSync whose loop needs a while to save its state after its ctx ended.
type slowStop struct {
	*fakes.AgentState
	done   chan struct{}
	closed atomic.Bool
}

func (s *slowStop) Start(ctx context.Context, a contract.AgentAdapter, tok contract.Tokenizer, l contract.LeaseOracle, ev contract.EventSink) error {
	go func() {
		<-ctx.Done()
		time.Sleep(300 * time.Millisecond)
		s.closed.Store(true)
		close(s.done)
	}()
	return s.AgentState.Start(ctx, a, tok, l, ev)
}

func (s *slowStop) Stopped() <-chan struct{} { return s.done }

// S14 (A2 #34): shutdown ends A2's loop and waits until its last pass is saved.
func TestShutdownWaitsForAgentState(t *testing.T) {
	slow := &slowStop{AgentState: fakes.NewAgentState(), done: make(chan struct{})}
	n, _ := newNode(t, func(c *Config) {
		c.Components.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) { return slow, nil }
	})
	stop := run(t, n)
	if err := n.StartSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if !slow.closed.Load() {
		t.Fatal("Run returned before the agent state loop stopped")
	}
}

// S13: config.json's overrides reach A1 and A2; A1 materializes SyncSpaces, the engine keeps Spaces.
func TestOverridesAndSyncSpacesReachTheComponents(t *testing.T) {
	two, deb := int64(2), int64(50)
	var syncDeps contract.SyncDeps
	var agentDeps contract.AgentDeps
	var storageOpts StorageOptions
	n, p := newNode(t, func(c *Config) {
		c.Overrides = contract.Overrides{UploadConcurrency: &two, TranscriptSyncDebounceMs: &deb}
		storage := c.Components.Storage
		c.Components.Storage = func(o StorageOptions) (contract.Storage, error) { storageOpts = o; return storage(o) }
		syncer, agent := c.Components.Syncer, c.Components.AgentSync
		c.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) { syncDeps = d; return syncer(d) }
		c.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) { agentDeps = d; return agent(d) }
		c.SyncSpaces = func() []contract.LocalSpace { return []contract.LocalSpace{} }
	})
	if syncDeps.Overrides.UploadConcurrency == nil || *syncDeps.Overrides.UploadConcurrency != 2 ||
		agentDeps.Overrides.TranscriptSyncDebounceMs == nil || *agentDeps.Overrides.TranscriptSyncDebounceMs != 50 ||
		storageOpts.UploadConcurrency != 2 {
		t.Fatalf("overrides: sync %+v agent %+v storage %d", syncDeps.Overrides, agentDeps.Overrides, storageOpts.UploadConcurrency)
	}
	run(t, n)
	if err := n.StartSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(p.syncer.Spaces) != 0 || len(n.cfg.Spaces()) != 1 {
		t.Fatalf("syncer spaces %+v", p.syncer.Spaces)
	}
}

// machine.md §1.2: the owner of what a root runner materializes reaches A1 and A2.
func TestOwnerReachesTheComponents(t *testing.T) {
	var syncDeps contract.SyncDeps
	var agentDeps contract.AgentDeps
	_, _ = newNode(t, func(c *Config) {
		c.Owner = &contract.FileOwner{UID: 1000, GID: 1000}
		syncer, agent := c.Components.Syncer, c.Components.AgentSync
		c.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) { syncDeps = d; return syncer(d) }
		c.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) { agentDeps = d; return agent(d) }
	})
	want := contract.FileOwner{UID: 1000, GID: 1000}
	if syncDeps.Owner == nil || *syncDeps.Owner != want || agentDeps.Owner == nil || *agentDeps.Owner != want {
		t.Fatalf("owner: sync %+v agent %+v", syncDeps.Owner, agentDeps.Owner)
	}
}

// D-324 (reliability audit, gap 47): A1 and A2 log into the node's log, each under its component.
func TestLoggerReachesTheSyncComponents(t *testing.T) {
	var out bytes.Buffer
	var syncDeps contract.SyncDeps
	var agentDeps contract.AgentDeps
	_, _ = newNode(t, func(c *Config) {
		c.Logger = slog.New(slog.NewTextHandler(&out, nil))
		syncer, agent := c.Components.Syncer, c.Components.AgentSync
		c.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) { syncDeps = d; return syncer(d) }
		c.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) { agentDeps = d; return agent(d) }
	})
	if syncDeps.Logger == nil || agentDeps.Logger == nil {
		t.Fatalf("loggers: sync %v agent %v", syncDeps.Logger, agentDeps.Logger)
	}
	syncDeps.Logger.Warn("a line of the file sync", "path", "secret-project/notes.md", "namespace", "spc_1")
	agentDeps.Logger.Warn("a line of the agent state sync")
	for _, want := range []string{`msg="a line of the file sync" component=sync namespace=spc_1`, `msg="a line of the agent state sync" component=agentstate`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("the node's log lacks %q:\n%s", want, out.String())
		}
	}
	// machine.md §1.8 (SEC-24): no file path in a line at info or above.
	if strings.Contains(out.String(), "secret-project") {
		t.Fatalf("a path reached the node's log at warn level:\n%s", out.String())
	}
}

// The machine's adapter gets the agent user's paths and the data volume, not the runner's own.
func TestAgentAdapterGetsTheAgentPaths(t *testing.T) {
	var got AdapterOptions
	_, _ = newNode(t, func(c *Config) {
		c.Role = contract.DeviceMachine
		c.Profile = contract.PathProfile{Home: here("/home/luna"), Spaces: map[string]string{}, TmpRoot: here("/tmp/claude-1000"),
			ClaudeConfigDir: here("/home/luna/.claude"), UID: 1000}
		c.ConfigDir, c.Executable, c.DataDir = here("/home/luna/.claude"), here("/usr/local/bin/claude"), here("/data")
		c.Components.Adapter = nil
		c.Components.AgentAdapter = func(o AdapterOptions) (contract.AgentAdapter, error) {
			got = o
			return fakes.NewAdapter(), nil
		}
	})
	want := AdapterOptions{Role: contract.DeviceMachine, Executable: here("/usr/local/bin/claude"), ConfigDir: here("/home/luna/.claude"),
		Home: here("/home/luna"), TmpRoot: here("/tmp/claude-1000"), DataDir: here("/data")}
	if got != want {
		t.Fatalf("adapter options %+v", got)
	}
}

// S10: DaemonStatus.guards are A1's guards.
func TestStatusCarriesSyncGuards(t *testing.T) {
	cid := "gc_2"
	n, p := newNode(t, nil)
	p.syncer.GuardsValue = []contract.LocalGuard{{SpaceID: "spc_1", Reason: "root_missing"},
		{SpaceID: "spc_1", Reason: "server_threshold", DeleteCount: 12, ConfirmationID: &cid}}
	var reasons []string
	for _, g := range n.Status().Guards {
		reasons = append(reasons, g.Reason)
	}
	if !slices.Equal(reasons, []string{"root_missing", "server_threshold"}) {
		t.Fatalf("guards %v", reasons)
	}
}

// decisions-device.md A1 #2: DaemonStatus spaces carry lastSyncAt from A1's Report extra.
func TestStatusCarriesLastSyncAt(t *testing.T) {
	var from contract.Syncer
	n, _ := newNode(t, func(c *Config) {
		c.Components.LastSyncAt = func(s contract.Syncer) map[string]int64 {
			from = s
			return map[string]int64{"spc_1": 1234, "spc_gone": 99}
		}
	})
	sp := n.Status().Spaces
	if len(sp) != 1 || sp[0].LastSyncAt == nil || *sp[0].LastSyncAt != 1234 || from != n.Syncer {
		t.Fatalf("spaces %+v from %T", sp, from)
	}
}
