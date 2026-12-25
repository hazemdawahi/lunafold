//go:build !darwin

package forwards

import (
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// checkEvery only serves the forwards that nobody uses, 24 times in the time that ends one: no other program can take a
// port here.
var checkEvery = contract.ForwardIdleCloseHours * time.Hour / 24

// taken: Linux refuses the plain bind beside another program's, and refuses that program beside ours.
func taken(int) bool { return false }
