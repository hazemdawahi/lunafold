package cli

import (
	"context"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Setup calls `lunafold hooks uninstall` at an update of a computer whose earlier version put hooks there. Nobody asked to give up
// the older conversations, and this version never sets the number again, so it has to stay (agents.md §4.7).
func TestAnUpdateKeepsTheOldConversations(t *testing.T) {
	r := newRig(t, true)
	rel := &releaser{Adapter: r.adapter}
	e, _, errOut := r.env("", "hooks", "uninstall")
	e.Environ = nil // as people get it
	e.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return rel, nil }
	if code := Run(context.Background(), e); code != 0 {
		t.Fatalf("exit %d, %s", code, errOut)
	}
	if rel.released != 0 {
		t.Fatal("cleanupPeriodDays goes back to 30 days: Claude Code deletes the older conversations, which may be here only")
	}
}
