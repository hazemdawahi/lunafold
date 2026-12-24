package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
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

// values.md §4.5, §3.3: the daemon sends at a welcome and after values.changed, for a server whose key nobody read from it
// once the owner's passkey signed that key. The values are in the list that stays out of chats before any of it goes out,
// at the next start before the router answers, and in no log.
func TestTheDaemonSendsEnvironmentFiles(t *testing.T) {
	e := newEnv(t)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DeploymentID = "dep_01m1kd33y8hkhye7qrcdejqwks"
	if err := config.Save(e.paths.ConfigFile, cfg); err != nil {
		t.Fatal(err)
	}
	private, key, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	k := ownertest.New(t, "psk_1")
	e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.DeploymentID, w.Owner = cfg.DeploymentID, ownertest.Proof(nil, k.Public(t))
	})
	shop := contract.ValuesProject{SpaceID: e.spaceID, Root: "shop"}
	box := "dev_01m1kd33y8hkhye7qrcdejqwkt"
	statement := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: cfg.DeploymentID, PasskeyID: k.ID, Project: &shop, DeviceID: &box,
		Keys: []contract.YesKey{{DeviceID: box, SealKey: key}}, At: 1, Nonce: strings.Repeat("A", 43)}.Text()
	signed := k.Yes(t, cfg.DeploymentID, e.router.URL, 1, func(c *ownertest.Ceremony) { c.Statement = statement })
	yes := contract.ValuesYes{YesID: "yes_1", Statement: signed.Statement, ClientDataJSON: signed.ClientDataJSON,
		AuthenticatorData: signed.AuthenticatorData, Signature: signed.Signature}

	var mu sync.Mutex
	var view contract.ValuesView
	var secrets []string
	puts := make(chan contract.PutValuesFileRequest, 10)
	answer := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	e.router.Handle("GET /v1/projects", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, contract.ProjectsResponse{Projects: []contract.Project{{SpaceID: e.spaceID, Root: "shop", Kind: contract.ProjectRepository, State: contract.ProjectPresent}}})
	})
	e.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, contract.DevicesResponse{Devices: []contract.Device{{DeviceID: box, Kind: contract.DeviceMachine, Name: "gpu-box", SealKey: key}}})
	})
	e.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		answer(w, view)
	})
	e.router.Handle("PUT /v1/values/files", func(w http.ResponseWriter, r *http.Request) {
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
			res.Copies = append(res.Copies, contract.CopyResult{To: c.To, Status: contract.CopyStored, Version: c.Version})
		}
		answer(w, res)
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
	if req := next("at the welcome"); len(req.Copies) != 0 || !slices.Equal(req.Names, []string{"KEY"}) || req.Root != "shop" {
		t.Errorf("before the owner's yes: %+v", req)
	}
	mu.Lock()
	view = contract.ValuesView{Yeses: []contract.ValuesYes{yes}}
	mu.Unlock()
	if err := e.router.Push(&contract.ValuesChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	req := next("after the yes")
	if len(req.Copies) != 1 || req.Copies[0].To != box {
		t.Fatalf("after the owner's yes: %+v", req)
	}
	text, err := contract.OpenSealed(private, contract.EnvSealContext(cfg.DeploymentID, box, req.ValuesFileRef, req.Copies[0].Version), req.Copies[0].Sealed)
	if err != nil || string(text) != "KEY=s3cret-value\n" {
		t.Errorf("the server opens %q %v", text, err)
	}

	// `lunafold doctor` names a server with another key than the one that was read from it.
	_, other, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	pins, err := json.Marshal(map[string]any{"version": 1, "deploymentId": cfg.DeploymentID, "keys": []any{map[string]any{"sealKey": other, "deviceId": box, "name": "gpu-box", "at": 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.paths.Root, "seal-keys.json"), pins, 0o600); err != nil {
		t.Fatal(err)
	}
	checks, err := c.Doctor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := checksByID(checks)["server_key"]; got.OK || got.Severity != "warn" || !strings.Contains(got.Message, "gpu-box") || got.Fix == nil {
		t.Errorf("doctor says %+v", got)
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
