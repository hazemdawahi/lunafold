package values

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// hub is the router of values.md §4 to §6 in memory: names, sealed copies with a counter, yeses, and what was given.
type hub struct {
	mu      sync.Mutex
	devices []contract.Device
	files   []contract.ValuesFile
	sealed  map[copyOf]string
	given   map[copyOf]bool
	yeses   []contract.ValuesYes
	puts    []contract.PutValuesFileRequest
	asks    int
	fetches int
	err     error                     // the answer to everything
	away    map[string]error          // the answer to who fetches the file of this name
	first   func()                    // runs once, before the next PutValuesFile
	asked   func()                    // runs whenever a machine asks
	mine    contract.MyValuesResponse // Asks and Waiting of the answer to a machine
	again   map[contract.ValuesFileRef]int64
	edited  map[contract.ValuesFileRef]int64 // of the names
	now     func() time.Time
}

type copyOf struct {
	contract.ValuesFileRef
	to string
}

func newHub() *hub {
	return &hub{sealed: map[copyOf]string{}, given: map[copyOf]bool{}, edited: map[contract.ValuesFileRef]int64{}, now: time.Now}
}

// from is the hub as one device sees it.
type from struct {
	*hub
	id string
}

func (h from) device() contract.Device {
	return h.devices[slices.IndexFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == h.id })]
}

func (h from) Devices(context.Context) ([]contract.Device, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.devices), h.err
}

func (h from) Values(context.Context) (contract.ValuesView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UnixMilli()
	view := contract.ValuesView{Yeses: slices.Clone(h.yeses), Now: &now}
	for _, f := range h.files {
		f.Copies = slices.Clone(f.Copies)
		view.Files = append(view.Files, f)
	}
	return view, h.err
}

func (h from) PutValuesFile(_ context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error) {
	if f := h.first; f != nil {
		h.first = nil
		f()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return contract.PutValuesFileResponse{}, h.err
	}
	h.puts = append(h.puts, req)
	i := slices.IndexFunc(h.files, func(f contract.ValuesFile) bool { return f.ValuesFileRef == req.ValuesFileRef })
	if i < 0 {
		i = len(h.files)
		h.files = append(h.files, contract.ValuesFile{ValuesFileRef: req.ValuesFileRef})
	}
	now, edited := h.now().UnixMilli(), req.Edited
	if edited != nil && *edited > now {
		edited = &now
	}
	f, res, stored := &h.files[i], contract.PutValuesFileResponse{}, len(req.Copies) == 0
	for _, c := range req.Copies {
		j := slices.IndexFunc(f.Copies, func(v contract.ValuesCopy) bool { return v.To == c.To })
		if j < 0 {
			j = len(f.Copies)
			f.Copies = append(f.Copies, contract.ValuesCopy{To: c.To})
		}
		held, status := &f.Copies[j], contract.CopyStale
		switch {
		case !slices.ContainsFunc(h.devices, func(d contract.Device) bool {
			return d.DeviceID == c.To && d.SealKey == c.SealKey && d.Kind == contract.DeviceMachine
		}):
			status = contract.CopyNoKey
		case c.Replaces == held.Version && c.Version > held.Version:
			*held, status, stored = contract.ValuesCopy{To: c.To, Version: c.Version, SealKey: &c.SealKey, By: h.id, At: now, Edited: edited}, contract.CopyStored, true
			h.sealed[copyOf{req.ValuesFileRef, c.To}] = c.Sealed
		}
		res.Copies = append(res.Copies, contract.CopyResult{To: c.To, Status: status, Version: held.Version})
	}
	when := now // of an older computer
	if edited != nil {
		when = *edited
	}
	if stored && (f.By == h.id || len(f.Names) == 0 || when >= h.edited[req.ValuesFileRef]) {
		f.Names, f.By, f.At, h.edited[req.ValuesFileRef] = req.Names, h.id, now, when
	}
	return res, nil
}

func (h from) covered(p contract.ValuesProject) bool {
	return slices.ContainsFunc(h.yeses, func(y contract.ValuesYes) bool {
		s, err := contract.ParseValuesYesStatement(y.Statement)
		return err == nil && s.Covers(p, h.id, h.device().SealKey)
	})
}

func (h from) MyValues(context.Context) (contract.MyValuesResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asks++
	if h.asked != nil {
		h.asked()
	}
	if h.err != nil {
		return contract.MyValuesResponse{}, h.err
	}
	res := contract.MyValuesResponse{Yeses: slices.Clone(h.yeses), Asks: slices.Clone(h.mine.Asks), Waiting: h.mine.Waiting}
	for _, f := range h.files {
		for _, c := range f.Copies {
			switch {
			case c.To != h.id || c.SealKey == nil || *c.SealKey != h.device().SealKey:
			case h.covered(f.ValuesProject):
				mine := contract.MyValuesFile{ValuesFileRef: f.ValuesFileRef, Version: c.Version}
				if at, is := h.again[f.ValuesFileRef]; is {
					mine.Again = &at
				}
				res.Files = append(res.Files, mine)
			case h.given[copyOf{f.ValuesFileRef, h.id}]:
				res.Ended = append(res.Ended, f.ValuesFileRef)
			}
		}
	}
	return res, nil
}

func (h from) MyValuesCopy(_ context.Context, ref contract.ValuesFileRef) (contract.MyValuesCopy, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fetches++
	if err := h.away[ref.Name]; err != nil {
		return contract.MyValuesCopy{}, err
	}
	for _, f := range h.files {
		for _, c := range f.Copies {
			if h.err == nil && f.ValuesFileRef == ref && c.To == h.id && h.covered(f.ValuesProject) {
				h.given[copyOf{ref, h.id}] = true
				return contract.MyValuesCopy{Version: c.Version, Sealed: h.sealed[copyOf{ref, h.id}]}, nil
			}
		}
	}
	return contract.MyValuesCopy{}, contract.NewError(contract.CodeNotFound, "no such copy")
}

const spc = "spc_01m1kd33y8hkhye7qrcdejqwks"

// allow is the owner's yes for a project ("*": all) on a machine ("*": all); it returns how he takes it back.
func (h *hub) allow(root, device string) (takeBack func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: trustDep, PasskeyID: "psk_1", At: 1, Nonce: "n" + root + device}
	if root != "*" {
		s.Project = &contract.ValuesProject{SpaceID: spc, Root: root}
	}
	for _, d := range h.devices {
		if d.SealKey != "" && (device == "*" || d.DeviceID == device) {
			s.Keys = append(s.Keys, contract.YesKey{DeviceID: d.DeviceID, SealKey: d.SealKey})
		}
	}
	if device != "*" {
		s.DeviceID = &device
	}
	y := contract.ValuesYes{YesID: "yes_" + s.Nonce, Statement: s.Text()}
	h.yeses = append(h.yeses, y)
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.yeses = slices.DeleteFunc(h.yeses, func(o contract.ValuesYes) bool { return o == y })
	}
}

// server is a machine with one space, and what it logged.
type server struct {
	*Machine
	hub   *hub
	id    string
	space string // the space's folder
	logs  *bytes.Buffer
	// refuse is what its check says of every yes, secrets what it was told to keep out of chats last.
	refuse  atomic.Pointer[error]
	secrets atomic.Pointer[[]string]
	clock   contract.Clock
}

// newServer connects a machine. Every value in these tests has "s3cret" in it, so that no log line may.
func newServer(t *testing.T, h *hub, id string) *server {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &server{hub: h, id: id, space: filepath.Join(top, "work", "dev"), logs: &bytes.Buffer{}, clock: contract.SystemClock}
	if err := os.MkdirAll(filepath.Join(top, "state", "values"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.mkdir(t, "shop")
	s.restart(filepath.Join(top, "state", "values"))
	h.mu.Lock()
	h.devices = append(h.devices, contract.Device{DeviceID: id, Kind: contract.DeviceMachine, Name: id, SealKey: s.PublicKey()})
	h.mu.Unlock()
	t.Cleanup(func() {
		if strings.Contains(s.logs.String(), "s3cret") {
			t.Errorf("a value stands in the log:\n%s", s.logs)
		}
		if t.Failed() {
			t.Logf("%s logged:\n%s", id, s.logs)
		}
	})
	return s
}

// restart is a new process on the same disk.
func (s *server) restart(dir string) {
	s.Machine = NewMachine(MachineDeps{Dir: dir, API: from{s.hub, s.id}, DeploymentID: trustDep, DeviceID: s.id, Clock: s.clock,
		Check: func(contract.ValuesYes) error {
			if e := s.refuse.Load(); e != nil {
				return *e
			}
			return nil
		},
		Secrets: func(values []string) { s.secrets.Store(&values) },
		Spaces:  func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spc, Path: s.space, Name: "dev"}} },
		Logger:  slog.New(slog.NewTextHandler(s.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	s.PublicKey() // as its hello does
}

func (s *server) mkdir(t *testing.T, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(s.space, rel), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (s *server) ask(t *testing.T) {
	t.Helper()
	if err := s.Pass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
}

// look is a pass without the router.
func (s *server) look(t *testing.T) {
	t.Helper()
	if err := s.Pass(t.Context(), false); err != nil {
		t.Fatal(err)
	}
}

// has checks a file of the space; "-" is none.
func (s *server) has(t *testing.T, what, rel, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.space, rel))
	got := string(data)
	if os.IsNotExist(err) {
		got = "-"
	} else if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("%s: %s is %.300q, want %.300q", what, rel, got, want)
	}
}

// put is a program of the server that wrote the file a minute ago, an empty one just now.
func (s *server) put(t *testing.T, rel, text string) {
	t.Helper()
	p, at := filepath.Join(s.space, rel), time.Now()
	if text != "" {
		at = at.Add(-time.Minute)
	}
	if err := errors.Join(os.WriteFile(p, []byte(text), 0o600), os.Chtimes(p, at, at)); err != nil {
		t.Fatal(err)
	}
}

func fileRef(root, name string) contract.ValuesFileRef {
	return contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: spc, Root: root}, Name: name}
}

// seal puts the next copy of a file for a machine at the hub, as an older computer does.
func (h *hub) seal(t *testing.T, to string, ref contract.ValuesFileRef, text string) {
	t.Helper()
	h.sealOf(t, to, ref, text, nil)
}

// sealOf does so for a file that got its text at that time.
func (h *hub) sealOf(t *testing.T, to string, ref contract.ValuesFileRef, text string, edited *int64) {
	t.Helper()
	version, key := int64(1), ""
	for _, f := range h.files {
		for _, c := range f.Copies {
			if f.ValuesFileRef == ref && c.To == to {
				version = c.Version + 1
			}
		}
	}
	for _, d := range h.devices {
		if d.DeviceID == to {
			key = d.SealKey
		}
	}
	sealed, err := contract.Seal(key, contract.EnvSealContext(trustDep, to, ref, version), []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	res, err := from{h, "dev_mac"}.PutValuesFile(t.Context(), contract.PutValuesFileRequest{ValuesFileRef: ref, Names: []string{}, Edited: edited,
		Copies: []contract.SealedCopy{{To: to, SealKey: key, Version: version, Replaces: version - 1, Sealed: sealed}}})
	if err != nil || res.Copies[0].Status != contract.CopyStored {
		t.Fatalf("stored %+v %v", res, err)
	}
}
