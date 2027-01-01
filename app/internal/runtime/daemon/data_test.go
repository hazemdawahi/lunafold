package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

// bigSyncer is the file sync of the tests with what big files ask of it.
type bigSyncer struct{ contract.Syncer }

func (bigSyncer) OwnRule(string, string) ([]byte, bool)                          { return nil, false }
func (bigSyncer) DataReady(string) bool                                          { return true }
func (bigSyncer) Entry(string, string, contract.DataStat) *contract.DataEntryRef { return nil }
func (bigSyncer) Told(string, []contract.DataSet)                                {}
func (bigSyncer) Known(string, string) bool                                      { return false }
func (bigSyncer) Leaves(string, string, int64) bool                              { return false }
func (bigSyncer) Elsewhere(string, string, bool) bool                            { return false }
func (bigSyncer) Waits(string, string) bool                                      { return false }
func (bigSyncer) TakeBack(string, []string)                                      {}

type logText struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logText) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logText) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// A laptop with a key for one server: it says its big file and what it reaches, also with another token and after a sleep, and
// stops at once. A Windows PC reaches no server, and opens a file that git ignores only for a command.
func TestADaemonWithBigFiles(t *testing.T) {
	t.Setenv(datasync.TestQuietEnv, "20")
	e := newEnv(t)
	const server = "dev_01jzx5k8q2w3e4r5t6y7v8b9m1"
	var logs logText
	e.opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	e.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return bigSyncer{e.syncer}, nil }
	work := filepath.Join(filepath.Dir(e.paths.Root), "work")
	big, then := filepath.Join(work, "data", "secret-name.bin"), time.Now().Add(-time.Hour)
	key := filepath.Join(e.paths.SecretsDir, "data", server)
	if err := errors.Join(os.MkdirAll(filepath.Dir(big), 0o755), os.WriteFile(filepath.Join(work, ".gitignore"), []byte("data/\n"), 0o644),
		os.WriteFile(big, bytes.Repeat([]byte("big"), 1000), 0o644), os.Chtimes(big, then, then), os.MkdirAll(key, 0o700),
		os.WriteFile(filepath.Join(key, "config"), []byte("Host data\n  HostName gpu.example.com\n  Port 22\n  User luna\n  HostKeyAlias "+server+"\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Data, w.Spaces = true, []contract.Space{{SpaceID: e.spaceID}}
	})
	e.router.On(contract.DataMsgHold, func(contract.Message) (any, error) { return contract.DataHoldResult{}, nil })
	e.router.On(contract.DataMsgSay, func(m contract.Message) (any, error) {
		var said contract.DataSaid
		for _, c := range m.(*contract.DataSayMsg).Changes {
			said.Answers = append(said.Answers, contract.DataAnswer{Set: &contract.DataSet{SpaceID: c.SpaceID, Path: c.Path, Kind: c.Kind, Version: c.Base + 1,
				ManifestID: c.ManifestID, Size: *c.Size, Files: *c.Files, Origin: "dev_01test", Home: "dev_01test", ChangedAt: 1, GoneIn: 1}})
		}
		return said, nil
	})
	var gone atomic.Bool
	e.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		d := contract.Device{DeviceID: server, Kind: contract.DeviceMachine}
		if gone.Load() {
			d.RevokedAt = &d.CreatedAt
		}
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{d}})
	})
	c, done := e.start(t)
	if !slices.Contains(e.router.Hellos()[0].Capabilities, contract.CapabilityData) {
		t.Skip("big files are not switched on here")
	}
	reports := func() []*contract.DataReportMsg { return fakews.OfType[*contract.DataReportMsg](e.router) }
	waitFor(t, func() bool { return len(reports()) > 0 })
	if r := reports()[0]; !onPC && (len(r.Reach) != 1 || r.Reach[0].DeviceID != server) || onPC && len(r.Reach) != 0 || r.Costly || len(r.Busy) != 0 {
		t.Errorf("it reports %+v", r.DataReport)
	}
	waitFor(t, func() bool {
		if onPC {
			return true
		}
		said := fakews.OfType[*contract.DataSayMsg](e.router)
		return len(said) > 0 && said[0].Changes[0].Path == "data/secret-name.bin"
	})

	// Another token: the connection is a new one, and the router hears again what is here. Nothing is opened anew. What ends the
	// one before is done in here: the next one can stand, and its report be there, before that has returned.
	again := func(what string, end func()) {
		t.Helper()
		n := len(e.router.Hellos())
		end()
		waitFor(t, func() bool {
			hellos := 0
			return slices.ContainsFunc(e.router.Received(), func(m contract.Message) bool {
				switch m.(type) {
				case *contract.DeviceHelloMsg:
					hellos++
				case *contract.DataReportMsg:
					return hellos > n
				}
				return false
			})
		})
		if got := strings.Count(logs.String(), "big files work on this device"); got != 1 {
			t.Errorf("%s: the records were opened %d times", what, got)
		}
	}
	if err := e.secrets.Set(t.Context(), contract.KeychainDeviceToken, "lfd_FAKE-other"); err != nil {
		t.Fatal(err)
	}
	old := e.router.Tokens()
	again("another token", func() {
		e.router.End(old[len(old)-1]) // as at the hub: a PC loses the code of a close now and then, and then the next 401 says it
		e.router.Drop(websocket.StatusCode(4401))
	})
	if tokens := e.router.Tokens(); tokens[len(tokens)-1] != "lfd_FAKE-other" {
		t.Error("it came back with the old token")
	}
	again("a sleep", func() {
		for _, kind := range []contract.PowerEventKind{contract.PowerWillSleep, contract.PowerDidWake} {
			if err := c.TestPower(t.Context(), kind); err != nil {
				t.Fatal(err)
			}
		}
	})

	// The owner removes the server: its key goes, and nothing is asked of it any more.
	gone.Store(true)
	for tries := 0; len(reports()[len(reports())-1].Reach) > 0; tries++ { // the list of devices comes a moment after the first report
		if tries == 20 {
			t.Fatal("it still reaches the server")
		}
		again("a removed server", func() { e.router.Drop(websocket.StatusGoingAway) })
	}
	if _, err := os.Lstat(key); !onPC && !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key is still there: %v", err)
	}

	// Another workspace is linked in its place: nothing of it is said, and the rest goes on.
	cfg, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(work), "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Spaces = []contract.LocalSpace{{SpaceID: contract.NewID(contract.IDPrefixSpace, time.Now()), Path: other, Name: "other"}}
	if err := config.Save(e.paths.ConfigFile, cfg); err != nil {
		t.Fatal(err)
	}
	again("another workspace", func() { e.router.Drop(websocket.StatusGoingAway) })
	if s := logs.String(); strings.Contains(s, "secret-name") || strings.Contains(s, "component=data level=WARN") {
		t.Errorf("it logs %s", s)
	}
	if said := fakews.OfType[*contract.DataSayMsg](e.router); onPC && len(said) != 0 {
		t.Errorf("without a command it said %+v", said[0].Changes)
	}
	began := time.Now()
	if err := c.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil || time.Since(began) > 10*time.Second {
			t.Errorf("it stopped after %s: %v", time.Since(began), err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("it did not stop")
	}
}
