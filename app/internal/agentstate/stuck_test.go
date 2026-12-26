package agentstate_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Nothing waits while it holds the lock that a closing lid needs (state.md §13.6, D-602).

// soon runs fn and fails when it takes longer than a second.
func soon(t *testing.T, what string, fn func() error) {
	t.Helper()
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- fn() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("%s does not come back", what)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("%s took %v", what, took)
	}
}

// An npm that never answers holds up neither the last reply of a session that moves nor what the router hears of it.
func TestAnNpmThatNeverAnswersHoldsNobodyUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newWorld()
	slow := slowTools{asked: make(chan struct{}, 8), answer: make(chan struct{})}
	tools := `{"name":"typescript","version":"5.6.3"}`
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		slow.toolsAdapter = toolsAdapter{d.Adapter.(*claude.Adapter), &tools, w.clock}
		d.Adapter = slow
	})
	lap.lease(1, "")
	first := prompt(t, "u1", lap.space, 1, "build it")
	lap.writeTranscript(t, first)
	pass := make(chan error, 1)
	go func() { pass <- lap.s.RunOnce(ctx) }()
	<-slow.asked
	last := reply(t, "a1", "msg_1", lap.space, 2, text("the last reply"))
	lap.appendTranscript(t, last)
	soon(t, "FlushSession", func() error { _, err := lap.s.FlushSession(ctx, sid, 1); return err })
	soon(t, "Registrations", func() error { _, err := lap.s.Registrations(ctx); return err })
	lap.wantStored(t, "beside npm", first+last)
	close(slow.answer)
	must(t, <-pass)
}

// A router that only answers 503, as the storage client meets it.
type away struct {
	*httptest.Server
	asked chan struct{}
}

func routerAway(t *testing.T, body string) *away {
	t.Helper()
	a := &away{asked: make(chan struct{}, 1)}
	a.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(rw, body)
		select {
		case a.asked <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(a.Close)
	return a
}

func (a *away) storage(t *testing.T, clock contract.Clock) contract.Storage {
	return storageOver(t, a.URL, clock, nil)
}

func storageOver(t *testing.T, url string, clock contract.Clock, client *http.Client) contract.Storage {
	t.Helper()
	st, err := lfsync.NewStorage(lfsync.StorageOptions{BaseURL: url, UserAgent: "test", Clock: clock, HTTPClient: client,
		Token: func(context.Context) (string, error) { return "test", nil }})
	must(t, err)
	return st
}

const unavailable = `{"error":{"code":"unavailable","message":"the router is away","retryable":true}}`

func TestARouterThatOnlyAnswers503HoldsNobodyUp(t *testing.T) {
	ctx := context.Background()
	hub := routerAway(t, unavailable)
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		d.Storage, d.Clock = hub.storage(t, contract.SystemClock), contract.SystemClock
	})
	lap.lease(1, "")
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))
	pass := make(chan error, 1)
	go func() { pass <- lap.s.RunOnce(ctx) }()
	<-hub.asked
	soon(t, "Registrations", func() error {
		regs, err := lap.s.Registrations(ctx)
		if len(regs) != 1 {
			t.Errorf("registrations %+v", regs)
		}
		return err
	})
	// Those that do not end the pass wait no longer than their caller does.
	for what, call := range map[string]func(ctx context.Context) error{
		"Apply":          func(ctx context.Context) error { _, err := lap.s.Apply(ctx); return err },
		"Upload":         func(ctx context.Context) error { return lap.s.Upload(ctx, sid, contract.UploadResume) },
		"OnStaleEpoch":   func(ctx context.Context) error { return lap.s.OnStaleEpoch(ctx, sid, 2) },
		"PrepareSession": func(ctx context.Context) error { return lap.s.PrepareSession(ctx, sid, 1, contract.ResumeFrom{}, true) },
	} {
		soon(t, what, func() error {
			short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			if call(short) == nil {
				t.Errorf("%s worked", what)
			}
			return nil
		})
	}
	select {
	case err := <-pass:
		t.Fatalf("the pass ended before the flush: %v", err)
	default:
	}
	// The flush has the lock as soon as the pass is over.
	flush, cancel := context.WithCancel(ctx)
	flushed := make(chan struct{})
	go func() { defer close(flushed); _, _ = lap.s.FlushSession(flush, sid, 1) }()
	soon(t, "the pass", func() error { return <-pass })
	cancel()
	<-flushed
}

// Without a flush the pass ends two minutes after its first call that failed, and at once when the router asks for a
// longer wait. The status says why.
func TestAPassGivesUpARouterThatIsAway(t *testing.T) {
	for name, c := range map[string]struct {
		body  string
		waits bool
	}{
		"it only fails":             {unavailable, true},
		"it asks for a longer wait": {`{"error":{"code":"unavailable","message":"later","retryable":true,"retryAfterMs":600000}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { // the time stands still while somebody works
				w := newWorld()
				lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
					d.Storage, d.Clock = storageOver(t, "http://router.test", contract.SystemClock, &http.Client{Transport: always(c.body)}), contract.SystemClock
				})
				lap.lease(1, "")
				lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))
				start := time.Now()
				if err := lap.s.RunOnce(context.Background()); !contract.IsCode(err, contract.CodeUnavailable) {
					t.Errorf("RunOnce = %v", err)
				}
				if took := time.Since(start); took > contract.SyncCallGiveUpMs*time.Millisecond || c.waits && took < time.Minute || !c.waits && took > time.Second {
					t.Errorf("the pass took %v", took)
				}
				if st := lap.s.Status()[0]; st.LastError == nil || st.LastError.Code != contract.CodeUnavailable {
					t.Errorf("the status says %+v", st.LastError)
				}
			})
		})
	}
}

// always answers every request with 503 and itself, without a network.
type always string

func (body always) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
}

// keys notes the idempotency keys of the commits.
type keys struct {
	contract.Storage
	last atomic.Pointer[string]
}

func (k *keys) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	k.last.Store(&req.IdempotencyKey)
	return k.Storage.Commit(ctx, ns, req)
}

// The router refuses a key that is a day old. A computer whose clock is a day off saves its conversation all the same.
func TestKeysFollowTheRoutersClock(t *testing.T) {
	for _, off := range []time.Duration{-25 * time.Hour, 25 * time.Hour} {
		w := newWorld() // the computer's clock
		hub := &keys{Storage: w.storage.As(laptopID, "MacBook")}
		var router *fakes.Router
		lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
			d.Storage, router = hub, d.Router.(*fakes.Router)
			router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: laptopID, DeviceName: "MacBook", Kind: contract.DeviceLaptop,
				ServerTime: w.clock.Now().Add(-off).UnixMilli()})
		})
		lap.lease(1, "")
		lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))
		for i := range 3 { // one offset for each welcome: later passes do not take it again
			lap.appendTranscript(t, reply(t, "a"+string(rune('1'+i)), "msg_"+string(rune('1'+i)), lap.space, 2+i, text("on")))
			lap.run(t)
			want := contract.NewULID(w.clock.Now().Add(-off))[:10]
			if key := *hub.last.Load(); key[:10] != want {
				t.Errorf("clock %v off, pass %d: key %s, want the time %s", off, i, key, want)
			}
			w.clock.Advance(time.Hour)
		}
	}
}

// A memory folder that is away or a new one deletes nothing; what the owner deletes goes everywhere (state.md §13.1, D-601).
func TestAReplacedConfigFolderKeepsTheMemory(t *testing.T) {
	const lp = "memory/" + spaceID + "/_root/MEMORY.md"
	memory := func(d *device) string {
		return filepath.Join(d.cfg, "projects", d.a.ProjectDirName(d.space), "memory", "MEMORY.md")
	}
	bak := func(d *device) string { return filepath.Join(d.home, "claude.bak") }
	for name, c := range map[string]struct {
		change  func(t *testing.T, lap *device)
		deletes bool
	}{
		"moved aside, and a new one": {change: func(t *testing.T, lap *device) {
			must(t, os.Rename(lap.cfg, bak(lap)))
			must(t, os.MkdirAll(lap.cfg, 0o700))
		}},
		"moved aside, and one with new files": {change: func(t *testing.T, lap *device) {
			must(t, os.Rename(lap.cfg, bak(lap)))
			lap.writeConfig(t, map[string]string{"CLAUDE.md": "new\n", "settings.json": `{"model":"opus"}`})
		}},
		"missing": {change: func(t *testing.T, lap *device) { must(t, os.Rename(lap.cfg, bak(lap))) }},
		"a link whose target is away": {change: func(t *testing.T, lap *device) {
			must(t, os.Rename(lap.cfg, bak(lap)))
			agentstate.MakeSymlink(t, filepath.Join(lap.home, "disk", "claude"), lap.cfg)
		}},
		"not readable": {change: func(t *testing.T, lap *device) {
			must(t, os.Chmod(filepath.Join(lap.cfg, "projects"), 0))
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(lap.cfg, "projects"), 0o700) })
		}},
		"emptied": {change: func(t *testing.T, lap *device) {
			es, err := os.ReadDir(lap.cfg)
			must(t, err)
			for _, e := range es {
				must(t, os.RemoveAll(filepath.Join(lap.cfg, e.Name())))
			}
		}},
		"the workspace is not linked here any more": {change: func(t *testing.T, lap *device) {
			p := lap.tok.Profile()
			p.Spaces = nil
			tok, err := agentstate.NewTokenizer(p, ownSecret)
			must(t, err)
			lap.deps.Tokenizer = tok
			lap.restart(t)
			must(t, os.Remove(memory(lap)))
		}},
		"the owner deleted the file": {deletes: true, change: func(t *testing.T, lap *device) { must(t, os.Remove(memory(lap))) }},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			w := newWorld()
			lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
			srv := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
			lap.writeConfig(t, map[string]string{"CLAUDE.md": "always use pnpm\n", "skills/deploy/SKILL.md": "how to deploy\n"})
			writeFile(t, memory(lap), "a year of project memory\n")
			must(t, lap.s.SyncConfig(ctx))
			must(t, srv.s.SyncConfig(ctx))
			if _, err := os.Stat(memory(srv)); err != nil {
				t.Fatal("the memory is not on the server before the change")
			}
			c.change(t, lap)
			look := func(wait time.Duration) {
				w.clock.Advance(wait)
				_ = lap.s.SyncConfig(ctx) // a folder that cannot be read may be an error
				must(t, srv.s.SyncConfig(ctx))
			}
			there := func() bool {
				_, stored := w.stored(t, lp)
				_, err := os.Stat(memory(srv))
				if stored != (err == nil) {
					t.Fatalf("stored %v, on the server %v", stored, err)
				}
				return stored
			}
			look(3 * time.Second)
			if !there() {
				t.Fatal("deleted at the first look")
			}
			for range 3 { // the later ones know the new folder
				look(goneWait)
			}
			if there() == c.deletes {
				t.Errorf("deleted: %v, want %v", !c.deletes, c.deletes)
			}
			if ws := lap.s.Warnings(); len(ws) != 0 && name != "not readable" {
				t.Errorf("warnings %+v", ws)
			}
			if _, err := os.Stat(bak(lap)); err == nil { // the folder comes back
				must(t, os.RemoveAll(lap.cfg))
				must(t, os.Rename(bak(lap), lap.cfg))
				look(3 * time.Second)
				look(goneWait)
				if !there() {
					t.Error("deleted when the folder was back")
				}
				lap.restart(t)
				must(t, os.Remove(memory(lap)))
				look(3 * time.Second)
				look(goneWait)
				if there() {
					t.Error("a memory file that the owner deleted afterwards is still there")
				}
			}
		})
	}
}

// A file of the memory in another folder than the one before never replaces the stored one: it goes beside it, and the memory
// comes back into the folder. Two computers and a server.
func TestMemoryInAnotherFolderReplacesNothing(t *testing.T) {
	ctx := context.Background()
	const lp = "memory/" + spaceID + "/_root/MEMORY.md"
	const year, more, fresh = "a year of memory\n", "a year of memory\nand what the second computer learned\n", "one line\n"
	memory := func(d *device) string {
		return filepath.Join(d.cfg, "projects", d.a.ProjectDirName(d.space), "memory", "MEMORY.md")
	}
	bak := func(p string) string { return p + ".bak" }
	aside := func(t *testing.T, p string) { must(t, os.Rename(p, bak(p))) }
	back := func(t *testing.T, p string) {
		must(t, os.RemoveAll(p))
		must(t, os.Rename(bak(p), p))
	}
	type looks func(wait time.Duration)
	for name, c := range map[string]struct {
		step   func(t *testing.T, lap, pc *device, look looks)
		want   string // the memory at the end, everywhere; "": it is gone
		beside string // the conflict copy
	}{
		"moved aside, and a new file at once": {want: year, beside: fresh, step: func(t *testing.T, lap, _ *device, _ looks) {
			aside(t, lap.cfg)
			writeFile(t, memory(lap), fresh)
		}},
		"moved aside, and a new file a look later": {want: year, beside: fresh, step: func(t *testing.T, lap, _ *device, look looks) {
			aside(t, lap.cfg)
			must(t, os.MkdirAll(lap.cfg, 0o700))
			look(3 * time.Second)
			writeFile(t, memory(lap), fresh)
		}},
		"emptied, and a new file a look later": {want: year, beside: fresh, step: func(t *testing.T, lap, _ *device, look looks) {
			es, err := os.ReadDir(lap.cfg)
			must(t, err)
			for _, e := range es {
				must(t, os.RemoveAll(filepath.Join(lap.cfg, e.Name())))
			}
			look(3 * time.Second)
			writeFile(t, memory(lap), fresh)
		}},
		"only the projects moved aside, and a new file": {want: year, beside: fresh, step: func(t *testing.T, lap, _ *device, _ looks) {
			aside(t, filepath.Join(lap.cfg, "projects"))
			writeFile(t, memory(lap), fresh)
		}},
		"only the projects removed": {want: year, step: func(t *testing.T, lap, _ *device, _ looks) {
			must(t, os.RemoveAll(filepath.Join(lap.cfg, "projects")))
		}},
		"only this project's folder moved aside, and a new file": {want: year, beside: fresh, step: func(t *testing.T, lap, _ *device, _ looks) {
			aside(t, filepath.Dir(filepath.Dir(memory(lap))))
			writeFile(t, memory(lap), fresh)
		}},
		"only this project's folder removed": {want: year, step: func(t *testing.T, lap, _ *device, _ looks) {
			must(t, os.RemoveAll(filepath.Dir(filepath.Dir(memory(lap)))))
		}},
		"put back after an hour with a new folder": {want: more, beside: year, step: func(t *testing.T, lap, pc *device, look looks) {
			aside(t, lap.cfg)
			must(t, os.MkdirAll(lap.cfg, 0o700))
			look(3 * time.Second)
			writeFile(t, memory(pc), more)
			look(time.Hour)
			look(time.Minute)
			back(t, lap.cfg)
		}},
		"put back after an hour without any": {want: more, step: func(t *testing.T, lap, pc *device, look looks) {
			aside(t, lap.cfg)
			look(3 * time.Second)
			writeFile(t, memory(pc), more)
			look(time.Hour)
			if _, err := os.Stat(lap.cfg); err == nil {
				t.Error("a config folder was made in the place of the one that is away")
			}
			back(t, lap.cfg)
		}},
		"deleted elsewhere while the folder was away": {step: func(t *testing.T, lap, pc *device, look looks) {
			aside(t, lap.cfg)
			look(3 * time.Second)
			must(t, os.Remove(memory(pc)))
			look(goneWait)
			look(goneWait)
			back(t, lap.cfg)
		}},
		"an ordinary change after a start": {want: fresh, step: func(t *testing.T, lap, _ *device, _ looks) {
			lap.restart(t)
			writeFile(t, memory(lap), fresh)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
			pc := w.device(t, contract.DeviceLaptop, "dev_pc", "PC", "code/app")
			srv := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
			look := func(wait time.Duration) {
				w.clock.Advance(wait)
				for _, d := range []*device{lap, pc, srv, lap} {
					must(t, d.s.SyncConfig(ctx))
				}
			}
			must(t, os.RemoveAll(pc.cfg)) // no agent ran there yet: the memory comes before it
			writeFile(t, memory(lap), year)
			look(3 * time.Second)
			look(3 * time.Second)
			if _, err := os.Stat(memory(pc)); err != nil {
				t.Fatal("the memory is not on the second computer before the change")
			}
			c.step(t, lap, pc, look)
			look(3 * time.Second)
			look(goneWait)
			look(goneWait)
			if got, _ := w.stored(t, lp); got != c.want {
				t.Errorf("stored %q, want %q", got, c.want)
			}
			for _, d := range []*device{lap, pc, srv} {
				if got, _ := os.ReadFile(memory(d)); string(got) != c.want {
					t.Errorf("%s has %q, want %q", d.name, got, c.want)
				}
			}
			beside := ""
			for _, p := range w.storedUnder(t, "memory/") {
				if p != lp {
					got, _ := w.stored(t, p)
					beside += got
				}
			}
			if beside != c.beside {
				t.Errorf("beside it %q, want %q", beside, c.beside)
			}
		})
	}
}
