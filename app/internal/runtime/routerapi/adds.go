package routerapi

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The calls of an add (auth.md §3.1, machine.md §6.7).

// Status is GET /v1/status.
func (c *Client) Status(ctx context.Context) (contract.DeploymentStatus, error) {
	var out contract.DeploymentStatus
	_, _, err := c.ask(ctx, Request{Method: http.MethodGet, Path: "/v1/status", Retry: true}, &out)
	return out, err
}

// NewServerCode is POST /v1/enrollment-codes with a computer's token: a code that lets the server at address in, and never
// one that the hub has. It is asked for again after a lost answer, since a newer code for an address ends the older one.
// wholeFolder: the owner said yes to the whole folder on it (whole-folder.md §1); without it the server waits for that yes.
func (c *Client) NewServerCode(ctx context.Context, name, address string, wholeFolder bool) (contract.EnrollmentCodeResponse, error) {
	req := contract.CreateEnrollmentCodeRequest{Kind: "machine", For: contract.EnrollForNew, Via: contract.AddViaSSH, Name: name, Address: address, WholeFolder: wholeFolder}
	var out contract.EnrollmentCodeResponse
	_, _, err := c.ask(ctx, Request{Method: http.MethodPost, Path: "/v1/enrollment-codes", Body: req, Retry: true}, &out)
	if err == nil && !strings.HasPrefix(out.Code, contract.TokenPrefixEnrollmentCode) {
		err = errors.New("the hub's answer holds no code")
	}
	return out, err
}

// WholeFolder is POST /v1/devices/{id}/whole-folder with a computer's token: the owner's yes to the whole folder on a server that
// waits for it.
func (c *Client) WholeFolder(ctx context.Context, deviceID string) error {
	_, _, err := c.ask(ctx, Request{Method: http.MethodPost, Path: "/v1/devices/" + url.PathEscape(deviceID) + "/whole-folder", Retry: true}, nil)
	return err
}

// AddStopped is POST /v1/adds/{id}/stopped with a computer's token: its add ended, and nothing is at work on the server.
func (c *Client) AddStopped(ctx context.Context, addID string) error {
	_, _, err := c.ask(ctx, Request{Method: http.MethodPost, Path: "/v1/adds/" + url.PathEscape(addID) + "/stopped", Retry: true}, nil)
	return err
}

// EnrollAnswer is what the hub says to a server with a claim: Server once it is in (201), Waiting while the owner has not
// answered (202).
type EnrollAnswer struct {
	Server  *contract.EnrollResponse
	Waiting *contract.EnrollWaitingResponse
	// At is the hub's own clock at its answer, a refusal too; zero when it did not say.
	At time.Time
}

// EnrollServer is POST /v1/enroll with a claim, once: the caller asks again.
func (c *Client) EnrollServer(ctx context.Context, req contract.EnrollRequest) (EnrollAnswer, error) {
	var out struct {
		contract.EnrollResponse
		contract.EnrollWaitingResponse
	}
	status, at, err := c.ask(ctx, Request{Method: http.MethodPost, Path: "/v1/enroll", Body: req, NoAuth: true}, &out)
	switch {
	case err != nil:
		return EnrollAnswer{At: at}, err
	case status == http.StatusAccepted:
		return EnrollAnswer{Waiting: &out.EnrollWaitingResponse, At: at}, nil
	}
	return EnrollAnswer{Server: &out.EnrollResponse, At: at}, nil
}

// ask is Do for an add. Only JSON counts as an answer of the hub, or a 204 where out is nil, and at is the hub's clock in
// it. Where the hub names a time to wait, such as the end of a day whose quota is used up, its answer comes back at once: a
// person waits for it.
func (c *Client) ask(ctx context.Context, req Request, out any) (status int, at time.Time, err error) {
	client, call, sleep := *c.httpClient(), *c, c.Sleep
	hub := &hubOnly{next: client.Transport, silent: out == nil}
	client.Transport, call.HTTP = hub, &client
	if sleep == nil {
		sleep = sleepCtx
	}
	call.Sleep = func(ctx context.Context, d time.Duration) error {
		if d > contract.ReconnectBaseMs*contract.ReconnectFactor*time.Millisecond { // longer than Do's own pauses
			return context.DeadlineExceeded
		}
		return sleep(ctx, d)
	}
	status, err = call.Do(ctx, req, out)
	return status, hub.at, err
}

// hubOnly lets only JSON through: the page of a hotel's network, or Cloudflare's own, says nothing about the hub.
type hubOnly struct {
	next   http.RoundTripper
	silent bool // a 204 is an answer
	at     time.Time
}

func (h *hubOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	next := h.next
	if next == nil {
		next = http.DefaultTransport
	}
	resp, err := next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "application/json" && !(h.silent && resp.StatusCode == http.StatusNoContent) {
		resp.Body.Close()
		return nil, fmt.Errorf("a page that is not the hub's (HTTP %d)", resp.StatusCode)
	}
	h.at, _ = http.ParseTime(resp.Header.Get("Date"))
	return resp, nil
}
