package routerapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of environment values (values.md §4.3). A router from before them answers 404, or 405 where it knows the path
// for another method.

// Values is GET /v1/values: names, versions and yeses, never bytes.
func (c *Client) Values(ctx context.Context) (contract.ValuesView, error) {
	var out contract.ValuesView
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/values", Retry: true}, &out)
	return out, err
}

// PutValuesFile is PUT /v1/values/files. It is tried again after a lost answer: the same copy once more is stored too.
func (c *Client) PutValuesFile(ctx context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error) {
	var out contract.PutValuesFileResponse
	_, err := c.Do(ctx, Request{Method: http.MethodPut, Path: "/v1/values/files", Body: req, Retry: true}, &out)
	return out, err
}

// ForgetValues is DELETE /v1/values/files: the router deletes what it knows of the files of exactly this project, or with a
// name of that one (values.md §4.6).
func (c *Client) ForgetValues(ctx context.Context, spaceID, root, name string) error {
	q := url.Values{"spaceId": {spaceID}, "root": {root}}
	if name != "" {
		q.Set("name", name)
	}
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: "/v1/values/files?" + q.Encode(), Retry: true}, nil)
	return err
}

// MyValues is GET /v1/values/mine (machine): the files this machine may have, and those whose yes ended.
func (c *Client) MyValues(ctx context.Context) (contract.MyValuesResponse, error) {
	var out contract.MyValuesResponse
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/values/mine", Retry: true}, &out)
	return out, err
}

// MyValuesCopy is GET /v1/values/mine/copy (machine): the sealed bytes of one file.
func (c *Client) MyValuesCopy(ctx context.Context, f contract.ValuesFileRef) (contract.MyValuesCopy, error) {
	var out contract.MyValuesCopy
	q := url.Values{"spaceId": {f.SpaceID}, "root": {f.Root}, "name": {f.Name}}
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/values/mine/copy?" + q.Encode(), Retry: true}, &out)
	return out, err
}
