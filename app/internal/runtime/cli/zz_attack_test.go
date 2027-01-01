package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// 20 files of the folder do not sync, and the line about what was kept comes behind them.
func TestZZTheLineBehindTwentyProblems(t *testing.T) {
	sp := contract.DaemonSpaceStatus{SpaceID: "spc_1", Path: "/Users/sam/dev", State: contract.SyncIdle}
	n := int64(20)
	sp.ProblemCount = &n
	for i := range 20 {
		sp.Problems = append(sp.Problems, contract.SyncProblem{Path: fmt.Sprintf("big-%02d.bin", i), Code: contract.CodeTooLarge})
	}
	const line = "13 files here have newer versions now."
	st := contract.DaemonStatus{DeviceID: "dev_1", Router: contract.DaemonRouterStatus{Connected: true}, Spaces: []contract.DaemonSpaceStatus{sp},
		Warnings: []contract.Warning{{Code: contract.WarnChangeNotUsed, Message: line, Details: map[string]any{"spaceId": "spc_1", "reason": "replaced", "count": 13}}}}
	var out bytes.Buffer
	(&Env{Stdout: &out, Home: "/Users/sam", Now: time.Now}).printStatus(st, nil)
	t.Logf("\n%s", out.String())
	if !strings.Contains(out.String(), line) {
		t.Error("the line is not on the screen, and status says that the person saw it")
	}
}
