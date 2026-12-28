package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestProjectRoutes(t *testing.T) {
	b := &fakeBackend{watchers: map[int]func(){}, wr: newRegistry()}
	h := (&Server{Backend: b}).Handler()
	for _, c := range []struct {
		method, path, body string
		code               int
		says               string
	}{
		{http.MethodGet, "/v1/projects", "", 200, `{"projects":[{"spaceId":"spc_1","path":"shop/site","name":"site","place":"here","lastActivityAt":null}]}`},
		{http.MethodPost, "/v1/projects/keep", `{"spaceId":"spc_1","path":"shop/site"}`, 200, `{"state":"refused","reason":"session","deviceName":"gpu-box"}`},
		{http.MethodPost, "/v1/projects/keep", `{"spaceId":"spc_1","path":"other"}`, 404, `"not_found"`},
		{http.MethodPost, "/v1/projects/sync-again", `{"spaceId":"spc_1","path":"shop/site"}`, 503, `Your hub does not answer. Try again.`},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), c.method, c.path, strings.NewReader(c.body)))
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) {
			t.Errorf("%s %s %s = %d %s", c.method, c.path, c.body, rec.Code, rec.Body)
		}
	}
	if want := []string{"keep spc_1 shop/site", "sync spc_1 shop/site"}; !slices.Equal(b.asked, want) {
		t.Errorf("asked %q", b.asked)
	}
}
