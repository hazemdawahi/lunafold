package sync

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sync/errgroup"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// saveStamps saves as store.save will: the records and the stamps in one transaction. cut ends it before it is on the disk.
func saveStamps(t testing.TB, s *stampBook, recs map[string]*record, cut error) error {
	t.Helper()
	err := s.db.db.Update(func(tx *bolt.Tx) error {
		sb, err := tx.CreateBucketIfNotExists([]byte(s.space))
		if err != nil {
			return err
		}
		if err := putRecords(sb, bucketRecords, recs); err != nil {
			return err
		}
		if err := s.saveTo(sb); err != nil {
			return err
		}
		return cut
	})
	if err == nil {
		s.saved()
	}
	return err
}

func reopen(t testing.TB, s *stampBook) *stampBook {
	t.Helper()
	dir := filepath.Dir(s.db.db.Path()) // a closed database has no path
	if err := s.db.close(); err != nil {
		t.Fatal(err)
	}
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.close() })
	return newStamps(db, s.space)
}

func wantK(t testing.TB, s *stampBook, p string, want known) {
	t.Helper()
	if k, err := s.at(p); err != nil || k != want {
		t.Fatalf("K of %s is %+v (%v), want %+v", p, k, err, want)
	}
}

func TestKOnlyGoesUpAndStays(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	first, newer := known{Stamp: 100, By: macID, Sum: "a"}, known{Stamp: 300, By: pcID, Gone: true, Sum: "b"}
	take := func(k known, want bool) {
		t.Helper()
		if moved, err := s.take("work/a.txt", k); err != nil || moved != want {
			t.Fatalf("take %+v: %v, %v", k, moved, err)
		}
	}
	wantK(t, s, "work/a.txt", known{})
	take(first, true)
	take(first, false)
	take(known{Stamp: 100, By: pcID, Sum: "other"}, true) // the same moment: the one that is at the path now
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	take(newer, true)
	take(known{Stamp: 200, By: macID}, false)
	take(known{}, false)
	wantK(t, s, "work/a.txt", newer)
	if err := saveStamps(t, s, nil, nil); err != nil || s.unsaved() {
		t.Fatal(err, s.unsaved())
	}
	// the folder is another one: its records go, K does not
	if err := s.db.resetRecords(s.space); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	wantK(t, s, "work/a.txt", newer)
	take(known{Stamp: 299, By: macID}, false)
}

// Two saves whose order was turned around, as a program from another moment would leave them: the lower one changes nothing.
func TestASaveNeverPutsKDown(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	if _, err := s.take("a", known{Stamp: 5, By: macID}); err != nil {
		t.Fatal(err)
	}
	other := newStamps(s.db, s.space)
	if _, err := other.take("a", known{Stamp: 9, By: pcID}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(saveStamps(t, other, nil, nil), saveStamps(t, s, nil, nil)); err != nil {
		t.Fatal(err)
	}
	wantK(t, s, "a", known{Stamp: 9, By: pcID})
}

// K and the file's own record are on the disk together or not at all, and what a full disk refused comes with the next save.
func TestKIsSavedWithTheRecord(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	k := known{Stamp: 7, By: macID, Sum: "x"}
	if _, err := s.take("a", k); err != nil {
		t.Fatal(err)
	}
	s.note("b", notUsed{Reason: reasonUnsigned})
	if err := s.hold("c", false); err != nil {
		t.Fatal(err)
	}
	recs := map[string]*record{"a": {Version: 3}}
	full := errors.New("no space left on device")
	if err := saveStamps(t, s, recs, full); !errors.Is(err, full) || !s.unsaved() {
		t.Fatal(err, s.unsaved())
	}
	if on, _, _, err := s.db.load(s.space); err != nil || len(on) != 0 {
		t.Fatal(on, err)
	}
	wantK(t, newStamps(s.db, s.space), "a", known{})
	wantK(t, s, "a", k)
	if err := saveStamps(t, s, recs, nil); err != nil || s.unsaved() {
		t.Fatal(err, s.unsaved())
	}
	s = reopen(t, s)
	wantK(t, s, "a", k)
	notes, err := s.allNotes()
	if on, _, _, e := s.db.load(s.space); e != nil || err != nil || on["a"].Version != 3 || notes["b"].Reason != reasonUnsigned {
		t.Fatal(on, notes, e, err)
	}
	if held, err := s.waiting(); err != nil || len(held) != 1 {
		t.Fatal(held, err)
	}
}

// What moved while a save was on its way is not taken for saved.
func TestWhatComesDuringASaveIsSavedNext(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	s.take("a", known{Stamp: 1, By: macID})
	s.note("n", notUsed{Reason: reasonList})
	if err := s.db.db.Update(func(tx *bolt.Tx) error {
		sb, _ := tx.CreateBucketIfNotExists([]byte(s.space))
		return s.saveTo(sb)
	}); err != nil {
		t.Fatal(err)
	}
	s.take("a", known{Stamp: 2, By: macID})
	s.unnote("n")
	s.saved()
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	wantK(t, s, "a", known{Stamp: 2, By: macID})
	if notes, err := s.allNotes(); err != nil || len(notes) != 0 {
		t.Fatal(notes, err)
	}
}

// A hub that invents paths without end fills no disk: beyond changeNotesMax they are only counted, also after a restart.
func TestNotesHaveAnEnd(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	for i := range contract.ChangeNotesMax {
		s.note(fmt.Sprint("p", i), notUsed{Reason: reasonUnsigned, Stamp: int64(i)})
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	s.note("p1", notUsed{Reason: reasonSignature}) // has its place
	s.note("x1", notUsed{Reason: reasonUnsigned, By: "dev_invented1", Stamp: 1})
	s.note("x2", notUsed{Reason: reasonUnsigned, By: "dev_invented2", Stamp: 2})
	s.note("x3", notUsed{Reason: reasonNotAllowed, By: boxID, Stamp: 3})
	s.note(strings.Repeat("x", bolt.MaxKeySize+1), notUsed{Reason: reasonNotAllowed, By: boxID, Stamp: 4})
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	more, err := s.moreNotes()
	if err != nil || !slices.Equal(more, []notUsedMore{{notUsed{Reason: reasonUnsigned}, 2}, {notUsed{Reason: reasonNotAllowed, By: boxID}, 2}}) {
		t.Fatal(more, err)
	}
	if err := s.lookAgain(); err != nil {
		t.Fatal(err)
	}
	s.unnote("p1")
	s.note("x1", notUsed{Reason: reasonList})
	notes, err := s.allNotes()
	if more, err2 := s.moreNotes(); err != nil || err2 != nil || len(more) != 0 || len(notes) != contract.ChangeNotesMax || notes["x1"].Reason != reasonList {
		t.Fatal(more, len(notes), err, err2)
	}
}

// A state from before K, and one whose line nobody can read: nothing is known, and nothing else is hurt.
// What a delete had seen is kept with it, also when the same delete is signed again. A line from before that says nothing of it.
func TestADeleteKeepsWhatItSaw(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	first, again := known{Stamp: 900, By: macID, Gone: true, Saw: 100, Sum: "one"}, known{Stamp: 950, By: pcID, Gone: true, Saw: 900, Sum: "two"}
	other := known{Stamp: 990, By: pcID, Gone: true, Saw: 970, Sum: "three"}
	for _, k := range []known{first, again} {
		if _, err := s.take("a", k); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	again.Saw = 100
	wantK(t, s, "a", again)
	if _, err := s.take("a", other); err != nil { // it saw a text that this device never had
		t.Fatal(err)
	}
	wantK(t, s, "a", other)
	if k := parseKnown([]byte("g900 " + macID + " one")); k != (known{Stamp: 900, By: macID, Gone: true, Sum: "one"}) {
		t.Fatal(k)
	}
}

func TestAnOldStateKnowsNothing(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	if err := s.db.save(s.space, map[string]*record{"a": {Version: 4, ContentID: "c"}}, nil, &spaceMeta{Applied: 4}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	wantK(t, s, "a", known{})
	if notes, err := s.allNotes(); err != nil || len(notes) != 0 {
		t.Fatal(notes, err)
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.db.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(s.space)).Bucket(bucketKnown)
		for i, line := range []string{"", "e", "e12", "x5 a b", "e-5 a b", "e99999999999999999999 a b", "e5 a", "e5 a b c", "\x00\xff"} {
			if err := b.Put(fmt.Appendf(nil, "bad%d", i), []byte(line)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := range 9 {
		p := fmt.Sprintf("bad%d", i)
		wantK(t, s, p, known{})
		if moved, err := s.take(p, known{Stamp: 1, By: macID}); !moved || err != nil {
			t.Fatal(p, moved, err)
		}
	}
	if on, _, meta, err := s.db.load(s.space); err != nil || on["a"].Version != 4 || meta.Applied != 4 {
		t.Fatal(on, meta, err)
	}
}

// A database that cannot be read says so. It never says that nothing is known.
func TestAnUnreadableDatabaseIsNoZero(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	s.db.close()
	if _, err := s.at("a"); err == nil {
		t.Fatal("K 0 from a database that is closed")
	}
	if moved, err := s.take("a", known{Stamp: 1, By: macID}); moved || err == nil {
		t.Fatal(moved, err)
	}
	if held, err := s.holds("a"); !held || err == nil {
		t.Fatal("a delete would go out while nobody knows whether it waits")
	}
}

// A path that no file has, as only a hub in the wrong hands sends it, stops no save.
func TestAPathThatIsNoKeyStopsNoSave(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	for _, p := range []string{"", strings.Repeat("a", bolt.MaxKeySize+1)} {
		if moved, err := s.take(p, known{Stamp: 1, By: macID}); moved || err != nil {
			t.Fatal(moved, err)
		}
		s.note(p, notUsed{Reason: reasonUnsigned})
		wantK(t, s, p, known{})
	}
	s.take(strings.Repeat("a", bolt.MaxKeySize), known{Stamp: 1, By: macID})
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestGitsObjectsHaveNoK(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	for _, p := range []string{"work/.git/objects/ab/" + "cdef0123456789cdef0123456789cdef012345", "work/.git/objects/pack/pack-" + "0123456789abcdef0123456789abcdef01234567.pack"} {
		if moved, err := s.take(p, known{Stamp: 1, By: macID}); moved || err != nil {
			t.Fatal(p, moved, err)
		}
	}
	if moved, _ := s.take("work/.git/refs/heads/main", known{Stamp: 1, By: macID}); !moved {
		t.Fatal("a branch has a K")
	}
}

func TestKHoldsWithinOneChainOfLists(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	same := func(listTip) bool { return true }
	other := func(listTip) bool { return false }
	follow := func(n int64, after func(listTip) bool, want bool) {
		t.Helper()
		if dropped, err := s.follow(listTip{N: n, Hash: fmt.Sprint("hash", n)}, after); err != nil || dropped != want {
			t.Fatalf("list %d: %v, %v", n, dropped, err)
		}
	}
	follow(1, other, false) // nothing is known yet
	k := known{Stamp: 5, By: macID}
	s.take("a", k)
	s.note("b", notUsed{Reason: reasonList})
	s.hold("c", false)
	s.setWork(keyCompare, compareWork{Due: true})
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	follow(1, other, false) // the same list
	follow(4, func(l listTip) bool { return l == listTip{1, "hash1"} }, false)
	wantK(t, s, "a", k)
	s = reopen(t, s)
	s.take("d", k) // not saved yet
	follow(2, other, true)
	for _, on := range []*stampBook{s, newStamps(s.db, s.space)} {
		wantK(t, on, "a", known{})
		wantK(t, on, "d", known{})
		notes, err := on.allNotes()
		held, err2 := on.waiting()
		due, err3 := on.compareDue()
		if err := errors.Join(err, err2, err3); err != nil || len(notes)+len(held) != 0 || due {
			t.Fatal(notes, held, due, err)
		}
	}
	s.take("a", k)
	follow(3, same, false)
	wantK(t, s, "a", k)
}

func TestTheSumIsOfEveryPart(t *testing.T) {
	e := fakeFile("work/a.txt", "one", 1)
	it := signedBy(t, macID, fakeListOfThree, e, 10, 20)
	sum := sumOf(fakeSpace, e, *it.Signed)
	seen := map[string]string{sum: "itself"}
	other := func(name string, ns string, change func(e *contract.Entry, s *contract.ChangeSigned)) {
		t.Helper()
		e, s := e, *it.Signed
		change(&e, &s)
		got := sumOf(ns, e, s)
		if was := seen[got]; was != "" || got == "" {
			t.Errorf("%s has the sum of %q", name, was)
		}
		seen[got] = name
	}
	none := func(*contract.Entry, *contract.ChangeSigned) {}
	other("the folder", "spc_other", none)
	other("the path", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { e.Path = "work/b.txt" })
	other("the kind", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { e.Kind = contract.EntrySymlink })
	other("a delete", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { *e = goneEntry(e.Path) })
	other("the content", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { e.ContentID = "x" })
	other("exec", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { e.Exec = true })
	other("the time", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { e.MtimeMs++ })
	other("whose bytes", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { e.BytesFrom = pcID })
	other("the override", fakeSpace, func(e *contract.Entry, _ *contract.ChangeSigned) { e.NeverSyncOverride = true })
	other("before", fakeSpace, func(_ *contract.Entry, s *contract.ChangeSigned) { s.Before++ })
	other("the stamp", fakeSpace, func(_ *contract.Entry, s *contract.ChangeSigned) { s.Stamp++ })
	other("who", fakeSpace, func(_ *contract.Entry, s *contract.ChangeSigned) { s.By = pcID })
	if len(sum) != 22 {
		t.Errorf("the sum has %d letters", len(sum))
	}
	// what the hub says besides is no part of it
	e.Version, e.DeviceID, e.CommittedAt = 99, "router", 5
	if sumOf(fakeSpace, e, *it.Signed) != sum {
		t.Error("the hub's own words change the sum")
	}
}

// How big the stamps of 200,000 paths are, and how long they take. LUNAFOLD_MEASURE=1 go test -run TestMeasureStamps -v
func TestMeasureStamps(t *testing.T) {
	n := 2000
	if os.Getenv("LUNAFOLD_MEASURE") != "" {
		n = 200000
	}
	s := fakeStamps(t, t.TempDir())
	paths := make([]string, n)
	for i := range paths {
		paths[i] = fmt.Sprintf("work/project-%02d/src/components/folder-%03d/component-%06d.test.ts", i%40, i%700, i)
	}
	rand.New(rand.NewSource(1)).Shuffle(n, func(i, j int) { paths[i], paths[j] = paths[j], paths[i] })
	timed := func(what string, do func()) {
		at := time.Now()
		do()
		t.Logf("%s of %d paths: %v", what, n, time.Since(at).Round(time.Millisecond))
	}
	size := func() int64 {
		st, err := os.Stat(s.db.db.Path())
		if err != nil {
			t.Fatal(err)
		}
		return st.Size()
	}
	timed("take", func() {
		for i, p := range paths {
			if _, err := s.take(p, known{Stamp: 1798600000000 + int64(i), By: macID, Sum: "abcdefghijklmnopqrstuv"}); err != nil {
				t.Fatal(err)
			}
		}
	})
	timed("one save", func() {
		if err := saveStamps(t, s, nil, nil); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("the database is %d KB, %d bytes a path", size()>>10, size()/int64(n))
	timed("at", func() {
		for _, p := range paths {
			if k, err := s.at(p); err != nil || !k.is() {
				t.Fatal(p, k, err)
			}
		}
	})
	timed("one more save of 1,000", func() {
		for _, p := range paths[:1000] {
			s.take(p, known{Stamp: 1798700000000, By: macID, Sum: "abcdefghijklmnopqrstuv"})
		}
		if err := saveStamps(t, s, nil, nil); err != nil {
			t.Fatal(err)
		}
	})
}

// How long the signatures of 200,000 entries take on one core and on all of them. LUNAFOLD_MEASURE=1, as above.
func TestMeasureSigning(t *testing.T) {
	n := 500
	if os.Getenv("LUNAFOLD_MEASURE") != "" {
		n = 200000
	}
	mac, key := ruleBooks()[devA], ruleKey(devA)
	entries, signs := make([]contract.Entry, n), make([]contract.ChangeSigned, n)
	for i := range entries {
		entries[i] = fakeFile(fmt.Sprintf("work/project-%02d/src/components/folder-%03d/component-%06d.test.ts", i%40, i%700, i), fmt.Sprint(i), 1)
	}
	run := func(what string, workers int, do func(i int) error) {
		at := time.Now()
		var all errgroup.Group
		for w := range workers {
			all.Go(func() error {
				for i := w; i < n; i += workers {
					if err := do(i); err != nil {
						return err
					}
				}
				return nil
			})
		}
		if err := all.Wait(); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %d entries, %d at a time: %v", what, n, workers, time.Since(at).Round(time.Millisecond))
	}
	for _, workers := range []int{1, runtime.GOMAXPROCS(0)} {
		run("sign", workers, func(i int) (err error) {
			c, err := mac.changeOf(fakeSpace, entries[i], 0, 1798600000000)
			if err != nil {
				return err
			}
			s := contract.ChangeSigned{SignedHead: contract.SignedHead{Format: contract.SignedFormat, By: devA, List: mac.list.N}, Stamp: c.Stamp}
			raw, err := c.Bytes(rulesWorkspace, s.SignedHead)
			s.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, raw))
			signs[i] = s
			return err
		})
		run("check", workers, func(i int) error {
			_, err := mac.CheckChange(fakeSpace, entries[i], signs[i])
			return err
		})
	}
}
