//go:build !linux

package trust

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// As makes a list. Only a Linux server has a runner that is another user than the agent.
func As(_, _ int, look func() (contract.FolderTrust, error)) (contract.FolderTrust, error) {
	return look()
}
