package runner

import (
	"os/exec"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// asUser changes nothing: a server runs Linux.
func asUser(*exec.Cmd, *contract.FileOwner) {}
