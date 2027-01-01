package routerapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The calls of values.md §4.3, with the errors that the callers tell apart.
func TestValuesRoutes(t *testing.T) {
	ref := contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: "spc_1", Root: "a b/ü&c"}, Name: "x/.env"}
	mux, puts := http.NewServeMux(), 0
	mux.HandleFunc("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, contract.ValuesView{Files: []contract.ValuesFile{{ValuesFileRef: ref}}})
	})
	mux.HandleFunc("PUT /v1/values/files", func(w http.ResponseWriter, r *http.Request) {
		var req contract.PutValuesFileRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ValuesFileRef != ref {
			t.Errorf("sent %+v %v", req, err)
		}
		if puts++; puts == 1 { // a lost answer is asked for again
			writeJSON(w, 503, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnavailable, Retryable: true}})
			return
		}
		writeJSON(w, 200, contract.PutValuesFileResponse{Copies: []contract.CopyResult{{To: "dev_1", Status: contract.CopyStored, Version: 1}}})
	})
	var within []string
	mux.HandleFunc("GET /v1/values/mine", func(w http.ResponseWriter, r *http.Request) {
		within = append(within, r.URL.Query()["within"]...)
		writeJSON(w, 401, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnauthorized, Details: map[string]any{"reason": "revoked"}}})
	})
	mux.HandleFunc("GET /v1/values/mine/copy", func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("spaceId") != ref.SpaceID || q.Get("root") != ref.Root || q.Get("name") != ref.Name {
			t.Errorf("asked for %v", q)
		}
		writeJSON(w, 200, contract.MyValuesCopy{Version: 3, Sealed: "bytes"})
	})
	var forgot []string
	mux.HandleFunc("DELETE /v1/values/files", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("spaceId") != ref.SpaceID || q.Get("root") != ref.Root {
			t.Errorf("forgets %v", q)
		}
		if q.Has("name") {
			forgot = append(forgot, q.Get("name"))
		} else {
			forgot = append(forgot, "all")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	var said []string
	for _, route := range []string{"/v1/values/mine/have", "/v1/values/refused", "/v1/values/hold/end"} {
		mux.HandleFunc("POST "+route, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			said = append(said, route+" "+string(body))
			w.WriteHeader(http.StatusNoContent)
		})
	}
	c, ctx, version := newClient(t, mux), t.Context(), int64(2)
	have := contract.ValuesHaveRequest{Files: []contract.ValuesHere{{ValuesFileRef: ref, Version: &version}}, Ended: []contract.ValuesFileRef{ref}}
	if err := errors.Join(c.HaveValues(ctx, have), c.RefuseValues(ctx, "dev_1", "BKEY"), c.AllowValues(ctx, "dev_1")); err != nil {
		t.Error(err)
	}
	for i, want := range []any{have, contract.ValuesRefusedRequest{DeviceID: "dev_1", SealKey: "BKEY"},
		contract.ValuesHoldEndRequest{DeviceID: "dev_1"}} {
		if raw, _ := contract.Marshal(want); i >= len(said) || !strings.HasSuffix(strings.TrimSpace(said[i]), " "+string(raw)) {
			t.Errorf("said %q, want %s", said, raw)
		}
	}
	if v, err := c.Values(ctx); err != nil || len(v.Files) != 1 || v.Files[0].ValuesFileRef != ref {
		t.Errorf("values %+v %v", v, err)
	}
	if r, err := c.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: ref}); err != nil || puts != 2 || r.Copies[0].Status != contract.CopyStored {
		t.Errorf("put %+v %v after %d requests", r, err, puts)
	}
	if v, err := c.MyValuesCopy(ctx, ref); err != nil || v.Version != 3 {
		t.Errorf("copy %+v %v", v, err)
	}
	if err := errors.Join(c.ForgetValues(ctx, ref.SpaceID, ref.Root, ref.Name), c.ForgetValues(ctx, ref.SpaceID, ref.Root, "")); err != nil || !slices.Equal(forgot, []string{ref.Name, "all"}) {
		t.Errorf("forgot %q %v", forgot, err)
	}
	_, err := c.MyValues(ctx, nil)
	if e, ok := err.(*contract.Error); !ok || e.Code != contract.CodeUnauthorized || e.Details["reason"] != "revoked" {
		t.Errorf("a removed machine: %v", err)
	}
	if len(within) != 0 {
		t.Errorf("a device with everything says %q", within)
	}
	lists := map[string][]string{ref.SpaceID: {ref.Root}, "spc_2": {}}
	_, _ = c.MyValues(ctx, map[string][]string{})
	_, _ = c.MyValues(ctx, lists)
	if want := []string{"{}", contract.WithinLists(lists)}; !slices.Equal(within, want) {
		t.Errorf("the lists went as %q, want %q", within, want)
	}
}

// values.md §12.3, §12.1: the copies for the recovery code come a few at a time, and only the person's own command drops them.
func TestTheCopiesForTheRecoveryCode(t *testing.T) {
	mux, asked := http.NewServeMux(), []string{}
	mux.HandleFunc("GET /v1/values/recovery", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("after"))
		out := contract.RecoveryCopies{Copies: []contract.Signed{{Text: "one"}}, Next: `["spc_1","a b",".env"]`}
		if len(asked) > 1 {
			out = contract.RecoveryCopies{Copies: []contract.Signed{}}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("DELETE /v1/values/files", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RawQuery)
		w.WriteHeader(http.StatusNoContent)
	})
	c := newClient(t, mux)
	first, err := c.RecoveryValues(t.Context(), "")
	if err != nil || len(first.Copies) != 1 || first.Copies[0].Text != "one" {
		t.Fatalf("%+v %v", first, err)
	}
	if last, err := c.RecoveryValues(t.Context(), first.Next); err != nil || last.Next != "" || len(last.Copies) != 0 {
		t.Errorf("%+v %v", last, err)
	}
	if err := errors.Join(c.ForgetValues(t.Context(), "spc_1", "", ""), c.ForgetValuesAll(t.Context(), "spc_1", "")); err != nil {
		t.Error(err)
	}
	if want := []string{"", first.Next, "root=&spaceId=spc_1", "recovery=1&root=&spaceId=spc_1"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}
