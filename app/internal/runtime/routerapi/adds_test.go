package routerapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// example reads an example of the contract.
func example[T any](t *testing.T, name string) (v T) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "files-api", name+".json"))
	if err == nil {
		err = json.Unmarshal(raw, &v)
	}
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// addServer is a hub with one route. It answers the n-th request (from 1) with answer and checks each: its token ("" for none)
// and its body, an example of the contract.
func addServer(t *testing.T, route, token, body string, answer func(n int32, w http.ResponseWriter)) (*Client, *atomic.Int32) {
	t.Helper()
	mux, asked := http.NewServeMux(), new(atomic.Int32)
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		n := asked.Add(1)
		if got := r.Header.Get("Authorization"); got != token {
			t.Errorf("%s with the token %q", route, got)
		}
		raw, _ := io.ReadAll(r.Body)
		if body != "" {
			var got any
			if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got, example[any](t, body)) {
				t.Errorf("sent %s, %v", raw, err)
			}
		}
		answer(n, w)
	})
	return newClient(t, mux), asked
}

func TestNewServerCode(t *testing.T) {
	want := example[contract.EnrollmentCodeResponse](t, "EnrollmentCodeResponse.new-ssh")
	c, asked := addServer(t, "POST /v1/enrollment-codes", "Bearer "+fakeDeviceToken, "CreateEnrollmentCodeRequest.new-ssh", func(n int32, w http.ResponseWriter) {
		switch n {
		case 1:
			panic(http.ErrAbortHandler) // the answer gets lost
		case 2:
			writeJSON(w, 201, want)
		default:
			writeJSON(w, 200, map[string]string{"code": "something else"})
		}
	})
	ctx, name, address := context.Background(), "build-box", "root@build-box.example.com"
	if got, err := c.NewServerCode(ctx, name, address, true); err != nil || !reflect.DeepEqual(got, want) || asked.Load() != 2 {
		t.Fatalf("%+v, %v, %d requests", got, err, asked.Load())
	}
	if _, err := c.NewServerCode(ctx, name, address, true); err == nil || strings.Contains(err.Error(), "something else") {
		t.Fatalf("no code: %v", err)
	}
}

func TestEnrollServer(t *testing.T) {
	at := time.Date(2026, 12, 16, 14, 31, 5, 0, time.UTC)
	c, asked := addServer(t, "POST /v1/enroll", "", "EnrollRequest.claim", func(n int32, w http.ResponseWriter) {
		w.Header().Set("Date", at.Format(http.TimeFormat))
		switch n {
		case 1:
			writeJSON(w, 202, example[any](t, "EnrollWaitingResponse"))
		case 2:
			writeJSON(w, 201, example[any](t, "EnrollResponse"))
		case 3:
			writeJSON(w, 401, contract.ErrorResponse{Error: contract.NewError(contract.CodeCodeInvalid, "this code is not valid").Body()})
		case 4:
			writeJSON(w, 503, contract.ErrorResponse{Error: contract.NewError(contract.CodeUnavailable, "busy").Body()})
		default:
			panic(http.ErrAbortHandler)
		}
	})
	req := example[contract.EnrollRequest](t, "EnrollRequest.claim")
	ask := func() (EnrollAnswer, error) { return c.EnrollServer(context.Background(), req) }

	ans, err := ask()
	if err != nil || ans.Server != nil || !reflect.DeepEqual(*ans.Waiting, example[contract.EnrollWaitingResponse](t, "EnrollWaitingResponse")) || !ans.At.Equal(at) {
		t.Fatalf("202: %+v, %v", ans, err)
	}
	ans, err = ask()
	if err != nil || ans.Waiting != nil || !reflect.DeepEqual(*ans.Server, example[contract.EnrollResponse](t, "EnrollResponse")) || !ans.At.Equal(at) {
		t.Fatalf("201: %+v, %v", ans, err)
	}
	if ans, err = ask(); !contract.IsCode(err, contract.CodeCodeInvalid) || ans != (EnrollAnswer{At: at}) {
		t.Fatalf("401: %+v, %v", ans, err)
	}
	if ans, err = ask(); !contract.IsCode(err, contract.CodeUnavailable) || ans != (EnrollAnswer{At: at}) {
		t.Fatalf("503: %+v, %v", ans, err)
	}
	if ans, err = ask(); !Unreachable(err) || ans != (EnrollAnswer{}) {
		t.Fatalf("no answer: %+v, %v", ans, err)
	}
	if asked.Load() != 5 {
		t.Fatalf("%d requests: the caller asks again, not the call", asked.Load())
	}
}

// The page of a hotel's network, or Cloudflare's own, is no answer of the hub, whatever its status.
func TestAddCallsTakeOnlyTheHubsAnswer(t *testing.T) {
	want := example[contract.DeploymentStatus](t, "DeploymentStatus.adds")
	for _, page := range []struct {
		status     int
		kind, text string
	}{{200, "text/html", "<h1>Welcome</h1>"}, {200, "", `{"connects":[]}`}, {401, "text/html", "sign in"}, {403, "text/html; charset=UTF-8", "error 1010"}, {503, "text/plain", "busy"}} {
		var pages atomic.Int32
		c, asked := addServer(t, "GET /v1/status", "Bearer "+fakeDeviceToken, "", func(n int32, w http.ResponseWriter) {
			if n > pages.Load() {
				writeJSON(w, 200, want)
				return
			}
			w.Header()["Content-Type"] = nil // so that Go does not guess one
			if page.kind != "" {
				w.Header().Set("Content-Type", page.kind)
			}
			w.WriteHeader(page.status)
			_, _ = w.Write([]byte(page.text))
		})
		for _, tc := range []struct{ pages, asked int32 }{{2, 3}, {3, 3}} {
			pages.Store(tc.pages)
			asked.Store(0)
			got, err := c.Status(context.Background())
			if tc.pages == 2 && (err != nil || !reflect.DeepEqual(got, want)) || tc.pages == 3 && !Unreachable(err) || asked.Load() != tc.asked {
				t.Fatalf("%+v, %d times: %v after %d requests", page, tc.pages, err, asked.Load())
			}
		}
	}
}

// A person waits for the answer: a short pause of the hub is kept, and one of hours is not.
func TestAddCallsDoNotWaitForHours(t *testing.T) {
	for _, tc := range []struct {
		wait  time.Duration
		asked int32
	}{{500 * time.Millisecond, 2}, {9 * time.Hour, 1}} {
		c, asked := addServer(t, "GET /v1/status", "Bearer "+fakeDeviceToken, "", func(n int32, w http.ResponseWriter) {
			if n == 2 {
				writeJSON(w, 200, contract.DeploymentStatus{})
				return
			}
			busy := contract.NewError(contract.CodePlatformQuotaExceeded, "the daily limit is reached")
			busy.RetryAfterMs = tc.wait.Milliseconds()
			writeJSON(w, 503, contract.ErrorResponse{Error: busy.Body()})
		})
		var slept time.Duration
		c.Sleep = func(_ context.Context, d time.Duration) error { slept = d; return nil }
		if _, err := c.Status(context.Background()); asked.Load() != tc.asked || contract.IsCode(err, contract.CodePlatformQuotaExceeded) != (tc.asked == 1) {
			t.Fatalf("%v: %v after %d requests", tc.wait, err, asked.Load())
		}
		if tc.asked == 1 && slept != 0 || tc.asked == 2 && slept < tc.wait {
			t.Fatalf("%v: slept %v", tc.wait, slept)
		}
	}
}

func TestWholeFolder(t *testing.T) {
	c, asked := addServer(t, "POST /v1/devices/dev_1/whole-folder", "Bearer "+fakeDeviceToken, "", func(n int32, w http.ResponseWriter) {
		if n == 1 {
			panic(http.ErrAbortHandler) // the answer gets lost, and a yes said twice changes nothing
		}
		w.WriteHeader(204)
	})
	if err := c.WholeFolder(context.Background(), "dev_1"); err != nil || asked.Load() != 2 {
		t.Fatalf("%v, %d requests", err, asked.Load())
	}
}
