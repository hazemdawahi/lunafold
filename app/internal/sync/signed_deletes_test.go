package sync

import (
	"errors"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestTooManyDeletes(t *testing.T) {
	least, percent := int64(contract.MassDeleteMinFiles), int64(contract.MassDeletePercent)
	big := 100 * least
	for _, c := range []struct {
		name               string
		n, recent, tracked int64
		hub                contract.Settings
		want               bool
	}{
		{"none", 0, 2 * least, 10, contract.Settings{}, false},
		{"at the least", least, 0, 10, contract.Settings{}, false},
		{"one more", least + 1, 0, 10, contract.Settings{}, true},
		{"with those of a moment ago", 1, least, 10, contract.Settings{}, true},
		{"at the share of a big folder", percent * big / 100, 0, big, contract.Settings{}, false},
		{"over it", percent*big/100 + 1, 0, big, contract.Settings{}, true},
		{"a hub that says all may go", least + 1, 0, 10, contract.Settings{MassDeleteMinFiles: 1 << 40, MassDeletePercent: 100}, true},
		{"a hub that says nothing", least + 1, 0, 10, contract.Settings{MassDeleteMinFiles: -1, MassDeletePercent: -1}, true},
		{"a stricter hub", 6, 0, 10, contract.Settings{MassDeleteMinFiles: 5, MassDeletePercent: 1}, true},
		{"within the stricter one", 5, 0, 10, contract.Settings{MassDeleteMinFiles: 5, MassDeletePercent: 1}, false},
	} {
		if got := tooMany(c.n, c.recent, c.tracked, c.hub); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// heldFour are three files and their folder, deleted at once.
func heldFour(t *testing.T) (*stampBook, []string) {
	t.Helper()
	s := fakeStamps(t, t.TempDir())
	paths := []string{"work/shop", "work/shop/a.txt", "work/shop/b.txt", "work/shop/é.txt"}
	for i, p := range paths {
		if _, err := s.take(p, known{Stamp: int64(100 + i), By: macID}); err != nil {
			t.Fatal(err)
		}
		if err := s.hold(p, i == 0); err != nil {
			t.Fatal(err)
		}
	}
	return s, paths
}

func waits(t *testing.T, s *stampBook, want ...string) {
	t.Helper()
	if got, err := s.waiting(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q wait (%v), want %q", got, err, want)
	}
}

func yesTo(t *testing.T, id string, s *stampBook) contract.Signed {
	t.Helper()
	text, ok, err := s.question()
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	signed, err := (&fakeBook{me: id, list: fakeListOfThree}).Sign(contract.PurposeDeletes, mustJSON(t, text))
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestTheQuestionNamesExactlyTheseDeletes(t *testing.T) {
	s, _ := heldFour(t)
	text, ok, err := s.question()
	// printf '100 work/shop\n101 work/shop/a.txt\n102 work/shop/b.txt\n103 work/shop/é.txt\n' | shasum -a 256
	want := contract.SHA256Hex([]byte("100 work/shop\n101 work/shop/a.txt\n102 work/shop/b.txt\n103 work/shop/é.txt\n"))
	if err != nil || !ok || text != (contract.HeldDeletesText{SpaceID: fakeSpace, Count: 3, SHA256: want}) {
		t.Fatal(text, ok, err)
	}
	c, ok, err := s.deletesLine(false, "")
	if err != nil || !ok || c.line() != `A big delete waits on this computer: you deleted 3 files in work/shop. Your other machines still have them. Delete them there too: "lunafold sync confirm". Bring them back: "lunafold sync reject"` {
		t.Fatal(c.line(), ok, err)
	}
}

// The question names the folder that the line of the status names. Of several it has the first two and how many there are.
func TestTheQuestionSaysWhereTheFilesAre(t *testing.T) {
	s, _ := heldFour(t)
	if place, folders, n, err := s.where(); err != nil || place != "work/shop" || folders != nil || n != 0 {
		t.Fatal(place, folders, n, err)
	}
	for i, p := range []string{"photos/1.jpg", "photos/2.jpg", "music/a.mp3", "top.txt"} {
		if _, err := s.take(p, known{Stamp: int64(200 + i), By: macID}); err != nil {
			t.Fatal(err)
		}
		if err := s.hold(p, false); err != nil {
			t.Fatal(err)
		}
	}
	if place, folders, n, err := s.where(); err != nil || place != "" || !slices.Equal(folders, []string{"music", "photos"}) || n != 3 {
		t.Fatal(place, folders, n, err)
	}
}

func TestDeletesWaitOverARestartUntilTheYes(t *testing.T) {
	s, paths := heldFour(t)
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	waits(t, s, paths...)
	gone := func(string) bool { return true }
	if ready, err := s.ready(gone); err != nil || len(ready) != 0 {
		t.Fatal("sent without a yes", ready, err)
	}
	mac := &fakeBook{me: macID, list: fakeListOfThree}
	yes := yesTo(t, macID, s)
	if err := s.yes(mac, yes); err != nil {
		t.Fatal(err)
	}
	waits(t, s)
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s) // killed after the yes: it counts, and nobody is asked again
	ready, err := s.ready(gone)
	if err != nil || !slices.Equal(ready, paths) {
		t.Fatal(ready, err)
	}
	if err := s.yes(mac, yes); !errors.Is(err, errOtherDeletes) {
		t.Fatal("the same yes twice", err)
	}
	for i, p := range ready { // the hub has them
		if _, err := s.take(p, known{Stamp: int64(200 + i), By: macID, Gone: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ready, err := reopen(t, s).ready(gone); err != nil || len(ready) != 0 {
		t.Fatal(ready, err)
	}
}

func TestAYesIsForTheseDeletesOnThisComputerAlone(t *testing.T) {
	s, paths := heldFour(t)
	mac, pc := &fakeBook{me: macID, list: fakeListOfThree}, &fakeBook{me: pcID, list: fakeListOfThree}
	yes := yesTo(t, macID, s)
	refused := func(name string, book checker, yes contract.Signed) {
		t.Helper()
		if err := s.yes(book, yes); err == nil {
			t.Fatalf("%s: taken", name)
		}
		waits(t, s, append(slices.Clone(paths), "work/z.txt")[:len(paths)+map[bool]int{true: 1}[name == "one more delete"]]...)
	}
	refused("of another computer", pc, yes)
	refused("signed by another one", mac, yesTo(t, pcID, s))
	refused("of a server", &fakeBook{me: boxID, list: fakeListOfThree}, yesTo(t, boxID, s))
	day, err := mac.Sign(contract.PurposeAnswer, yes.Text)
	if err != nil {
		t.Fatal(err)
	}
	refused("the day key", mac, day)
	changed := yes
	changed.Text = `{"spaceId":"` + fakeSpace + `","count":1,"sha256":""}`
	refused("another text", mac, changed)
	if err := s.hold("work/z.txt", false); err != nil {
		t.Fatal(err)
	}
	refused("one more delete", mac, yes)
}

func TestWhatChangedSinceIsNotDeleted(t *testing.T) {
	s, paths := heldFour(t)
	if err := s.yes(&fakeBook{me: macID, list: fakeListOfThree}, yesTo(t, macID, s)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.take(paths[1], known{Stamp: 500, By: pcID}); err != nil { // somebody wrote it on the other computer
		t.Fatal(err)
	}
	ready, err := s.ready(func(p string) bool { return p != paths[2] }) // and that one is here again
	if err != nil || !slices.Equal(ready, []string{paths[0], paths[3]}) {
		t.Fatal(ready, err)
	}
	if ready, err := s.ready(func(string) bool { return true }); err != nil || len(ready) != 2 {
		t.Fatal("a file that was here again is deleted by an old yes", ready, err)
	}
}

func TestBringThemBack(t *testing.T) {
	s, paths := heldFour(t)
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	if back, err := s.bringBack(); err != nil || !slices.Equal(back, paths) {
		t.Fatal(back, err)
	}
	// killed before the save: they wait again, and nothing was sent
	waits(t, newStamps(s.db, s.space), paths...)
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	waits(t, reopen(t, s))
}

// A server has no yes: the delete on a computer arrives there, and then it stops waiting.
func TestAServerStopsWaitingWhenAComputerDeletes(t *testing.T) {
	s, paths := heldFour(t)
	for i, p := range paths {
		if holds, err := s.holds(p); err != nil || !holds {
			t.Fatal(p, holds, err)
		}
		if _, err := s.take(p, known{Stamp: int64(300 + i), By: macID, Gone: true}); err != nil {
			t.Fatal(err)
		}
	}
	waits(t, s)
}

func TestHoldsBelow(t *testing.T) {
	s, _ := heldFour(t)
	for p, want := range map[string]bool{"": true, "work": true, "work/shop": true, "work/shop/a.txt": false, "work/sho": false} {
		if got, err := s.holdsBelow(p); err != nil || got != want {
			t.Errorf("%q: %v %v", p, got, err)
		}
	}
	if holds, _ := s.holds("work"); holds {
		t.Error("the folder above was not deleted")
	}
}

func TestCommonFolder(t *testing.T) {
	for want, paths := range map[string][]string{
		"work/shop": {"work/shop/a", "work/shop/b/c"}, "": {"a", "b/c"}, "work": {"work/shop/a", "work/shopping/a"}, "x/y": {"x/y/z"},
	} {
		if got := commonFolder(paths); got != want {
			t.Errorf("%q of %q", got, paths)
		}
	}
	if commonFolder(nil) != "" {
		t.Error("nothing is in no folder")
	}
}
