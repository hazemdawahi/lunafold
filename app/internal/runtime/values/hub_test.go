package values

import (
	"bytes"
	"cmp"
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
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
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
	lists   []map[string][]string     // what each question had with it
	again   map[contract.ValuesFileRef]int64
	edited  map[contract.ValuesFileRef]int64 // of the names
	now     func() time.Time
	// computers are the owner's, and refusals who could not check which one's yes (values.md §10). ended are the files of which a
	// computer has to hear that another project is at their place.
	computers []contract.ValuesComputer
	refusals  []string
	ownerKeys []contract.OwnerKey
	ended     map[copyOf]bool
	in        map[copyOf]inFile // of the computers in ValuesFile.On
	unheard   error             // the answer to who says what is in his files
}

type copyOf struct {
	contract.ValuesFileRef
	to string
}

func newHub() *hub {
	return &hub{sealed: map[copyOf]string{}, given: map[copyOf]bool{}, edited: map[contract.ValuesFileRef]int64{}, ended: map[copyOf]bool{}, in: map[copyOf]inFile{}, now: time.Now}
}

// inFile is what a computer has in its file: the names now, nil when it is gone or nobody knows them, those that it had before,
// when it got its text, and when it said that the file stays there as it is, 0 for never.
type inFile struct {
	names, past []string
	own, asIs   int64
}

// has is all that the router knows of a file on one computer (values.md §10.5).
type has struct {
	contract.ValuesOn
	inFile
}

// brings and missing are the router's half of there.
func (o has) brings(more bool, when int64) bool {
	return o.Edited == nil || when <= o.At && (more || when > *o.Edited+contract.ValuesLookIntervalMs)
}

func (o has) missing(names []string) []string {
	if o.names == nil || o.asIs > 0 || len(o.names) >= contract.ValueNamesMax {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(o.names, n) || slices.Contains(o.past, n) })
}

// on is who has a file, and names are those in it anywhere, without what the latest edit took out.
func (h *hub) on(f contract.ValuesFile) (all []has, names []string) {
	for _, o := range f.On {
		all = append(all, has{o, h.in[copyOf{f.ValuesFileRef, o.DeviceID}]})
	}
	removed := slices.ContainsFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == f.By && d.RevokedAt != nil })
	if (len(f.Names) > 0 || f.Left != "") && onOf(f, f.By) == nil && !removed {
		o := has{contract.ValuesOn{DeviceID: f.By, At: f.At, Edited: cmp.Or(f.Edited, &f.At)}, inFile{own: *cmp.Or(f.Edited, &f.At)}}
		if f.Left == "" {
			o.names = f.Names
		}
		all = append(all, o)
	}
	var out []string
	for _, o := range all {
		if names = append(names, o.names...); o.DeviceID == f.By {
			out = o.past
		}
	}
	slices.Sort(names)
	return all, slices.DeleteFunc(slices.Compact(names), func(n string) bool { return slices.Contains(out, n) })
}

// shown is a file as GET /v1/values has it.
func (h *hub) shown(f contract.ValuesFile) contract.ValuesFile {
	all, names := h.on(f)
	f.Copies = slices.Clone(f.Copies)
	if len(f.On) == 0 {
		return f // nobody has it but the one whose names those are
	}
	f.On = nil
	for _, o := range all {
		o.Lacks, o.AsIs = o.missing(names), o.asIs > 0
		f.On = append(f.On, o.ValuesOn)
	}
	return f
}

// says keeps what a computer said of its file. compared is when the copy was edited that it compared that with, nil for none.
// file: the file's own entry says the same from now on.
func (h *hub) says(f *contract.ValuesFile, id string, now inFile, compared *int64, file bool) {
	all, _ := h.on(*f)
	others := slices.ContainsFunc(all, func(o has) bool { return o.DeviceID != id && o.names != nil })
	whole := compared != nil && *compared == now.own // the text of the copy, which replaced that of an earlier one
	took := compared != nil
	if compared == nil && (!others || now.names == nil) {
		compared = &now.own
	}
	is := has{contract.ValuesOn{DeviceID: id, At: h.now().UnixMilli(), Edited: compared}, now}
	if i := slices.IndexFunc(all, func(o has) bool { return o.DeviceID == id }); i >= 0 {
		was := all[i]
		if was.Edited != nil && (compared == nil || *was.Edited > *compared) {
			is.Edited = was.Edited
		}
		if was.Edited != nil || is.Edited == nil {
			is.At = was.At
		}
		if is.past = slices.Clone(was.past); !whole {
			is.past = append(is.past, was.names...)
		}
		is.past = slices.DeleteFunc(is.past, func(n string) bool { return slices.Contains(now.names, n) })
		if onOf(*f, id) != nil {
			is.own = max(is.own, was.own) // a merge is as new as its newest part (values.md §10.5)
		}
		switch {
		case now.asIs > 0 && was.names != nil: // they are in it as before (values.md §10.5)
			is.names, is.past, is.own = was.names, was.past, was.own
		case now.asIs == 0 && !took && now.own <= was.asIs:
			is.asIs = was.asIs
		}
	}
	f.On = slices.Clone(f.On)
	switch row := onOf(*f, id); {
	case row != nil:
		*row = is.ValuesOn
	case file && !others && len(is.past) == 0:
		return
	default:
		f.On = append(f.On, is.ValuesOn)
	}
	h.in[copyOf{f.ValuesFileRef, id}] = is.inFile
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
		view.Files = append(view.Files, h.shown(f))
	}
	view.Computers = slices.Clone(h.computers)
	view.OwnerKeys = slices.Clone(h.ownerKeys)
	return view, h.err
}

// computer is one of the owner's that may take values now; nil: none.
func (h *hub) computer(id, key string) *contract.ValuesComputer {
	for i, c := range h.computers {
		if c.DeviceID == id && c.SealKey != nil && *c.SealKey == key && c.Yes != nil && c.Apart == "" {
			return &h.computers[i]
		}
	}
	return nil
}

// waits is how many copies of a file nobody took yet. One that was taken leaves its version behind.
func waits(f contract.ValuesFile) (n int) {
	for _, c := range f.Copies {
		if c.SealKey != nil {
			n++
		}
	}
	return n
}

func (h from) HaveValues(_ context.Context, req contract.ValuesHaveRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := cmp.Or(h.err, h.unheard); err != nil {
		return err
	}
	for _, ref := range req.Ended {
		delete(h.ended, copyOf{ref, h.id})
	}
	now := h.now().UnixMilli()
	for _, here := range req.Files {
		i := slices.IndexFunc(h.files, func(f contract.ValuesFile) bool { return f.ValuesFileRef == here.ValuesFileRef })
		if i < 0 {
			continue
		}
		f, own, compared := &h.files[i], now, (*int64)(nil)
		if j := slices.IndexFunc(f.Copies, func(c contract.ValuesCopy) bool { return c.To == h.id }); here.Version != nil && j >= 0 {
			c := &f.Copies[j]
			if c.Version != *here.Version && c.SealKey != nil {
				continue // a newer one came since
			}
			if c.Version == *here.Version {
				edited := *cmp.Or(c.Edited, &c.At)
				c.SealKey, compared = nil, &edited
				delete(h.sealed, copyOf{f.ValuesFileRef, h.id})
			}
		}
		if here.Edited != nil {
			own = min(*here.Edited, now)
		}
		is := inFile{names: here.Names, own: own}
		if here.Version != nil && here.Names == nil {
			is.asIs = now
		}
		h.says(f, h.id, is, compared, false)
	}
	return nil
}

// moved is what the router does when the computer by moved the folder of a project away (values.md §5.4, §10.5).
func (h *hub) moved(root, by string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.files {
		f := &h.files[i]
		if f.Root != root {
			continue
		}
		f.Names, f.Left, f.On = []string{}, "", nil
		for j := range f.Copies {
			f.Copies[j].SealKey = nil
			delete(h.sealed, copyOf{f.ValuesFileRef, f.Copies[j].To})
		}
		for _, c := range h.computers {
			if c.DeviceID != by {
				h.ended[copyOf{f.ValuesFileRef, c.DeviceID}] = true
			}
		}
	}
}

func (h from) RefuseValues(_ context.Context, deviceID, sealKey string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refusals = append(h.refusals, h.id+" "+deviceID+" "+sealKey)
	return h.err
}

func (h from) PutValuesFile(_ context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error) {
	if f := h.first; f != nil {
		h.first = nil
		f()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := cmp.Or(h.err, h.unheard); err != nil {
		return contract.PutValuesFileResponse{}, err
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
	when := now // of an older computer
	if edited != nil {
		when = *edited
	}
	f, res, stored := &h.files[i], contract.PutValuesFileResponse{}, len(req.Copies) == 0
	all, _ := h.on(*f)
	for _, c := range req.Copies {
		j := slices.IndexFunc(f.Copies, func(v contract.ValuesCopy) bool { return v.To == c.To })
		if j < 0 {
			j = len(f.Copies)
			f.Copies = append(f.Copies, contract.ValuesCopy{To: c.To})
		}
		held, status := &f.Copies[j], contract.CopyStale
		follows := held.SealKey != nil && held.By == h.id // what still waits is as the file that it is of
		switch {
		case !slices.ContainsFunc(h.devices, func(d contract.Device) bool {
			return d.DeviceID == c.To && d.SealKey == c.SealKey && d.Kind == contract.DeviceMachine
		}) && h.computer(c.To, c.SealKey) == nil && !slices.ContainsFunc(h.ownerKeys, func(k contract.OwnerKey) bool {
			return k.PasskeyID == c.To && k.SealKey == c.SealKey
		}):
			status = contract.CopyNoKey
		case !follows && slices.ContainsFunc(all, func(o has) bool { return o.DeviceID == c.To && !o.brings(len(o.missing(req.Names)) > 0, when) }): // it has it
		case c.Replaces == held.Version && c.Version > held.Version:
			*held, status, stored = contract.ValuesCopy{To: c.To, Version: c.Version, SealKey: &c.SealKey, By: h.id, At: now, Edited: edited}, contract.CopyStored, true
			h.sealed[copyOf{req.ValuesFileRef, c.To}] = c.Sealed
		}
		res.Copies = append(res.Copies, contract.CopyResult{To: c.To, Status: status, Version: held.Version})
	}
	// Another computer's names stand when its edit is later, and one without the file says nothing of the one there (values.md
	// §4.2).
	was := f.By
	// One edit that is sent again, also by a computer that took the whole text, can have a time that is a little off.
	again := edited != nil && f.Edited != nil && slices.Equal(f.Names, req.Names) && max(*f.Edited-*edited, *edited-*f.Edited) <= contract.ValuesLookIntervalMs
	none := len(req.Names) == 0 && (req.Left != "" || edited != nil)
	stands := was != "" && was != h.id && (none && (len(f.Names) > 0 || f.Left != "") || !none && len(f.Names) > 0 && (again || h.edited[req.ValuesFileRef] > when))
	same := was == h.id && again && f.Left == req.Left
	if is := (inFile{own: when}); stored {
		if len(req.Names)+len(req.Copies) > 0 {
			is.names = append([]string{}, req.Names...)
		}
		if is.names != nil || req.Left != "" || slices.ContainsFunc(all, func(o has) bool { return o.DeviceID == h.id }) {
			h.says(f, h.id, is, nil, !stands && (same || was != h.id)) // an edit moves the time of the file's own entry
		}
		if !stands && !same {
			if i := slices.IndexFunc(all, func(o has) bool { return o.DeviceID == was }); i >= 0 && was != h.id && onOf(*f, was) == nil {
				f.On, h.in[copyOf{f.ValuesFileRef, was}] = append(f.On, all[i].ValuesOn), all[i].inFile // it still has its file
			}
			f.Names, f.By, f.At, f.Edited, f.Left, h.edited[req.ValuesFileRef] = req.Names, h.id, now, edited, req.Left, when
		}
	}
	if was == h.id && (req.Left == "" || req.Left == envfile.WhyTracked) && len(req.Names)+len(req.Copies) == 0 { // gone from the one that sent it
		for j, c := range f.Copies {
			if !slices.ContainsFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == c.To && d.Kind == contract.DeviceMachine }) {
				f.Copies[j].SealKey = nil
				delete(h.sealed, copyOf{req.ValuesFileRef, c.To})
			}
		}
	}
	return res, nil
}

func (h from) covered(p contract.ValuesProject) bool {
	return slices.ContainsFunc(h.yeses, func(y contract.ValuesYes) bool {
		s, err := contract.ParseValuesYesStatement(y.Statement)
		return err == nil && s.Covers(p, h.id, h.device().SealKey)
	})
}

func (h from) MyValues(_ context.Context, lists map[string][]string) (contract.MyValuesResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asks++
	h.lists = append(h.lists, lists)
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
			case h.computer(h.id, *c.SealKey) != nil || h.covered(f.ValuesProject):
				mine := contract.MyValuesFile{ValuesFileRef: f.ValuesFileRef, Version: c.Version}
				if at, is := h.again[f.ValuesFileRef]; is {
					mine.Again = &at
				}
				res.Files = append(res.Files, mine)
			case h.given[copyOf{f.ValuesFileRef, h.id}]:
				res.Ended = append(res.Ended, f.ValuesFileRef)
			}
		}
		if h.ended[copyOf{f.ValuesFileRef, h.id}] {
			res.Ended = append(res.Ended, f.ValuesFileRef)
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
			if h.err == nil && f.ValuesFileRef == ref && c.To == h.id && (c.SealKey != nil && h.computer(h.id, *c.SealKey) != nil || h.covered(f.ValuesProject)) {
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
