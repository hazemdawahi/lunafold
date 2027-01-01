package sync

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"maps"
	"os"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// Every device of the harness has a real key and a place on a real list (state.md §18), and the hub takes signed changes only.
// The machines are made once for the whole run: a test gives each of its devices one of them, and a deviceBook says the
// device's own short id and name in the place of the machine's.

// withoutBook is the first line of a test of something that is not in the launch: its devices and its hub sign and check nothing.
func withoutBook(t testing.TB, why string) {
	t.Helper()
	if why == "" {
		t.Fatal("say why this test runs without a Book")
	}
	unsignedTests.Store(t.Name(), true)
	t.Cleanup(func() { unsignedTests.Delete(t.Name()) })
}

var unsignedTests gosync.Map

// asThePage runs a test in which the page is the other writer twice: as it was, without a Book, and with one, where another computer
// writes in its place, since the page may not.
func asThePage(t *testing.T, test func(t *testing.T, web string)) {
	t.Run("the page", func(t *testing.T) {
		withoutBook(t, "the page writes")
		test(t, "wss_web")
	})
	t.Run("a computer", func(t *testing.T) { test(t, "dev_web") })
}

// web is who writes in the place of the page: the page itself in a test without a Book.
func (c *cluster) web() string {
	if c.signs == nil {
		return "wss_web"
	}
	return "dev_web"
}

func hasBook(t testing.TB) bool {
	for name := t.Name(); ; {
		if _, off := unsignedTests.Load(name); off {
			return false
		}
		i := strings.LastIndexByte(name, '/')
		if i < 0 {
			return true
		}
		name = name[:i]
	}
}

// runTB is what signtest needs of a test, for the whole run.
type runTB struct {
	testing.TB
	dirs []string
}

func (r *runTB) Helper()           {}
func (r *runTB) Fatal(args ...any) { panic(args) }
func (r *runTB) TempDir() string {
	dir, err := os.MkdirTemp("", "sync-world-")
	if err != nil {
		panic(err)
	}
	r.dirs = append(r.dirs, dir)
	return dir
}

var theRun runTB

func TestMain(m *testing.M) {
	if err := takeShare(os.Getenv(shareEnv)); err != nil {
		panic(err)
	}
	code := m.Run()
	for _, dir := range theRun.dirs {
		_ = os.RemoveAll(dir)
	}
	os.Exit(code)
}

const (
	poolComputers = 16
	poolServers   = 8
)

func machineKinds(computers, servers int) []contract.MachineKind {
	return append(slices.Repeat([]contract.MachineKind{contract.KindComputer}, computers), slices.Repeat([]contract.MachineKind{contract.KindServer}, servers)...)
}

var sharedWorld = gosync.OnceValue(func() *signtest.World { return signtest.New(&theRun, machineKinds(poolComputers, poolServers)...) })

// seat is the machine of the list that a device of the harness is.
type seat struct {
	id, name string
	m        *signtest.Machine
	kind     contract.MachineKind
}

// machines are the seats of one cluster, and the lists that its hub has.
type machines struct {
	t    testing.TB
	w    *signtest.World
	mu   gosync.Mutex
	kind map[string]contract.MachineKind // by the machine's id
	of   map[string]*seat                // by the device's id
	by   map[string]*seat                // by the machine's id
	// lists are those of the hub, the newest last. own: this cluster has a world of its own, whose list can change.
	lists []contract.Signed
	list  contract.MachineList
	own   bool
	// hides: the hub gives out no list with this number or a higher one. 0: it gives all of them.
	hides int64
	// saysYes: the hub says that it has every list that a computer gives it, and keeps none.
	saysYes bool
}

func newMachines(t testing.TB, w *signtest.World, own bool) *machines {
	t.Helper()
	first, err := w.M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	ms := &machines{t: t, w: w, own: own, kind: map[string]contract.MachineKind{}, of: map[string]*seat{}, by: map[string]*seat{},
		lists: []contract.Signed{first}, list: w.M[0].List()}
	for _, m := range ms.list.Machines {
		ms.kind[m.ID] = m.Kind
	}
	return ms
}

// ownList gives the cluster machines of its own, whose list can change. It comes before the first device.
func (c *cluster) ownList() {
	c.t.Helper()
	if c.signs == nil || len(c.signs.of) > 0 {
		c.t.Fatal("ownList comes first, in a test with a Book")
	}
	w := signtest.New(c.t, machineKinds(4, 3)...)
	c.signs = newMachines(c.t, w, true)
	for _, m := range w.M {
		m.Hub = c.signs
	}
	c.base.SetSigned(c.signs.hub(c.isServer))
}

func machineKind(k contract.DeviceKind) contract.MachineKind {
	if k == contract.DeviceMachine {
		return contract.KindServer
	}
	return contract.KindComputer
}

// sit gives a device its machine.
func (ms *machines) sit(id, name string, kind contract.DeviceKind) *seat {
	ms.t.Helper()
	ms.mu.Lock()
	defer ms.mu.Unlock()
	want := machineKind(kind)
	if s := ms.of[id]; s != nil {
		if s.kind != want {
			ms.t.Fatalf("%s is a %s on the list and not a %s: say its kind in c.kinds before it commits", id, s.kind, want)
		}
		return s
	}
	for _, m := range ms.w.M {
		if ms.by[m.ID] == nil && ms.kind[m.ID] == want {
			s := &seat{id: id, name: name, m: m, kind: want}
			ms.of[id], ms.by[m.ID] = s, s
			return s
		}
	}
	ms.t.Fatalf("no %s is left for %s", want, id)
	return nil
}

func (ms *machines) seatOf(id string) *seat {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.of[id]
}

// machineID is the id on the list of a device's id, and deviceID the other way round. An unknown one stays as it is.
func (ms *machines) machineID(id string) string {
	if s := ms.seatOf(id); s != nil {
		return s.m.ID
	}
	return id
}

func (ms *machines) deviceID(id string) string {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if s := ms.by[id]; s != nil {
		return s.id
	}
	return id
}

func (ms *machines) named(m contract.Machine) contract.Machine {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if s := ms.by[m.ID]; s != nil {
		m.ID, m.Name = s.id, s.name
	}
	return m
}

// told is a list with the ids and names of the devices. Machines that are no device of this test are left out.
func (ms *machines) told(l contract.MachineList) contract.MachineList {
	all := l.Machines
	l.Machines = nil
	for _, m := range all {
		if n := ms.named(m); n.ID != m.ID {
			l.Machines = append(l.Machines, n)
		}
	}
	lost := l.Lost
	l.Lost = nil
	for _, id := range lost {
		l.Lost = append(l.Lost, ms.deviceID(id))
	}
	return l
}

// Lists and PutList are the hub's side of the lists (signing.Hub).
func (ms *machines) Lists(_ context.Context, after int64) ([]contract.Signed, bool, error) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	var out []contract.Signed
	for _, l := range ms.lists {
		if l.List > after && (ms.hides == 0 || l.List < ms.hides) {
			out = append(out, l)
		}
	}
	return out, false, nil
}

func (ms *machines) PutList(_ context.Context, l contract.Signed) error {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.saysYes || slices.ContainsFunc(ms.lists, func(has contract.Signed) bool { return has.Sig == l.Sig }) { // it has that one, also when it hides it
		return nil
	}
	return contract.NewError(contract.CodeForbidden, "the tests give the hub its lists")
}

// change makes the next list with the yes of a computer, and gives it to the hub. The devices hear of it at once, but for what the hub hides.
func (ms *machines) change(by string, change func(*contract.MachineList)) {
	ms.t.Helper()
	if !ms.own {
		ms.t.Fatal("this list is every test's: call c.ownList() first")
	}
	signer := ms.seatOf(by)
	i := slices.IndexFunc(ms.w.M, func(m *signtest.Machine) bool { return m == signer.m })
	next := ms.w.Next(i, change)
	if err := signer.m.Take([]contract.Signed{next}); err != nil {
		ms.t.Fatal(err)
	}
	ms.mu.Lock()
	ms.lists, ms.list = append(ms.lists, next), signer.m.List()
	seats := slices.Collect(maps.Values(ms.of))
	ms.mu.Unlock()
	for _, s := range seats { // the hub tells every machine of it (trust.changed), and each one asks
		if err := s.m.Fresh(testCtx(ms.t)); err != nil {
			ms.t.Fatal(err)
		}
	}
}

// takeOff takes a device off the list.
func (ms *machines) takeOff(by, off string) {
	ms.t.Helper()
	id := ms.machineID(off)
	ms.change(by, func(l *contract.MachineList) {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	})
}

// byCode brings in a computer with the recovery code (trust.md §16.1), which nobody starts here: lost are the devices that the person lost,
// and out those that were removed before. Every other machine stays on the list.
func (ms *machines) byCode(name string, lost, out []string) (id string) {
	ms.t.Helper()
	if !ms.own {
		ms.t.Fatal("this list is every test's: call c.ownList() first")
	}
	var broke, gone []string
	for _, d := range lost {
		broke = append(broke, ms.machineID(d))
	}
	for _, d := range append(slices.Clone(lost), out...) {
		gone = append(gone, ms.machineID(d))
	}
	m, line := ms.w.Machine(contract.KindComputer)
	m.Hub = ms
	ms.mu.Lock()
	lists := slices.Clone(ms.lists)
	ms.mu.Unlock()
	next, err := ms.w.Code.SignNext(signtest.Workspace, lists[len(lists)-1], time.Now().UnixMilli(), func(l *contract.MachineList) {
		l.Machines = append(slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return slices.Contains(gone, m.ID) }), line)
		l.Lost = broke
	})
	if err != nil {
		ms.t.Fatal(err)
	}
	if err := m.Begin(signtest.Workspace, append(lists, next)...); err != nil {
		ms.t.Fatal(err)
	}
	return ms.sits(name, m, next)
}

// byYes brings in a computer with the yes of the device by, which nobody starts here. It follows the lists from that one's newest on.
func (ms *machines) byYes(by, name string) (id string) {
	ms.t.Helper()
	signer := ms.seatOf(by).m
	m, line := ms.w.Machine(contract.KindComputer)
	m.Hub = ms
	ms.mu.Lock()
	last := ms.lists[len(ms.lists)-1]
	ms.mu.Unlock()
	next := ms.w.Next(slices.Index(ms.w.M, signer), func(l *contract.MachineList) { l.Machines = append(l.Machines, line) })
	if err := m.Begin(signtest.Workspace, last, next); err != nil {
		ms.t.Fatal(err)
	}
	return ms.sits(name, m, next)
}

// sits gives the machine m its device, and the list that brought it in to the hub and to all others.
func (ms *machines) sits(name string, m *signtest.Machine, next contract.Signed) (id string) {
	ms.t.Helper()
	id = "dev_" + strings.ToLower(name)
	ms.mu.Lock()
	s := &seat{id: id, name: name, m: m, kind: contract.KindComputer}
	ms.of[id], ms.by[m.ID], ms.kind[m.ID] = s, s, s.kind
	ms.lists, ms.list = append(ms.lists, next), m.List()
	seats := slices.Collect(maps.Values(ms.of))
	ms.mu.Unlock()
	for _, s := range seats {
		if err := s.m.Fresh(testCtx(ms.t)); err != nil {
			ms.t.Fatal(err)
		}
	}
	return id
}

// hub is what the fake hub asks of the lists. It checks a signature as the real one does, with the key of its newest list.
func (ms *machines) hub(server func(id string) bool) *fakes.SignedHub {
	newest := func() contract.MachineList {
		ms.mu.Lock()
		defer ms.mu.Unlock()
		return ms.list
	}
	return &fakes.SignedHub{
		List: func() contract.MachineList { return ms.told(newest()) },
		Checks: func(ns string, e contract.Entry, s contract.ChangeSigned) bool {
			s.By = ms.machineID(s.By)
			list := newest()
			i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == s.By })
			if i < 0 {
				return false
			}
			m := list.Machines[i]
			if m.Kind == contract.KindServer && (m.Files != contract.FilesAll || e.NeverSyncOverride) {
				return false
			}
			raw, err := testSignedParts(ns, e, s.Before, s.Stamp).Bytes(signtest.Workspace, s.SignedHead)
			key, err2 := base64.RawURLEncoding.DecodeString(m.Day)
			sig, err3 := base64.RawURLEncoding.DecodeString(s.Sig)
			return err == nil && err2 == nil && err3 == nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, raw, sig)
		},
		Server: server,
	}
}

func (c *cluster) isServer(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.kinds[id] == contract.DeviceMachine
}

// TestMachines are the keys and the list for the tests from outside of this package, whose hub is st.
type TestMachines struct{ ms *machines }

func NewTestMachines(t testing.TB, st *fakes.Storage) *TestMachines {
	ms := newMachines(t, sharedWorld(), false)
	st.SetSigned(ms.hub(nil))
	return &TestMachines{ms}
}

// Book is the Book of a device.
func (m *TestMachines) Book(id, name string, kind contract.DeviceKind) contract.ChangeBook {
	return deviceBook{m.ms, m.ms.sit(id, name, kind)}
}

// testSignedParts are the parts of trust.md §2.3, written once more here so that the tests do not lean on the code they test.
func testSignedParts(ns string, e contract.Entry, before, stamp int64) contract.SignedChange {
	c := contract.SignedChange{Namespace: ns, Path: e.Path, Kind: contract.SignedChangeKind(e.Kind), Before: before, Stamp: stamp}
	switch c.Kind {
	case contract.ChangeFile, contract.ChangeSymlink:
		c.Content, c.MtimeMs, c.BytesFrom, c.Override, c.Result, c.Cut, c.Wal = e.ContentID, e.MtimeMs, e.BytesFrom, e.NeverSyncOverride, e.Result, e.Cut, e.Wal
		c.Exec = e.Exec && c.Kind == contract.ChangeFile
	case contract.ChangeDir:
		c.MtimeMs = e.MtimeMs
	}
	return c
}

// deviceBook is a device's Book: its machine's, with the ids and names of the devices.
type deviceBook struct {
	ms *machines
	s  *seat
}

var _ contract.ChangeBook = deviceBook{}

// book is the Book of a device; nil in a test without one.
func (c *cluster) book(id, name string, kind contract.DeviceKind) contract.ChangeBook {
	c.t.Helper()
	if c.signs == nil {
		return nil
	}
	return deviceBook{c.signs, c.signs.sit(id, name, kind)}
}

func (b deviceBook) Me() string {
	if b.s.m.Me() == "" {
		return ""
	}
	return b.s.id
}

func (b deviceBook) List() contract.MachineList { return b.ms.told(b.s.m.List()) }

func (b deviceBook) Place() int { return b.s.m.Place() }

func (b deviceBook) Since(n int64, hash string) []contract.TakenList {
	out := b.s.m.Since(n, hash)
	for i := range out {
		out[i].MachineList, out[i].By = b.ms.told(out[i].MachineList), b.ms.deviceID(out[i].By)
	}
	return out
}

func (b deviceBook) Fresh(ctx context.Context) error {
	if !b.ms.own {
		return nil
	}
	return b.s.m.Fresh(ctx)
}

func (b deviceBook) SignChangeAt(ns string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error) {
	s, err := b.s.m.SignChangeAt(ns, e, before, stamp)
	s.By = b.ms.deviceID(s.By)
	return s, err
}

func (b deviceBook) CheckChange(ns string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error) {
	s.By = b.ms.machineID(s.By)
	m, err := b.s.m.CheckChange(ns, e, s)
	return b.ms.named(m), err
}

func (b deviceBook) Ever(ns string, e contract.Entry, s contract.ChangeSigned) bool {
	s.By = b.ms.machineID(s.By)
	return b.s.m.Ever(ns, e, s)
}

func (b deviceBook) Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	s, err := b.s.m.Sign(purpose, text)
	s.By = b.ms.deviceID(s.By)
	return s, err
}

func (b deviceBook) Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error) {
	s.By = b.ms.machineID(s.By)
	m, err := b.s.m.Check(purpose, s)
	return b.ms.named(m), err
}

// signedAs makes of changes what a device sends (state.md §18.1): one change for each path, each folder with a mkdir of its
// own, and all of them signed over what the hub has there now. front is how many mkdirs stand in front of them.
func (c *cluster) signedAs(id, name string, changes []contract.Change) (out []contract.Change, front int) {
	c.t.Helper()
	if c.signs == nil || !strings.HasPrefix(id, contract.IDPrefixDevice) {
		return changes, 0
	}
	c.mu.Lock()
	kind := cmp.Or(c.kinds[id], contract.DeviceLaptop)
	c.mu.Unlock()
	book := c.book(id, name, kind)
	below := func(root string) (all []contract.Entry) {
		for _, p := range c.remotePaths("") {
			if e, ok := c.entry(p); ok && (p == root || strings.HasPrefix(p, root+"/")) {
				all = append(all, e)
			}
		}
		return all
	}
	gone := func(root string, base *contract.Base, seen *int64) (dels []contract.Change) {
		stays := map[string]bool{}
		for _, e := range slices.Backward(below(root)) { // the deepest first
			if seen != nil && e.Version > *seen || stays[e.Path] {
				stays[parentOf(e.Path)] = true
				continue
			}
			b := contract.BaseVersion(e.Version)
			if e.Path == root {
				b = base
			}
			dels = append(dels, contract.Delete(e.Path, b, false))
		}
		if len(dels) == 0 && len(stays) == 0 {
			dels = append(dels, contract.Delete(root, base, false)) // the hub's answer to it is the test's
		}
		return dels
	}
	var single []contract.Change
	for _, ch := range changes {
		switch {
		case ch.Signed != nil:
			single = append(single, ch)
		case ch.Op == contract.OpDelete && ch.Recursive != nil && *ch.Recursive:
			single = append(single, gone(ch.Path, ch.Base, ch.SeenSeq)...)
		case ch.Op == contract.OpMove || ch.Op == contract.OpCopy:
			for _, e := range below(ch.From) {
				to, base := ch.To+strings.TrimPrefix(e.Path, ch.From), contract.BaseAbsent()
				if e.Path == ch.From && ch.ToBase != nil {
					base = ch.ToBase
				}
				one := contract.Mkdir(to, base, e.MtimeMs)
				if e.Kind != contract.EntryDir {
					size, exec, mtime := e.Size, e.Exec, e.MtimeMs
					one = contract.Change{Op: contract.OpPut, Path: to, Base: base, Kind: e.Kind, Size: &size, Chunks: e.Chunks, CRC32: e.CRC32,
						ContentID: e.ContentID, Exec: &exec, MtimeMs: &mtime, Target: e.Target}
					if from := cmp.Or(e.BytesFrom, e.DeviceID); from != id {
						one.BytesFrom = from
					}
				} else if ch.Op == contract.OpMove {
					version := e.Version
					one.MovedFrom, one.MovedFromVersion = e.Path, &version
				}
				single = append(single, one)
			}
			if ch.Op == contract.OpMove {
				single = append(single, gone(ch.From, ch.Base, nil)...)
			}
		default:
			ch.Recursive = nil
			single = append(single, ch)
		}
	}
	there := map[string]bool{}
	for _, ch := range single {
		there[ch.Path] = there[ch.Path] || ch.Op == contract.OpMkdir
	}
	var parents []contract.Change
	for _, ch := range single {
		if ch.Op != contract.OpPut && ch.Op != contract.OpMkdir {
			continue
		}
		var up []contract.Change
		for p := parentOf(ch.Path); p != "" && !there[p]; p = parentOf(p) {
			if _, ok := c.entry(p); ok {
				break
			}
			there[p] = true
			up = append(up, contract.Mkdir(p, contract.BaseAbsent(), time.Now().UnixMilli()))
		}
		slices.Reverse(up)
		parents = append(parents, up...)
	}
	out = append(parents, single...)
	stamp := time.Now().UnixMilli() // one for the whole commit: a database and its -wal have the same (D-1442)
	for _, ch := range out {
		stamp = max(stamp, c.stampAt(ch.Path)+1)
	}
	for i, ch := range out {
		if ch.Signed != nil {
			continue
		}
		before := c.stampAt(ch.Path)
		s, err := book.SignChangeAt(testNS, sentEntry(ch), before, stamp)
		if err != nil {
			c.t.Fatalf("%s signs %s: %v", id, ch.Path, err)
		}
		out[i].Signed = &s
	}
	return out, len(parents)
}

// stampAt is the stamp of what the hub has at p: of the entry, or of the delete.
func (c *cluster) stampAt(p string) int64 {
	if e, ok := c.entry(p); ok {
		if e.Signed == nil {
			return 0
		}
		return e.Signed.Stamp
	}
	g, _ := c.base.Gone(testNS, p)
	return g.Signed.Stamp
}

// sentEntry is the entry, or the delete, that a change makes.
func sentEntry(ch contract.Change) contract.Entry {
	e := contract.Entry{Path: ch.Path, Kind: ch.Kind, Chunks: ch.Chunks, ContentID: ch.ContentID, Target: ch.Target, BytesFrom: ch.BytesFrom,
		NeverSyncOverride: ch.NeverSyncOverride, Result: ch.Result, Cut: ch.Cut, Wal: ch.Wal}
	switch ch.Op {
	case contract.OpMkdir:
		e.Kind = contract.EntryDir
	case contract.OpDelete:
		e.Kind = contract.EntryKind(contract.ChangeGone)
	}
	if ch.Size != nil {
		e.Size = *ch.Size
	}
	if ch.Exec != nil {
		e.Exec = *ch.Exec
	}
	if ch.MtimeMs != nil {
		e.MtimeMs = *ch.MtimeMs
	}
	return e
}
