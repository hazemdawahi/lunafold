//go:build !windows

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// stayTest makes this test's own program a server's: `runner` is the real outer process, `runner work` a stand-in for the
// inner one, and under the name lunafold-sh it is the real keeper.
const stayTest = "LUNAFOLD_STAY_TEST"

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == contract.JobShellName {
		keeper.Help = store.Help
		os.Exit(keeper.Main(os.Args[1:]))
	}
	if os.Getenv(stayTest) == "" || len(os.Args) < 2 || os.Args[1] != "runner" {
		os.Exit(m.Run())
	}
	if len(os.Args) == 3 {
		os.Exit(standInWork(os.Getenv(EnvData)))
	}
	env, err := ParseEnv(os.Environ())
	exe, err2 := os.Executable()
	if err := errors.Join(err, err2); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(99)
	}
	ctx, _ := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	status, err := Stay(ctx, StayOptions{Env: env, Executable: exe, Environ: os.Environ()})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(98)
	}
	os.Exit(status)
}

type standInStart struct {
	PID int
	Env []string
}

// standInWork notes that it started. Then it ends with the status in the file `status`, or at SIGTERM.
func standInWork(data string) int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	line, _ := json.Marshal(standInStart{os.Getpid(), os.Environ()})
	f, err := os.OpenFile(filepath.Join(data, "starts"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(append(line, '\n'))
	}
	if err != nil {
		return 97
	}
	status := 0
	if raw, err := os.ReadFile(filepath.Join(data, "status")); err == nil {
		_, _ = fmt.Sscan(string(raw), &status)
		return status
	}
	<-stop
	return 0
}

// staying is a server whose outer process runs.
type staying struct {
	t    *testing.T
	exe  string
	data string
	env  []string
	cmd  *exec.Cmd
	done chan struct{} // the outer process has ended
}

// newStaying starts the outer process. status is that of each inner one, "" for one that runs until it is asked to end.
func newStaying(t *testing.T, status string) *staying {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &staying{t: t, exe: exe, data: data, done: make(chan struct{})}
	if err := os.MkdirAll(jobsDir(data), 0o700); err != nil {
		t.Fatal(err)
	}
	if status != "" {
		s.ends(status)
	}
	s.env = []string{stayTest + "=1", EnvRouterURL + "=https://router.invalid", EnvMachineToken + "=" + machineToken, EnvEnrollCode + "=lfe_FAKE-code",
		EnvProvider + "=local", EnvIdleExit + "=0", EnvData + "=" + data, "HOME=" + data, "PATH=" + os.Getenv("PATH"), "LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=on",
		"SOMETHING_ELSE=as it is", "GORACE=atexit_sleep_ms=0"}
	return s
}

func (s *staying) start() {
	s.t.Helper()
	s.cmd = exec.Command(s.exe, "runner")
	s.cmd.Env, s.cmd.Stderr = s.env, os.Stderr
	if err := s.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	go func() {
		defer close(s.done)
		_ = s.cmd.Wait()
	}()
	s.t.Cleanup(func() {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.done:
		case <-time.After(40 * time.Second):
			_ = s.cmd.Process.Kill()
			s.t.Error("the outer process did not end")
		}
	})
}

// ends sets the status of the inner processes from the next one on.
func (s *staying) ends(status string) {
	s.t.Helper()
	next := filepath.Join(s.data, "status.new")
	writeTestFile(s.t, next, status)
	if err := os.Rename(next, filepath.Join(s.data, "status")); err != nil {
		s.t.Fatal(err)
	}
}

func (s *staying) starts() (all []standInStart) {
	raw, _ := os.ReadFile(filepath.Join(s.data, "starts"))
	for line := range strings.Lines(string(raw)) {
		var one standInStart
		if json.Unmarshal([]byte(line), &one) == nil {
			all = append(all, one)
		}
	}
	return all
}

// job starts a command as an agent does whose run is over: its reader leaves at once, and the job goes on.
func (s *staying) job(command string) {
	s.t.Helper()
	rec, err := contract.Marshal(contract.JobRunRecord{V: 1, RunID: contract.NewID(contract.IDPrefixRun, time.Now()), Agent: "claude",
		Jobs: jobsDir(s.data), Cwd: s.data, Space: s.data, StartedAt: time.Now().UnixMilli()})
	if err != nil {
		s.t.Fatal(err)
	}
	run := filepath.Join(s.data, "run")
	writeTestFile(s.t, run, fmt.Sprintf("%-8s%-8s\n%s\n", contract.JobWordReply, "", rec))
	cmd := &exec.Cmd{Path: s.exe, Args: []string{contract.JobShellName, ": && eval '" + command + "'"}, Dir: s.data,
		Env: []string{"HOME=" + s.data, "PATH=" + os.Getenv("PATH"), contract.JobRunEnv + "=" + run, "GORACE=atexit_sleep_ms=0"}}
	// It ends as after a signal, and says where the command goes on.
	if out, err := cmd.CombinedOutput(); !strings.Contains(string(out), "The command goes on as job_") {
		s.t.Fatalf("the job did not start: %v\n%s", err, out)
	}
}

func (s *staying) jobs() []contract.Job {
	s.t.Helper()
	all, err := store.New(jobsDir(s.data), store.Options{}).List(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return all
}

func (s *staying) exits(status int) {
	s.t.Helper()
	select {
	case <-s.done:
		if got := s.cmd.ProcessState.ExitCode(); got != status {
			s.t.Fatalf("the server ended with %d, want %d", got, status)
		}
	case <-time.After(20 * time.Second):
		s.t.Fatal("the server did not end")
	}
}

// machine.md §1.5: without a job the outer process ends as the inner one did, which got every variable of the container.
func TestAServerWithoutAJobEndsAsItsRunner(t *testing.T) {
	s := newStaying(t, "7")
	s.start()
	s.exits(7)
	starts := s.starts()
	if len(starts) != 1 {
		t.Fatalf("%d starts", len(starts))
	}
	for _, kv := range s.env {
		if !slices.Contains(starts[0].Env, kv) {
			t.Errorf("the inner process did not get %q", kv)
		}
	}
}

// machine.md §1.5, jobs.md §8: a job outlives the inner process, the next one gets the same variables, and a stop gives the job
// its time and says that the machine ended it.
func TestAJobKeepsTheServer(t *testing.T) {
	s := newStaying(t, "")
	s.start()
	eventually(t, "the runner", func() bool { return len(s.starts()) == 1 })
	s.job(`trap "sleep 1; echo saved; exit 0" TERM; echo began; while :; do sleep 0.1; done`)
	first := s.starts()[0]
	if err := syscall.Kill(first.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the next runner", func() bool { return len(s.starts()) == 2 })
	if next := s.starts()[1]; !slices.Equal(next.Env, first.Env) {
		t.Errorf("the next inner process got %q, the first one %q", next.Env, first.Env)
	}
	if all := s.jobs(); len(all) != 1 || all[0].State != contract.JobRunning {
		t.Fatalf("the jobs after the crash: %+v", all)
	}
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	s.exits(0)
	all := s.jobs()
	if len(all) != 1 || all[0].End == nil || all[0].End.StoppedBy != contract.JobStopperMachine {
		t.Fatalf("the jobs after the stop: %+v", all)
	}
	raw, err := os.ReadFile(filepath.Join(jobsDir(s.data), all[0].JobID, "out.log"))
	if err != nil || !strings.HasSuffix(string(raw), "\nsaved\n") {
		t.Errorf("the job wrote %q, %v", raw, err)
	}
}

// machine.md §1.5: a server that the router refused for good stops its jobs, starts nothing again and does not end.
func TestAServerThatIsGone(t *testing.T) {
	s := newStaying(t, "")
	s.start()
	eventually(t, "the runner", func() bool { return len(s.starts()) == 1 })
	s.job("sleep 300")
	s.ends(fmt.Sprint(StatusGone))
	if err := syscall.Kill(s.starts()[0].PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the refusal", func() bool { return len(s.starts()) == 2 })
	eventually(t, "the end of the job", func() bool { return s.jobs()[0].State == contract.JobStopped })
	select {
	case <-s.done:
		t.Fatal("the server ended: Docker would start it again")
	case <-time.After(2 * time.Second):
	}
	if n := len(s.starts()); n != 2 {
		t.Errorf("%d starts, want 2", n)
	}
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	s.exits(0)
}

// What asks the jobs holds nothing of the server's secrets, which the agents' user could read there.
func TestACallOfTheKeeperGetsNoEnvironment(t *testing.T) {
	t.Setenv(EnvMachineToken, machineToken)
	if env := jobShell(t.Context(), "/bin/true", nil, "__stop").Environ(); slices.ContainsFunc(env, func(kv string) bool { return strings.Contains(kv, machineToken) }) {
		t.Errorf("it gets %q", env)
	}
}

// proxied answers each try to connect in the router's place.
type proxied struct {
	status int
	tries  *atomic.Int32
}

func (p proxied) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != contract.DeviceWSPath {
		return http.DefaultTransport.RoundTrip(req)
	}
	p.tries.Add(1)
	return &http.Response{StatusCode: p.status, Status: http.StatusText(p.status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: req,
		Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader("<h1>Sign in to go on</h1>"))}, nil
}

// machine.md §1.5: only the router itself refuses a server for good. A proxy that says so costs no token, and the server
// tries again (D-1103).
func TestWhoRefusesAServerForGood(t *testing.T) {
	const kept = "lfd_FAKE-kept"
	var tries atomic.Int32
	for name, tc := range map[string]struct {
		set  func(g *rig)
		gone bool
	}{
		"the router at the upgrade": {func(g *rig) { writeTestFile(t, filepath.Join(g.data, "state", "device-token"), "refused") }, true},
		"the router with a close": {func(g *rig) {
			g.router.Refuse(func(h *contract.DeviceHelloMsg) (contract.Message, websocket.StatusCode) {
				return &contract.ErrorMsg{ReplyTo: h.ID, Code: contract.CodeUnauthorized, Message: "no"}, contract.CloseUnauthorized
			})
		}, true},
		"a used code": {func(g *rig) {
			writeTestFile(t, filepath.Join(g.data, "state", "device-token"), "refused")
			g.opts.Env.EnrollCode = joinCode
			g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, _ *http.Request) {
				hubJSON(w, 401, contract.ErrorResponse{Error: contract.NewError(contract.CodeCodeInvalid, "no").Body()})
			})
		}, true},
		"a proxy's 401": {func(g *rig) { g.opts.HTTPClient = &http.Client{Transport: proxied{401, &tries}} }, false},
		"a proxy's 403": {func(g *rig) { g.opts.HTTPClient = &http.Client{Transport: proxied{403, &tries}} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t, func(e *Env) { e.MachineToken = "" })
			token := filepath.Join(g.data, "state", "device-token")
			writeTestFile(t, token, kept)
			tries.Store(0)
			tc.set(g)
			stop, done := g.run(t)
			if !tc.gone {
				eventually(t, "a second try", func() bool { return tries.Load() > 1 })
				if raw, _ := os.ReadFile(token); string(raw) != kept {
					t.Errorf("the proxy cost the token: %q", raw)
				}
				stop()
			}
			select {
			case err := <-done:
				if errors.Is(err, ErrGone) != tc.gone || !tc.gone && err != nil {
					t.Fatalf("it ended with %v", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("it did not end")
			}
		})
	}
}

// The call that stops the jobs is a process of the agents' user: a bounded part of what it prints is kept, and it is not cut
// off for the rest, or the last jobs would go on.
func TestAStopThatPrintsALot(t *testing.T) {
	dir := t.TempDir()
	exe, over := filepath.Join(dir, "program"), filepath.Join(dir, "over")
	if err := proc.WriteProgram(func() error {
		return os.WriteFile(exe, []byte("#!/bin/sh\necho the reason\nhead -c 1000000 /dev/zero | tr '\\0' x >&2\n: > '"+over+"'\nexit 1\n"), 0o700)
	}); err != nil {
		t.Fatal(err)
	}
	said := fmt.Sprint(stopJobs(t.Context(), exe, dir, nil, contract.JobStopperMachine))
	if len(said) > contract.HostPieceOutputMaxBytes+100 || !strings.Contains(said, "exit status 1") || !strings.Contains(said, "the reason") {
		t.Errorf("%d bytes: %.100q", len(said), said)
	}
	if _, err := os.Stat(over); err != nil {
		t.Error("its call was cut off")
	}
}

// jobs.md §8: when the owner stops the server the jobs end by his word, else only the outer process asks them.
func TestWhoStopsTheJobsOfAServer(t *testing.T) {
	for name, orders := range map[string]bool{"the owner stops the server": true, "only a signal": false} {
		t.Run(name, func(t *testing.T) {
			p := newPowerRig(t)
			calls := filepath.Join(t.TempDir(), "calls")
			p.opts.Executable = filepath.Join(t.TempDir(), "program")
			if err := proc.WriteProgram(func() error {
				return os.WriteFile(p.opts.Executable, []byte("#!/bin/sh\necho \"$*\" >> '"+calls+"'\n"), 0o700)
			}); err != nil {
				t.Fatal(err)
			}
			stop := p.start()
			if orders {
				p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
				eventually(t, "the drain", func() bool { return p.agent.flushed.Load() > 0 })
			}
			stop()
			raw, _ := os.ReadFile(calls)
			if asked := strings.Contains(string(raw), "__stop "+jobsDir(p.data)+" owner "); asked != orders {
				t.Errorf("the calls: %q", raw)
			}
		})
	}
}

// What starts a command for another device lives for a moment beside its keeper. The outer process may not end it: nobody would
// hear whether the command began.
func TestWhatStartsACommandIsLeftAlone(t *testing.T) {
	if contract.HostOS() != contract.OSLinux {
		t.Skip("it reads /proc")
	}
	for call, want := range map[string]bool{"__keep": true, "__launch": true, "__start": true, "__help": false} {
		cmd := exec.Command("/bin/sh", "-c", "echo; read x", contract.JobShellName, call, "/jobs")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err == nil {
			_, err = out.Read(make([]byte, 1)) // before that /proc can have it without its arguments
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := isKeeper(cmd.Process.Pid); got != want {
			t.Errorf("%s: %v", call, got)
		}
		in.Close()
		_ = cmd.Wait()
	}
}
