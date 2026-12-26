package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// joinAnswer is what `lunafold join-check` prints. Result is "ok", "wrong_number" or "false".
type joinAnswer struct {
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	// OldTokenSha256 comes with "ok" when this computer has a device token from before, for contract.JoinDeviceRequest.
	OldTokenSha256 string `json:"oldTokenSha256,omitempty"`
}

// runJoinCheck is `lunafold join-check`, which only setup calls: it reads an owner.Join on stdin and checks the owner's
// yes for this computer (auth.md §4.7). It exits 0 for "ok" alone. Then the passkeys of that answer are the ones this
// computer trusts, when it trusts none yet: `keychain set device-token` forgets them, so setup asks again after it. The seal
// key that setup made is this computer's from then on (values.md §10.1).
func runJoinCheck(ctx context.Context, e *Env, args []string) error {
	if len(args) > 0 || e.Interactive {
		return usageError{"expected one JSON object on stdin and no arguments"}
	}
	raw, err := io.ReadAll(e.Stdin)
	if err != nil {
		return err
	}
	var j owner.Join
	if err := decodeJSON(raw, &j); err != nil {
		return usageError{"stdin is not the JSON object it should be"} // the error could show a part of it
	}
	s, err := j.Check(e.Now())
	if err != nil {
		a := joinAnswer{Result: "false", Reason: err.Error()}
		if errors.Is(err, owner.ErrWrongNumber) {
			a.Result = "wrong_number"
		}
		return errors.Join(e.printJSON(a), errSilent)
	}
	if err := owner.KeepJoined(e.paths().StateDir, s.DeploymentID, j.Passkeys); err != nil {
		return fmt.Errorf("the owner's passkeys were not kept: %w", err)
	}
	if j.SealPrivate != "" {
		if err := values.KeepKey(e.paths().StateDir, j.SealPrivate); err != nil {
			return fmt.Errorf("this computer's seal key was not kept: %w", err)
		}
	}
	a := joinAnswer{Result: "ok"}
	if token, err := e.Secrets.Get(ctx, contract.KeychainDeviceToken); err == nil {
		sum := sha256.Sum256([]byte(token))
		a.OldTokenSha256 = hex.EncodeToString(sum[:])
	}
	return e.printJSON(a)
}
