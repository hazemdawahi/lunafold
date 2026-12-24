//go:build !windows

package cli

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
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

// values.md §7: `values send` says per file how many values it has, per machine what happened, what was left out and why,
// and never a value.
func TestValuesSend(t *testing.T) {
	r := newRig(t, true)
	private, key, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	devices := []contract.Device{{DeviceID: "dev_box", Kind: contract.DeviceMachine, Name: "gpu-box", SealKey: key},
		{DeviceID: "dev_new", Kind: contract.DeviceMachine, Name: "new-box", SealKey: strings.Replace(key, "B", "BA", 1)}, {DeviceID: "dev_old", Kind: contract.DeviceMachine, Name: "old-box"}}
	r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: devices})
	})
	old := false
	r.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		if old {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(contract.ValuesView{})
	})
	var puts []contract.PutValuesFileRequest
	r.router.Handle("PUT /v1/values/files", func(w http.ResponseWriter, q *http.Request) {
		var req contract.PutValuesFileRequest
		if err := json.NewDecoder(q.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		puts = append(puts, req)
		res := contract.PutValuesFileResponse{Copies: []contract.CopyResult{}}
		for _, c := range req.Copies {
			res.Copies = append(res.Copies, contract.CopyResult{To: c.To, Status: contract.CopyStored, Version: c.Version})
		}
		_ = json.NewEncoder(w).Encode(res)
	})
	work := filepath.Join(r.home, "work")
	writeIn(t, work, "shop/.git/HEAD", "x", 0o644)
	writeIn(t, work, "shop/.env", "A=s3cret-1\nB=s3cret-2\n", 0o600)
	writeIn(t, work, "shop/web/.env.local", "C=s3cret-3\n", 0o600)
	if err := os.Symlink(".env", filepath.Join(work, "shop/.env.link")); err != nil {
		t.Fatal(err)
	}
	_, calls := aServer(t, r, "", "SEAL_KEY="+key)
	if code, _, errOut := r.run(t, "", "values", "trust", "--ssh", "box"); code != 0 || len(*calls) != 1 {
		t.Fatalf("trust: %d %q", code, errOut)
	}

	code, out, errOut := r.run(t, "", "values", "send", filepath.Join(work, "shop/web"))
	want := `shop
  .env: 2 values
    gpu-box: sealed and sent
  web/.env.local: 1 value
    gpu-box: sealed and sent
  .env.link is not sent: a link
nothing is sealed for new-box: this computer does not know its key: run ` + "`lunafold values trust --ssh [user@]host`" + `
nothing is sealed for old-box: its Lunafold is older and has no key: update it
your hub cannot read what is sealed, and a server gets it only after your yes
`
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("exit %d, %q\n%s\nwant\n%s", code, errOut, out, want)
	}
	if len(puts) != 2 || len(puts[0].Copies) != 1 || puts[0].Root != "shop" {
		t.Fatalf("sent %+v", puts)
	}
	cfg, err := (&Env{Home: r.home}).loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	text, err := contract.OpenSealed(private, contract.EnvSealContext(cfg.DeploymentID, "dev_box", puts[0].ValuesFileRef, 1), puts[0].Copies[0].Sealed)
	if err != nil || string(text) != "A=s3cret-1\nB=s3cret-2\n" {
		t.Errorf("the server opens %q %v", text, err)
	}

	// What the owner lets sync may stand readable at the hub all the same.
	if code, _, errOut := r.run(t, "", "spaces", "allow-secret", "work", "shop/web/", "--yes"); code != 0 {
		t.Fatalf("allow-secret: %d %q", code, errOut)
	}
	if code, out, _ := r.run(t, "", "values", "send", filepath.Join(work, "shop")); code != 0 || strings.Count(out, "your hub can read it") != 1 ||
		!strings.Contains(out, "web/.env.local: 1 value\n    gpu-box: sealed and sent\n    you let it sync (") {
		t.Errorf("a file that the owner lets sync: %d %q", code, out)
	}

	writeIn(t, work, "empty/a.txt", "", 0o644)
	if code, out, _ := r.run(t, "", "values", "send", filepath.Join(work, "empty")); code != 0 || !strings.HasPrefix(out, "empty has no environment file to send\n") {
		t.Errorf("nothing to send: %d %q", code, out)
	}
	// A project that is part of the one around it by now, said for exactly this folder.
	var forgot []string
	r.router.Handle("DELETE /v1/values/files", func(w http.ResponseWriter, q *http.Request) {
		forgot = append(forgot, q.URL.RawQuery)
		w.WriteHeader(http.StatusNoContent)
	})
	if code, out, errOut := r.run(t, "", "values", "forget", filepath.Join(work, "shop/web")); code != 0 || !strings.HasPrefix(out, "shop/web: your hub forgot") ||
		len(forgot) != 1 || !strings.HasPrefix(forgot[0], "root=shop%2Fweb&spaceId=spc_") {
		t.Errorf("forget: %d %q %q, asked %q", code, out, errOut, forgot)
	}
	if code, _, _ := r.run(t, "", "values", "forget", "a", "b"); code != exitUsage || len(forgot) != 1 {
		t.Errorf("two folders: %d", code)
	}
	old = true
	if code, _, errOut := r.run(t, "", "values", "send", work); code != exitError || !strings.Contains(errOut, "hub is older") {
		t.Errorf("an older hub: %d %q", code, errOut)
	}
	for what, args := range map[string][]string{"outside the workspace": {r.home}, "no such folder": {filepath.Join(work, "none")}, "a file": {filepath.Join(work, "shop/.env")}} {
		if code, _, errOut := r.run(t, "", append([]string{"values", "send"}, args...)...); code != exitError || errOut == "" {
			t.Errorf("%s: %d %q", what, code, errOut)
		}
	}
}

// values.md §3.3: for a server whose key nobody read over SSH, `values send` takes the one that the owner's passkey signed,
// with the passkeys that the daemon keeps.
func TestValuesSendAfterAYes(t *testing.T) {
	r := newRig(t, true)
	cfg, err := (&Env{Home: r.home}).loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	k := ownertest.New(t, "psk_1")
	statement := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: cfg.DeploymentID, PasskeyID: k.ID,
		Project: &contract.ValuesProject{SpaceID: r.spaceID, Root: "shop"},
		Keys:    []contract.YesKey{{DeviceID: "dev_box", SealKey: key}}, At: 1, Nonce: strings.Repeat("A", 43)}.Text()
	y := k.Yes(t, cfg.DeploymentID, cfg.RouterURL, 1, func(c *ownertest.Ceremony) { c.Statement = statement })
	r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{{DeviceID: "dev_box", Kind: contract.DeviceMachine, Name: "gpu-box", SealKey: key}}})
	})
	r.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.ValuesView{Yeses: []contract.ValuesYes{{YesID: "yes_1", Statement: y.Statement,
			ClientDataJSON: y.ClientDataJSON, AuthenticatorData: y.AuthenticatorData, Signature: y.Signature}}})
	})
	r.router.Handle("PUT /v1/values/files", func(w http.ResponseWriter, q *http.Request) {
		var req contract.PutValuesFileRequest
		_ = json.NewDecoder(q.Body).Decode(&req)
		res := contract.PutValuesFileResponse{Copies: []contract.CopyResult{}}
		for _, c := range req.Copies {
			res.Copies = append(res.Copies, contract.CopyResult{To: c.To, Status: contract.CopyStored, Version: c.Version})
		}
		_ = json.NewEncoder(w).Encode(res)
	})
	shop := filepath.Dir(writeIn(t, filepath.Join(r.home, "work"), "shop/.env", "A=s3cret-1\n", 0o600))
	if code, out, errOut := r.run(t, "", "values", "send", shop); code != 0 || !strings.Contains(out, "nothing is sealed for gpu-box: this computer does not know its key") {
		t.Errorf("without a passkey here: %d %q %q", code, out, errOut)
	}
	owner.Open(config.PathsIn(filepath.Join(r.home, ".lunafold")).StateDir, cfg.RouterURL, "", slog.New(slog.DiscardHandler)).
		Apply(cfg.DeploymentID, ownertest.Proof(nil, k.Public(t)))
	if code, out, errOut := r.run(t, "", "values", "send", shop); code != 0 || !strings.Contains(out, "gpu-box: sealed and sent") {
		t.Errorf("with it: %d %q %q", code, out, errOut)
	}
}

// A folder that is reached by a link, or typed in another case where the disk folds names, is the same folder.
func TestSpaceOf(t *testing.T) {
	home := t.TempDir()
	writeIn(t, home, "Dev/App/web/a.txt", "", 0o644)
	if err := os.Symlink(filepath.Join(home, "Dev"), filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	spaces := []contract.LocalSpace{{SpaceID: "gone", Path: filepath.Join(home, "none")}, {SpaceID: "spc", Path: filepath.Join(home, "link")}}
	for folder, want := range map[string]string{"Dev": "", "Dev/App/web": "App/web", "link/App": "App"} {
		if s, in, err := spaceOf(spaces, filepath.Join(home, folder)); err != nil || s.SpaceID != "spc" || in != want {
			t.Errorf("%s is %q in %q, %v", folder, in, s.SpaceID, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "dev")); err == nil {
		if _, in, err := spaceOf(spaces, filepath.Join(home, "dev", "App")); err != nil || in != "App" {
			t.Errorf("typed in lower case: %q %v", in, err)
		}
	}
}

// values.md §6.3: on a computer only what is missing or empty, on a machine a marked line; never printed, and never into a
// file that syncs.
func TestValuesMake(t *testing.T) {
	r := newRig(t, true)
	dir := t.TempDir()
	file := writeIn(t, dir, ".env", "A=\nB=s3cret\n", 0o644)
	make := func(environ string, args ...string) (int, string, string) {
		e, out, errOut := r.env("", append([]string{"values", "make"}, args...)...)
		e.Environ = append(e.Environ, environ)
		code := Run(context.Background(), e)
		if all := out.String() + errOut.String(); strings.Contains(all, "s3cret") || strings.Contains(all, "hunter2") {
			t.Errorf("a value is printed: %q", all)
		}
		return code, out.String(), errOut.String()
	}
	read := func(p string) string {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	code, out, errOut := make("", "A", "B", "C", "--file", file)
	if code != 0 || out != "A, C: new in "+real(t, file)+"\n" {
		t.Fatalf("on a computer: %d %q %q", code, out, errOut)
	}
	got := read(file)
	if a, _ := envfile.Parse([]byte(got)).Get("A"); len(a) < 26 || strings.Contains(got, envfile.Mark) || !strings.Contains(got, "\nB=s3cret\nC=") || strings.Contains(out, a) {
		t.Errorf("the file is %q", got)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o644 {
		t.Errorf("its mode changed to %v %v", st.Mode(), err)
	}
	if code, out, _ := make("", "A", "C", "--file", file); code != 0 || out != "A, C: there already\n" || read(file) != got {
		t.Errorf("again: %d %q", code, out)
	}

	// A new file is private, also in a folder that is reached by a link, and a link stays one.
	linked := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(dir, linked); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := make("", "A", "--file", filepath.Join(linked, ".env.new")); code != 0 {
		t.Fatalf("a new file: %d %q", code, errOut)
	}
	if st, err := os.Stat(filepath.Join(dir, ".env.new")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("a new file has mode %v %v", st.Mode(), err)
	}
	if err := os.Symlink(".env.new", filepath.Join(dir, ".env.link")); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := make("", "Z", "--file", filepath.Join(dir, ".env.link")); code != 0 || !strings.Contains(read(filepath.Join(dir, ".env.new")), "Z=") {
		t.Errorf("through a link: %d %q", code, errOut)
	}
	if st, err := os.Lstat(filepath.Join(dir, ".env.link")); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v %v", st, err)
	}

	// A server's container: the runner's folder, and no computer set up.
	data := t.TempDir()
	writeIn(t, data, "state/health.json", "{}", 0o600)
	if code, _, _ := make("LUNAFOLD_DATA="+data, "A", "--file", file); code != 0 || strings.Contains(read(file), envfile.Mark) {
		t.Error("a computer that has a folder like a server's was taken for one")
	}
	if err := os.Remove(filepath.Join(r.home, ".lunafold", "config.json")); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := make("LUNAFOLD_DATA="+data, "B", "--file", file); code != 0 || !strings.HasPrefix(out, "B: new in ") || !strings.Contains(read(file), envfile.Mark+"\nB=") || strings.Contains(read(file), "s3cret") {
		t.Errorf("on a machine: %d %q", code, out)
	}
	got = read(file)
	if code, out, _ := make("LUNAFOLD_DATA="+data, "B", "--file", file); code != 0 || out != "B: there already\n" || read(file) != got {
		t.Errorf("on a machine, again: %d %q", code, out)
	}

	// In a repository: what git tracks would be committed.
	repo := filepath.Join(dir, ".env.d") // a name that the last check here allows
	tracked, free := writeIn(t, repo, ".env", "A=s3cret\n", 0o600), writeIn(t, repo, ".env.local", "A=s3cret\n", 0o644)
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "add", "-f", ".env"}} {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "HOME="+r.home, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if os.Geteuid() == 0 { // as on a server: the folder is another user's, and git itself tells root nothing there
		err := filepath.WalkDir(repo, func(p string, _ os.DirEntry, err error) error {
			if err == nil {
				err = os.Lchown(p, 1000, 1000)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(repo)
	for _, args := range [][]string{{"NEW", "--file", tracked}, {"NEW"}} { // by its path, and as the .env of the current folder
		if code, _, errOut := make("", args...); code != exitError || !strings.Contains(errOut, "git tracks") || read(tracked) != "A=s3cret\n" {
			t.Errorf("a tracked file %v: %d %q", args, code, errOut)
		}
	}
	if code, _, errOut := make("", "NEW", "--file", free); code != 0 || !strings.Contains(read(free), "NEW=") {
		t.Errorf("beside a tracked file: %d %q", code, errOut)
	}
	if st, err := os.Stat(free); os.Geteuid() == 0 && (err != nil || st.Sys().(*syscall.Stat_t).Uid != 1000 || st.Mode().Perm() != 0o600) {
		t.Errorf("written by root it is not private and the folder's user's: %v %v", st, err)
	}

	for what, args := range map[string][]string{"a value for a name": {"DB=hunter2", "--file", file}, "a file that syncs": {"A", "--file", filepath.Join(dir, "config.env")},
		"an example": {"A", "--file", filepath.Join(dir, ".env.example")}, "no folder": {"A", "--file", filepath.Join(dir, "none", ".env")}} {
		if code, _, errOut := make("", args...); code != exitError || errOut == "" {
			t.Errorf("%s: %d %q", what, code, errOut)
		}
	}
	if entries, _ := os.ReadDir(dir); slices.ContainsFunc(entries, func(e os.DirEntry) bool { return !strings.HasPrefix(e.Name(), ".env") || e.Name() == ".env.example" }) {
		t.Errorf("left behind: %v", entries)
	}
}

func real(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The owner needs none of these commands: they work, and the help does not name them.
func TestValuesAreNotInTheHelp(t *testing.T) {
	r := newRig(t, true)
	if _, out, errOut := r.run(t, "", "help"); strings.Contains(out+errOut, "values") || strings.Contains(out+errOut, "seal-key") {
		t.Errorf("the help names them: %q", errOut)
	}
	for _, args := range [][]string{{}, {"nonsense"}, {"send", "a", "b"}, {"send", "--to", "x"}, {"make"}, {"make", "A", "--stdin"}, {"make", "A", "--file"}} {
		if code, _, errOut := r.run(t, "", append([]string{"values"}, args...)...); code != exitUsage || !strings.Contains(errOut, "usage: lunafold values send") {
			t.Errorf("%q: %d %q", args, code, errOut)
		}
	}
}
