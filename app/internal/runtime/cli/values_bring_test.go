package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

func writeIn(t *testing.T, dir, rel, text string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// valuesRig is a rig whose computer is on a signed list with machines of these kinds, itself the first.
func valuesRig(t *testing.T, kinds ...contract.MachineKind) (*rig, *signtest.World) {
	t.Helper()
	r, w := newRig(t, true), signtest.New(t, kinds...)
	r.spaceID = signtest.SpaceID
	e := &Env{Home: r.home}
	cfg, err := e.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DeploymentID, cfg.DeviceID, cfg.Spaces[0].SpaceID = signtest.Workspace, w.M[0].ID, signtest.SpaceID
	if err := errors.Join(config.Save(e.paths().ConfigFile, cfg), os.CopyFS(e.paths().StateDir, os.DirFS(w.M[0].Dir))); err != nil {
		t.Fatal(err)
	}
	w.M[0].Dir = e.paths().StateDir
	w.M[0].Disk = signing.Open(w.M[0].Dir)
	r.router.Handle("GET /v1/trust", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"lists": []contract.Signed{}})
	})
	return r, w
}

// signedText is what a copy says, once its signature was checked by a machine of the list.
func signedText(t *testing.T, by *signtest.Machine, c contract.SealedCopy) (text contract.ValuesText) {
	t.Helper()
	if c.Signed == nil {
		t.Fatal("a copy without a signature")
	}
	if _, err := by.Check(contract.PurposeValues, *c.Signed); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(c.Signed.Text), &text); err != nil {
		t.Fatal(err)
	}
	return text
}

// values.md §10.4 and §10.5: `values bring` is the owner's word on a computer that a company manages. It says where values
// came, which names differ, and never a value. `lunafold back` names them again.
func TestValuesBring(t *testing.T) {
	r, world := valuesRig(t, contract.KindComputer, contract.KindComputer)
	world.Change(0, func(l *contract.MachineList) { l.Machines[1].Name = "MacBook-Pro" })
	me, key, pro := world.M[0].ID, world.M[0].List().Machines[0].Seal, world.M[1]
	shop, blog := contract.ValuesProject{SpaceID: r.spaceID, Root: "shop"}, contract.ValuesProject{SpaceID: r.spaceID, Root: "blog"}
	texts := map[contract.ValuesFileRef]string{
		{ValuesProject: shop, Name: ".env"}: "A=s3cret-1\nB=s3cret-2\nC=s3cret-3\n",
		{ValuesProject: blog, Name: ".env"}: "D=s3cret-4\n",
	}
	answer := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, contract.DevicesResponse{Devices: []contract.Device{{DeviceID: pro.ID, Kind: contract.DeviceLaptop, Name: "MacBook-Pro"},
			{DeviceID: me, Kind: contract.DeviceLaptop, Name: "Mac"}}})
	})
	r.router.Handle("GET /v1/projects", func(w http.ResponseWriter, _ *http.Request) { answer(w, contract.ProjectsResponse{}) })
	var old, came atomic.Bool
	r.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		if old.Load() {
			answer(w, contract.ValuesView{})
			return
		}
		me := contract.ValuesComputer{DeviceID: me, Projects: 2,
			Waits: []contract.ComputerWait{{Why: contract.ValuesComing, By: pro.ID, Projects: 2}}}
		if came.Load() {
			me.Here, me.Waits = 2, nil
		}
		view := contract.ValuesView{Computers: []contract.ValuesComputer{{DeviceID: pro.ID}, me}}
		for ref := range texts {
			view.Files = append(view.Files, contract.ValuesFile{ValuesFileRef: ref, Names: []string{"A"}, By: pro.ID})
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
		sealed, err := contract.Seal(key, contract.EnvSealContext(signtest.Workspace, me, ref, 1), []byte(texts[ref]))
		if err != nil {
			t.Error(err)
		}
		text, _ := contract.Marshal(contract.ValuesText{To: me, ValuesFileRef: ref, Version: 1, Edited: time.Now().UnixMilli(), Sealed: sealed})
		signed, err := pro.Sign(contract.PurposeValues, string(text))
		if err != nil {
			t.Error(err)
		}
		answer(w, contract.MyValuesCopy{Signed: &signed})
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

// theYesOf asks a person who types these lines over SSH, with the list of the rig.
func theYesOf(t *testing.T, w *signtest.World, d *signing.Disk, lines ...string) (*yes.Asker, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	a := yes.Open(yes.Config{Dir: signing.Dir(w.M[0].Dir), Book: d, GOOS: "linux", Getenv: func(string) string { return "" },
		TTY: func() (*yes.Terminal, error) {
			return yes.NewTerminal(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, func() (func(), error) { return func() {}, nil }, func() {}), nil
		}})
	t.Cleanup(a.Close)
	return a, &out
}

// aPassword gives the first computer a key for its yes that these words lock.
func aPassword(t *testing.T, w *signtest.World, words string) {
	t.Helper()
	d := w.M[0].Disk
	a, _ := theYesOf(t, w, d, words, words)
	key, err := a.MakeKey(t.Context(), yes.Who{Workspace: signtest.Workspace, ID: w.M[0].ID, Name: "Mac"})
	if err != nil {
		t.Fatal(err)
	}
	w.Change(0, func(l *contract.MachineList) { l.Machines[0].Yes = &key })
}

// values.md §12.5: a server gets the values of a project, or of all, and loses them, only by a yes to a new list.
func TestValuesAllowAndTakeBack(t *testing.T) {
	const words = "four words are good"
	r, w := valuesRig(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Name, l.Machines[2].Name = "My PC", "gpu-box" })
	aPassword(t, w, words)
	d := w.M[0].Disk
	e, _, _ := r.env("")
	c, err := e.valuesComputer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := e.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	work := cfg.Spaces[0].Path
	writeIn(t, work, "shop/.git/HEAD", "x", 0o644)
	writeIn(t, work, "shop/web/a.txt", "x", 0o644)
	writeIn(t, work, "bank/.git/HEAD", "x", 0o644)
	all := contract.ValuesScope{All: true}
	only := func(roots ...string) contract.ValuesScope {
		v := contract.ValuesScope{Only: []contract.ValuesProject{}}
		for _, root := range roots {
			v.Only = append(v.Only, contract.ValuesProject{SpaceID: r.spaceID, Root: root})
		}
		return v
	}
	for _, step := range []struct {
		args  []string
		give  bool
		says  []string // what the person types; none: nothing is asked
		title string
		want  contract.ValuesScope
		err   string
	}{
		{[]string{"gpu-box", "shop"}, true, []string{"1", "wrong words here", "", "2"}, "", only(), "nothing was changed"},
		{[]string{"GPU-BOX", "shop/web"}, true, []string{"1", words}, "Let gpu-box use the .env values of shop?", only("shop"), ""},
		{[]string{"gpu-box", "shop"}, true, nil, "", only("shop"), ""},
		{[]string{"gpu-box", filepath.Join(work, "bank")}, true, []string{"1", words}, "Let gpu-box use the .env values of bank?", only("shop", "bank"), ""},
		{[]string{"gpu-box", "shop"}, false, []string{"1", words}, "Take the .env values of shop away from gpu-box?", only("bank"), ""},
		{[]string{"gpu-box", "shop"}, false, nil, "", only("bank"), ""},
		{[]string{"gpu-box"}, true, []string{"1", words}, "Let gpu-box use the .env values of all your projects?", all, ""},
		{[]string{"gpu-box", "bank"}, false, nil, "", all, "Take them all back first"},
		{[]string{"gpu-box"}, false, []string{"1", words}, "Take the .env values of all your projects away from gpu-box?", only(), ""},
		{[]string{"gpu-box", "nowhere"}, true, nil, "", only(), "nowhere"},
		{[]string{"My PC", "shop"}, true, nil, "", only(), "no server named My PC"},
		{[]string{"other", "shop"}, true, nil, "", only(), "no server named other"},
	} {
		before := d.List().N
		a, out := theYesOf(t, w, d, step.says...)
		_, err := changeMay(t.Context(), c, d, a, cfg.Spaces, step.args, step.give)
		if step.err == "" && err != nil || step.err != "" && (err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(step.err))) {
			t.Errorf("%v %v: %v, want %q\n%s", step.give, step.args, err, step.err, out)
		}
		if got := d.List().Machines[2].Values; got.All != step.want.All || !slices.Equal(got.Only, step.want.Only) {
			t.Errorf("%v %v: the list says %+v, want %+v", step.give, step.args, got, step.want)
		}
		if asked := out.Len() > 0; asked != (len(step.says) > 0) || !strings.Contains(out.String(), step.title) || (d.List().N > before) != (step.title != "") {
			t.Errorf("%v %v: list %d after %d, and it said %q", step.give, step.args, d.List().N, before, out)
		}
	}
}

// Nobody is there: an agent gets no yes, and nothing changes.
func TestValuesAllowWithoutAPerson(t *testing.T) {
	r, w := valuesRig(t, contract.KindComputer, contract.KindServer)
	before := w.M[0].Disk.List().N
	for _, args := range [][]string{{"values", "allow", "server-2"}, {"values", "take-back", "server-2"}, {"remove", "server-2"}} {
		e, out, errOut := r.env("", args...)
		e.Environ = append(e.Environ, "CLAUDECODE=1")
		if code := Run(t.Context(), e); args[1] == "allow" && code == 0 || w.M[0].Disk.List().N != before {
			t.Errorf("%q: %d %q %q", args, code, out, errOut)
		} else if says := "Run it in a terminal of your own: lunafold " + strings.Join(args, " ") + "\nThis looks like an agent's shell (CLAUDECODE is set)."; args[1] != "take-back" && (code != exitUsage || !strings.Contains(errOut.String(), says)) {
			t.Errorf("%q names another command: %d %q", args, code, errOut)
		}
	}
}

// values.md §12.4: on a computer that others can read, or that the list gives no values, `values bring` asks first.
func TestValuesBringAsks(t *testing.T) {
	const words = "four words are good"
	r, w := valuesRig(t, contract.KindComputer, contract.KindComputer)
	aPassword(t, w, words)
	d := w.M[0].Disk
	e, _, _ := r.env("")
	c, err := e.valuesComputer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w.Change(1, func(l *contract.MachineList) {
		l.Machines[0].Values = contract.ValuesScope{Only: []contract.ValuesProject{}}
	})
	a, out := theYesOf(t, w, d, "2")
	if err := askToBring(t.Context(), c, d, a); !errors.Is(err, yes.ErrNo) || c.Wanted() || d.List().Machines[0].Values.All {
		t.Errorf("a no: %v\n%s", err, out)
	}
	a, out = theYesOf(t, w, d, "1", words)
	if err := askToBring(t.Context(), c, d, a); err != nil || !c.Wanted() || !d.List().Machines[0].Values.All ||
		!strings.Contains(out.String(), "Others can read what is on this computer. Bring your .env values all the same?") {
		t.Errorf("a yes: %v\n%s", err, out)
	}

	// The list gives them already: a click is not enough there either, since an agent can click.
	if c, err = e.valuesComputer(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(c.Dir, "state", "values-here.json")); err != nil {
		t.Fatal(err)
	}
	for _, says := range [][]string{{"2"}, {"1", "not these words", "nor these", "or these"}} {
		if a, out = theYesOf(t, w, d, says...); askToBring(t.Context(), c, d, a) == nil || c.Wanted() {
			t.Errorf("%q brought them\n%s", says, out)
		}
	}
	a, out = theYesOf(t, w, d, "1", words)
	if err := askToBring(t.Context(), c, d, a); err != nil || !c.Wanted() || !strings.Contains(out.String(), "Bring your .env values to this computer?") {
		t.Errorf("with the password: %v\n%s", err, out)
	}
}

// values.md §12.3: after a join that was cut there, `lunafold yes --code` goes on, with the code of today and with an older one.
func TestYesWithTheCodeOpensTheValues(t *testing.T) {
	r, w := valuesRig(t, contract.KindComputer, contract.KindComputer)
	copies, ref := []contract.Signed{}, contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: r.spaceID, Root: "shop"}, Name: ".env"}
	r.router.Handle("GET /v1/values/recovery", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.RecoveryCopies{Copies: copies})
	})
	d := w.M[0].Disk
	kept := filepath.Join(w.M[0].Dir, "values", "recovered")
	// next gives the list another code and the hub a copy for it.
	next := func(signer signing.RecoveryKey, edited int64) (signing.Code, signing.RecoveryKey) {
		t.Helper()
		code := signing.NewCode()
		key, err := code.Keys(signtest.Workspace)
		if err != nil {
			t.Fatal(err)
		}
		last, err := d.Newest()
		if err != nil {
			t.Fatal(err)
		}
		list, err := signer.SignNext(signtest.Workspace, last, 1798600000000+edited, func(l *contract.MachineList) { l.Recovery = key.Public() })
		if err == nil {
			list, err = key.Cosign(signtest.Workspace, list)
		}
		if err = errors.Join(err, d.Take([]contract.Signed{list}), w.M[1].Disk.Take([]contract.Signed{list})); err != nil {
			t.Fatal(err)
		}
		sealed, err := contract.Seal(key.Public().Seal, contract.EnvSealContext(signtest.Workspace, contract.ToRecovery, ref, edited), []byte("OWN=s3cret-own\n"))
		if err != nil {
			t.Fatal(err)
		}
		text, err := contract.Marshal(contract.ValuesText{To: contract.ToRecovery, ValuesFileRef: ref, Version: edited, Edited: edited, Sealed: sealed})
		if err != nil {
			t.Fatal(err)
		}
		s, err := w.M[1].Sign(contract.PurposeValues, string(text))
		if err != nil {
			t.Fatal(err)
		}
		copies = []contract.Signed{s}
		return code, key
	}
	e, _, _ := r.env("")
	e.Now = time.Now
	open := func(says ...string) string {
		t.Helper()
		a, out := theYesOf(t, w, d, says...)
		if err := e.openValues(t.Context(), d, a); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, secret := range append(says, "s3cret-own") {
			if strings.Contains(out.String(), secret) {
				t.Error("it said the code or a value")
			}
		}
		return out.String()
	}
	first, key := next(w.Code, 1)
	if out := open(signing.NewCode().Text(), first.Text()); !strings.Contains(out, "This is not the recovery code that counts now.") || !strings.Contains(out, "Your code opened the .env values of 1 project.") {
		t.Fatalf("%s", out)
	}
	if files, err := os.ReadDir(kept); err != nil || len(files) != 1 {
		t.Fatalf("%v %v", files, err)
	}
	if err := os.RemoveAll(kept); err != nil {
		t.Fatal(err)
	}

	// The file has a copy for the first code alone: that code opens it, though another one counts now.
	old := copies
	second, _ := next(key, 2)
	copies = old
	if out := open(second.Text()); !strings.Contains(out, "shop/.env did not come back: it does not open with this code.") {
		t.Fatalf("%s", out)
	}
	if out := open(first.Text()); !strings.Contains(out, "Your code opened the .env values of 1 project.") {
		t.Fatalf("%s", out)
	}
	if files, err := os.ReadDir(kept); err != nil || len(files) != 1 {
		t.Fatalf("%v %v", files, err)
	}
	copies = []contract.Signed{}
	if out := open(first.Text()); !strings.Contains(out, "no .env values for this code") {
		t.Fatalf("%s", out)
	}
}
