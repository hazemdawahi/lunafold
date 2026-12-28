package imagetest

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Log lines of the runner's agent software install (app/internal/runtime/runner/install.go).
const (
	logInstalled     = "installed from the image's lockfile"
	logInstallReady  = "agent software ready"
	logInstallFailed = "agent software not installed; trying again"
)

// The image carries no Anthropic software (DECISIONS.md D-110, machine.md §1.1): no @anthropic-ai package, no claude
// executable and no file under Anthropic's license (its packages' LICENSE.md: "© Anthropic PBC. All rights reserved"),
// anywhere in the image's filesystem; only Lunafold's lockfiles that the runner installs from at the first start.
func TestNoAnthropicSoftware(t *testing.T) {
	img := testImage(t)
	name := containerName(t)
	mustDocker(t, "create", "--name", name, "--platform", platform(t), img)
	cmd := exec.Command("docker", "export", name)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	marker := []byte("Anthropic PBC")
	var found, manifests []string
	entries, scanned := 0, int64(0)
	tr := tar.NewReader(out)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("docker export: %v %s", err, stderr.String())
		}
		entries++
		p := "/" + strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/")
		switch base := path.Base(p); {
		case strings.Contains(p, "@anthropic-ai"):
			found = append(found, p+" (an @anthropic-ai package)")
		case (base == "claude" || base == "claude.exe") && h.Typeflag != tar.TypeDir:
			found = append(found, p+" (a claude executable)")
		case strings.HasPrefix(p, "/opt/lunafold/claude-code/") || strings.HasPrefix(p, "/opt/lunafold/acp/"):
			manifests = append(manifests, p)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		n, hit, err := contains(tr, marker)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		scanned += n
		if hit {
			found = append(found, p+" (Anthropic's license text)")
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("docker export: %v %s", err, stderr.String())
	}
	t.Logf("scanned %d entries, %d MB of file content", entries, scanned>>20)
	if entries < 10000 {
		t.Fatalf("the export held only %d entries", entries)
	}
	if len(found) > 0 {
		t.Errorf("Anthropic software in the image:\n%s", strings.Join(found, "\n"))
	}
	slices.Sort(manifests)
	if want := []string{"/opt/lunafold/acp/package-lock.json", "/opt/lunafold/acp/package.json",
		"/opt/lunafold/claude-code/package-lock.json", "/opt/lunafold/claude-code/package.json"}; !slices.Equal(manifests, want) {
		t.Errorf("below /opt/lunafold/claude-code and acp: %v, want only %v", manifests, want)
	}
}

// contains reads r to its end and reports how many bytes it read and whether marker occurs in them.
func contains(r io.Reader, marker []byte) (int64, bool, error) {
	buf := make([]byte, 1<<20)
	keep := 0 // bytes carried over, so a marker across two reads is found
	var n int64
	hit := false
	for {
		m, err := r.Read(buf[keep:])
		n += int64(m)
		if !hit && bytes.Contains(buf[:keep+m], marker) {
			hit = true
		}
		if tail := len(marker) - 1; keep+m > tail {
			copy(buf, buf[keep+m-tail:keep+m])
			keep = tail
		} else {
			keep += m
		}
		if errors.Is(err, io.EOF) {
			return n, hit, nil
		}
		if err != nil {
			return n, hit, err
		}
	}
}

// logLines returns the container's JSON log lines whose msg is msg (all its runs).
func logLines(t *testing.T, name, msg string) []logLine {
	t.Helper()
	out, _ := docker("logs", name)
	var lines []logLine
	for _, line := range strings.Split(out, "\n") {
		var l logLine
		if json.Unmarshal([]byte(line), &l) == nil && l["msg"] == msg {
			lines = append(lines, l)
		}
	}
	return lines
}

// waitLogCount waits until the container logged msg at least n times.
func waitLogCount(t *testing.T, name, msg string, n int, timeout time.Duration) []logLine {
	t.Helper()
	var lines []logLine
	poll(t, strconv.Itoa(n)+" "+strconv.Quote(msg)+" log lines from "+name, timeout, func() (bool, error) {
		lines = logLines(t, name, msg)
		return len(lines) >= n, nil
	})
	return lines
}

// lockfileKey is the marker the runner writes into a tree installed from machine/<dir>/package-lock.json.
func lockfileKey(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(machineDir, dir, "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return "lockfile sha256:" + hex.EncodeToString(sum[:])
}

// machine.md §1.5, §1.7: at its first start the runner installs the ACP adapter and the pinned Claude Code from the
// image's lockfiles onto the volume, without a session and before it reaches a router (none resolves here). Two
// runners started at once on one fresh volume install each tree once; the trees are root's and luna runs them; a
// restart reuses them. Needs the npm registry.
func TestFirstStartInstallsAgentSoftware(t *testing.T) {
	needSessions(t)
	testImage(t)
	claude := pinnedNpm(t, "claude-code", "@anthropic-ai/claude-code")
	acp := pinnedNpm(t, "acp", "@agentclientprotocol/claude-agent-acp")
	volume := testPrefix() + "install-" + strconv.Itoa(os.Getpid())
	mustDocker(t, "volume", "create", volume)
	t.Cleanup(func() { _, _ = docker("volume", "rm", "-f", volume) })
	opts := runOpts{env: map[string]string{"LUNAFOLD_ACP_AGENT_COMMAND": ""}, dockerArgs: []string{"-v", volume + ":/data"}}
	started := time.Now()
	first, second := startRunner(t, opts), startRunner(t, opts)
	waitLogCount(t, first, logInstallReady, 1, 10*time.Minute)
	waitLogCount(t, second, logInstallReady, 1, 10*time.Minute)
	t.Logf("first start: both runners had the agent software %s after they started", time.Since(started).Round(time.Second))
	installed := append(logLines(t, first, logInstalled), logLines(t, second, logInstalled)...)
	var pkgs []string
	for _, l := range installed {
		pkgs = append(pkgs, l["package"].(string)+"@"+l["version"].(string))
		t.Logf("installed %s@%v in %v ms", l["package"], l["version"], l["durationMs"])
	}
	slices.Sort(pkgs)
	if want := []string{"acp@" + acp, "claude-code@" + claude}; !slices.Equal(pkgs, want) {
		t.Errorf("installs by the two runners %v, want %v once each", pkgs, want)
	}

	cdir, adir := "/data/claude/"+claude, "/data/acp/"+acp
	out := mustDocker(t, "exec", first, "sh", "-c", `stat -c '%n %U %a' /data/claude `+cdir+` /data/acp `+adir+`
echo "claude dir: $(ls -A /data/claude | tr '\n' ' ')"
echo "acp dir: $(ls -A /data/acp | tr '\n' ' ')"
echo "claude packages: $(ls `+cdir+`/node_modules/@anthropic-ai | tr '\n' ' ')"
echo "acp packages: $(ls `+adir+`/node_modules/@anthropic-ai | tr '\n' ' ')"
echo "acp version: $(node -p 'require("`+adir+`/node_modules/@agentclientprotocol/claude-agent-acp/package.json").version')"
echo "acp entry: $(test -f `+adir+`/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js && echo ok)"
echo "claude marker: $(cat `+cdir+`/.lunafold-install)"
echo "acp marker: $(cat `+adir+`/.lunafold-install)"`)
	cpu := map[string]string{"amd64": "x64", "arm64": "arm64"}[strings.TrimSpace(mustDocker(t, "exec", first, "dpkg", "--print-architecture"))]
	for _, want := range []string{
		"/data/claude root 755", cdir + " root 755", "/data/acp root 755", adir + " root 755",
		"claude dir: .lock " + claude + " ", "acp dir: .lock " + acp + " ",
		// Only this architecture's glibc build: the lockfile records libc, so npm skips the musl one.
		"claude packages: claude-code claude-code-linux-" + cpu + " ",
		// --omit=optional: the Agent SDK without its own claude binaries.
		"acp packages: claude-agent-sdk sdk ",
		"acp version: " + acp, "acp entry: ok",
		"claude marker: " + lockfileKey(t, "claude-code"), "acp marker: " + lockfileKey(t, "acp"),
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("want %q in\n%s", want, out)
		}
	}
	if got := strings.TrimSpace(mustDocker(t, "exec", "-u", "1000:1000", "-w", "/tmp", first, cdir+"/node_modules/.bin/claude", "--version")); got != claude+" (Claude Code)" {
		t.Errorf("luna's claude --version: %q", got)
	}
	// claude is on PATH, as when the image carried it: the runner links /usr/local/bin/claude to the pinned version.
	if got := mustDocker(t, "exec", "-u", "1000:1000", "-w", "/tmp", first, "sh", "-c", "readlink /usr/local/bin/claude; claude --version"); got != cdir+"/node_modules/.bin/claude\n"+claude+" (Claude Code)\n" {
		t.Errorf("luna's claude on PATH: %q", got)
	}
	if out, err := docker("exec", "-u", "1000:1000", first, "touch", cdir+"/x", adir+"/x"); err == nil {
		t.Errorf("luna wrote into the installed trees %s", out)
	}

	restarted := time.Now()
	mustDocker(t, "restart", "-t", "30", first)
	ready := waitLogCount(t, first, logInstallReady, 2, 2*time.Minute)
	t.Logf("restart: agent software ready %v ms after the runner started (%s after docker restart)", ready[1]["durationMs"],
		time.Since(restarted).Round(time.Second))
	if n := len(logLines(t, first, logInstalled)) + len(logLines(t, second, logInstalled)); n != len(installed) {
		t.Errorf("the restart installed again: %d installs", n)
	}
	if ms, _ := ready[1]["durationMs"].(float64); ms > 5000 {
		t.Errorf("reusing the installs took %v ms", ms)
	}
}

// machine.md §1.7: without the registry the start's install fails cleanly (no tree and no staging directory left)
// and is tried again; once npm answers, it completes. The runner starts on an internal network and is then connected
// to the default bridge. Needs the npm registry.
func TestInstallRetriesWhileOffline(t *testing.T) {
	needSessions(t)
	testImage(t)
	network := testPrefix() + "offline-" + strconv.Itoa(os.Getpid())
	mustDocker(t, "network", "create", "--internal", network)
	t.Cleanup(func() { _, _ = docker("network", "rm", network) })
	name := startRunner(t, runOpts{env: map[string]string{"LUNAFOLD_ACP_AGENT_COMMAND": ""}, dockerArgs: []string{"--network", network}})
	failed := waitLogCount(t, name, logInstallFailed, 1, 5*time.Minute)
	if failed[0]["code"] != "install_failed" {
		t.Errorf("retry line %v", failed[0])
	}
	if got := strings.Fields(mustDocker(t, "exec", name, "ls", "-A", "/data/acp", "/data/claude")); !slices.Equal(got, []string{"/data/acp:", ".lock", "/data/claude:"}) {
		t.Errorf("left after a failed install: %v", got)
	}
	if logs := mustDocker(t, "logs", name); strings.Contains(logs, "/data/") {
		t.Errorf("an info line names a path (SEC-24):\n%s", logs)
	}
	mustDocker(t, "network", "connect", "bridge", name)
	waitLogCount(t, name, logInstallReady, 1, 10*time.Minute)
	want := []string{"/data/acp:", ".lock", pinnedNpm(t, "acp", "@agentclientprotocol/claude-agent-acp"), "/data/claude:", ".lock",
		pinnedNpm(t, "claude-code", "@anthropic-ai/claude-code")}
	if got := strings.Fields(mustDocker(t, "exec", name, "ls", "-A", "/data/acp", "/data/claude")); !slices.Equal(got, want) {
		t.Errorf("after npm answered: %v, want %v", got, want)
	}
}
