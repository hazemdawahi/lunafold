package claude

import (
	"path"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a server tells its agents stays there: the file is no part of what syncs (machine.md §7.12).
func TestTheMachineFileNeverSyncs(t *testing.T) {
	e := newEnv(t, contract.DeviceMachine, nil)
	if got := path.Dir(e.a.MachineFile()); got != "/etc/claude-code" {
		t.Errorf("it is in %s, which is not where Claude Code reads for a whole Linux machine", got)
	}
	shared, err := e.a.SharedAndConfigMap(t.Context(), []contract.LocalSpace{{SpaceID: "spc_a", Path: e.space, Name: "app"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range shared {
		if strings.HasPrefix(f.DevicePath, "/etc/") {
			t.Errorf("it syncs %s", f.DevicePath)
		}
	}
}
