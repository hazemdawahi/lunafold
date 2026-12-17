package cli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// sshDestRE is [user@]host[:port-less]; a leading '-' would be read by ssh as an option.
var (
	sshDestRE    = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?[A-Za-z0-9][A-Za-z0-9.-]*$`)
	remoteDirRE  = regexp.MustCompile(`^/[A-Za-z0-9._/-]*$`)
	credentialRE = regexp.MustCompile(`^[A-Za-z0-9_-]{20,}$`)
)

// runAgentOwn writes the credential into the own machine's machine.env over SSH (auth.md §11,
// machine.md §6). The secret travels inside the script on ssh's stdin, never on a command line;
// --now recreates the container so the runner starts with it (its SIGTERM path releases leases).
func runAgentOwn(ctx context.Context, e *Env, f map[string]string, cred, name string) error {
	dest, dir := f["ssh"], f["dir"]
	if !sshDestRE.MatchString(dest) {
		return usageError{"--ssh takes [user@]host"}
	}
	if dir != "" && (!remoteDirRE.MatchString(dir) || strings.Contains(dir, "..")) {
		return usageError{"--dir is the absolute directory that holds machine.env (default $HOME/.lunafold)"}
	}
	if !credentialRE.MatchString(cred) {
		return errors.New("the credential has characters a Claude credential does not have")
	}
	if e.RunInput == nil {
		return errors.New("cannot run ssh")
	}
	_, now := f["now"]
	script := ownScript(dir, name, cred, strconv.FormatInt(e.Now().UnixMilli(), 10), now)
	if err := e.RunInput(ctx, strings.NewReader(script), e.Stdout, e.Stderr, "ssh", "-T", "--", dest, "sh -s"); err != nil {
		return fmt.Errorf("ssh %s failed: %w", dest, err)
	}
	if !now {
		e.printf("the machine uses the new credential from its next restart; run again with --now to restart it now\n")
	}
	return nil
}

// ownScript replaces the credential lines of machine.env (0600, atomic) and, with now, recreates
// the container with docker compose (deploy/install.sh layout), forced because compose does not
// see a changed env file. dir "" is $HOME/.lunafold.
func ownScript(dir, name, cred, setAt string, now bool) string {
	if dir == "" {
		dir = `$HOME/.lunafold`
	}
	var b strings.Builder
	b.WriteString("set -eu\numask 077\n")
	fmt.Fprintf(&b, "dir=\"%s\"\nf=\"$dir/machine.env\"\n", dir)
	b.WriteString(`[ -f "$f" ] || { echo "lunafold: no machine.env in $dir (install the machine with deploy/install.sh first)" >&2; exit 1; }` + "\n")
	b.WriteString(`tmp="$f.tmp.$$"` + "\n")
	fmt.Fprintf(&b, "grep -v -e '^%s=' -e '^%s=' -e '^%s=' \"$f\" > \"$tmp\" || [ $? -eq 1 ]\n", envOAuthToken, envAPIKey, envSetAt)
	b.WriteString("cat >> \"$tmp\" <<'LUNAFOLD_ENV'\n")
	fmt.Fprintf(&b, "%s=%s\n%s=%s\nLUNAFOLD_ENV\n", name, cred, envSetAt, setAt)
	b.WriteString("chmod 600 \"$tmp\"\nmv -f \"$tmp\" \"$f\"\necho \"lunafold: agent credential written to $f\"\n")
	if now {
		b.WriteString(`docker compose version >/dev/null 2>&1 || { echo "lunafold: this host has no docker compose; re-run lunafold setup" >&2; exit 1; }` + "\n")
		b.WriteString(`docker compose --project-directory "$dir" -f "$dir/compose.yaml" up -d --force-recreate` + "\n")
	}
	return b.String()
}
