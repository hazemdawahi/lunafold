//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
)

const dataServerID = "dev_01jzx5k8q2w3e4r5t6y7v8b9m0"

// dataServer is a server beside a rig: its authorized_keys, its runner, and what ssh was told. The owner's ssh runs its
// scripts in the server's home. Lunafold's own, which has the key, comes to the runner and nowhere else.
type dataServer struct {
	*rig
	home, keys, was string
	mu              sync.Mutex // an uninstall reaches all servers at once
	calls           []string
	away            bool   // nobody reaches it
	way             string // what ssh -G adds to its answer
	script          string
}

func newDataServer(t *testing.T, capabilities ...contract.Capability) *dataServer {
	t.Helper()
	s := &dataServer{rig: newRig(t, true), home: t.TempDir()}
	s.keys, s.was = filepath.Join(s.home, ".ssh", "authorized_keys"), "ssh-ed25519 AAAAsomebody sam@home\n"
	script, err := os.ReadFile("../../../../deploy/data-key.sh")
	if err != nil {
		t.Fatal(err)
	}
	s.script = string(script)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for path, text := range map[string]string{
		s.keys: s.was,
		filepath.Join(s.home, "etc/ssh/ssh_host_ed25519_key.pub"): "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + strings.Repeat("h", 43) + " root@box\n",
		filepath.Join(s.home, "docker"):                           "#!/bin/sh\n[ \"$1\" = info ] || echo true\n",
		filepath.Join(bin, "ssh"):                                 "#!/bin/sh\n[ \"$1 $3\" = '-F data' ] || exit 255\n" + asCLI + "=1 LUNAFOLD_DATA='" + s.rig.home + "' exec '" + self + "' runner data-pipe\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, program := range []string{filepath.Join(s.home, "docker"), filepath.Join(bin, "ssh")} {
		if err := os.Chmod(program, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin:/usr/sbin:/sbin")

	s.command = func(_ context.Context, name string, args ...string) (string, error) {
		s.calls = append(s.calls, strings.Join(append([]string{name}, args...), " "))
		return "hostname 203.0.113.7\nuser sam\nport 22\n" + s.way, nil
	}
	s.runInput = func(ctx context.Context, stdin io.Reader, stdout, _ io.Writer, name string, args ...string) error {
		s.mu.Lock()
		s.calls = append(s.calls, strings.Join(append([]string{name}, args...), " "))
		s.mu.Unlock()
		if s.away {
			return errors.New("no route to host")
		}
		if slices.Contains(args, "exit") {
			return nil
		}
		cmd := exec.CommandContext(ctx, "sh", "-c", args[len(args)-1])
		cmd.Env = []string{"PATH=" + s.home + ":/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + s.home, "LUNAFOLD_TEST_ROOT=" + s.home}
		cmd.Stdin, cmd.Stdout = stdin, stdout
		return cmd.Run()
	}
	server := map[string]any{"deviceId": dataServerID, "kind": "machine", "revokedAt": nil, "capabilities": capabilities}
	s.router.Handle("GET /v1/status", addAnswer(200, map[string]any{"devices": []any{server}}))
	return s
}

func (s *dataServer) serve(t *testing.T) {
	t.Helper()
	l, err := datapipe.Listen(filepath.Join(s.rig.home, "state"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&datapipe.Server{Self: dataServerID, Transfer: func(string) (contract.DataTransfer, bool) { return contract.DataTransfer{}, false }}).Serve(ctx, l)
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func (s *dataServer) says(t *testing.T, want string, args ...string) {
	t.Helper()
	code, out, errOut := s.run(t, s.script, append([]string{"data-link"}, args...)...)
	if code != exitOK || strings.TrimSpace(out) != want {
		t.Errorf("data-link %s: %d, %s%s, want %s", args[0], code, out, errOut, want)
	}
}

func (s *dataServer) lines(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(s.keys)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var toDataServer = []string{"--ssh", "sam@box", "--machine", dataServerID}

// While the way for big files is asleep no key is made and no server is asked. What an earlier program put there can still go.
func TestDataLinkAsleep(t *testing.T) {
	s := newDataServer(t, contract.CapabilityData)
	s.serve(t)
	s.says(t, `{"ok":true}`, append([]string{"connect"}, toDataServer...)...)
	with, asked := s.lines(t), len(s.calls)
	e, out, _ := s.env(s.script, append([]string{"data-link", "connect"}, toDataServer...)...)
	e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
	if code := Run(t.Context(), e); code != exitOK || strings.TrimSpace(out.String()) != `{"ok":false,"reason":"asleep"}` {
		t.Errorf("connect says %d %s", code, out)
	}
	if s.lines(t) != with || len(s.calls) != asked {
		t.Errorf("it changed something: %q", s.calls[asked:])
	}
	s.says(t, `{"left":[]}`, append([]string{"disconnect"}, toDataServer...)...)
	if got := s.lines(t); got != s.was {
		t.Errorf("the key of before is still there:\n%s", got)
	}
}

// The key goes there once, a second run leaves it, and the end takes it away with the folder of this computer.
func TestDataLink(t *testing.T) {
	s := newDataServer(t, contract.CapabilityData)
	s.serve(t)
	connect := append([]string{"connect"}, toDataServer...)
	s.says(t, `{"ok":true}`, connect...)
	line := s.lines(t)
	if !strings.HasPrefix(line, s.was+`restrict,command="docker exec -i lunafold-machine lunafold runner data-pipe" ssh-ed25519 `) {
		t.Errorf("authorized_keys has\n%s", line)
	}
	if first, last := s.calls[0], s.calls[len(s.calls)-1]; first != "ssh -G -- sam@box" || !strings.HasPrefix(last, "ssh -O exit ") {
		t.Errorf("ssh began with %q and ended with %q", first, last)
	}
	for _, c := range s.calls[1 : len(s.calls)-1] {
		if !strings.Contains(c, "ControlMaster=auto") || !strings.Contains(c, "ControlPersist=90 ") {
			t.Errorf("a call with a connection of its own: %q", c)
		}
	}

	s.calls = nil
	s.says(t, `{"ok":true}`, connect...)
	if len(s.calls) != 0 || s.lines(t) != line {
		t.Errorf("a way that works was made again: %q", s.calls)
	}

	s.says(t, `{"left":[]}`, append([]string{"disconnect"}, toDataServer...)...)
	if got := s.lines(t); got != s.was {
		t.Errorf("authorized_keys has\n%s", got)
	}
	if len(s.calls) != 1 || !strings.Contains(s.calls[0], "BatchMode=yes") {
		t.Errorf("an uninstall can ask: %q", s.calls)
	}
	s.says(t, `{"left":[]}`, "disconnect")
}

// A server that nobody reaches keeps a line that opens nothing. It is named, with the address of the folder where setup has
// no other.
func TestDataLinkOfAServerThatIsAway(t *testing.T) {
	for host, args := range map[string][]string{"sam@box": toDataServer, "ssh://sam@203.0.113.7:22": nil} {
		s := newDataServer(t, contract.CapabilityData)
		s.serve(t)
		s.says(t, `{"ok":true}`, append([]string{"connect"}, toDataServer...)...)
		s.away = true
		cfg, err := (&Env{Home: s.rig.home}).loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		s.says(t, `{"left":[{"host":"`+host+`","line":"lunafold-data:`+cfg.DeviceID+`"}]}`, append([]string{"disconnect"}, args...)...)
		if entries, err := os.ReadDir(filepath.Join(s.rig.home, ".lunafold", "secrets", "data")); err != nil || len(entries) != 0 {
			t.Errorf("the key is still here: %v, %v", entries, err)
		}
	}
}

// Each of several servers is reached at the address that the owner gave it, in one call.
func TestDataLinkOfSeveralServers(t *testing.T) {
	s := newDataServer(t, contract.CapabilityData)
	s.serve(t)
	s.says(t, `{"ok":true}`, append([]string{"connect"}, toDataServer...)...)
	const other = "dev_01jzx5k8q2w3e4r5t6y7v8b9m1"
	dir := filepath.Join(s.rig.home, ".lunafold", "secrets", "data")
	if err := os.CopyFS(filepath.Join(dir, other), os.DirFS(filepath.Join(dir, dataServerID))); err != nil {
		t.Fatal(err)
	}
	s.away = true
	cfg, err := (&Env{Home: s.rig.home}).loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	line := `"line":"lunafold-data:` + cfg.DeviceID + `"}`
	s.says(t, `{"left":[{"host":"sam@box",`+line+`,{"host":"ubuntu@10.0.0.7",`+line+`]}`,
		append(append([]string{"disconnect"}, toDataServer...), "--ssh", "ubuntu@10.0.0.7", "--machine", other)...)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("a key is still here: %v, %v", entries, err)
	}
}

// Without a way nothing stays there, and one word says why.
func TestDataLinkWithoutAWay(t *testing.T) {
	connect := append([]string{"connect"}, toDataServer...)
	older := newDataServer(t, contract.CapabilityPorts)
	older.says(t, `{"ok":false,"reason":"older"}`, connect...)
	if len(older.calls) != 0 {
		t.Errorf("a server from before was touched: %q", older.calls)
	}
	jump := newDataServer(t, contract.CapabilityData)
	jump.way = "proxyjump bastion\n"
	jump.says(t, `{"ok":false,"reason":"jump"}`, connect...)
	mute := newDataServer(t, contract.CapabilityData)
	mute.says(t, `{"ok":false,"reason":"unreached"}`, connect...)
	for _, s := range []*dataServer{older, jump, mute} {
		if got := s.lines(t); got != s.was {
			t.Errorf("authorized_keys has\n%s", got)
		}
	}
}

func TestDataLinkUsage(t *testing.T) {
	r := newRig(t, true)
	for _, args := range [][]string{{}, {"connect"}, {"connect", "--ssh", "box"}, {"connect", "--ssh", "-oProxyCommand=id", "--machine", dataServerID},
		{"connect", "--ssh", "box", "--machine", "../x"}, {"disconnect", "--ssh", "box"}, {"look"},
		append(append([]string{"connect"}, toDataServer...), toDataServer...), {"connect", "disconnect"}} {
		if code, out, _ := r.run(t, "", append([]string{"data-link"}, args...)...); code != exitUsage || out != "" {
			t.Errorf("data-link %q: %d, %q", args, code, out)
		}
	}
	if _, _, usage := r.run(t, "", "help", "--all"); strings.Contains(usage, "data-link") {
		t.Error("the usage text names data-link")
	}
}
