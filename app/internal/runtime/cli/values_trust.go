package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

var (
	// dockerNameRE is a container's name as Docker takes it, for one that the owner may have started by hand; none of them
	// means anything to a shell.
	dockerNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	// sealKeyRE is the form of a public seal key (contracts/schema/values.json SealKey).
	sealKeyRE = regexp.MustCompile(`^B[A-P][A-Za-z0-9_-]{85}$`)
)

// sealKeyScript asks the runner in the server's container for the public half of its key. Where only a password opens
// Docker, it prints how this user runs it instead.
const sealKeyScript = findDocker + `[ "$quiet" != false ] || { echo "lunafold:docker=$docker"; exit 0; }
exec $docker exec %s lunafold runner seal-key
`

// valuesComputer is this computer's half of project values (values.md), for its own hub.
func (e *Env) valuesComputer(ctx context.Context) (*values.Computer, error) {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	rec := owner.Open(e.paths().StateDir, cfg.RouterURL, "", slog.New(slog.DiscardHandler)) // only read here
	check := func(y contract.ValuesYes) error {
		s, err := contract.ParseValuesYesStatement(y.Statement)
		if err != nil {
			return err
		}
		return rec.Check(y.Statement, s.PasskeyID, y.ClientDataJSON, y.AuthenticatorData, y.Signature)
	}
	return &values.Computer{API: api, Dir: e.paths().Root, DeploymentID: cfg.DeploymentID, DeviceID: cfg.DeviceID, Now: e.Now, Check: check, Signed: rec.Check}, nil
}

// runValuesTrust is `lunafold values trust --ssh [user@]host [--name container]` (values.md §3.3): the server says over the
// owner's own ssh which key is its own, and this computer seals values for that key from then on. ssh checks the host as
// it always does for him, and gives the server nothing of his (Env.ssh).
func runValuesTrust(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args, "ssh", "name")
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "ssh", "name"); err != nil {
		return err
	}
	dest, name := f["ssh"], f["name"]
	if name == "" {
		name = "lunafold-machine"
	}
	switch {
	case len(pos) > 0:
		return usageError{"unexpected arguments"}
	case !sshDestRE.MatchString(dest):
		return usageError{"--ssh takes [user@]host"}
	case !dockerNameRE.MatchString(name):
		return usageError{"--name takes the name of the server's container"}
	}
	c, err := e.valuesComputer(ctx)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	err = e.ssh(ctx, false, dest, "sh -s", strings.NewReader(fmt.Sprintf(sealKeyScript, name)), &out)
	if i := slices.IndexFunc(ownDockers, func(docker string) bool { return strings.Contains(out.String(), "lunafold:docker="+docker+"\n") }); i >= 0 {
		if !e.Interactive {
			return fmt.Errorf("Docker on %s asks for a password, or does not run: run this in a terminal to see", dest)
		}
		out.Reset() // sudo asks on the owner's terminal, and what it says goes there too
		err = e.ssh(ctx, true, dest, ownDockers[i]+" exec "+name+" lunafold runner seal-key", e.Stdin, io.MultiWriter(e.Stdout, &out))
	}
	if exitCode(err) == exitUsage {
		return fmt.Errorf("the Lunafold on %s is older and has no key: update it, then run this again", dest)
	}
	if err != nil {
		return err
	}
	key := ""
	for line := range strings.Lines(out.String()) { // the server's login may print lines of its own first
		if line = strings.TrimSpace(line); sealKeyRE.MatchString(line) {
			key = line
		}
	}
	if key == "" {
		return fmt.Errorf("%s did not say which key is its own", dest)
	}
	d, err := c.Trust(ctx, key)
	if err != nil {
		return err
	}
	e.printf("%s: this computer knows its key now and can seal values for it\n", contract.HardwareText(d.Name))
	return nil
}

// runRunnerSealKey is `lunafold runner seal-key`, on a machine: the public half of its key.
func runRunnerSealKey(e *Env) error {
	data := e.getenv(runner.EnvData)
	if data == "" {
		data = "/data"
	}
	key, err := values.PublicKey(filepath.Join(data, "state", "values"))
	if err != nil {
		return err
	}
	e.printf("%s\n", key)
	return nil
}
