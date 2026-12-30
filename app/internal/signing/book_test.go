package signing_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

const (
	computer = contract.KindComputer
	server   = contract.KindServer
)

func one(s contract.Signed) []contract.Signed { return []contract.Signed{s} }

func want(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func remove(id string) func(*contract.MachineList) {
	return func(l *contract.MachineList) {
		var left []contract.Machine
		for _, m := range l.Machines {
			if m.ID != id {
				left = append(left, m)
			}
		}
		l.Machines = left
	}
}

func file(path, text string) contract.Entry {
	e := contract.Entry{Path: path, Kind: contract.EntryFile, Size: int64(len(text)), MtimeMs: 1798599999000,
		Chunks: []contract.Chunk{{SHA256: contract.SHA256Hex([]byte(text)), Size: int64(len(text))}}}
	e.ContentID = contract.ContentID(e.Chunks)
	return e
}

// What one machine signs counts on the others, and nothing of it can be changed on the way.
func TestSignedTextCountsOnlyAsItWasSigned(t *testing.T) {
	w := signtest.New(t, computer, computer, server)
	s, err := w.M[0].Sign(contract.PurposeStart, `{"job":"a"}`)
	if err != nil {
		t.Fatal(err)
	}
	by, err := w.M[2].Check(contract.PurposeStart, s)
	if err != nil || by.ID != w.M[0].ID || by.Kind != computer {
		t.Fatalf("%+v, %v", by, err)
	}
	change := func(f func(*contract.Signed)) contract.Signed { c := s; f(&c); return c }
	for what, c := range map[string]struct {
		purpose contract.SignedPurpose
		s       contract.Signed
		err     error
	}{
		"another text":       {contract.PurposeStart, change(func(s *contract.Signed) { s.Text = `{"job":"b"}` }), signing.ErrSignature},
		"another purpose":    {contract.PurposeStop, s, signing.ErrSignature},
		"another machine":    {contract.PurposeStart, change(func(s *contract.Signed) { s.By = w.M[1].ID }), signing.ErrSignature},
		"a stranger":         {contract.PurposeStart, change(func(s *contract.Signed) { s.By = "dev_01kdq0000000000000000000zz" }), signing.ErrNotOnList},
		"a newer list":       {contract.PurposeStart, change(func(s *contract.Signed) { s.List = 2 }), signing.ErrNewerList},
		"a newer format":     {contract.PurposeStart, change(func(s *contract.Signed) { s.Format = 2 }), signing.ErrUpdate},
		"encrypted contents": {contract.PurposeStart, change(func(s *contract.Signed) { s.Key = 1 }), signing.ErrUpdate},
		"no signature":       {contract.PurposeStart, change(func(s *contract.Signed) { s.Sig = "" }), signing.ErrSignature},
		"the yes key's name": {contract.PurposeStart, change(func(s *contract.Signed) { s.With = contract.WithYes }), signing.ErrMayNot},
		"a list as a text":   {contract.PurposeList, s, signing.ErrMayNot},
		"the day key alone":  {contract.PurposeDeletes, s, signing.ErrMayNot},
	} {
		_, err := w.M[2].Check(c.purpose, c.s)
		want(t, what, err, c.err)
	}
	fromServer, _ := w.M[2].Sign(contract.PurposeStart, `{"job":"a"}`)
	_, err = w.M[0].Check(contract.PurposeStart, fromServer)
	want(t, "a start by a server", err, signing.ErrMayNot)
	yes, err := w.Sign(0, contract.PurposeDeletes, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.M[0].Check(contract.PurposeDeletes, yes); err != nil {
		t.Errorf("the owner's yes: %v", err)
	}
	// Another workspace with the same ids: nothing of the one counts in the other.
	other := signtest.New(t, computer, computer, server)
	_, err = other.M[2].Check(contract.PurposeStart, s)
	want(t, "another workspace", err, signing.ErrSignature)
}

func TestAChangeCountsOnlyAsItWasSigned(t *testing.T) {
	w := signtest.New(t, computer, computer, server)
	w.M[0].Now = func() time.Time { return time.UnixMilli(5000) }
	e := file("work/shop/café.txt", "hello\n")
	s, err := w.M[0].SignChange(signtest.SpaceID, e, 0)
	if err != nil || s.Stamp != 5000 || s.Before != 0 {
		t.Fatalf("%+v, %v", s, err)
	}
	if by, err := w.M[1].CheckChange(signtest.SpaceID, e, s); err != nil || by.ID != w.M[0].ID {
		t.Fatalf("%+v, %v", by, err)
	}
	// A clock behind what it replaces: the stamp is one more, so no clock hides a change.
	if later, err := w.M[0].SignChange(signtest.SpaceID, e, 9000); err != nil || later.Stamp != 9001 {
		t.Errorf("stamp %d after 9000, %v", later.Stamp, err)
	}
	entry := func(f func(*contract.Entry)) contract.Entry { c := e; f(&c); return c }
	head := func(f func(*contract.ChangeSigned)) contract.ChangeSigned { c := s; f(&c); return c }
	other := file("work/shop/café.txt", "HELLO\n")
	for what, c := range map[string]struct {
		ns  string
		e   contract.Entry
		s   contract.ChangeSigned
		err error
	}{
		"another path":      {signtest.SpaceID, entry(func(e *contract.Entry) { e.Path = "a" }), s, signing.ErrSignature},
		"another folder":    {"spc_01kdq0000000000000000000zz", e, s, signing.ErrSignature},
		"other pieces":      {signtest.SpaceID, entry(func(e *contract.Entry) { e.Chunks = other.Chunks }), s, signing.ErrContent},
		"another content":   {signtest.SpaceID, other, s, signing.ErrSignature},
		"another size":      {signtest.SpaceID, entry(func(e *contract.Entry) { e.Size = 1 }), s, signing.ErrContent},
		"emptied":           {signtest.SpaceID, entry(func(e *contract.Entry) { e.Size, e.Chunks, e.ContentID = 0, nil, contract.ContentID(nil) }), s, signing.ErrSignature},
		"executable":        {signtest.SpaceID, entry(func(e *contract.Entry) { e.Exec = true }), s, signing.ErrSignature},
		"made a delete":     {signtest.SpaceID, contract.Entry{Path: e.Path, Kind: "gone"}, s, signing.ErrSignature},
		"an unknown kind":   {signtest.SpaceID, entry(func(e *contract.Entry) { e.Kind = "data" }), s, signing.ErrUpdate},
		"another time":      {signtest.SpaceID, entry(func(e *contract.Entry) { e.MtimeMs++ }), s, signing.ErrSignature},
		"another stamp":     {signtest.SpaceID, e, head(func(s *contract.ChangeSigned) { s.Stamp++ }), signing.ErrSignature},
		"another before":    {signtest.SpaceID, e, head(func(s *contract.ChangeSigned) { s.Before++ }), signing.ErrSignature},
		"over a never-sync": {signtest.SpaceID, entry(func(e *contract.Entry) { e.NeverSyncOverride = true }), s, signing.ErrSignature},
	} {
		_, err := w.M[1].CheckChange(c.ns, c.e, c.s)
		want(t, what, err, c.err)
	}
	gone := contract.Entry{Path: e.Path, Kind: "gone"}
	d, err := w.M[2].SignChange(signtest.SpaceID, gone, s.Stamp)
	if err != nil {
		t.Fatal(err)
	}
	if by, err := w.M[0].CheckChange(signtest.SpaceID, gone, d); err != nil || by.Kind != server {
		t.Errorf("a delete by a server: %+v, %v", by, err)
	}
	link := contract.Entry{Path: "l", Kind: contract.EntrySymlink, Target: "a", ContentID: contract.SymlinkContentID("a")}
	l, err := w.M[0].SignChange(signtest.SpaceID, link, 0)
	if err != nil {
		t.Fatal(err)
	}
	link.Target = "/etc/passwd"
	_, err = w.M[1].CheckChange(signtest.SpaceID, link, l)
	want(t, "another target", err, signing.ErrContent)
}

// A server changes files only while the list gives it the files, and never what is not to sync.
func TestAServerChangesOnlyWhatTheListGivesIt(t *testing.T) {
	w := signtest.New(t, computer, server)
	e := file("a", "x")
	s, _ := w.M[1].SignChange(signtest.SpaceID, e, 0)
	if _, err := w.M[0].CheckChange(signtest.SpaceID, e, s); err != nil {
		t.Fatal(err)
	}
	over := e
	over.NeverSyncOverride = true
	o, _ := w.M[1].SignChange(signtest.SpaceID, over, 0)
	_, err := w.M[0].CheckChange(signtest.SpaceID, over, o)
	want(t, "a never-synced path", err, signing.ErrMayNot)
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Files = "" })
	_, err = w.M[0].CheckChange(signtest.SpaceID, e, s)
	want(t, "without files, also for what it signed before", err, signing.ErrMayNot)
}

// A machine that a signed list took off counts for nothing, whenever it signed. Only that list does it.
func TestARemovedMachineCountsForNothing(t *testing.T) {
	w := signtest.New(t, computer, computer, server)
	e := file("a", "x")
	before, _ := w.M[1].SignChange(signtest.SpaceID, e, 0)
	w.Change(0, remove(w.M[1].ID))
	_, err := w.M[0].CheckChange(signtest.SpaceID, e, before)
	want(t, "a change from before", err, signing.ErrNotOnList)
	if !w.M[1].Removed() || w.M[1].Me() != "" {
		t.Error("the removed one does not know it")
	}
	_, err = w.M[1].Sign(contract.PurposeStart, "{}")
	want(t, "it signs", err, signing.ErrNoList)
	start, _ := w.M[0].Sign(contract.PurposeStart, "{}")
	_, err = w.M[1].Check(contract.PurposeStart, start)
	want(t, "it takes an order", err, signing.ErrNoList)
	if _, err := os.Stat(filepath.Join(signing.Dir(w.M[1].Dir), "key")); !os.IsNotExist(err) {
		t.Errorf("its day key is still there: %v", err)
	}
	// It cannot come back under its old id or key.
	text, err := w.M[0].Next(func(l *contract.MachineList) {
		old := l.Machines[0]
		old.ID, old.Name = w.M[1].ID, "back"
		l.Machines = append(l.Machines, old)
	})
	if err == nil {
		t.Errorf("two machines with one key: %s", text)
	}
}

func TestAnIDIsNeverUsedTwice(t *testing.T) {
	w := signtest.New(t, computer, computer)
	was := w.M[0].List().Machines[1]
	w.Change(0, remove(w.M[1].ID))
	back := w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, was) })
	if err := w.M[0].Take(one(back)); err == nil {
		t.Error("a machine that was removed is there again with its old keys")
	}
	_, fresh := w.Machine(computer)
	fresh.ID = was.ID
	again := w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, fresh) })
	if err := w.M[0].Take(one(again)); err == nil {
		t.Error("an id came back with another key")
	}
	if w.M[0].List().N != 2 {
		t.Errorf("the list is %d", w.M[0].List().N)
	}
}

// Who may sign a new list, and what the day key may (trust.md §3.2, §3.3).
func TestWhoMayChangeTheList(t *testing.T) {
	w := signtest.New(t, computer, computer, server)
	_, more := w.Machine(server)
	_, pc := w.Machine(computer)
	day := func(i int, change func(*contract.MachineList)) contract.Signed {
		t.Helper()
		text, err := w.M[i].Next(change)
		if err != nil {
			t.Fatal(err)
		}
		s, err := w.M[i].Sign(contract.PurposeList, text)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	bare := more
	bare.Files = ""
	for what, change := range map[string]func(*contract.MachineList){
		"a computer comes in":        func(l *contract.MachineList) { l.Machines = append(l.Machines, pc) },
		"a server comes in":          func(l *contract.MachineList) { l.Machines = append(l.Machines, more) },
		"a server without files too": func(l *contract.MachineList) { l.Machines = append(l.Machines, bare) },
		"a machine goes":             remove(w.M[1].ID),
		"values for a server":        func(l *contract.MachineList) { l.Machines[2].Values = contract.ValuesScope{All: true} },
		"values of one project": func(l *contract.MachineList) {
			l.Machines[2].Values.Only = []contract.ValuesProject{{SpaceID: signtest.SpaceID, Root: "work/api"}}
		},
		"another recovery code": func(l *contract.MachineList) {
			k, _ := signing.NewCode().Keys(signtest.Workspace)
			l.Recovery = k.Public()
		},
		"another name":          func(l *contract.MachineList) { l.Machines[1].Name = "mine" },
		"another yes key":       func(l *contract.MachineList) { l.Machines[0].Yes = pc.Yes },
		"another one's folders": func(l *contract.MachineList) { l.Machines[1].Folders = map[string]string{signtest.SpaceID: "/tmp"} },
		"one more linked folder": func(l *contract.MachineList) {
			l.Spaces = append(l.Spaces, contract.ListSpace{ID: "spc_01kdq0000000000000000000ee", Name: "x"})
		},
	} {
		want(t, "by the day key: "+what, w.M[1].Take(one(day(0, change))), signing.ErrMayNot)
	}
	want(t, "by a server", w.M[0].Take(one(day(2, func(*contract.MachineList) {}))), signing.ErrMayNot)
	s := w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, pc) })
	s.With = contract.WithDay
	want(t, "the yes called a day key", w.M[1].Take(one(s)), signing.ErrSignature)
	if n := w.M[1].List().N; n != 1 {
		t.Fatalf("list %d after nothing that counts", n)
	}
	less := day(0, func(l *contract.MachineList) {
		l.Machines[2].Files = ""
		l.Machines[0].Folders = map[string]string{signtest.SpaceID: "/Volumes/x"}
	})
	for _, m := range w.M[:3] {
		if err := m.Take(one(less)); err != nil {
			t.Fatalf("less, and its own folders: %v", err)
		}
	}
	want(t, "the files again by the day key", w.M[1].Take(one(day(0, func(l *contract.MachineList) { l.Machines[2].Files = contract.FilesAll }))), signing.ErrMayNot)
	w.Change(0, func(l *contract.MachineList) { l.Machines[2].Files = contract.FilesAll })
}

// The hub can show old lists, others, none and broken ones. A machine never goes back.
func TestAMachineNeverGoesBack(t *testing.T) {
	w := signtest.New(t, computer, computer, server)
	old := w.M[1].List()
	first, _ := w.M[0].Newest()
	// Two computers sign list 2 at once, and a lying hub tells both that it took theirs.
	mine := w.Next(0, func(l *contract.MachineList) { l.Machines[2].Files = "" })
	theirs := w.Next(1, remove(w.M[0].ID))
	if err := w.M[2].Take(one(mine)); err != nil {
		t.Fatal(err)
	}
	want(t, "a second list 2", w.M[2].Take(one(theirs)), signing.ErrTwoLists)
	want(t, "it is said", w.M[2].Problem(), signing.ErrTwoLists)
	want(t, "and still after a new start", signing.Open(w.M[2].Dir).Problem(), signing.ErrTwoLists)
	for _, l := range [][]contract.Signed{one(first), one(mine), {first, mine}, nil} {
		if err := w.M[2].Take(l); err != nil {
			t.Errorf("what is here already: %v", err)
		}
	}
	gap := mine
	gap.List = 4
	broken := mine
	broken.Text = "{"
	newer := mine
	newer.Format = 2
	for what, l := range map[string]contract.Signed{"another number": gap, "no list": broken, "nothing": {}, "a newer format": newer} {
		if err := w.M[2].Take(one(l)); err == nil {
			t.Errorf("%s was taken", what)
		}
	}
	if l := w.M[2].List(); l.N != 2 || len(l.Machines) != 3 || len(old.Machines) != 3 {
		t.Errorf("the list is %d with %d machines", l.N, len(l.Machines))
	}
	// The recovery code decides: a higher number counts everywhere, whatever it follows.
	last, err := w.Code.SignNext(signtest.Workspace, theirs, 1, func(l *contract.MachineList) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.M[2].Take(one(last)); err != nil || w.M[2].List().N != 3 || w.M[2].Problem() != nil {
		t.Errorf("by the code: %v, %v", err, w.M[2].Problem())
	}
	same, _ := w.Code.SignNext(signtest.Workspace, mine, 1, func(l *contract.MachineList) {})
	if err := w.M[2].Take(one(same)); err == nil || w.M[2].List().N != 3 {
		t.Errorf("the code again with the same number: %v", err)
	}
	thief, _ := signing.NewCode().Keys(signtest.Workspace)
	other, _ := thief.SignNext(signtest.Workspace, last, 1, func(l *contract.MachineList) {})
	want(t, "another code", w.M[2].Take(one(other)), signing.ErrSignature)
}

// A machine without a list believes nobody, the hub least of all.
func TestWithoutAListNothingCounts(t *testing.T) {
	w := signtest.New(t, computer)
	first, _ := w.M[0].Newest()
	n, _ := w.Machine(server)
	start, _ := w.M[0].Sign(contract.PurposeStart, "{}")
	_, err := n.Check(contract.PurposeStart, start)
	want(t, "a start", err, signing.ErrNoList)
	want(t, "a list from the hub", n.Take(one(first)), signing.ErrNoList)
	_, err = n.CheckChange(signtest.SpaceID, file("a", "x"), contract.ChangeSigned{})
	want(t, "a change", err, signing.ErrNoList)
	want(t, "status", n.Problem(), signing.ErrNoList)
	want(t, "a list that does not name it", n.Begin(signtest.Workspace, first), signing.ErrNotOnList)
	if n.Me() != "" || n.List().N != 0 || n.Removed() {
		t.Error("it thinks that it is on a list")
	}
	forged := first
	forged.Sig = base64.RawURLEncoding.EncodeToString(make([]byte, 64))
	want(t, "a first list that its code did not sign", w.M[0].Begin(signtest.Workspace, forged), signing.ErrSignature)
}

// A file that is there and cannot be used is never taken for a missing one, and is never written over.
func TestABrokenFileIsNotAMissingOne(t *testing.T) {
	for _, name := range []string{"trust/lists.json", "trust/key"} {
		for what, text := range map[string]string{"half": "", "empty": "-", "other": "\x00\x00\x00\x00"} {
			w := signtest.New(t, computer, computer)
			next := w.Next(0, func(*contract.MachineList) {})
			path := filepath.Join(w.M[1].Dir, name)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch what {
			case "half":
				text = string(b[:len(b)/2])
			case "empty":
				text = ""
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, d := range []*signing.Disk{w.M[1].Disk, signing.Open(w.M[1].Dir)} {
				want(t, name+" "+what+": status", d.Problem(), signing.ErrUnreadable)
				want(t, name+" "+what+": take", d.Take(one(next)), signing.ErrUnreadable)
				_, err = d.DayKey()
				want(t, name+" "+what+": a new key", err, signing.ErrUnreadable)
				want(t, name+" "+what+": begin", d.Begin(signtest.Workspace, next), signing.ErrUnreadable)
			}
			if now, _ := os.ReadFile(path); string(now) != text {
				t.Errorf("%s %s: it was written over", name, what)
			}
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := w.M[1].Take(one(next)); err != nil || w.M[1].List().N != 2 {
				t.Errorf("%s %s: after it is whole again: %v", name, what, err)
			}
		}
	}
}

// A new list that cannot be written leaves the one that is there, on the disk and in use.
func TestAListThatCannotBeWrittenLeavesTheOldOne(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder that this user may not write to")
	}
	w := signtest.New(t, computer, computer)
	next := w.Next(0, remove(w.M[1].ID))
	d := signing.Dir(w.M[0].Dir)
	real := d + "-real"
	// PrivateDir opens the folder again, so the write is stopped where the file goes: lists.json is a folder's name there.
	if err := os.Rename(d, real); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.M[0].Take(one(next)); err == nil {
		t.Error("a list was taken that is not on the disk")
	}
	if err := os.Remove(d); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(real, d); err != nil {
		t.Fatal(err)
	}
	if n := w.M[0].List().N; n != 1 {
		t.Errorf("list %d", n)
	}
	if err := w.M[0].Take(one(next)); err != nil || w.M[0].List().N != 2 {
		t.Errorf("afterwards: %v", err)
	}
}

func TestTheFilesAreOnlyForTheirUser(t *testing.T) {
	w := signtest.New(t, computer)
	if runtime.GOOS == "windows" {
		t.Skip("config.PrivateDir has a test of its own there")
	}
	for name, mode := range map[string]os.FileMode{"trust": 0o700, "trust/key": 0o600, "trust/lists.json": 0o600, "trust/lock": 0o600, "values/key": 0o600} {
		info, err := os.Stat(filepath.Join(w.M[0].Dir, name))
		if err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
}

// Another process on the same folder sees what this one took, and the other way round.
func TestTwoProcessesSeeOneList(t *testing.T) {
	w := signtest.New(t, computer, computer)
	other := signing.Open(w.M[1].Dir)
	if other.List().N != 1 {
		t.Fatal("no list")
	}
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Name = "mine" })
	if l := other.List(); l.N != 2 || l.Machines[1].Name != "mine" {
		t.Errorf("list %d", l.N)
	}
}

// A field of a newer version stays in the list that an older one makes.
func TestAFieldOfANewerVersionStays(t *testing.T) {
	w := signtest.New(t, computer, server)
	text, _ := w.M[0].Next(func(*contract.MachineList) {})
	var l map[string]any
	_ = json.Unmarshal([]byte(text), &l)
	l["later"] = 9007199254740993
	l["machines"].([]any)[1].(map[string]any)["also"] = map[string]any{"a": "b"}
	b, _ := json.Marshal(l)
	s, _ := w.Sign(0, contract.PurposeList, string(b))
	if err := w.M[0].Take(one(s)); err != nil {
		t.Fatal(err)
	}
	next, err := w.M[0].Next(func(l *contract.MachineList) { l.Machines[1].Files = "" })
	if err != nil || !strings.Contains(next, `"later":9007199254740993`) || !strings.Contains(next, `"also":{"a":"b"}`) || strings.Contains(next, `"files"`) {
		t.Errorf("%v\n%s", err, next)
	}
}

// hub is an honest one, but for what a test sets.
type hub struct {
	lists    []contract.Signed
	down     error
	puts     int
	page     int
	beforeIt func()
}

func (h *hub) Lists(_ context.Context, after int64) (out []contract.Signed, more bool, err error) {
	if h.down != nil {
		return nil, false, h.down
	}
	for _, l := range h.lists {
		if l.List > after {
			if h.page > 0 && len(out) == h.page {
				return out, true, nil
			}
			out = append(out, l)
		}
	}
	return out, false, nil
}

func (h *hub) PutList(_ context.Context, l contract.Signed) error {
	if h.down != nil {
		return h.down
	}
	if f := h.beforeIt; f != nil {
		h.beforeIt = nil
		f()
	}
	h.puts++
	if last := h.lists[len(h.lists)-1]; l.List != last.List+1 {
		if l.List == last.List && l.Text == last.Text {
			return nil
		}
		return contract.NewError(contract.CodeConflict, "another list is newer")
	}
	h.lists = append(h.lists, l)
	return nil
}

func withHub(w *signtest.World) *hub {
	first, _ := w.M[0].Newest()
	h := &hub{lists: one(first)}
	for _, m := range w.M {
		m.Hub = h
	}
	return h
}

func TestAListIsMadeAndHeardOf(t *testing.T) {
	ctx := context.Background()
	w := signtest.New(t, computer, computer, server)
	h := withHub(w)
	h.page = 1
	sign := func(i int) func(context.Context, string) (contract.Signed, error) {
		return func(_ context.Context, text string) (contract.Signed, error) {
			return w.Sign(i, contract.PurposeList, text)
		}
	}
	for range 3 {
		if err := w.M[0].Change(ctx, func(l *contract.MachineList) error { l.Machines[2].Files = ""; return nil }, sign(0)); err != nil {
			t.Fatal(err)
		}
	}
	if w.M[0].Unsent() || len(h.lists) != 4 {
		t.Fatalf("the hub has %d lists", len(h.lists))
	}
	if err := w.M[2].Fresh(ctx); err != nil || w.M[2].List().N != 4 {
		t.Errorf("the server has list %d, %v", w.M[2].List().N, err)
	}
	// Another computer is quicker: this one begins again on top of it, and nothing of either is lost.
	asked := 0
	h.beforeIt = func() {
		if err := w.M[1].Change(ctx, func(l *contract.MachineList) error { l.Machines[1].Name = "other"; return nil }, sign(1)); err != nil {
			t.Error(err)
		}
	}
	err := w.M[0].Change(ctx, func(l *contract.MachineList) error { l.Machines[0].Name = "mine"; return nil }, func(ctx context.Context, text string) (contract.Signed, error) {
		asked++
		return sign(0)(ctx, text)
	})
	if l := w.M[0].List(); err != nil || asked != 2 || l.N != 6 || l.Machines[0].Name != "mine" || l.Machines[1].Name != "other" || w.M[0].Unsent() {
		t.Errorf("asked %d times, list %d, %v", asked, l.N, err)
	}
	no := errors.New("no")
	want(t, "a no", w.M[0].Change(ctx, func(*contract.MachineList) error { return nil }, func(context.Context, string) (contract.Signed, error) { return contract.Signed{}, no }), no)
	if w.M[0].List().N != 6 {
		t.Error("a no made a list")
	}
}

// A hub that does not answer or refuses cannot stop a removal on this computer, and gets it when it is there again.
func TestAListThatTheHubDoesNotTakeCountsHere(t *testing.T) {
	ctx := context.Background()
	w := signtest.New(t, computer, computer, computer)
	h := withHub(w)
	h.down = contract.NewError(contract.CodeForbidden, "no")
	yes := func(_ context.Context, text string) (contract.Signed, error) {
		return w.Sign(0, contract.PurposeList, text)
	}
	for _, i := range []int{1, 2} {
		if err := w.M[0].Change(ctx, func(l *contract.MachineList) error { remove(w.M[i].ID)(l); return nil }, yes); err != nil {
			t.Fatal(err)
		}
	}
	again := signing.Open(w.M[0].Dir)
	again.Hub = h
	if len(again.List().Machines) != 1 || !again.Unsent() {
		t.Fatalf("%d machines, unsent %v", len(again.List().Machines), again.Unsent())
	}
	h.down = nil
	if err := again.Fresh(ctx); err != nil || again.Unsent() || len(h.lists) != 3 {
		t.Errorf("the hub has %d lists, %v", len(h.lists), err)
	}
	puts := h.puts
	if err := again.Fresh(ctx); err != nil || h.puts != puts {
		t.Errorf("it was sent again: %v", err)
	}
}

type tokens struct {
	fail error
	got  []contract.Signed
}

func (a *tokens) TrustToken(_ context.Context, s contract.Signed) (string, error) {
	a.got = append(a.got, s)
	if len(a.got) == 1 && a.fail != nil {
		return "", a.fail
	}
	return "lfd_x", nil
}

// A wrong clock keeps no machine out: the hub's time stands in the second request.
func TestATokenIsAskedForWithTheDayKey(t *testing.T) {
	w := signtest.New(t, computer)
	e := contract.NewError(contract.CodeUnauthorized, "clock")
	e.Details = map[string]any{"reason": "clock", "now": float64(1798600000000)}
	api := &tokens{fail: e}
	token, err := signing.Token(context.Background(), api, w.M[0], "lunafold.example.com", 5)
	if err != nil || token != "lfd_x" || len(api.got) != 2 {
		t.Fatalf("%q after %d, %v", token, len(api.got), err)
	}
	if s := api.got[1]; s.By != w.M[0].ID || s.With != contract.WithDay || !strings.Contains(s.Text, `"at":1798600000000`) || !strings.Contains(s.Text, `"host":"lunafold.example.com"`) {
		t.Errorf("%+v", s)
	}
	refused := contract.NewError(contract.CodeUnauthorized, "no")
	_, err = signing.Token(context.Background(), &tokens{fail: refused}, w.M[0], "h", 5)
	want(t, "not on the list", err, refused)
}
