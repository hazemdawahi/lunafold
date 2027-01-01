package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// lockedBuffer is a log that a test reads while the daemon writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// onList puts the computer of e on a signed list with machines of these kinds, itself the first. The router has every list that
// change makes.
func (e *env) onList(t *testing.T, kinds ...contract.MachineKind) (w *signtest.World, change func(func(*contract.MachineList))) {
	t.Helper()
	w = signtest.New(t, kinds...)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	e.spaceID = signtest.SpaceID
	cfg.DeploymentID, cfg.DeviceID, cfg.Spaces[0].SpaceID = signtest.Workspace, w.M[0].ID, e.spaceID
	if err := errors.Join(config.Save(e.paths.ConfigFile, cfg), os.CopyFS(e.paths.StateDir, os.DirFS(w.M[0].Dir))); err != nil {
		t.Fatal(err)
	}
	e.router.SetWelcome(func(m *contract.DeviceWelcomeMsg) { m.DeploymentID = cfg.DeploymentID })
	first, err := w.M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	lists := []contract.Signed{first}
	e.router.Handle("GET /v1/trust", func(rw http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(rw).Encode(map[string]any{"lists": lists})
	})
	return w, func(f func(*contract.MachineList)) {
		l := w.Change(1, f)
		mu.Lock()
		defer mu.Unlock()
		lists = append(lists, l)
	}
}

// textOf is what a copy says, once a machine of the list checked who signed it.
func textOf(t *testing.T, by *signtest.Machine, c contract.SealedCopy) (text contract.ValuesText) {
	if c.Signed == nil {
		t.Error("a copy without a signature")
		return text
	}
	if _, err := by.Check(contract.PurposeValues, *c.Signed); err != nil {
		t.Error(err)
	}
	if err := json.Unmarshal([]byte(c.Signed.Text), &text); err != nil {
		t.Error(err)
	}
	return text
}

// values.md §4.5: a folder is not in sync as a whole while the hub lacks the values of an environment file in it.
func TestTheStatusCountsValuesThatWait(t *testing.T) {
	e := newEnv(t)
	e.onList(t, contract.KindComputer)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(cfg.Spaces[0].Path, "shop", ".env")
	sent := "A=1\n"
	sum := sha256.Sum256([]byte(sent))
	seen := fmt.Sprintf(`{"version":1,"files":[{"spaceId":%q,"root":"shop","name":".env","sha256":"%x","edited":1,"names":["A"]}]}`, e.spaceID, sum)
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(sent), 0o600),
		os.WriteFile(filepath.Join(e.paths.StateDir, "values.json"), []byte(seen), 0o600)); err != nil {
		t.Fatal(err)
	}
	c, _ := e.start(t)
	status := func(values int64, line bool) {
		t.Helper()
		st, err := c.Status(t.Context())
		if err != nil || len(st.Spaces) != 1 || st.Spaces[0].Values != values || slices.Contains(st.Unsigned, "The values of shop/.env wait to go up.") != line {
			t.Fatalf("%+v %q %v, want %d that wait", st.Spaces, st.Unsigned, err, values)
		}
	}
	status(0, false)
	if err := os.WriteFile(file, []byte("A=22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status(1, true)
	if err := os.WriteFile(file, []byte(sent), 0o600); err != nil {
		t.Fatal(err)
	}
	status(0, false)
}

// values.md §6.7: before a conversation goes up, the values of projects that nobody listed yet are in the list that stays
// out of chats: of all the repositories around with no folder given, and of a folder that is no repository when it is named.
func TestNewProjectsStayOutOfChats(t *testing.T) {
	e := newEnv(t)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	var secrets []string
	e.opts.Components.Tokenizer = func(p contract.PathProfile, list ...string) (contract.Tokenizer, error) {
		secrets = slices.Clone(list)
		return fakes.NewTokenizer(p), nil
	}
	d := &Daemon{opts: e.opts, cfg: cfg, log: slog.New(slog.DiscardHandler)}
	if err := d.build(); err != nil {
		t.Fatal(err)
	}
	write := func(folder, value string, repository bool) string {
		t.Helper()
		dir := filepath.Join(cfg.Spaces[0].Path, folder)
		if repository {
			if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("KEY="+value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	write("cloned", "value-of-the-clone", true)
	plain := write("plain/folder", "value-of-a-plain-folder", false)
	d.keepOut(context.Background(), "")
	if !slices.Contains(secrets, "value-of-the-clone") {
		t.Errorf("the new project's value is not kept out: %q", secrets)
	}
	d.keepOut(context.Background(), plain)
	if !slices.Contains(secrets, "value-of-a-plain-folder") || !slices.Contains(secrets, "value-of-the-clone") {
		t.Errorf("the named folder's value is not kept out: %q", secrets)
	}
	n := len(secrets)
	d.keepOut(context.Background(), filepath.Dir(cfg.Spaces[0].Path))
	d.keepOut(context.Background(), filepath.Join(cfg.Spaces[0].Path, "gone"))
	if len(secrets) != n {
		t.Errorf("a folder outside, or one that is not there, changed the list: %q", secrets)
	}
}

// values.md §4.5, §12.2: the daemon sends at a welcome for the recovery code, and for a server as soon as a signed list gives it
// the project. The values are in the list that stays out of chats before any of it goes out,
// at the next start before the router answers, and in no log.
func TestTheDaemonSendsEnvironmentFiles(t *testing.T) {
	e := newEnv(t)
	w, change := e.onList(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	box := w.M[2]
	private, err := os.ReadFile(filepath.Join(box.Dir, "values", "key"))
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var view contract.ValuesView
	var secrets []string
	puts := make(chan contract.PutValuesFileRequest, 10)
	answer := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	e.router.Handle("GET /v1/projects", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, contract.ProjectsResponse{Projects: []contract.Project{{SpaceID: e.spaceID, Root: "shop", Kind: contract.ProjectRepository, State: contract.ProjectPresent}}})
	})
	e.router.Handle("GET /v1/values", func(rw http.ResponseWriter, _ *http.Request) { answer(rw, view) })
	e.router.Handle("PUT /v1/values/files", func(rw http.ResponseWriter, r *http.Request) {
		var req contract.PutValuesFileRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Contains(secrets, "s3cret-value") {
			t.Errorf("a file went out while its values could still go up in a chat: %q", secrets)
		}
		res := contract.PutValuesFileResponse{Copies: []contract.CopyResult{}}
		for _, c := range req.Copies {
			text := textOf(t, w.M[1], c)
			res.Copies = append(res.Copies, contract.CopyResult{To: text.To, Status: contract.CopyStored, Version: text.Version})
			at := slices.IndexFunc(view.Files, func(f contract.ValuesFile) bool { return f.ValuesFileRef == req.ValuesFileRef })
			if at < 0 {
				at, view.Files = len(view.Files), append(view.Files, contract.ValuesFile{ValuesFileRef: req.ValuesFileRef, Names: req.Names, By: w.M[0].ID, Edited: req.Edited})
			}
			key := w.M[1].List().Recovery.Seal
			for _, m := range w.M[1].List().Machines {
				if m.ID == text.To {
					key = m.Seal
				}
			}
			view.Files[at].Copies = append(view.Files[at].Copies, contract.ValuesCopy{To: text.To, Version: text.Version, SealKey: &key, By: w.M[0].ID, Edited: req.Edited})
		}
		answer(rw, res)
		puts <- req
	})
	e.opts.Components.Tokenizer = func(p contract.PathProfile, list ...string) (contract.Tokenizer, error) {
		mu.Lock()
		defer mu.Unlock()
		secrets = slices.Clone(list)
		return fakes.NewTokenizer(p), nil
	}
	logs := &lockedBuffer{}
	e.opts.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	work := cfg.Spaces[0].Path
	file := filepath.Join(work, "shop", ".env")
	if err := os.MkdirAll(filepath.Join(work, "shop", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("KEY=s3cret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	next := func(what string) contract.PutValuesFileRequest {
		t.Helper()
		select {
		case req := <-puts:
			return req
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: nothing was sent", what)
			return contract.PutValuesFileRequest{}
		}
	}

	c, done := e.start(t)
	to := func(req contract.PutValuesFileRequest) (to []string) {
		for _, c := range req.Copies {
			to = append(to, textOf(t, w.M[1], c).To)
		}
		return to
	}
	if req := next("at the welcome"); !slices.Equal(to(req), []string{contract.ToRecovery, w.M[1].ID}) || !slices.Equal(req.Names, []string{"KEY"}) || req.Root != "shop" {
		t.Errorf("before the server may have them: %+v", req)
	}
	change(func(l *contract.MachineList) {
		l.Machines[2].Values.Only = []contract.ValuesProject{{SpaceID: e.spaceID, Root: "shop"}}
	})
	if err := e.router.Push(&contract.TrustChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	req := next("after the yes")
	if !slices.Equal(to(req), []string{box.ID}) {
		t.Fatalf("after the owner's yes: %+v", req)
	}
	sealed := textOf(t, w.M[1], req.Copies[0])
	text, err := contract.OpenSealed(strings.TrimSpace(string(private)), contract.EnvSealContext(cfg.DeploymentID, box.ID, req.ValuesFileRef, sealed.Version), sealed.Sealed)
	if err != nil || string(text) != "KEY=s3cret-value\n" {
		t.Errorf("the server opens %q %v", text, err)
	}

	if err := c.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	secrets = nil
	mu.Unlock()
	d := &Daemon{opts: e.opts, cfg: cfg, log: e.opts.Logger}
	if err := d.build(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(secrets, "s3cret-value") {
		t.Errorf("at the next start, before the router answered, the list is %q", secrets)
	}
	if strings.Contains(logs.String(), "s3cret") {
		t.Errorf("a value stands in the log:\n%s", logs)
	}
}

// values.md §10: the daemon's hello has this computer's key and says that a company manages it, and nothing comes. After the
// owner's word it says that no more, and what the owner's other computer sealed is written. `lunafold values bring` has the
// daemon take the rest at once. Its key and what came are kept out of chats by then.
func TestTheDaemonTakesValuesAfterTheOwnersWord(t *testing.T) {
	e := newEnv(t)
	world, _ := e.onList(t, contract.KindComputer, contract.KindComputer)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	e.opts.Apart = func(context.Context) contract.ValuesApart { return contract.ValuesManaged }
	logs := &lockedBuffer{}
	e.opts.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	file := func(name string) contract.ValuesFileRef {
		return contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: e.spaceID, Root: "shop"}, Name: name}
	}
	computer := func() *values.Computer {
		return &values.Computer{Dir: e.paths.Root, DeploymentID: cfg.DeploymentID, DeviceID: cfg.DeviceID, Now: time.Now, Book: signing.Open(e.paths.StateDir)}
	}
	key, err := computer().PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	private, err := os.ReadFile(filepath.Join(e.paths.StateDir, "values", "key"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var secrets []string
	kept := func(value string) bool { mu.Lock(); defer mu.Unlock(); return slices.Contains(secrets, value) }
	value := func(name string) string { return "s3cret-value" + strings.ReplaceAll(name, ".", "-") }
	e.opts.Components.Tokenizer = func(p contract.PathProfile, list ...string) (contract.Tokenizer, error) {
		mu.Lock()
		defer mu.Unlock()
		secrets = slices.Clone(list)
		return fakes.NewTokenizer(p), nil
	}
	answer := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	e.router.Handle("GET /v1/projects", func(w http.ResponseWriter, _ *http.Request) { answer(w, contract.ProjectsResponse{}) })
	e.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) { answer(w, contract.DevicesResponse{}) })
	e.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) { answer(w, contract.ValuesView{}) })
	var waits atomic.Pointer[contract.ValuesFileRef]
	first, second := file(".env"), file(".env.local")
	waits.Store(&first)
	var fetched atomic.Int32
	e.router.Handle("GET /v1/values/mine", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, contract.MyValuesResponse{Files: []contract.MyValuesFile{{ValuesFileRef: *waits.Load(), Version: 1}}})
	})
	e.router.Handle("GET /v1/values/mine/copy", func(w http.ResponseWriter, r *http.Request) {
		fetched.Add(1)
		ref := file(r.URL.Query().Get("name"))
		sealed, err := contract.Seal(key, contract.EnvSealContext(cfg.DeploymentID, cfg.DeviceID, ref, 1), []byte("KEY="+value(ref.Name)+"\n"))
		if err != nil {
			t.Error(err)
		}
		text, _ := contract.Marshal(contract.ValuesText{To: cfg.DeviceID, ValuesFileRef: ref, Version: 1, Edited: 1, Sealed: sealed})
		signed, err := world.M[1].Sign(contract.PurposeValues, string(text))
		if err != nil {
			t.Error(err)
		}
		answer(w, contract.MyValuesCopy{Signed: &signed})
	})
	have := make(chan contract.ValuesHaveRequest, 10)
	e.router.Handle("POST /v1/values/mine/have", func(w http.ResponseWriter, r *http.Request) {
		var req contract.ValuesHaveRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusNoContent)
		have <- req
	})
	shop := filepath.Join(cfg.Spaces[0].Path, "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	c, _ := e.start(t)
	waitFor(t, func() bool { st, err := c.Status(context.Background()); return err == nil && st.Router.Connected })
	hello := e.router.Hellos()[0]
	if hello.SealKey != key || hello.ValuesApart != contract.ValuesManaged || !slices.Contains(hello.Capabilities, contract.CapabilityValues) {
		t.Fatalf("the hello has the key %q, %q and %q", hello.SealKey, hello.ValuesApart, hello.Capabilities)
	}
	if !kept(string(private)) {
		t.Error("the private key of this computer can go up in a chat")
	}
	if came, err := c.BringValues(context.Background()); err != nil || len(came.Files) != 0 || fetched.Load() != 0 {
		t.Errorf("values came before the owner's word: %+v %v", came, err)
	}
	if st, err := c.Status(context.Background()); err != nil || !slices.ContainsFunc(st.Unsigned, func(l string) bool {
		return strings.HasPrefix(l, "This computer is managed by a company, so no .env values come here.")
	}) {
		t.Errorf("lunafold status says %+v %v", st.Unsigned, err)
	}
	word := computer()
	if err := word.Want(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.router.Drop(websocket.StatusGoingAway)
	has := func(ref contract.ValuesFileRef) {
		t.Helper()
		select {
		case req := <-have:
			if len(req.Files) != 1 || req.Files[0].ValuesFileRef != ref || req.Files[0].Version == nil || *req.Files[0].Version != 1 {
				t.Errorf("the hub hears of %+v", req)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s did not come after the owner's word:\n%s", ref.Name, logs)
		}
		if data, err := os.ReadFile(filepath.Join(shop, ref.Name)); err != nil || string(data) != "KEY="+value(ref.Name)+"\n" || !kept(value(ref.Name)) {
			t.Errorf("%s is %q %v, out of chats: %v", ref.Name, data, err, kept(value(ref.Name)))
		}
	}
	has(first)
	if h := e.router.Hellos(); len(h) < 2 || h[len(h)-1].ValuesApart != "" {
		t.Errorf("%d hellos, and the last one keeps the values away", len(h))
	}
	waits.Store(&second)
	if came, err := c.BringValues(context.Background()); err != nil || !slices.Equal(came.Files, []contract.ValuesFileRef{second}) {
		t.Errorf("the command brought %+v %v", came, err)
	}
	has(second)
	if strings.Contains(logs.String(), "s3cret") {
		t.Errorf("a value stands in the log:\n%s", logs)
	}
}
