package statustext

import (
	"errors"
	"fmt"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestWhy(t *testing.T) {
	for want, err := range map[string]error{
		"your hub does not have this": fmt.Errorf("the values: %w", contract.HubError(contract.ErrorBody{Code: contract.CodeNotFound, Message: "no such namespace"}, 404)),
		TakenOff:                      contract.NewError(contract.CodeUnauthorized, "the device token is not valid"),
		"no room on this disk":        errors.New("no room on this disk"),
	} {
		if got := Why(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}
