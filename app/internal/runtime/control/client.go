package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Client talks to the daemon over its control socket.
type Client struct {
	Socket string
	HTTP   *http.Client
}

// NewClient returns a client for the socket at path.
func NewClient(path string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
		DisableCompression: true,
	}
	return &Client{Socket: path, HTTP: &http.Client{Transport: tr}}
}

// ErrDaemonDown reports that nothing listens on the socket.
var ErrDaemonDown = errors.New("the Lunafold daemon is not running")

// Do sends one request; out (when non-nil) receives the JSON reply. Non-2xx replies become
// *contract.Error; a missing socket becomes ErrDaemonDown.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if raw, ok := body.(json.RawMessage); ok {
		rd = bytes.NewReader(raw)
	} else if body != nil {
		raw, err := contract.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://lunafold"+path, rd)
	if err != nil {
		return err
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		if isDown(err) {
			return ErrDaemonDown
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return decodeError(res)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func isDown(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "connect: no such file or directory") || strings.Contains(s, "connect: connection refused")
}

func decodeError(res *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var body contract.ErrorResponse
	if json.Unmarshal(data, &body) == nil && body.Error.Code != "" {
		return contract.ErrorFromBody(body.Error, res.StatusCode)
	}
	return contract.Errorf(contract.CodeInternal, "daemon answered %d", res.StatusCode)
}

// Stream reads a text/event-stream response; fn gets each event's name and data until it returns
// an error, the stream ends (nil) or ctx ends.
func (c *Client) Stream(ctx context.Context, path string, fn func(event string, data []byte) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://lunafold"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	res, err := c.HTTP.Do(req)
	if err != nil {
		if isDown(err) {
			return ErrDaemonDown
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return decodeError(res)
	}
	return readSSE(res.Body, fn)
}

func readSSE(r io.Reader, fn func(string, []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	var name string
	var data []byte
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if name != "" || len(data) > 0 {
				if name == "" {
					name = "message"
				}
				if err := fn(name, data); err != nil {
					return err
				}
			}
			name, data = "", nil
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			d := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, d...)
		}
	}
	return sc.Err()
}

// Status is GET /v1/status.
func (c *Client) Status(ctx context.Context) (contract.DaemonStatus, error) {
	var st contract.DaemonStatus
	err := c.Do(ctx, http.MethodGet, "/v1/status", nil, &st)
	return st, err
}

// Back is GET /v1/back.
func (c *Client) Back(ctx context.Context) (Back, error) {
	var b Back
	err := c.Do(ctx, http.MethodGet, "/v1/back", nil, &b)
	return b, err
}

// BackLook is GET /v1/back/look.
func (c *Client) BackLook(ctx context.Context) ([]LookItem, error) {
	var out LookList
	err := c.Do(ctx, http.MethodGet, "/v1/back/look", nil, &out)
	return out.Items, err
}

// BackLookYes and BackLookNot are POST /v1/back/look.
func (c *Client) BackLookYes(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodPost, "/v1/back/look", LookAnswer{ID: id}, nil)
}

func (c *Client) BackLookNot(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodPost, "/v1/back/look", LookAnswer{ID: id, Not: true}, nil)
}

// SetMode is PUT /v1/mode.
func (c *Client) SetMode(ctx context.Context, mode contract.Mode) (contract.ModeResponse, error) {
	var res contract.ModeResponse
	err := c.Do(ctx, http.MethodPut, "/v1/mode", contract.SetModeRequest{Mode: mode}, &res)
	return res, err
}

// Sessions is GET /v1/sessions.
func (c *Client) Sessions(ctx context.Context) ([]contract.SessionSummary, error) {
	var res contract.LocalSessionsResponse
	err := c.Do(ctx, http.MethodGet, "/v1/sessions", nil, &res)
	return res.Sessions, err
}

// Hook is POST /v1/hooks/{event} with the raw hook input.
func (c *Client) Hook(ctx context.Context, event string, input []byte) (contract.HookReply, error) {
	var res contract.HookReply
	err := c.Do(ctx, http.MethodPost, "/v1/hooks/"+event, json.RawMessage(input), &res)
	return res, err
}

// Flush is POST /v1/sync/flush of one space, or of all.
func (c *Client) Flush(ctx context.Context, namespace *string) (map[string]int64, error) {
	res, err := c.FlushFolder(ctx, contract.FlushRequest{Namespace: namespace})
	return res.Heads, err
}

// FlushFolder is POST /v1/sync/flush with all that it can ask.
func (c *Client) FlushFolder(ctx context.Context, r contract.FlushRequest) (contract.FlushResponse, error) {
	var res contract.FlushResponse
	err := c.Do(ctx, http.MethodPost, "/v1/sync/flush", r, &res)
	return res, err
}

// Applied is GET /v1/sync/applied.
func (c *Client) Applied(ctx context.Context, namespace, folder string) (contract.AppliedResponse, error) {
	var res contract.AppliedResponse
	err := c.Do(ctx, http.MethodGet, "/v1/sync/applied?"+url.Values{"namespace": {namespace}, "folder": {folder}}.Encode(), nil, &res)
	return res, err
}

// Results is POST /v1/sync/results.
func (c *Client) Results(ctx context.Context, r contract.SyncResultsRequest) (contract.SyncResultsResponse, error) {
	var res contract.SyncResultsResponse
	err := c.Do(ctx, http.MethodPost, "/v1/sync/results", r, &res)
	return res, err
}

// Pause is POST /v1/sync/pause for a time of its own.
func (c *Client) Pause(ctx context.Context, spaceID *string, length time.Duration) error {
	ms := length.Milliseconds()
	return c.Do(ctx, http.MethodPost, "/v1/sync/pause", contract.SyncPauseRequest{SpaceID: spaceID, ForMs: &ms}, nil)
}

// SyncControl is POST /v1/sync/{pause,resume,rescan,read,seen}. A pause has the contract's time then.
func (c *Client) SyncControl(ctx context.Context, action string, spaceID *string) error {
	return c.Do(ctx, http.MethodPost, "/v1/sync/"+action, contract.SpaceScopeRequest{SpaceID: spaceID}, nil)
}

// RejectGuard is POST /v1/sync/reject.
func (c *Client) RejectGuard(ctx context.Context, confirmationID string) (contract.GuardConfirmation, error) {
	var res contract.GuardRejectResponse
	err := c.Do(ctx, http.MethodPost, "/v1/sync/reject", contract.GuardRejectRequest{ConfirmationID: confirmationID}, &res)
	return res.Guard, err
}

// HeldDeletes is GET /v1/sync/deletes.
func (c *Client) HeldDeletes(ctx context.Context) ([]contract.HeldDeletes, error) {
	var res contract.HeldDeletesResponse
	err := c.Do(ctx, http.MethodGet, "/v1/sync/deletes", nil, &res)
	return res.Deletes, err
}

// AnswerDeletes is POST /v1/sync/deletes.
func (c *Client) AnswerDeletes(ctx context.Context, a contract.HeldDeletesAnswer) (contract.HeldDeletesDone, error) {
	var res contract.HeldDeletesDone
	err := c.Do(ctx, http.MethodPost, "/v1/sync/deletes", a, &res)
	return res, err
}

// Ports is GET /v1/ports.
func (c *Client) Ports(ctx context.Context) (contract.PortsStatus, error) {
	var res contract.PortsStatus
	err := c.Do(ctx, http.MethodGet, "/v1/ports", nil, &res)
	return res, err
}

// OpenPort is POST /v1/ports/open.
func (c *Client) OpenPort(ctx context.Context, port int) (contract.Forward, error) {
	var res contract.Forward
	err := c.Do(ctx, http.MethodPost, "/v1/ports/open", contract.PortRequest{Port: port}, &res)
	return res, err
}

// ClosePort is POST /v1/ports/close.
func (c *Client) ClosePort(ctx context.Context, port int) error {
	return c.Do(ctx, http.MethodPost, "/v1/ports/close", contract.PortRequest{Port: port}, nil)
}

// Doctor is POST /v1/doctor.
func (c *Client) Doctor(ctx context.Context) ([]contract.DoctorCheck, error) {
	var res contract.DoctorResponse
	err := c.Do(ctx, http.MethodPost, "/v1/doctor", nil, &res)
	return res.Checks, err
}

// Whose is GET /v1/servers/{id}/whose.
func (c *Client) Whose(ctx context.Context, machineID string) (Whose, error) {
	var at Whose
	err := c.Do(ctx, http.MethodGet, "/v1/servers/"+url.PathEscape(machineID)+"/whose", nil, &at)
	return at, err
}

// SayMine is POST /v1/servers/{id}/whose.
func (c *Client) SayMine(ctx context.Context, machineID string, saw Whose) error {
	return c.Do(ctx, http.MethodPost, "/v1/servers/"+url.PathEscape(machineID)+"/whose", saw, nil)
}

// BringValues is POST /v1/values/bring.
func (c *Client) BringValues(ctx context.Context) (Brought, error) {
	var came Brought
	err := c.Do(ctx, http.MethodPost, "/v1/values/bring", nil, &came)
	return came, err
}

// Projects is GET /v1/projects.
func (c *Client) Projects(ctx context.Context) ([]contract.LocalProject, error) {
	var res contract.LocalProjects
	err := c.Do(ctx, http.MethodGet, "/v1/projects", nil, &res)
	return res.Projects, err
}

// KeepProject is POST /v1/projects/keep.
func (c *Client) KeepProject(ctx context.Context, r contract.LocalProjectRequest) (contract.KeepAnswer, error) {
	var a contract.KeepAnswer
	err := c.Do(ctx, http.MethodPost, "/v1/projects/keep", r, &a)
	return a, err
}

// SyncAgain is POST /v1/projects/sync-again.
func (c *Client) SyncAgain(ctx context.Context, r contract.LocalProjectRequest) error {
	return c.Do(ctx, http.MethodPost, "/v1/projects/sync-again", r, nil)
}

// BringIcon is POST /v1/icon.
func (c *Client) BringIcon(ctx context.Context) error {
	return c.Do(ctx, http.MethodPost, "/v1/icon", nil, nil)
}

// Shutdown is POST /v1/shutdown.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.Do(ctx, http.MethodPost, "/v1/shutdown", nil, nil)
}

// RegisterWrapper is POST /v1/wrapper.
func (c *Client) RegisterWrapper(ctx context.Context, h contract.WrapperHello) (string, error) {
	var res contract.WrapperRegistered
	err := c.Do(ctx, http.MethodPost, "/v1/wrapper", h, &res)
	return res.WrapperID, err
}

// WrapperState is POST /v1/wrapper/{id}/state.
func (c *Client) WrapperState(ctx context.Context, id string, r contract.WrapperStateReport) error {
	return c.Do(ctx, http.MethodPost, "/v1/wrapper/"+id+"/state", r, nil)
}

// UnregisterWrapper is DELETE /v1/wrapper/{id}.
func (c *Client) UnregisterWrapper(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodDelete, "/v1/wrapper/"+id, nil, nil)
}

// TestPower and TestNetwork drive the test-only routes (LUNAFOLD_TEST_HOOKS=1).
func (c *Client) TestPower(ctx context.Context, kind contract.PowerEventKind) error {
	return c.Do(ctx, http.MethodPost, "/v1/test/power", map[string]any{"event": kind}, nil)
}

func (c *Client) TestNetwork(ctx context.Context, online bool) error {
	return c.Do(ctx, http.MethodPost, "/v1/test/network", map[string]any{"online": online}, nil)
}

// Reviews is GET /v1/review.
func (c *Client) Reviews(ctx context.Context) ([]ReviewItem, error) {
	var out ReviewList
	err := c.Do(ctx, http.MethodGet, "/v1/review", nil, &out)
	return out.Items, err
}

// ReviewChange is GET /v1/review/change.
func (c *Client) ReviewChange(ctx context.Context, namespace, path string) (out ReviewChange, err error) {
	err = c.Do(ctx, http.MethodGet, "/v1/review/change?"+url.Values{"namespace": {namespace}, "path": {path}}.Encode(), nil, &out)
	return out, err
}

// Decide is POST /v1/review.
func (c *Client) Decide(ctx context.Context, d ReviewDecision) error {
	return c.Do(ctx, http.MethodPost, "/v1/review", d, nil)
}

// AskHere is POST /v1/here, HereWaits GET /v1/here and NoHere POST /v1/here/no.
func (c *Client) AskHere(ctx context.Context, a contract.HereAsk) (string, error) {
	var q contract.HereQuestion
	err := c.Do(ctx, http.MethodPost, "/v1/here", a, &q)
	return q.Text, err
}

func (c *Client) HereWaits(ctx context.Context) ([]contract.HereText, error) {
	var w contract.HereWaits
	err := c.Do(ctx, http.MethodGet, "/v1/here", nil, &w)
	return w.Waits, err
}

func (c *Client) NoHere(ctx context.Context, a contract.HereAsk) error {
	return c.Do(ctx, http.MethodPost, "/v1/here/no", a, nil)
}
