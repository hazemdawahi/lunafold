package routerapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of a server's power (power.md §8.5, §14), with the token of a computer that has adopted the server. A stop
// and a start are safe to repeat, but a repeated one can answer what the first one did, so nothing here asks twice.

// StopServer is POST /v1/machines/{id}/stop. It returns when the router took the order, not when the server is off.
func (c *Client) StopServer(ctx context.Context, machineID string, r contract.PowerStopRequest) error {
	return c.power(ctx, http.MethodPost, "/v1/machines/"+url.PathEscape(machineID)+"/stop", r)
}

// StartServer is POST /v1/machines/{id}/start.
func (c *Client) StartServer(ctx context.Context, machineID string) error {
	return c.power(ctx, http.MethodPost, "/v1/machines/"+url.PathEscape(machineID)+"/start", struct{}{})
}

// PutStartKey is PUT /v1/devices/{id}/start-key.
func (c *Client) PutStartKey(ctx context.Context, machineID string, key contract.StartKeyRequest) error {
	return c.power(ctx, http.MethodPut, "/v1/devices/"+url.PathEscape(machineID)+"/start-key", key)
}

func (c *Client) power(ctx context.Context, method, path string, body any) error {
	_, err := c.Do(ctx, Request{Method: method, Path: path, Body: body}, nil)
	return err
}

// StartKey is GET /v1/devices/{id}/start-key.
func (c *Client) StartKey(ctx context.Context, machineID string) (contract.StartKeyStatus, error) {
	var out contract.StartKeyStatus
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/devices/" + url.PathEscape(machineID) + "/start-key", Retry: true}, &out)
	return out, err
}
