package daemon

import (
	"context"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A Windows PC forwards no port (D-529), and one sentence says so.
func TestAPCOpensNoPort(t *testing.T) {
	c, _ := newEnv(t).start(t)
	if _, err := c.OpenPort(context.Background(), 3000); !contract.IsCode(err, contract.CodeNotSupported) || err.(*contract.Error).Message != "a Windows PC cannot open a port of a server: use a Mac or Linux computer" {
		t.Errorf("%v", err)
	}
}
