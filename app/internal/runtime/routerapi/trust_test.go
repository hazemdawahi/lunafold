package routerapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of trust.md §10.2 and §11.1. A refusal keeps its lists, however long they are: a removed machine needs them.
func TestTrustRoutes(t *testing.T) {
	list := contract.Signed{SignedHead: contract.SignedHead{Format: 1, By: "dev_1", List: 7}, With: contract.WithYes, Text: strings.Repeat("x", contract.TrustListMaxBytes), Sig: "s"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/trust", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after") != "6" || r.Header.Get("Authorization") == "" {
			t.Errorf("asked %s", r.URL)
		}
		writeJSON(w, 200, map[string]any{"lists": []contract.Signed{list}, "more": true})
	})
	mux.HandleFunc("PUT /v1/trust/7", func(w http.ResponseWriter, r *http.Request) {
		var got contract.Signed
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Text != list.Text {
			t.Errorf("sent %v", err)
		}
		writeJSON(w, 409, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeConflict}})
	})
	mux.HandleFunc("POST /v1/trust/token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("a refused token went along")
		}
		var got contract.Signed
		if _ = json.NewDecoder(r.Body).Decode(&got); got.List == 7 {
			writeJSON(w, 201, map[string]any{"token": "lfd_new", "device": map[string]any{}})
			return
		}
		writeJSON(w, 401, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnauthorized, Details: map[string]any{"reason": "not_on_list", "lists": []contract.Signed{list, list, list, list}}}})
	})
	c := newClient(t, mux)
	if lists, more, err := c.Lists(t.Context(), 6); err != nil || !more || len(lists) != 1 || lists[0].Text != list.Text {
		t.Errorf("%d lists, more %v, %v", len(lists), more, err)
	}
	if err := c.PutList(t.Context(), list); !contract.IsCode(err, contract.CodeConflict) {
		t.Errorf("put: %v", err)
	}
	if token, err := c.TrustToken(t.Context(), list); err != nil || token != "lfd_new" {
		t.Errorf("%q, %v", token, err)
	}
	_, err := c.TrustToken(t.Context(), contract.Signed{})
	e, ok := err.(*contract.Error)
	if !ok || e.Details["reason"] != "not_on_list" || len(e.Details["lists"].([]any)) != 4 {
		t.Errorf("the refusal: %v", err)
	}
}
