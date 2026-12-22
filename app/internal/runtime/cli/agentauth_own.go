package cli

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

var (
	// sshDestRE is a server's address as setup takes it: [user@]host, an IPv6 address, an alias of the ssh
	// configuration. A leading '-' would be read by ssh as an option.
	sshDestRE   = regexp.MustCompile(`^[A-Za-z0-9._@:%\[\]][A-Za-z0-9._@:%\[\]-]*$`)
	remoteDirRE = regexp.MustCompile(`^/[A-Za-z0-9._/-]*$`)
)

// checkRemoteDir checks --dir ("": the default).
func checkRemoteDir(dir string) error {
	if dir != "" && (!remoteDirRE.MatchString(dir) || strings.Contains(dir, "..")) {
		return usageError{"--dir is the absolute directory that holds machine.env (default $HOME/.lunafold)"}
	}
	return nil
}

// runAgentOwn writes the API key into the own machine's machine.env over SSH (auth.md §11, machine.md
// §6). The key travels inside the script on ssh's stdin, never on a command line; --now recreates the
// container so the runner starts with it (its SIGTERM path releases leases).
func runAgentOwn(ctx context.Context, e *Env, f map[string]string, key string) error {
	dest, dir := f["ssh"], f["dir"]
	if !sshDestRE.MatchString(dest) {
		return usageError{"--ssh takes [user@]host"}
	}
	if err := checkRemoteDir(dir); err != nil {
		return err
	}
	_, now := f["now"]
	if err := e.ssh(ctx, false, dest, "sh -s", strings.NewReader(ownScript(dir, key, now)), e.Stdout); err != nil {
		return err
	}
	if !now { // Docker starts a container again with the environment it was made with; the runner then ends a login
		if dir == "" {
			dir = "~/.lunafold"
		}
		e.printf("The server uses the new key from its next update on. Until then it goes on as before, and Claude stays signed in there if it was.\n"+
			"To use the key now, run on the server:\ndocker compose --project-directory %s -f %s/compose.yaml up -d --force-recreate\n", dir, dir)
	}
	return nil
}

// remoteHead starts a script for an own server: dir is its folder ("": $HOME/.lunafold).
func remoteHead(dir string) string {
	if dir == "" {
		dir = "$HOME/.lunafold"
	}
	return "set -eu\numask 077\ndir=\"" + dir + "\"\n"
}

// restartDocker finds how this user runs docker where nothing can ask for a password (D-338), before anything is
// written.
const restartDocker = `if docker info > /dev/null 2>&1; then docker=docker
elif sudo -n docker info > /dev/null 2>&1; then docker='sudo -n docker'
else
  echo "lunafold: this user cannot run Docker here without a password, so nothing was changed. Run this without --now, then on the server: sudo docker compose --project-directory $dir -f $dir/compose.yaml up -d --force-recreate" >&2
  exit 1
fi
$docker compose version > /dev/null 2>&1 || { echo "lunafold: this host has no docker compose; re-run lunafold setup" >&2; exit 1; }
`

// restartWithKey signs Claude out, so that the server has a key or a login (an older Lunafold knows no login; a runner
// that starts with a newer key ends a login too), and recreates the container (deploy/install.sh layout), forced
// because compose does not see a changed env file.
const restartWithKey = `name=$(sed -n 's/^name: //p' "$dir/compose.yaml")
$docker exec "$name" lunafold agent logout claude < /dev/null > /dev/null 2>&1 || true
$docker compose --project-directory "$dir" -f "$dir/compose.yaml" up -d --force-recreate
`

// ownScript takes the agent credential out of machine.env (0600, atomic) and puts key in its place ("": nothing),
// dated by the server's own clock. The shell's printf writes the key: a here-document can become a file in /tmp
// (D-359). With now it recreates the container.
func ownScript(dir, key string, now bool) string {
	var b strings.Builder
	b.WriteString(remoteHead(dir))
	b.WriteString("f=\"$dir/machine.env\"\n")
	b.WriteString(`[ -f "$f" ] || { echo "lunafold: no machine.env in $dir (install the machine with deploy/install.sh first)" >&2; exit 1; }` + "\n")
	if now {
		b.WriteString(restartDocker)
	}
	b.WriteString(`tmp="$f.tmp.$$"` + "\n")
	fmt.Fprintf(&b, "grep -v -e '^%s=' -e '^%s=' -e '^%s=' \"$f\" > \"$tmp\" || [ $? -eq 1 ]\n", envOAuthToken, envAPIKey, envSetAt)
	if key != "" {
		fmt.Fprintf(&b, "printf '%%s\\n' '%s=%s' \"%s=$(date +%%s)000\" >> \"$tmp\"\n", envAPIKey, key, envSetAt)
	}
	b.WriteString("chmod 600 \"$tmp\"\nmv -f \"$tmp\" \"$f\"\n")
	if key != "" {
		b.WriteString("echo \"lunafold: API key written to $f\"\n")
	}
	if now {
		b.WriteString(restartWithKey)
	}
	return b.String()
}
