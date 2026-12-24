package values

import (
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// allowed reports whether one of the yeses that the router handed over lets the machine with this key have the project's
// values: a statement in the one form, for this deployment, that covers the project, and signed by the owner as this
// device checks it (values.md §5.3, §5.5, §6.1). A device that cannot check takes none.
func allowed(yeses []contract.ValuesYes, deploymentID string, check OwnerCheck, p contract.ValuesProject, deviceID, sealKey string) bool {
	return check != nil && slices.ContainsFunc(yeses, func(y contract.ValuesYes) bool {
		s, err := contract.ParseValuesYesStatement(y.Statement)
		return err == nil && s.DeploymentID == deploymentID && check(y) == nil && s.Covers(p, deviceID, sealKey)
	})
}
