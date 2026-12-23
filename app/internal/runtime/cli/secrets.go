package cli

import (
	"bufio"
	"context"
	"errors"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

// runKeychain is `lunafold keychain set device-token`: the token is read from stdin (no echo on a
// terminal), never from the command line, and never printed (config.md §2). It makes this computer trust
// the owner's passkeys afresh (auth.md §4.5): setup runs it at a bootstrap and at a recovery. The old
// ones go first, so that a daemon that connects with the new token never keeps them.
func runKeychain(ctx context.Context, e *Env, args []string) error {
	if len(args) != 2 || args[0] != "set" {
		return usageError{"expected: keychain set device-token"}
	}
	if contract.KeychainAccount(args[1]) != contract.KeychainDeviceToken {
		return usageError{"the only Keychain item is device-token"}
	}
	v, err := e.secret("Device token: ")
	if err != nil {
		return err
	}
	if err := secrets.ValidateDeviceToken(v); err != nil {
		return err
	}
	if err := owner.Reset(e.paths().StateDir); err != nil {
		return err
	}
	if err := e.Secrets.Set(ctx, contract.KeychainDeviceToken, v); err != nil {
		return err
	}
	e.printf("device token saved in %s\n", secrets.Where(e.Secrets))
	return nil
}

// secret reads one line: without echo on a terminal, else from stdin.
func (e *Env) secret(prompt string) (string, error) {
	if e.Interactive && e.ReadSecret != nil {
		v, err := e.ReadSecret(prompt)
		return strings.TrimSpace(v), err
	}
	if e.in == nil {
		e.in = bufio.NewReader(e.Stdin)
	}
	line, err := e.in.ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no value on stdin")
	}
	return strings.TrimSpace(line), nil
}
