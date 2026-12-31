package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// trust.md §10.2: a computer that stands on the list and lost its token gets a new one by its key, at its start. One without a
// list still says what to do.
func TestAComputerOfTheListGetsItsToken(t *testing.T) {
	e := newEnv(t)
	w := signtest.New(t, contract.KindComputer, contract.KindComputer)
	one, _ := w.M[1].Newest()
	two := w.Next(1, func(l *contract.MachineList) { l.Machines[0].Name = "renamed" })
	_ = e.secrets.Delete(context.Background(), contract.KeychainDeviceToken)
	if err := Run(context.Background(), e.opts); err == nil {
		t.Fatal("a computer without a token and a list ran")
	}
	if err := os.CopyFS(e.paths.StateDir, os.DirFS(w.M[0].Dir)); err != nil {
		t.Fatal(err)
	}
	e.router.Handle("GET /v1/trust", func(rw http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(rw).Encode(map[string]any{"lists": []contract.Signed{one, two}})
	})
	e.router.Handle("POST /v1/trust/token", func(rw http.ResponseWriter, r *http.Request) {
		var s contract.Signed
		if err := json.NewDecoder(r.Body).Decode(&s); err != nil || s.By != w.M[0].ID || r.Header.Get("Authorization") != "" {
			t.Errorf("asked by %q, %v", s.By, err)
		}
		rw.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(rw).Encode(map[string]any{"token": testToken})
	})
	client, _ := e.start(t)
	waitFor(t, e.router.Connected)
	if got, err := e.secrets.Get(context.Background(), contract.KeychainDeviceToken); err != nil || got != testToken {
		t.Errorf("the token was not kept: %v", err)
	}
	// What the other computer did to the list stands in `lunafold status` (§11.4).
	waitFor(t, func() bool {
		st, err := client.Status(context.Background())
		return err == nil && len(st.Unsigned) == 1 && strings.HasPrefix(st.Unsigned[0], "The list of machines was changed on computer-2.")
	})
}
