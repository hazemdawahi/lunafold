package cli

import (
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ownerOf: only root on a server asks.
func ownerOf(os.FileInfo) *contract.FileOwner { return nil }
