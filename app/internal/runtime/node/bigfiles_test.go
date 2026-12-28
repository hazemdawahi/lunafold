package node

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// bigFiles writes down what the node tells the data layer, and answers no order before answer closes.
type bigFiles struct {
	BigFiles // what no test here asks
	mu       sync.Mutex
	calls    []string
	host     datasync.Host
	answer   chan struct{}
}

func (b *bigFiles) note(what string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, what)
}

func (b *bigFiles) noted() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

func (b *bigFiles) On() (on, known bool)                        { return false, false }
func (b *bigFiles) Has(string, string) (contract.DataSet, bool) { return contract.DataSet{}, false }
func (b *bigFiles) Release(context.Context, string, string, int64) (contract.DataStat, error) {
	return contract.DataStat{}, nil
}
func (b *bigFiles) Scanned(string)                               {}
func (b *bigFiles) Changed(string, []string)                     {}
func (b *bigFiles) Needed(context.Context, string, string) error { return nil }
func (b *bigFiles) Coming(string, string) []contract.ComingFile  { return nil }
func (b *bigFiles) Welcome(w contract.DeviceWelcomeMsg) {
	if b.note("welcome"); w.Data {
		b.note("big files")
	}
}
func (b *bigFiles) Connected()    { b.note("connected") }
func (b *bigFiles) Disconnected() {}
func (b *bigFiles) Start(h datasync.Host) {
	b.mu.Lock()
	b.host = h
	b.mu.Unlock()
	b.note("start")
}
func (b *bigFiles) Stop(context.Context) { b.note("stop") }
func (b *bigFiles) Take(msg contract.Message) (any, error) {
	b.note(msg.MsgType())
	d := wsclient.NewDeferred()
	go func() {
		<-b.answer
		d.Resolve(contract.DataTransferResult{Whole: true}, nil)
	}()
	return d, nil
}

func (b *bigFiles) Pause(id string)              { b.note("pause " + id) }
func (b *bigFiles) Resume(id string)             { b.note("resume " + id) }
func (b *bigFiles) Moving(string) (up, down int) { return 2, 1 }
func (b *bigFiles) Warnings() []contract.Warning {
	return []contract.Warning{{Code: contract.WarnInvalidName}}
}

// notingSyncer writes into the same list.
type notingSyncer struct {
	contract.Syncer
	b *bigFiles
}

func (s notingSyncer) Start(ctx context.Context, spaces []contract.LocalSpace, p contract.PathProfile) error {
	s.b.note("sync starts")
	return s.Syncer.Start(ctx, spaces, p)
}

func (s notingSyncer) Stop(ctx context.Context) error {
	s.b.note("sync stops")
	return s.Syncer.Stop(ctx)
}

func (s notingSyncer) Pause(ns, reason string, until time.Time) {
	s.b.note("sync pauses " + ns)
	s.Syncer.Pause(ns, reason, until)
}

func (s notingSyncer) Resume(ns string) {
	s.b.note("sync resumes " + ns)
	s.Syncer.Resume(ns)
}

// What stays on the device is said beside the device's own warnings.
func TestBigFilesWarn(t *testing.T) {
	n, _ := newNode(t, func(c *Config) {
		c.Data = &bigFiles{}
		c.Warnings = func() []contract.Warning { return []contract.Warning{{Code: contract.WarnMirrorUnavailable}} }
	})
	if got := n.warnings(); len(got) != 2 || got[0].Code != contract.WarnMirrorUnavailable || got[1].Code != contract.WarnInvalidName {
		t.Errorf("got %+v", got)
	}
	if n, _ = newNode(t, nil); len(n.warnings()) != 0 {
		t.Error("a device without big files has no warning")
	}
}

// A pause stops the big files with the file sync, and the status says it.
func TestAPauseStopsBigFiles(t *testing.T) {
	b := &bigFiles{}
	n, _ := newNode(t, func(c *Config) {
		c.Data = b
		syncer := c.Components.Syncer
		c.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
			s, err := syncer(d)
			return notingSyncer{s, b}, err
		}
	})
	state := func() contract.DaemonSpaceStatus { return n.Engine.SpaceStatus()[0] }
	if st := state(); st.State != contract.SyncSyncing || st.PendingUploads != 2 || st.PendingDownloads != 1 {
		t.Errorf("big files move: %+v", st)
	}
	n.Pause("spc_1", string(contract.SyncPauseUser), time.Time{})
	if st := state(); st.PendingUploads != 0 || st.PendingDownloads != 0 {
		t.Errorf("paused: %+v", st)
	}
	n.Resume("spc_1")
	if st := state(); st.State != contract.SyncSyncing {
		t.Errorf("resumed: %+v", st)
	}
	if got, want := b.noted(), []string{"sync pauses spc_1", "pause spc_1", "sync resumes spc_1", "resume spc_1"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The file sync keeps the owner's pause over a restart, and ends it at its time. The big files hear both, the first before
// they look at anything (D-681). A pause that is not the owner's is the file sync's alone.
func TestBigFilesFollowThePauseOfTheFileSync(t *testing.T) {
	b := &bigFiles{}
	var changed func(ns string)
	n, _ := newNode(t, func(c *Config) {
		c.Data = b
		syncer := c.Components.Syncer
		c.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
			changed = d.OnStatus
			s, err := syncer(d)
			if err == nil {
				s.Pause("spc_1", string(contract.SyncPauseUser), time.Time{}) // as an earlier process left it
			}
			return s, err
		}
	})
	if err := n.StartSync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := b.noted(), []string{"pause spc_1", "start"}; !slices.Equal(got, want) {
		t.Fatalf("at the start: %v, want %v", got, want)
	}
	n.Syncer.Resume("spc_1") // its time has come: nobody called Resume of the node
	changed("spc_1")
	n.Syncer.Pause("spc_1", string(contract.SyncPauseSpaceTooLarge), time.Time{})
	changed("spc_1")
	if got, want := b.noted()[2:], []string{"resume spc_1", "resume spc_1"}; !slices.Equal(got, want) {
		t.Errorf("then: %v, want %v", got, want)
	}
}

// The data layer runs while the file sync does, never without it, and hears of a welcome before its connection stands.
func TestBigFilesBesideTheFileSync(t *testing.T) {
	b := &bigFiles{answer: make(chan struct{})}
	var given contract.SyncData
	n, p := newNode(t, func(c *Config) {
		c.Data = b
		syncer := c.Components.Syncer
		c.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
			given = d.Data
			s, err := syncer(d)
			return notingSyncer{s, b}, err
		}
	})
	if given != contract.SyncData(b) {
		t.Fatal("the file sync does not ask it")
	}
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Data = true })
	stop := run(t, n)
	waitWelcomed(t, n)
	eventually := func(what string, fn func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !fn(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("it never happened: %s; %v", what, b.noted())
			}
		}
	}
	eventually("it is connected", func() bool { return slices.Contains(b.noted(), "connected") })
	if err := n.StartSync(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"welcome", "big files", "connected", "sync starts", "resume spc_1", "start"} // no pause: said before they look
	if got := b.noted(); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if s := b.host.Spaces(); len(s) != 1 || s[0].Path != here("/Users/sam/proj") || b.host.Self() != n.DeviceID() || b.host.Kind(n.DeviceID()) != contract.DeviceLaptop {
		t.Errorf("the host has %+v and is %s", s, b.host.Self())
	}

	// An order that takes long holds nothing else up, and nothing before it lets go of the order of the others.
	order := &contract.DataTransferMsg{}
	order.Transfer.TransferID = "one"
	for _, m := range []contract.Message{order, &contract.DataCancelMsg{}, &contract.DataChangedMsg{}} {
		if err := p.router.Push(m); err != nil {
			t.Fatal(err)
		}
	}
	eventually("all three are taken", func() bool { return len(b.noted()) == len(want)+3 })
	if got := b.noted()[len(want):]; !slices.Equal(got, []string{contract.DataMsgTransfer, contract.DataMsgCancel, contract.DataMsgChanged}) {
		t.Errorf("taken as %v", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := n.WS.Call(ctx, &contract.DataReportMsg{}); err != nil {
		t.Errorf("an answer of the router waits: %v", err)
	}
	close(b.answer)

	// The folder of the workspace moves: nothing uses the old one when the file sync stops.
	before := len(b.noted())
	profile := n.Profile()
	profile.Spaces = map[string]string{"spc_1": "/Users/sam/other"}
	if err := n.RestartSync(t.Context(), profile, nil); err != nil {
		t.Fatal(err)
	}
	if got := b.noted()[before:]; !slices.Equal(got, []string{"stop", "sync stops", "sync starts", "resume spc_1", "start"}) {
		t.Errorf("at a move: %v", got)
	}
	if s := b.host.Spaces(); len(s) != 1 || s[0].Path != "/Users/sam/other" {
		t.Errorf("the host has %+v", s)
	}
	before = len(b.noted())
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if got := b.noted()[before:]; !slices.Equal(got, []string{"stop", "sync stops"}) {
		t.Errorf("at the end: %v", got)
	}
}

// Without a data layer the file sync and the engine get none, and not an interface around nothing.
func TestNoBigFiles(t *testing.T) {
	n, _ := newNode(t, func(c *Config) {
		syncer := c.Components.Syncer
		c.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
			if d.Data != nil {
				t.Error("the file sync has a data layer")
			}
			return syncer(d)
		}
	})
	if d, e := n.data(); d != nil || e != nil {
		t.Error("there is one")
	}
}

// The owner removes a server: a computer hears of it at once and not only when it asks for a name, so that the key for it goes.
func TestARemovedServerIsHeardOf(t *testing.T) {
	const server = "dev_01jzx5k8q2w3e4r5t6y7v8b9m1"
	n, p := newNode(t, func(c *Config) {
		c.Data = &bigFiles{}
		c.OnValuesChanged = func() {}
	})
	var gone atomic.Bool
	p.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		d := contract.Device{DeviceID: server, Kind: contract.DeviceMachine}
		if gone.Load() {
			d.RevokedAt = &d.CreatedAt
		}
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{d}})
	})
	run(t, n)
	waitWelcomed(t, n)
	eventually := func(what string, fn func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !fn(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("it never happened: %s", what)
			}
		}
	}
	eventually("it knows the server", func() bool { return n.kindOf(server) == contract.DeviceMachine })
	if n.Removed(server) {
		t.Fatal("the server is there")
	}
	gone.Store(true)
	if err := p.router.Push(&contract.ValuesChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	eventually("it hears that the server was removed", func() bool { return n.Removed(server) })
}
