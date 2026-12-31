package tray

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

func TestMenuFor(t *testing.T) {
	if m := MenuFor(nil, control.ErrDaemonDown); m.Status != "Daemon not running" || m.CanAct {
		t.Fatalf("down %+v", m)
	}
	if m := MenuFor(nil, context.DeadlineExceeded); m.Status != "Daemon not answering" {
		t.Fatalf("not answering %+v", m)
	}
	mode := contract.ModeCloud // the daemon's status still carries it; the menu says nothing about it
	st := contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true}, Mode: &mode,
		Leases: []contract.DaemonLease{{SessionID: "ses_1"}},
		Spaces: []contract.DaemonSpaceStatus{{SpaceID: "spc_a", Path: "/Users/sam/a", State: contract.SyncSyncing},
			{SpaceID: "spc_b", Path: "/Users/sam/b", State: contract.SyncError}},
		Guards: []contract.LocalGuard{{SpaceID: "spc_a", Reason: "batch_threshold", DeleteCount: 120}, {SpaceID: "spc_b", Reason: "root_missing"},
			{SpaceID: "spc_b", Reason: "batch_threshold"}}}
	st.Spaces[1].LastError = &contract.ErrorBody{Code: contract.CodeUnavailable}
	m := menuFor(&st, nil, statustext.Words{Now: time.Now(), Home: "/Users/sam"})
	if m.Title != "Lunafold (syncing)" || m.Status != "Connected · 1 running here" ||
		!m.CanAct || m.Paused || len(m.Notes) != MaxNotes || m.Notes[0] != "Syncing stopped: your hub does not answer." ||
		m.Notes[1] != "~/a: 120 deletions wait for your answer." || m.Notes[2] != "~/b: 0 deletions wait for your answer." {
		t.Fatalf("menu %+v", m)
	}
	off := contract.DaemonStatus{Router: contract.DaemonRouterStatus{LastError: &contract.ErrorBody{Code: contract.CodeUnavailable, Message: "no network"}},
		Spaces: []contract.DaemonSpaceStatus{{SpaceID: "spc_a", State: contract.SyncPaused}}}
	if m := MenuFor(&off, nil); m.Title != "Lunafold (offline)" || m.Status != "Offline" || !m.Paused {
		t.Fatalf("offline %+v", m)
	}
}

// What waits for the person stands once, in the line above all others. The sync's own line about the same deletes is left out.
func TestMenuYes(t *testing.T) {
	const text = "You deleted 400 files in photos. Your other machines still have them."
	st := contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true},
		Warnings: []contract.Warning{{Code: contract.WarnChangeNotUsed, Message: text, Details: map[string]any{"reason": "deletes", "spaceId": "spc_a"}}}}
	if m := MenuFor(&st, nil); m.Yes != "" || len(m.Notes) != 1 {
		t.Fatalf("a daemon of before: %+v", m)
	}
	st.Yes = []contract.WaitingYes{{Kind: contract.WaitsDeletes, ID: "spc_a", Text: text}}
	if m := MenuFor(&st, nil); m.Yes != text || len(m.Notes) != 0 {
		t.Fatalf("%+v", m)
	}
}

// The menu says why something waits, in the words of the terminal, and what the item does.
func TestMenuNotes(t *testing.T) {
	now := time.Date(2026, 3, 4, 13, 0, 0, 0, time.UTC)
	at := func(h, m int) *int64 { ms := time.Date(2026, 3, 4, h, m, 0, 0, time.UTC).UnixMilli(); return &ms }
	two := int64(2)
	for _, c := range []struct {
		sp          contract.DaemonSpaceStatus
		title, item string
		notes       []string
		stopped     bool
	}{
		{sp: contract.DaemonSpaceStatus{State: contract.SyncIdle}, title: "Lunafold", item: "Pause syncing for 2 hours"},
		{sp: contract.DaemonSpaceStatus{State: contract.SyncPaused, PendingUploads: 7, SyncDetails: contract.SyncDetails{PausedUntil: at(14, 2), PausedReason: contract.SyncPauseUser}},
			title: "Lunafold (paused)", item: "Resume syncing", notes: []string{"Paused until 14:02. 7 files wait."}},
		{sp: contract.DaemonSpaceStatus{State: contract.SyncPaused, SyncDetails: contract.SyncDetails{PausedReason: contract.SyncPauseSpaceTooLarge}},
			title: "Lunafold", item: "Pause syncing for 2 hours", notes: []string{"The folder ~/dev is too big for this disk."}},
		{sp: contract.DaemonSpaceStatus{State: contract.SyncPausedRootMissing, LastError: &contract.ErrorBody{Code: contract.CodeForbidden, Details: map[string]any{"noRight": contract.NoRightUser}}},
			title: "Lunafold", item: "Pause syncing for 2 hours", notes: []string{"Lunafold may not read the folder ~/dev. Give your user the right to read and change it, and it goes on by itself."}},
		{sp: contract.DaemonSpaceStatus{State: contract.SyncPausedRootMissing}, title: "Lunafold", item: "Pause syncing for 2 hours", notes: []string{"The folder ~/dev is missing."}},
		{sp: contract.DaemonSpaceStatus{State: contract.SyncError, PendingUploads: 2, LastError: &contract.ErrorBody{Code: contract.CodeInsufficientStorage},
			SyncDetails: contract.SyncDetails{ProblemCount: &two, Problems: []contract.SyncProblem{{Path: "data/set.bin", Code: contract.CodeInsufficientStorage, RetryAt: at(14, 10)}, {Path: "b\x1b[2J", Code: contract.CodeLocked}}}},
			title: "Lunafold", item: "Pause syncing for 2 hours", notes: []string{"data/set.bin is only here: your hub is full. It tries again at 14:10.", `b\x1b[2J is only here: another program has it locked.`}},
		{sp: contract.DaemonSpaceStatus{State: contract.SyncIdle, Waiting: &contract.SyncWaiting{For: contract.WaitForDay}}, title: "Lunafold", item: "Pause syncing for 2 hours", notes: []string{"Today's free limit is used up. It goes on tomorrow, 00:00."}},
		{sp: contract.DaemonSpaceStatus{State: contract.SyncSyncing}, title: "Lunafold (offline)", item: "Pause syncing for 2 hours", stopped: true},
	} {
		c.sp.SpaceID, c.sp.Path = "spc_a", "/Users/sam/dev"
		st := contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: !c.stopped, Stopped: c.stopped}, Spaces: []contract.DaemonSpaceStatus{c.sp}}
		m := menuFor(&st, nil, statustext.Words{Now: now, Home: "/Users/sam"})
		if m.Title != c.title || m.PauseItem() != c.item || !slices.Equal(m.Notes, c.notes) || c.stopped != (m.Status == "Not connected any more") {
			t.Errorf("%+v: %+v, %q", c.sp, m, m.PauseItem())
		}
	}
}

// Cloudflare stopped the hub: the menu says so in place of "Offline". The title stays, by which the picture is picked.
func TestMenuSaysThatTheHubRests(t *testing.T) {
	w := statustext.Words{Now: time.Date(2026, 3, 4, 13, 0, 0, 0, time.FixedZone("here", -8*3600))}
	day := &contract.ErrorBody{Code: contract.CodePlatformQuotaExceeded,
		Details: map[string]any{"quota": "doRequestsPerDay", "resetAt": float64(time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC).UnixMilli())}}
	capped := &contract.ErrorBody{Code: contract.CodePlatformQuotaExceeded, Details: map[string]any{"quota": "spendingCap"}}
	const rests = "Your hub rests: Cloudflare's limit for today is reached. It goes on at 16:00"
	for _, c := range []struct {
		router        contract.DaemonRouterStatus
		title, status string
		notes         []string
	}{
		{contract.DaemonRouterStatus{LastError: day}, "Lunafold (offline)", rests + " · 1 running here", nil},
		{contract.DaemonRouterStatus{LastError: capped}, "Lunafold (offline)", "Your hub rests: the spending limit that you set at Cloudflare is reached · 1 running here", nil},
		// The hub ended its own day and still answers: what stopped names the time.
		{contract.DaemonRouterStatus{Connected: true}, "Lunafold", "Connected · 1 running here", []string{"Syncing stopped: today's free limit is used up. It goes on at 16:00."}},
	} {
		st := contract.DaemonStatus{Router: c.router, Leases: make([]contract.DaemonLease, 1),
			Spaces: []contract.DaemonSpaceStatus{{SpaceID: "spc_a", Path: "/Users/sam/dev", State: contract.SyncError, LastError: day}}}
		m := menuFor(&st, nil, w)
		if m.Title != c.title || m.Status != c.status || !slices.Equal(m.Notes, c.notes) {
			t.Errorf("%+v: %+v", c.router, m)
		}
		if want := map[bool]string{true: "connected", false: "offline"}[c.router.Connected]; iconName(m) != want {
			t.Errorf("%+v: the picture is %s", c.router, iconName(m))
		}
	}
	until := time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC).UnixMilli()
	st := contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true},
		Spaces: []contract.DaemonSpaceStatus{{SpaceID: "spc_a", Path: "/Users/sam/dev", State: contract.SyncIdle, Waiting: &contract.SyncWaiting{For: contract.WaitForDay, Until: &until}}}}
	if m := menuFor(&st, nil, w); !slices.Equal(m.Notes, []string{"Today's free limit is used up. It goes on at 16:00."}) {
		t.Errorf("first copies that wait: %q", m.Notes)
	}
}

type fakeDaemon struct {
	projects []contract.LocalProject
	clicks   []string
	answer   contract.KeepAnswer
	fails    error

	mu      sync.Mutex
	down    bool
	pushes  []contract.DaemonStatus
	actions []string
}

func (f *fakeDaemon) Status(context.Context) (contract.DaemonStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		f.down = false // up on the next try
		return contract.DaemonStatus{}, control.ErrDaemonDown
	}
	return contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: true}}, nil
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

func (f *fakeDaemon) Projects(context.Context) ([]contract.LocalProject, error) {
	return f.projects, nil
}

func (f *fakeDaemon) KeepProject(_ context.Context, r contract.LocalProjectRequest) (contract.KeepAnswer, error) {
	f.clicks = append(f.clicks, "keep "+r.Path)
	return f.answer, f.fails
}

func (f *fakeDaemon) SyncAgain(_ context.Context, r contract.LocalProjectRequest) error {
	f.clicks = append(f.clicks, "sync "+r.Path)
	return f.fails
}

func (f *fakeDaemon) AskHere(_ context.Context, a contract.HereAsk) (string, error) {
	f.clicks = append(f.clicks, "ask "+string(a.Kind)+" "+a.Path)
	return "", nil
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
	f := &fakeDaemon{down: true, pushes: []contract.DaemonStatus{{Router: contract.DaemonRouterStatus{Connected: true}, Leases: []contract.DaemonLease{{SessionID: "ses_1"}}}}}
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
	if shown[0].Status != "Daemon not running" || shown[1].Status != "Connected" || shown[2].Status != "Connected · 1 running here" {
		t.Fatalf("shown %+v", shown)
	}
}

func TestAct(t *testing.T) {
	f := &fakeDaemon{}
	ctx := context.Background()
	for _, a := range []string{"pause", "resume"} {
		if err := Act(ctx, f, a); err != nil {
			t.Fatalf("%s: %v", a, err)
		}
	}
	for _, a := range []string{"cloud", "reboot"} {
		if err := Act(ctx, f, a); err == nil || !strings.Contains(err.Error(), "unknown action") {
			t.Fatalf("%s: %v", a, err)
		}
	}
	if strings.Join(f.actions, ",") != "pause,resume" {
		t.Fatalf("actions %v", f.actions)
	}
}
