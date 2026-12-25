//go:build unix

package profiles

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A program that hangs is ended with what it started, and what a caller did not wait for is not remembered.
func TestScanStopped(t *testing.T) {
	bin := t.TempDir()
	pidFile := filepath.Join(bin, "pid")
	standIn(t, filepath.Join(bin, "opencode"), "/bin/sleep 600 & echo $! > "+pidFile+".new; /bin/mv "+pidFile+".new "+pidFile+"; wait")
	s := NewScanner(bin, noSpaces, fakes.NewClock(time.Unix(1_800_000_000, 0)))
	ps := []contract.AgentProfile{shipped(t, "opencode")}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan []Found)
	go func() { done <- s.Scan(ctx, ps) }()
	var pid int
	eventually(t, "the stand-in starts", func() bool {
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	cancel()
	if got := <-done; len(got) != 1 || !got[0].TooOld || got[0].Err == nil {
		t.Errorf("%+v", got)
	}
	eventually(t, "its child ends", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	standIn(t, filepath.Join(bin, "opencode"), "echo 2.6.6")
	if got := s.Scan(t.Context(), ps); len(got) != 1 || got[0].Version != "2.6.6" {
		t.Errorf("the next scan: %+v", got)
	}
}

// An agent that answered and left a child running, which keeps its output open, did answer.
func TestCommandLeavesAChild(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"/bin/sh", "-c", "/bin/sleep 8 & echo 2.6.6"}, []string{homeIn(t, t.TempDir())}, &out); err != nil || out.String() != "2.6.6\n" {
		t.Errorf("%q %v", out.String(), err)
	}
}

// On a machine the runner is root and the agent is not: its command runs as the owner of its home.
func TestCommandsRunAsTheAgentsUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can start a program as somebody else")
	}
	home := t.TempDir()
	for _, c := range []struct {
		uid               int
		own               bool // it is this process's own home
		script, want, err string
	}{
		{0, true, "id -u", "0\n", ""},
		{0, false, "id -u", "", "its home folder belongs to root"},
		{1000, false, "id -u; id -G", "1000\n1000\n", ""}, // and in none of root's groups
	} {
		if err := os.Chown(home, c.uid, c.uid); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", map[bool]string{true: home, false: "/root"}[c.own])
		var out bytes.Buffer
		err := run(t.Context(), []string{"/bin/sh", "-c", c.script}, []string{"PATH=/usr/bin:/bin", "HOME=" + home}, &out)
		if (err == nil) != (c.err == "") || err != nil && err.Error() != c.err || out.String() != c.want {
			t.Errorf("in the home of %d, own %v: %q %v", c.uid, c.own, out.String(), err)
		}
	}
	if err := run(t.Context(), []string{"/bin/sh", "-c", "exit 0"}, []string{"HOME=" + filepath.Join(home, "gone")}, nil); err == nil || err.Error() != "it has no home folder" {
		t.Errorf("without a home: %v", err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited 30 s: ", what)
		}
	}
}

// archive makes a .tar.gz of files; a name with "->" is a link.
func archive(t *testing.T, files ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, f := range files {
		name, target, link := strings.Cut(f, "->")
		h := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len("#!/bin/sh\n" + name))}
		if link {
			h = &tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target}
		}
		if strings.HasSuffix(name, "/") {
			h = &tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o755}
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := w.Write([]byte("#!/bin/sh\n" + name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// pinned is the basic profile kind with an archive that a local server hands out; gets counts the downloads.
func pinned(t *testing.T, data []byte, entry string) (p contract.AgentProfile, gets *atomic.Int32) {
	t.Helper()
	gets = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gets.Add(1)
		if data == nil {
			http.NotFound(w, nil)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(data)
	pin := contract.ProfileArchivePin{URL: srv.URL + "/agent.tar.gz", SHA256: hex.EncodeToString(sum[:]), Entry: entry}
	p = shipped(t, "opencode")
	p.Install.Machine.Archives = &contract.ProfileArchives{AMD64: pin, ARM64: pin}
	return p, gets
}

func failed(t *testing.T, err error, why string) {
	t.Helper()
	if !contract.IsCode(err, contract.CodeInstallFailed) || !strings.HasSuffix(err.Error(), "could not be installed: "+why) {
		t.Errorf("error %v, want %s", err, why)
	}
}

// D-461: a machine's copy is the pinned archive, checked before it is unpacked, complete or not there at all.
func TestInstallArchive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agents")
	p, gets := pinned(t, archive(t, "bin/", "bin/agent", "share/doc.txt"), "bin/agent")
	want := []string{filepath.Join(dir, "opencode", "bin", "agent")}
	for range 2 {
		argv, err := Install(t.Context(), p, dir, "")
		if err != nil || !slices.Equal(argv, want) {
			t.Fatalf("%v %v", argv, err)
		}
	}
	if gets.Load() != 1 {
		t.Errorf("%d downloads of a complete copy", gets.Load())
	}
	if st, err := os.Stat(want[0]); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("the program: %v %v", st, err)
	}
	if got := names(t, filepath.Join(dir, "opencode")); !slices.Equal(got, []string{installMarker, "bin", "share"}) {
		t.Errorf("the copy holds %v", got)
	}

	// What a kill left, and a copy without its marker or its program, are made again.
	for _, gone := range []string{installMarker, "bin/agent"} {
		write(t, filepath.Join(dir, ".opencode.partial", "half"), "x")
		write(t, filepath.Join(dir, ".opencode.old", "half"), "x")
		if err := os.Remove(filepath.Join(dir, "opencode", gone)); err != nil {
			t.Fatal(err)
		}
		before := gets.Load()
		if _, err := Install(t.Context(), p, dir, ""); err != nil || gets.Load() != before+1 {
			t.Errorf("without %s: %v, %d downloads", gone, err, gets.Load()-before)
		}
	}

	// Another pin takes the old one's place once it is complete, and not before.
	next, _ := pinned(t, archive(t, "agent"), "agent")
	bad := next
	bad.Install.Machine.Archives = &contract.ProfileArchives{AMD64: next.Install.Machine.Archives.AMD64, ARM64: next.Install.Machine.Archives.ARM64}
	bad.Install.Machine.Archives.AMD64.SHA256, bad.Install.Machine.Archives.ARM64.SHA256 = strings.Repeat("0", 64), strings.Repeat("0", 64)
	_, err := Install(t.Context(), bad, dir, "")
	failed(t, err, "the download is not the pinned archive (its SHA-256 is another)")
	if err := hasFile(filepath.Join(dir, "opencode"), "bin/agent"); err != nil {
		t.Error("a failed install took the old copy away")
	}
	argv, err := Install(t.Context(), next, dir, "")
	if err != nil || !slices.Equal(argv, []string{filepath.Join(dir, "opencode", "agent")}) {
		t.Errorf("%v %v", argv, err)
	}
	if got := names(t, filepath.Join(dir, "opencode")); !slices.Equal(got, []string{installMarker, "agent"}) {
		t.Errorf("the new copy holds %v", got)
	}
	if got := names(t, dir); !slices.Equal(got, []string{".opencode.lock", ".opencode.use", "opencode"}) {
		t.Errorf("the folder holds %v", got)
	}
}

func TestInstallArchiveRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		data []byte
		why  string
	}{
		{"not there", nil, "the download answered 404 Not Found"},
		{"no archive", []byte("<html>a sign-in page of a hotel</html>"), "gzip: invalid header"},
		{"without the program", archive(t, "other"), "its program is missing"},
		{"a link", archive(t, "agent->/etc/passwd"), "the archive holds more than files and folders"},
		{"out of its folder", archive(t, "agent", "../outside"), "path escapes from parent"},
		{"a whole path", archive(t, "agent", "/tmp/outside"), "path escapes from parent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			p, _ := pinned(t, c.data, "agent")
			argv, err := Install(t.Context(), p, dir, "")
			if argv != nil {
				t.Errorf("argv %v", argv)
			}
			failed(t, err, c.why)
			if got := names(t, dir); !slices.Equal(got, []string{".opencode.lock", ".opencode.use"}) {
				t.Errorf("it left %v", got)
			}
		})
	}
}

// Installs of one agent wait for each other, and the caller's context ends the wait.
func TestInstallWaits(t *testing.T) {
	dir := t.TempDir()
	p, gets := pinned(t, archive(t, "agent"), "agent")
	unlock, err := lock(t.Context(), filepath.Join(dir, ".opencode.lock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err = Install(ctx, p, dir, "")
	failed(t, err, "it took too long")
	stopped, stop := context.WithCancel(t.Context())
	stop()
	_, err = Install(stopped, p, dir, "")
	failed(t, err, "it was stopped")
	if gets.Load() != 0 {
		t.Error("it downloaded while another install held the lock")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := Install(t.Context(), p, dir, ""); err != nil {
				t.Error(err)
			}
		})
	}
	unlock()
	wg.Wait()
	if gets.Load() != 1 {
		t.Errorf("%d downloads for four installs at once", gets.Load())
	}
}

// machine.md §1.7: npm gets the committed lockfile, runs no script and sees no secret and no settings of its own.
func TestInstallNpm(t *testing.T) {
	bin, dir, lockfiles := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(lockfiles, "gemini", "package.json"), "{}")
	write(t, filepath.Join(lockfiles, "gemini", "package-lock.json"), `{"lockfileVersion":3}`)
	standIn(t, filepath.Join(bin, "node"), "")
	npm := `echo "$*" >> ` + bin + `/args; env > ` + bin + `/env
while [ "$1" != --prefix ]; do shift; done
cmp "$2/package-lock.json" ` + lockfiles + `/gemini/package-lock.json || exit 3
mkdir -p "$npm_config_cache/_cacache" "$2/node_modules/@google/gemini-cli/bundle"
echo x > "$2/node_modules/@google/gemini-cli/bundle/gemini.js"`
	standIn(t, filepath.Join(bin, "npm"), npm)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("LUNAFOLD_MACHINE_TOKEN", "lfd_FAKE-for-tests")
	t.Setenv("HTTPS_PROXY", "http://proxy.test:3128")
	p := shipped(t, "gemini")
	p.Install.Machine.Npm = &contract.ProfileNpmPin{Package: "@google/gemini-cli", Entry: "bundle/gemini.js", Lockfile: "machine/gemini"}

	want := []string{filepath.Join(bin, "node"), filepath.Join(dir, "gemini", "node_modules", "@google", "gemini-cli", "bundle", "gemini.js")}
	for range 2 {
		if argv, err := Install(t.Context(), p, dir, lockfiles); err != nil || !slices.Equal(argv, want) {
			t.Fatalf("%v %v", argv, err)
		}
	}
	real, err := filepath.EvalSymlinks(dir) // see npmCI
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(real, ".gemini.partial")
	args, _ := os.ReadFile(filepath.Join(bin, "args"))
	if want := "ci --omit=dev --omit=optional --ignore-scripts --no-audit --no-fund --no-update-notifier --userconfig /dev/null --globalconfig " + contract.MachineEmptyNpmrc + " --prefix " + tree + "\n"; string(args) != want {
		t.Errorf("npm got %q, want %q", args, want)
	}
	env, _ := os.ReadFile(filepath.Join(bin, "env"))
	var seen []string
	for line := range strings.Lines(string(env)) {
		if name, _, _ := strings.Cut(line, "="); !slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_"}, name) { // the shell's own
			seen = append(seen, name)
		}
	}
	slices.Sort(seen)
	if !slices.Equal(seen, []string{"HOME", "HTTPS_PROXY", "PATH", "npm_config_cache"}) {
		t.Errorf("npm saw %v", seen)
	}
	if got := names(t, filepath.Join(dir, "gemini")); !slices.Equal(got, []string{installMarker, "node_modules", "package-lock.json", "package.json"}) {
		t.Errorf("the copy holds %v", got)
	}

	// Another lockfile installs again; npm's own code says why it failed, and the old copy stays.
	write(t, filepath.Join(lockfiles, "gemini", "package-lock.json"), `{"lockfileVersion":3,"packages":{}}`)
	standIn(t, filepath.Join(bin, "npm"), "echo 'npm error code EINTEGRITY'; echo 'npm error sha512 of /a/path' >&2; exit 1")
	_, err = Install(t.Context(), p, dir, lockfiles)
	failed(t, err, "npm failed with EINTEGRITY")
	standIn(t, filepath.Join(bin, "npm"), "exit 7")
	_, err = Install(t.Context(), p, dir, lockfiles)
	failed(t, err, "npm: exit status 7")
	if err := hasFile(filepath.Join(dir, "gemini"), "node_modules/@google/gemini-cli/bundle/gemini.js"); err != nil {
		t.Error("a failed install took the old copy away")
	}
	standIn(t, filepath.Join(bin, "npm"), npm)
	if _, err := Install(t.Context(), p, dir, lockfiles); err != nil {
		t.Error(err)
	}
}

// A computer without the agent gets Lunafold's own copy: the archive for its system, or the package by the image's lockfile
// with a Node.js that is new enough. What went wrong is a code beside the sentence.
func TestInstallPinned(t *testing.T) {
	problem := func(err error) any {
		var e *contract.Error
		if !errors.As(err, &e) {
			return nil
		}
		return e.Details["problem"]
	}
	bin, dir := t.TempDir(), t.TempDir()
	s := NewScanner(bin, noSpaces, contract.SystemClock)
	p, _ := pinned(t, archive(t, "agent"), "agent")
	mac, _ := pinned(t, archive(t, "agent", "for-a-mac"), "agent")
	p.Install.Laptop.Archives = map[string]contract.ProfileArchivePin{"darwin-arm64": mac.Install.Machine.Archives.ARM64}
	for system, holds := range map[string][]string{
		"linux-x64":    {installMarker, "agent"},
		"darwin-arm64": {installMarker, "agent", "for-a-mac"},
	} {
		argv, err := s.InstallPinned(t.Context(), p, dir, system)
		if err != nil || !slices.Equal(argv, []string{filepath.Join(dir, p.Kind, "agent")}) {
			t.Fatalf("%s: %v %v", system, argv, err)
		}
		if got := names(t, filepath.Join(dir, p.Kind)); !slices.Equal(got, holds) {
			t.Errorf("%s: the copy holds %v", system, got)
		}
	}
	_, err := s.InstallPinned(t.Context(), p, dir, "windows-x64")
	if failed(t, err, "there is none for windows-x64"); problem(err) != "no_build" {
		t.Errorf("the problem is %v", problem(err))
	}

	npm := shipped(t, "gemini")
	_, err = s.InstallPinned(t.Context(), npm, dir, "darwin-arm64")
	if failed(t, err, "there is no Node.js"); problem(err) != "node_missing" {
		t.Errorf("the problem is %v", problem(err))
	}
	standIn(t, filepath.Join(bin, "node"), "echo v18.20.0 darwin arm64")
	_, err = s.InstallPinned(t.Context(), npm, dir, "darwin-arm64")
	if failed(t, err, "it needs Node.js 20 or later, and this one is 18.20.0"); problem(err) != "node_missing" {
		t.Errorf("the problem is %v", problem(err))
	}
	standIn(t, filepath.Join(bin, "node"), "echo v22.19.0 darwin arm64")
	standIn(t, filepath.Join(bin, "npm"), "echo 'npm error code ENOTFOUND'; exit 1")
	_, err = s.InstallPinned(t.Context(), npm, dir, "darwin-arm64")
	if failed(t, err, "npm failed with ENOTFOUND"); problem(err) != "download_failed" {
		t.Errorf("the problem is %v", problem(err))
	}
	standIn(t, filepath.Join(bin, "npm"), "echo 'npm error code ENOSPC'; exit 1")
	_, err = s.InstallPinned(t.Context(), npm, dir, "darwin-arm64")
	if failed(t, err, "the disk is full"); problem(err) != "disk_full" {
		t.Errorf("the problem is %v", problem(err))
	}
}

// The lockfiles that a computer installs from are the image's.
func TestComputerLocks(t *testing.T) {
	for _, name := range []string{"package.json", "package-lock.json"} {
		own, err := computerLocks.ReadFile("locks/gemini/" + name)
		image, err2 := os.ReadFile("../../../../machine/gemini/" + name)
		if err != nil || err2 != nil || !bytes.Equal(own, image) {
			t.Errorf("%s: %v %v; copy machine/gemini/ to app/internal/agents/profiles/locks/gemini/", name, err, err2)
		}
	}
}

func TestInstallNothingPinned(t *testing.T) {
	dir := t.TempDir()
	noLockfile := shipped(t, "gemini")
	noLockfile.Install.Machine.Npm = &contract.ProfileNpmPin{Package: "x", Entry: "x.js"}
	missing := shipped(t, "gemini")
	missing.Install.Machine.Npm = &contract.ProfileNpmPin{Package: "x", Entry: "x.js", Lockfile: "machine/x"}
	for why, p := range map[string]contract.AgentProfile{
		"its own adapter installs it":             shipped(t, "claude"),
		"nothing is pinned":                       noLockfile,
		"its lockfile: no such file or directory": missing,
	} {
		_, err := Install(t.Context(), p, dir, dir)
		failed(t, err, why)
	}
	if got := names(t, dir); got != nil {
		t.Errorf("it left %v", got)
	}
}
