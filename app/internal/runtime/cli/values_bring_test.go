package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// values.md §10.4 and §10.5: `values bring` is the owner's word on a computer that a company manages. It says where values
// came, which names differ, and never a value. `lunafold back` names them again.
func TestValuesBring(t *testing.T) {
	r := newRig(t, true)
	cfg, err := (&Env{Home: r.home}).loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	private, key, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	paths := config.PathsIn(filepath.Join(r.home, ".lunafold"))
	if err := values.KeepKey(paths.StateDir, private); err != nil {
		t.Fatal(err)
	}
	shop, blog := contract.ValuesProject{SpaceID: r.spaceID, Root: "shop"}, contract.ValuesProject{SpaceID: r.spaceID, Root: "blog"}
	texts := map[contract.ValuesFileRef]string{
		{ValuesProject: shop, Name: ".env"}: "A=s3cret-1\nB=s3cret-2\nC=s3cret-3\n",
		{ValuesProject: blog, Name: ".env"}: "D=s3cret-4\n",
	}
	answer := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, contract.DevicesResponse{Devices: []contract.Device{{DeviceID: "dev_pro", Kind: contract.DeviceLaptop, Name: "MacBook-Pro"},
			{DeviceID: cfg.DeviceID, Kind: contract.DeviceLaptop, Name: "Mac", SealKey: key}}})
	})
	r.router.Handle("GET /v1/projects", func(w http.ResponseWriter, _ *http.Request) { answer(w, contract.ProjectsResponse{}) })
	var old, came atomic.Bool
	word := func() bool {
		data, _ := os.ReadFile(filepath.Join(paths.StateDir, "values-here.json"))
		return strings.Contains(string(data), `"bring":true`)
	}
	r.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		if old.Load() {
			answer(w, contract.ValuesView{})
			return
		}
		me := contract.ValuesComputer{DeviceID: cfg.DeviceID, SealKey: &key, Yes: &contract.ComputerYes{ValuesYes: contract.ValuesYes{YesID: "yes_1"}}, Projects: 2,
			Waits: []contract.ComputerWait{{Why: contract.ValuesComing, By: "dev_pro", Projects: 2}}}
		if came.Load() {
			me.Here, me.Waits = 2, nil
		}
		if !word() { // the daemon says hello again after the owner's word
			me.Apart = contract.ValuesManaged
		}
		view := contract.ValuesView{Computers: []contract.ValuesComputer{{DeviceID: "dev_pro"}, me}}
		for ref := range texts {
			view.Files = append(view.Files, contract.ValuesFile{ValuesFileRef: ref, Names: []string{"A"}, By: "dev_pro"})
		}
		answer(w, view)
	})
	r.router.Handle("GET /v1/values/mine", func(w http.ResponseWriter, _ *http.Request) {
		var mine contract.MyValuesResponse
		for ref := range texts {
			if !came.Load() {
				mine.Files = append(mine.Files, contract.MyValuesFile{ValuesFileRef: ref, Version: 1})
			}
		}
		answer(w, mine)
	})
	r.router.Handle("GET /v1/values/mine/copy", func(w http.ResponseWriter, q *http.Request) {
		ref := contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: q.URL.Query().Get("spaceId"), Root: q.URL.Query().Get("root")}, Name: q.URL.Query().Get("name")}
		sealed, err := contract.Seal(key, contract.EnvSealContext(cfg.DeploymentID, cfg.DeviceID, ref, 1), []byte(texts[ref]))
		if err != nil {
			t.Error(err)
		}
		answer(w, contract.MyValuesCopy{Version: 1, Sealed: sealed})
	})
	r.router.Handle("POST /v1/values/mine/have", func(w http.ResponseWriter, _ *http.Request) {
		came.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	work := filepath.Join(r.home, "work")
	if err := os.MkdirAll(filepath.Join(work, "blog"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(work, "shop/.env")
	if err := os.WriteFile(env, []byte("A=mine\nB=s3cret-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(env, at, at); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := r.run(t, "", "values", "bring")
	if code != 0 || strings.Contains(out+errOut, "s3cret") {
		t.Fatalf("exit %d %q %q", code, out, errOut)
	}
	for _, want := range []string{"blog/.env\n", "shop/.env\n", "shop/.env keeps 1 value that differs on MacBook-Pro: A\n", "2 of 2 projects have their values\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %q", want, out)
		}
	}
	if data, err := os.ReadFile(env); err != nil || string(data) != "A=mine\nB=s3cret-2\n# From MacBook-Pro (Lunafold)\nC=s3cret-3\n" {
		t.Errorf("the file is %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(work, "blog/.env")); err != nil || string(data) != "D=s3cret-4\n" {
		t.Errorf("the new file is %q %v", data, err)
	}
	if !word() {
		t.Error("the owner's word is not kept")
	}

	r.backDaemon(t, nil).say("3 wait for MacBook-Pro to be on")
	if code, out, _ := r.run(t, "", "back"); code != 0 || out != "3 wait for MacBook-Pro to be on\nshop/.env keeps 1 value that differs on MacBook-Pro: A\n" {
		t.Errorf("back: %d %q", code, out)
	}
	old.Store(true)
	if code, _, errOut := r.run(t, "", "values", "bring"); code != exitError || !strings.Contains(errOut, "hub is older") {
		t.Errorf("an older hub: %d %q", code, errOut)
	}
	if code, _, _ := r.run(t, "", "values", "bring", "x"); code != exitUsage {
		t.Errorf("an argument: %d", code)
	}
}

// bringDaemon is a daemon that takes the values.
type bringDaemon struct {
	control.Backend
	files []contract.ValuesFileRef
	err   error
}

func (d *bringDaemon) BringValues(context.Context) (control.Brought, error) {
	return control.Brought{Files: d.files}, d.err
}

// values.md §6.7: where a daemon runs it takes the values, so that they are kept out of chats first, and the command takes
// none itself.
func TestValuesBringThroughTheDaemon(t *testing.T) {
	r := newRig(t, true)
	cfg, err := (&Env{Home: r.home}).loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{{DeviceID: "dev_pro", Kind: contract.DeviceLaptop, Name: "MacBook-Pro"}}})
	})
	r.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.ValuesView{Computers: []contract.ValuesComputer{{DeviceID: "dev_pro"}, {DeviceID: cfg.DeviceID, Projects: 3, Here: 3}}})
	})
	r.router.Handle("GET /v1/values/mine", func(http.ResponseWriter, *http.Request) { t.Error("the command asked for values itself") })
	d := &bringDaemon{files: []contract.ValuesFileRef{{ValuesProject: contract.ValuesProject{SpaceID: r.spaceID, Root: "blog"}, Name: ".env"}}}
	ln, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = (&control.Server{Backend: d}).Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	if code, out, errOut := r.run(t, "", "values", "bring"); code != 0 || out != "blog/.env\n3 of 3 projects have their values\n" {
		t.Errorf("exit %d %q %q", code, out, errOut)
	}
	d.files, d.err = nil, contract.NewError(contract.CodeInvalidRequest, "a sealed environment file does not open here")
	if code, out, errOut := r.run(t, "", "values", "bring"); code != exitError || out != "3 of 3 projects have their values\n" || !strings.Contains(errOut, "does not open here") {
		t.Errorf("a copy that does not open: exit %d %q %q", code, out, errOut)
	}
}

// values.md §10.3: another computer says that a new one is the owner's, by its name or its id. Only he says it, in a
// terminal: the session of an agent does not.
func TestValuesAllow(t *testing.T) {
	r := newRig(t, true)
	cfg, err := (&Env{Home: r.home}).loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	allow := func(args ...string) (int, string, string) {
		e, out, errOut := r.env("", append([]string{"values", "allow"}, args...)...)
		e.Interactive = true
		return Run(t.Context(), e), out.String(), errOut.String()
	}
	gone := int64(1)
	r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{{DeviceID: "dev_air", Kind: contract.DeviceLaptop, Name: "MacBook-Air"},
			{DeviceID: "dev_old", Kind: contract.DeviceLaptop, Name: "MacBook-Air", RevokedAt: &gone}, {DeviceID: "dev_box", Kind: contract.DeviceMachine, Name: "gpu-box"},
			{DeviceID: cfg.DeviceID, Kind: contract.DeviceLaptop, Name: "Mac"}, {DeviceID: "dev_two", Kind: contract.DeviceLaptop, Name: "Work Mac"}}})
	})
	var asked []string
	var refuse contract.ErrorCode
	r.router.Handle("POST /v1/values/hold/end", func(w http.ResponseWriter, q *http.Request) {
		var req contract.ValuesHoldEndRequest
		_ = json.NewDecoder(q.Body).Decode(&req)
		asked = append(asked, req.DeviceID)
		if refuse != "" {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: refuse}})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if code, _, errOut := r.run(t, "", "values", "allow", "MacBook-Air"); code != exitError || !strings.Contains(errOut, "in a terminal") {
		t.Errorf("without a terminal: %d %q", code, errOut)
	}
	for _, name := range []string{"macbook-air", "dev_air"} {
		if code, out, errOut := allow(name); code != 0 || out != "The values of your projects come to MacBook-Air now.\n" {
			t.Errorf("%s: %d %q %q", name, code, out, errOut)
		}
	}
	if code, out, errOut := allow("Work", "Mac"); code != 0 || !strings.Contains(out, "come to Work Mac now") {
		t.Errorf("a name of two words: %d %q %q", code, out, errOut)
	}
	for name, want := range map[string]string{"gpu-box": "no computer named", "dev_old": "no computer named", "Mac": "another of your computers"} {
		if code, _, errOut := allow(name); code != exitError || !strings.Contains(errOut, want) {
			t.Errorf("%s: %d %q", name, code, errOut)
		}
	}
	if !slices.Equal(asked, []string{"dev_air", "dev_air", "dev_two"}) {
		t.Errorf("asked for %q", asked)
	}
	refuse = contract.CodeForbidden
	if code, _, errOut := allow("MacBook-Air"); code != exitError || !strings.Contains(errOut, "it is new itself") {
		t.Errorf("a computer that may not: %d %q", code, errOut)
	}
	for _, args := range [][]string{{}, {"--all"}} {
		if code, _, _ := allow(args...); code != exitUsage {
			t.Errorf("%q: %d", args, code)
		}
	}
}
