package owner

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Check verifies a signed statement of the owner that is not his yes to modes, such as a yes to a project's values
// (values.md §5.5): it names the deployment of this device's first contact and the passkey passkeyID, which signed it on
// a page of the router (signed). It reads the record at each call, since Reset and Apply change it, and a device without
// one takes no statement. The statement's own form is the caller's to check.
func (r *Record) Check(statement, passkeyID, clientDataJSON, authenticatorData, signature string) error {
	if r == nil {
		return errUnknownPasskey
	}
	rec, _, err := r.load()
	if err != nil {
		return fmt.Errorf("owner.json cannot be read: %w", err)
	}
	if rec == nil {
		return errUnknownPasskey
	}
	var s struct {
		DeploymentID string `json:"deploymentId"`
		PasskeyID    string `json:"passkeyId"`
	}
	if err := json.Unmarshal([]byte(statement), &s); err != nil {
		return err
	}
	if s.PasskeyID != passkeyID {
		return errors.New("it names another passkey")
	}
	signed := contract.OwnerYes{Statement: statement, ClientDataJSON: clientDataJSON, AuthenticatorData: authenticatorData, Signature: signature}
	return rec.signed(signed, s.DeploymentID, passkeyID, r.host)
}
