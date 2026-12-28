package routerapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// GetMode is GET /v1/mode.
func (c *Client) GetMode(ctx context.Context) (contract.ModeResponse, error) {
	var out contract.ModeResponse
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/mode", Retry: true}, &out)
	return out, err
}

// SetMode is PUT /v1/mode with the laptop's device token (config.md §3).
func (c *Client) SetMode(ctx context.Context, mode contract.Mode) (contract.ModeResponse, error) {
	var out contract.ModeResponse
	_, err := c.Do(ctx, Request{Method: http.MethodPut, Path: "/v1/mode", Body: contract.SetModeRequest{Mode: mode}, Retry: true}, &out)
	return out, err
}

// ListSessions reads every page of GET /v1/sessions.
func (c *Client) ListSessions(ctx context.Context) ([]contract.SessionSummary, error) {
	var all []contract.SessionSummary
	cursor := ""
	for {
		path := "/v1/sessions"
		if cursor != "" {
			path += "?cursor=" + url.QueryEscape(cursor)
		}
		var page contract.SessionsPage
		if _, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Retry: true}, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Sessions...)
		if page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
			return all, nil
		}
		cursor = *page.NextCursor
	}
}

// Projects is GET /v1/projects: the projects of every space, by space and folder.
func (c *Client) Projects(ctx context.Context) ([]contract.Project, error) {
	out, err := c.ProjectList(ctx)
	return out.Projects, err
}

// ProjectList is the whole answer of the same route, with the folders that the router has closed.
func (c *Client) ProjectList(ctx context.Context) (out contract.ProjectsResponse, err error) {
	_, err = c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/projects", Retry: true}, &out)
	return out, err
}

// EventKeys reads every page of GET /v1/sessions/{id}/event-keys (lease holder only).
func (c *Client) EventKeys(ctx context.Context, sessionID, prefix string) (map[string]contract.EventKeyInfo, error) {
	out := map[string]contract.EventKeyInfo{}
	cursor := ""
	for {
		q := url.Values{}
		if prefix != "" {
			q.Set("prefix", prefix)
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		path := "/v1/sessions/" + url.PathEscape(sessionID) + "/event-keys"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		var page contract.EventKeysPage
		if _, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Retry: true}, &page); err != nil {
			return nil, err
		}
		for _, k := range page.Keys {
			out[k.EventKey] = k
		}
		if page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
			return out, nil
		}
		cursor = *page.NextCursor
	}
}

// Session is GET /v1/sessions/{id}.
func (c *Client) Session(ctx context.Context, sessionID string) (contract.SessionDetail, error) {
	var out contract.SessionDetail
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/sessions/" + url.PathEscape(sessionID), Retry: true}, &out)
	return out, err
}

// BringBack is POST /v1/sessions/{id}/bring-back ("Switch to laptop") with the laptop's device token
// (auth.md §4.3). when is contract.BringBackNow or contract.BringBackTurnEnd ("": no body field, now).
// changed is false when the session is not on the cloud machine (200 {changed:false}).
func (c *Client) BringBack(ctx context.Context, sessionID, when string) (changed bool, session *contract.SessionSummary, err error) {
	var raw struct {
		Session *contract.SessionSummary `json:"session"`
		Changed *bool                    `json:"changed"`
	}
	status, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/sessions/" + url.PathEscape(sessionID) + "/bring-back", Body: contract.BringBackRequest{When: when}}, &raw)
	if err != nil {
		return false, nil, err
	}
	if status == http.StatusOK && raw.Changed != nil && !*raw.Changed {
		return false, raw.Session, nil
	}
	return true, raw.Session, nil
}

// RejectGuard is POST /v1/guards/{id}/reject with this device's token: a guard held for this
// device's own commit (files-api.md §8.8).
func (c *Client) RejectGuard(ctx context.Context, confirmationID string) (contract.GuardConfirmation, error) {
	var out contract.GuardRejectResponse
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/guards/" + url.PathEscape(confirmationID) + "/reject", Body: struct{}{}}, &out)
	return out.Guard, err
}

// Devices is GET /v1/devices.
func (c *Client) Devices(ctx context.Context) ([]contract.Device, error) {
	var out contract.DevicesResponse
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/devices", Retry: true}, &out)
	return out.Devices, err
}

// RotateToken is POST /v1/devices/{id}/rotate-token; the caller stores the new token before using it.
func (c *Client) RotateToken(ctx context.Context, deviceID string) (string, error) {
	var out contract.TokenResponse
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/devices/" + url.PathEscape(deviceID) + "/rotate-token", Body: struct{}{}}, &out)
	return out.Token, err
}

// CreateAdminTokenRequest is POST /v1/admin-token-requests (laptop device token).
func (c *Client) CreateAdminTokenRequest(ctx context.Context, purpose string) (contract.AdminTokenRequest, error) {
	var out contract.AdminTokenRequest
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/admin-token-requests", Body: contract.AdminTokenRequestCreateRequest{Purpose: purpose}}, &out)
	return out, err
}

// GetAdminTokenRequest is GET /v1/admin-token-requests/{id}.
func (c *Client) GetAdminTokenRequest(ctx context.Context, id string) (contract.AdminTokenRequest, error) {
	var out contract.AdminTokenRequest
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/admin-token-requests/" + url.PathEscape(id), Retry: true}, &out)
	return out, err
}

// Ports is GET /v1/ports: what listens on the machines, and every forward.
func (c *Client) Ports(ctx context.Context) (contract.PortsStatus, error) {
	var out contract.PortsStatus
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/ports", Retry: true}, &out)
	return out, err
}

// CreateForward is POST /v1/forwards; the router answers with the forward that exists when there is one.
func (c *Client) CreateForward(ctx context.Context, req contract.CreateForwardRequest) (contract.Forward, error) {
	var out contract.Forward
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/forwards", Body: req, Retry: true}, &out)
	return out, err
}

// DeleteForward is DELETE /v1/forwards/{id}.
func (c *Client) DeleteForward(ctx context.Context, forwardID string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: "/v1/forwards/" + url.PathEscape(forwardID)}, nil)
	return err
}

// Machine is GET /v1/machine.
func (c *Client) Machine(ctx context.Context) (contract.MachineStatus, error) {
	var out contract.MachineStatus
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/machine", Retry: true}, &out)
	return out, err
}

// MachineSizes is GET /v1/machine/sizes.
func (c *Client) MachineSizes(ctx context.Context) (contract.MachineSizesResponse, error) {
	var out contract.MachineSizesResponse
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/machine/sizes", Retry: true}, &out)
	return out, err
}

// StartMachine is POST /v1/machine/start (owner: needs an admin token client).
func (c *Client) StartMachine(ctx context.Context) (contract.MachineStatus, error) {
	var out contract.MachineStatus
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/machine/start", Body: struct{}{}}, &out)
	return out, err
}

// StopMachine is POST /v1/machine/stop (owner); without force the router answers 409 machine_busy
// while turns run on the machine.
func (c *Client) StopMachine(ctx context.Context, force bool) (contract.MachineStatus, error) {
	var out contract.MachineStatus
	body := contract.MachineStopRequest{}
	if force {
		body.Force = &force
	}
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/machine/stop", Body: body}, &out)
	return out, err
}

// ResizeMachine is POST /v1/machine/resize (owner); machine_busy as for StopMachine.
func (c *Client) ResizeMachine(ctx context.Context, size contract.SizeID, force bool) (contract.MachineStatus, error) {
	var out contract.MachineStatus
	body := contract.MachineResizeRequest{Size: size}
	if force {
		body.Force = &force
	}
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/v1/machine/resize", Body: body}, &out)
	return out, err
}
