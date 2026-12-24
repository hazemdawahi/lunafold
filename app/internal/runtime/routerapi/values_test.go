package routerapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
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
	mux.HandleFunc("GET /v1/values/mine", func(w http.ResponseWriter, _ *http.Request) {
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
	c, ctx := newClient(t, mux), t.Context()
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
	_, err := c.MyValues(ctx)
	if e, ok := err.(*contract.Error); !ok || e.Code != contract.CodeUnauthorized || e.Details["reason"] != "revoked" {
		t.Errorf("a removed machine: %v", err)
	}
}
