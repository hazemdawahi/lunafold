package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Stand-ins for docker and sudo on a server. docker keeps its command line; with NO_DOCKER in its environment only sudo may
// use it, and with CONTEXT only its own socket leads to this server. The runner in the container answers as `lunafold runner
// seal-key` does: SEAL_KEY, or it SAYS why it ENDS, as an older one does. With PASSWORD sudo asks for it.
const (
	dockerOfAServer = `#!/bin/sh
echo "$*" >> "$HOME/docker-calls"
[ "$1" = context ] && { echo "${CONTEXT:-unix:///var/run/docker.sock}"; exit 0; }
[ -z "$NO_DOCKER" ] || [ -n "$BY_SUDO" ] || { echo "permission denied while trying to connect to the Docker daemon socket" >&2; exit 1; }
[ -z "$CONTEXT" ] || [ "$1 $2" = "-H unix:///var/run/docker.sock" ] || { echo "Error: No such container: lunafold-machine" >&2; exit 1; }
case "$*" in *info) exit 0 ;; esac
[ -n "$SEAL_KEY" ] || { echo "lunafold: ${SAYS:-unexpected arguments}" >&2; exit "${ENDS:-2}"; }
echo "$SEAL_KEY"
`
	sudoOfAServer = `#!/bin/sh
if [ -n "$PASSWORD" ]; then
  [ "$1" != -n ] || { echo "sudo: a password is required" >&2; exit 1; }
  printf '[sudo] password for sam: '
  read -r typed
  echo
  [ "$typed" = "$PASSWORD" ] || { echo "sudo: 1 incorrect password attempt"; exit 1; }
else
  [ "$1" = -n ] && shift || { echo "sudo would ask for a password" >&2; exit 1; }
fi
BY_SUDO=1 exec "$@"
`
)

// aServer runs what ssh gets on a server with those stand-ins, and returns the server's home and ssh's command lines.
func aServer(t *testing.T, r *rig, login string, env ...string) (home string, calls *[]string) {
	t.Helper()
	home, calls = t.TempDir(), new([]string)
	for name, text := range map[string]string{"docker": dockerOfAServer, "sudo": sudoOfAServer} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.runInput = func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error {
		*calls = append(*calls, strings.Join(append([]string{name}, args...), " "))
		_, _ = io.WriteString(stdout, login)
		cmd := exec.CommandContext(ctx, "sh", "-c", args[len(args)-1])
		cmd.Env = append([]string{"PATH=" + home + ":/usr/bin:/bin", "HOME=" + home}, env...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
		return cmd.Run()
	}
	return home, calls
}

// values.md §3.3, §7: the server names its key over the owner's own ssh, the hub says which machine has it, and this
// computer keeps the pin.
func TestValuesTrust(t *testing.T) {
	_, key, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	_, another, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args   []string
		login  string // what the server's login prints before
		server []string
		exec   string // the container that was asked
		says   string // in the error; "": trusted
	}{
		"as it should be":                {server: []string{"SEAL_KEY=" + key}, exec: "lunafold-machine"},
		"a login that talks":             {login: "Welcome to Ubuntu\n" + key + "x\n", server: []string{"SEAL_KEY=" + key}, exec: "lunafold-machine"},
		"a user who needs sudo":          {server: []string{"SEAL_KEY=" + key, "NO_DOCKER=1"}, exec: "lunafold-machine"},
		"docker leads elsewhere":         {server: []string{"SEAL_KEY=" + key, "CONTEXT=ssh://me@other"}, exec: "lunafold-machine"},
		"sudo wants a password":          {server: []string{"SEAL_KEY=" + key, "NO_DOCKER=1", "PASSWORD=open"}, says: "asks for a password"},
		"another name of the container":  {args: []string{"--name", "gpu_box-1.2"}, server: []string{"SEAL_KEY=" + key}, exec: "gpu_box-1.2"},
		"a key that no machine here has": {server: []string{"SEAL_KEY=" + another}, exec: "lunafold-machine", says: "no machine with this server's key"},
		"an answer that is no key":       {server: []string{"SEAL_KEY=hello"}, exec: "lunafold-machine", says: "did not say which key"},
		"an older Lunafold there":        {exec: "lunafold-machine", says: "is older"},
		"a runner without a key":         {server: []string{"ENDS=1", "SAYS=no seal key yet"}, exec: "lunafold-machine", says: "no seal key yet"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			machine := contract.Device{DeviceID: "dev_box", Kind: contract.DeviceMachine, Name: "gpu-box", Agents: []contract.AgentAuthStatus{}, SealKey: key}
			r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{machine}})
			})
			home, calls := aServer(t, r, tc.login, tc.server...)
			code, out, errOut := r.run(t, "", append([]string{"values", "trust", "--ssh", "sam@box.example"}, tc.args...)...)

			// The server gets nothing of the owner's, as with every other command that goes there (D-359).
			if want := strings.Join(sshArgv("-T", "sam@box.example", "sh -s"), " "); len(*calls) != 1 || (*calls)[0] != want {
				t.Fatalf("ran %q", *calls)
			}
			if asked, _ := os.ReadFile(filepath.Join(home, "docker-calls")); tc.exec != "" && !strings.HasSuffix(string(asked), "exec "+tc.exec+" lunafold runner seal-key\n") {
				t.Errorf("docker ran %q", asked)
			}
			pins, err := os.ReadFile(filepath.Join(r.home, ".lunafold", "seal-keys.json"))
			if tc.says != "" {
				if code != exitError || !strings.Contains(errOut, tc.says) || !os.IsNotExist(err) {
					t.Fatalf("exit %d, %q, pins %s", code, errOut, pins)
				}
				return
			}
			if code != 0 || !strings.Contains(out, "gpu-box") || !strings.Contains(string(pins), key) {
				t.Fatalf("exit %d, %q %q, pins %s", code, out, errOut, pins)
			}
		})
	}
}

// Where sudo asks for a password there, it asks on the owner's terminal: `npx lunafold add` takes such a server too
// (machine.md §6.7), and doctor names this command for it.
func TestValuesTrustAsksForThePassword(t *testing.T) {
	_, key, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, typed := range []string{"open", "wrong"} {
		r := newRig(t, true)
		machine := contract.Device{DeviceID: "dev_box", Kind: contract.DeviceMachine, Name: "gpu-box", Agents: []contract.AgentAuthStatus{}, SealKey: key}
		r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{machine}})
		})
		_, calls := aServer(t, r, "", "SEAL_KEY="+key, "NO_DOCKER=1", "PASSWORD=open", "CONTEXT=ssh://me@other")
		e, out, errOut := r.env(typed+"\n", "values", "trust", "--ssh", "sam@box.example")
		e.Interactive = true
		code := Run(t.Context(), e)

		want := strings.Join(sshArgv("-tt", "sam@box.example", "sudo docker -H unix:///var/run/docker.sock exec lunafold-machine lunafold runner seal-key"), " ")
		if len(*calls) != 2 || (*calls)[1] != want {
			t.Fatalf("ran %q, want %q", *calls, want)
		}
		if !strings.Contains(out.String(), "[sudo] password for sam: ") {
			t.Errorf("the question does not show: %q", out)
		}
		pins, _ := os.ReadFile(filepath.Join(r.home, ".lunafold", "seal-keys.json"))
		if good := typed == "open"; (code == 0) != good || strings.Contains(string(pins), key) != good || strings.Contains(out.String(), "knows its key now") != good {
			t.Errorf("typed %s: exit %d, %q %q, pins %s", typed, code, out, errOut, pins)
		}
	}
}

func TestValuesTrustUsage(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--ssh"},
		{"--ssh", "-oProxyCommand=x"},
		{"--ssh", "box; reboot"},
		{"--ssh", "box", "more"},
		{"--ssh", "box", "--yes"},
		{"--ssh", "box", "--name", "a b"},
		{"--ssh", "box", "--name", "-it"},
		{"--ssh", "box", "--name", "$(reboot)"},
	} {
		r := newRig(t, true)
		_, calls := aServer(t, r, "")
		if code, _, errOut := r.run(t, "", append([]string{"values", "trust"}, args...)...); code != exitUsage || len(*calls) != 0 {
			t.Errorf("%q: exit %d, %q, ran %q", args, code, errOut, *calls)
		}
	}
}

// values.md §7: on a machine, the public half of its key, and exit 1 while there is none. It never makes one: only the
// runner does, and it tells the hub.
func TestRunnerSealKey(t *testing.T) {
	notOnAPC(t, runsOnAServer)
	r := newRig(t, false)
	data := t.TempDir()
	ask := func() (int, string, string) {
		e, out, errOut := r.env("", "runner", "seal-key")
		e.Environ = append(e.Environ, "LUNAFOLD_DATA="+data)
		return Run(context.Background(), e), out.String(), errOut.String()
	}
	if code, out, errOut := ask(); code != exitError || out != "" || !strings.Contains(errOut, "no seal key yet") {
		t.Fatalf("no key: %d %q %q", code, out, errOut)
	}
	private, public, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(data, "state", "values")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte(private), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := ask(); code != 0 || out != public+"\n" || errOut != "" {
		t.Fatalf("a key: %d %q %q", code, out, errOut)
	}
}
