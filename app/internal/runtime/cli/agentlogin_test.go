package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

const lookCmd = "sh -s"

func loginCmd(docker, as string) string {
	return docker + " exec -it lunafold-machine lunafold agent login claude --as '" + as + "'"
}

// machine.md §6, D-355: a sign-in from a computer looks at the server, opens Claude's sign-in in the container on the
// owner's terminal, and takes the old credential out of machine.env only once that worked. It never recreates or stops
// the container, since that would end what runs in it, and shows no value of machine.env.
func TestAgentLoginOnAServer(t *testing.T) {
	notOnAPC(t, standInServer)
	token := "CLAUDE_CODE_OAUTH_TOKEN=" + serverToken + "\nLUNAFOLD_AGENT_CREDENTIAL_SET_AT=1\n"
	key := "ANTHROPIC_API_KEY=" + serverKey + "\nLUNAFOLD_AGENT_CREDENTIAL_SET_AT=1\n"
	// The way on names what also works where no update is to be had yet: an API key.
	const update = "lunafold: Lunafold on box is older than this command. Run npx lunafold init on this computer to update it, then run this again. " +
		"Or give the server an API key: lunafold agent auth set --ssh sam@box --now\n"
	for _, c := range []struct {
		name, credential, files, status string
		code                            int
		docker                          string // how docker ran, "" when no sign-in opened
		gone                            bool   // the credential left machine.env
		says                            string
	}{
		{name: "a fresh server", docker: "docker"},
		{name: "an old token", credential: token, docker: "docker", gone: true,
			says: "box no longer uses its old Claude token, which still works until you revoke it in your settings on claude.ai."},
		{name: "an API key", credential: key, docker: "docker", gone: true,
			says: "box no longer uses its old API key, which still works until you delete it in Anthropic's Console."},
		{name: "a sign-in that was left", credential: token, status: "1", code: exitError, docker: "docker"},
		{name: "an older Lunafold", credential: token, status: "2", code: exitError, docker: "docker", says: update},
		{name: "a key in use", credential: key, status: "3", docker: "docker",
			says: "To use your Claude plan instead, run lunafold agent login claude --on sam@box\n"},
		{name: "no volumes for the homes", credential: token, files: "no-volumes", code: exitError, says: update},
		{name: "through sudo", credential: token, files: "no-docker", docker: "sudo -n docker", gone: true},
		{name: "sudo asks for a password", credential: token, files: "no-docker sudo-password", docker: "sudo docker", gone: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, false)
			s := newFakeServer(t)
			r.runInput = s.ssh
			s.install("", c.credential)
			if c.files == "no-volumes" {
				s.put(".lunafold/compose.yaml", "name: lunafold-machine\nservices:\n  lunafold-machine:\n    volumes:\n      - lunafold-data:/data\n")
			} else {
				for _, f := range strings.Fields(c.files) {
					s.put(f, "")
				}
			}
			if c.status != "" {
				s.put("login-status", c.status)
			}
			before := s.read(".lunafold/machine.env")
			code, out, errOut := r.run(t, "fake-code\n", "agent", "login", "claude", "--on", "sam@box")
			if code != c.code || !strings.Contains(out+errOut, c.says) || strings.Contains(out+errOut, "FAKE") {
				t.Fatalf("%d %q %q", code, out, errOut)
			}
			want := [][]string{sshArgv("-T", "sam@box", lookCmd)}
			var docker []string
			if c.docker != "" {
				want = append(want, sshArgv("-tt", "sam@box", loginCmd(c.docker, "box")))
				docker = []string{c.docker + " exec -it lunafold-machine lunafold agent login claude --as box"}
				if s.read("env-at-login") != before || s.read("typed") != "fake-code\n" {
					t.Fatalf("while Claude signed in: machine.env\n%s\ntyped %q", s.read("env-at-login"), s.read("typed"))
				}
			}
			after := before
			if c.gone {
				want = append(want, sshArgv("-T", "sam@box", lookCmd))
				after = strings.Replace(before, c.credential, "", 1)
			}
			if !slices.EqualFunc(s.argv, want, slices.Equal[[]string]) || !slices.Equal(s.calls(), docker) {
				t.Fatalf("ssh %q, want %q; docker %q, want %q", s.argv, want, s.calls(), docker)
			}
			if got := s.read(".lunafold/machine.env"); got != after {
				t.Fatalf("machine.env:\n%s\nwant:\n%s", got, after)
			}
			if st, err := os.Stat(filepath.Join(s.home, ".lunafold", "machine.env")); c.gone && (err != nil || st.Mode().Perm() != 0o600) {
				t.Fatalf("machine.env: %v %v", st, err)
			}
			if left, _ := filepath.Glob(filepath.Join(s.home, ".lunafold", "*.tmp.*")); len(left) != 0 {
				t.Fatalf("left behind: %v", left)
			}
		})
	}
}

// The words the server's shell gets are the same in every login shell, whatever address the owner gave.
func TestAgentLoginInEveryLoginShell(t *testing.T) {
	notOnAPC(t, standInServer)
	for dest, as := range map[string]string{"box": "box", "gpu_box": "gpu_box", "ec2-user@203.0.113.7": "203.0.113.7", "sam@[fe80::1%eth0]": "fe80::1%eth0"} {
		for _, shell := range []string{"sh", "bash", "dash", "zsh", "fish", "tcsh"} {
			path, err := exec.LookPath(shell)
			if err != nil {
				continue
			}
			r := newRig(t, false)
			s := newFakeServer(t)
			s.shell, r.runInput = path, s.ssh
			s.install("srv", "ANTHROPIC_API_KEY="+serverKey+"\n")
			dir := filepath.Join(s.home, "srv")
			code, out, errOut := r.run(t, "fake-code\n", "agent", "login", "claude", "--if-needed", "--dir", dir, "--on", dest)
			want := []string{"docker exec -it lunafold-machine lunafold agent login claude --as " + as + " --if-needed"}
			if code != 0 || !slices.Equal(s.calls(), want) || strings.Contains(s.read("srv/machine.env"), "ANTHROPIC") || !strings.Contains(out, as+" no longer uses its old API key") {
				t.Fatalf("%s with %s: %d %q %q, docker %q", dest, shell, code, out, errOut, s.calls())
			}
		}
	}
}

func TestAgentLoginOnAServerThatFails(t *testing.T) {
	r := newRig(t, false)
	login := func(s *fakeServer) (int, string, string) {
		r.runInput = s.ssh
		return r.run(t, "fake-code\n", "agent", "login", "claude", "--on", "box")
	}
	if code, _, errOut := login(newFakeServer(t)); code != exitError || !strings.Contains(errOut, "there is no Lunafold server in ") || !strings.Contains(errOut, "--dir") {
		t.Fatalf("no server there: %d %q", code, errOut)
	}
	for _, at := range []int{1, 2} {
		s := newFakeServer(t)
		s.install("", "")
		s.failAt = at
		if code, _, errOut := login(s); code != exitError || !strings.Contains(errOut, "could not connect to box over SSH: check that `ssh box true` works") {
			t.Fatalf("ssh call %d: %d %q", at, code, errOut)
		}
	}
	// Signed in, and only the old credential's lines are left: the server works on the login, so that is no failure, and
	// the next run takes them out.
	s := newFakeServer(t)
	s.install("", "ANTHROPIC_API_KEY="+serverKey+"\n")
	s.failAt = 3
	if code, _, errOut := login(s); code != 0 || !strings.Contains(errOut, "the old API key is still in machine.env on box. To take it out, run lunafold agent login claude --on box --if-needed\n") || !strings.Contains(s.read(".lunafold/machine.env"), serverKey) {
		t.Fatalf("the last step fails: %d %q", code, errOut)
	}
	if code, _, _ := login(s); code != 0 || strings.Contains(s.read(".lunafold/machine.env"), "ANTHROPIC") {
		t.Fatalf("again: %d, machine.env:\n%s", code, s.read(".lunafold/machine.env"))
	}
	// A server whose answer names something else is not taken for one.
	r.runInput = func(_ context.Context, _ io.Reader, stdout, _ io.Writer, _ string, args ...string) error {
		if args[0] != "-T" {
			t.Errorf("ssh %q", args)
		}
		_, err := io.WriteString(stdout, "Welcome\nlunafold:name=x;reboot\nlunafold:homes=yes\nlunafold:docker=rm -rf /\n")
		return err
	}
	if code, _, errOut := r.run(t, "", "agent", "login", "claude", "--on", "box"); code != exitError || !strings.Contains(errOut, "gave no answer about its Lunafold") {
		t.Fatalf("a strange answer: %d %q", code, errOut)
	}
}

// inContainer is the command as `docker exec` runs it in a ready container, with the runner's environment.
func (r *rig) inContainer(t *testing.T, credential []string, args ...string) (int, string, string) {
	t.Helper()
	data := filepath.Join(r.home, "data")
	health, _ := json.Marshal(map[string]any{"ts": time.Now().UnixMilli(), "state": "ready", "routerConnected": true, "version": "0.1.0", "agentHome": "/home/luna"})
	if err := os.MkdirAll(filepath.Join(data, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "state", "health.json"), health, 0o600); err != nil {
		t.Fatal(err)
	}
	e, out, errOut := r.env(cmp.Or(r.stdin, "fake-code\n"), args...)
	e.Environ = append([]string{"LUNAFOLD_ROUTER_URL=https://r.example", "LUNAFOLD_PROVIDER=own", "LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_DATA=" + data, "LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=on",
		`LUNAFOLD_ACP_AGENT_COMMAND=["/bin/fake-acp-agent"]`}, credential...)
	e.Components.AgentAdapter = func(node.AdapterOptions) (contract.AgentAdapter, error) { return r.adapter, nil }
	e.machineRoot = r.home // its /proc/self/mountinfo, when a test writes one, is the container's
	code := Run(context.Background(), e)
	return code, out.String(), errOut.String()
}

// D-356: where the agents' home is not on a volume, as with a compose.yaml from before the home volumes, the sign-in is
// refused before Claude's screen opens. The login would end with the container, and the credential it replaced would
// stay out of use.
func TestAgentLoginNeedsTheHomeVolumes(t *testing.T) {
	r := newRig(t, false)
	opened := 0
	r.adapter.SignInFunc = func(context.Context, bool, io.Reader, io.Writer, io.Writer) (contract.AgentAuthStatus, error) {
		opened++
		return contract.AgentAuthStatus{Agent: "claude", OK: true}, nil
	}
	const root = "711 532 0:63 / / rw,relatime master:269 - overlay overlay rw\n712 711 0:66 / /proc rw,nosuid - proc proc rw\n" +
		"715 711 254:1 /docker/volumes/lunafold-data/_data /data rw,relatime master:1 - ext4 /dev/vda1 rw\n"
	const homes = "716 711 254:1 /docker/volumes/lunafold-home/_data /home/luna rw,relatime master:1 - ext4 /dev/vda1 rw\n" +
		"717 711 254:1 /docker/volumes/lunafold-users/_data /Users rw,relatime master:1 - ext4 /dev/vda1 rw\n"
	mounts := func(table string) {
		t.Helper()
		dir := filepath.Join(r.home, "proc", "self")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "mountinfo"), []byte(table), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTokenEnv := []string{"CLAUDE_CODE_OAUTH_TOKEN=" + serverToken, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1"}
	mounts(root)
	for _, args := range [][]string{{"--as", "build-box"}, {"--if-needed"}} {
		code, out, errOut := r.inContainer(t, oldTokenEnv, append([]string{"agent", "login", "claude"}, args...)...)
		want := "lunafold: a sign-in here would be lost at the next update, because /home/luna and /Users are not on volumes. " +
			"Install Lunafold on this server again, or add the volumes of deploy/compose.yaml, then sign in again\n"
		if code != exitError || out != "" || errOut != want || opened != 0 {
			t.Fatalf("%v without the volumes: %d %q %q, opened %d", args, code, out, errOut, opened)
		}
	}
	if _, err := os.Stat(filepath.Join(r.home, "data", "state", "agent-sign-in.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused sign-in left its time: %v", err)
	}
	mounts(root + homes)
	if code, out, errOut := r.inContainer(t, oldTokenEnv, "agent", "login", "claude"); code != 0 || !strings.Contains(out, "Signed in to Claude on this server with your plan.") || opened != 1 {
		t.Fatalf("with the volumes: %d %q %q, opened %d", code, out, errOut, opened)
	}
}

// agents.md §3.10: the command in the container, its words and its exit status.
func TestAgentLoginInTheContainer(t *testing.T) {
	r := newRig(t, false)
	end := time.Date(2027, 3, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	var typed string
	var needed []bool
	answer := func(st contract.AgentAuthStatus, err error) {
		r.adapter.SignInFunc = func(_ context.Context, ifNeeded bool, stdin io.Reader, stdout, _ io.Writer) (contract.AgentAuthStatus, error) {
			b, _ := io.ReadAll(stdin)
			typed = string(b)
			needed = append(needed, ifNeeded)
			_, _ = io.WriteString(stdout, "(Claude's own screen)\n")
			return st, err
		}
	}
	oldTokenEnv := []string{"CLAUDE_CODE_OAUTH_TOKEN=" + serverToken, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1"}
	answer(contract.AgentAuthStatus{Agent: "claude", OK: true, LoginExpiresAt: &end}, nil)
	for _, c := range []struct {
		args       []string
		credential []string
		says       string
	}{
		{[]string{"--as", "build-box"}, oldTokenEnv, "Signed in to Claude on build-box with your plan, until Mar 20, 2027 at the latest.\n"},
		{nil, nil, "Signed in to Claude on this server with your plan, until Mar 20, 2027 at the latest.\n"},
		{nil, oldTokenEnv, "Signed in to Claude on this server with your plan, until Mar 20, 2027 at the latest.\n" +
			"This server no longer uses its old Claude token, which still works until you revoke it in your settings on claude.ai. You can delete its line from machine.env.\n"},
		{[]string{"--if-needed"}, []string{"ANTHROPIC_API_KEY=" + serverKey}, "Signed in to Claude on this server with your plan, until Mar 20, 2027 at the latest.\n" +
			"This server no longer uses its old API key, which still works until you delete it in Anthropic's Console. You can delete its line from machine.env.\n"},
	} {
		code, out, errOut := r.inContainer(t, c.credential, append([]string{"agent", "login", "claude"}, c.args...)...)
		if code != 0 || out != "(Claude's own screen)\n"+c.says || errOut != "" || typed != "fake-code\n" {
			t.Fatalf("%v: %d %q %q, typed %q", c.args, code, out, errOut, typed)
		}
	}
	if !slices.Equal(needed, []bool{false, false, false, true}) {
		t.Fatalf("--if-needed passed on as %v", needed)
	}
	answer(contract.AgentAuthStatus{Agent: "claude", OK: true}, nil)
	if _, out, _ := r.inContainer(t, nil, "agent", "login", "claude"); !strings.HasSuffix(out, "Signed in to Claude on this server with your plan.\n") {
		t.Fatalf("without an end date: %q", out)
	}

	// A key in use: --if-needed opens nothing, and the computer's half reads that from the status.
	keyEnv := []string{"ANTHROPIC_API_KEY=" + serverKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=" + strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)}
	typed = ""
	code, out, errOut := r.inContainer(t, keyEnv, "agent", "login", "claude", "--as", "build-box", "--if-needed")
	if code != exitKeyInUse || out != "Claude uses your API key on build-box, so it needs no sign-in there.\n" || errOut != "" || typed != "" {
		t.Fatalf("a key in use: %d %q %q, typed %q", code, out, errOut, typed)
	}

	answer(contract.AgentAuthStatus{}, contract.NewError(contract.CodeAgentAuthMissing, "the sign-in was not finished"))
	code, out, errOut = r.inContainer(t, oldTokenEnv, "agent", "login", "claude", "--as", "build-box")
	if code != exitError || errOut != "lunafold: Claude did not sign in on build-box: the sign-in was not finished\n" || strings.Contains(out, "Signed in") {
		t.Fatalf("not signed in: %d %q %q", code, out, errOut)
	}

	if code, out, errOut := r.inContainer(t, nil, "agent", "logout", "claude"); code != 0 || out != "Signed out of Claude on this server.\n" {
		t.Fatalf("logout: %d %q %q", code, out, errOut)
	}
	for _, bad := range [][]string{{"login"}, {"login", "codex"}, {"login", "claude", "--on", "box"}, {"login", "claude", "now"}, {"logout"}, {"logout", "claude", "--now"}} {
		if code, _, _ := r.inContainer(t, nil, append([]string{"agent"}, bad...)...); code != exitUsage {
			t.Fatalf("%v in the container: exit %d", bad, code)
		}
	}
}

func TestAgentLoginUsageOnAComputer(t *testing.T) {
	r := newRig(t, false)
	r.runInput = func(context.Context, io.Reader, io.Writer, io.Writer, string, ...string) error {
		t.Error("ssh ran")
		return nil
	}
	for _, bad := range [][]string{{"login"}, {"login", "claude"}, {"login", "codex", "--on", "box"}, {"login", "claude", "--on"}, {"login", "claude", "--on", "-oProxyCommand=x"},
		{"login", "claude", "--on", "box'; reboot"}, {"login", "claude", "--on", "box", "--as", "x"}, {"login", "claude", "--on", "box", "--dir", "rel"},
		{"login", "claude", "--on", "box", "--if-needed=yes"}, {"logout", "claude"}, {"auth"}, {}} {
		if code, _, _ := r.run(t, "", append([]string{"agent"}, bad...)...); code != exitUsage {
			t.Fatalf("%v: exit %d", bad, code)
		}
	}
	if _, _, errOut := r.run(t, "", "agent", "logout", "claude"); !strings.Contains(errOut, "docker exec -it lunafold-machine lunafold agent logout claude") {
		t.Fatalf("logout on a computer: %q", errOut)
	}
}
