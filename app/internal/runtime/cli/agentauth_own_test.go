package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	ownKey      = "sk-ant-api03-FAKE-new-key-value"
	serverKey   = "sk-ant-api03-FAKE-old-key-value"
	serverToken = "sk-ant-oat01-FAKE-old-token-value"
	otherEnv    = "LUNAFOLD_ROUTER_URL=https://r.example\nLUNAFOLD_MACHINE_TOKEN=lfd_FAKE-machine\n"
)

// fakeServer is an own server as the commands find it over ssh: a home folder with install.sh's files, sh, and
// stand-ins for docker and sudo. Files in the home steer them: no-docker (the daemon refuses this user), sudo-password
// (sudo asks for one), no-compose, context (where this user's docker leads), and login-status, the exit status of
// `lunafold agent login` in the container.
type fakeServer struct {
	t         *testing.T
	home, bin string
	shell     string // the user's login shell
	argv      [][]string
	failAt    int // this ssh call (from 1) does not connect
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	s := &fakeServer{t: t, home: t.TempDir(), bin: t.TempDir(), shell: "sh"}
	for name, script := range map[string]string{
		"docker": `#!/bin/sh
echo "${BY_SUDO}docker $*" >> "$HOME/docker-calls"
[ "$1" != -H ] || shift 2
if [ "$1 $2" = "context inspect" ] && [ -e "$HOME/context" ]; then cat "$HOME/context"; exit; fi
if [ -e "$HOME/no-docker" ] && [ -z "$BY_SUDO" ]; then echo "permission denied" >&2; exit 1; fi
case "$1 $2" in
"compose version") [ ! -e "$HOME/no-compose" ] || exit 1 ;;
"inspect --format") cat "$HOME/inspect" 2> /dev/null || exit 1 ;;
"exec -it")
  cp "$HOME/.lunafold/machine.env" "$HOME/env-at-login" 2> /dev/null
  printf 'Paste code here if prompted > '
  read -r code
  echo "$code" > "$HOME/typed"
  [ ! -e "$HOME/login-status" ] || exit "$(cat "$HOME/login-status")"
  echo "Signed in to Claude on the server." ;;
esac
`,
		"sudo": `#!/bin/sh
if [ "$1" = -n ]; then
  shift
  if [ -e "$HOME/sudo-password" ]; then echo "sudo: a password is required" >&2; exit 1; fi
  BY_SUDO='sudo -n '
else BY_SUDO='sudo '; fi
export BY_SUDO
exec "$@"
`,
	} {
		if err := os.WriteFile(filepath.Join(s.bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// put writes a file below the server's home.
func (s *fakeServer) put(rel, content string) string {
	s.t.Helper()
	p := filepath.Join(s.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
	return p
}

func (s *fakeServer) read(rel string) string {
	data, _ := os.ReadFile(filepath.Join(s.home, rel))
	return string(data)
}

// install writes what install.sh does into dir ("" is .lunafold); credential are the lines of one.
func (s *fakeServer) install(dir, credential string) {
	s.t.Helper()
	if dir == "" {
		dir = ".lunafold"
	}
	s.put(dir+"/machine.env", otherEnv+credential+"LUNAFOLD_PROVIDER=own\n")
	s.put(dir+"/compose.yaml", "# Lunafold on your own Linux machine\nname: lunafold-machine\nservices:\n  lunafold-machine:\n    volumes:\n"+
		"      - lunafold-data:/data\n      - lunafold-home:/home/luna\n      - lunafold-users:/Users\n    stop_grace_period: 30s\n"+
		"volumes:\n  lunafold-data:\n    name: lunafold-data\n")
}

// ssh runs the command as sshd does: with the user's login shell, in the user's home, with nothing of this computer's
// environment.
func (s *fakeServer) ssh(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error {
	s.argv = append(s.argv, append([]string{name}, args...))
	if s.failAt == len(s.argv) {
		return exec.CommandContext(ctx, "sh", "-c", "exit 255").Run()
	}
	cmd := exec.CommandContext(ctx, s.shell, "-c", args[len(args)-1])
	cmd.Dir, cmd.Env = s.home, []string{"PATH=" + s.bin + ":/usr/bin:/bin", "HOME=" + s.home}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return cmd.Run()
}

// calls are the docker commands but the look whether docker works, and which.
func (s *fakeServer) calls() []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s.read("docker-calls")), "\n") {
		if l != "" && !strings.HasSuffix(l, " info") && !strings.HasSuffix(l, "docker info") && !strings.Contains(l, "docker context inspect ") && !strings.HasSuffix(l, "docker compose version") {
			out = append(out, l)
		}
	}
	return out
}

// D-359: no agent, no Kerberos ticket, no X11 and no forwarding of the owner's ssh configuration, and no option taken
// for a server. On the owner's terminal ssh adds no words of its own to Claude's screen.
func sshArgv(tty, dest, cmd string) []string {
	argv := []string{"ssh", tty}
	if tty == "-tt" {
		argv = append(argv, "-o", "LogLevel=ERROR")
	}
	return append(argv, "-a", "-k", "-x", "-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none", "--", dest, cmd)
}

func TestAgentAuthSetOnOwnMachine(t *testing.T) {
	notOnAPC(t, standInServer)
	r := newRig(t, false)
	s := newFakeServer(t)
	r.runInput = s.ssh
	s.install("", "CLAUDE_CODE_OAUTH_TOKEN="+serverToken+"\nLUNAFOLD_AGENT_CREDENTIAL_SET_AT=1\n")

	before := time.Now().UnixMilli()
	code, out, errOut := r.run(t, ownKey+"\n", "agent", "auth", "set", "--ssh", "sam@box.example")
	// What comes next needs no second paste of the key, and nobody is left to think that Claude was signed out (§3.1).
	const next = "The server uses the new key from its next update on. Until then it goes on as before, and Claude stays signed in there if it was.\n" +
		"To use the key now, run on the server:\ndocker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml up -d --force-recreate\n"
	if code != 0 || strings.Contains(out+errOut, "FAKE") || !strings.HasSuffix(out, next) || strings.Contains(out, "--now") {
		t.Fatalf("set: %d %q %q", code, out, errOut)
	}
	if len(s.argv) != 1 || !slices.Equal(s.argv[0], sshArgv("-T", "sam@box.example", "sh -s")) {
		t.Fatalf("ssh argv %q", s.argv)
	}
	got := s.read(".lunafold/machine.env")
	date := regexp.MustCompile(`(?m)^LUNAFOLD_AGENT_CREDENTIAL_SET_AT=(\d+)$`).FindAllStringSubmatch(got, -1)
	if !strings.Contains(got, "ANTHROPIC_API_KEY="+ownKey+"\n") || strings.Contains(got, "OAUTH") || !strings.HasPrefix(got, otherEnv) || len(date) != 1 {
		t.Fatalf("machine.env:\n%s", got)
	}
	// The date is the server's own (D-359), in whole seconds.
	if at, _ := strconv.ParseInt(date[0][1], 10, 64); at < before-1000 || at > time.Now().UnixMilli() {
		t.Fatalf("set at %d, want about %d", at, before)
	}
	if st, _ := os.Stat(filepath.Join(s.home, ".lunafold", "machine.env")); st.Mode().Perm() != 0o600 {
		t.Fatalf("machine.env mode %v", st.Mode())
	}
	if c := s.calls(); len(c) != 0 {
		t.Fatalf("docker ran without --now: %q", c)
	}

	// The key is in no here-document, which a shell can write to a file in /tmp (D-359).
	if script := ownScript("", ownKey, true); strings.Contains(script, "<<") || !strings.Contains(script, `printf '%s\n' 'ANTHROPIC_API_KEY=`+ownKey+`' `) {
		t.Fatalf("script:\n%s", script)
	}

	for _, bad := range [][]string{
		{"--ssh", "-oProxyCommand=x"},
		{"--ssh", "box;reboot"},
		{"--ssh", "box", "--app", "lf-app"},
		{"--ssh", "box", "--dir", "relative"},
		{"--ssh", "box", "--dir", "/a/../b"},
		{"--ssh", "box", "--dir", "/a b"},
		{"--app", "lf-app", "--machine", "m1", "--dir", "/x"},
	} {
		if code, _, _ := r.run(t, ownKey+"\n", append([]string{"agent", "auth", "set"}, bad...)...); code != exitUsage {
			t.Fatalf("%v: exit %d", bad, code)
		}
	}
	// What setup takes: an alias with an underscore, an IPv6 address.
	for _, dest := range []string{"gpu_box", "sam@[fe80::1%eth0]"} {
		if code, _, errOut := r.run(t, ownKey+"\n", "agent", "auth", "set", "--ssh", dest); code != 0 {
			t.Fatalf("%s: %d %q", dest, code, errOut)
		}
	}
}

// D-359, D-355: one rule for a new key, checked before anything is sent. A `claude setup-token` token is refused with
// the way that is there for it.
func TestAgentAuthSetTakesAnAPIKeyOnly(t *testing.T) {
	r := newRig(t, false)
	s := newFakeServer(t)
	r.runInput = s.ssh
	s.install("", "")
	for _, c := range []struct{ typed, says string }{
		{serverToken, "agent login claude --on"},
		{"sk-ant-oat02-FAKE-token-value-of-this-year", "agent login claude --on"},
		{"sk-ant-api03-FAKE'$(x)-key-value", "not an Anthropic API key"},
		{"sk-ant-api03-F", "not an Anthropic API key"},
		{"sk-ant-admin01-FAKE-key-value", "not an Anthropic API key"},
		{"hunter2hunter2hunter2", "not an Anthropic API key"},
	} {
		for _, to := range [][]string{{"--ssh", "box"}, {"--app", "lf-app", "--machine", "m1"}} {
			code, out, errOut := r.run(t, c.typed+"\n", append([]string{"agent", "auth", "set"}, to...)...)
			if code != exitError || !strings.Contains(errOut, c.says) || strings.Contains(out+errOut, c.typed) || strings.Contains(out+errOut, "FAKE") {
				t.Fatalf("%s: %d %q %q", c.typed, code, out, errOut)
			}
		}
	}
	if len(s.argv) != 0 {
		t.Fatalf("ssh ran: %q", s.argv)
	}
}

// machine.md §3.1, D-338: --now signs Claude out in the container, so that the server has a key or a login, and
// recreates it, with docker as this user may run it. When that needs a password nothing changes.
func TestOwnScriptRestartsWithCompose(t *testing.T) {
	notOnAPC(t, standInServer)
	const up = "docker compose --project-directory %s -f %s/compose.yaml up -d --force-recreate"
	for _, c := range []struct {
		name, files, docker, says string
	}{
		{"in the docker group", "", "docker", ""},
		{"through sudo", "no-docker", "sudo -n docker", ""},
		{"sudo needs a password", "no-docker sudo-password", "", "sudo docker compose --project-directory"},
		{"no compose", "no-compose", "", "re-run lunafold setup"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, false)
			s := newFakeServer(t)
			r.runInput = s.ssh
			s.install("srv", "ANTHROPIC_API_KEY="+serverKey+"\nLUNAFOLD_AGENT_CREDENTIAL_SET_AT=1\n")
			for _, f := range strings.Fields(c.files) {
				s.put(f, "")
			}
			dir := filepath.Join(s.home, "srv")
			old := s.read("srv/machine.env")
			code, out, errOut := r.run(t, ownKey+"\n", "agent", "auth", "set", "--ssh", "box", "--dir", dir, "--now")
			if strings.Contains(out+errOut, "FAKE") {
				t.Fatalf("a key shows: %q %q", out, errOut)
			}
			if c.docker == "" {
				if code != exitError || !strings.Contains(errOut, c.says) || s.read("srv/machine.env") != old || len(s.calls()) != 0 {
					t.Fatalf("%d %q %q, docker %q, machine.env:\n%s", code, out, errOut, s.calls(), s.read("srv/machine.env"))
				}
				return
			}
			want := []string{c.docker + " exec lunafold-machine lunafold agent logout claude",
				strings.Replace(strings.ReplaceAll(up, "%s", dir), "docker", c.docker, 1)}
			if code != 0 || !slices.Equal(s.calls(), want) {
				t.Fatalf("%d %q, docker %q, want %q", code, errOut, s.calls(), want)
			}
			if got := s.read("srv/machine.env"); !strings.Contains(got, "ANTHROPIC_API_KEY="+ownKey+"\n") || strings.Contains(got, serverKey) {
				t.Fatalf("machine.env:\n%s", got)
			}
		})
	}

	r := newRig(t, false)
	s := newFakeServer(t)
	r.runInput = s.ssh
	if code, _, errOut := r.run(t, ownKey+"\n", "agent", "auth", "set", "--ssh", "box", "--now"); code != exitError || !strings.Contains(errOut, "no machine.env") {
		t.Fatalf("no server there: %d %q", code, errOut)
	}
	s.failAt = 2
	if code, _, errOut := r.run(t, ownKey+"\n", "agent", "auth", "set", "--ssh", "box"); code != exitError || !strings.Contains(errOut, "could not connect to box over SSH") {
		t.Fatalf("no connection: %d %q", code, errOut)
	}
}
