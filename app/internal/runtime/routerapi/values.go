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

// ForgetValuesAll is that for a whole project with the copies for the recovery code: only `lunafold values forget` does it.
func (c *Client) ForgetValuesAll(ctx context.Context, spaceID, root string) error {
	q := url.Values{"spaceId": {spaceID}, "root": {root}, "recovery": {"1"}}
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: "/v1/values/files?" + q.Encode(), Retry: true}, nil)
	return err
}

// MyValues is GET /v1/values/mine: the files that this device may have, and on a machine those whose yes ended. lists are the
// projects that a machine has, by space, so that the router names no other one (values.md §6.1); nil: it has everything.
func (c *Client) MyValues(ctx context.Context, lists map[string][]string) (contract.MyValuesResponse, error) {
	var out contract.MyValuesResponse
	path := "/v1/values/mine"
	if lists != nil {
		path += "?within=" + url.QueryEscape(contract.WithinLists(lists))
	}
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Retry: true}, &out)
	return out, err
}

// MyValuesCopy is GET /v1/values/mine/copy: the sealed bytes of one file.
func (c *Client) MyValuesCopy(ctx context.Context, f contract.ValuesFileRef) (contract.MyValuesCopy, error) {
	var out contract.MyValuesCopy
	q := url.Values{"spaceId": {f.SpaceID}, "root": {f.Root}, "name": {f.Name}}
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/values/mine/copy?" + q.Encode(), Retry: true}, &out)
	return out, err
}

// RecoveryValues is GET /v1/values/recovery: the copies that only the recovery code opens, a few at a time (values.md §12.3).
// after is the Next of the answer before, "" at first.
func (c *Client) RecoveryValues(ctx context.Context, after string) (contract.RecoveryCopies, error) {
	var out contract.RecoveryCopies
	path := "/v1/values/recovery"
	if after != "" {
		path += "?" + url.Values{"after": {after}}.Encode()
	}
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Retry: true}, &out)
	return out, err
}

// HaveValues is POST /v1/values/mine/have: these files are on this computer's disk, and it is done with those that ended
// (values.md §10.5).
func (c *Client) HaveValues(ctx context.Context, req contract.ValuesHaveRequest) error {
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/values/mine/have", Body: req, Retry: true}, nil)
	return err
}

// RefuseValues is POST /v1/values/refused: this computer cannot check the yes that names a computer's key (values.md §10.2).
func (c *Client) RefuseValues(ctx context.Context, deviceID, sealKey string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/values/refused", Body: contract.ValuesRefusedRequest{DeviceID: deviceID, SealKey: sealKey}, Retry: true}, nil)
	return err
}

// AllowValues is POST /v1/values/hold/end: the values of another computer wait no longer (values.md §10.3).
func (c *Client) AllowValues(ctx context.Context, deviceID string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/values/hold/end", Body: contract.ValuesHoldEndRequest{DeviceID: deviceID}, Retry: true}, nil)
	return err
}
