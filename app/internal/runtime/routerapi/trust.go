package routerapi

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of the lists of machines (trust.md §10.2, §11.1). Nothing that they answer is believed: signing checks it.

// Lists is GET /v1/trust: those with a number above after, in order. more: ask again after the last of them.
func (c *Client) Lists(ctx context.Context, after int64) (lists []contract.Signed, more bool, err error) {
	var out struct {
		Lists []contract.Signed `json:"lists"`
		More  bool              `json:"more"`
	}
	_, err = c.Do(ctx, Request{Method: http.MethodGet, Path: fmt.Sprintf("/v1/trust?after=%d", after), Retry: true}, &out)
	return out.Lists, out.More, err
}

// PutList is PUT /v1/trust/{n}. The very same list once more is good too, so a lost answer costs nothing.
func (c *Client) PutList(ctx context.Context, l contract.Signed) error {
	_, err := c.Do(ctx, Request{Method: http.MethodPut, Path: fmt.Sprintf("/v1/trust/%d", l.List), Body: l, Retry: true}, nil)
	return err
}

// TrustToken is POST /v1/trust/token: the device token of the machine whose day key signed.
func (c *Client) TrustToken(ctx context.Context, req contract.Signed) (string, error) {
	var out struct {
		Token string `json:"token"`
	}
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/trust/token", Body: req, NoAuth: true}, &out)
	return out.Token, err
}
