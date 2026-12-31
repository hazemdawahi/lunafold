package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	firstToken = "lfd_FAKE-first-server"
	ownToken   = "lfd_FAKE-second-server"
	copyCode   = "lfe_FAKE-copy"
)

// copiedRig is a server on a copy of another one's data folder. While the hub answers firstToken's hellos with
// device.copied (copied), its code can be exchanged as often as uses says.
func copiedRig(t *testing.T, uses int32) (g *rig, copied func(), enrolls *atomic.Int32) {
	t.Helper()
	g = newRig(t, nil)
	copied, enrolls = g.onACopy(t, uses, func() {})
	return g, copied, enrolls
}

// onACopy puts g on such a data folder; enrolling runs before the hub answers the exchange of a code.
func (g *rig) onACopy(t *testing.T, uses int32, enrolling func()) (copied func(), enrolls *atomic.Int32) {
	t.Helper()
	g.opts.Env.MachineToken = ""
	state := filepath.Join(g.data, "state")
	writeTestFile(t, filepath.Join(state, "device-token"), firstToken)
	writeTestFile(t, filepath.Join(state, "leases.json"), `{"lastHolder":{"ses_1":4},"registrar":["ses_1"],"held":{"ses_1":4}}`)
	enrolls = new(atomic.Int32)
	g.router.Handle("POST /v1/enroll", func(w http.ResponseWriter, r *http.Request) {
		var req contract.EnrollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		enrolling()
		w.Header().Set("Content-Type", "application/json")
		if enrolls.Add(1) > uses || req.Code != copyCode || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"code_invalid","message":"no","retryable":false}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(contract.EnrollResponse{DeploymentID: "dep_1", Token: ownToken})
	})
	return func() {
		g.router.Refuse(func(h *contract.DeviceHelloMsg) (contract.Message, websocket.StatusCode) {
			if toks := g.router.Tokens(); toks[len(toks)-1] != firstToken {
				return nil, 0
			}
			code, exp := copyCode, time.Now().Add(time.Minute).UnixMilli()
			return &contract.DeviceCopiedMsg{ReplyTo: h.ID, DeviceName: "build-box", EnrollmentCode: &code, ExpiresAt: &exp}, contract.CloseForbidden
		})
	}, enrolls
}

// A server made from another one's disk, while that one is connected, joins as a server of its own (machine.md
// §1.4, D-403): it uses the code once, keeps the new token in place of the first one's, forgets the first one's
// leases and starts again as the new device, also when it had been at work already.
func TestACopiedServerEnrolls(t *testing.T) {
	for _, ran := range []bool{false, true} {
		t.Run(map[bool]string{false: "at its first hello", true: "after it ran"}[ran], func(t *testing.T) {
			g, copied, enrolls := copiedRig(t, 1)
			ready := func(token string) func() bool {
				return func() bool {
					toks, h := g.router.Tokens(), g.health(t)
					return len(toks) > 0 && toks[len(toks)-1] == token && h.State == StateReady && h.RouterConnected
				}
			}
			if !ran {
				copied()
			}
			g.run(t)
			if ran {
				eventually(t, "the first identity at work", ready(firstToken))
				copied()
				g.router.Drop(contract.CloseGoingAway)
			}
			eventually(t, "the new device at work", ready(ownToken))
			if n := enrolls.Load(); n != 1 {
				t.Fatalf("the code was used %d times", n)
			}
			p := filepath.Join(g.data, "state", "device-token")
			st, err := os.Stat(p)
			data, _ := os.ReadFile(p)
			if err != nil || st.Mode().Perm() != 0o600 || string(data) != ownToken {
				t.Fatalf("kept token %q, %v %v", data, st, err)
			}
			if data, _ := os.ReadFile(filepath.Join(g.data, "state", "leases.json")); strings.Contains(string(data), "ses_1") {
				t.Fatalf("the first server's leases are still here: %s", data)
			}
			hs := g.router.Hellos()
			first, last := hs[0], hs[len(hs)-1]
			if last.InstanceID == first.InstanceID || last.Setup != contract.SetupRunning || len(last.Held) != 0 {
				t.Fatalf("the new device's hello %+v", last)
			}
			if spaces := len(g.syncer.Spaces); g.syncer.Start(t.Context(), nil, contract.PathProfile{}) == nil {
				t.Fatalf("the file sync of the new device does not run (%d spaces)", spaces)
			}
		})
	}
}

// A code that no longer counts leaves the server as it was: the program ends, and its next start hears
// device.copied again, with a new code.
func TestACopiedServerWhoseCodeIsRefusedStops(t *testing.T) {
	g, copied, enrolls := copiedRig(t, 0)
	copied()
	_, done := g.run(t)
	select {
	case err := <-done:
		if !errors.Is(err, ErrStopped) {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the runner goes on")
	}
	if data, _ := os.ReadFile(filepath.Join(g.data, "state", "device-token")); string(data) != firstToken || enrolls.Load() != 1 {
		t.Fatalf("token %q after %d tries", data, enrolls.Load())
	}
}

// A server on its owner's list that hears of the hub that it is a copy (values.md §12.5, trust.md §3.5): only a computer makes it a
// server of its own, by a new list. Until then nothing here changes, and no code of the hub's is used.
func TestACopiedServerOfAListKeepsAll(t *testing.T) {
	g, _, shop, _ := valuesRig(t)
	env, key := filepath.Join(shop, ".env"), filepath.Join(g.data, "state", "values", "key")
	cancel, done := g.run(t)
	eventually(t, "the file", fileIs(env, "A=s3cret-1\n"))
	cancel()
	<-done
	writeTestFile(t, env, "A=s3cret-1\nOWN=s3cret-own\n")
	before, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}

	copied, enrolls := g.onACopy(t, 1, func() {})
	copied()
	_, done = g.run(t)
	select {
	case err := <-done:
		if !errors.Is(err, ErrStopped) || !strings.Contains(err.Error(), "add") {
			t.Errorf("it ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it goes on beside the first one")
	}
	if after, err := os.ReadFile(key); err != nil || !bytes.Equal(before, after) || enrolls.Load() != 0 || !fileIs(env, "A=s3cret-1\nOWN=s3cret-own\n")() {
		t.Errorf("the hub's word changed something: the key %v, %d codes used", err, enrolls.Load())
	}
	if token, _ := os.ReadFile(filepath.Join(g.data, "state", "device-token")); string(token) != firstToken {
		t.Error("the token is another one")
	}
}
