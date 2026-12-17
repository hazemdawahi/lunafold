package tray

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

func mode(m contract.Mode) *contract.Mode { return &m }

func TestMenuFor(t *testing.T) {
	if m := MenuFor(nil, control.ErrDaemonDown); m.Status != "Daemon not running" || m.CanAct {
		t.Fatalf("down %+v", m)
	}
	if m := MenuFor(nil, context.DeadlineExceeded); m.Status != "Daemon not answering" {
		t.Fatalf("not answering %+v", m)
	}
	st := contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true}, Mode: mode(contract.ModeLaptop),
		Leases: []contract.DaemonLease{{SessionID: "ses_1"}},
		Spaces: []contract.DaemonSpaceStatus{{SpaceID: "spc_a", Path: "/Users/sam/a", State: contract.SyncSyncing},
			{SpaceID: "spc_b", Path: "/Users/sam/b", State: contract.SyncError}},
		Guards: []contract.LocalGuard{{SpaceID: "spc_a", Reason: "batch_threshold", DeleteCount: 120}, {SpaceID: "spc_b", Reason: "root_missing"},
			{SpaceID: "spc_b", Reason: "batch_threshold"}}}
	m := MenuFor(&st, nil)
	if m.Title != "Lunafold (syncing)" || m.Status != "Connected · laptop mode · 1 running here" || m.Mode != contract.ModeLaptop ||
		!m.CanAct || m.Paused || len(m.Notes) != MaxNotes || m.Notes[0] != "Sync error in /Users/sam/b" ||
		m.Notes[1] != "Confirm 120 deletions in /Users/sam/a (web page)" || m.Notes[2] != "Folder missing: /Users/sam/b" {
		t.Fatalf("menu %+v", m)
	}
	off := contract.DaemonStatus{Router: contract.DaemonRouterStatus{LastError: &contract.ErrorBody{Code: contract.CodeUnavailable, Message: "no network"}},
		Spaces: []contract.DaemonSpaceStatus{{SpaceID: "spc_a", State: contract.SyncPaused}}}
	if m := MenuFor(&off, nil); m.Title != "Lunafold (offline)" || m.Status != "Offline: no network" || !m.Paused || m.Mode != "" {
		t.Fatalf("offline %+v", m)
	}
}

type fakeDaemon struct {
	mu      sync.Mutex
	down    bool
	pushes  []contract.DaemonStatus
	modes   []contract.Mode
	actions []string
}

func (f *fakeDaemon) Status(context.Context) (contract.DaemonStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		f.down = false // up on the next try
		return contract.DaemonStatus{}, control.ErrDaemonDown
	}
	return contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true}, Mode: mode(contract.ModeAuto)}, nil
}

func (f *fakeDaemon) Stream(ctx context.Context, path string, fn func(string, []byte) error) error {
	if path != "/v1/events" {
		return contract.NewError(contract.CodeNotFound, path)
	}
	f.mu.Lock()
	pushes := f.pushes
	f.mu.Unlock()
	_ = fn("ping", nil)
	for _, p := range pushes {
		raw, _ := json.Marshal(p)
		_ = fn("status", raw)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (f *fakeDaemon) SetMode(_ context.Context, m contract.Mode) (contract.ModeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modes = append(f.modes, m)
	return contract.ModeResponse{Mode: m}, nil
}

func (f *fakeDaemon) SyncControl(_ context.Context, action string, spaceID *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if spaceID != nil {
		return contract.NewError(contract.CodeBadRequest, "one space")
	}
	f.actions = append(f.actions, action)
	return nil
}

func TestFollowShowsSnapshotsAndPushes(t *testing.T) {
	f := &fakeDaemon{down: true, pushes: []contract.DaemonStatus{{Router: contract.DaemonRouterStatus{Connected: true}, Mode: mode(contract.ModeCloud)}}}
	var mu sync.Mutex
	var shown []Menu
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Follow(ctx, f, func(m Menu) { mu.Lock(); shown = append(shown, m); mu.Unlock() }, 10*time.Millisecond)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(shown)
		mu.Unlock()
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("shown %+v", shown)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if shown[0].Status != "Daemon not running" || shown[1].Mode != contract.ModeAuto || shown[2].Mode != contract.ModeCloud {
		t.Fatalf("shown %+v", shown)
	}
}

func TestAct(t *testing.T) {
	f := &fakeDaemon{}
	ctx := context.Background()
	for _, a := range []string{"cloud", "laptop", "auto", "pause", "resume"} {
		if err := Act(ctx, f, a); err != nil {
			t.Fatalf("%s: %v", a, err)
		}
	}
	if err := Act(ctx, f, "reboot"); err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Fatalf("unknown action: %v", err)
	}
	if len(f.modes) != 3 || f.modes[0] != contract.ModeCloud || strings.Join(f.actions, ",") != "pause,resume" {
		t.Fatalf("modes %v actions %v", f.modes, f.actions)
	}
}
