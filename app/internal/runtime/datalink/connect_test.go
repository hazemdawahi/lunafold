//go:build darwin || linux

package datalink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
)

// The way from end to end with the real ssh and an sshd of the test's own on 127.0.0.1, whose sessions get a home of the
// test. Its `docker` is a stand-in, which leads to a runner in this process. Every ssh here has -F, so the owner's ~/.ssh is
// never read.

const (
	laptopID  = "dev_01jzx5k8q2w3e4r5t6y7v8b9n0"
	machineID = "dev_01jzx5k8q2w3e4r5t6y7v8b9m0"
	newerID   = "dev_01jzx5k8q2w3e4r5t6y7v8b9m1"
	otherLine = "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQDother= somebody@else"

	relayEnv = "LUNAFOLD_TEST_DATALINK_RELAY" // this binary is the relay in the container, for the runner in this folder
)

func TestMain(m *testing.M) {
	if dir := os.Getenv(relayEnv); dir != "" {
		if err := datapipe.Relay(context.Background(), dir, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func write(t *testing.T, path, text string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), perm); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// server is a host with an SSH server, somebody's keys, and a machine in a container.
type server struct {
	dir  string // home/, root/, bin/, the owner's config, and what the stand-ins say and read
	keys string // the authorized_keys
	was  string // and what was in it
	// after is called with what each script answered, and can change that.
	after func(args []string, out []byte, err error) ([]byte, error)
	ran   [][]string
}

// Run is the owner's own session.
func (s *server) Run(ctx context.Context, script string, args []string, stdin []byte) ([]byte, error) {
	s.ran = append(s.ran, args)
	command := "sh -s --"
	for _, a := range args {
		command += " '" + a + "'"
	}
	cmd := exec.CommandContext(ctx, "ssh", "-F", s.dir+"/config", "box", command)
	cmd.Stdin = strings.NewReader(script + string(stdin))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.Output()
	if s.after != nil {
		return s.after(args, out, err)
	}
	return out, err
}

func (s *server) Address(ctx context.Context) (Address, error) {
	out, err := exec.CommandContext(ctx, "ssh", "-G", "-F", s.dir+"/config", "box").Output()
	return SSHAddress(string(out)), err
}

func (s *server) options(t *testing.T) Options {
	return Options{Host: s, Script: read(t, "../../../../deploy/data-key.sh"), Dir: t.TempDir() + "/secrets/data", LaptopID: laptopID, MachineID: machineID, Container: "lunafold-machine"}
}

// docker sets what the stand-in for docker does with `exec` once the arguments are right.
func (s *server) docker(t *testing.T, exec string) {
	t.Helper()
	write(t, s.dir+"/bin/docker", `#!/bin/sh
case "$*" in
  info) [ ! -e '`+s.dir+`/no-docker' ] || { echo 'permission denied while trying to connect' >&2; exit 1; } ;;
  'container inspect --format {{.State.Running}} lunafold-machine') cat '`+s.dir+`/running' ;;
  'exec -i lunafold-machine lunafold runner data-pipe') `+exec+` ;;
  *) echo "docker was told $*" >&2; exit 1 ;;
esac
`, 0o755)
}

func newServer(t *testing.T) *server {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range []string{"/usr/sbin/sshd", "ssh", "ssh-keygen"} {
		if _, err := exec.LookPath(need); err != nil {
			t.Skip("needs ", need)
		}
	}
	s := &server{dir: t.TempDir()}
	s.keys = s.dir + "/home/.ssh/authorized_keys"
	for _, d := range []string{"/home/.ssh", "/root/etc/ssh", "/bin"} {
		if err := os.MkdirAll(s.dir+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"/root/etc/ssh/ssh_host_ed25519_key", "/owner"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", s.dir+key).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v %s", err, out)
		}
	}
	s.was = otherLine + "\n" + read(t, s.dir+"/owner.pub")
	write(t, s.keys, s.was, 0o600)
	write(t, s.dir+"/running", "true\n", 0o600)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.docker(t, relayEnv+"='"+s.dir+"' exec '"+self+"'")
	write(t, s.dir+"/bin/sudo", "#!/bin/sh\nexit 1\n", 0o755)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	// ZDOTDIR: a Mac's shell would read this user's own files for the command that sshd starts with it.
	write(t, s.dir+"/sshd_config", fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
HostKey %[2]s/root/etc/ssh/ssh_host_ed25519_key
AuthorizedKeysFile %[2]s/home/.ssh/authorized_keys
PidFile none
StrictModes no
UsePAM no
PasswordAuthentication no
KbdInteractiveAuthentication no
SetEnv PATH=%[2]s/bin:/usr/bin:/bin:/usr/sbin:/sbin HOME=%[2]s/home ZDOTDIR=%[2]s LUNAFOLD_TEST_ROOT=%[2]s/root
`, port, s.dir), 0o600)
	write(t, s.dir+"/config", fmt.Sprintf(`Host box
  HostName 127.0.0.1
  Port %d
  User %s
  IdentityFile %[3]s/owner
  IdentitiesOnly yes
  IdentityAgent none
  UserKnownHostsFile %[3]s/known
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking accept-new
  BatchMode yes
  LogLevel ERROR
`, port, me.Username, s.dir), 0o600)
	if out, err := exec.Command("/usr/sbin/sshd", "-t", "-f", s.dir+"/sshd_config").CombinedOutput(); err != nil {
		t.Skipf("this sshd does not run for this user: %s", out)
	}
	cmd := exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", s.dir+"/sshd_config")
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("sshd said:\n%s", said.String())
		}
	})
	for limit := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if nc, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			nc.Close()
			return s
		}
		if time.Now().After(limit) {
			t.Fatal("sshd did not start")
		}
	}
}

// serve is the runner of the machine, which knows no transfer yet.
func (s *server) serve(t *testing.T) {
	t.Helper()
	l, err := datapipe.Listen(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runner := datapipe.Server{Self: machineID, Transfer: func(string) (contract.DataTransfer, bool) { return contract.DataTransfer{}, false }}
		_ = runner.Serve(ctx, l)
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func names(t *testing.T, dir string) (all []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range entries {
		all = append(all, e.Name())
	}
	return all
}

func within(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func TestConnect(t *testing.T) {
	s := newServer(t)
	s.serve(t)
	o := s.options(t)
	form := regexp.MustCompile(`^restrict,command="docker exec -i lunafold-machine lunafold runner data-pipe" ssh-ed25519 (AAAA\S+) lunafold-data:` + laptopID + "\n$")
	works := func(id string) (key string) {
		t.Helper()
		added, ok := strings.CutPrefix(read(t, s.keys), s.was)
		m := form.FindStringSubmatch(added)
		if !ok || m == nil {
			t.Fatalf("authorized_keys has\n%s", read(t, s.keys))
		}
		if got := names(t, o.Dir); !slices.Equal(got, []string{id}) {
			t.Errorf("the folder has %q", got)
		}
		if got := names(t, filepath.Join(o.Dir, id)); !slices.Equal(got, []string{"config", "key", "key.pub", "known_hosts"}) {
			t.Errorf("the machine's folder has %q", got)
		}
		if links, err := Links(o.Dir); err != nil || !slices.Equal(links, []contract.DataReach{{DeviceID: id}}) {
			t.Errorf("Links: %v, %v", links, err)
		}
		if err := tryOnce(within(t, time.Minute), datapipe.Host{Dir: filepath.Join(o.Dir, id)}, laptopID, id); err != nil {
			t.Errorf("the way under its last name: %v", err)
		}
		return m[1]
	}

	reach, err := Connect(within(t, 2*time.Minute), o)
	if err != nil || reach != (contract.DataReach{DeviceID: machineID}) {
		t.Fatalf("Connect: %+v, %v", reach, err)
	}
	first := works(machineID)
	if _, err := Connect(within(t, 2*time.Minute), o); err != nil {
		t.Fatalf("again: %v", err)
	}
	if again := works(machineID); again == first {
		t.Error("the second add kept the old key")
	}

	// The server is added anew and is another device now: the old way ends with the new one.
	newer := o
	newer.MachineID = newerID
	if _, err := Connect(within(t, 2*time.Minute), newer); err != nil {
		t.Fatalf("made anew: %v", err)
	}
	works(newerID)
	if err := Disconnect(within(t, time.Minute), o); err != nil {
		t.Errorf("Disconnect the old one: %v", err)
	}
	works(newerID)

	if err := Disconnect(within(t, time.Minute), newer); err != nil {
		t.Errorf("Disconnect: %v", err)
	}
	if got := read(t, s.keys); got != s.was {
		t.Errorf("authorized_keys has\n%s", got)
	}
	if got := names(t, o.Dir); len(got) != 0 {
		t.Errorf("left: %q", got)
	}
}

// A host that does not answer keeps a line that opens nothing: this computer's folder goes in any case.
func TestDisconnectWithoutTheHost(t *testing.T) {
	for _, reached := range []bool{true, false} {
		s := &server{dir: t.TempDir()}
		o := s.options(t)
		for _, name := range []string{machineID, "new-" + machineID, newerID} {
			write(t, filepath.Join(o.Dir, name, "key"), "a key", 0o600)
		}
		o.Host = nil
		if reached {
			write(t, s.dir+"/config", "Host box\n  HostName 127.0.0.1\n  Port 1\n  BatchMode yes\n  UserKnownHostsFile /dev/null\n  IdentityFile /dev/null\n  IdentityAgent none\n", 0o600)
			o.Host = s
		}
		err := Disconnect(within(t, time.Minute), o)
		var no *NoPath
		if reached && (!errors.As(err, &no) || no.Reason != "session") || !reached && err != nil {
			t.Errorf("Disconnect: %v", err)
		}
		if got := names(t, o.Dir); !slices.Equal(got, []string{newerID}) {
			t.Errorf("left: %q", got)
		}
	}
}

// Whatever is in the way: one word, and neither side keeps anything.
func TestConnectLeavesNothing(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		spoil        func(t *testing.T, s *server, o *Options, stop context.CancelFunc)
		scripts      string // what ran on the host
	}{
		{"through another host", "jump", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			write(t, s.dir+"/config", read(t, s.dir+"/config")+"  ProxyJump bastion\n", 0o600)
		}, ""},
		{"through a program", "jump", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			write(t, s.dir+"/config", read(t, s.dir+"/config")+"  ProxyCommand nc %h %p\n", 0o600)
		}, ""},
		{"docker only with a password", "denied", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			write(t, s.dir+"/no-docker", "", 0o600)
		}, "look"},
		{"a container that is stopped", "container", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			write(t, s.dir+"/running", "false\n", 0o600)
		}, "look"},
		{"a home that others may write to", "home", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			if err := os.Chmod(s.dir+"/home", 0o777); err != nil {
				t.Fatal(err)
			}
		}, "look add"},
		{"no session", "session", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			s.after = func([]string, []byte, error) ([]byte, error) { return nil, errors.New("exit status 255") }
		}, "look"},
		{"an answer to the add that was lost", "session", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			s.after = func(args []string, out []byte, err error) ([]byte, error) {
				if args[0] == "add" {
					return nil, errors.New("exit status 255")
				}
				return out, err
			}
		}, "look add remove"},
		{"no host key", "address", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			os.Remove(s.dir + "/root/etc/ssh/ssh_host_ed25519_key.pub")
		}, "look"},
		{"another server behind the address", "unreached", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			write(t, s.dir+"/root/etc/ssh/ssh_host_ed25519_key.pub", read(t, s.dir+"/owner.pub"), 0o600)
		}, "look add remove"},
		{"a runner that does not serve the pipe", "unreached", func(*testing.T, *server, *Options, context.CancelFunc) {}, "look add remove"},
		{"a host that greets", "unreached", func(t *testing.T, s *server, _ *Options, _ context.CancelFunc) {
			s.docker(t, "echo 'Welcome to Ubuntu'; cat")
		}, "look add remove"},
		{"an owner who stops the add", "unreached", func(t *testing.T, s *server, _ *Options, stop context.CancelFunc) {
			s.docker(t, "touch '"+s.dir+"/tried'; exec sleep 60")
			go func() {
				for range 3000 {
					if _, err := os.Stat(s.dir + "/tried"); err == nil {
						break
					}
					time.Sleep(20 * time.Millisecond)
				}
				stop()
			}()
		}, "look add remove"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newServer(t)
			o := s.options(t)
			ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
			defer stop()
			c.spoil(t, s, &o, stop)
			_, err := Connect(ctx, o)
			var no *NoPath
			if !errors.As(err, &no) || no.Reason != c.reason {
				t.Errorf("%v, want %s", err, c.reason)
			}
			var scripts []string
			for _, args := range s.ran {
				scripts = append(scripts, args[0])
			}
			if got := strings.Join(scripts, " "); got != c.scripts {
				t.Errorf("ran %q on the host, want %q", got, c.scripts)
			}
			if got := read(t, s.keys); got != s.was {
				t.Errorf("authorized_keys has\n%s", got)
			}
			if got := names(t, o.Dir); len(got) != 0 {
				t.Errorf("left: %q", got)
			}
		})
	}
}

// What a host answers goes into no error and no file but its own.
func TestConnectWithWordsOfTheHost(t *testing.T) {
	const evil = "$(id)\x1b[2J"
	for script, answer := range map[string]string{"look": "docker=" + evil + "\noutcome=ok\n", "add": "outcome=" + evil + "\n"} {
		s := newServer(t)
		s.after = func(args []string, out []byte, err error) ([]byte, error) {
			if args[0] == script {
				return []byte(answer), nil
			}
			return out, err
		}
		_, err := Connect(within(t, 2*time.Minute), s.options(t))
		var no *NoPath
		if !errors.As(err, &no) || no.Reason != "session" || strings.Contains(err.Error(), "id") || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%s: %q", script, err)
		}
	}
}

// The host says that a line went. The folder with that key goes too when it is of this host, whatever its address was, and stays when
// it is of another one: anybody can know the public key.
func TestConnectForgetsOnlyThisHost(t *testing.T) {
	s := newServer(t)
	s.serve(t)
	o := s.options(t)
	const ofThis, ofAnother = "dev_01jzx5k8q2w3e4r5t6y7v8b9n1", "dev_01jzx5k8q2w3e4r5t6y7v8b9n2"
	key := func(id string) string { return "AAAAC3NzaC1lZDI1NTE5AAAAI" + strings.Repeat(id[len(id)-1:], 43) }
	host := strings.Fields(read(t, s.dir+"/root/etc/ssh/ssh_host_ed25519_key.pub"))
	for id, known := range map[string]string{ofThis: host[0] + " " + host[1], ofAnother: host[0] + " " + key(ofAnother)} {
		folder := filepath.Join(o.Dir, id)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(folder, configFile), "Host data\n  HostName other.example.com\n  Port 22\n  User luna\n  HostKeyAlias "+id+"\n", 0o600)
		write(t, filepath.Join(folder, publicFile), "ssh-ed25519 "+key(id)+" lunafold-data\n", 0o600)
		write(t, filepath.Join(folder, knownFile), id+" "+known+"\n", 0o600)
	}
	s.after = func(args []string, out []byte, err error) ([]byte, error) {
		if args[0] == "add" {
			out = append([]byte("replaced="+key(ofThis)+"\nreplaced="+key(ofAnother)+"\n"), out...)
		}
		return out, err
	}
	if _, err := Connect(within(t, 2*time.Minute), o); err != nil {
		t.Fatal(err)
	}
	if got := names(t, o.Dir); !slices.Equal(got, []string{machineID, ofAnother}) && !slices.Equal(got, []string{ofAnother, machineID}) {
		t.Errorf("the folder has %q", got)
	}
}

// A way that works stays when the new one of its machine does not even begin.
func TestConnectKeepsWhatWorks(t *testing.T) {
	s := newServer(t)
	s.serve(t)
	o := s.options(t)
	if _, err := Connect(within(t, 2*time.Minute), o); err != nil {
		t.Fatal(err)
	}
	before := read(t, s.keys)
	write(t, s.dir+"/running", "false\n", 0o600)
	var no *NoPath
	if _, err := Connect(within(t, 2*time.Minute), o); !errors.As(err, &no) || no.Reason != "container" {
		t.Errorf("a stopped container: %v", err)
	}
	if err := tryOnce(within(t, time.Minute), datapipe.Host{Dir: filepath.Join(o.Dir, machineID)}, laptopID, machineID); err != nil || read(t, s.keys) != before {
		t.Errorf("the old way: %v", err)
	}
}
