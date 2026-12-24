package routerapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testnet"
)

const fakeDeviceToken = "lfd_FAKE-device-token"

func newClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := testnet.NewServer(t, h)
	return &Client{
		BaseURL:   srv.URL,
		UserAgent: contract.UserAgent("1.2.3", contract.OSDarwin, contract.ArchARM64, contract.DeviceLaptop),
		Token:     func(context.Context) (string, error) { return fakeDeviceToken, nil },
		Sleep:     func(context.Context, time.Duration) error { return nil },
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestHeadersErrorsAndRetries(t *testing.T) {
	var calls atomic.Int32
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeDeviceToken {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "lunafold/1.2.3 (darwin/arm64; laptop)") {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/v1/mode":
			if calls.Add(1) < 3 {
				writeJSON(w, 503, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnavailable, Message: "busy", Retryable: true}})
				return
			}
			if r.Method == http.MethodPut {
				var body contract.SetModeRequest
				_ = json.NewDecoder(r.Body).Decode(&body)
				writeJSON(w, 200, contract.ModeResponse{Mode: body.Mode, ChangedAt: 5})
				return
			}
			writeJSON(w, 200, contract.ModeResponse{Mode: contract.ModeAuto, ChangedAt: 1})
		case "/v1/sessions/s1/bring-back":
			writeJSON(w, 409, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeLaptopNotPresent, Message: "asleep"}})
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte("not json"))
		}
	}))
	ctx := context.Background()
	got, err := c.SetMode(ctx, contract.ModeCloud)
	if err != nil || got.Mode != contract.ModeCloud || calls.Load() != 3 {
		t.Fatalf("set mode %+v %v calls=%d", got, err, calls.Load())
	}
	_, _, err = c.BringBack(ctx, "s1", contract.BringBackNow)
	if !contract.IsCode(err, contract.CodeLaptopNotPresent) {
		t.Fatalf("bring-back err %v", err)
	}
	if _, err := c.Devices(ctx); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("plain 404: %v", err)
	}
	calls.Store(-10)
	c.Attempts = 2
	if _, err := c.GetMode(ctx); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("retries exhausted: %v", err)
	}
}

// files-api.md §1: a day that is used up holds until the next UTC day, so the caller hears of it at once.
func TestAUsedUpDayIsSaidAtOnce(t *testing.T) {
	var asked atomic.Int32
	tomorrow := int64(9 * time.Hour / time.Millisecond)
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		writeJSON(w, 503, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodePlatformQuotaExceeded, Message: "used up", Retryable: true, RetryAfterMs: &tomorrow}})
	}))
	if _, err := c.Projects(context.Background()); !contract.IsCode(err, contract.CodePlatformQuotaExceeded) || asked.Load() != 1 {
		t.Fatalf("%v after %d requests", err, asked.Load())
	}
}

func TestBringBackOutcomes(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&raw)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		if strings.Contains(r.URL.Path, "same") {
			writeJSON(w, 200, contract.BringBackUnchangedResponse{Changed: false})
			return
		}
		yes := true
		writeJSON(w, 202, contract.SessionActionResponse{Session: contract.SessionSummary{SessionID: "moved", SwitchAtTurnEnd: &yes}})
	}))
	changed, s, err := c.BringBack(context.Background(), "moved", contract.BringBackTurnEnd)
	if err != nil || !changed || s == nil || s.SessionID != "moved" || !s.SwitchesAtReplyEnd() {
		t.Fatalf("%v %v %v", changed, s, err)
	}
	changed, _, err = c.BringBack(context.Background(), "same", "")
	if err != nil || changed {
		t.Fatalf("unchanged: %v %v", changed, err)
	}
	// The switch's timing is the body's when; none (now) sends an empty body, as 0.1.0 did.
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || bodies[0] != `{"when":"turn_end"}` || bodies[1] != `{}` {
		t.Fatalf("bodies %q", bodies)
	}
}

func TestSessionReadsTheSummary(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sessions/s 1" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		yes := true
		writeJSON(w, 200, contract.SessionDetail{SessionSummary: contract.SessionSummary{SessionID: "s 1", State: contract.StateRunning, CanSwitchToLaptop: &yes}})
	}))
	d, err := c.Session(context.Background(), "s 1")
	if err != nil || d.SessionID != "s 1" || !d.Replying() || !d.Switchable() || d.SwitchesAtReplyEnd() {
		t.Fatalf("%+v %v", d.SessionSummary, err)
	}
}

func TestPagingSessionsAndEventKeys(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := r.URL.Query().Get("cursor")
		switch r.URL.Path {
		case "/v1/sessions":
			if cur == "" {
				next := "p2"
				writeJSON(w, 200, contract.SessionsPage{Sessions: []contract.SessionSummary{{SessionID: "a"}}, NextCursor: &next})
				return
			}
			writeJSON(w, 200, contract.SessionsPage{Sessions: []contract.SessionSummary{{SessionID: "b"}}})
		case "/v1/sessions/s/event-keys":
			if r.URL.Query().Get("prefix") != "turn:" {
				t.Errorf("prefix %q", r.URL.Query().Get("prefix"))
			}
			if cur == "" {
				next := "k2"
				writeJSON(w, 200, contract.EventKeysPage{Keys: []contract.EventKeyInfo{{EventKey: "turn:1:start", Seq: 1}}, NextCursor: &next})
				return
			}
			writeJSON(w, 200, contract.EventKeysPage{Keys: []contract.EventKeyInfo{{EventKey: "turn:1:end", Seq: 2}}})
		}
	}))
	ss, err := c.ListSessions(context.Background())
	if err != nil || len(ss) != 2 || ss[1].SessionID != "b" {
		t.Fatalf("%v %v", ss, err)
	}
	keys, err := c.EventKeys(context.Background(), "s", "turn:")
	if err != nil || len(keys) != 2 || keys["turn:1:end"].Seq != 2 {
		t.Fatalf("%v %v", keys, err)
	}
}

func TestEnrollSendsNoToken(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("enroll sent a token")
		}
		var req contract.EnrollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Code != "lfe_FAKE" || req.OS != contract.OSLinux {
			t.Errorf("req %+v", req)
		}
		writeJSON(w, 201, contract.EnrollResponse{DeploymentID: "dep_x", Token: "lfd_FAKE-new", Device: contract.Device{DeviceID: "dev_m"}})
	}))
	out, err := c.EnrollServer(context.Background(), contract.EnrollRequest{Code: "lfe_FAKE", AppVersion: "1.0.0", OS: contract.OSLinux, Arch: contract.ArchARM64})
	if err != nil || out.Server == nil || out.Server.Token != "lfd_FAKE-new" {
		t.Fatalf("%+v %v", out, err)
	}
}

type adminServer struct {
	mu     sync.Mutex
	polls  int
	final  string
	token  string
	purged bool
}

func (a *adminServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/admin-token-requests":
		var req contract.AdminTokenRequestCreateRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, 201, contract.AdminTokenRequest{RequestID: "atr_1", UserCode: "ABCD-EFGH", VerifyURL: "https://x/approve#atr_1", State: "pending", Purpose: req.Purpose, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/admin-token-requests/atr_1":
		a.polls++
		if a.polls < 3 {
			writeJSON(w, 200, contract.AdminTokenRequest{RequestID: "atr_1", State: "pending", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
			return
		}
		resp := contract.AdminTokenRequest{RequestID: "atr_1", State: a.final, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
		if a.final == "delivered" && !a.purged {
			resp.Token = a.token
			exp := int64(1_900_000_000_000)
			resp.TokenExpiresAt = &exp
			a.purged = true
		}
		writeJSON(w, 200, resp)
	default:
		w.WriteHeader(404)
	}
}

func runFlow(t *testing.T, srv *adminServer) (AdminToken, error, *contract.AdminTokenRequest) {
	t.Helper()
	c := newClient(t, srv)
	var shown *contract.AdminTokenRequest
	flow := AdminFlow{API: c, PollInterval: time.Millisecond, Show: func(r contract.AdminTokenRequest) { shown = &r }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tok, err := flow.Run(ctx, "lunafold app-password create")
	return tok, err, shown
}

func TestAdminFlow(t *testing.T) {
	tok, err, shown := runFlow(t, &adminServer{final: "delivered", token: "lfa_FAKE-admin"})
	if err != nil || tok.Token != "lfa_FAKE-admin" || tok.ExpiresAt.UnixMilli() != 1_900_000_000_000 {
		t.Fatalf("%+v %v", tok, err)
	}
	if shown == nil || shown.UserCode != "ABCD-EFGH" {
		t.Fatalf("not shown: %+v", shown)
	}
	if _, err, _ := runFlow(t, &adminServer{final: "denied"}); !contract.IsCode(err, contract.CodeForbidden) {
		t.Fatalf("denied: %v", err)
	}
	if _, err, _ := runFlow(t, &adminServer{final: "expired"}); !contract.IsCode(err, contract.CodeExpired) {
		t.Fatalf("expired: %v", err)
	}
	if _, err, _ := runFlow(t, &adminServer{final: "delivered", token: "nope"}); err == nil {
		t.Fatal("malformed token accepted")
	}
	flow := AdminFlow{API: &Client{}}
	if _, err := flow.Run(context.Background(), strings.Repeat("x", 81)); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("purpose: %v", err)
	}
}
