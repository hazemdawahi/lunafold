package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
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
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readyFile is the ready check of a test tree: it holds the file rel.
func readyFile(rel string) func(string) error {
	return func(dir string) error { return needFile(dir, rel, "check") }
}

// machine.md §1.7: an install appears complete or not at all. A crash leaves only a staging directory or a tree
// without its marker, which the next install removes; a failed install leaves nothing; a tree whose marker names the
// same key is reused, another key (a new lockfile) installs again.
func TestInstallTreeIsAtomic(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := filepath.Join(root, "2.1.400")
	ready := readyFile("node_modules/.bin/claude")
	writeTestFile(t, filepath.Join(root, ".2.1.300.partial", "node_modules", "x"), "left by a crash")
	writeTestFile(t, filepath.Join(dir, "node_modules", ".bin", "claude"), "an older runner's half install")
	if treeKey(dir) != "" {
		t.Fatal("a tree without a marker counts as complete")
	}

	ran, err := installTree(ctx, root, "2.1.400", "k1", time.Minute, func(_ context.Context, staging string) error {
		writeTestFile(t, filepath.Join(staging, "node_modules", "half"), "x")
		return errors.New("registry unreachable")
	}, ready)
	if !ran || err == nil {
		t.Fatalf("failed fill: ran %v err %v", ran, err)
	}
	if got := entryNames(t, root); !slices.Equal(got, []string{".lock"}) {
		t.Fatalf("after a failed install %v, want only the lock file", got)
	}

	ran, err = installTree(ctx, root, "2.1.400", "k1", time.Minute, func(_ context.Context, staging string) error {
		if filepath.Dir(staging) != root || !strings.HasSuffix(staging, ".partial") || !strings.HasPrefix(filepath.Base(staging), ".") {
			t.Errorf("staging %q is not a hidden .partial directory next to the tree", staging)
		}
		writeTestFile(t, filepath.Join(staging, "node_modules", ".bin", "claude"), "new")
		return nil
	}, ready)
	if !ran || err != nil {
		t.Fatalf("install: ran %v err %v", ran, err)
	}
	if got := entryNames(t, root); !slices.Equal(got, []string{".lock", "2.1.400"}) {
		t.Fatalf("after the install %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "node_modules", ".bin", "claude")); string(b) != "new" || treeKey(dir) != "k1" {
		t.Fatalf("tree %q key %q", b, treeKey(dir))
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("tree mode %v %v, want 0755 (luna reads and runs it)", st, err)
	}
	if st, err := os.Stat(filepath.Join(root, ".lock")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("lock file %v %v, want 0600", st, err)
	}

	ran, err = installTree(ctx, root, "2.1.400", "k1", time.Minute, func(context.Context, string) error {
		t.Error("a complete tree with the same key was installed again")
		return nil
	}, ready)
	if ran || err != nil {
		t.Fatalf("reuse: ran %v err %v", ran, err)
	}

	ran, err = installTree(ctx, root, "2.1.400", "k2", time.Minute, func(_ context.Context, staging string) error {
		writeTestFile(t, filepath.Join(staging, "node_modules", ".bin", "claude"), "from the new lockfile")
		return nil
	}, ready)
	if b, _ := os.ReadFile(filepath.Join(dir, "node_modules", ".bin", "claude")); !ran || err != nil || string(b) != "from the new lockfile" || treeKey(dir) != "k2" {
		t.Fatalf("another key: ran %v err %v tree %q key %q", ran, err, b, treeKey(dir))
	}

	// A fill that leaves a tree the check refuses installs nothing.
	ran, err = installTree(ctx, root, "2.1.500", "k1", time.Minute, func(context.Context, string) error { return nil }, ready)
	if !ran || err == nil || slices.Contains(entryNames(t, root), "2.1.500") {
		t.Fatalf("refused tree: ran %v err %v, %v", ran, err, entryNames(t, root))
	}
}

// machine.md §1.7: two starts at once (goroutines here; runners sharing the volume take the same flock) install a
// tree once; an install waits while someone else holds the lock, and its context ends the wait.
func TestInstallTreeLock(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	ready := readyFile("index.js")
	var fills atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := installTree(ctx, root, "0.118.1", "k", time.Minute, func(_ context.Context, staging string) error {
				fills.Add(1)
				time.Sleep(50 * time.Millisecond)
				return os.WriteFile(filepath.Join(staging, "index.js"), []byte("x"), 0o644)
			}, ready)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := fills.Load(); n != 1 {
		t.Fatalf("8 concurrent installs ran %d fills, want 1", n)
	}

	f, err := os.OpenFile(filepath.Join(root, ".lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	fill := func(_ context.Context, staging string) error {
		return os.WriteFile(filepath.Join(staging, "index.js"), []byte("y"), 0o644)
	}
	cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	_, err = installTree(cctx, root, "0.118.2", "k", time.Minute, fill, ready)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for a held lock: %v, want the context's deadline", err)
	}
	_, err = installTree(ctx, root, "0.118.2", "k", 300*time.Millisecond, fill, ready)
	if err == nil || err.Error() != "waiting for another install: timed out" {
		t.Fatalf("waiting longer than the install timeout: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := installTree(ctx, root, "0.118.2", "k", time.Minute, fill, ready)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("installed while another holder had the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil || treeKey(filepath.Join(root, "0.118.2")) != "k" {
			t.Fatalf("after the lock was released: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the install did not take the released lock")
	}
}

// config.md claudeInstallTimeoutMs bounds each install and, separately, the wait for another one: an install queued
// behind a slow one still gets its whole time once it has the lock.
func TestInstallWaitHasItsOwnBudget(t *testing.T) {
	ctx := context.Background()
	tv := newTestVersions(t)
	tv.timeout = 2 * time.Second
	unlock, err := lockDir(ctx, tv.acpDir) // the start's install, say
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(1200 * time.Millisecond)
		unlock()
	}()
	locked := tv.installLocked
	tv.installLocked = func(ctx context.Context, pkg, prefix string) error {
		select { // npm downloading
		case <-time.After(1200 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		return locked(ctx, pkg, prefix)
	}
	if err := tv.adapter(ctx); err != nil {
		t.Fatalf("an install queued behind another one: %v", err)
	}
}

// machine.md §1.7: the lockfile install is the image build's former command without npm's update check, run as root
// with root's npm cache for the package and no npm config luna controls, no install scripts, and no secret in its
// environment but the runner's proxy and CA variables.
func TestNpmCICommand(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-FAKE-for-tests")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-FAKE-for-tests")
	t.Setenv("LUNAFOLD_MACHINE_TOKEN", "lfd_FAKE-for-tests")
	proxy := setNpmProxyEnv(t)
	ctx := context.Background()
	shared := "ci --omit=dev --no-audit --no-fund --no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc --ignore-scripts"
	for _, c := range []struct {
		pkg          string
		omitOptional bool
		want         string
	}{
		{"claude-code", false, shared + " --prefix /data/claude/.2.1.347.partial"},
		{"acp", true, shared + " --omit=optional --prefix /data/claude/.2.1.347.partial"},
	} {
		cmd := npmCICmd(ctx, "/data/claude/.2.1.347.partial", npmCache("/data", c.pkg), c.omitOptional)
		if cmd.Args[0] != "npm" || strings.Join(cmd.Args[1:], " ") != c.want {
			t.Errorf("omit optional %v: %q, want npm %s", c.omitOptional, cmd.Args, c.want)
		}
		if want := append([]string{"PATH=" + os.Getenv("PATH"), "HOME=/root", "npm_config_cache=/data/cache/npm/" + c.pkg}, proxy...); !slices.Equal(cmd.Env, want) {
			t.Errorf("env %q", cmd.Env)
		}
	}
}

// fakeNpm puts an npm on PATH for the real npmInstall and npmLocked: it answers --version, and an install writes into
// npm_config_cache and lays out Claude Code in --prefix as npm does, its claude a native binary or, when native is
// false, the package's 1078-byte stub (npm skipped the platform package and still exits 0). It exits with exit.
// node (install.cjs) does nothing.
func fakeNpm(t *testing.T, native bool, exit int) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	size := "1078"
	if native {
		size = "2000000"
	}
	npm := `#!/bin/sh
[ "$1" = --version ] && { echo 11.6.2; exit 0; }
prefix=
while [ $# -gt 0 ]; do [ "$1" = --prefix ] && prefix=$2; shift; done
mkdir -p "$npm_config_cache/_cacache" && echo tarball > "$npm_config_cache/_cacache/blob"
pkg="$prefix/node_modules/@anthropic-ai/claude-code"
mkdir -p "$pkg/bin" "$prefix/node_modules/.bin" "$prefix/node_modules/@agentclientprotocol/claude-agent-acp/dist"
echo entry > "$prefix/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js"
head -c ` + size + ` /dev/zero > "$pkg/bin/claude.exe"
ln -sf ../@anthropic-ai/claude-code/bin/claude.exe "$prefix/node_modules/.bin/claude"
exit ` + strconv.Itoa(exit) + "\n"
	writeTestFile(t, filepath.Join(bin, "npm"), npm)
	writeTestFile(t, filepath.Join(bin, "node"), "#!/bin/sh\nexit 0\n")
	for _, f := range []string{"npm", "node"} {
		if err := os.Chmod(filepath.Join(bin, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

// machine.md §1.7: npm exits 0 but leaves the package's 1 KB stub as claude when it skipped the native platform
// package (disk full, failed download). The laptop's version then counts as not installed (no tree is kept), the
// pinned one runs with claude_version_skew, and the warning names those causes.
func TestLaptopVersionStubIsNoInstall(t *testing.T) {
	ctx := context.Background()
	tv := newTestVersions(t)
	var buf bytes.Buffer
	tv.log = slog.New(slog.NewJSONHandler(&buf, nil))
	fakeNpm(t, false, 0)
	tv.install = npmInstall(filepath.Dir(tv.dir))
	tv.primary = func(context.Context) (string, error) { return "2.1.400", nil }
	if err := tv.Prepare(ctx); err != nil || tv.executable() != claudeExe(filepath.Join(tv.dir, "2.1.347")) ||
		!slices.Equal(tv.warnings(), []contract.WarningCode{contract.WarnClaudeVersionSkew}) {
		t.Fatalf("npm left a stub: %v %q %v", err, tv.executable(), tv.warnings())
	}
	if got := entryNames(t, tv.dir); !slices.Equal(got, []string{".lock", "2.1.347"}) {
		t.Fatalf("after npm left a stub: %v", got)
	}
	if !strings.Contains(buf.String(), `"reason":"check: claude is the package's stub, not the native binary: npm skipped the platform package (disk full, download failed or architecture not supported)"`) {
		t.Errorf("warn line: %s", buf.String())
	}
	fakeNpm(t, true, 0)
	if err := tv.Prepare(ctx); err != nil || tv.executable() != claudeExe(filepath.Join(tv.dir, "2.1.400")) || tv.warnings() != nil {
		t.Fatalf("npm left the native binary: %v %q %v", err, tv.executable(), tv.warnings())
	}
}

// machine.md §1.7: root's npm cache of a package is emptied once an install succeeded, so it does not grow with every
// Claude Code version; a failed install keeps it for the next attempt.
func TestNpmCacheEmptiedAfterInstall(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	manifests := filepath.Join(t.TempDir(), "manifests")
	for _, pkg := range []string{"claude-code", "acp"} {
		writeTestFile(t, filepath.Join(manifests, pkg, "package.json"), "{}")
		writeTestFile(t, filepath.Join(manifests, pkg, "package-lock.json"), "{}")
	}
	tree := func() string {
		dir := filepath.Join(t.TempDir(), "tree")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	blob := filepath.Join(npmCache(data, "claude-code"), "_cacache", "blob")
	fakeNpm(t, true, 1)
	if err := npmInstall(data)(ctx, "2.1.400", tree()); err == nil || !isFile(blob) {
		t.Fatalf("failed install: %v, cache kept %v", err, isFile(blob))
	}
	fakeNpm(t, true, 0)
	if err := npmInstall(data)(ctx, "2.1.400", tree()); err != nil || isFile(blob) {
		t.Fatalf("install: %v, cache kept %v", err, isFile(blob))
	}
	for _, pkg := range []string{"claude-code", "acp"} {
		if err := npmLocked(data, manifests)(ctx, pkg, tree()); err != nil {
			t.Fatalf("%s: %v", pkg, err)
		}
		if _, err := os.Stat(npmCache(data, pkg)); !os.IsNotExist(err) {
			t.Errorf("%s: npm cache kept after the install: %v", pkg, err)
		}
	}
}

// testVersions is a claudeVersions over temporary directories: the image's manifests pin Claude Code 2.1.347 and
// the adapter, and the fake installs write the files the real ones leave (and count their calls).
type testVersions struct {
	*claudeVersions
	locked   map[string]int
	versions []string
	mu       sync.Mutex
}

func newTestVersions(t *testing.T) *testVersions {
	t.Helper()
	base := t.TempDir()
	tv := &testVersions{locked: map[string]int{}}
	manifests := filepath.Join(base, "manifests")
	writeTestFile(t, filepath.Join(manifests, "claude-code", "package-lock.json"), `{"packages":{"node_modules/@anthropic-ai/claude-code":{"version":"2.1.347"}}}`)
	writeTestFile(t, filepath.Join(manifests, "acp", "package-lock.json"), `{"packages":{"node_modules/@agentclientprotocol/claude-agent-acp":{"version":"0.118.1"}}}`)
	for _, d := range []string{"claude", "acp"} {
		if err := os.MkdirAll(filepath.Join(base, "data", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tv.claudeVersions = &claudeVersions{dir: filepath.Join(base, "data", "claude"), acpDir: filepath.Join(base, "data", "acp"),
		manifests: manifests, timeout: time.Minute, log: slog.New(slog.DiscardHandler),
		primary: func(context.Context) (string, error) { return "", nil },
		image:   func(context.Context) (string, error) { return "2.1.347", nil },
		installLocked: func(_ context.Context, pkg, prefix string) error {
			tv.mu.Lock()
			tv.locked[pkg]++
			tv.mu.Unlock()
			return fakeLockedInstall(pkg, prefix)
		},
		install: func(_ context.Context, v, prefix string) error {
			tv.mu.Lock()
			tv.versions = append(tv.versions, v)
			tv.mu.Unlock()
			return fakeLockedInstall("claude-code", prefix)
		}}
	return tv
}

// fakeLockedInstall leaves what npm leaves: the adapter's entry point, or Claude Code's native binary (sparse, 2 MB)
// and the .bin/claude link to it.
func fakeLockedInstall(pkg, prefix string) error {
	if pkg == "acp" {
		p := filepath.Join(prefix, acpEntry)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte("// adapter\n"), 0o644)
	}
	native := filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	for _, d := range []string{filepath.Dir(native), filepath.Join(prefix, "node_modules", ".bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(native, os.O_CREATE|os.O_WRONLY, 0o755)
	if err == nil {
		err = f.Truncate(2 << 20)
		f.Close()
	}
	if err != nil {
		return err
	}
	return os.Symlink(filepath.Join("..", "@anthropic-ai", "claude-code", "bin", "claude.exe"), claudeExe(prefix))
}

func (tv *testVersions) counts() (map[string]int, []string) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	m := map[string]int{}
	for k, v := range tv.locked {
		m[k] = v
	}
	return m, append([]string(nil), tv.versions...)
}

// machine.md §1.5, §1.7: at start the runner installs the adapter and the pinned Claude Code from the image's
// lockfiles; while npm cannot be reached it retries, leaving nothing half installed; a later start reuses both.
func TestBootInstallRetries(t *testing.T) {
	tv := newTestVersions(t)
	var attempts atomic.Int32
	locked := tv.installLocked
	tv.installLocked = func(ctx context.Context, pkg, prefix string) error {
		if attempts.Add(1) <= 2 {
			writeTestFile(t, filepath.Join(prefix, "node_modules", "half"), "x")
			return errors.New("npm ci: exit status 1")
		}
		return locked(ctx, pkg, prefix)
	}
	var tried atomic.Int32
	done := make(chan struct{})
	go tv.boot(context.Background(), []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}, func() { tried.Add(1) }, func() { close(done) })
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the boot install did not finish after npm came back")
	}
	if n := attempts.Load(); n != 4 {
		t.Fatalf("%d install attempts, want 2 failed and 2 good", n)
	}
	if n := tried.Load(); n != 1 {
		t.Fatalf("tried called %d times, want once after the first attempt", n)
	}
	if got := entryNames(t, tv.acpDir); !slices.Equal(got, []string{".lock", contract.ClaudeAgentAcpVersion}) {
		t.Fatalf("%s: %v", tv.acpDir, got)
	}
	if got := entryNames(t, tv.dir); !slices.Equal(got, []string{".lock", "2.1.347"}) {
		t.Fatalf("%s: %v", tv.dir, got)
	}

	tv.installLocked = func(context.Context, string, string) error {
		t.Error("a later start installed again")
		return nil
	}
	again := make(chan struct{})
	go tv.boot(context.Background(), []time.Duration{time.Hour}, func() {}, func() { close(again) })
	select {
	case <-again:
	case <-time.After(5 * time.Second):
		t.Fatal("a later start did not reuse the installs")
	}

	ctx, cancel := context.WithCancel(context.Background())
	fresh := newTestVersions(t)
	var tries atomic.Int32
	fresh.installLocked = func(context.Context, string, string) error {
		if tries.Add(1) == 2 {
			cancel()
		}
		return errors.New("npm ci: exit status 1")
	}
	stopped := make(chan struct{})
	go func() {
		fresh.boot(ctx, []time.Duration{5 * time.Millisecond}, func() {}, func() { t.Error("done without an install") })
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the boot install kept retrying after the runner stopped")
	}
}

// machine.md §1.7, config.md claudeVersionsKept: the trees of earlier images' pins go, but never the laptop's version
// or the pinned one, however old they are, and the start keeps only the image's adapter. Three starts with a laptop
// on an older version install it once.
func TestPruneKeepsTheLaptopsVersion(t *testing.T) {
	ctx := context.Background()
	tv := newTestVersions(t)
	for _, v := range []string{"2.1.350", "2.1.360", "2.1.380", "2.1.390"} {
		prefix := filepath.Join(tv.dir, v)
		if err := fakeLockedInstall("claude-code", prefix); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(prefix, installMarker), "lockfile sha256:an earlier image's\n")
	}
	writeTestFile(t, filepath.Join(tv.acpDir, "0.117.0", installMarker), "lockfile sha256:an earlier image's\n")
	tv.primary = func(context.Context) (string, error) { return "2.1.300", nil }
	for start := 0; start < 3; start++ {
		tv.boot(ctx, []time.Duration{time.Millisecond}, func() {}, func() {})
		if err := tv.Prepare(ctx); err != nil || tv.executable() != claudeExe(filepath.Join(tv.dir, "2.1.300")) {
			t.Fatalf("start %d: %v %q", start, err, tv.executable())
		}
	}
	if _, versions := tv.counts(); !slices.Equal(versions, []string{"2.1.300"}) {
		t.Errorf("installs of the laptop's version over three starts: %v", versions)
	}
	if got := entryNames(t, tv.dir); !slices.Equal(got, []string{".lock", "2.1.300", "2.1.347", "2.1.360", "2.1.380", "2.1.390"}) {
		t.Errorf("Claude Code trees: %v", got)
	}
	if got := entryNames(t, tv.acpDir); !slices.Equal(got, []string{".lock", contract.ClaudeAgentAcpVersion}) {
		t.Errorf("adapter trees after the start: %v", got)
	}
}

// machine.md §1.7: pruning takes the trees' lock and leaves them alone while an install holds it (it may be renaming
// a tree into place, or a Prepare may have just picked one).
func TestPruneSkipsWhileAnInstallRuns(t *testing.T) {
	root := t.TempDir()
	for _, v := range []string{"2.1.100", "2.1.200", "2.1.300"} {
		writeTestFile(t, filepath.Join(root, v, installMarker), "npm x\n")
	}
	unlock, err := lockDir(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	pruneTrees(root, 1)
	if got := entryNames(t, root); !slices.Equal(got, []string{".lock", "2.1.100", "2.1.200", "2.1.300"}) {
		t.Fatalf("pruned while an install held the lock: %v", got)
	}
	unlock()
	pruneTrees(root, 1)
	if got := entryNames(t, root); !slices.Equal(got, []string{".lock", "2.1.300"}) {
		t.Fatalf("after the install: %v", got)
	}
}

// machine.md §1.7: a tree is renamed out of the way before it is deleted, so a delete that stops half way (a kill;
// here a directory that cannot be emptied) leaves no tree under its version. Leftovers of interrupted installs and
// deletes of any version go when the lock is next taken, also when nothing is installed.
func TestRemovedTreeLeavesNoTree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root empties read-only directories")
	}
	root := t.TempDir()
	for _, v := range []string{"2.1.100", "2.1.200"} {
		writeTestFile(t, filepath.Join(root, v, installMarker), "npm x\n")
	}
	stuck := filepath.Join(root, "2.1.100", "node_modules", "stuck")
	writeTestFile(t, filepath.Join(stuck, "f"), "x")
	moved := filepath.Join(root, ".2.1.100.partial", "node_modules", "stuck")
	if err := os.Chmod(stuck, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(stuck, 0o755)
		_ = os.Chmod(moved, 0o755)
	})
	pruneTrees(root, 1)
	if got := entryNames(t, root); !slices.Equal(got, []string{".2.1.100.partial", ".lock", "2.1.200"}) {
		t.Fatalf("after a delete that stopped half way: %v", got)
	}
	if err := os.Chmod(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, ".2.1.150.partial", "x"), "an interrupted install of another version")
	ran, err := installTree(context.Background(), root, "2.1.200", "npm x", time.Minute, func(context.Context, string) error {
		t.Error("the complete tree was installed again")
		return nil
	}, func(string) error { return nil })
	if ran || err != nil {
		t.Fatalf("reuse: %v %v", ran, err)
	}
	if got := entryNames(t, root); !slices.Equal(got, []string{".lock", "2.1.200"}) {
		t.Fatalf("leftovers kept: %v", got)
	}
}

// machine.md §1.7: a marker alone does not make a tree complete (files lost, or a delete that stopped half way):
// the adapter, the pinned and the laptop's version are installed again when their entry or claude is missing.
func TestIncompleteTreeIsInstalledAgain(t *testing.T) {
	ctx := context.Background()
	tv := newTestVersions(t)
	if err := tv.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(tv.dir, "2.1.347", "node_modules"), filepath.Join(tv.acpDir, contract.ClaudeAgentAcpVersion, "node_modules")} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(tv.dir, "2.1.400", installMarker), "npm @anthropic-ai/claude-code@2.1.400\n")
	if err := tv.Prepare(ctx); err != nil || tv.executable() != claudeExe(filepath.Join(tv.dir, "2.1.347")) || claudeReady(filepath.Join(tv.dir, "2.1.347")) != nil {
		t.Fatalf("pinned tree without its files: %v %q", err, tv.executable())
	}
	if !isFile(filepath.Join(tv.acpDir, contract.ClaudeAgentAcpVersion, acpEntry)) {
		t.Fatal("adapter tree without its entry was kept")
	}
	tv.primary = func(context.Context) (string, error) { return "2.1.400", nil }
	if err := tv.Prepare(ctx); err != nil || tv.executable() != claudeExe(filepath.Join(tv.dir, "2.1.400")) || claudeReady(filepath.Join(tv.dir, "2.1.400")) != nil || tv.warnings() != nil {
		t.Fatalf("laptop version with only a marker: %v %q %v", err, tv.executable(), tv.warnings())
	}
	if locked, versions := tv.counts(); locked["acp"] != 2 || locked["claude-code"] != 2 || !slices.Equal(versions, []string{"2.1.400"}) {
		t.Fatalf("installs %v %v", locked, versions)
	}
}

// machine.md §1.8: an install that ends because the runner stops is no failure: info "install stopped", no warning.
func TestStoppedInstallIsNoFailure(t *testing.T) {
	tv := newTestVersions(t)
	var buf bytes.Buffer
	tv.log = slog.New(slog.NewJSONHandler(&buf, nil))
	ctx, cancel := context.WithCancel(context.Background())
	tv.installLocked = func(ctx context.Context, _, _ string) error {
		cancel()
		<-ctx.Done()
		return &stepError{step: "npm ci", err: errors.New("signal: killed")}
	}
	if err := tv.adapter(ctx); !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Fatalf("adapter: %v", err)
	}
	if strings.Contains(buf.String(), `"level":"WARN"`) || !strings.Contains(buf.String(), `"msg":"install stopped"`) {
		t.Fatalf("log: %s", buf.String())
	}
}

// machine.md §1.5: the runner installs the agent software from the image's lockfiles when it starts, not at the first
// session, and builds the agent adapter for the pinned claude on the volume; never with the test agent.
func TestRunnerInstallsAgentSoftwareAtStart(t *testing.T) {
	for _, testAgent := range []bool{false, true} {
		g := newRig(t, func(e *Env) {
			if testAgent {
				e.TestAgentCommand = []string{"/bin/fake-acp-agent"}
			}
		})
		var mu sync.Mutex
		var pkgs []string
		g.opts.InstallLocked = func(_ context.Context, pkg, prefix string) error {
			mu.Lock()
			pkgs = append(pkgs, pkg)
			mu.Unlock()
			return fakeLockedInstall(pkg, prefix)
		}
		var exe atomic.Value
		g.opts.Components.Adapter = func(_ contract.DeviceKind, executable, _ string) (contract.AgentAdapter, error) {
			exe.Store(executable)
			return fakes.NewAdapter(), nil
		}
		cancel, done := g.run(t)
		eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
		pinned := filepath.Join(g.data, "claude", "2.1.347", "node_modules", ".bin", "claude")
		adapter := filepath.Join(g.data, "acp", contract.ClaudeAgentAcpVersion, "node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js")
		if !testAgent {
			eventually(t, "the agent software installed", func() bool { return isFile(pinned) && isFile(adapter) })
		}
		cancel()
		<-done
		mu.Lock()
		got := slices.Clone(pkgs)
		mu.Unlock()
		switch {
		case testAgent && (len(got) != 0 || exe.Load() != ""):
			t.Errorf("test agent: installs %v, adapter executable %v", got, exe.Load())
		case !testAgent && !slices.Equal(got, []string{"acp", "claude-code"}):
			t.Errorf("installs %v, want the adapter and Claude Code once each", got)
		case !testAgent && exe.Load() != pinned:
			t.Errorf("adapter executable %v, want %s", exe.Load(), pinned)
		}
	}
}

// machine.md §1.5 step 4: SIGTERM during the first start's install ends it at once. The npm run is stopped, nothing is
// installed again on the way down, the token is not rotated, and the runner stops within its budget.
func TestRunnerStopsDuringTheFirstInstall(t *testing.T) {
	g := newRig(t, nil)
	var rotations atomic.Int32
	g.router.Handle("POST /v1/devices/dev_01test/rotate-token", func(w http.ResponseWriter, _ *http.Request) {
		rotations.Add(1)
		_ = json.NewEncoder(w).Encode(contract.TokenResponse{Token: "lfd_FAKE-rotated"})
	})
	var installs atomic.Int32
	g.opts.InstallLocked = func(ctx context.Context, pkg, prefix string) error {
		if pkg != "claude-code" {
			return fakeLockedInstall(pkg, prefix)
		}
		installs.Add(1)
		<-ctx.Done() // npm downloading until the runner stops it
		return &stepError{step: "npm ci", err: errors.New("signal: killed")}
	}
	cancel, done := g.run(t)
	eventually(t, "the install running and set-up waiting for it", func() bool {
		return installs.Load() == 1 && hasCall(g.agent.Calls(), "SyncConfig")
	})
	time.Sleep(200 * time.Millisecond)
	stopped := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not stop within 5 s of SIGTERM (budget 2 s)")
	}
	t.Logf("stopped %s after SIGTERM", time.Since(stopped).Round(time.Millisecond))
	if n, r := installs.Load(), rotations.Load(); n != 1 || r != 0 {
		t.Fatalf("%d installs, %d token rotations; want the first install only", n, r)
	}
}

// machine.md §1.7: once the pinned Claude Code is installed the runner (root, on a machine) links
// /usr/local/bin/claude to it, and tool setup (machine-setup.sh) waits for the start's first install attempt.
func TestRunnerLinksClaudeOnPath(t *testing.T) {
	g := newRig(t, func(e *Env) { e.Provider = "own" })
	yes := true
	g.opts.Chown, g.opts.Lchown = &yes, func(string, int, int) error { return nil }
	bin := filepath.Join(g.root, "usr", "local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	g.opts.InstallLocked = func(ctx context.Context, pkg, prefix string) error {
		if pkg == "claude-code" {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return fakeLockedInstall(pkg, prefix)
	}
	ad := &toolAdapter{Adapter: fakes.NewAdapter()}
	g.opts.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return ad, nil }
	g.run(t)
	eventually(t, "set-up", func() bool { return hasCall(g.agent.Calls(), "SyncConfig") })
	time.Sleep(200 * time.Millisecond)
	if n := ad.calls.Load(); n != 0 {
		t.Fatal("tool setup ran before the start's first install attempt ended")
	}
	if _, err := os.Lstat(filepath.Join(bin, "claude")); !os.IsNotExist(err) {
		t.Fatalf("claude linked before it was installed: %v", err)
	}
	close(release)
	want := filepath.Join(g.data, "claude", "2.1.347", "node_modules", ".bin", "claude")
	eventually(t, "claude linked on PATH", func() bool {
		got, _ := os.Readlink(filepath.Join(bin, "claude"))
		return got == want
	})
	eventually(t, "tool setup", func() bool { return ad.calls.Load() == 1 })
}

// machine.md §1.7: A4 needs the adapter; it cannot be installed → install_failed before any Claude Code install.
func TestPrepareNeedsTheAdapter(t *testing.T) {
	tv := newTestVersions(t)
	locked := tv.installLocked
	tv.installLocked = func(ctx context.Context, pkg, prefix string) error {
		if pkg == "acp" {
			return errors.New("npm ci: exit status 1")
		}
		return locked(ctx, pkg, prefix)
	}
	if err := tv.Prepare(context.Background()); !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Fatalf("prepare without the adapter: %v", err)
	}
	if got := entryNames(t, tv.dir); len(got) != 0 {
		t.Fatalf("Claude Code installed without the adapter: %v", got)
	}
	if got := entryNames(t, tv.acpDir); !slices.Equal(got, []string{".lock"}) {
		t.Fatalf("a failed adapter install left %v", got)
	}
	tv.installLocked = locked
	if err := tv.Prepare(context.Background()); err != nil {
		t.Fatalf("prepare once npm answers: %v", err)
	}
	if got, _ := tv.counts(); got["acp"] != 1 || got["claude-code"] != 1 {
		t.Fatalf("installs %v", got)
	}
}

// machine.md §1.8 (SEC-24): a failed install is logged at warn with its step and cause but no path; paths only at debug.
func TestInstallFailureLogsNoPaths(t *testing.T) {
	tv := newTestVersions(t)
	var buf bytes.Buffer
	tv.log = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tv.installLocked = func(_ context.Context, _, prefix string) error {
		cmd := exec.Command("sh", "-c", "exit 0")
		cmd.Dir = filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code")
		return run("node install.cjs", cmd)
	}
	if err := tv.Prepare(context.Background()); !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Fatalf("prepare: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if !strings.Contains(line, `"level":"DEBUG"`) && strings.Contains(line, tv.acpDir) {
			t.Errorf("a path above debug: %s", line)
		}
	}
	if !strings.Contains(buf.String(), `"reason":"node install.cjs: chdir: no such file or directory"`) {
		t.Errorf("no step and cause in the warn line: %s", buf.String())
	}
}

// The end to end tests' slow install (config.md §3): Prepare waits only under the test hooks, and ends with its caller.
func TestSlowInstallWaitsOnlyUnderTestHooks(t *testing.T) {
	c := &claudeVersions{skip: true}
	t.Setenv(TestSlowInstallEnv, "60000")
	t.Setenv(control.TestHooksEnv, "")
	if err := c.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Setenv(control.TestHooksEnv, "1")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := c.Prepare(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Prepare = %v, want the end of its caller's time", err)
	}
	t.Setenv(TestSlowInstallEnv, "1")
	if err := c.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
}
