package claude

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Synthetic transcript records built from the documented structure (claude-state.md §3).

var testStart = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func ts(sec int) string {
	return testStart.Add(time.Duration(sec) * time.Second).Format(time.RFC3339Nano)
}

func line(t *testing.T, v map[string]any) string {
	t.Helper()
	raw, err := contract.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func userPrompt(t *testing.T, uuid, cwd, text string, sec int) string {
	return line(t, map[string]any{"type": "user", "uuid": uuid, "sessionId": testSID, "timestamp": ts(sec), "cwd": cwd,
		"entrypoint": "cli", "message": map[string]any{"role": "user", "content": text}})
}

func assistant(t *testing.T, uuid, msgID string, sec int, stop any, content ...map[string]any) string {
	return line(t, map[string]any{"type": "assistant", "uuid": uuid, "sessionId": testSID, "timestamp": ts(sec),
		"message": map[string]any{"id": msgID, "role": "assistant", "content": content, "stop_reason": stop}})
}

func toolResult(t *testing.T, uuid, toolUseID, text string, sec int) string {
	return line(t, map[string]any{"type": "user", "uuid": uuid, "sessionId": testSID, "timestamp": ts(sec),
		"message": map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result",
			"tool_use_id": toolUseID, "content": text}}}})
}

func textBlk(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

const testSID = "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"

// testEnv is a laptop adapter in temporary directories with one space at <home>/dev/app.
type testEnv struct {
	home, cfg, space string
	a                *Adapter
	clock            *fakes.Clock
}

func newEnv(t *testing.T, role contract.DeviceKind, env []string) *testEnv {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".claude")
	space := filepath.Join(home, "dev", "app")
	for _, d := range []string{cfg, space} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	forAgentUser(t, home)
	clock := fakes.NewClock(testStart)
	a, err := New(Options{Role: role, Home: home, ConfigDir: cfg, TmpRoot: filepath.Join(home, "tmp", "claude-501"),
		Executable: abs("/opt/test/claude"), LunafoldDir: filepath.Join(home, ".lunafold"),
		Environ: func() []string { return env }, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{home: home, cfg: cfg, space: space, a: a, clock: clock}
}

// forAgentUser gives dir, a test's own, to the agent user when the tests run as root (a Linux container): the machine's
// programs then run as that user.
func forAgentUser(t *testing.T, dir string) {
	t.Helper()
	if os.Getuid() != 0 {
		return
	}
	if err := os.Chmod(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, 1000, 1000)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// writeTranscript writes lines as the transcript of sid for cwd and returns its path.
func (e *testEnv) writeTranscript(t *testing.T, sid, cwd string, lines ...string) string {
	t.Helper()
	dir := filepath.Join(e.cfg, "projects", e.a.ProjectDirName(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, sid+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// abs is the absolute path p as this system writes one.
func abs(p string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(p)
	}
	return p
}

// programIn is where the program name is in dir: on Windows a batch file, as npm installs its programs there.
func programIn(dir, name string) string {
	if runtime.GOOS == "windows" {
		name += ".cmd"
	}
	return filepath.Join(dir, name)
}

// writeProgram puts a program into dir that is a shell script, or on Windows a batch file.
func writeProgram(t *testing.T, dir, name, sh, batch string) string {
	t.Helper()
	body := "#!/bin/sh\n" + sh
	if runtime.GOOS == "windows" {
		body = "@echo off\r\n" + strings.ReplaceAll(batch, "\n", "\r\n")
	}
	p := programIn(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// pathWith is a PATH of dir and the system's own programs.
func pathWith(dir string) string {
	if runtime.GOOS == "windows" {
		return dir + `;` + os.Getenv("SystemRoot") + `\System32`
	}
	return dir + ":/usr/bin:/bin"
}

// onlyOnAServer skips a test of what only a server does, which runs Linux.
func onlyOnAServer(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a server runs Linux")
	}
}

// noPathsOfWindows skips a test whose texts have the paths of a Mac: a PC's Tokenizer takes none of them. Those of a PC are
// in the tests of agentstate.
func noPathsOfWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the paths in these texts are those of a Mac")
	}
}

// linksByText: a link leads where its text says, so x/../y is y also where there is no x. Elsewhere it leads nowhere then,
// for Claude as for every program, and only the list of what a folder can run looks at y.
const linksByText = runtime.GOOS == "windows"

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	err := os.Symlink(target, link)
	if noRight := syscall.Errno(1314); runtime.GOOS == "windows" && errors.Is(err, noRight) {
		t.Skip("this user may not make links")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return m
}
