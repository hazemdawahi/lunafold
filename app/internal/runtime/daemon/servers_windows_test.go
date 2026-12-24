package daemon

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A Windows PC runs no provider's tool (D-762), and one sentence says so.
func TestAPCStopsNoServer(t *testing.T) {
	_, err := (&servers{}).find("dev_01j000000000000000000000aa")
	if !contract.IsCode(err, contract.CodeNotSupported) || !strings.Contains(err.Error(), "a Windows PC cannot stop or start a server") {
		t.Fatalf("%v", err)
	}
}
