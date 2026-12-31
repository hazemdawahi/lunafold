package control

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
)

type fakeBackend struct {
	held      []contract.HeldDeletes
	answers   []contract.HeldDeletesAnswer
	mu        sync.Mutex
	status    contract.DaemonStatus
	watchers  map[int]func()
	next      int
	mode      contract.Mode
	modeErr   error
	hookEvent string
	hookInput string
	hookPID   int64
	scopes    []string
	flushNS   *string
	shutdowns int
	wr        *engine.Wrappers
	power     []contract.PowerEventKind
	online    []bool
	pausedTo  time.Time
	look      []LookItem
	nots      []string // ids
	asked     []string // of projects
}

func (b *fakeBackend) Projects(context.Context) contract.LocalProjects {
	return contract.LocalProjects{Projects: []contract.LocalProject{{SpaceID: "spc_1", Path: "shop/site", Name: "site", Place: contract.PlaceHere}}}
}

func (b *fakeBackend) KeepProject(_ context.Context, r contract.LocalProjectRequest) (contract.KeepAnswer, error) {
	if r.Path != "shop/site" {
		return contract.KeepAnswer{}, contract.NewError(contract.CodeNotFound, "no such project")
	}
	b.asked = append(b.asked, "keep "+r.SpaceID+" "+r.Path)
	return contract.KeepAnswer{State: contract.KeepRefused, Reason: contract.KeepReasonSession, DeviceName: "gpu-box"}, nil
}

func (b *fakeBackend) SyncAgain(_ context.Context, r contract.LocalProjectRequest) error {
	b.asked = append(b.asked, "sync "+r.SpaceID+" "+r.Path)
	return contract.NewError(contract.CodeUnavailable, "Your hub does not answer. Try again.")
}

func (b *fakeBackend) Status(context.Context) contract.DaemonStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status
}

func (b *fakeBackend) WatchStatus(fn func()) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.next
	b.next++
	b.watchers[id] = fn
	return func() {
		b.mu.Lock()
		delete(b.watchers, id)
		b.mu.Unlock()
	}
}

func (b *fakeBackend) setVersion(v string) {
	b.mu.Lock()
	b.status.Version = v
	fns := make([]func(), 0, len(b.watchers))
	for _, fn := range b.watchers {
		fns = append(fns, fn)
	}
	b.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (b *fakeBackend) SetMode(_ context.Context, m contract.Mode) (contract.ModeResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.modeErr != nil {
		return contract.ModeResponse{}, b.modeErr
	}
	b.mode = m
	return contract.ModeResponse{Mode: m, ChangedAt: 1234}, nil
}

func (b *fakeBackend) Back(context.Context) Back { return Back{Tools: "none"} }

func (b *fakeBackend) BackLook(context.Context) []LookItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.look
}

func (b *fakeBackend) BackLookNot(_ context.Context, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nots = append(b.nots, id)
	return nil
}

func (b *fakeBackend) BackLookYes(_ context.Context, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.look) == 0 || b.look[0].ID != id {
		return contract.NewError(contract.CodeConflict, "something of it changed")
	}
	b.look = b.look[1:]
	return nil
}

func (b *fakeBackend) Sessions(context.Context) ([]contract.SessionSummary, error) { return nil, nil }

func (b *fakeBackend) Hook(_ context.Context, event string, input json.RawMessage, pid int64) (contract.HookReply, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hookEvent, b.hookInput, b.hookPID = event, string(input), pid
	out := `{"decision":"block"}`
	return contract.HookReply{ExitCode: 2, Stdout: &out}, nil
}

func (b *fakeBackend) BringValues(context.Context) (Brought, error) {
	return Brought{Files: []contract.ValuesFileRef{{ValuesProject: contract.ValuesProject{SpaceID: "spc_A", Root: "shop"}, Name: ".env"}}}, nil
}

func (b *fakeBackend) Wrappers() WrapperRegistry { return b.wr }

func (b *fakeBackend) Flush(_ context.Context, r contract.FlushRequest) (contract.FlushResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.flushNS = r.Namespace
	res := contract.FlushResponse{Heads: map[string]int64{"spc_A": 12}}
	if r.Folder != nil {
		res.Applied = map[string]int64{"spc_A": 14}
		res.Pending = &contract.FlushPending{Count: 1, Files: []contract.FlushFile{{Path: *r.Folder + "/a"}}}
		res.Data = r.Data
	}
	return res, nil
}

func (b *fakeBackend) Applied(_ context.Context, ns, folder string) (contract.AppliedResponse, error) {
	return contract.AppliedResponse{Seq: 9, Holds: ns + ":" + folder, Refused: &contract.RefusedFile{Path: "app/lib.py", Rule: "no_permission"}}, nil
}

func (b *fakeBackend) Results(_ context.Context, r contract.SyncResultsRequest) (out contract.SyncResultsResponse, err error) {
	if r.Check {
		out.Refused = &contract.RefusedResult{Path: r.Paths[0], Why: contract.ResultBuiltin}
	} else {
		out.Missing = &contract.MissingResults{Count: len(r.Paths), Path: r.Namespace + ":" + r.Folder}
	}
	return out, nil
}

func (b *fakeBackend) scope(action string, id *string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	v := "all"
	if id != nil {
		v = *id
	}
	b.scopes = append(b.scopes, action+":"+v)
	return nil
}

func (b *fakeBackend) Pause(_ context.Context, id *string, until time.Time) error {
	b.mu.Lock()
	b.pausedTo = until
	b.mu.Unlock()
	return b.scope("pause", id)
}
func (b *fakeBackend) Resume(_ context.Context, id *string) error { return b.scope("resume", id) }
func (b *fakeBackend) Rescan(_ context.Context, id *string) error {
	if id != nil && *id == "spc_missing" {
		return contract.NewError(contract.CodeNotFound, "no such space")
	}
	return b.scope("rescan", id)
}

func (b *fakeBackend) Seen(context.Context) error { return nil }

func (b *fakeBackend) ReadChanges(_ context.Context, id *string) error { return b.scope("read", id) }

func (b *fakeBackend) HeldDeletes(context.Context) ([]contract.HeldDeletes, error) {
	return b.held, nil
}
func (b *fakeBackend) AnswerDeletes(_ context.Context, a contract.HeldDeletesAnswer) (contract.HeldDeletesDone, error) {
	b.answers = append(b.answers, a)
	return contract.HeldDeletesDone{Files: 3}, nil
}

func (b *fakeBackend) RejectGuard(_ context.Context, id string) (contract.GuardConfirmation, error) {
	if id != "gc_1" {
		return contract.GuardConfirmation{}, contract.NewError(contract.CodeNotFound, "no such guard")
	}
	return contract.GuardConfirmation{ConfirmationID: id, Namespace: "spc_1", Reason: "mass_delete", State: "rejected", DeleteCount: 40}, nil
}

// config.md §3 (D-681): a pause ends after forMs, without it after syncPauseMs, and never lasts longer than syncPauseMaxMs.
func TestSyncPauseRoute(t *testing.T) {
	b := &fakeBackend{watchers: map[int]func(){}, wr: newRegistry()}
	h := (&Server{Backend: b}).Handler()
	for body, want := range map[string]int64{`{"spaceId":null}`: contract.SyncPauseMs, `{"spaceId":"spc_1","forMs":1800000}`: 1_800_000,
		`{"spaceId":null,"forMs":86400000}`: contract.SyncPauseMaxMs, `{"spaceId":null,"forMs":0}`: 0, `{"spaceId":null,"forMs":86400001}`: 0} {
		b.pausedTo = time.Time{}
		rec, before := httptest.NewRecorder(), time.Now()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/sync/pause", strings.NewReader(body)))
		if want == 0 {
			var e contract.ErrorResponse
			if rec.Code != http.StatusUnprocessableEntity || json.Unmarshal(rec.Body.Bytes(), &e) != nil || e.Error.Code != contract.CodeInvalidRequest ||
				e.Error.Details["field"] != "forMs" || !b.pausedTo.IsZero() {
				t.Errorf("%s: %d %s, paused until %v", body, rec.Code, rec.Body, b.pausedTo)
			}
			continue
		}
		length := time.Duration(want) * time.Millisecond
		if rec.Code != http.StatusNoContent || b.pausedTo.Before(before.Add(length)) || b.pausedTo.After(time.Now().Add(length)) {
			t.Errorf("%s: %d %s, paused for %v", body, rec.Code, rec.Body, b.pausedTo.Sub(before))
		}
	}
}

// config.md §3: /v1/sync/deletes names the deletes that wait, and takes the owner's yes or his no.
func TestSyncDeletesRoute(t *testing.T) {
	b := &fakeBackend{watchers: map[int]func(){}, wr: newRegistry(), held: []contract.HeldDeletes{}}
	h := (&Server{Backend: b}).Handler()
	do := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/v1/sync/deletes", strings.NewReader(body)))
		return rec
	}
	if rec := do(http.MethodGet, ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"deletes":[]}` {
		t.Fatalf("none: %d %s", rec.Code, rec.Body)
	}
	b.held = []contract.HeldDeletes{{Text: contract.HeldDeletesText{SpaceID: "spc_1", Count: 60, SHA256: "ab"}}}
	var all contract.HeldDeletesResponse
	if rec := do(http.MethodGet, ""); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &all) != nil || len(all.Deletes) != 1 || all.Deletes[0].Text != b.held[0].Text {
		t.Fatalf("one: %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPost, `{"spaceId":"spc_1"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"files":3`) || len(b.answers) != 1 || b.answers[0].Yes != nil {
		t.Fatalf("no: %d %s %+v", rec.Code, rec.Body, b.answers)
	}
}

// config.md §3: POST /v1/sync/reject answers GuardRejectResponse; errors pass through.
func TestSyncRejectRoute(t *testing.T) {
	h := (&Server{Backend: &fakeBackend{watchers: map[int]func(){}, wr: newRegistry()}}).Handler()
	do := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/sync/reject", strings.NewReader(body)))
		return rec
	}
	var res contract.GuardRejectResponse
	if rec := do(`{"confirmationId":"gc_1"}`); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &res) != nil || res.Guard.State != "rejected" {
		t.Fatalf("reject: %d %s", rec.Code, rec.Body)
	}
	if rec := do(`{"confirmationId":"gc_9"}`); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found") {
		t.Fatalf("unknown guard: %d %s", rec.Code, rec.Body)
	}
	if rec := do(`{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("no id: %d", rec.Code)
	}
}

func (b *fakeBackend) Ports(context.Context) (contract.PortsStatus, error) {
	return contract.PortsStatus{Machines: []contract.MachinePorts{{DeviceID: "dev_m", Name: "build-box", Online: true}}, Forwards: []contract.Forward{}}, nil
}

func (b *fakeBackend) OpenPort(_ context.Context, port int) (contract.Forward, error) {
	return contract.Forward{ForwardID: "fwd_1", Port: port, LocalPort: &port, State: contract.ForwardOpen}, nil
}

func (b *fakeBackend) ClosePort(_ context.Context, port int) error {
	if port != 3000 {
		return contract.Errorf(contract.CodeNotFound, "port %d is not open", port)
	}
	return nil
}

// config.md §3: the ports routes and the client of `lunafold ports`; only a real port number reaches the daemon.
func TestPortsRoutes(t *testing.T) {
	c, ctx := start(t, false).client, context.Background()
	if st, err := c.Ports(ctx); err != nil || len(st.Machines) != 1 || st.Machines[0].Ports != nil || st.Forwards == nil {
		t.Fatalf("ports %+v %v", st, err)
	}
	if f, err := c.OpenPort(ctx, 3000); err != nil || f.Port != 3000 || f.LocalPort == nil || *f.LocalPort != 3000 {
		t.Fatalf("open %+v %v", f, err)
	}
	if err := c.ClosePort(ctx, 3000); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := c.ClosePort(ctx, 3001); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("close a port that is not open: %v", err)
	}
	for _, port := range []int{0, -1, 65536} {
		if _, err := c.OpenPort(ctx, port); !contract.IsCode(err, contract.CodeBadRequest) {
			t.Errorf("open %d: %v", port, err)
		}
		if err := c.ClosePort(ctx, port); !contract.IsCode(err, contract.CodeBadRequest) {
			t.Errorf("close %d: %v", port, err)
		}
	}
}

// config.md §3: what waits for the owner's look, and his yes to one item.
func TestBackLookRoutes(t *testing.T) {
	h := (&Server{Backend: &fakeBackend{watchers: map[int]func(){}, wr: newRegistry()}}).Handler()
	do := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/v1/back/look", strings.NewReader(body)))
		return rec
	}
	if rec := do(http.MethodGet, ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("nothing waits: %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPost, `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("no id: %d", rec.Code)
	}

	e, ctx := start(t, false), context.Background()
	item := LookItem{ID: "a1", Project: "shop", Why: "it waits.", Command: "npm ci", Scripts: []LookScript{{Name: "postinstall", Line: "node make.js"}},
		Hosts: []string{"npm.example.com"}, Files: []string{"package.json"}, More: 2}
	e.b.mu.Lock()
	e.b.look = []LookItem{item}
	e.b.mu.Unlock()
	if items, err := e.client.BackLook(ctx); err != nil || !reflect.DeepEqual(items, []LookItem{item}) {
		t.Fatalf("%+v %v", items, err)
	}
	if err := e.client.BackLookYes(ctx, "a0"); !contract.IsCode(err, contract.CodeConflict) || err.(*contract.Error).Status != http.StatusConflict {
		t.Fatalf("a yes to what changed: %v", err)
	}
	if err := e.client.BackLookNot(ctx, "a1"); err != nil || !slices.Equal(e.b.nots, []string{"a1"}) {
		t.Fatalf("a no: %v, %q", err, e.b.nots)
	}
	if err := e.client.BackLookYes(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if items, err := e.client.BackLook(ctx); err != nil || len(items) != 0 {
		t.Fatalf("%+v %v", items, err)
	}
}

// auth.md §4.1: a body over controlBodyMaxBytes is refused with 413 too_large naming the limit.
func TestBodyLimit(t *testing.T) {
	h := (&Server{Backend: &fakeBackend{watchers: map[int]func(){}, wr: newRegistry()}}).Handler()
	body := `{"confirmationId":"gc_1","pad":"` + strings.Repeat("x", contract.ControlBodyMaxBytes) + `"}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/sync/reject", strings.NewReader(body)))
	var res contract.ErrorResponse
	if rec.Code != http.StatusRequestEntityTooLarge || json.Unmarshal(rec.Body.Bytes(), &res) != nil || res.Error.Code != contract.CodeTooLarge ||
		res.Error.Details["limitName"] != "controlBodyMaxBytes" {
		t.Fatalf("over the limit: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/sync/reject", strings.NewReader(body[:contract.ControlBodyMaxBytes-2]+`"}`)))
	if rec.Code == http.StatusRequestEntityTooLarge {
		t.Fatal("a body at the limit was refused")
	}
}

func (b *fakeBackend) Whose(_ context.Context, id string) (Whose, error) {
	switch id {
	case "dev_mine":
		return Whose{}, nil
	case "dev_other":
		return Whose{Name: "build box", Place: "i-1, eu-west-1"}, nil
	}
	return Whose{}, contract.NewError(contract.CodeNotFound, "no such server")
}

func (b *fakeBackend) SayMine(_ context.Context, id string, saw Whose) error {
	if id != "dev_other" || saw != (Whose{Name: "build box", Place: "i-1, eu-west-1"}) {
		return contract.NewError(contract.CodeInvalidRequest, "refused").WithDetails(map[string]any{"class": "not_adopted", "message": ""})
	}
	return nil
}

func (b *fakeBackend) Doctor(context.Context) ([]contract.DoctorCheck, error) {
	return []contract.DoctorCheck{{ID: "hooks", OK: true, Severity: "info", Message: "installed"}}, nil
}

func (b *fakeBackend) Shutdown() {
	b.mu.Lock()
	b.shutdowns++
	b.mu.Unlock()
}

func (b *fakeBackend) Power(k contract.PowerEventKind) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.power = append(b.power, k)
	return nil
}

func (b *fakeBackend) Network(on bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.online = append(b.online, on)
	return nil
}

func newRegistry() *engine.Wrappers {
	r := testrouter.New()
	clk := fakes.NewClock(time.Now())
	lm := leases.New(leases.Config{Router: r, Clock: clk})
	e := engine.New(engine.Deps{Router: r, Leases: lm, Events: events.New(events.Config{Router: r, Leases: lm, Clock: clk}), Adapter: fakes.NewAdapter(), Clock: clk})
	return e.Wrappers()
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "lfc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

type env struct {
	b      *fakeBackend
	client *Client
	sock   string
	stop   func()
}

func start(t *testing.T, testHooks bool) *env {
	t.Helper()
	sock := filepath.Join(shortDir(t), "run", "daemon.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBackend{watchers: map[int]func(){}, wr: newRegistry(), status: contract.DaemonStatus{Version: "1"}}
	srv := &Server{Backend: b, StatusEvery: 100 * time.Millisecond, Ping: time.Hour}
	if testHooks {
		srv.Test = b
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	}
	t.Cleanup(stop)
	return &env{b: b, client: NewClient(sock), sock: sock, stop: stop}
}

func TestSocketPermissionsAndSingleDaemon(t *testing.T) {
	e := start(t, false)
	st, err := os.Stat(e.sock)
	private := runtime.GOOS != "windows" // there TestSocketInheritsTheAccessList
	if err != nil || private && st.Mode().Perm() != 0o600 || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket mode %v %v", st.Mode(), err)
	}
	if dir, _ := os.Stat(filepath.Dir(e.sock)); private && dir.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", dir.Mode())
	}
	if _, err := Listen(e.sock); !contract.IsCode(err, contract.CodeAlreadyExists) {
		t.Fatalf("second daemon: %v", err)
	}
	e.stop()
	// A stale socket file (daemon gone) is replaced.
	if err := os.WriteFile(e.sock, nil, 0o600); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	l, err := Listen(e.sock)
	if err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	l.Close()
	if _, err := NewClient(filepath.Join(filepath.Dir(e.sock), "none.sock")).Status(context.Background()); !errors.Is(err, ErrDaemonDown) {
		t.Fatalf("missing daemon: %v", err)
	}
}

// Connections from another uid are closed before any request is served.
func TestPeerUIDChecked(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "x.sock")
	inner, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l := &peerListener{Listener: inner, uid: os.Getuid() + 1}
	defer l.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("connection from another uid not closed: %v", err)
	}
	select {
	case <-accepted:
		t.Fatal("foreign connection accepted")
	default:
	}
	// The peer of an accepted connection is this process.
	sock2 := filepath.Join(dir, "y.sock")
	own, err := net.Listen("unix", sock2)
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	p, err := peerOf(mustDialAccept(t, own, sock2))
	if err != nil || p.uid != os.Getuid() || p.pid != os.Getpid() {
		t.Fatalf("peer %+v %v", p, err)
	}
	if ppid, err := parentPID(os.Getpid()); err != nil || ppid != os.Getppid() {
		t.Fatalf("parent pid %d %v", ppid, err)
	}
}

func mustDialAccept(t *testing.T, l net.Listener, sock string) net.Conn {
	t.Helper()
	ch := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			ch <- c
		}
	}()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	select {
	case s := <-ch:
		t.Cleanup(func() { s.Close() })
		return s
	case <-time.After(waitTime):
		t.Fatal("no accept")
		return nil
	}
}

const waitTime = 30 * time.Second

func TestRoutes(t *testing.T) {
	e := start(t, false)
	ctx := context.Background()
	st, err := e.client.Status(ctx)
	if err != nil || st.Version != "1" {
		t.Fatalf("status %+v %v", st, err)
	}
	if err := e.client.BringIcon(ctx); !contract.IsCode(err, contract.CodeNotSupported) {
		t.Fatalf("no icon: %v", err)
	}
	res, err := e.client.SetMode(ctx, contract.ModeCloud)
	if err != nil || res.Mode != contract.ModeCloud || res.ChangedAt != 1234 {
		t.Fatalf("mode %+v %v", res, err)
	}
	if _, err := e.client.SetMode(ctx, "sideways"); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("bad mode: %v", err)
	}
	e.b.mu.Lock()
	e.b.modeErr = contract.NewError(contract.CodeModeForbids, "no machine")
	e.b.mu.Unlock()
	if _, err := e.client.SetMode(ctx, contract.ModeCloud); !contract.IsCode(err, contract.CodeModeForbids) {
		t.Fatalf("router error not passed through: %v", err)
	} else if ce := err.(*contract.Error); ce.Status != 409 {
		t.Fatalf("status %d", ce.Status)
	}
	list, err := e.client.Sessions(ctx)
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("sessions %v %v", list, err)
	}
	reply, err := e.client.Hook(ctx, "UserPromptSubmit", []byte(`{"session_id":"s1","prompt":"hi"}`))
	if err != nil || reply.ExitCode != 2 || reply.Stdout == nil {
		t.Fatalf("hook reply %+v %v", reply, err)
	}
	e.b.mu.Lock()
	ev, in, pid := e.b.hookEvent, e.b.hookInput, e.b.hookPID
	e.b.mu.Unlock()
	wantPID := int64(os.Getppid())
	if wantPID <= 1 {
		wantPID = 0 // an orphan's parent (init, e.g. as PID 1's child in a container) is no terminal claude
	}
	if ev != "UserPromptSubmit" || in != `{"session_id":"s1","prompt":"hi"}` || pid != wantPID {
		t.Fatalf("hook got %q %q pid %d (want parent %d)", ev, in, pid, wantPID)
	}
	if _, err := e.client.Hook(ctx, "Stop", []byte(`{not json`)); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("invalid hook input: %v", err)
	}
	ns := "spc_A"
	heads, err := e.client.Flush(ctx, &ns)
	if err != nil || heads["spc_A"] != 12 {
		t.Fatalf("flush %v %v", heads, err)
	}
	folder := "app & co"
	if res, err := e.client.FlushFolder(ctx, contract.FlushRequest{Namespace: &ns, Folder: &folder, Data: true}); err != nil ||
		res.Applied["spc_A"] != 14 || !res.Data || res.Pending == nil || res.Pending.Files[0].Path != "app & co/a" {
		t.Fatalf("flush of a folder: %+v %v", res, err)
	}
	for _, r := range []contract.FlushRequest{{Folder: &folder}, {Namespace: &ns, Data: true}, {Namespace: &ns, For: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d"}} {
		if _, err := e.client.FlushFolder(ctx, r); !contract.IsCode(err, contract.CodeBadRequest) {
			t.Fatalf("a flush that does not fit together: %+v %v", r, err)
		}
	}
	if at, err := e.client.Applied(ctx, ns, folder); err != nil || at.Seq != 9 || at.Holds != "spc_A:app & co" || at.Refused == nil || *at.Refused != (contract.RefusedFile{Path: "app/lib.py", Rule: "no_permission"}) {
		t.Fatalf("applied: %+v %v", at, err)
	}
	ask := contract.SyncResultsRequest{Namespace: ns, Folder: folder, Paths: []string{"app & co/out/"}}
	if res, err := e.client.Results(ctx, ask); err != nil || res.Refused != nil || res.Missing == nil || *res.Missing != (contract.MissingResults{Count: 1, Path: "spc_A:app & co"}) {
		t.Fatalf("results: %+v %v", res, err)
	}
	ask.Check = true
	if res, err := e.client.Results(ctx, ask); err != nil || res.Missing != nil || res.Refused == nil || *res.Refused != (contract.RefusedResult{Path: "app & co/out/", Why: contract.ResultBuiltin}) {
		t.Fatalf("a check of results: %+v %v", res, err)
	}
	ask.Paths = nil
	if _, err := e.client.Results(ctx, ask); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("results of no path: %v", err)
	}
	for _, a := range []string{"pause", "resume", "rescan", "read"} {
		if err := e.client.SyncControl(ctx, a, nil); err != nil {
			t.Fatal(err)
		}
	}
	missing := "spc_missing"
	if err := e.client.SyncControl(ctx, "rescan", &missing); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("rescan missing: %v", err)
	}
	e.b.mu.Lock()
	scopes := strings.Join(e.b.scopes, ",")
	e.b.mu.Unlock()
	if scopes != "pause:all,resume:all,rescan:all,read:all" {
		t.Fatalf("scopes %s", scopes)
	}
	if came, err := e.client.BringValues(ctx); err != nil || len(came.Files) != 1 || came.Files[0].Root != "shop" || came.Files[0].Name != ".env" {
		t.Fatalf("the values that came: %+v %v", came, err)
	}
	if at, err := e.client.Whose(ctx, "dev_mine"); err != nil || at != (Whose{}) {
		t.Fatalf("whose dev_mine: %+v %v", at, err)
	}
	if at, err := e.client.Whose(ctx, "dev_other"); err != nil || at.Name != "build box" || at.Place != "i-1, eu-west-1" {
		t.Fatalf("whose dev_other: %+v %v", at, err)
	}
	if _, err := e.client.Whose(ctx, "dev/none"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("whose without a server: %v", err)
	}
	if err := e.client.SayMine(ctx, "dev_other", Whose{Name: "build box", Place: "i-1, eu-west-1"}); err != nil {
		t.Fatal(err)
	}
	var refused *contract.Error
	if err := e.client.SayMine(ctx, "dev_other", Whose{Name: "build box", Place: "i-2, eu-west-1"}); !errors.As(err, &refused) || refused.Status != 422 || refused.Details["class"] != "not_adopted" {
		t.Fatalf("another name: %v", err)
	}
	checks, err := e.client.Doctor(ctx)
	if err != nil || len(checks) != 1 || checks[0].ID != "hooks" {
		t.Fatalf("doctor %v %v", checks, err)
	}
	if err := e.client.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.client.Do(ctx, http.MethodGet, "/v1/nothing", nil, nil); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("unknown route: %v", err)
	}
	if err := e.client.Do(ctx, http.MethodPost, "/v1/sync/pause", json.RawMessage(`[1,2`), nil); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("malformed body: %v", err)
	}
	if err := e.client.TestPower(ctx, contract.PowerWillSleep); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("test hooks served without LUNAFOLD_TEST_HOOKS: %v", err)
	}
	e.b.mu.Lock()
	n := e.b.shutdowns
	e.b.mu.Unlock()
	if n != 1 {
		t.Fatalf("shutdowns %d", n)
	}
}

func TestTestHookRoutes(t *testing.T) {
	e := start(t, true)
	ctx := context.Background()
	if err := e.client.TestPower(ctx, contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	if err := e.client.TestNetwork(ctx, false); err != nil {
		t.Fatal(err)
	}
	e.b.mu.Lock()
	defer e.b.mu.Unlock()
	if len(e.b.power) != 1 || e.b.power[0] != contract.PowerWillSleep || len(e.b.online) != 1 || e.b.online[0] {
		t.Fatalf("power %v online %v", e.b.power, e.b.online)
	}
}

// GET /v1/events: the status at once, then changes at most every StatusEvery.
func TestStatusEvents(t *testing.T) {
	e := start(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 10)
	go func() {
		_ = e.client.Stream(ctx, "/v1/events", func(name string, data []byte) error {
			var st contract.DaemonStatus
			if name == "status" && json.Unmarshal(data, &st) == nil {
				got <- st.Version
			}
			return nil
		})
	}()
	if v := <-got; v != "1" {
		t.Fatalf("first status %s", v)
	}
	start := time.Now()
	e.b.setVersion("2")
	e.b.setVersion("3")
	e.b.setVersion("4")
	select {
	case v := <-got:
		if v != "4" && v != "2" {
			t.Fatalf("pushed %s", v)
		}
	case <-time.After(waitTime):
		t.Fatal("no push after a change")
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("pushed faster than StatusEvery")
	}
}

func TestWrapperRoutes(t *testing.T) {
	e := start(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, err := e.client.RegisterWrapper(ctx, contract.WrapperHello{PID: int64(os.Getpid()), Cwd: os.TempDir(), Argv: []string{"claude"}})
	if err != nil || !strings.HasPrefix(id, contract.IDPrefixWrapper) {
		t.Fatalf("register %q %v", id, err)
	}
	if _, err := e.client.RegisterWrapper(ctx, contract.WrapperHello{PID: 1, Cwd: "relative"}); !contract.IsCode(err, contract.CodeBadRequest) {
		t.Fatalf("bad hello: %v", err)
	}
	if err := e.client.WrapperState(ctx, id, contract.WrapperStateReport{ChildPID: 4242, State: "started"}); err != nil {
		t.Fatal(err)
	}
	if err := e.client.WrapperState(ctx, "wrp_nope", contract.WrapperStateReport{ChildPID: 1, State: "started"}); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("unknown wrapper: %v", err)
	}
	e.b.wr.Banner("hello", "info")
	type ev struct {
		name string
		data string
	}
	got := make(chan ev, 10)
	ended := make(chan error, 1)
	go func() {
		ended <- e.client.Stream(ctx, "/v1/wrapper/"+id+"/events", func(name string, data []byte) error {
			got <- ev{name, string(data)}
			return nil
		})
	}()
	first := <-got
	if first.name != "banner" || !strings.Contains(first.data, `"text":"hello"`) {
		t.Fatalf("event %+v", first)
	}
	if !e.b.wr.MatchChild(4242, "sess-1") {
		t.Fatal("child not matched")
	}
	second := <-got
	if second.name != "session" || second.data != `{"sessionId":"sess-1"}` {
		t.Fatalf("event %+v", second)
	}
	if err := e.client.UnregisterWrapper(ctx, id); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Fatalf("stream end: %v", err)
		}
	case <-time.After(waitTime):
		t.Fatal("stream not closed after DELETE")
	}
	if err := e.client.Stream(ctx, "/v1/wrapper/"+id+"/events", func(string, []byte) error { return nil }); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("stream of an unknown wrapper: %v", err)
	}
}

// Events queued while no stream is connected are delivered on the next connection.
func TestWrapperEventsSurviveReconnect(t *testing.T) {
	e := start(t, false)
	ctx := context.Background()
	id, err := e.client.RegisterWrapper(ctx, contract.WrapperHello{PID: 7, Cwd: os.TempDir(), Argv: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	e.b.wr.Banner("one", "info")
	stop := errors.New("stop")
	read := func() string {
		var got string
		sctx, cancel := context.WithTimeout(ctx, waitTime)
		defer cancel()
		err := e.client.Stream(sctx, "/v1/wrapper/"+id+"/events", func(name string, data []byte) error {
			got = string(data)
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatalf("stream: %v", err)
		}
		return got
	}
	if got := read(); !strings.Contains(got, "one") {
		t.Fatalf("first stream %s", got)
	}
	time.Sleep(100 * time.Millisecond) // the server notices the disconnect
	e.b.wr.Banner("two", "warn")
	if got := read(); !strings.Contains(got, "two") {
		t.Fatalf("second stream %s", got)
	}
}

type fakeReview struct {
	mu        sync.Mutex
	decisions []ReviewDecision
}

func (f *fakeReview) Reviews(context.Context) ([]ReviewItem, error) {
	return []ReviewItem{{Namespace: "spc_1", Path: ".gitignore", Kind: "rules", Writer: "dev_m", Seq: 4}}, nil
}

func (f *fakeReview) Change(_ context.Context, namespace, path string) (ReviewChange, error) {
	if path != "shop/a b&c.json" {
		return ReviewChange{}, contract.NewError(contract.CodeNotFound, "no held change")
	}
	return ReviewChange{ReviewItem: ReviewItem{Namespace: namespace, Path: path, ContentID: "c", Stamp: 5}, Old: []byte("a\xff"), New: []byte("b"), Size: 1, Whole: true}, nil
}

func (f *fakeReview) Decide(_ context.Context, d ReviewDecision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d.Path == "missing" {
		return contract.NewError(contract.CodeNotFound, "no held change")
	}
	f.decisions = append(f.decisions, d)
	return nil
}

func TestReviewRoutes(t *testing.T) {
	b := &fakeBackend{watchers: map[int]func(){}, wr: newRegistry()}
	do := func(h http.Handler, method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/v1/review", strings.NewReader(body)))
		return rec
	}
	none := (&Server{Backend: b}).Handler()
	if rec := do(none, http.MethodGet, ""); rec.Code != http.StatusNotImplemented && !strings.Contains(rec.Body.String(), "not_supported") {
		t.Fatalf("no review backend: %d %s", rec.Code, rec.Body)
	}
	fr := &fakeReview{}
	h := (&Server{Backend: b, Review: fr}).Handler()
	rec := do(h, http.MethodGet, "")
	var list ReviewList
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].Kind != "rules" {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/review/change?namespace=spc_1&path=shop%2Fa+b%26c.json", nil))
	var change ReviewChange
	if json.Unmarshal(rec.Body.Bytes(), &change) != nil || change.Namespace != "spc_1" || change.Stamp != 5 || string(change.Old) != "a\xff" || string(change.New) != "b" || !change.Whole {
		t.Fatalf("the change: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPost, `{"namespace":"spc_1","path":".gitignore","accept":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPost, `{"namespace":"spc_1"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing path: %d", rec.Code)
	}
	if rec := do(h, http.MethodPost, `{"namespace":"spc_1","path":"missing"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown item: %d", rec.Code)
	}
	if rec := do(h, http.MethodPost, `{`); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed: %d", rec.Code)
	}
	fr.mu.Lock()
	defer fr.mu.Unlock()
	if len(fr.decisions) != 1 || !fr.decisions[0].Accept {
		t.Fatalf("decisions %+v", fr.decisions)
	}
}
