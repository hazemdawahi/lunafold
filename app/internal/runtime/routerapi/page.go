package routerapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var setupCode = regexp.MustCompile(`^` + contract.TokenPrefixSetupCode + `[A-Za-z0-9_-]{43}$`)

// SetupCode is POST /v1/setup-codes: a code with which one browser makes a passkey for the page (auth.md §3, §13.1). It opens the hub
// for whoever has it: it goes to that browser alone, never into a log, an error or an output. The address that the hub names
// beside it is left where it is.
func (c *Client) SetupCode(ctx context.Context) (string, error) {
	var out contract.SetupCodeResponse
	if _, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/setup-codes", Body: struct{}{}}, &out); err != nil {
		return "", err
	}
	if !setupCode.MatchString(out.Code) {
		return "", errors.New("routerapi: the answer to POST /v1/setup-codes has no setup code")
	}
	return out.Code, nil
}
