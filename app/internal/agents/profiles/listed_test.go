package profiles

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// onPath looks for Node.js and npm on this process's PATH.
func onPath() *Scanner {
	return NewScanner(os.Getenv("PATH"), func() []string { return nil }, contract.SystemClock)
}

func failedListed(t *testing.T, err error, why string) {
	t.Helper()
	if !contract.IsCode(err, contract.CodeInstallFailed) || !strings.HasSuffix(err.Error(), "Goose could not be installed: "+why) {
		t.Errorf("error %v, want %s", err, why)
	}
}

// version is an agent of the list with an archive of 300 files that all hold v.
func version(t *testing.T, v string) (a contract.ListedAgent, gets *atomic.Int32) {
	t.Helper()
	parts := []part{{name: "bin/agent", body: v}}
	for i := range 299 {
		parts = append(parts, part{name: fmt.Sprintf("lib/%d/%d", i%10, i), body: v})
	}
	d, gets := served(t, "agent.tar.gz", tarGz(t, parts...), "bin/agent")
	return listedAt(d), gets
}

// whole reports what version the copy at tree is, "" for none, and fails when it is a mix or a part of one.
func whole(t *testing.T, tree string) (v string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(tree, installMarker)); err != nil {
		return ""
	}
	v = content(t, filepath.Join(tree, "bin", "agent"))
	for i := range 299 {
		if got := content(t, filepath.Join(tree, "lib", strconv.Itoa(i%10), strconv.Itoa(i))); got != v {
			t.Errorf("%s is no whole copy of %q: %d holds %q", tree, v, i, got)
		}
	}
	return v
}

var settled = []string{".goose.lock", ".goose.use", "goose"}

func TestInstallListed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agents")
	one, gets := version(t, "one")
	want := []string{filepath.Join(dir, "goose", "bin", "agent")}
	for range 3 {
		if argv, err := onPath().InstallListed(t.Context(), one, dir, here); err != nil || !slices.Equal(argv, want) {
			t.Fatalf("%v %v", argv, err)
		}
	}
	if gets.Load() != 1 {
		t.Errorf("%d downloads of a complete copy", gets.Load())
	}
	two, _ := version(t, "two")
	gone := two
	gone.Archives = map[string]contract.ListedArchive{here: {URL: two.Archives[here].URL, SHA256: one.Archives[here].SHA256[1:] + "0", Entry: "bin/agent"}}
	_, err := onPath().InstallListed(t.Context(), gone, dir, here)
	failedListed(t, err, "the download is not the pinned archive (its SHA-256 is another)")
	if got := whole(t, filepath.Join(dir, "goose")); got != "one" {
		t.Errorf("after an install that failed the copy is %q", got)
	}
	if _, err := onPath().InstallListed(t.Context(), two, dir, here); err != nil || whole(t, filepath.Join(dir, "goose")) != "two" {
		t.Error(err)
	}
	if got := names(t, dir); !slices.Equal(got, settled) {
		t.Errorf("the folder holds %v", got)
	}
	_, err = onPath().InstallListed(t.Context(), two, dir, "plan9-386")
	failedListed(t, err, "there is none for plan9-386")
	two.Kind = "../goose"
	_, err = onPath().InstallListed(t.Context(), two, dir, here)
	failedListed(t, err, "this is no agent of the list")
}

// An archive cannot bring the marker that says that a copy is complete.
func TestInstallListedForeignMarker(t *testing.T) {
	dir := t.TempDir()
	d, _ := served(t, "a.tar.gz", tarGz(t, part{name: "agent", body: "x"}, part{name: installMarker, body: "x"}), "agent")
	if _, err := onPath().InstallListed(t.Context(), listedAt(d), dir, here); err == nil {
		t.Error("it was installed")
	}
	if got := names(t, dir); slices.Contains(got, "goose") || slices.Contains(got, ".goose.partial") {
		t.Errorf("the folder holds %v", got)
	}
}

// The folder can be a link, to a larger disk. A copy cannot: what a link leads to is not ours, so it is neither used nor changed.
func TestInstallListedThroughLinks(t *testing.T) {
	base := t.TempDir()
	real, dir, theirs := filepath.Join(base, "real"), filepath.Join(base, "agents"), filepath.Join(base, "theirs")
	one, _ := version(t, "one")
	if _, err := onPath().InstallListed(t.Context(), one, theirs, here); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, dir); err != nil {
		t.Skip("no links here: ", err)
	}
	if err := os.Symlink(filepath.Join(theirs, "goose"), filepath.Join(real, "goose")); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"one", "two"} {
		a := one
		if v == "two" {
			a, _ = version(t, "two")
		}
		if _, err := onPath().InstallListed(t.Context(), a, dir, here); err != nil {
			t.Fatal(err)
		}
		if st, err := os.Lstat(filepath.Join(real, "goose")); err != nil || !st.IsDir() {
			t.Errorf("the copy is a link still: %v", err)
		}
		if got := whole(t, filepath.Join(real, "goose")); got != v {
			t.Errorf("the copy is %q, want %q", got, v)
		}
	}
	if err := RemoveListed(t.Context(), dir, "goose"); err != nil {
		t.Error(err)
	}
	if got := whole(t, filepath.Join(theirs, "goose")); got != "one" {
		t.Errorf("their copy is %q", got)
	}
}

// Every state in which a kill can leave the folder: the old copy or the new one is there or comes back without a download,
// and the next run leaves nothing beside it.
func TestAfterAKill(t *testing.T) {
	one, _ := version(t, "one")
	two, gets := version(t, "two")
	copyAt := func(t *testing.T, a contract.ListedAgent, at string) {
		t.Helper()
		dir := t.TempDir()
		if _, err := onPath().InstallListed(t.Context(), a, dir, here); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, "goose"), at); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name    string
		make    func(t *testing.T, tree, partial, old string)
		without string // what is there again without a download
	}{
		{"in the download", func(t *testing.T, tree, partial, _ string) {
			copyAt(t, one, tree)
			write(t, filepath.Join(partial, ".download"), "half")
		}, "one"},
		{"before the first rename", func(t *testing.T, tree, partial, _ string) { copyAt(t, one, tree); copyAt(t, two, partial) }, "one"},
		{"between the renames", func(t *testing.T, _, partial, old string) { copyAt(t, one, old); copyAt(t, two, partial) }, "one"},
		{"after the second rename", func(t *testing.T, tree, _, old string) { copyAt(t, two, tree); copyAt(t, one, old) }, "two"},
		{"while the old copy goes", func(t *testing.T, tree, _, old string) {
			copyAt(t, two, tree)
			write(t, filepath.Join(old, "lib", "1", "1"), "one")
		}, "two"},
		{"in a removal", func(t *testing.T, _, _, old string) { write(t, filepath.Join(old, "bin", "agent"), "one") }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			tree := filepath.Join(dir, "goose")
			c.make(t, tree, filepath.Join(dir, ".goose.partial"), filepath.Join(dir, ".goose.old"))
			want := map[string]contract.ListedAgent{"one": one, "two": two, "": two}[c.without]
			pin := want.Archives[here]
			offline := want
			offline.Archives = map[string]contract.ListedArchive{here: {URL: "http://127.0.0.1:1/a.tar.gz", SHA256: pin.SHA256, Entry: pin.Entry}}
			if _, err := onPath().InstallListed(t.Context(), offline, dir, here); (err == nil) != (c.without != "") {
				t.Errorf("without a network: %v", err)
			}
			if got := whole(t, tree); got != c.without {
				t.Errorf("without a network the copy is %q", got)
			}
			before := gets.Load()
			if _, err := onPath().InstallListed(t.Context(), two, dir, here); err != nil || whole(t, tree) != "two" {
				t.Errorf("the next run: %v", err)
			}
			if n := gets.Load() - before; (n == 0) != (c.without == "two") {
				t.Errorf("%d downloads", n)
			}
			if got := names(t, dir); slices.Contains(got, ".goose.partial") || slices.Contains(got, ".goose.old") {
				t.Errorf("the folder holds %v", got)
			}
		})
	}
}

// inProcess is this test program as another process that installs a, for what one process cannot show.
func inProcess(t *testing.T, a contract.ListedAgent, dir string, env ...string) *exec.Cmd {
	t.Helper()
	pin := a.Archives[here]
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInstallProcess$")
	tmp := t.TempDir()
	cmd.Env = append(os.Environ(), "LF_TEST_INSTALL="+strings.Join([]string{dir, pin.URL, pin.SHA256, pin.Entry}, "\n"), "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

func TestInstallProcess(t *testing.T) {
	in := strings.Split(os.Getenv("LF_TEST_INSTALL"), "\n")
	if len(in) != 4 {
		return // it is a test only for those that start it
	}
	if _, err := onPath().InstallListed(t.Context(), listedAt(download{url: in[1], sha256: in[2], entry: in[3]}), in[0], here); err != nil {
		t.Fatal(err)
	}
}

// A process that is killed anywhere in an install leaves a whole copy, and the next install works.
func TestKilledInstall(t *testing.T) {
	one, _ := version(t, "one")
	two, _ := version(t, "two")
	data := tarGz(t, part{name: "bin/agent", body: "three"})
	half := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data[:len(data)/2])
		_ = http.NewResponseController(w).Flush()
		half <- struct{}{}
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	stalls := listedAt(download{url: srv.URL + "/a.tar.gz", sha256: hash(data), entry: "bin/agent"})

	started := make(chan struct{}, 1)
	pin := two.Archives[here]
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		http.Redirect(w, r, pin.URL, http.StatusFound)
	}))
	t.Cleanup(proxy.Close)
	seen := two
	seen.Archives = map[string]contract.ListedArchive{here: {URL: proxy.URL + "/agent.tar.gz", SHA256: pin.SHA256, Entry: pin.Entry}}

	// How long an install takes after its download began, so that the kills meet every part of it.
	begin := func(dir string, a contract.ListedAgent, sign chan struct{}) *exec.Cmd {
		t.Helper()
		if _, err := onPath().InstallListed(t.Context(), one, dir, here); err != nil {
			t.Fatal(err)
		}
		cmd := inProcess(t, a, dir)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-sign:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("the other process asked for nothing in 30 s")
		}
		return cmd
	}
	full := begin(t.TempDir(), seen, started)
	at := time.Now()
	if err := full.Wait(); err != nil {
		t.Fatal(err)
	}
	took := time.Since(at)

	after := func(dir string) {
		t.Helper()
		tree, old := filepath.Join(dir, "goose"), filepath.Join(dir, ".goose.old")
		if whole(t, tree) == "" && whole(t, old) != "one" {
			t.Errorf("no copy is left: %v", names(t, dir))
		}
		if _, err := onPath().InstallListed(t.Context(), two, dir, here); err != nil || whole(t, tree) != "two" {
			t.Errorf("the next install: %v", err)
		}
		if got := names(t, dir); !slices.Equal(got, settled) {
			t.Errorf("the folder holds %v", got)
		}
	}
	const kills = 12
	for i := range kills {
		dir := t.TempDir()
		cmd := begin(dir, seen, started)
		time.Sleep(took * time.Duration(i) / kills)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		after(dir)
	}
	dir := t.TempDir()
	cmd := begin(dir, stalls, half)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	after(dir)
}

// Two daemons, and more: one downloads, the others take its copy.
func TestInstallListedInProcesses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agents")
	one, gets := version(t, "one")
	var wg sync.WaitGroup
	for range 4 {
		cmd := inProcess(t, one, dir)
		wg.Go(func() {
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
	wg.Wait()
	if gets.Load() != 1 || whole(t, filepath.Join(dir, "goose")) != "one" {
		t.Errorf("%d downloads", gets.Load())
	}
	if got := names(t, dir); !slices.Equal(got, settled) {
		t.Errorf("the folder holds %v", got)
	}
}

// A download goes through the proxy of the environment.
func TestInstallListedProxy(t *testing.T) {
	data := tarGz(t, part{name: "agent", body: "x"})
	var asked atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.String())
		_, _ = w.Write(data)
	}))
	t.Cleanup(proxy.Close)
	a := listedAt(download{url: "http://downloads.test/a.tar.gz", sha256: hash(data), entry: "agent"})
	if out, err := inProcess(t, a, t.TempDir(), "HTTP_PROXY="+proxy.URL, "http_proxy="+proxy.URL, "NO_PROXY=", "no_proxy=").CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
	if asked.Load() != "http://downloads.test/a.tar.gz" {
		t.Errorf("the proxy was asked for %v", asked.Load())
	}
}

func TestInstallListedStops(t *testing.T) {
	dir := t.TempDir()
	one, _ := version(t, "one")
	if _, err := onPath().InstallListed(t.Context(), one, dir, here); err != nil {
		t.Fatal(err)
	}
	asked := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		asked <- struct{}{}
		<-r.Context().Done() // a download that stands still
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-asked; cancel() }()
	_, err := onPath().InstallListed(ctx, listedAt(download{url: srv.URL + "/a.tar.gz", sha256: hash(nil), entry: "agent"}), dir, here)
	failedListed(t, err, "it was stopped")
	if got := names(t, dir); !slices.Equal(got, settled) || whole(t, filepath.Join(dir, "goose")) != "one" {
		t.Errorf("the folder holds %v", got)
	}
}

// A copy that is held stays as it is: a new version and a removal wait for its end.
func TestHoldListed(t *testing.T) {
	dir := t.TempDir()
	tree := filepath.Join(dir, "goose")
	if _, err := HoldListed(t.Context(), dir, "goose"); !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Errorf("a copy that is not there was held: %v", err)
	}
	one, _ := version(t, "one")
	two, gets := version(t, "two")
	if _, err := onPath().InstallListed(t.Context(), one, dir, here); err != nil {
		t.Fatal(err)
	}
	var releases []func()
	for range 2 { // two sessions
		release, err := HoldListed(t.Context(), dir, "goose")
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	if _, err := onPath().InstallListed(t.Context(), one, dir, here); err != nil {
		t.Errorf("a third session of the same version: %v", err)
	}
	soon := func() context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	_, err := onPath().InstallListed(soon(), two, dir, here)
	failedListed(t, err, "it took too long")
	releases[0]()
	if err := RemoveListed(soon(), dir, "goose"); !contract.IsCode(err, contract.CodeInternal) || !strings.HasSuffix(err.Error(), "could not be removed: it is still in use") {
		t.Errorf("a removal: %v", err)
	}
	if whole(t, tree) != "one" || gets.Load() != 0 {
		t.Errorf("the copy that was held is %q after %d downloads", whole(t, tree), gets.Load())
	}
	done := make(chan error, 1)
	go func() {
		_, err := onPath().InstallListed(t.Context(), two, dir, here)
		done <- err
	}()
	releases[1]()
	if err := <-done; err != nil || whole(t, tree) != "two" {
		t.Errorf("after the last end: %v", err)
	}
}

func TestRemoveListed(t *testing.T) {
	dir := t.TempDir()
	one, _ := version(t, "one")
	if _, err := onPath().InstallListed(t.Context(), one, dir, here); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".goose.partial", "half"), "x")
	write(t, filepath.Join(dir, ".goose.old", "half"), "x")
	write(t, filepath.Join(dir, "cline", "other"), "x")
	unlock, err := lock(t.Context(), filepath.Join(dir, ".goose.lock")) // an install that runs
	if err != nil {
		t.Fatal(err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if err := RemoveListed(stopped, dir, "goose"); err == nil || !strings.HasSuffix(err.Error(), "it was stopped") || whole(t, filepath.Join(dir, "goose")) != "one" {
		t.Errorf("a removal beside an install: %v", err)
	}
	unlock()
	for range 2 { // the second finds nothing
		if err := RemoveListed(t.Context(), dir, "goose"); err != nil {
			t.Error(err)
		}
		if got := names(t, dir); !slices.Equal(got, []string{".goose.lock", ".goose.use", "cline"}) {
			t.Errorf("the folder holds %v", got)
		}
	}
	for _, kind := range []string{"", ".", "..", "../x", "a/b", "Goose"} {
		if err := RemoveListed(t.Context(), dir, kind); err == nil {
			t.Errorf("the kind %q was removed", kind)
		}
	}
	missing := filepath.Join(dir, "missing")
	if err := RemoveListed(t.Context(), missing, "goose"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a removal made its folder: %v", err)
	}
}

// npmPackage is a package as npm packs it.
func npmPackage(t *testing.T, pkg map[string]any, files ...part) []byte {
	t.Helper()
	b, err := json.Marshal(pkg)
	if err != nil {
		t.Fatal(err)
	}
	return tarGz(t, append([]part{{name: "package/package.json", body: string(b)}}, files...)...)
}

// The real npm, with a registry of three small packages: one with an install script, and its optional ones for this system
// and for another.
func TestInstallListedRealNpm(t *testing.T) {
	npm, err := npmCommand(os.Getenv("PATH"))
	if err != nil {
		t.Skip(err)
	}
	out, err := exec.Command("node", "-p", "process.platform").Output()
	if err != nil {
		t.Skip("no Node.js: ", err)
	}
	platform := strings.TrimSpace(string(out))
	home, _ := os.UserHomeDir()                                                                    // of these tests, see TestMain
	write(t, filepath.Join(home, ".npmrc"), "offline=true\nignore-scripts=false\nomit=optional\n") // npm must not read it
	t.Cleanup(func() { _ = os.Remove(filepath.Join(home, ".npmrc")) })

	ran := filepath.Join(t.TempDir(), "ran")
	script := "node -e \"require('fs').writeFileSync(process.env.INIT_CWD + '/ran', '')\""
	optional := map[string]string{"agent-here": "1.0.0", "agent-elsewhere": "1.0.0"}
	tarballs := map[string][]byte{
		"agent": npmPackage(t, map[string]any{"name": "agent", "version": "1.0.0", "bin": "cli.js", "optionalDependencies": optional,
			"scripts": map[string]string{"preinstall": script, "install": script, "postinstall": "echo x > " + strconv.Quote(ran)}},
			part{name: "package/cli.js", body: "console.log(require('agent-here'))"}),
		"agent-here":      npmPackage(t, map[string]any{"name": "agent-here", "version": "1.0.0", "os": []string{platform}}, part{name: "package/index.js", body: "module.exports = 'it runs'"}),
		"agent-elsewhere": npmPackage(t, map[string]any{"name": "agent-elsewhere", "version": "1.0.0", "os": []string{"sunos"}}, part{name: "package/index.js", body: ""}),
	}
	var missing atomic.Value
	missing.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".tgz")
		if data, ok := tarballs[name]; ok && name != missing.Load() {
			_, _ = w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	lockfile := func(change string) []byte {
		packages := map[string]any{"": map[string]any{"name": "cline", "version": "0.0.0", "dependencies": map[string]string{"agent": "1.0.0"}}}
		for name, data := range tarballs {
			sum := sha512.Sum512(append(data, change...))
			p := map[string]any{"version": "1.0.0", "resolved": srv.URL + "/" + name + ".tgz", "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}
			switch name {
			case "agent":
				p["hasInstallScript"], p["optionalDependencies"] = true, optional
			case "agent-here":
				p["optional"], p["os"] = true, []string{platform}
			case "agent-elsewhere":
				p["optional"], p["os"] = true, []string{"sunos"}
			}
			packages["node_modules/"+name] = p
		}
		b, err := json.MarshalIndent(map[string]any{"name": "cline", "version": "0.0.0", "lockfileVersion": 3, "requires": true, "packages": packages}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if runtime.GOOS != "windows" { // npm 12 takes packages from its registry only, so this one is it
		bin := t.TempDir()
		standIn(t, filepath.Join(bin, "npm"), "exec "+npm[0]+` "$@" --registry=`+srv.URL+"/")
		npm = []string{filepath.Join(bin, "npm")}
		t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	}
	dir := filepath.Join(t.TempDir(), "with a space & a %PATH%")
	a := contract.ListedAgent{Kind: "cline", Name: "Cline", Version: "1.0.0", Npm: &contract.ListedNpm{Package: "agent", Entry: "cli.js", Node: &contract.ListedNode{Min: "18.0.0"}}}
	install := func(lockfile []byte) ([]string, error) {
		return installListed(t.Context(), os.Getenv("PATH"), a, dir, here, func(string) ([]byte, error) { return lockfile, nil })
	}
	argv, err := install(lockfile(""))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(argv[0], argv[1:]...).Output(); err != nil || strings.TrimSpace(string(out)) != "it runs" {
		t.Errorf("the program says %q: %v", out, err)
	}
	modules := filepath.Join(dir, "cline", "node_modules")
	if got := names(t, modules); !slices.Equal(got, []string{".package-lock.json", "agent", "agent-here"}) {
		t.Errorf("npm installed %v", got)
	}
	for _, file := range []string{ran, filepath.Join(dir, "cline", "ran"), filepath.Join(modules, "agent", "ran")} {
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("an install script ran: %s", file)
		}
	}
	if got := names(t, filepath.Join(dir, "cline")); !slices.Equal(got, []string{installMarker, "node_modules", "package-lock.json", "package.json"}) {
		t.Errorf("the copy holds %v", got)
	}

	// An optional package that does not come, or another byte in any package: no new copy, and the old one runs.
	missing.Store("agent-here")
	again := append(lockfile(""), '\n')
	if _, err := install(again); err == nil || err.Error() != "npm could not get its part agent-here" {
		t.Errorf("without the package of this system: %v", err)
	}
	if runtime.GOOS != "windows" {
		bin := t.TempDir() // npm asks again for more than two minutes when a hash is another
		standIn(t, filepath.Join(bin, "npm"), "exec "+npm[0]+` "$@" --fetch-retries=0`)
		t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
		if _, err := install(lockfile("another")); err == nil || err.Error() != "npm failed with EINTEGRITY" {
			t.Errorf("with other bytes: %v", err)
		}
	}
	if out, err := exec.Command(argv[0], argv[1:]...).Output(); err != nil || strings.TrimSpace(string(out)) != "it runs" {
		t.Errorf("then the old copy says %q: %v", out, err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{".cline.lock", ".cline.use", "cline"}) {
		t.Errorf("the folder holds %v", got)
	}
}

// A disk that is full in the middle of an install leaves the old copy, which works. LUNAFOLD_TEST_SMALL_DISK is a folder on
// a disk of its own with 10 to 60 MB.
func TestInstallListedFullDisk(t *testing.T) {
	disk := os.Getenv("LUNAFOLD_TEST_SMALL_DISK")
	if disk == "" {
		t.Skip("no small disk")
	}
	free := freeBytes
	t.Cleanup(func() { freeBytes = free })
	freeBytes = func(string) (int64, error) { return 1 << 40, nil } // something else fills it after the check
	one, _ := version(t, "one")
	if _, err := onPath().InstallListed(t.Context(), one, disk, here); err != nil {
		t.Fatal(err)
	}
	large, _ := served(t, "a.tar.gz", tarGz(t, part{name: "agent", body: strings.Repeat("0", 100_000_000)}), "agent")
	_, err := onPath().InstallListed(t.Context(), listedAt(large), disk, here)
	failedListed(t, err, "the disk is full")
	freeBytes = free
	_, err = onPath().InstallListed(t.Context(), listedAt(large), disk, here)
	if err == nil || !strings.Contains(err.Error(), "the disk needs ") {
		t.Errorf("a disk that is too small: %v", err)
	}
	if got := names(t, disk); !slices.Equal(got, settled) || whole(t, filepath.Join(disk, "goose")) != "one" {
		t.Errorf("the folder holds %v", got)
	}
}

// Which packages of a lockfile must be there: none for another system, nor what only such a one needs.
func TestNpmLockMissing(t *testing.T) {
	lock, err := readNpmLock([]byte(`{"packages":{
		"": {"dependencies":{"agent":"1"}},
		"node_modules/agent": {"dependencies":{"part":"1","bundled":"1"},"optionalDependencies":{"mac":"1","arm":"1","musl":"1","notwin":"1","unknown":"1"}},
		"node_modules/agent/node_modules/bundled": {"inBundle":true},
		"node_modules/agent/node_modules/part": {"dependencies":{"deep":"1"}},
		"node_modules/part": {"os":["sunos"]},
		"node_modules/deep": {},
		"node_modules/mac": {"os":["darwin"],"dependencies":{"formac":"1"}},
		"node_modules/formac": {},
		"node_modules/arm": {"os":["linux","darwin"],"cpu":["arm64"],"libc":["glibc"]},
		"node_modules/musl": {"os":["linux"],"libc":["musl"]},
		"node_modules/notwin": {"os":["!win32"]}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	all := []string{"agent", "agent/node_modules/part", "deep", "mac", "formac", "arm", "notwin"}
	for system, needs := range map[nodeJS][]string{
		{os: "linux", cpu: "arm64"}:  {"agent", "agent/node_modules/part", "deep", "arm", "notwin"},
		{os: "darwin", cpu: "arm64"}: {"agent", "agent/node_modules/part", "deep", "mac", "formac", "arm", "notwin"},
		{os: "win32", cpu: "x64"}:    {"agent", "agent/node_modules/part", "deep"},
	} {
		for _, without := range append([]string{""}, all...) {
			tree := t.TempDir()
			for _, name := range all {
				if name != without {
					write(t, filepath.Join(tree, "node_modules", name, "package.json"), "{}")
				}
			}
			if got := lock.missing(tree, system); (got != "") != slices.Contains(needs, without) || got != "" && got != filepath.Base(without) {
				t.Errorf("on %v without %q: %q is missing", system, without, got)
			}
		}
	}
}
