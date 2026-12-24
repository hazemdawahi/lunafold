package routerapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestServerPower(t *testing.T) {
	var got []string
	status, answer := http.StatusAccepted, `{}`
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Header.Get("Authorization")+" "+r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer hub.Close()
	c := &Client{BaseURL: hub.URL, Token: func(context.Context) (string, error) { return "lfd_FAKE", nil }}
	ctx := context.Background()
	want := func(what, request string, err error) {
		t.Helper()
		if err != nil || len(got) != 1 || got[0] != "Bearer lfd_FAKE "+request {
			t.Errorf("%s: %v, asked %q", what, err, got)
		}
		got = nil
	}
	want("stop", `POST /v1/machines/dev_1/stop {"endPrograms":true}`, c.StopServer(ctx, "dev_1", contract.PowerStopRequest{EndPrograms: true}))
	want("start", `POST /v1/machines/dev_1/start {}`, c.StartServer(ctx, "dev_1"))
	want("put", `PUT /v1/devices/dev_1/start-key {"provider":"aws","id":"i-1","keyId":"k","secret":"s","orderId":"pwr_1"}`,
		c.PutStartKey(ctx, "dev_1", contract.StartKeyRequest{Provider: contract.HostAWS, ID: "i-1", KeyID: "k", Secret: "s", OrderID: "pwr_1"}))
	status, answer = http.StatusOK, `{"state":"ready","orderId":"pwr_1"}`
	key, err := c.StartKey(ctx, "dev_1")
	want("key", `GET /v1/devices/dev_1/start-key `, err)
	if key.State != contract.StartKeyReady || key.OrderID != "pwr_1" {
		t.Errorf("key: %+v", key)
	}
	// A refusal comes as it is, with its status and its details, and nothing is asked twice.
	status, answer = http.StatusUnprocessableEntity, `{"error":{"code":"start_key_refused","message":"no","retryable":false,"details":{"class":"too_many_rights","message":"x"}}}`
	err = c.PutStartKey(ctx, "dev_1", contract.StartKeyRequest{})
	var refused *contract.Error
	if !errors.As(err, &refused) || refused.Code != contract.CodeStartKeyRefused || refused.Status != 422 || refused.Details["class"] != "too_many_rights" || len(got) != 1 {
		t.Errorf("a refused key: %+v, asked %d times", err, len(got))
	}
}
