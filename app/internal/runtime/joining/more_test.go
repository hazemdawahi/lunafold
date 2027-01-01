package joining

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// alone is a first computer with a hub that has no list yet.
func alone(t *testing.T) (*Computer, *person, *fakeHub, Beginning) {
	h := newHub(t)
	dir := t.TempDir()
	d := signing.Open(dir)
	d.Hub = h.client("first")
	p := &person{o: &owner{numbers: map[string]string{}, changed: make(chan struct{})}, screen: "first"}
	c := &Computer{API: h.client("first"), Dir: dir, Disk: d, Ask: p, Say: func(string) {}, clock: fast(0)}
	return c, p, h, Beginning{Workspace: signtest.Workspace, DeviceID: "dev_01kdq000000000000000000fst", Name: "MacBook Air",
		Spaces: []contract.ListSpace{{ID: signtest.SpaceID, Name: "dev"}}, Folders: map[string]string{signtest.SpaceID: "/Users/ana/dev"}}
}

func TestFirstComputer(t *testing.T) {
	c, p, h, b := alone(t)
	h.put = func(contract.Signed) *contract.Error {
		h.down = true
		return &contract.Error{Code: contract.CodeInternal}
	}
	stopIs(t, c.First(t.Context(), b), CodeHub, "did not take the list")
	code := p.shown
	if code == "" || c.Disk.Me() != b.DeviceID {
		t.Fatal("list 1 is not on the disk")
	}
	if last := p.last(); !strings.Contains(last, "did not take the list") {
		t.Errorf("the page ends with %q", last)
	}
	h.down, h.put = false, nil
	if err := c.First(t.Context(), b); err != nil || p.shown != code || p.keys != 1 || len(h.lists) != 1 {
		t.Fatalf("again: %v, %d keys, %d lists", err, p.keys, len(h.lists))
	}
	if last := p.last(); last != "This computer is in your list of machines." {
		t.Errorf("the page ends with %q", last)
	}
	if err := c.First(t.Context(), b); err != nil || h.fresh != 1 {
		t.Errorf("a third time: %v, %d lists", err, h.fresh)
	}
	typed, err := signing.ParseCode(code)
	if err != nil {
		t.Fatal(err)
	}
	key, err := typed.Keys(signtest.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := key.Lists(signtest.Workspace, h.lists); err != nil {
		t.Errorf("the code that he saved: %v", err)
	}
}

func TestFirstComputerIsSecond(t *testing.T) {
	other, err := signtest.New(t, contract.KindComputer).M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	c, p, h, b := alone(t)
	h.lists = []contract.Signed{other}
	stopIs(t, c.First(t.Context(), b), CodeTaken, "Another computer began here: computer-1.")
	if p.shown != "" {
		t.Error("it showed a code that counts for nothing")
	}
	h.lists = nil
	h.put = func(contract.Signed) *contract.Error {
		h.lists = []contract.Signed{other}
		return &contract.Error{Code: contract.CodeConflict}
	}
	stopIs(t, c.First(t.Context(), b), CodeTaken, "throw it away")
	if c.Disk.Me() != "" {
		t.Error("its list stayed")
	}
}

// here is a computer of a world with a hub that has its lists.
func here(t *testing.T, kinds ...contract.MachineKind) (*Computer, *person, *fakeHub, *signtest.World) {
	w := signtest.New(t, kinds...)
	first, err := w.M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(t, first)
	for _, m := range w.M {
		m.Hub = h.client(m.ID)
	}
	p := &person{o: &owner{numbers: map[string]string{}, changed: make(chan struct{})}, screen: "on",
		sign: func(text string) (contract.Signed, error) { return w.Sign(0, contract.PurposeList, text) }}
	return &Computer{API: h.client(w.M[0].ID), Dir: w.M[0].Dir, Disk: w.M[0].Disk, Ask: p, Say: func(string) {}, clock: fast(0)}, p, h, w
}

// A server that was removed here while it was off still has its old keys: they never come back. With new ones it is let in
// (trust.md §17).
func TestAddServerThatWasRemovedHere(t *testing.T) {
	c, p, h, w := here(t, contract.KindComputer)
	dir := t.TempDir()
	keysOf := func(of func(string) (*signing.Keys, error)) contract.RunnerKeys {
		t.Helper()
		k, err := of(dir)
		if err != nil {
			t.Fatal(err)
		}
		return contract.RunnerKeys{V: 1, Day: k.Day(), Seal: k.Seal(), Hostname: "gpu-box"}
	}
	first, err := c.AddServer(t.Context(), keysOf(signing.ServerKeys), "", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := TakeList(dir, []byte(jsonOf(first.Send))); err != nil {
		t.Fatal(err)
	}
	if err := c.Disk.Add(w.Next(0, func(l *contract.MachineList) { l.Machines = l.Machines[:1] })); err != nil {
		t.Fatal(err)
	}
	asked := len(p.saw)
	_, err = c.AddServer(t.Context(), keysOf(signing.ServerKeys), "", nil, 0)
	stopIs(t, err, CodeDropped, "gpu-box was removed here and has not heard of it yet.")
	if len(p.saw) != asked || len(c.Disk.List().Machines) != 1 {
		t.Error("somebody was asked about a key that was taken off")
	}
	again, err := c.AddServer(t.Context(), keysOf(signing.RenewKeys), "", nil, 0)
	if err != nil || again.DeviceID == first.DeviceID || h.fresh == 0 {
		t.Fatalf("with new keys: %v, %+v", err, again)
	}
	if err := TakeList(dir, []byte(jsonOf(again.Send))); err != nil || signing.Open(dir).Me() != again.DeviceID {
		t.Errorf("runner trust: %v, it is %q", err, signing.Open(dir).Me())
	}
}

// A server that runs on a copy of another one's disk (trust.md §17): it is asked about like any new one and gets a name of its own, and the
// first one keeps its keys and its place.
func TestAddServerOnACopy(t *testing.T) {
	c, p, _, _ := here(t, contract.KindComputer)
	dir, copied, free := t.TempDir(), t.TempDir(), int64(120e9)
	add := func(dir string) Server {
		t.Helper()
		k, err := signing.ServerKeys(dir)
		if err != nil {
			t.Fatal(err)
		}
		s, err := c.AddServer(t.Context(), contract.RunnerKeys{V: 1, Day: k.Day(), Seal: k.Seal(), Hostname: "gpu-box"}, "", &free, 48e9)
		if err != nil {
			t.Fatal(err)
		}
		if err := TakeList(dir, []byte(jsonOf(s.Send))); err != nil || signing.Open(dir).Me() != s.DeviceID {
			t.Fatalf("runner trust: %v, it is %q", err, signing.Open(dir).Me())
		}
		return s
	}
	first := add(dir)
	was := c.Disk.List().Machines[1]
	signtest.CopyDir(t, copied, dir)
	if err := signing.Open(copied).SetCopy(true); err != nil {
		t.Fatal(err)
	}
	asked := len(p.saw)
	second := add(copied)
	if len(p.saw) == asked || second.DeviceID == first.DeviceID || second.Name != "gpu-box 2" || signing.Open(copied).CopyOf().ID != "" {
		t.Errorf("it showed %q, and the copy is %s, %q", p.saw[asked:], second.DeviceID, second.Name)
	}
	asked = len(p.saw)
	if again := add(dir); again.DeviceID != first.DeviceID || len(p.saw) != asked {
		t.Errorf("it showed %q, and the first one is %s", p.saw[asked:], again.DeviceID)
	}
	if l := c.Disk.List().Machines; len(l) != 3 || jsonOf(l[1]) != jsonOf(was) {
		t.Errorf("the list is %s", jsonOf(l))
	}
}

func TestAddServer(t *testing.T) {
	c, p, h, w := here(t, contract.KindComputer)
	dir := t.TempDir()
	line, err := signing.ServerKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	k := contract.RunnerKeys{V: 1, Day: line.Day(), Seal: line.Seal(), Hostname: "computer-1"}
	free := int64(20e9)

	_, err = c.AddServer(t.Context(), k, "gpu-box", &free, 48e9)
	stopIs(t, err, CodeRoom, "gpu-box has 20.0 GB free, and your folder needs 48.0 GB. It was not added.")
	p.no = true
	_, err = c.AddServer(t.Context(), k, "gpu-box", nil, 0)
	stopIs(t, err, CodeNo, "Nothing was changed")
	if strings.Contains(p.sawAll(), "not known now") {
		t.Errorf("an empty folder has a size: %q", p.sawAll())
	}
	// The hub does not answer: the question comes all the same, and says that it knows no size.
	_, err = c.AddServer(t.Context(), k, "gpu-box", &free, -1)
	stopIs(t, err, CodeNo, "Nothing was changed")
	if !strings.Contains(p.sawAll(), "The size of your folder is not known now.") {
		t.Errorf("it showed %q", p.sawAll())
	}
	if h.fresh != 0 || len(c.Disk.List().Machines) != 1 {
		t.Fatal("a no signed something")
	}
	_, err = c.AddServer(t.Context(), contract.RunnerKeys{V: 1, Day: k.Day, Seal: k.Seal, Hostname: "x", Workspace: "dep_01kdq0000000000000000000zz"}, "", nil, 0)
	stopIs(t, err, "other_hub", "another workspace")

	p.no = false
	free = 120e9
	s, err := c.AddServer(t.Context(), k, "", &free, 48e9)
	if err != nil {
		t.Fatal(err)
	}
	m := c.Disk.List().Machines[1]
	if s.Name != "computer-1 2" || !s.Files || m.ID != s.DeviceID || m.Values.All || m.Values.Only == nil || len(m.Values.Only) != 0 || m.Kind != contract.KindServer {
		t.Errorf("it is %+v in the list, and the answer is %+v", m, s)
	}
	if !strings.Contains(p.sawAll(), "Your folder is 48.0 GB. computer-1 2 has 120 GB free.") {
		t.Errorf("it showed %q", p.sawAll())
	}
	// Cut before the server had its list: nobody is asked again.
	p.no = true
	again, err := c.AddServer(t.Context(), k, "", &free, 48e9)
	if err != nil || again.DeviceID != s.DeviceID || h.fresh != 1 {
		t.Errorf("again: %v, %+v, %d lists", err, again, h.fresh)
	}

	// The server takes that one, and nothing that does not name its own key. A refused one starts again by Told: after each list
	// that it took, the same one too.
	told := Told(dir)
	if err := TakeList(dir, []byte(jsonOf(s.Send))); err != nil || signing.Open(dir).Me() != s.DeviceID || told != "" || Told(dir) == "" {
		t.Errorf("runner trust: %v, it is %q, told %q, then %q", err, signing.Open(dir).Me(), told, Told(dir))
	}
	told = Told(dir)
	if err := TakeList(dir, []byte("{")); !errors.Is(err, ErrForm) || Told(dir) != told {
		t.Errorf("half a text: %v, told %q, then %q", err, told, Told(dir))
	}
	if err := TakeList(dir, []byte(jsonOf(s.Send))); err != nil || Told(dir) == told {
		t.Errorf("the same list once more: %v, told %q", err, Told(dir))
	}
	if same, err := signing.ServerKeys(dir); err != nil || same.Day() != k.Day {
		t.Errorf("a server of the list has other keys now: %v", err)
	}
	// The same list once more, and then one from before a newer one.
	if err := TakeList(dir, []byte(jsonOf(s.Send))); err != nil {
		t.Errorf("the same list again: %v", err)
	}
	newer := w.Next(0, func(l *contract.MachineList) {
		l.Machines[0].Values = contract.ValuesScope{Only: []contract.ValuesProject{}}
	})
	if err := signing.Open(dir).Take([]contract.Signed{newer}); err != nil {
		t.Fatal(err)
	}
	if err := TakeList(dir, []byte(jsonOf(s.Send))); !errors.Is(err, ErrOlder) {
		t.Errorf("an older list: %v", err)
	}
	stranger, _ := w.Machine(contract.KindServer)
	if err := TakeList(stranger.Dir, []byte(jsonOf(s.Send))); !errors.Is(err, ErrNotMe) || stranger.Me() != "" {
		t.Errorf("the list of another server: %v", err)
	}
	wrong := s.Send
	wrong.Device = c.Disk.Me()
	if err := TakeList(stranger.Dir, []byte(jsonOf(wrong))); !errors.Is(err, ErrNotMe) {
		t.Errorf("another device: %v", err)
	}
}

// A server that is on the list without the folder: to add it again is the way to give it, and asks for that (whole-folder.md §2).
func TestAddServerThatGetsNoFiles(t *testing.T) {
	c, p, _, w := here(t, contract.KindComputer)
	keys, err := signing.ServerKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	k := contract.RunnerKeys{V: 1, Day: keys.Day(), Seal: keys.Seal(), Hostname: "gpu-box"}
	free := int64(120e9)
	s, err := c.AddServer(t.Context(), k, "", &free, 48e9)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Disk.Add(w.Next(0, func(l *contract.MachineList) { l.Machines[1].Files = "" })); err != nil {
		t.Fatal(err)
	}
	asked := len(p.saw)
	_, err = c.AddServer(t.Context(), k, "", &free, 200e9)
	stopIs(t, err, CodeRoom, "gpu-box has 120 GB free, and your folder needs 200 GB. It gets none of your files.")
	if len(p.saw) != asked {
		t.Error("somebody was asked although there is no room")
	}
	p.no = true
	_, err = c.AddServer(t.Context(), k, "", &free, 48e9)
	stopIs(t, err, CodeNo, "Nothing was changed")
	p.no = false
	again, err := c.AddServer(t.Context(), k, "another", &free, 48e9)
	l := c.Disk.List().Machines
	if err != nil || !again.Files || again.DeviceID != s.DeviceID || again.Name != "gpu-box" || len(l) != 2 || l[1].Files != contract.FilesAll {
		t.Errorf("%v, files %v as %s, %d machines", err, again.Files, again.Name, len(l))
	}
	if !strings.Contains(strings.Join(p.saw[asked:], "\n"), "Your folder is 48.0 GB. gpu-box has 120 GB free.") {
		t.Errorf("it showed %q", p.saw[asked:])
	}
}

// TestRemoveWhenTheHubRefuses: the owner removes a machine, and a hacked hub neither takes the list nor passes it on. On this
// computer the machine counts for nothing from that moment, and the list goes out as soon as it can.
func TestRemoveWhenTheHubRefuses(t *testing.T) {
	c, p, h, w := here(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	stolen := w.M[1]
	h.put = func(contract.Signed) *contract.Error { return &contract.Error{Code: contract.CodeForbidden} }
	var order []string
	r := Removal{
		Keep: func(_ context.Context, id string) ([]string, error) {
			order = append(order, "keep "+jsonOf(c.Disk.List().N))
			return []string{"shop/.env"}, errors.New("no answer")
		},
		Projects: func(context.Context, contract.Machine) []string { return []string{"demo", "search-model"} },
		SignAgain: func(_ context.Context, id string) error {
			order = append(order, "sign "+jsonOf(c.Disk.List().N))
			return nil
		},
	}
	c.Pull = func(context.Context) error { order = append(order, "pull"); return errors.New("no answer") }
	if err := c.Remove(t.Context(), "COMPUTER-2", r); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"pull", "keep 1", "sign 2"}) {
		t.Errorf("the order was %q", order)
	}
	if slices.ContainsFunc(c.Disk.List().Machines, func(m contract.Machine) bool { return m.ID == stolen.ID }) {
		t.Fatal("it is still on the list here")
	}
	word, err := stolen.Disk.Sign(contract.PurposeToken, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Disk.Check(contract.PurposeToken, word); err == nil {
		t.Error("what it signs still counts here")
	}
	saw := p.sawAll()
	for _, want := range []string{"so what computer-2 wrote last is not here yet.", "It counts on this computer. Your other machines hear of it when your cloud account answers. Until then computer-2 still gets what is new.",
		"The files that it has stay on it.", "the .env values of 2 projects: demo, search-model.", "change those keys", "After your yes the code does not bring them back. Stop, and try again when your cloud account answers.",
		"computer-2 had another shop/.env than this computer. To bring it: lunafold yes --code",
		"If computer-2 has an SSH key for server-3, take it out of ~/.ssh/authorized_keys there."} {
		if !strings.Contains(saw, want) {
			t.Errorf("nobody said %q in %q", want, saw)
		}
	}
	// The page shows only what was said last: all that is left to do stands there together.
	for _, want := range []string{"computer-2 is removed.", "the .env values of 2 projects", "authorized_keys", "lunafold yes --code"} {
		if last := p.last(); !strings.Contains(last, want) {
			t.Errorf("the page ends without %q: %q", want, last)
		}
	}
	// The hub gives in, and the server hears of it, also when the hub still hands out the old list first.
	h.put = nil
	if err := c.Disk.Fresh(t.Context()); err != nil || c.Disk.Unsent() || h.fresh != 1 {
		t.Fatalf("sent later: %v, %d lists", err, h.fresh)
	}
	if err := w.M[2].Disk.Fresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.M[2].Disk.Check(contract.PurposeToken, word); err == nil {
		t.Error("what it signs still counts on the server")
	}
	// It hears it too, and is on no list any more.
	_ = stolen.Disk.Fresh(t.Context())
	if !stolen.Disk.Removed() {
		t.Error("it does not know that it was removed")
	}
}

// Without Lunafold in the background nobody asked the cloud account, so that is not what fails.
func TestThePullBeforeARemovalNamesWhatIsMissing(t *testing.T) {
	c := Computer{Pull: func(context.Context) error { return control.ErrDaemonDown }}
	if said := c.pull(t.Context(), "gpu-box"); !strings.HasPrefix(said, "Lunafold is not running on this computer, so what gpu-box wrote last is not here yet.") {
		t.Errorf("it says %q", said)
	}
}

func TestRemoveNot(t *testing.T) {
	c, _, h, w := here(t, contract.KindComputer)
	stopIs(t, c.Remove(t.Context(), "computer-1", Removal{}), "last", "your last computer")
	stopIs(t, c.Remove(t.Context(), "nobody", Removal{}), "unknown", "no machine with that name")
	c, p, h2, _ := here(t, contract.KindComputer, contract.KindComputer)
	stopIs(t, c.Remove(t.Context(), "computer-1", Removal{}), "self", "cannot take itself off")
	p.no = true
	stopIs(t, c.Remove(t.Context(), "computer-2", Removal{}), CodeNo, "Nothing was changed")
	if h.fresh+h2.fresh != 0 || len(w.M) != 1 {
		t.Error("something was signed")
	}
	if text := stillHas(contract.Machine{Name: "gpu-box"}, nil); strings.Contains(text, ".env") {
		t.Errorf("a server without values: %q", text)
	}
}

// Only a computer got into the servers by itself, and only where there is one left.
func TestRemoveNamesTheSSHKeyThatStays(t *testing.T) {
	mac, pc := contract.Machine{Name: "MacBook Air", Kind: contract.KindComputer}, contract.Machine{Name: "My PC", Kind: contract.KindComputer}
	box, lab := contract.Machine{Name: "gpu-box", Kind: contract.KindServer}, contract.Machine{Name: "lab", Kind: contract.KindServer}
	for _, c := range []struct {
		gone contract.Machine
		left []contract.Machine
		want []string
	}{
		{pc, []contract.Machine{mac, box}, []string{"If My PC has an SSH key for gpu-box, take it out of ~/.ssh/authorized_keys there."}},
		{pc, []contract.Machine{mac, box, lab}, []string{"If My PC has an SSH key for gpu-box or lab, take it out of ~/.ssh/authorized_keys there."}},
		{pc, []contract.Machine{mac}, nil},
		{box, []contract.Machine{mac, lab}, nil},
	} {
		if got := sshKey(c.gone, contract.MachineList{Machines: c.left}); !slices.Equal(got, c.want) {
			t.Errorf("%s: it says %q, want %q", c.gone.Name, got, c.want)
		}
	}
}

func TestNewWithoutAnything(t *testing.T) {
	c, p, h, b := alone(t)
	old, err := signtest.New(t, contract.KindComputer).M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	h.lists = []contract.Signed{old}
	if err := c.New(t.Context(), b, h.client("admin")); err != nil {
		t.Fatal(err)
	}
	if c.Disk.List().N != 1 || c.Disk.Unsent() || p.shown == "" || h.lists[0].Text == old.Text || len(h.lists) != 1 {
		t.Errorf("list %d, %d at the hub", c.Disk.List().N, len(h.lists))
	}
	if hash, err := os.ReadFile(contract.RecoveredFile(c.Dir)); err != nil || strings.TrimSpace(string(hash)) != c.Disk.Since(0, "")[0].Hash {
		t.Errorf("the file sync does not hear that the files are taken: %q, %v", hash, err)
	}
	if !strings.Contains(p.sawAll(), "Nobody can prove") {
		t.Error("it did not say what these files are")
	}
	var _ Person = (*yes.Asker)(nil)
}
