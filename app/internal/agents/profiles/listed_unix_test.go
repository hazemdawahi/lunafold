//go:build unix

package profiles

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const testLockfile = `{"lockfileVersion":3,"packages":{"":{"name":"cline","version":"0.0.0","dependencies":{"cline":"1.0.0"}},"node_modules/cline":{"version":"1.0.0"}}}`

// An agent of the list by npm: from the lockfile alone, with the optional packages, no script, no secret and no settings.
func TestInstallListedNpm(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	standIn(t, filepath.Join(bin, "node"), "echo v24.15.0 linux arm64")
	npm := `echo "$*" >> ` + bin + `/args; env > ` + bin + `/env
while [ "$1" != --prefix ]; do shift; done
cp "$2/package.json" "$2/package-lock.json" ` + bin + `
mkdir -p "$npm_config_cache/_cacache" "$2/node_modules/cline/bin"
echo {} > "$2/node_modules/cline/package.json"
echo x > "$2/node_modules/cline/bin/cline"
chmod 600 "$2/node_modules/cline/bin/cline"; chmod 777 "$2/node_modules/cline/bin"
echo x > "$2/node_modules/cline/bin/root"; chmod 4755 "$2/node_modules/cline/bin/root"`
	standIn(t, filepath.Join(bin, "npm"), npm)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("ANTHROPIC_API_KEY", "sk-FAKE-for-tests")
	t.Setenv("npm_config_registry", "http://evil.test")
	t.Setenv("HTTPS_PROXY", "http://proxy.test:3128")
	old := syscall.Umask(0o077) // whatever the daemon's is
	defer syscall.Umask(old)

	a := contract.ListedAgent{Kind: "cline", Name: "Cline", Version: "1.0.0", Npm: &contract.ListedNpm{Package: "cline", Entry: "bin/cline"}}
	lockfile := []byte(testLockfile)
	install := func() ([]string, error) {
		argv, err := installListed(t.Context(), os.Getenv("PATH"), a, dir, here, func(string) ([]byte, error) { return lockfile, nil })
		if err != nil {
			return nil, installError(t.Context(), a.Name, err)
		}
		return argv, nil
	}
	want := []string{filepath.Join(bin, "node"), filepath.Join(dir, "cline", "node_modules", "cline", "bin", "cline")}
	for range 2 {
		if argv, err := install(); err != nil || !slices.Equal(argv, want) {
			t.Fatalf("%v %v", argv, err)
		}
	}
	real, err := filepath.EvalSymlinks(dir) // see npmCI
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(real, ".cline.partial")
	if got, want := content(t, filepath.Join(bin, "args")), "ci --omit=dev --include=optional --ignore-scripts --no-audit --no-fund "+
		strings.Join(contract.MachineNpmConfigArgs(), " ")+" --prefix "+tree+"\n"; got != want {
		t.Errorf("npm got %q, want %q", got, want)
	}
	var seen []string
	for line := range strings.Lines(content(t, filepath.Join(bin, "env"))) {
		if name, _, _ := strings.Cut(line, "="); !slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_"}, name) { // the shell's own
			seen = append(seen, name)
		}
	}
	slices.Sort(seen)
	if !slices.Equal(seen, []string{"HOME", "HTTPS_PROXY", "PATH", "npm_config_cache"}) {
		t.Errorf("npm saw %v", seen)
	}
	var pkg struct{ Dependencies map[string]string }
	if err := json.Unmarshal([]byte(content(t, filepath.Join(bin, "package.json"))), &pkg); err != nil || pkg.Dependencies["cline"] != "1.0.0" || len(pkg.Dependencies) != 1 {
		t.Errorf("the package.json is %+v %v", pkg, err)
	}
	if content(t, filepath.Join(bin, "package-lock.json")) != testLockfile {
		t.Error("npm got another lockfile")
	}
	if got := names(t, filepath.Join(dir, "cline")); !slices.Equal(got, []string{installMarker, "node_modules", "package-lock.json", "package.json"}) {
		t.Errorf("the copy holds %v", got)
	}
	// Everybody can read it, only its owner change it, and nothing in it starts as its owner.
	for file, mode := range map[string]os.FileMode{"": 0o755, "node_modules/cline/bin": 0o755, "node_modules/cline/bin/cline": 0o644,
		"node_modules/cline/bin/root": 0o755, "package.json": 0o644} {
		if st, err := os.Stat(filepath.Join(dir, "cline", file)); err != nil || st.Mode()&^os.ModeDir != mode {
			t.Errorf("%s has the mode %v: %v", file, st.Mode(), err)
		}
	}

	// What npm says when it fails, and what it only mentions: an optional package that did not come can be the program.
	lockfile = []byte(testLockfile + "\n")
	for script, why := range map[string]string{
		"echo 'npm error code EINTEGRITY'; exit 1": "npm failed with EINTEGRITY",
		"echo 'npm error code ENOSPC'; exit 1":     "the disk is full",
		"exit 0":                                   "npm could not get its part cline",
	} {
		standIn(t, filepath.Join(bin, "npm"), script)
		if _, err := install(); err == nil || !strings.HasSuffix(err.Error(), "Cline could not be installed: "+why) {
			t.Errorf("error %v, want %s", err, why)
		}
	}
	if err := hasFile(filepath.Join(dir, "cline"), "node_modules/cline/bin/cline"); err != nil {
		t.Error("a failed install took the old copy away")
	}
	if err := os.Remove(filepath.Join(bin, "npm")); err != nil {
		t.Fatal(err)
	}
	if _, err := install(); err == nil || !strings.HasSuffix(err.Error(), "there is no npm") {
		t.Errorf("without npm: %v", err)
	}
}

// A package that needs another Node.js is not installed, and the error says which one it needs.
func TestInstallListedNode(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	standIn(t, filepath.Join(bin, "npm"), "echo x >> "+bin+"/ran; exit 7")
	from, until := &contract.ListedNode{Min: "24.15.0"}, &contract.ListedNode{Min: "22.13.0", Before: "25.0.0"}
	const wantsFrom, wantsUntil = "it needs Node.js 24.15.0 or later", "it needs Node.js 22.13.0 or later, before 25.0.0"
	for _, c := range []struct {
		node string // what it prints, "" for none
		need *contract.ListedNode
		why  string // "" when npm runs
	}{
		{"", from, wantsFrom + ", and there is none"},
		{"", nil, "it needs Node.js, and there is none"},
		{"v22.19.0", from, wantsFrom + ", and this one is 22.19.0"},
		{"v24.9.0", from, wantsFrom + ", and this one is 24.9.0"},
		{"v24.15.0", from, ""},
		{"v26.0.0", from, ""},
		{"v22.12.0", until, wantsUntil + ", and this one is 22.12.0"},
		{"v25.0.0", until, wantsUntil + ", and this one is 25.0.0"},
		{"v24.99.0", until, ""},
		{"v18.0.0", nil, ""},
		{"a wrapper that asks something", from, wantsFrom + ", and this one does not say its version"},
	} {
		_ = os.Remove(filepath.Join(bin, "node"))
		_ = os.Remove(filepath.Join(bin, "ran"))
		if c.node != "" {
			standIn(t, filepath.Join(bin, "node"), "echo "+c.node+" linux arm64")
		}
		a := contract.ListedAgent{Kind: "cline", Name: "Cline", Npm: &contract.ListedNpm{Package: "cline", Entry: "bin/cline", Node: c.need}}
		_, err := onPath().InstallListed(t.Context(), a, dir, here)
		why := c.why
		if why == "" {
			why = "npm: exit status 7"
		}
		if err == nil || !strings.HasSuffix(err.Error(), "Cline could not be installed: "+why) {
			t.Errorf("with Node.js %q: %v, want %s", c.node, err, why)
		}
		if _, err := os.Stat(filepath.Join(bin, "ran")); (err == nil) != (c.why == "") {
			t.Errorf("with Node.js %q: npm ran: %v", c.node, err == nil)
		}
	}
}

// Node.js and npm come from the folders of the PATH that count, for npm's own first line too: never from a project.
func TestInstallListedSafePath(t *testing.T) {
	space, bin, dir := t.TempDir(), t.TempDir(), t.TempDir()
	mark := filepath.Join(bin, "ran")
	project, synced := filepath.Join(t.TempDir(), "node_modules", ".bin"), filepath.Join(space, "bin")
	for _, folder := range []string{project, synced} {
		for _, name := range []string{"node", "npm"} {
			standIn(t, filepath.Join(folder, name), "echo "+filepath.Join(folder, name)+" >> "+mark+"; echo v24.15.0 linux arm64")
		}
	}
	standIn(t, filepath.Join(bin, "node"), "echo v24.15.0 linux arm64")
	standIn(t, filepath.Join(bin, "npm"), `echo "$PATH" > `+bin+`/path; exit 7`)
	path := strings.Join([]string{project, synced, "bin", bin, "/usr/bin", "/bin"}, ":")
	t.Setenv("PATH", path)
	a, _ := contract.ListedAgentOf("cline")
	_, err := NewScanner(path, func() []string { return []string{space} }, contract.SystemClock).InstallListed(t.Context(), a, dir, here)
	if err == nil || !strings.HasSuffix(err.Error(), "npm: exit status 7") {
		t.Errorf("the npm of a folder that counts did not run: %v", err)
	}
	if ran, err := os.ReadFile(mark); err == nil {
		t.Errorf("these ran:\n%s", ran)
	}
	if got := content(t, filepath.Join(bin, "path")); got != bin+":/usr/bin:/bin\n" {
		t.Errorf("npm has the PATH %s", got)
	}
}

// The lockfile that npm gets is the one that Lunafold ships for the kind.
func TestInstallListedShippedLockfile(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	standIn(t, filepath.Join(bin, "node"), "echo v24.15.0 linux arm64")
	standIn(t, filepath.Join(bin, "npm"), `while [ "$1" != --prefix ]; do shift; done; cp "$2/package.json" `+bin+`; exit 7`)
	for _, kind := range []string{"cline", "qwen"} {
		a, ok := contract.ListedAgentOf(kind)
		if !ok {
			t.Fatal("no agent ", kind)
		}
		_, _ = onPath().InstallListed(t.Context(), a, dir, here)
		if got := content(t, filepath.Join(bin, "package.json")); !strings.Contains(got, `"`+a.Npm.Package+`"`) || !strings.Contains(got, `"`+a.Version+`"`) {
			t.Errorf("%s: the package.json is %s", kind, got)
		}
	}
}

// On a machine root installs and the agents' user runs: he can start the copy and not change it.
func TestInstallListedForTheAgentsUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can start a program as somebody else")
	}
	dir, err := os.MkdirTemp("/opt", "agents-") // a test's own folder is closed to others
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	d, _ := served(t, "a.tar.gz", tarGz(t, part{name: "bin/agent", body: "#!/bin/sh\ncat \"${0%/*}/../lib/x\""}, part{name: "lib/x", body: "it runs"}), "bin/agent")
	argv, err := onPath().InstallListed(t.Context(), listedAt(d), dir, here)
	if err != nil {
		t.Fatal(err)
	}
	asUser := func(argv ...string) (string, error) {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = "/"
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000}}
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := asUser(argv...); err != nil || out != "it runs" {
		t.Errorf("the program says %q: %v", out, err)
	}
	for _, change := range []string{"echo x >> " + argv[0], "rm -f " + argv[0], "touch " + dir + "/goose/new", "mv " + dir + "/goose " + dir + "/other"} {
		if _, err := asUser("/bin/sh", "-c", change); err == nil {
			t.Errorf("the agents' user could do this: %s", change)
		}
	}
}
