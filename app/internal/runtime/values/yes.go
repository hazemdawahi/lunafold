package values

import (
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// allowed reports whether one of the yeses that the router handed over lets the machine with this key have the project's
// values: a statement in the one form, for this deployment, that covers the project, and signed by the owner where this
// device can check that (values.md §5.3, §5.5, §6.1).
func allowed(yeses []contract.ValuesYes, deploymentID string, check OwnerCheck, p contract.ValuesProject, deviceID, sealKey string) bool {
	return slices.ContainsFunc(yeses, func(y contract.ValuesYes) bool {
		s, err := contract.ParseValuesYesStatement(y.Statement)
		return err == nil && s.DeploymentID == deploymentID && (check == nil || check(y) == nil) && s.Covers(p, deviceID, sealKey)
	})
}
