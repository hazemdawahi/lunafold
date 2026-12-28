//go:build !windows

package datapipe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The programs of the straight path. A stand-in `ssh` is first on PATH, as the end to end harness has one for `claude`: it is
// this test binary, told what to do by standInEnv, so the real ssh never runs in these tests. TestWithARealSSHD uses the
// real ssh with an sshd of its own on 127.0.0.1.

const (
	standInEnv = "LUNAFOLD_TEST_DATAPIPE" // what this binary does in place of a program
	standInDir = "LUNAFOLD_TEST_DATAPIPE_DIR"
	// The transfers that a stand-in runner knows, the first one towards it.
	standInTransfers = "LUNAFOLD_TEST_DATAPIPE_TRANSFERS"
)

func machineIDOf(known []contract.DataTransfer) string { return known[0].To }

func TestMain(m *testing.M) {
	if does := os.Getenv(standInEnv); does != "" {
		os.Exit(standIn(does, os.Getenv(standInDir)))
	}
	os.Exit(m.Run())
}

// standIn is ssh, or the relay in the container, in the folder dir of a test.
func standIn(does, dir string) int {
	note := func(name, text string) { os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600) }
	switch does {
	case "relay":
		if err := Relay(context.Background(), dir, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "ssh":
		sid, _ := unix.Getsid(0)
		tty, err := os.Open("/dev/tty")
		if err == nil {
			tty.Close()
		}
		background, _ := unix.Getpriority(4, 0) // PRIO_DARWIN_PROCESS
		note("ssh-saw", fmt.Sprintf("args %q\nown session %v\nterminal %v\nagent %q askpass %q display %q\nbackground %v\n", os.Args[1:], sid == os.Getpid(), err == nil,
			os.Getenv("SSH_AUTH_SOCK"), os.Getenv("SSH_ASKPASS"), os.Getenv("DISPLAY"), runtime.GOOS == "darwin" && background == 1))
		return standIn("relay", dir)
	case "runner": // in a container: any version of alike files, for the transfers it was told of
		var known []contract.DataTransfer
		if err := json.Unmarshal([]byte(os.Getenv(standInTransfers)), &known); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		l, err := Listen(dir)
		if err == nil {
			s := &Server{Self: machineIDOf(known), Store: new(stamp), Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)),
				Transfer: func(id string) (contract.DataTransfer, bool) {
					i := slices.IndexFunc(known, func(t contract.DataTransfer) bool { return t.TransferID == id })
					if i < 0 {
						return contract.DataTransfer{}, false
					}
					return known[i], true
				}}
			err = s.Serve(context.Background(), l)
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	case "hang": // with a child that hangs too, and deaf to a polite end
		cmd := exec.Command("/bin/sh", "-c", "trap '' TERM HUP; echo $$ > '"+dir+"/child'; while :; do sleep 1; done")
		cmd.Start()
		note("ssh", fmt.Sprint(os.Getpid()))
		select {}
	case "ask": // the ways a program has to reach a person
		if tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
			note("asked", "on the terminal")
			tty.Read(make([]byte, 1))
		}
		if askpass := os.Getenv("SSH_ASKPASS"); askpass != "" {
			exec.Command(askpass, "Password:").Run()
		}
		fmt.Fprint(os.Stderr, "Password:")
		time.Sleep(time.Hour)
	case "refused":
		tried, _ := os.ReadFile(filepath.Join(dir, "tried"))
		note("tried", string(tried)+"x")
		fmt.Fprintln(os.Stderr, "luna@gpu-box: Permission denied (publickey).")
		return 255
	case "banner":
		fmt.Println("Welcome to Ubuntu 24.04 LTS")
		io.Copy(io.Discard, os.Stdin)
	}
	return 0
}

// withStandIn puts a program of this name first on PATH.
func withStandIn(t *testing.T, name, does, dir string) (bin string) {
	t.Helper()
	bin = t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\n%s=%s %s='%s' exec '%s' \"$@\"\n", standInEnv, does, standInDir, dir, self)
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return bin
}

// A key that a server refuses is tried once a day for each of a laptop's two lines at most, whatever wakes it: a server that counts
// failed sign-ins would lock its owner out. The next add makes the folder anew, and it is tried at once.
func TestAKeyThatIsRefused(t *testing.T) {
	dir := t.TempDir()
	withStandIn(t, "ssh", "refused", dir)
	v := newVersion(t, "data/a.bin", 1, 9*mib)
	h := Host{Dir: filepath.Join(dir, "host")}
	if err := os.Mkdir(h.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	try := func(want int) {
		t.Helper()
		p := NewPipe(PipeOptions{Host: h, Self: laptopID, Store: newShelf(v)})
		for range 3 {
			err := p.Run(ctxFor(t, time.Minute), contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()),
				Set: v.set, From: laptopID, To: machineID, Secret: newChallenge()})
			if !contract.IsCode(err, contract.CodeUnavailable) || !h.Refused(time.Now()) {
				t.Errorf("%v; refused %v", err, h.Refused(time.Now()))
			}
		}
		if tried := len(readFile(t, dir, "tried")); tried != want {
			t.Errorf("tried %d times, want %d", tried, want)
		}
	}
	try(1)
	try(1) // the laptop started again

	ago := time.Now().Add(-contract.DataRefusedKeyMs * time.Millisecond)
	if err := os.Chtimes(filepath.Join(h.Dir, refusedFile), ago, ago); err != nil {
		t.Fatal(err)
	}
	try(2)

	if _, err := NewHost(t.Context(), h.Dir, machineID, Address{Host: "gpu-box", Port: 22, User: "luna"}, []string{aHostKey}); err != nil {
		t.Fatal(err)
	}
	try(3)

	if err := os.RemoveAll(h.Dir); err != nil { // the owner took the server away
		t.Fatal(err)
	}
	if h.refuse(time.Now()); h.Refused(time.Now()) {
		t.Error("the folder came back")
	}
}

// pace is the real clock at so many times its speed.
type pace struct {
	contract.Clock
	speed float64
	start time.Time
}

func newPace(speed float64) pace { return pace{contract.SystemClock, speed, time.Now()} }

func (p pace) Now() time.Time {
	return p.start.Add(time.Duration(float64(time.Since(p.start)) * p.speed))
}

func (p pace) NewTimer(d time.Duration) contract.Timer {
	return p.Clock.NewTimer(time.Duration(float64(d) / p.speed))
}

// patient gives real programs on a busy computer more time than a person would.
func patient() contract.Clock { return newPace(0.2) }

// data.md §6.2: ssh gets one file and nothing else: no terminal, no agent, no program that asks. On a Mac a pipe for what
// nobody waits for runs in the background state, unless the Mac has too much to do for a program in it.
func TestWhatSSHGets(t *testing.T) {
	for _, c := range []struct {
		name             string
		background, busy bool
	}{{"somebody waits", false, false}, {"nobody waits", true, false}, {"nobody waits, on a Mac with much to do", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			v := newVersion(t, "data/a.bin", 1, 9*mib)
			w, tr := push(t, v)
			w.serve()
			withStandIn(t, "ssh", "ssh", w.dir)
			t.Setenv("SSH_AUTH_SOCK", "/the/owner's/agent")
			t.Setenv("SSH_ASKPASS", "/the/owner's/askpass")
			t.Setenv("DISPLAY", ":0")
			start, behind := child(slog.New(slog.DiscardHandler)), false
			p := NewPipe(PipeOptions{Host: Host{Dir: "/a b/" + machineID}, Self: laptopID, Store: w.laptop, Background: c.background, Clock: patient(),
				Start: func(name string, args ...string) (io.ReadWriteCloser, error) {
					if c.busy && args[len(args)-1] == "/usr/bin/true" {
						never, _ := net.Pipe()
						return never, nil
					}
					behind = name == taskpolicy
					return start(name, args...)
				}})
			defer p.Close()
			if err := p.Run(ctxFor(t, 2*time.Minute), tr); err != nil {
				t.Fatal(err)
			}
			w.machine.checkWhole(t, v)
			if c.background && !c.busy && !behind && runtime.GOOS == "darwin" {
				t.Skip("this Mac has too much to do for a program in the background")
			}
			want := fmt.Sprintf("args %q\nown session true\nterminal false\nagent \"\" askpass \"\" display \"\"\nbackground %v\n",
				[]string{"-F", "/a b/" + machineID + "/config", "data"}, c.background && !c.busy && runtime.GOOS == "darwin")
			if got := readFile(t, w.dir, "ssh-saw"); got != want {
				t.Errorf("ssh saw\n%swant\n%s", got, want)
			}
		})
	}
}

// data.md §6.7: whatever is wrong with the path, it is over within dataPipeOpenMs with an error and never with a question, and
// nothing of it runs on.
func TestAPathThatDoesNotOpen(t *testing.T) {
	const fast, slow = 5, 0.5 // three seconds for a program that hangs to show itself, and 30 for one that answers to start
	for _, c := range []struct {
		does  string
		speed float64
		want  contract.ErrorCode
	}{{"hang", fast, contract.CodeUnavailable}, {"ask", fast, contract.CodeUnavailable}, {"refused", slow, contract.CodeUnavailable}, {"banner", slow, contract.CodeUnauthorized}} {
		t.Run(c.does, func(t *testing.T) {
			dir := t.TempDir()
			withStandIn(t, "ssh", c.does, dir)
			askpass := filepath.Join(dir, "askpass")
			if err := os.WriteFile(askpass, []byte("#!/bin/sh\necho by askpass > '"+dir+"/asked'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SSH_ASKPASS", askpass)
			t.Setenv("SSH_ASKPASS_REQUIRE", "force")
			var log bytes.Buffer
			clock := newPace(c.speed)
			v := newVersion(t, "data/a.bin", 1, 9*mib)
			p := NewPipe(PipeOptions{Host: Host{Dir: dir}, Self: laptopID, Store: newShelf(v), Clock: clock,
				Logger: slog.New(slog.NewTextHandler(&log, nil))})
			start := clock.Now()
			err := p.Run(ctxFor(t, time.Minute), contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()),
				Set: v.set, From: laptopID, To: machineID, Secret: newChallenge()})
			if took := clock.Now().Sub(start); !contract.IsCode(err, c.want) || took > 2*openMax { // a busy computer is late
				t.Errorf("after %s: %v, want %s", took, err, c.want)
			}
			if b, err := os.ReadFile(filepath.Join(dir, "asked")); err == nil {
				t.Errorf("somebody was asked: %s", b)
			}
			if strings.Contains(log.String(), "gpu-box") {
				t.Errorf("the log names the host: %s", log.String())
			}
			if c.does == "hang" {
				for _, name := range []string{"ssh", "child"} {
					var pid int
					fmt.Sscan(readFile(t, dir, name), &pid)
					for n := 0; runs(pid); n++ {
						if n == 100 {
							t.Errorf("%s (%d) still runs", name, pid)
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
				}
			}
		})
	}
	t.Run("no ssh at all", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		p := NewPipe(PipeOptions{Host: Host{Dir: "/nowhere"}, Self: laptopID, Store: newShelf()})
		if err := p.Run(ctxFor(t, time.Minute), contract.DataTransfer{From: laptopID, Secret: newChallenge()}); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("Run: %v", err)
		}
	})
}

// runs reports a process that has not ended. One that nobody has waited for yet (a zombie) has.
func runs(pid int) bool {
	stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return pid == 0 || syscall.Kill(pid, 0) == nil && !strings.Contains(string(stat), ") Z ")
}

// data.md §6.3: the relay changes no byte, and ends when either side does.
func TestRelay(t *testing.T) {
	w := newWorld(t, nil, nil)
	if err := Relay(context.Background(), w.dir, strings.NewReader(""), io.Discard); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("without a runner: %v", err)
	}
	l, err := Listen(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if st, err := os.Stat(filepath.Join(w.dir, socketName)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the socket: %v, %v", st.Mode(), err)
	}
	sent := newVersion(t, "x", 1, 3*mib).pieces[0]
	accept := func() net.Conn {
		nc, err := l.Accept()
		if err != nil {
			t.Error(err)
		}
		return nc
	}

	t.Run("the runner ends", func(t *testing.T) {
		in, laptop := io.Pipe() // stays open
		defer laptop.Close()
		var out bytes.Buffer
		go func() { laptop.Write(sent) }()
		go func() {
			nc := accept()
			got := make([]byte, len(sent))
			if _, err := io.ReadFull(nc, got); err != nil || !bytes.Equal(got, sent) {
				t.Errorf("the runner got other bytes (%v)", err)
			}
			slices.Reverse(got)
			nc.Write(got)
			nc.Close()
		}()
		if err := Relay(ctxFor(t, time.Minute), w.dir, in, &out); err != nil {
			t.Error(err)
		}
		got := out.Bytes()
		slices.Reverse(got)
		if !bytes.Equal(got, sent) {
			t.Error("the laptop got other bytes")
		}
	})
	t.Run("the laptop ends", func(t *testing.T) {
		gone := make(chan error)
		go func() {
			_, err := io.Copy(io.Discard, accept())
			gone <- err
		}()
		if err := Relay(ctxFor(t, time.Minute), w.dir, bytes.NewReader(sent), io.Discard); err != nil {
			t.Error(err)
		}
		if err := <-gone; err != nil {
			t.Error(err)
		}
	})
}

// sshd is an SSH server of this test's own on 127.0.0.1, run by this user.
type sshd struct {
	dir, bin string
	addr     Address
	hostKey  string
}

func newSSHD(t testing.TB) *sshd {
	t.Helper()
	server := "/usr/sbin/sshd"
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range []string{server, "ssh", "ssh-keygen"} {
		if _, err := exec.LookPath(need); err != nil {
			t.Skip("needs ", need)
		}
	}
	s := &sshd{dir: t.TempDir(), bin: t.TempDir(), addr: Address{Host: "127.0.0.1", User: me.Username}}
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", s.dir+"/host").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	s.hostKey = readFile(t, s.dir, "host.pub")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.addr.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	// ZDOTDIR: a Mac's shell would read this user's own files for the command that sshd starts with it.
	config := fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s/host\nAuthorizedKeysFile %s/authorized_keys\nPidFile none\nStrictModes no\nUsePAM no\n"+
		"PasswordAuthentication no\nKbdInteractiveAuthentication no\nSetEnv PATH=%s:/usr/bin:/bin ZDOTDIR=%s\n", s.addr.Port, s.dir, s.dir, s.bin, s.dir)
	if err := os.WriteFile(s.dir+"/sshd_config", []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(server, "-t", "-f", s.dir+"/sshd_config").CombinedOutput(); err != nil {
		t.Skipf("this sshd does not run for this user: %s", out)
	}
	cmd := exec.Command(server, "-D", "-e", "-f", s.dir+"/sshd_config")
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		if t.Failed() {
			t.Logf("sshd said:\n%s", said.String())
		}
	})
	for range 200 {
		if nc, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", s.addr.Port)); err == nil {
			nc.Close()
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("sshd did not start")
	return nil
}

func (s *sshd) allow(t testing.TB, line string) {
	t.Helper()
	if err := os.WriteFile(s.dir+"/authorized_keys", []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// leadTo makes this server the host of a machine whose runner serves the socket in dir: its `docker` is the relay.
func (s *sshd) leadTo(t testing.TB, dir string) Host {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	docker := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> '%s/docker-ran'\n%s=relay %s='%s' exec '%s'\n", s.dir, standInEnv, standInDir, dir, self)
	if err := os.WriteFile(s.bin+"/docker", []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	h, err := NewHost(context.Background(), filepath.Join(t.TempDir(), "se crets 100%", machineID), machineID, s.addr, []string{s.hostKey})
	if err != nil {
		t.Fatal(err)
	}
	line, err := h.KeyLine(laptopID, "lunafold-machine", false)
	if err != nil {
		t.Fatal(err)
	}
	s.allow(t, line)
	return h
}

// data.md §6.1, §6.2 with the real programs: the config and the restricted line that NewHost and KeyLine write, an sshd, and
// a stand-in `docker` that does what the line asks of it.
func TestWithARealSSHD(t *testing.T) {
	s := newSSHD(t)
	big, small := newVersion(t, "data/train.bin", 1, 33*mib+7), newVersion(t, "runs", 2, slices.Repeat([]int{3000, 1, 70000}, 200)...)
	w := newWorld(t, newShelf(big), newShelf(small))
	w.laptop.batch, w.machine.batch = 512, 512
	w.serve()
	h := s.leadTo(t, w.dir)

	p := NewPipe(PipeOptions{Host: h, Self: laptopID, Store: w.laptop, Clock: patient()})
	defer p.Close()
	if err := p.Run(ctxFor(t, 2*time.Minute), w.transfer(big.set, laptopID, machineID)); err != nil {
		t.Fatalf("push: %v", err)
	}
	w.machine.checkWhole(t, big)
	if err := p.Run(ctxFor(t, 2*time.Minute), w.transfer(small.set, machineID, laptopID)); err != nil {
		t.Fatalf("pull: %v", err)
	}
	w.laptop.checkWhole(t, small)
	if got := readFile(t, s.dir, "docker-ran"); got != "exec -i lunafold-machine lunafold runner data-pipe\n" {
		t.Errorf("docker ran %q", got)
	}
	p.Close()

	config := filepath.Join(h.Dir, "config")
	ssh := func(args ...string) string { // what whoever has the key gets with other wishes
		cmd := exec.CommandContext(ctxFor(t, 20*time.Second), "ssh", append([]string{"-F", config}, args...)...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		out, err := cmd.CombinedOutput()
		return fmt.Sprintf("%s %v", out, err)
	}
	if got := ssh("data", "id; touch '"+s.dir+"/own-command'"); strings.Contains(got, "uid=") {
		t.Errorf("the key ran a command of its own: %s", got)
	}
	if _, err := os.Lstat(s.dir + "/own-command"); err == nil {
		t.Error("the key ran a command of its own")
	}
	if got := ssh("-tt", "-o", "LogLevel=INFO", "data"); !strings.Contains(got, "PTY allocation request failed") {
		t.Errorf("a terminal: %s", got)
	}
	if got := ssh("-o", "ExitOnForwardFailure=yes", "-R", "0:127.0.0.1:9", "data"); !strings.Contains(got, "exit status 255") {
		t.Errorf("a forwarding: %s", got)
	}
	if got := ssh("-G", "data"); strings.Count(got, "identityfile ") != 1 || !strings.Contains(got, "identityagent none") || !strings.Contains(got, "userknownhostsfile "+h.Dir+"/known_hosts") {
		t.Errorf("ssh would use more than this folder: %s", got)
	}

	// A host with another key, and a key that is not allowed any more: an error, and soon.
	for _, c := range []struct {
		name, said string
		refused    bool
		spoil      func()
	}{
		{"another host", "Host key verification failed", false, func() {
			other, _, _ := strings.Cut(aHostKey, " root@")
			if err := os.WriteFile(filepath.Join(h.Dir, "known_hosts"), []byte(machineID+" "+other+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a key that is not allowed", "Permission denied", true, func() {
			if _, err := NewHost(context.Background(), h.Dir, machineID, s.addr, []string{s.hostKey}); err != nil {
				t.Fatal(err)
			}
			s.allow(t, "")
		}},
	} {
		c.spoil()
		var said bytes.Buffer
		p := NewPipe(PipeOptions{Host: h, Self: laptopID, Store: w.laptop, Logger: slog.New(slog.NewTextHandler(&said, &slog.HandlerOptions{Level: slog.LevelDebug}))})
		start := time.Now()
		err := p.Run(ctxFor(t, time.Minute), w.transfer(big.set, laptopID, machineID))
		if took := time.Since(start); isLost(err) == c.refused || h.Refused(time.Now()) != c.refused || took > openMax || !strings.Contains(said.String(), c.said) {
			t.Errorf("%s: after %s: %v; ssh said %s", c.name, took, err, said.String())
		}
	}
}
