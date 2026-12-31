package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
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
	// What the other computer did to the list waits in `lunafold status` until somebody saw it (§11.4).
	waitFor(t, func() bool {
		st, err := client.Status(context.Background())
		return err == nil && len(st.Yes) == 1 && st.Yes[0].Kind == contract.WaitsNews && st.Yes[0].Since > 0 && strings.HasPrefix(st.Yes[0].Text, "The list of machines was changed on computer-2.")
	})
}

// trust.md §1: a computer that the hub calls a copy keeps that for `npx lunafold`, with its keys, its token and its files. Once
// the hub takes it, it is one no more.
func TestACopyIsNotedUntilTheHubTakesIt(t *testing.T) {
	e := newEnv(t)
	w := signtest.New(t, contract.KindComputer)
	signtest.CopyDir(t, e.paths.StateDir, w.M[0].Dir)
	e.router.Refuse(func(h *contract.DeviceHelloMsg) (contract.Message, websocket.StatusCode) {
		return &contract.DeviceCopiedMsg{ReplyTo: h.ID, DeviceName: "MacBook"}, contract.CloseForbidden
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, e.opts) }()
	book := signing.Open(e.paths.StateDir)
	waitFor(t, func() bool { return book.CopyOf().ID == w.M[0].ID })
	if _, err := e.secrets.Get(ctx, contract.KeychainDeviceToken); err != nil || book.Me() != w.M[0].ID {
		t.Errorf("a word of the hub took something away: %v, it is %q", err, book.Me())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	e.router.Refuse(nil)
	e.start(t)
	waitFor(t, func() bool { return e.router.Connected() && book.CopyOf().ID == "" })
}

// trust.md §10.1: without its list, or without its key, a computer says what to do.
func TestAComputerWithoutItsListSaysSo(t *testing.T) {
	e := newEnv(t)
	client, _ := e.start(t)
	st, err := client.Status(context.Background())
	if err != nil || len(st.Unsigned) != 1 || !strings.HasSuffix(st.Unsigned[0], "Your files stay here. Type: "+contract.SetupCommand("")) {
		t.Errorf("%v, it says %q", err, st.Unsigned)
	}
	checks, err := client.Doctor(context.Background())
	if err != nil || !slices.ContainsFunc(checks, func(c contract.DoctorCheck) bool {
		return c.ID == "machine" && !c.OK && c.Severity == "error" && c.Message == st.Unsigned[0]
	}) {
		t.Errorf("doctor says something else: %v, %+v", err, checks)
	}
}

// locksOnce is a Keychain that is locked for the first looks.
type locksOnce struct {
	*fakes.Secrets
	locked int
}

func (s *locksOnce) Get(ctx context.Context, name contract.KeychainAccount) (string, error) {
	if s.locked > 0 {
		s.locked--
		return "", errors.New("the Keychain is locked")
	}
	return s.Secrets.Get(ctx, name)
}

// trust.md §10.2: a locked Keychain says nothing about this computer. The program waits until it is open, and is not removed.
func TestALockedKeychainIsNoRemovedComputer(t *testing.T) {
	store := &locksOnce{Secrets: fakes.NewSecrets(), locked: 2}
	if err := store.Set(t.Context(), contract.KeychainDeviceToken, "lfd_new"); err != nil {
		t.Fatal(err)
	}
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	d := &Daemon{opts: Options{Secrets: store}, token: "lfd_old", trust: &signing.Keeper{Disk: signing.Open(t.TempDir()), Clock: clock}}
	done := make(chan bool, 1)
	go func() { done <- d.reloadToken(t.Context()) }()
	waitFor(t, func() bool {
		clock.Advance(contract.ReconnectMaxMs * time.Millisecond)
		return len(done) > 0
	})
	if !<-done || d.token != "lfd_new" || store.locked != 0 {
		t.Errorf("the token of the open Keychain is not used: %d looks are left", store.locked)
	}
}
