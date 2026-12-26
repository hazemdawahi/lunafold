package agentstate_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// silent is a storage that takes no commit while away is set: a hub that answers only 503.
type silent struct {
	contract.Storage
	away bool
}

func (s *silent) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	if s.away {
		err := contract.NewError(contract.CodeUnavailable, "503")
		err.Retryable = true
		return contract.CommitResult{}, err
	}
	return s.Storage.Commit(ctx, ns, req)
}

// config.md §3 (D-680): the agent's own files follow the rule of a folder. Nothing is in sync before the first full look, a
// hub that takes nothing is an error until everything is there, also between two looks at all files, and each file counts from
// the moment it was found.
func TestStatusOfTheAgentsFiles(t *testing.T) {
	w := newWorld()
	st := &silent{Storage: w.storage.As(laptopID, "MacBook"), away: true}
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: laptopID, DeviceName: "MacBook", Kind: contract.DeviceLaptop})
	var told []contract.SyncState
	var lap *device
	lap = w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		d.Storage, d.Router = st, router
		d.OnStatus = func(ns string) { told = append(told, lap.s.Status()[0].State) }
	})
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	if got := lap.s.Status()[0]; got.State != contract.SyncSyncing || got.LastSyncAt != nil {
		t.Fatalf("before the first look: %+v", got)
	}

	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))
	found := w.clock.Now()
	for i := range 12 { // a look at all files every second time
		_ = lap.s.RunOnce(context.Background())
		got := lap.s.Status()[0]
		if got.State != contract.SyncError || got.LastError == nil || got.LastError.Code != contract.CodeUnavailable || got.PendingUploads < 1 ||
			got.OldestPendingAt == nil || *got.OldestPendingAt != found.UnixMilli() || got.LastSyncAt != nil {
			t.Fatalf("pass %d with a hub that takes nothing: %+v, oldest %v", i, got, got.OldestPendingAt)
		}
		w.clock.Advance(contract.TranscriptSyncDebounceMs * time.Millisecond)
	}
	errs := 0
	for _, s := range told {
		if s == contract.SyncError {
			errs++
		}
	}
	if errs == 0 || errs > 6 {
		t.Errorf("told %v while nothing changed", told)
	}

	st.away = false
	for range 3 {
		w.clock.Advance(debounce)
		lap.run(t)
	}
	lap.holds(t)
	got := lap.s.Status()[0]
	if got.State != contract.SyncIdle || got.LastError != nil || got.PendingUploads != 0 || got.OldestPendingAt != nil ||
		got.LastSyncAt == nil || *got.LastSyncAt != w.clock.Now().UnixMilli() {
		t.Fatalf("when all is there: %+v", got)
	}
	if told[len(told)-1] != contract.SyncIdle {
		t.Errorf("told %v, not that all is there", told)
	}

	// Without a connection lastSyncAt stays, and a newer position is news to fetch.
	router.SetState(contract.ConnConnecting)
	level := *got.LastSyncAt
	w.clock.Advance(debounce)
	if got := lap.s.Status()[0]; got.LastSyncAt == nil || *got.LastSyncAt != level {
		t.Errorf("without a connection it was level at %v, want %d", got.LastSyncAt, level)
	}
	lap.s.OnHead(ns, got.AppliedSeq+1)
	if got := lap.s.Status()[0]; got.State != contract.SyncSyncing || got.PendingDownloads != 1 {
		t.Errorf("with a newer position: %+v", got)
	}
}

// noTools is the Claude adapter on a computer whose npm is broken.
type noTools struct{ *claude.Adapter }

func (noTools) Generate(_ context.Context, lp string) ([]byte, bool, error) {
	if lp != claude.ManifestPath {
		return nil, false, nil
	}
	return nil, false, contract.NewError(contract.CodeUnavailable, "npm gave no list of its global packages")
}

// A program of the owner's that fails holds no file back: his files are level, and nobody says that the hub does not answer.
func TestStatusWithoutAListOfTools(t *testing.T) {
	w := newWorld()
	var log bytes.Buffer
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		d.Adapter = noTools{d.Adapter.(*claude.Adapter)}
		d.Logger = slog.New(slog.NewTextHandler(&log, nil))
	})
	for range 3 {
		w.clock.Advance(debounce)
		lap.run(t)
	}
	if got := lap.s.Status()[0]; got.State != contract.SyncIdle || got.LastError != nil {
		t.Fatalf("beside an npm that is broken: %+v", got)
	}
	if n := strings.Count(log.String(), "npm gave no list"); n != 1 {
		t.Errorf("%d lines in the log, want one:\n%s", n, log.String())
	}
}

// lister is a storage client that knows where the sessions of the hub were at work.
type lister struct {
	*watchedStorage
	list []contract.SessionSummary
}

func (l *lister) ListSessions(context.Context) ([]contract.SessionSummary, error) { return l.list, nil }

// is fails when the agent's files of d do not stand as state, with up files to send and down to fetch.
func (d *device) is(t *testing.T, when string, state contract.SyncState, up, down int64) {
	t.Helper()
	got := d.s.Status()[0]
	if got.State != state || got.PendingUploads != up || got.PendingDownloads != down || got.LastError != nil {
		t.Errorf("%s: %s is %s with %d to send and %d to fetch (%v), want %s with %d and %d", when, d.name, got.State, got.PendingUploads,
			got.PendingDownloads, got.LastError, state, up, down)
	}
}

// Conversations that go up in the background are only on this computer until then, and one that comes is not here yet:
// each counts as one file (config.md §3), however long the part of a day, a failed step or an open terminal makes it wait.
func TestStatusCountsTheOlderSessions(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	var told []contract.NamespaceSyncStatus
	lap.deps.OnStatus = func(string) { told = append(told, lap.s.Status()[0]) }
	lap.restart(t)
	big := strings.Repeat("words of a long conversation. ", 2000)
	for i := range 5 {
		lap.session(t, numbered(i), 30+i, prompt(t, "u1", lap.space, 1, big))
	}
	writeFile(t, filepath.Join(strings.TrimSuffix(lap.pathOf(numbered(0)), ".jsonl"), "subagents", "agent-1.jsonl"), prompt(t, "s1", lap.space, 2, "look at it"))
	lap.is(t, "before a look", contract.SyncSyncing, 0, 0)
	for range 3 {
		w.clock.Advance(debounce)
		lap.run(t)
	}
	lap.is(t, "after three looks", contract.SyncSyncing, 5, 0)

	lap.s.OlderDayMax(int64(len(big))*2 + 5000)
	lap.sync(t)
	lap.is(t, "when the part of the day is spent", contract.SyncSyncing, 4, 0) // three, and the helper's file of the first
	lap.restart(t)
	lap.s.OlderDayMax(int64(len(big))*2 + 5000)
	lap.run(t)
	lap.is(t, "after a restart", contract.SyncSyncing, 4, 0)

	// The step of the next one fails: the others go on, and it still counts.
	w.clock.Advance(day)
	failed := false
	st.before = func(_ context.Context, request string) error {
		if request == "put" && !failed {
			failed = true
			return contract.NewError(contract.CodeInvalidPath, "refused")
		}
		return nil
	}
	lap.sync(t)
	lap.is(t, "with one that failed", contract.SyncSyncing, 1, 0)
	w.clock.Advance(day)
	lap.sync(t)
	lap.is(t, "when all are up", contract.SyncIdle, 0, 0)
	if last := told[len(told)-1]; last.State != contract.SyncIdle || last.PendingUploads != 0 {
		t.Errorf("told %+v last, not that all is there", last)
	}

	mini, _ := w.watched(t, otherID, "mini")
	for range 3 {
		w.clock.Advance(debounce)
		mini.run(t)
	}
	mini.is(t, "on a computer that joined", contract.SyncSyncing, 0, 5)
	mini.sync(t)
	mini.is(t, "when all are here", contract.SyncIdle, 0, 0)

	must(t, os.RemoveAll(lap.cfg)) // the agent is gone, so nothing comes
	lap.s.OnHead(ns, w.storage.Head(ns))
	_ = lap.s.RunOnce(context.Background())
	if got := lap.s.Status()[0]; got.PendingDownloads != 0 {
		t.Errorf("without the agent: %d to fetch", got.PendingDownloads)
	}
}

// What a computer does not take by itself does not wait: a conversation in a folder that is linked on another one only.
func TestStatusLeavesOutTheFoldersOfOthers(t *testing.T) {
	for name, says := range map[string]bool{"the hub says where": true, "nobody says where": false} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap, _ := w.watched(t, laptopID, "MacBook")
			lap.session(t, oldSid, 40, prompt(t, "u1", lap.space, 1, "long ago"))
			lap.sync(t)
			agentstate.ShowDisk(t, 80<<30, 100<<30)
			mini := w.device(t, contract.DeviceLaptop, otherID, "mini", "dev/app", func(d *contract.AgentDeps) {
				p := d.Tokenizer.Profile()
				p.Spaces = map[string]string{"spc_other": p.Spaces[spaceID]}
				tok, err := agentstate.NewTokenizer(p, ownSecret)
				must(t, err)
				d.Tokenizer = tok
				if says {
					d.Storage = &lister{watchedStorage: &watchedStorage{Storage: w.storage.As(otherID, "mini"), sent: map[string][]byte{}},
						list: []contract.SessionSummary{{SessionID: oldSid, SpaceID: spaceID, Cwd: "."}}}
				}
			})
			writeFile(t, filepath.Join(mini.cfg, "settings.json"), `{"cleanupPeriodDays":365}`)
			for range 3 {
				w.clock.Advance(debounce)
				mini.sync(t)
			}
			if b := mini.s.Restore(); len(b.Sessions) != 1 || b.Sessions[0].Here {
				t.Fatalf("Restore = %+v", b)
			}
			mini.is(t, "with a conversation of another folder", contract.SyncIdle, 0, 0)
		})
	}
}

// Without room in the hub the older ones are told as what waits, once, and their lazy sets keep nothing from being level.
func TestStatusOfOlderSessionsWithoutRoom(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	for i := range 3 {
		lap.session(t, numbered(i), 30+i, prompt(t, "u1", lap.space, 1, fmt.Sprint("conversation ", i)))
		writeFile(t, filepath.Join(strings.TrimSuffix(lap.pathOf(numbered(i)), ".jsonl"), "subagents", "agent-1.jsonl"), prompt(t, "s1", lap.space, 2, "look at it"))
	}
	puts := 0
	st.before = func(_ context.Context, request string) error {
		if request == "put" {
			if puts++; puts > 1 {
				return noRoom()
			}
		}
		return nil
	}
	for range 3 {
		lap.sync(t)
		got := lap.s.Status()[0]
		if got.State != contract.SyncIdle || got.Waiting == nil || got.Waiting.Files != 2 || got.PendingUploads != 2 {
			t.Fatalf("without room: %+v, waiting %+v", got, got.Waiting)
		}
	}
	st.before = nil
	w.clock.Advance(7 * time.Hour)
	lap.sync(t)
	lap.is(t, "with room again", contract.SyncIdle, 0, 0)
}

// While a long reply runs, the files of its helpers stay here until it ends. They count from the start, also beside looks
// that send all else, and end when they are up or gone.
func TestStatusCountsTheHelpersOfALongReply(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	tool := strings.Replace(reply(t, "a1", "msg_1", lap.space, 2, toolUse("t1", "Bash", map[string]any{"command": "python train.py"})), `"end_turn"`, `"tool_use"`, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "train it")+tool)
	now := w.clock.Now()
	must(t, os.Chtimes(lap.transcriptPath(), now, now))
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	dir := strings.TrimSuffix(lap.transcriptPath(), ".jsonl")
	writeFile(t, filepath.Join(dir, "tool-results", "r1.txt"), "a long output\n")
	writeFile(t, filepath.Join(dir, "subagents", "agent-1.jsonl"), prompt(t, "s1", lap.space, 3, "look at the data"))
	writeFile(t, filepath.Join(dir, "subagents", "agent-2.jsonl"), prompt(t, "s2", lap.space, 3, "look at the loss"))
	found := int64(0)
	for i := range 6 {
		w.clock.Advance(debounce)
		lap.run(t)
		lap.is(t, "while it runs", contract.SyncSyncing, 2, 0)
		if got := lap.s.Status()[0].OldestPendingAt; got == nil || i > 0 && *got != found {
			t.Fatalf("look %d: found at %v, want %d", i, got, found)
		} else {
			found = *got
		}
		w.clock.Advance(time.Hour)
	}
	must(t, os.Remove(filepath.Join(dir, "subagents", "agent-2.jsonl")))
	lap.run(t)
	lap.is(t, "when one of them is gone", contract.SyncSyncing, 1, 0)
	lap.appendTranscript(t, toolResult(t, "r1", "t1", lap.space, "done", 4), reply(t, "a2", "msg_2", lap.space, 5, text("trained")))
	for range 5 {
		w.clock.Advance(debounce)
		lap.run(t)
	}
	lap.is(t, "after the reply", contract.SyncIdle, 0, 0)
	if _, ok := w.stored(t, "sessions/"+sid+"/dir/subagents/agent-1.jsonl"); !ok {
		t.Error("the helper's file is not in the hub")
	}
}
