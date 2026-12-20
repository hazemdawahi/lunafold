package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// D-337: a session.create that read its space's folder before the machine's space folders moved starts its agent
// there and registers its session only after that. ReleaseSpaces waits for it and releases that session with the
// others, so that it does not go on in a folder file sync has left, and the create's prompt does not run there: the
// router gives it to the session's next holder.
func TestReleaseSpacesWaitsForASessionBeingCreated(t *testing.T) {
	old, moved := t.TempDir(), t.TempDir()
	var mu sync.Mutex
	root := old
	h := newHarness(t, func(d *Deps) {
		d.Spaces = func() []contract.LocalSpace {
			mu.Lock()
			defer mu.Unlock()
			return []contract.LocalSpace{{SpaceID: spaceID, Path: root, Name: "A"}}
		}
	})
	asked, goOn := make(chan string, 1), make(chan struct{})
	var prompted atomic.Bool
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			switch m.Method {
			case "session/new":
				var params struct {
					Cwd string `json:"cwd"`
				}
				_ = json.Unmarshal(m.Params, &params)
				asked <- params.Cwd
				<-goOn
				s.reply(m.ID, map[string]any{"sessionId": sidB})
			case "session/prompt":
				prompted.Store(true)
				s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
			default:
				s.reply(m.ID, map[string]any{})
			}
		})
	}
	h.mustAck(h.createMsg("req_1", "", "hello"))
	select {
	case cwd := <-asked:
		if want := filepath.Join(old, "new", "dir"); cwd != want {
			t.Fatalf("the agent started in %s, want %s", cwd, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the create did not start its agent")
	}

	// The space's folder moves while the create's agent starts in the old one.
	mu.Lock()
	root = moved
	mu.Unlock()
	done := make(chan []string, 1)
	go func() {
		done <- h.e.ReleaseSpaces([]string{spaceID}, contract.ContinuationAgentRestarted, 30*time.Second)
	}()
	select {
	case ids := <-done:
		t.Fatalf("ReleaseSpaces returned %v while a session was being created in the space that moved", ids)
	case <-time.After(300 * time.Millisecond):
	}
	close(goOn)
	var ids []string
	select {
	case ids = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("ReleaseSpaces did not return after the create registered its session")
	}
	if !slices.Equal(ids, []string{sidB}) {
		t.Fatalf("ReleaseSpaces released %v, want the session that was being created, %s", ids, sidB)
	}
	if rel := h.waitRelease(sidB); rel.Continuation.Reason != contract.ContinuationAgentRestarted {
		t.Errorf("the session was released with %+v, want reason agent_restarted", rel.Continuation)
	}
	time.Sleep(100 * time.Millisecond)
	if prompted.Load() {
		t.Error("the create's prompt ran in the folder the space moved from")
	}
}

// D-337: a session.create waits for the agent software first (Prepare: minutes at a machine's first start, the time
// in which a first init's laptop says hello). When the space's folder moves meanwhile, the agent starts in the new
// folder, not in the one the create saw when it came.
func TestCreateReadsItsFolderOnceTheAgentSoftwareIsThere(t *testing.T) {
	old, moved := t.TempDir(), t.TempDir()
	var mu sync.Mutex
	root := old
	preparing, prepared := make(chan struct{}), make(chan struct{})
	h := newHarness(t, func(d *Deps) {
		d.Spaces = func() []contract.LocalSpace {
			mu.Lock()
			defer mu.Unlock()
			return []contract.LocalSpace{{SpaceID: spaceID, Path: root, Name: "A"}}
		}
		d.Prepare = func(context.Context) error {
			close(preparing)
			<-prepared
			return nil
		}
	})
	asked := make(chan string, 1)
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			if m.Method == "session/new" {
				var params struct {
					Cwd string `json:"cwd"`
				}
				_ = json.Unmarshal(m.Params, &params)
				asked <- params.Cwd
				s.reply(m.ID, map[string]any{"sessionId": sidB})
				return
			}
			s.reply(m.ID, map[string]any{})
		})
	}
	h.mustAck(h.createMsg("req_1", "", ""))
	select {
	case <-preparing:
	case <-time.After(10 * time.Second):
		t.Fatal("the create did not wait for the agent software")
	}
	mu.Lock()
	root = moved
	mu.Unlock()
	close(prepared)
	select {
	case cwd := <-asked:
		if want := filepath.Join(moved, "new", "dir"); cwd != want {
			t.Errorf("the agent started in %s, want the space's folder after the move: %s", cwd, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the create did not start its agent")
	}
}
