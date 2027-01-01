package node

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// The name of a project that no request, message or line above debug may have.
const secretName = "zebra-marker"

// home is a computer with one space on a disk, a router that writes down what it is asked, and as many starts as a test wants.
type keepHome struct {
	t        *testing.T
	dir      string // of Lunafold's own files
	root     string
	logs     lockedBuffer
	answers  func(n int, m contract.KeepRequest) (int, any) // of the nth PUT; nil: yes
	silent   bool                                           // the hub's HTTP routes do not answer
	projects []contract.Project
	review   bool
	adding   bool // the server has not connected yet
	wait     time.Duration
	again    time.Duration
	setup    func(p *parts)
	role     contract.DeviceKind // "": a computer

	mu     sync.Mutex
	asked  []string // every request, with its body
	list   contract.KeptList
	noList bool
	puts   int
}

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

func newKeepHome(t *testing.T, folders ...string) *keepHome {
	h := &keepHome{t: t, dir: t.TempDir(), root: t.TempDir(), wait: 20 * time.Second, again: 200 * time.Millisecond}
	for _, f := range folders {
		if err := os.MkdirAll(filepath.Join(h.root, filepath.FromSlash(f), ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *keepHome) requests() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asked)
}

// asks counts the requests of a method.
func (h *keepHome) asks(method string) (n int) {
	for _, r := range h.requests() {
		if strings.HasPrefix(r, method+" ") {
			n++
		}
	}
	return n
}

func (h *keepHome) set(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn()
}

// start is one run of the program; the next one has the same disk and the same router's list.
func (h *keepHome) start() (*Node, *parts, *keephere.Store, func() error) {
	h.t.Helper()
	st, err := keephere.Open(h.dir)
	if err != nil {
		h.t.Fatal(err)
	}
	spaces := []contract.LocalSpace{{SpaceID: "spc_1", Path: h.root, Name: "dev", Kept: st}}
	if err := st.Find(spaces); err != nil {
		h.t.Fatal(err)
	}
	n, p := newNode(h.t, func(c *Config) {
		c.Role = cmp.Or(h.role, c.Role)
		c.Spaces = func() []contract.LocalSpace { return spaces }
		c.Profile.Spaces, c.Profile.Kept = map[string]string{"spc_1": h.root}, st
		c.Capabilities = append(c.Capabilities, contract.CapabilityKeepHere)
		c.Logger = slog.New(slog.NewTextHandler(&h.logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
		c.KeepHere = &KeepConfig{Store: st, Wait: h.wait, Again: h.again}
	})
	p.syncer.Folders.ReviewPaths = map[string]bool{"ml": h.review}
	if h.setup != nil {
		h.setup(p)
	}
	handle := func(pattern string, fn func(id string, body []byte) (int, any)) {
		p.router.Handle(pattern, func(w http.ResponseWriter, r *http.Request) {
			var body bytes.Buffer
			_, _ = body.ReadFrom(r.Body)
			h.mu.Lock()
			h.asked = append(h.asked, r.Method+" "+r.URL.String()+" "+body.String())
			silent := h.silent
			h.mu.Unlock()
			if silent {
				panic(http.ErrAbortHandler)
			}
			code, v := fn(r.PathValue("id"), body.Bytes())
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(v)
		})
	}
	handle("GET /v1/projects", func(string, []byte) (int, any) {
		h.mu.Lock()
		defer h.mu.Unlock()
		return 200, contract.ProjectsResponse{Projects: append([]contract.Project{}, h.projects...)}
	})
	handle("GET /v1/values", func(string, []byte) (int, any) { return 200, contract.ValuesView{} })
	handle("GET /v1/data", func(string, []byte) (int, any) { return 200, contract.DataView{} })
	handle("GET /v1/devices", func(string, []byte) (int, any) {
		server := contract.Device{DeviceID: "dev_server", Name: "gpu-box", Kind: contract.DeviceMachine}
		h.mu.Lock()
		if seen := int64(1); !h.adding {
			server.LastSeenAt = &seen
		}
		h.mu.Unlock()
		return 200, map[string]any{"devices": []contract.Device{server}}
	})
	handle("PUT /v1/ns/spc_1/keep/{id}", func(id string, body []byte) (int, any) {
		var m contract.KeepRequest
		_ = json.Unmarshal(body, &m)
		h.mu.Lock()
		h.puts++
		put, answers := h.puts, h.answers
		h.mu.Unlock()
		if answers != nil {
			if code, v := answers(put, m); code != 200 {
				return code, v
			}
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.list.Rev++
		h.list.Folders = append(slices.Clone(h.list.Folders), row(id, m.Path, n.DeviceID(), "this one"))
		return 200, contract.KeepResponse{Rev: h.list.Rev}
	})
	handle("DELETE /v1/ns/spc_1/keep/{id}", func(id string, _ []byte) (int, any) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.list.Rev++
		h.list.Folders = slices.DeleteFunc(slices.Clone(h.list.Folders), func(f contract.KeptFolder) bool { return f.ID == id })
		return 200, contract.KeepResponse{Rev: h.list.Rev}
	})
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if !h.noList {
			l := h.list
			w.Kept = &l
		}
	})
	return n, p, st, run(h.t, n)
}

func refusal(code int, what contract.ErrorCode, state, device string) (int, any) {
	b := contract.ErrorBody{Code: what, Message: "no"}
	if state != "" {
		b.Details = map[string]any{"state": state, "deviceName": device}
	}
	return code, contract.ErrorResponse{Error: b}
}

func state(st *keephere.Store) string {
	out := []string{}
	for _, f := range st.List() {
		s := f.Path + " " + string(f.State)
		if f.HubPath != "" {
			s += " closed " + f.HubPath
		}
		if f.By != nil {
			s += " by " + f.By.Name
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func (h *keepHome) marked(folder string) bool {
	_, err := os.Lstat(filepath.Join(h.root, filepath.FromSlash(folder), ".git", keephere.GitMark))
	return err == nil
}

// silentOn: nothing that left this computer names the project, nor does a log line above debug.
func (h *keepHome) silentOn(p *parts, name string) {
	h.t.Helper()
	for _, r := range h.requests() {
		if strings.Contains(r, name) {
			h.t.Errorf("a request names it: %s", r)
		}
	}
	for _, m := range p.router.Received() {
		if raw, _ := contract.Marshal(m); bytes.Contains(raw, []byte(name)) {
			h.t.Errorf("a message names it: %s", raw)
		}
	}
	if strings.Contains(h.logs.String(), name) {
		h.t.Errorf("the log names it:\n%s", h.logs.String())
	}
}

func knows(paths ...string) func(p *parts) {
	return func(p *parts) {
		p.syncer.Folders.KnownPaths = map[string]bool{}
		for _, at := range paths {
			p.syncer.Folders.KnownPaths[at] = true
		}
	}
}

func TestKeepAFolderThatNeverWentUp(t *testing.T) {
	h := newKeepHome(t, secretName)
	n, p, st, stop := h.start()
	waitWelcomed(t, n)
	a, err := n.Keeps().Keep(t.Context(), "spc_1", secretName)
	if err != nil || a.State != contract.KeepKept || a.HubCopy {
		t.Fatalf("answer %+v %v", a, err)
	}
	f := st.List()[0]
	if f.Since != 0 || f.HubPath != "" || !h.marked(secretName) {
		t.Errorf("entry %+v, marked %v", f, h.marked(secretName))
	}
	if got, want := p.syncer.KeepCalls(), []string{"keep " + secretName + " stopping", "settle", "keep " + secretName + " kept"}; !slices.Equal(got, want) {
		t.Errorf("the file sync was asked %q", got)
	}
	if c := n.Keeps().Count(); c == nil || *c != 1 {
		t.Errorf("count %v", c)
	}
	if a, err = n.Keeps().Keep(t.Context(), "spc_1", secretName); err != nil || a.State != contract.KeepKept {
		t.Errorf("the same click again: %+v %v", a, err)
	}
	_ = stop()
	h.silentOn(p, secretName)

	h.wait = 2 * time.Second
	n, p, st, _ = h.start()
	waitWelcomed(t, n)
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", secretName); err != nil || len(st.List()) != 0 || h.marked(secretName) {
		t.Errorf("sync again: %v, %q", err, state(st))
	}
	h.silentOn(p, secretName)
}

func TestKeepAFolderOfTheRouter(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	h.answers = func(n int, m contract.KeepRequest) (int, any) {
		if m.Path != "ml" || m.SeenSeq != 0 {
			t.Errorf("asked %+v", m)
		}
		if n == 1 { // something newer is there: pull, and ask again
			return refusal(409, contract.CodeConflict, "", "")
		}
		return 200, nil
	}
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	eventually(t, "the devices are known", func() bool { return n.Keeps().others() })
	a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml")
	if err != nil || a != (contract.KeepAnswer{State: contract.KeepKept, HubCopy: true, Others: true}) {
		t.Fatalf("answer %+v %v", a, err)
	}
	if got := state(st); got != "ml kept closed ml" || h.puts != 2 {
		t.Errorf("list %q after %d requests", got, h.puts)
	}
	if got := p.syncer.KeepCalls(); !slices.Equal(got, []string{"keep ml stopping", "settle", "settle", "keep ml kept"}) {
		t.Errorf("the file sync was asked %q", got)
	}
	if *n.Keeps().Count() != 0 {
		t.Error("a folder that the router has is in the number of those that it has not")
	}
}

// The router says no: while the person waits, everything is as before the click.
func TestKeepIsRefused(t *testing.T) {
	for _, why := range []contract.KeepReason{contract.KeepReasonSession, contract.KeepReasonCommand, contract.KeepReasonResults} {
		h := newKeepHome(t, "ml")
		h.setup = knows("ml")
		h.answers = func(int, contract.KeepRequest) (int, any) {
			return refusal(409, contract.CodeInvalidState, string(why), "gpu-box")
		}
		n, p, st, _ := h.start()
		waitWelcomed(t, n)
		a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml")
		if err != nil || a != (contract.KeepAnswer{State: contract.KeepRefused, Reason: why, DeviceName: "gpu-box"}) {
			t.Fatalf("%s: %+v %v", why, a, err)
		}
		if len(st.List()) != 0 || h.marked("ml") || !slices.Contains(p.syncer.KeepCalls(), "lift ml") {
			t.Errorf("%s: left %q, marked %v, %q", why, state(st), h.marked("ml"), p.syncer.KeepCalls())
		}
	}
	h := newKeepHome(t, "ml")
	h.review = true
	n, p, st, _ := h.start()
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a != (contract.KeepAnswer{State: contract.KeepRefused, Reason: contract.KeepReasonReview}) {
		t.Errorf("a review: %+v %v", a, err)
	}
	if len(st.List()) != 0 || h.marked("ml") || len(p.syncer.KeepCalls()) != 0 {
		t.Errorf("a review is found before anything changes: %q %q", state(st), p.syncer.KeepCalls())
	}
}

// Nobody waits any more: a no takes nothing back, its reason stands in the list, and the click ends when the router lets it.
func TestKeepGoesOnWhenNobodyWaits(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup, h.wait = knows("ml"), 300*time.Millisecond
	h.set(func() { h.silent = true })
	no := true
	h.answers = func(int, contract.KeepRequest) (int, any) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if no {
			return refusal(409, contract.CodeInvalidState, "session", "gpu-box")
		}
		return 200, nil
	}
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml")
	if err != nil || a.State != contract.KeepStopping || state(st) != "ml stopping closed ml" {
		t.Fatalf("a hub that is silent: %+v %v, %q", a, err, state(st))
	}
	h.set(func() { h.silent = false })
	id := st.List()[0].ID
	eventually(t, "the reason stands in the list", func() bool { return n.Keeps().Why(id) == KeepWhy{contract.KeepReasonSession, "gpu-box"} })
	if state(st) != "ml stopping closed ml" || !h.marked("ml") {
		t.Errorf("taken back: %q", state(st))
	}
	h.set(func() { no = false })
	eventually(t, "it is kept", func() bool { return state(st) == "ml kept closed ml" })
	eventually(t, "the reason goes", func() bool { return n.Keeps().Why(id) == KeepWhy{} })
}

// The router closed the folder, but its answer came late or was lost: asked again it says the same, and the click ends once.
func TestTheRouterAnswersLateOrTwice(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup, h.wait = knows("ml"), 2*time.Second
	h.answers = func(n int, m contract.KeepRequest) (int, any) {
		if n > 2 {
			return 200, nil
		}
		h.set(func() {
			h.list.Rev++
			h.list.Folders = []contract.KeptFolder{row("kep_of_the_test", m.Path, "dev_01test", "this one")}
		})
		if n == 1 {
			time.Sleep(3 * time.Second) // longer than anybody waits
		}
		panic(http.ErrAbortHandler)
	}
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a.State != contract.KeepStopping || state(st) != "ml stopping closed ml" {
		t.Fatalf("%+v %v, %q", a, err, state(st))
	}
	eventually(t, "the click is at its end", func() bool { return state(st) == "ml kept closed ml" })
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a.State != contract.KeepKept || !a.HubCopy {
		t.Errorf("%+v %v", a, err)
	}
}

// What is on its way here is waited for before the router is asked, and no answer says that it never went up.
func TestKeepWaitsForWhatComes(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.wait = 300 * time.Millisecond
	h.setup = func(p *parts) {
		p.agent.Folders.KnownPaths, p.agent.Folders.ComingPaths = map[string]bool{"ml": true}, map[string]bool{"ml": true}
	}
	n, _, st, stop := h.start()
	waitWelcomed(t, n)
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a.State != contract.KeepStopping || h.puts != 0 {
		t.Fatalf("%+v %v, %d requests", a, err, h.puts)
	}
	_ = stop()
	h.setup = func(p *parts) { p.agent.Folders.KnownPaths = map[string]bool{"ml": true} }
	_, _, st, _ = h.start()
	eventually(t, "it is kept after a restart", func() bool { return state(st) == "ml kept closed ml" })
}

func TestKeepWithoutANet(t *testing.T) {
	h := newKeepHome(t, secretName)
	h.wait = 300 * time.Millisecond
	h.setup = func(p *parts) { p.syncer.Folders.Err = errors.New("no net") }
	n, p, st, stop := h.start()
	a, err := n.Keeps().Keep(t.Context(), "spc_1", secretName)
	if err != nil || a.State != contract.KeepStopping || !h.marked(secretName) {
		t.Fatalf("%+v %v", a, err)
	}
	time.Sleep(500 * time.Millisecond) // a few rounds
	if state(st) != secretName+" stopping closed "+secretName {
		t.Errorf("list %q", state(st))
	}
	_ = stop()
	h.silentOn(p, secretName)
	h.setup = nil
	_, p, st, _ = h.start()
	eventually(t, "the next start ends it", func() bool { return state(st) == secretName+" kept" })
	h.silentOn(p, secretName)
}

// A project of the router's list, an environment file or a session there is enough: then the router is told.
func TestTheRouterKnowsAFolderByOneThing(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.projects = []contract.Project{{ProjectID: "prj_1", SpaceID: "spc_1", Root: "ml/inner", Name: "inner", State: contract.ProjectPresent}}
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || !a.HubCopy || state(st) != "ml kept closed ml" {
		t.Errorf("%+v %v %q", a, err, state(st))
	}
}

func row(id, at, device, name string) contract.KeptFolder {
	return contract.KeptFolder{ID: id, SpaceID: "spc_1", Path: at, Name: filepath.Base(at), DeviceID: device, DeviceName: name, Since: 42}
}

func TestTheRoutersList(t *testing.T) {
	h := newKeepHome(t, "ml", "own")
	h.list = contract.KeptList{Rev: 5, Folders: []contract.KeptFolder{
		row("kep_a", "ml", "dev_other", "MacBook Air"), row("kep_b", "not/here", "dev_other", "MacBook Air"), row("kep_c", "own", "dev_01test", "this one"),
		row("kep_d", "../out", "dev_other", "MacBook Air"), row("kep_e", "", "dev_other", "MacBook Air")}}
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	want := "ml kept closed ml by MacBook Air, not/here kept closed not/here by MacBook Air, own kept closed own"
	if n.DeviceID() != "dev_01test" {
		want = strings.Replace(want, "own kept closed own", "own kept closed own by this one", 1)
	}
	if got := state(st); got != want { // before anything else after the welcome
		t.Fatalf("list %q, want %q", got, want)
	}
	if _, err := os.Lstat(filepath.Join(h.root, "not")); !os.IsNotExist(err) || !h.marked("ml") {
		t.Errorf("a folder was made: %v, or a mark is missing: %v", err, h.marked("ml"))
	}
	push := func(rev int64, rows ...contract.KeptFolder) {
		t.Helper()
		if err := p.router.Push(&contract.FolderKeptMsg{KeptList: contract.KeptList{Rev: rev, Folders: rows}}); err != nil {
			t.Fatal(err)
		}
	}
	push(4) // older than the one of the welcome
	push(6, row("kep_a", "ml", "dev_other", "MacBook Pro"), row("kep_c", "own", "dev_01test", "this one"))
	eventually(t, "the missing row ends its entry", func() bool { return !strings.Contains(state(st), "not/here") })
	if got := state(st); !strings.HasPrefix(got, "ml kept closed ml by MacBook Pro, own") {
		t.Errorf("list %q", got)
	}
	push(7, row("kep_c", "own", "dev_01test", "this one"))
	eventually(t, "the last row of the other computer ends", func() bool { return !strings.Contains(state(st), "ml") })
	if h.marked("ml") || !slices.Contains(p.syncer.KeepCalls(), "lift ml") {
		t.Errorf("not lifted: %q", p.syncer.KeepCalls())
	}
	if l := lastLift(t, p.syncer); l.Opened != "ml" || time.Since(time.UnixMilli(l.Theirs)).Abs() > time.Hour {
		t.Errorf("the hub alone opens it: %+v", l) // keep-here.md §10
	}
}

// The hub's storage went back to an older one, and its numbers with it. The list of the next welcome counts, and those after it: without
// them a server would refuse every page that names a folder which its list does not have.
func TestTheListOfAHubThatWentBack(t *testing.T) {
	h := newKeepHome(t, "ml", "shop")
	h.list = contract.KeptList{Rev: 5, Folders: []contract.KeptFolder{row("kep_a", "ml", "dev_other", "MacBook Air")}}
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	both := "ml kept closed ml by MacBook Air, shop kept closed shop by MacBook Air"
	h.set(func() {
		h.list = contract.KeptList{Rev: 2, Folders: []contract.KeptFolder{row("kep_a", "ml", "dev_other", "MacBook Air"), row("kep_b", "shop", "dev_other", "MacBook Air")}}
	})
	p.router.Drop(websocket.StatusGoingAway)
	eventually(t, "the older list", func() bool { return state(st) == both })
	push := func(rev int64) {
		t.Helper()
		if err := p.router.Push(&contract.FolderKeptMsg{KeptList: contract.KeptList{Rev: rev, Folders: []contract.KeptFolder{row("kep_b", "shop", "dev_other", "MacBook Air")}}}); err != nil {
			t.Fatal(err)
		}
	}
	push(1) // older than that one
	if time.Sleep(300 * time.Millisecond); state(st) != both {
		t.Fatalf("list %q", state(st))
	}
	push(3)
	eventually(t, "the next one", func() bool { return state(st) == "shop kept closed shop by MacBook Air" })
}

// An entry that was clicked here ends only here: when its row is gone, the project is open for all and stays private.
func TestAnotherComputerSaysSyncAgain(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	if err := p.router.Push(&contract.FolderKeptMsg{KeptList: contract.KeptList{Rev: 9, Folders: []contract.KeptFolder{}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the entry stays without a row", func() bool { return state(st) == "ml kept" })
	time.Sleep(300 * time.Millisecond)
	if state(st) != "ml kept" || !h.marked("ml") || slices.Contains(p.syncer.KeepCalls(), "lift ml") {
		t.Errorf("list %q, %q", state(st), p.syncer.KeepCalls())
	}
}

func TestSyncAgain(t *testing.T) {
	h := newKeepHome(t, "ml", "theirs")
	h.setup, h.wait = knows("ml"), 2*time.Second
	h.list = contract.KeptList{Rev: 1, Folders: []contract.KeptFolder{row("kep_a", "theirs", "dev_other", "MacBook Air")}}
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	h.set(func() { h.silent = true })
	err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml")
	if !contract.IsCode(err, contract.CodeUnavailable) || !strings.Contains(err.Error(), statustext.HubSilent) || state(st) != "theirs kept closed theirs by MacBook Air, ml kept closed ml" {
		t.Fatalf("a silent hub: %v, %q", err, state(st))
	}
	h.set(func() { h.silent = false })
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "theirs"); err != nil {
		t.Fatal(err)
	}
	if len(st.List()) != 0 || h.marked("ml") || h.marked("theirs") {
		t.Errorf("left %q", state(st))
	}
	if !slices.Contains(p.syncer.KeepCalls(), "lift ml") || !slices.Contains(p.syncer.KeepCalls(), "lift theirs") {
		t.Errorf("the file sync was asked %q", p.syncer.KeepCalls())
	}
	for _, l := range p.syncer.Lifts() {
		if l.Opened != l.Path || l.Path == "ml" && l.Theirs != 0 {
			t.Errorf("this click does not sign that it syncs again: %+v", l)
		}
	}
	if l := lastLift(t, p.syncer); l.Path != "theirs" || l.Theirs != 0 {
		t.Errorf("the owner said it here: %+v", l)
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("a project that syncs: %v", err)
	}
}

// The router's list without the row comes while "Sync again" is at work: neither the entry nor its mark comes back.
func TestSyncAgainWhileAListComes(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	for i := range 25 {
		if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
			t.Fatal(err)
		}
		over := make(chan struct{})
		go func() {
			defer close(over)
			for range 20 {
				h.mu.Lock()
				l := h.list
				h.mu.Unlock()
				_ = p.router.Push(&contract.FolderKeptMsg{KeptList: l})
			}
		}()
		if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil {
			t.Fatal(err)
		}
		<-over
		if len(st.List()) != 0 || h.marked("ml") {
			t.Fatalf("round %d: %q, marked %v", i, state(st), h.marked("ml"))
		}
	}
}

// A try found the signature that opens a folder of another computer, and stopped. The next one hears that it did, also after a restart.
func TestSyncAgainRemembersTheSignature(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.list = contract.KeptList{Rev: 1, Folders: []contract.KeptFolder{row("kep_a", "ml", "dev_other", "MacBook Air")}}
	stops := func(p *parts) {
		p.syncer.Folders.Lifting = func(_ context.Context, l contract.Lift) error {
			return cmp.Or(l.Accept(), error(contract.NewError(contract.CodeUnavailable, "the line is cut")))
		}
	}
	h.setup = stops
	n, p, st, stop := h.start()
	waitWelcomed(t, n)
	eventually(t, "the entry", func() bool { return state(st) == "ml kept closed ml by MacBook Air" })
	h.set(func() { h.list = contract.KeptList{Rev: 2} })
	if err := p.router.Push(&contract.FolderKeptMsg{KeptList: contract.KeptList{Rev: 2, Folders: []contract.KeptFolder{}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the next try", func() bool { return len(p.syncer.Lifts()) > 1 })
	if l := p.syncer.Lifts(); l[0].Accepted || !l[1].Accepted {
		t.Errorf("the first try %v, the next one %v", l[0].Accepted, l[1].Accepted)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	h.setup = nil
	_, p, st, _ = h.start()
	eventually(t, "the folder syncs", func() bool { return len(st.List()) == 0 })
	if !lastLift(t, p.syncer).Accepted {
		t.Error("the restart forgot it")
	}
}

// A new folder at the path that the router has closed: the path syncs again, and the folder that moved away stays private.
func TestSyncAgainAtTheOldPath(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(h.root, "ml"), filepath.Join(h.root, "moved")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Change(st.List()[0].ID, "", func(f *keephere.Folder) { f.Path = "moved" }); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(h.root, "ml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil || state(st) != "moved kept" || !h.marked("moved") {
		t.Errorf("%v, %q", err, state(st))
	}
	l := p.syncer.Lifts()
	if last := l[len(l)-1]; last.Path != "ml" || last.HubPath != "ml" || last.Own || len(last.Was) != 0 || h.asks("DELETE") != 1 {
		t.Errorf("what is missing in the new folder is no delete in the old project: %+v, %d questions", last, h.asks("DELETE"))
	}
}

// Whatever the last thing was that a run did, the next one goes on: the disk is copied after each step.
func TestAKillAfterEachStep(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	type disk struct{ list, mark []byte }
	var shots []disk
	shoot := func() {
		var d disk
		d.list, _ = os.ReadFile(filepath.Join(h.dir, keephere.FileName))
		d.mark, _ = os.ReadFile(filepath.Join(h.root, "ml", ".git", keephere.GitMark))
		shots = append(shots, d)
	}
	h.answers = func(n int, _ contract.KeepRequest) (int, any) {
		if shoot(); n == 1 {
			return refusal(409, contract.CodeConflict, "", "")
		}
		return 200, nil
	}
	n, _, _, stop := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	_ = stop()
	shoot()
	shots = append(shots, disk{list: shots[0].list}, disk{mark: shots[0].mark}, disk{list: shots[2].list}) // a mark or a list that was not written
	h.answers = nil
	rows := h.list.Folders
	for i, d := range shots {
		h.set(func() {
			if h.list.Folders = nil; i == 2 || i == 5 { // the others are from before the router's yes
				h.list.Folders = rows
			}
		})
		for name, data := range map[string][]byte{filepath.Join(h.dir, keephere.FileName): d.list, filepath.Join(h.root, "ml", ".git", keephere.GitMark): d.mark} {
			_ = os.Remove(name)
			if data != nil {
				if err := os.WriteFile(name, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		n, _, st, stop := h.start()
		waitWelcomed(t, n)
		want := "ml kept closed ml"
		if i == 4 { // the list was lost before the router heard of it: only the mark says that the folder is private
			want = "ml kept"
		}
		for end := time.Now().Add(10 * time.Second); state(st) != want; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("after step %d: %q, list %s, mark %s", i, state(st), d.list, d.mark)
			}
		}
		if i != 5 { // of a kept folder the file sync writes it again
			eventually(t, "the mark is there", func() bool { return h.marked("ml") })
		}
		_ = stop()
	}
}

func TestAPageAsksToKeepAProject(t *testing.T) {
	h := newKeepHome(t, "ml", "busy")
	h.setup = knows("busy")
	h.answers = func(int, contract.KeepRequest) (int, any) {
		return refusal(409, contract.CodeInvalidState, "command", "gpu-box")
	}
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	ask := func(at string) (contract.KeepAnswer, contract.ErrorCode) {
		t.Helper()
		seen := len(p.router.Received())
		m := &contract.FolderKeepMsg{SpaceID: "spc_1", Path: at}
		if err := p.router.Push(m); err != nil {
			t.Fatal(err)
		}
		var a contract.KeepAnswer
		var code contract.ErrorCode
		if !p.router.WaitFor(20*time.Second, func(ms []contract.Message) bool {
			for _, r := range ms[min(seen, len(ms)):] {
				switch r := r.(type) {
				case *contract.AckMsg:
					if len(r.Result) > 0 {
						return json.Unmarshal(r.Result, &a) == nil && a.State != ""
					}
				case *contract.ErrorMsg:
					code = r.Code
					return true
				}
			}
			return false
		}) {
			t.Fatalf("no answer for %s", at)
		}
		return a, code
	}
	if a, _ := ask("ml"); a.State != contract.KeepKept {
		t.Errorf("a click from a page: %+v", a)
	}
	if a, _ := ask("busy"); a.State != contract.KeepRefused || a.Reason != contract.KeepReasonCommand {
		t.Errorf("a no is an answer: %+v", a)
	}
	for _, at := range []string{"nowhere", "../ml", "", "ml/../../x"} {
		if _, code := ask(at); code != contract.CodeNotFound {
			t.Errorf("%q: %q", at, code)
		}
	}
	if state(st) != "ml kept" {
		t.Errorf("list %q", state(st))
	}
}

// A server that was off for two days hears the list in its next welcome, and forgets a folder that opened meanwhile.
func TestAServerThatWasOff(t *testing.T) {
	h := newKeepHome(t, "ml", "new")
	h.list = contract.KeptList{Rev: 1, Folders: []contract.KeptFolder{row("kep_a", "ml", "dev_other", "MacBook Air")}}
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	h.set(func() {
		h.list = contract.KeptList{Rev: 8, Folders: []contract.KeptFolder{row("kep_z", "new", "dev_other", "MacBook Air")}}
	})
	p.router.Drop(websocket.StatusGoingAway)
	eventually(t, "the new list holds", func() bool { return state(st) == "new kept closed new by MacBook Air" })
	if h.marked("ml") || !h.marked("new") {
		t.Error("the marks are those of before")
	}
}

func TestStays(t *testing.T) {
	h := newKeepHome(t, "own", "ml", "app")
	st, err := keephere.Open(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []keephere.Folder{{Path: "own"}, {Path: "ml", By: &keephere.Holder{DeviceID: "dev_other", Name: "MacBook Air"}}} {
		f.SpaceID, f.State = "spc_1", contract.KeepKept
		if _, err := st.Keep(h.root, f); err != nil {
			t.Fatal(err)
		}
	}
	s := contract.LocalSpace{SpaceID: "spc_1", Path: h.root, Kept: st}
	for at, want := range map[string]string{"own/src": "This project stays on this computer only.", "ml": "This project stays on MacBook Air only.", "app": "", "": ""} {
		if got := Stays(s, at); got != want {
			t.Errorf("%q: %q", at, got)
		}
	}
}
