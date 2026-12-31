package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A held folder delete the owner confirms from the laptop may leave what was written into the folder while it
// waited (state.md §4.1, §9): the confirm says which entries stayed.
func TestSyncConfirmNamesWhatAHeldDeleteKept(t *testing.T) {
	r := newRig(t, true)
	r.router.Handle("POST /v1/admin-token-requests", func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(contract.AdminTokenRequest{RequestID: "atr_1", UserCode: "ABCD-EFGH", VerifyURL: "https://x/approve#atr_1", State: "pending"})
	})
	r.router.Handle("GET /v1/admin-token-requests/atr_1", func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.AdminTokenRequest{RequestID: "atr_1", State: "delivered", Token: "lfa_FAKE-admin"})
	})
	held := contract.GuardConfirmation{ConfirmationID: "cnf_kept", Namespace: "fs_work", State: contract.GuardPending, DeleteCount: 60}
	r.router.Handle("GET /v1/guards", func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.GuardsResponse{Guards: []contract.GuardConfirmation{held}})
	})
	r.router.Handle("POST /v1/guards/{id}/confirm", func(w http.ResponseWriter, req *http.Request) {
		done := held
		done.State = contract.GuardConfirmed
		dir := &contract.Entry{Path: "bulk", Kind: contract.EntryDir, Version: 7}
		_ = json.NewEncoder(w).Encode(contract.GuardConfirmResponse{Guard: done, Result: contract.CommitResult{Seq: 43, Results: []contract.CommitResultItem{
			{Op: contract.OpDelete, Path: "bulk", Entry: dir, Previous: dir, Affected: 60, Kept: &contract.KeptEntries{Count: 1, Paths: []string{"bulk/late.txt"}}},
		}}})
	})
	code, out, errOut := r.run(t, "", "sync", "confirm", "cnf_kept")
	if code != exitOK || !strings.Contains(out, "confirmed cnf_kept: the held changes on fs_work are applied (seq 43)") ||
		!strings.Contains(out, "bulk was not removed: 1 entry written into it while the delete waited stays (bulk/late.txt)") {
		t.Fatalf("confirm: %d %q %q", code, out, errOut)
	}
}

// With a list of machines the hub gives no admin token any more (auth.md §13.2).
func TestSyncConfirmWithAListUsesTheOwnToken(t *testing.T) {
	answers(t, &yesHere{})
	r, w := valuesRig(t, contract.KindComputer, contract.KindServer)
	held := contract.GuardConfirmation{ConfirmationID: "cnf_1", Namespace: r.spaceID, State: contract.GuardPending, DeleteCount: 60,
		Principal: contract.Principal{Kind: contract.PrincipalDevice, ID: w.M[1].ID}}
	r.router.Handle("GET /v1/guards", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.GuardsResponse{Guards: []contract.GuardConfirmation{held}})
	})
	var by string
	r.router.Handle("POST /v1/guards/{id}/confirm", func(w http.ResponseWriter, req *http.Request) {
		by = req.Header.Get("Authorization")
		done := held
		done.State = contract.GuardConfirmed
		_ = json.NewEncoder(w).Encode(contract.GuardConfirmResponse{Guard: done, Result: contract.CommitResult{Seq: 43}})
	})
	for _, path := range []string{"POST /v1/admin-token-requests", "DELETE /v1/devices/{id}"} {
		r.router.Handle(path, func(http.ResponseWriter, *http.Request) { t.Errorf("asked %s", path) })
	}
	if code, out, errOut := r.run(t, "", "sync", "confirm", "cnf_1"); code != exitOK || !strings.Contains(out, "60 files will be deleted on all your machines.") || !strings.HasPrefix(by, "Bearer lfd_") {
		t.Fatalf("confirm: %d %q %q with %q", code, out, errOut, by)
	}
	if code, _, errOut := r.run(t, "", "devices", "revoke", "dev_old"); code != exitError || !strings.Contains(errOut, `lunafold remove "<name>"`) {
		t.Fatalf("revoke: %d %q", code, errOut)
	}
}

func TestSyncConfirmWithAdminToken(t *testing.T) {
	r := newRig(t, true)
	var mu sync.Mutex
	var approvals int
	var offline bool
	var auth []string
	confirms := map[string]int{}
	r.router.Handle("POST /v1/admin-token-requests", func(w http.ResponseWriter, req *http.Request) {
		var body contract.AdminTokenRequestCreateRequest
		_ = json.NewDecoder(req.Body).Decode(&body)
		mu.Lock()
		approvals++
		mu.Unlock()
		id := "atr_1"
		if strings.HasSuffix(body.Purpose, "cnf_slow") {
			id = "atr_2" // the owner does not approve in time
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(contract.AdminTokenRequest{RequestID: id, UserCode: "ABCD-EFGH", VerifyURL: "https://x/approve#" + id, State: "pending"})
	})
	r.router.Handle("GET /v1/admin-token-requests/atr_1", func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.AdminTokenRequest{RequestID: "atr_1", State: "delivered", Token: "lfa_FAKE-admin"})
	})
	r.router.Handle("GET /v1/admin-token-requests/atr_2", func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.AdminTokenRequest{RequestID: "atr_2", State: "expired"})
	})
	guard := func(id string, state contract.GuardState) contract.GuardConfirmation {
		return contract.GuardConfirmation{ConfirmationID: id, Namespace: "fs_work", State: state, DeleteCount: 120}
	}
	// The device token lists the guards: only pending ones need the owner's approval.
	r.router.Handle("GET /v1/guards", func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		down := offline
		mu.Unlock()
		if down { // the router does not answer
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		if req.Header.Get("Authorization") != "Bearer "+cliToken || req.URL.Query().Get("state") != "all" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(contract.GuardsResponse{Guards: []contract.GuardConfirmation{
			guard("cnf_ok", contract.GuardPending), guard("cnf_done", contract.GuardConfirmed), guard("cnf_rejected", contract.GuardRejected),
			guard("cnf_old", contract.GuardExpired), guard("cnf_moved", contract.GuardPending), guard("cnf_late", contract.GuardPending),
			guard("cnf_lost", contract.GuardPending), guard("cnf_slow", contract.GuardPending), guard("cnf_failed", contract.GuardFailed),
		}})
	})
	fail := func(w http.ResponseWriter, status int, code contract.ErrorCode, details map[string]any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: code, Message: string(code), Details: details}})
	}
	r.router.Handle("POST /v1/guards/{id}/confirm", func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		mu.Lock()
		auth = append(auth, req.Header.Get("Authorization"))
		confirms[id]++
		n := confirms[id]
		mu.Unlock()
		switch {
		case id == "cnf_ok":
			_ = json.NewEncoder(w).Encode(contract.GuardConfirmResponse{Guard: guard(id, contract.GuardConfirmed), Result: contract.CommitResult{Seq: 42}})
		case id == "cnf_moved":
			fail(w, http.StatusConflict, contract.CodeConflict, nil)
		case id == "cnf_late": // expired between the lookup and the confirm
			fail(w, http.StatusGone, contract.CodeExpired, nil)
		case id == "cnf_lost" && n == 1: // applied, but the answer is lost on the way
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		case id == "cnf_lost":
			fail(w, http.StatusConflict, contract.CodeAlreadyResolved, map[string]any{"resolvedBy": "confirmed"})
		default:
			fail(w, http.StatusNotFound, contract.CodeNotFound, nil)
		}
	})
	for _, c := range []struct {
		id       string
		code     int
		says     string
		approval bool
	}{
		{"cnf_ok", exitOK, "confirmed cnf_ok: the held changes on fs_work are applied (seq 42)", true},
		{"cnf_done", exitOK, "nothing to confirm: cnf_done was already confirmed", false},
		{"cnf_rejected", exitError, "nothing to confirm: cnf_rejected was already rejected", false},
		{"cnf_unknown", exitError, "nothing to confirm: no held changes with id cnf_unknown", false},
		{"cnf_old", exitError, "expired: cnf_old ran out", false},
		{"cnf_moved", exitError, "not applied: the files changed", true},
		{"cnf_late", exitError, "expired: cnf_late ran out", true},
		{"cnf_lost", exitOK, "confirmed cnf_lost: the held changes are applied", true},
		{"cnf_slow", exitError, "nothing confirmed: the approval request expired", true},
		{"cnf_failed", exitError, "nothing to confirm: cnf_failed already failed (the files changed", false},
	} {
		mu.Lock()
		before := approvals
		mu.Unlock()
		code, out, errOut := r.run(t, "", "sync", "confirm", c.id)
		mu.Lock()
		asked := approvals > before
		mu.Unlock()
		if code != c.code || !strings.Contains(out+errOut, c.says) || asked != c.approval || asked != strings.Contains(errOut, "ABCD-EFGH") ||
			strings.Contains(out+errOut, "lfa_FAKE-admin") {
			t.Fatalf("confirm %s: %d %q %q (approval asked: %v)", c.id, code, out, errOut, asked)
		}
	}
	mu.Lock()
	for _, a := range auth {
		if a != "Bearer lfa_FAKE-admin" {
			t.Fatalf("confirm used %q", a)
		}
	}
	if len(auth) != 5 || confirms["cnf_lost"] != 2 || confirms["cnf_slow"] != 0 {
		t.Fatalf("router got %d confirms: %v", len(auth), confirms)
	}
	mu.Unlock()
	if code, _, errOut := r.run(t, "", "sync", "confirm", "cnf_ok", "cnf_lost"); code != exitUsage || !strings.Contains(errOut, "confirm [confirmationId]") {
		t.Fatalf("two ids: %d %q", code, errOut)
	}
	if code, _, errOut := r.run(t, "", "sync", "confirm"); code != exitError || !strings.Contains(errOut, notRunning) {
		t.Fatalf("no id, no daemon to ask what waits: %d %q", code, errOut)
	}
	// Not Server.Close: the next test server of a package running alongside takes the freed port (testnet.Listen).
	mu.Lock()
	offline = true
	mu.Unlock()
	if code, out, errOut := r.run(t, "", "sync", "confirm", "cnf_ok"); code != exitError || !strings.Contains(out+errOut, "nothing confirmed: this computer has no connection to your hub") {
		t.Fatalf("offline: %d %q %q", code, out, errOut)
	}
}

func TestHelpListsTerminalCommands(t *testing.T) {
	r := newRig(t, false)
	code, _, errOut := r.run(t, "", "help", "--all")
	for _, want := range []string{"lunafold claude [claude args]", "lunafold tray", "\n  lunafold sync flush|pause|resume|rescan [id]\n  lunafold sync confirm|reject [confirmationId]\n", "sync pause --for 30m"} {
		if code != exitOK || !strings.Contains(errOut, want) {
			t.Fatalf("help without %q: %d\n%s", want, code, errOut)
		}
	}
}
