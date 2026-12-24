//go:build !windows

package claude

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The tests that need process groups, signals or a named pipe.

func TestSpawnWithTestCommand(t *testing.T) {
	script := `echo "$CLAUDE_AGENT_ACP_PROTOCOL $CLAUDE_CODE_EXECUTABLE $PWD"; cat; echo to-log >&2`
	argv, _ := json.Marshal([]string{"/bin/sh", "-c", script})
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin", TestCommandEnv + "=" + string(argv)})
	logs := filepath.Join(e.home, "logs")
	ctx := context.Background()
	p, err := e.a.Spawn(ctx, contract.SpawnOptions{Cwd: e.space, LogDir: logs, LogName: "agent-" + testSID + ".log"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(p.Stdin(), "ping\n"); err != nil {
		t.Fatal(err)
	}
	_ = p.Stdin().Close()
	out, _ := io.ReadAll(p.Stdout())
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	if want := "v1 /opt/test/claude " + e.space + "\nping\n"; string(out) != want {
		t.Fatalf("stdout %q, want %q", out, want)
	}
	logged, _ := os.ReadFile(filepath.Join(logs, "agent-"+testSID+".log"))
	if string(logged) != "to-log\n" {
		t.Fatalf("log %q", logged)
	}
	if st, _ := os.Stat(filepath.Join(logs, "agent-"+testSID+".log")); st.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %v", st.Mode())
	}

	// own process group: a group signal reaches the child's children too
	argv, _ = json.Marshal([]string{"/bin/sh", "-c", "sleep 30 & wait"})
	e2 := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin", TestCommandEnv + "=" + string(argv)})
	p, err = e2.a.Spawn(ctx, contract.SpawnOptions{Cwd: e2.space, LogDir: logs})
	if err != nil {
		t.Fatal(err)
	}
	if pgid, err := syscall.Getpgid(p.Pid()); err != nil || pgid != p.Pid() {
		t.Fatalf("pgid %d %v, pid %d", pgid, err, p.Pid())
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	if err := p.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = p.Kill()
		t.Fatal("group signal did not stop the agent")
	}

	for name, opts := range map[string]contract.SpawnOptions{
		"missing cwd": {Cwd: filepath.Join(e.home, "nope"), LogDir: logs},
		"no log dir":  {Cwd: e.space},
	} {
		if _, err := e.a.Spawn(ctx, opts); !contract.IsCode(err, contract.CodeAgentStartFailed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := newEnv(t, contract.DeviceLaptop, []string{TestCommandEnv + "=not-json"})
	if _, err := bad.a.Spawn(ctx, contract.SpawnOptions{Cwd: bad.space, LogDir: logs}); !contract.IsCode(err, contract.CodeAgentStartFailed) {
		t.Fatalf("bad test command: %v", err)
	}
}

func TestLiveSessionsAndSingleWriter(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	child := exec.Command("/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = child.Wait(); close(exited) }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	reg := func(pid int, sid string) {
		writeFile(t, filepath.Join(e.cfg, "sessions", strconv.Itoa(pid)+".json"),
			`{"pid":`+strconv.Itoa(pid)+`,"sessionId":"`+sid+`","cwd":"`+e.space+`","status":"idle"}`)
	}
	reg(child.Process.Pid, testSID)
	reg(os.Getpid(), "2b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b")
	dead := exec.Command("/bin/sh", "-c", "exit 0")
	_ = dead.Run()
	reg(dead.Process.Pid, testSID)
	writeFile(t, filepath.Join(e.cfg, "sessions", "notes.json"), `{"pid":1,"sessionId":"x"}`)

	open, pids := e.a.SessionOpen(testSID)
	if !open || len(pids) != 1 || pids[0] != child.Process.Pid {
		t.Fatalf("open %v pids %v", open, pids)
	}
	ctx := context.Background()
	err := e.a.EnsureSingleWriter(ctx, testSID, "lease_lost", nil)
	var ce *contract.Error
	if !contract.IsCode(err, contract.CodeOpenInTerminal) || !asError(err, &ce) ||
		ce.Details["pausedReason"] != string(contract.PausedOpenInStaleTerminal) || ce.Details["sessionId"] != testSID {
		t.Fatalf("unwrapped TUI: %v", err)
	}
	w := &stopper{pid: child.Process.Pid}
	if err := e.a.EnsureSingleWriter(ctx, testSID, "kind_switch", w); err != nil {
		t.Fatalf("wrapped TUI: %v", err)
	}
	<-exited
	if w.reason != "kind_switch" {
		t.Fatalf("reason %q", w.reason)
	}
	if err := e.a.EnsureSingleWriter(ctx, "3b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b", "stale", nil); err != nil {
		t.Fatalf("closed session: %v", err)
	}
}

type stopper struct {
	pid    int
	reason string
}

func (s *stopper) StopWrapped(_ context.Context, _ string, reason string) (int, error) {
	s.reason = reason
	return 1, syscall.Kill(s.pid, syscall.SIGTERM)
}

// The 15-min limit or the runner's stop ends machine-setup.sh's whole process group, not only its
// shell: SIGTERM, then SIGKILL after the grace for what ignores SIGTERM.
func TestMachineSetupStopEndsItsProcessGroup(t *testing.T) {
	e := setupEnv(t, "sleep 300 &\necho $! > child.pid\n(trap '' TERM; exec sleep 301) &\necho $! > deaf.pid\nwait\n")
	defer func(g time.Duration) { machineSetupKillGrace = g }(machineSetupKillGrace)
	machineSetupKillGrace = 300 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan []contract.Warning, 1)
	go func() { done <- e.a.SetupTools(ctx) }()
	var pids []int
	for _, f := range []string{"child.pid", "deaf.pid"} {
		path := filepath.Join(e.a.opts.ToolDataDir, f)
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			b, _ := os.ReadFile(path)
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				pids = append(pids, pid)
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("machine-setup.sh wrote no %s", f)
			}
		}
	}
	time.Sleep(100 * time.Millisecond) // the TERM-deaf child has its trap
	stop()
	select {
	case ws := <-done:
		if len(ws) != 1 || ws[0].Code != contract.WarnMachineSetupFailed {
			t.Fatalf("warnings %+v", ws)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SetupTools still runs 10s after the stop")
	}
	deadline := time.Now().Add(5 * time.Second)
	for _, pid := range pids {
		for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	var alive []int
	for _, pid := range pids {
		if syscall.Kill(pid, 0) == nil {
			alive = append(alive, pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	if len(alive) > 0 {
		t.Fatalf("processes %v the script started still ran 5s after the stop", alive)
	}
}

// What is no regular file is never read, nor is a file larger than all that a list reads: each is one item with its name.
func TestFolderTrustOfPipesAndLargeFiles(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	pipe := filepath.Join(e.home, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	symlink(t, pipe, filepath.Join(e.space, ".mcp.json"))
	symlink(t, "/dev/zero", filepath.Join(e.space, ".claude", "skills", "zero", "SKILL.md"))
	big := filepath.Join(e.space, ".claude", "skills", "big", "SKILL.md")
	writeFile(t, big, "---\nname: big\n---\n")
	if err := os.Truncate(big, 1<<34); err != nil { // sparse: 16 GiB with no room taken
		t.Fatal(err)
	}
	done := make(chan contract.FolderTrust, 1)
	go func() {
		ft, _ := e.a.FolderTrust(context.Background(), e.space, e.space, "")
		done <- ft
	}()
	select {
	case ft := <-done:
		if m, s := namesOf(ft, contract.TrustMCP), namesOf(ft, contract.TrustSkills); !slices.Equal(m, []string{".mcp.json"}) || !slices.Equal(s, []string{"big", "zero"}) {
			t.Fatalf("servers %v, skills %v", m, s)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the listing still reads")
	}
}

// The agent has ended only once all of its process group has (agents.md §2.3): the adapter's claude can work on
// after it. Here the adapter is a shell and its claude a loop that writes a line every 20 ms.
func TestTheAgentEndsWithItsClaude(t *testing.T) {
	const worker = `while :; do echo x >>"$B"; sleep 0.02; done`
	for name, c := range map[string]struct {
		script string
		kill   bool
		max    time.Duration
	}{
		"it ends its work first":         {`sh -c 'trap "sleep 0.5; exit 0" TERM; ` + worker + `' & c=$!; sleep 0.3; kill -TERM $c; exit 0`, false, 2 * time.Second},
		"it does not hear that it ended": {`sh -c 'trap "" HUP; ` + worker + `' & sleep 0.3; exit 0`, false, 3500 * time.Millisecond},
		"it ignores everything":          {`sh -c 'trap "" HUP TERM; ` + worker + `' & sleep 0.3; exit 0`, false, 6 * time.Second},
		"the adapter is killed":          {`sh -c 'trap "" HUP; ` + worker + `' & wait`, true, 1500 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			argv, _ := json.Marshal([]string{"/bin/sh", "-c", c.script})
			e := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin", "B=" + filepath.Join(t.TempDir(), "beacon"), TestCommandEnv + "=" + string(argv)})
			beacon := lookupEnv(e.a.opts.Environ(), "B")
			p, err := e.a.Spawn(context.Background(), contract.SpawnOptions{Cwd: e.space, LogDir: filepath.Join(e.home, "logs")})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Kill() })
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if st, err := os.Stat(beacon); err == nil && st.Size() > 0 {
					break
				}
				if time.Now().After(end) {
					t.Fatal("the claude does not work")
				}
			}
			start := time.Now()
			if c.kill {
				_ = syscall.Kill(p.Pid(), syscall.SIGKILL)
			}
			_ = p.Wait()
			took := time.Since(start)
			last, _ := os.Stat(beacon)
			time.Sleep(200 * time.Millisecond)
			if now, _ := os.Stat(beacon); now.Size() != last.Size() {
				t.Fatal("the agent counts as ended and its claude works on")
			}
			if took > c.max+3*time.Second { // three seconds for a busy computer
				t.Fatalf("the end took %v, want at most about %v", took, c.max)
			}
		})
	}
}

// sleeper is a program that runs until the test ends it.
func sleeper() *exec.Cmd { return exec.Command("/bin/sleep", "30") }
