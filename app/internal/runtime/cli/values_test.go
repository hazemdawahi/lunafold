//go:build !windows

package cli

import (
	"context"
	"encoding/json"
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
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// values.md §7: `values send` says per file how many values it has, per machine what happened, what was left out and why,
// and never a value.
func TestValuesSend(t *testing.T) {
	r, world := valuesRig(t, contract.KindComputer, contract.KindServer, contract.KindServer)
	world.Change(0, func(l *contract.MachineList) {
		l.Machines[1].Name, l.Machines[2].Name = "gpu-box", "My box"
		l.Machines[1].Values.Only = []contract.ValuesProject{{SpaceID: r.spaceID, Root: "shop"}}
	})
	gpu := world.M[1]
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
			text := signedText(t, gpu, c)
			res.Copies = append(res.Copies, contract.CopyResult{To: text.To, Status: contract.CopyStored, Version: text.Version})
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
	code, out, errOut := r.run(t, "", "values", "send", filepath.Join(work, "shop/web"))
	want := `shop
  .env: 2 values
    your recovery code: sealed and sent
    gpu-box: sealed and sent
  web/.env.local: 1 value
    your recovery code: sealed and sent
    gpu-box: sealed and sent
  .env.link is not sent: a link
My box may not have them. To let it: lunafold values allow 'My box'
your hub cannot read what is sealed
`
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("exit %d, %q\n%s\nwant\n%s", code, errOut, out, want)
	}
	if len(puts) != 2 || len(puts[0].Copies) != 2 || puts[0].Root != "shop" {
		t.Fatalf("sent %+v", puts)
	}
	private, err := os.ReadFile(filepath.Join(gpu.Dir, "values", "key"))
	if err != nil {
		t.Fatal(err)
	}
	sealed := signedText(t, gpu, puts[0].Copies[1])
	text, err := contract.OpenSealed(strings.TrimSpace(string(private)), contract.EnvSealContext(signtest.Workspace, gpu.ID, puts[0].ValuesFileRef, sealed.Version), sealed.Sealed)
	if err != nil || string(text) != "A=s3cret-1\nB=s3cret-2\n" {
		t.Errorf("the server opens %q %v", text, err)
	}

	// What the owner lets sync may stand readable at the hub all the same.
	const words = "four words are good"
	aPassword(t, world, words)
	if said, err := hereYes(t, r, world, contract.HereAsk{Kind: contract.HereSecret, SpaceID: r.spaceID, Pattern: "shop/web/"}, "1", words); err != nil ||
		!strings.Contains(said, "Now: shop/web/.env.local.") || !strings.Contains(said, `allowed "shop/web/" in work`) {
		t.Fatalf("allow-secret: %v %q", err, said)
	}
	if code, out, _ := r.run(t, "", "values", "send", filepath.Join(work, "shop")); code != 0 || strings.Count(out, "your hub can read it") != 1 ||
		!strings.Contains(out, "web/.env.local: 1 value\n    your recovery code: sealed and sent\n    gpu-box: sealed and sent\n    you let it sync (") {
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
	if code, out, _ := r.run(t, "n\n", "values", "forget", filepath.Join(work, "shop/web")); code != 0 || out != "Nothing was changed.\n" || len(forgot) != 0 {
		t.Errorf("a no: %d %q, asked %q", code, out, forgot)
	}
	if code, out, errOut := r.run(t, "y\n", "values", "forget", filepath.Join(work, "shop/web")); code != 0 || !strings.Contains(errOut, "also the copies that only your recovery code opens") || !strings.HasPrefix(out, "shop/web: your hub forgot") ||
		len(forgot) != 1 || !strings.HasPrefix(forgot[0], "recovery=1&root=shop%2Fweb&spaceId=spc_") {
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

// The help names the one that a person needs, and what is wrong with a line is answered with how each of them is written.
func TestValuesUsage(t *testing.T) {
	r := newRig(t, true)
	if _, out, errOut := r.run(t, "", "help"); strings.Count(out+errOut, "lunafold values ") != 1 || !strings.Contains(errOut, "lunafold values allow <server>") {
		t.Errorf("the help: %q", errOut)
	}
	for _, args := range [][]string{{}, {"nonsense"}, {"send", "a", "b"}, {"send", "--to", "x"}, {"trust", "--ssh", "box"}, {"allow"}, {"allow", "--all"}, {"take-back", "a", "b", "c"}, {"make"}, {"make", "A", "--stdin"}, {"make", "A", "--file"}} {
		if code, _, errOut := r.run(t, "", append([]string{"values"}, args...)...); code != exitUsage || !strings.Contains(errOut, "usage: lunafold values send") {
			t.Errorf("%q: %d %q", args, code, errOut)
		}
	}
}
