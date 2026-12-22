//go:build linux

package hostfacts

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The loopback interface has no such setting; without NET_ADMIN the kernel does not say.
func TestWakeOfTheLoopback(t *testing.T) {
	if got := wake("lo"); got != contract.WakeNo && got != contract.WakeUnknown {
		t.Errorf("lo: %s", got)
	}
	if got := wake("no-such-card"); got != contract.WakeUnknown {
		t.Errorf("no such card: %s", got)
	}
}
