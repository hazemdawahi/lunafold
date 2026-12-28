package routerapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of a folder that is kept on one computer (files-api.md §6.2). They are the only ones that name one.

// CloseFolder is PUT /v1/ns/{ns}/keep/{id}.
func (c *Client) CloseFolder(ctx context.Context, spaceID, id string, req contract.KeepRequest) (contract.KeepResponse, error) {
	var out contract.KeepResponse
	_, err := c.Do(ctx, Request{Method: http.MethodPut, Path: keepPath(spaceID, id), Body: req, Retry: true}, &out)
	return out, err
}

// OpenFolder is DELETE /v1/ns/{ns}/keep/{id}.
func (c *Client) OpenFolder(ctx context.Context, spaceID, id string) (contract.KeepResponse, error) {
	var out contract.KeepResponse
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: keepPath(spaceID, id), Retry: true}, &out)
	return out, err
}

// Data is GET /v1/data: the big files of a space.
func (c *Client) Data(ctx context.Context, spaceID string) (contract.DataView, error) {
	var out contract.DataView
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/data?" + url.Values{"spaceId": {spaceID}}.Encode(), Retry: true}, &out)
	return out, err
}

func keepPath(spaceID, id string) string {
	return "/v1/ns/" + url.PathEscape(spaceID) + "/keep/" + url.PathEscape(id)
}
