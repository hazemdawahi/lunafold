package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// runAgentLogin is `lunafold agent login claude` (agents.md §3.10, D-355). In a server's container it opens Claude's own
// sign-in there; on a computer it does so on an own server, over SSH.
func runAgentLogin(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args, "on", "dir", "as", "with")
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"expected: agent login <agent>"}
	}
	if pos[0] != firstAgent {
		return runLoginOfAgent(ctx, e, f, pos[0])
	}
	_, ifNeeded := f["if-needed"]
	if e.getenv(runner.EnvProvider) != "" {
		if err := onlyFlags(f, "as", "if-needed"); err != nil {
			return err
		}
		return e.loginHere(ctx, f["as"], ifNeeded)
	}
	if err := onlyFlags(f, "on", "dir", "if-needed"); err != nil {
		return err
	}
	if !sshDestRE.MatchString(f["on"]) {
		return usageError{"--on takes the server as ssh does: [user@]host (on this computer itself, run claude and sign in)"}
	}
	if err := checkRemoteDir(f["dir"]); err != nil {
		return err
	}
	return e.loginOn(ctx, f["on"], f["dir"], ifNeeded)
}

// runAgentLogout is `lunafold agent logout claude`, in a server's container only, or `agent logout` of another agent.
func runAgentLogout(ctx context.Context, e *Env, args []string) error {
	if len(args) > 0 && args[0] != firstAgent {
		return runLogoutOfAgent(ctx, e, args)
	}
	if len(args) != 1 || args[0] != "claude" {
		return usageError{"expected: agent logout claude"}
	}
	if e.getenv(runner.EnvProvider) == "" {
		return usageError{"agent logout runs on the server: docker exec -it lunafold-machine lunafold agent logout claude"}
	}
	env, err := runner.ParseEnv(e.Environ)
	if err != nil {
		return err
	}
	if err := runner.AgentLogout(ctx, runner.Options{Env: env, Components: e.Components, BackgroundOnly: e.backgroundOnly(), Sleeping: e.sleeping()}, e.Stdin, e.Stdout, e.Stderr); err != nil {
		return err
	}
	e.printf("Signed out of Claude on this server.\n")
	return nil
}

// loginHere opens Claude's sign-in in this container; as is the server's name in the words ("": this server).
func (e *Env) loginHere(ctx context.Context, as string, ifNeeded bool) error {
	env, err := runner.ParseEnv(e.Environ)
	if err != nil {
		return err
	}
	name := as
	if name == "" {
		name = "this server"
	}
	st, err := runner.AgentLogin(ctx, runner.Options{Env: env, Components: e.Components, PathRoot: e.machineRoot, BackgroundOnly: e.backgroundOnly(), Sleeping: e.sleeping()}, ifNeeded, e.Stdin, e.Stdout, e.Stderr,
		func() { e.printf("Getting Claude Code ready on %s (about a minute).\n", name) })
	if errors.Is(err, runner.ErrKeyInUse) {
		e.printf("Claude uses your API key on %s, so it needs no sign-in there.\n", name)
		return exitStatus(exitKeyInUse)
	}
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Code == contract.CodeAgentAuthMissing {
		return fmt.Errorf("Claude did not sign in on %s: %s", name, statustext.Safe(ce.Message))
	}
	if err != nil {
		return err
	}
	until := ""
	if st.LoginExpiresAt != nil {
		until = ", until " + time.UnixMilli(*st.LoginExpiresAt).UTC().Format("Jan 2, 2006") + " at the latest"
	}
	e.printf("Signed in to Claude on %s with your plan%s.\n", name, until)
	// loginOn, which names the server, takes the old credential out of machine.env itself.
	if c := env.Credential; c != nil && as == "" && env.Provider == "own" {
		what := oldToken
		if c.Kind == contract.AuthAPIKey {
			what = oldKey
		}
		e.printf("%s You can delete its line from machine.env.\n", what.unused("This server"))
	}
	return nil
}

// oldCredential is a credential that a server had before its own sign-in.
type oldCredential struct{ what, end string }

var (
	oldKey   = oldCredential{"API key", "delete it in Anthropic's Console"}
	oldToken = oldCredential{"Claude token", "revoke it in your settings on claude.ai"}
)

func (c oldCredential) unused(server string) string {
	return fmt.Sprintf("%s no longer uses its old %s, which still works until you %s.", server, c.what, c.end)
}

// ownServer is what a computer looks up on an own server before a sign-in there (machine.md §6).
type ownServer struct {
	// name is the container, docker how this user runs docker there (D-338).
	name, docker string
	// homes tells whether the agents' homes, and so a login, stay when the container is replaced (D-356).
	homes bool
	// credential is the agent credential in machine.env, by its variable's name ("": none).
	credential string
}

var containerRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// exitKeyInUse is the status of `agent login --if-needed` in a container whose agents use an API key: nothing changed, and
// machine.env must keep the key (agents.md §3.10).
const exitKeyInUse = 3

// loginOn signs Claude in on the own server dest: it looks at the server, passes the owner's terminal to
// `lunafold agent login claude` in the container, and after a confirmed sign-in takes the old credential out of
// machine.env. The container keeps running, and so does what runs in it: the login counts already (agents.md §2.2).
func (e *Env) loginOn(ctx context.Context, dest, dir string, ifNeeded bool) error {
	host := strings.Trim(dest[strings.LastIndex(dest, "@")+1:], "[]")
	again, key := "lunafold agent login claude --on "+dest, "lunafold agent auth set --ssh "+dest
	if dir != "" {
		again, key = again+" --dir "+dir, key+" --dir "+dir
	}
	// An API key works with every server, also where updating is not possible yet.
	older := fmt.Errorf("Lunafold on %s is older than this command. Run %s on this computer to update it, then run this again. "+
		"Or give the server an API key: %s --now", host, contract.SetupCommand("init"), key)
	s, err := e.lookAt(ctx, dest, dir)
	if err != nil {
		return err
	}
	if !s.homes {
		return older // a login there would end with the container
	}
	// Simple words, which every login shell takes; -it and ssh's -tt because Claude, and sudo, need a terminal.
	cmd := s.docker + " exec -it " + s.name + " lunafold agent login claude --as '" + host + "'"
	if ifNeeded {
		cmd += " --if-needed"
	}
	switch err := e.ssh(ctx, true, dest, cmd, e.Stdin, e.Stdout); exitCode(err) {
	case exitOK:
	case exitUsage:
		return older
	case exitKeyInUse:
		e.printf("To use your Claude plan instead, run %s\n", again)
		return nil
	default:
		return err
	}
	old := oldKey
	switch s.credential {
	case "":
		return nil
	case envOAuthToken:
		old = oldToken
	}
	if err := e.ssh(ctx, false, dest, "sh -s", strings.NewReader(ownScript(dir, "", false)), e.Stdout); err != nil {
		fmt.Fprintf(e.Stderr, "lunafold: the old %s is still in machine.env on %s. To take it out, run %s --if-needed\n", old.what, host, again)
	}
	e.printf("%s\n", old.unused(host))
	return nil
}

// findDocker sets docker to how this user runs the server's own docker, one of ownDockers, and quiet to the same where that
// asks for no password, else to false.
const findDocker = `at=$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2> /dev/null) || at=${DOCKER_HOST:-unix:}
clean='' own=''
case $at in unix:* | '') ;; *) clean='env DOCKER_TLS= DOCKER_TLS_VERIFY= ' own=' -H unix:///var/run/docker.sock' ;; esac
if ${clean}docker$own info > /dev/null 2>&1; then docker="${clean}docker$own" quiet=$docker
elif sudo -n docker$own info > /dev/null 2>&1; then docker="sudo -n docker$own" quiet=$docker
else docker="sudo docker$own" quiet=false; fi
`

// lookScript reads the server's files and which docker works, and prints it as lunafold:<key>=<value> lines, which no
// output of a login script is taken for. It never prints a value of machine.env. Where another user of the server set
// Lunafold up, the files are his: a container that runs under Lunafold's name is enough for a sign-in, and changes nothing
// of them.
const lookScript = findDocker + `if [ -f "$dir/machine.env" ] && [ -f "$dir/compose.yaml" ]; then
  echo "lunafold:name=$(sed -n 's/^name: //p' "$dir/compose.yaml")"
  if grep -q ':/home/luna$' "$dir/compose.yaml" && grep -q ':/Users$' "$dir/compose.yaml"; then echo lunafold:homes=yes; fi
  for k in ANTHROPIC_API_KEY CLAUDE_CODE_OAUTH_TOKEN; do
    if grep -q "^$k=." "$dir/machine.env"; then echo "lunafold:credential=$k"; fi
  done
else
  there=''
  [ "$dir" != "$HOME/.lunafold" ] ||
    there=$($quiet inspect --format '{{.State.Running}}{{range .Mounts}} {{.Destination}}{{end}} .' lunafold-machine 2> /dev/null) || there=''
  case $there in
    true*) echo lunafold:name=lunafold-machine ;;
    *)
      echo "lunafold: there is no Lunafold server in $dir. Name its folder with --dir, or sign in on the server itself: docker exec -it lunafold-machine lunafold agent login claude" >&2
      exit 1
      ;;
  esac
  case $there in *' /home/luna '*) case $there in *' /Users '*) echo lunafold:homes=yes ;; esac ;; esac
fi
echo "lunafold:docker=$docker"
`

// ownDockers are the answers of findDocker that count. The server's own docker is meant: a context or DOCKER_HOST can lead
// this user's docker to another machine (D-626).
var ownDockers = []string{"docker", "sudo -n docker", "sudo docker", "env DOCKER_TLS= DOCKER_TLS_VERIFY= docker" + ownDocker,
	"sudo -n docker" + ownDocker, "sudo docker" + ownDocker}

const ownDocker = " -H unix:///var/run/docker.sock"

func (e *Env) lookAt(ctx context.Context, dest, dir string) (ownServer, error) {
	var out bytes.Buffer
	var s ownServer
	if err := e.ssh(ctx, false, dest, "sh -s", strings.NewReader(remoteHead(dir)+lookScript), &out); err != nil {
		return s, err
	}
	for _, line := range strings.Split(out.String(), "\n") {
		kv, ok := strings.CutPrefix(line, "lunafold:")
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case !ok:
		case k == "name" && containerRE.MatchString(v):
			s.name = v
		case k == "homes":
			s.homes = true
		case k == "credential" && (v == envAPIKey || v == envOAuthToken):
			s.credential = v
		case k == "docker" && slices.Contains(ownDockers, v):
			s.docker = v
		}
	}
	if s.name == "" || s.docker == "" {
		return s, fmt.Errorf("%s gave no answer about its Lunafold", dest)
	}
	return s, nil
}

// ssh runs cmd on dest without the owner's SSH agent, Kerberos tickets, X11 or forwardings (D-359); tty gives it the
// owner's terminal, where ssh then says nothing of its own but errors: no "Connection to box closed." below the last line.
// Within an add it goes through the connection that the add has open, so that a password is asked once (machine.md §6.7);
// where nothing answers there, ssh opens one of its own.
func (e *Env) ssh(ctx context.Context, tty bool, dest, cmd string, stdin io.Reader, stdout io.Writer) error {
	if e.RunInput == nil {
		return errors.New("cannot run ssh")
	}
	args := []string{"-T"}
	if tty {
		args = []string{"-tt", "-o", "LogLevel=ERROR"}
	}
	args = append(args, "-a", "-k", "-x", "-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none")
	args = append(args, e.sshOptions...)
	// The path stands in quotes there: one that could end them is not taken.
	if socket := e.getenv(envSSHSocket); filepath.IsAbs(socket) && !strings.ContainsAny(socket, "\"\\\n") {
		args = append(args, "-o", `ControlPath="`+strings.ReplaceAll(socket, "%", "%%")+`"`, "-o", "ControlMaster=no")
	} else if e.master != "" {
		args = append(args, "-o", "ControlPath="+e.master, "-o", "ControlMaster=auto", "-o", "ControlPersist=no")
	}
	args = append(args, "--", dest, cmd)
	err := e.RunInput(ctx, stdin, stdout, e.Stderr, "ssh", args...)
	switch exitCode(err) {
	case exitError:
		return errSilent // the server said why
	case 255: // ssh's own failure
		return fmt.Errorf("could not connect to %s over SSH: check that `ssh %s true` works", dest, dest)
	case -1:
		return fmt.Errorf("ssh %s: %w", dest, err)
	}
	return err
}

// envSSHSocket names the socket of the connection that an add shares.
const envSSHSocket = "LUNAFOLD_SSH_SOCKET"

// exitCode is the exit status in err: 0 for nil, -1 when the program did not run or was stopped.
func exitCode(err error) int {
	if err == nil {
		return exitOK
	}
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}
