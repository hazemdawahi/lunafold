package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

const agentProgramEnv = "AGENT_TEST_PROGRAM"

// TestAgentProgram is no test: it is the agent that TestSpawnInAJob starts. It says what it was
// given, starts a tool that would run for an hour and repeats its input until that ends.
func TestAgentProgram(t *testing.T) {
	switch os.Getenv(agentProgramEnv) {
	case "":
		t.Skip("only as a program")
	case "tool":
		time.Sleep(time.Hour)
	}
	tool := exec.Command(os.Args[0], "-test.run=^TestAgentProgram$")
	tool.Env = append(os.Environ(), agentProgramEnv+"=tool")
	if err := tool.Start(); err != nil {
		t.Fatal(err)
	}
	dir, _ := os.Getwd()
	fmt.Printf("%d %s %s %s\n", tool.Process.Pid, os.Getenv("CLAUDE_AGENT_ACP_PROTOCOL"), os.Getenv("CLAUDE_CODE_EXECUTABLE"), dir)
	fmt.Fprintln(os.Stderr, "to-log")
	_, _ = io.Copy(os.Stdout, os.Stdin)
	os.Exit(0)
}

// agents.md §2.3 on Windows (D-428): the agent and the tools it starts live in one job, which ends
// when the agent ends and at the signals that end a process group elsewhere.
func TestSpawnInAJob(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv, _ := json.Marshal([]string{exe, "-test.run=^TestAgentProgram$"})
	e := newEnv(t, contract.DeviceLaptop, append(os.Environ(), TestCommandEnv+"="+string(argv), agentProgramEnv+"=agent"))
	logs := filepath.Join(e.home, "logs")
	for name, end := range map[string]func(contract.AgentProcess) error{
		"stdin closed": func(p contract.AgentProcess) error { return p.Stdin().Close() },
		"SIGTERM":      func(p contract.AgentProcess) error { return p.Signal(syscall.SIGTERM) },
		"Kill":         func(p contract.AgentProcess) error { return p.Kill() },
	} {
		t.Run(name, func(t *testing.T) {
			log := "agent-" + strconv.Itoa(len(name)) + ".log"
			p, err := e.a.Spawn(context.Background(), contract.SpawnOptions{Cwd: e.space, LogDir: logs, LogName: log, Executable: exe})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- p.Wait() }()
			t.Cleanup(func() { _ = p.Kill() })
			out := bufio.NewReader(p.Stdout())
			line, err := out.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			tool, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
			pid, _ := strconv.Atoi(tool)
			if rest != "v1 "+exe+" "+e.space || !proc.Alive(pid) || !proc.Alive(p.Pid()) {
				t.Fatalf("the agent said %q", line)
			}
			if _, err := io.WriteString(p.Stdin(), "ping\n"); err != nil {
				t.Fatal(err)
			}
			if back, err := out.ReadString('\n'); back != "ping\n" {
				t.Fatalf("read %q %v", back, err)
			}
			if err := p.Signal(syscall.SIGINT); !contract.IsCode(err, contract.CodeInvalidRequest) {
				t.Fatalf("SIGINT: %v", err)
			}
			if err := end(p); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if (err == nil) != (name == "stdin closed") {
					t.Fatalf("Wait: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the agent still runs")
			}
			if left, err := io.ReadAll(out); err != nil || len(left) != 0 {
				t.Fatalf("after the end: %q %v", left, err)
			}
			for deadline := time.Now().Add(10 * time.Second); proc.Alive(pid); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the agent's tool still runs")
				}
			}
			if b, _ := os.ReadFile(filepath.Join(logs, log)); strings.TrimSpace(string(b)) != "to-log" {
				t.Fatalf("log %q", b)
			}
		})
	}
	if _, err := e.a.Spawn(context.Background(), contract.SpawnOptions{Cwd: filepath.Join(e.home, "nope"), LogDir: logs, Executable: exe}); !contract.IsCode(err, contract.CodeAgentStartFailed) {
		t.Fatalf("missing cwd: %v", err)
	}
}

// While the daemon reads a file of Claude's, another program can still move it, delete it or put a new one in its place.
// Only a plain rename over it, as Node does it, may be refused for that moment (D-424).
func TestOurReadsLetOthersSave(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	writeFile(t, file, "{}")
	f, err := ownfile.Open(file, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatalf("renaming a file that is read: %v", err)
	}
	if _, err := ownfile.Read(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("reading a file that is gone: %v", err)
	}
	if err := os.Rename(file+".old", file); err != nil {
		t.Fatal(err)
	}
	writeFile(t, file+".new", `{"new":true}`)
	plain := os.Rename(file+".new", file)
	t.Logf("STATUS a plain rename over a file that is read: %v", plain)
	if plain != nil {
		if err := ownfile.Replace(file+".new", file); err != nil {
			t.Fatalf("a new file over one that is read: %v", err)
		}
	}
	if now, err := ownfile.Read(file); err != nil || string(now) != `{"new":true}` {
		t.Fatalf("the new file is %q %v", now, err)
	}
	if data, err := io.ReadAll(f); err != nil || string(data) != "{}" {
		t.Fatalf("%q %v", data, err)
	}
}

// A registry file counts only for the process that wrote it, not for one that got its pid later.
func TestRegistryOfAPidGivenOutAgain(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	file := filepath.Join(e.cfg, "sessions", strconv.Itoa(os.Getpid())+".json")
	writeFile(t, file, `{"pid":`+strconv.Itoa(os.Getpid())+`,"sessionId":"`+testSID+`"}`)
	if open, _ := e.a.SessionOpen(testSID); !open {
		t.Fatal("the session of a running process is not open")
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(file, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	if open, pids := e.a.SessionOpen(testSID); open {
		t.Fatalf("open in %v, which started after the file was written", pids)
	}
}

// sleeper is a program that runs until the test ends it.
func sleeper() *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestAgentProgram$")
	cmd.Env = append(os.Environ(), agentProgramEnv+"=tool")
	return cmd
}

// D-433: Claude's settings.json that an editor holds for a moment gets the hooks. One that it keeps gives an error, and
// has every setting it had.
func TestHooksInstallWhileAnEditorHoldsTheSettings(t *testing.T) {
	const before = `{"model":"opus"}`
	for name, held := range map[string]time.Duration{"for a second": time.Second, "for good": time.Hour} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			writeFile(t, path, before)
			editor, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer editor.Close()
			defer time.AfterFunc(held, func() { _ = editor.Close() }).Stop()
			err = NewHookInstaller(path, "", nil, nil).Install(context.Background(), abs("/opt/lunafold"))
			data, rerr := ownfile.Read(path)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if held > time.Minute {
				if err == nil || string(data) != before {
					t.Fatalf("%v; the settings are %s", err, data)
				}
			} else if s := mustJSON(t, data); err != nil || s["model"] != "opus" || s["hooks"] == nil {
				t.Fatalf("%v; the settings are %s", err, data)
			}
		})
	}
}

// A claude of npm's is a batch file. One that hangs, with a child that keeps its output open, holds the daemon up for the
// time limit and agentExitWaitMs at most.
func TestAuthCheckOfABatchFileThatHangs(t *testing.T) {
	defer func(d time.Duration) { authCheckTimeout = d }(authCheckTimeout)
	authCheckTimeout = time.Second
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + os.Getenv("PATH"), "SystemRoot=" + os.Getenv("SystemRoot")})
	e.a.opts.Executable = writeProgram(t, e.home, "claude", "", "if \"%~1\"==\"--version\" echo 2.1.400 (Claude Code)\nif \"%~1\"==\"auth\" ping -n 40 127.0.0.1\n")
	began := time.Now()
	st, err := e.a.AuthStatus(context.Background())
	if took := time.Since(began); !contract.IsCode(err, contract.CodeUnavailable) || took > authCheckTimeout+contract.AgentExitWaitMs*time.Millisecond+5*time.Second {
		t.Fatalf("%+v %v after %s", st, err, took)
	}
}
