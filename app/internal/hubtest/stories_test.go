package hubtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// both are the real hub and the one of the tests (contract/fakes): each step goes to the two of them, with the same bytes, and
// they answer the same.
type both struct {
	*World
	st    *fakes.Storage
	t     *testing.T
	dir   string // the folder of this story
	stamp int64
	n     int
}

func newBoth(w *World) *both {
	st := fakes.NewStorage(w.Mac.ID, "mac", time.Now)
	st.SetSigned(&fakes.SignedHub{
		List: func() contract.MachineList { return w.Mac.List() },
		Checks: func(ns string, e contract.Entry, s contract.ChangeSigned) bool {
			_, err := w.Mac.CheckChange(ns, e, s)
			return err == nil
		},
		Server: func(id string) bool { return id == w.GPU.ID },
	})
	return &both{World: w, st: st, stamp: 1_800_000_000_000}
}

// at is a path of this story.
func (b *both) at(p string) string { return b.dir + "/" + p }

func (b *both) file(p, text string, base *contract.Base) contract.Change {
	b.st.AddBlob([]byte(text))
	return b.Mac.File(b.at(p), text, base)
}

// signed is c signed by m, who knows the stamp before, with the next number of the clock.
func (b *both) signed(m *Machine, c contract.Change, before int64) contract.Change {
	return b.signedFor(m, c, EntryOf(c), before)
}

func (b *both) signedFor(m *Machine, c contract.Change, e contract.Entry, before int64) contract.Change {
	b.t.Helper()
	b.stamp += 1000
	s, err := m.SignChangeAt(b.SpaceID, e, before, b.stamp)
	if err != nil {
		b.t.Fatal(err)
	}
	c.Signed = &s
	return c
}

// plain is an answer as JSON, without the times and the texts that are each hub's own.
func plain(t *testing.T, v any, err error) string {
	t.Helper()
	if err != nil {
		var e *contract.Error
		if !errors.As(err, &e) {
			t.Fatalf("no answer of a hub: %v", err)
		}
		v = map[string]any{"code": e.Code, "details": e.Details}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	raw, err = json.MarshalIndent(without(out), "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// authorityDeviceId is in the 409 of a .git path: package sync has that rule in its own harness, over the hub in memory.
var ownWords = []string{"committedAt", "updatedAt", "createdAt", "at", "commitId", "requestId", "message", "authorityDeviceId"}

func without(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if v[k] = without(x); x == nil || slices.Contains(ownWords, k) {
				delete(v, k)
			}
		}
	case []any:
		for i := range v {
			v[i] = without(v[i])
		}
	}
	return v
}

// above makes the folders above a path of this story that are not there.
func (b *both) above(m *Machine, p string) {
	b.t.Helper()
	parts := strings.Split(b.at(p), "/")
	for i := 2; i < len(parts); i++ {
		dir := strings.Join(parts[:i], "/")
		if _, ok := b.st.Entry(b.SpaceID, dir); !ok {
			b.commit(m, "", b.signed(m, contract.Mkdir(dir, contract.BaseAbsent(), 1), 0))
		}
	}
}

func (b *both) same(what string, real, test string) {
	b.t.Helper()
	if real == test {
		return
	}
	// The lines that only one of them has say it, and a log has room for them.
	only := func(a, b string) string {
		has := map[string]int{}
		for _, l := range strings.Split(b, "\n") {
			has[l]++
		}
		var out []string
		for _, l := range strings.Split(a, "\n") {
			if has[l]--; has[l] < 0 {
				out = append(out, strings.TrimSpace(l))
			}
		}
		return strings.Join(out[:min(12, len(out))], " ")
	}
	b.t.Errorf("%s\nonly the real hub says: %s\nonly the test hub says: %s", what, only(real, test), only(test, real))
}

// commit sends the changes to both and wants the code, "" for a commit that is taken. It gives the version.
func (b *both) commit(m *Machine, code contract.ErrorCode, changes ...contract.Change) int64 {
	b.t.Helper()
	b.n++
	return b.send(m, code, contract.CommitRequest{IdempotencyKey: fmt.Sprintf("hubtest-stories-%06d", b.n), Changes: changes})
}

func (b *both) send(m *Machine, code contract.ErrorCode, req contract.CommitRequest) int64 {
	b.t.Helper()
	var real contract.CommitResult
	err := m.Do(http.MethodPost, m.ns("commit"), req, &real)
	test, err2 := b.st.As(m.ID, m.line.Name).Commit(b.t.Context(), b.SpaceID, req)
	b.same("the commit", plain(b.t, real, err), plain(b.t, test, err2))
	var e *contract.Error
	if errors.As(err, &e); code == "" && err != nil || code != "" && (e == nil || e.Code != code) {
		b.t.Fatalf("the real hub says %v, want %q", err, code)
	}
	return real.Seq
}

// look compares what both give out to a machine: the index of this story with its deletes, and the feed after a version.
func (b *both) look(m *Machine, since int64) {
	b.t.Helper()
	as := b.st.As(m.ID, m.line.Name)
	var index contract.IndexPage
	err := m.Do(http.MethodGet, m.ns("index?"+url.Values{"prefix": {b.dir}}.Encode()), nil, &index)
	test, err2 := as.Index(b.t.Context(), b.SpaceID, contract.IndexOptions{Prefix: b.dir})
	b.same("the index", plain(b.t, index, err), plain(b.t, test, err2))
	var feed contract.ChangesPage
	err = m.Do(http.MethodGet, m.ns(fmt.Sprintf("changes?since=%d", since)), nil, &feed)
	changes, err2 := as.Changes(b.t.Context(), b.SpaceID, since, contract.ChangesOptions{})
	b.same("the feed", plain(b.t, feed, err), plain(b.t, changes, err2))
}

// pages compares the index of this story in pages of n lines. Where a page ends is the same; its cursor is each hub's own.
func (b *both) pages(m *Machine, n int) {
	b.t.Helper()
	as := b.st.As(m.ID, m.line.Name)
	more := "there is more"
	var one, two string
	for i := 1; i < 20; i++ {
		q := url.Values{"prefix": {b.dir}, "limit": {fmt.Sprint(n)}}
		if one != "" {
			q.Set("cursor", one)
		}
		var real contract.IndexPage
		err := m.Do(http.MethodGet, m.ns("index?"+q.Encode()), nil, &real)
		test, err2 := as.Index(b.t.Context(), b.SpaceID, contract.IndexOptions{Prefix: b.dir, Limit: n, Cursor: two})
		b.must(err)
		b.must(err2)
		last := real.NextCursor == nil || test.NextCursor == nil
		if real.NextCursor != nil {
			one, real.NextCursor = *real.NextCursor, &more
		}
		if test.NextCursor != nil {
			two, test.NextCursor = *test.NextCursor, &more
		}
		b.same(fmt.Sprintf("page %d of %d lines", i, n), plain(b.t, real, nil), plain(b.t, test, nil))
		if last {
			return
		}
	}
	b.t.Fatal("the index has no end")
}

func v(n int64) *contract.Base { return contract.BaseVersion(n) }

// Every test of package sync runs on the hub of contract/fakes. So it has to answer as the real one does (state.md §18.2).
func TestTheTestHubAnswersAsTheRealOne(t *testing.T) {
	w := Open(t)
	b := newBoth(w)
	mac, air, gpu, none := w.Mac, w.Air, w.GPU, contract.BaseAbsent()
	const no, conflict, invalid, forbidden = contract.ErrorCode(""), contract.CodeConflict, contract.CodeInvalidRequest, contract.CodeForbidden

	stories := []struct {
		name string
		tell func()
	}{
		{"a folder, a file and a link in one commit", func() {
			b.commit(mac, no, b.signed(mac, contract.Mkdir(b.at("d"), none, 1), 0), b.signed(mac, b.file("d/a.txt", "a", none), 0),
				b.signed(mac, contract.PutSymlink(b.at("d/l"), none, "a.txt", 5), 0))
			b.commit(mac, contract.CodeParentMissing, b.signed(mac, b.file("e/a.txt", "a", none), 0))
		}},
		{"a change by one who knew it", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			at := b.commit(mac, no, c)
			b.commit(gpu, no, b.signed(gpu, b.file("a.txt", "two", v(at)), c.Signed.Stamp))
		}},
		{"a change by one who did not", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			at := b.commit(mac, no, c)
			b.commit(air, conflict, b.signed(air, b.file("a.txt", "two", v(at)), c.Signed.Stamp-1))
			b.commit(air, conflict, b.signed(air, b.file("a.txt", "two", none), 0))
			b.commit(air, conflict, b.signed(air, b.file("a.txt", "two", contract.BaseAny()), 0))
		}},
		{"an old version with the right stamp", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			at := b.commit(mac, no, c)
			d := b.signed(mac, b.file("a.txt", "two", v(at)), c.Signed.Stamp)
			b.commit(mac, no, d)
			b.commit(air, conflict, b.signed(air, b.file("a.txt", "three", v(at)), d.Signed.Stamp))
		}},
		{"a delete, and a file in its place", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			at := b.commit(mac, no, c)
			b.commit(air, conflict, b.signed(air, contract.Delete(b.at("a.txt"), v(at), false), 0))
			d := b.signed(air, contract.Delete(b.at("a.txt"), v(at), false), c.Signed.Stamp)
			b.commit(air, no, d)
			b.look(gpu, at)
			b.commit(gpu, conflict, b.signed(gpu, b.file("a.txt", "two", none), c.Signed.Stamp))
			b.commit(gpu, no, b.signed(gpu, b.file("a.txt", "two", none), d.Signed.Stamp))
		}},
		{"a delete of what is not there", func() {
			b.commit(mac, contract.CodeNotFound, b.signed(mac, contract.Delete(b.at("a.txt"), contract.BaseAny(), false), 0))
			b.commit(mac, conflict, b.signed(mac, contract.Delete(b.at("b.txt"), v(1), false), 0))
		}},
		{"a delete, twice", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			at := b.commit(mac, no, c)
			d := b.signed(air, contract.Delete(b.at("a.txt"), v(at), false), c.Signed.Stamp)
			b.commit(air, no, d)
			b.commit(gpu, conflict, b.signed(gpu, contract.Delete(b.at("a.txt"), v(at), false), c.Signed.Stamp))
			b.commit(gpu, contract.CodeNotFound, b.signed(gpu, contract.Delete(b.at("a.txt"), contract.BaseAny(), false), d.Signed.Stamp))
		}},
		{"entries and deletes in pages", func() {
			stamps := map[string]int64{}
			var made []contract.Change
			for _, p := range []string{"a.txt", "b.txt", "c.txt", "d.txt", "e.txt", "f.txt", "g.txt"} {
				c := b.signed(mac, b.file(p, p, none), 0)
				made, stamps[p] = append(made, c), c.Signed.Stamp
			}
			at := b.commit(mac, no, made...)
			for _, p := range []string{"b.txt", "c.txt", "g.txt"} {
				b.commit(mac, no, b.signed(mac, contract.Delete(b.at(p), v(at), false), stamps[p]))
			}
			for _, n := range []int{1, 2, 3, 8} {
				b.pages(air, n)
			}
		}},
		{"a folder with files in it goes one by one", func() {
			d, f := b.signed(mac, contract.Mkdir(b.at("d"), none, 1), 0), b.signed(mac, b.file("d/a.txt", "a", none), 0)
			at := b.commit(mac, no, d, f)
			b.commit(mac, contract.CodeDirNotEmpty, b.signed(mac, contract.Delete(b.at("d"), v(at), false), d.Signed.Stamp))
			b.commit(mac, no, b.signed(mac, contract.Delete(b.at("d/a.txt"), v(at), false), f.Signed.Stamp),
				b.signed(mac, contract.Delete(b.at("d"), v(at), false), d.Signed.Stamp))
		}},
		{"signed again", func() {
			c := b.signed(gpu, b.file("a.txt", "one", none), 0)
			at := b.commit(gpu, no, c)
			again := b.signedFor(mac, contract.Change{Op: contract.OpSign, Path: b.at("a.txt"), Base: v(at)}, EntryOf(c), c.Signed.Stamp)
			b.commit(mac, no, again)
			b.commit(air, conflict, b.signedFor(air, contract.Change{Op: contract.OpSign, Path: b.at("a.txt"), Base: v(at)}, EntryOf(c), c.Signed.Stamp))
			b.commit(air, conflict, b.signedFor(air, contract.Change{Op: contract.OpSign, Path: b.at("a.txt"), Base: v(at + 5)}, EntryOf(c), again.Signed.Stamp))
		}},
		{"a delete signed again", func() {
			c := b.signed(gpu, b.file("a.txt", "one", none), 0)
			at := b.commit(gpu, no, c)
			d := b.signed(gpu, contract.Delete(b.at("a.txt"), v(at), false), c.Signed.Stamp)
			b.commit(gpu, no, d)
			gone := EntryOf(d)
			b.commit(mac, no, b.signedFor(mac, contract.Change{Op: contract.OpSign, Path: b.at("a.txt"), Base: none}, gone, d.Signed.Stamp))
			gone.Path = b.at("never.txt")
			b.commit(mac, contract.CodeNotFound, b.signedFor(mac, contract.Change{Op: contract.OpSign, Path: gone.Path, Base: none}, gone, 0))
		}},
		{"no signature, and one for more than one path", func() {
			b.commit(mac, invalid, b.file("a.txt", "one", none))
			d := b.signed(mac, contract.Mkdir(b.at("d"), none, 1), 0)
			at := b.commit(mac, no, d)
			b.commit(mac, invalid, b.signed(mac, contract.Delete(b.at("d"), v(at), true), d.Signed.Stamp))
			b.commit(mac, invalid, contract.Move(b.at("d"), b.at("e"), v(at), nil))
			b.commit(mac, invalid, b.signed(mac, b.file("b.txt", "b", none), 0), b.file("c.txt", "c", none))
		}},
		{"in the name of another machine", func() {
			b.commit(gpu, forbidden, b.signed(mac, b.file("a.txt", "one", none), 0))
		}},
		{"a signature of another form", func() {
			for _, wrong := range []func(s *contract.ChangeSigned){
				func(s *contract.ChangeSigned) { s.Sig = s.Sig[:80] },
				func(s *contract.ChangeSigned) { s.Chain = "" },
				func(s *contract.ChangeSigned) { s.Before = -1 },
			} {
				c := b.signed(mac, b.file("a.txt", "one", none), 0)
				wrong(c.Signed)
				b.commit(mac, invalid, c)
			}
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			c.Signed.Format = 2
			b.commit(mac, contract.CodeNotSupported, c)
		}},
		{"a stamp that is too low or too high", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			c.Signed.Before = c.Signed.Stamp
			b.commit(mac, invalid, c)
			high := func(m *Machine, p string) contract.Change {
				c := b.file(p, "one", none)
				s, err := m.SignChangeAt(b.SpaceID, EntryOf(c), 0, 2*contract.StampClockMaxMs+1)
				b.must(err)
				c.Signed = &s
				return c
			}
			b.commit(gpu, invalid, high(gpu, "a.txt"))
			b.commit(mac, no, high(mac, "b.txt"))
		}},
		{"what only a computer does", func() {
			c := b.file(".env", "A=1", none)
			c.NeverSyncOverride = true
			b.commit(gpu, forbidden, b.signed(gpu, c, 0))
			at := b.commit(mac, no, b.signed(mac, c, 0))
			b.commit(gpu, forbidden, b.signedFor(gpu, contract.Change{Op: contract.OpSign, Path: b.at(".env"), Base: v(at)}, EntryOf(c), b.stamp))
		}},
		{"what a command made", func() {
			c := b.file("out.bin", "one", none)
			c.Result = true
			c = b.signed(gpu, c, 0)
			at := b.commit(gpu, no, c)
			b.commit(mac, no, b.signed(mac, b.file("out.bin", "two", v(at)), c.Signed.Stamp))
			c = b.file("x.bin", "one", none)
			c.Result, c.NeverSyncOverride = true, true
			b.commit(mac, invalid, b.signed(mac, c, 0))
		}},
		{"git's objects", func() {
			for _, p := range []string{"r/.git/objects/ab/" + strings.Repeat("c", 38), "r/.git/modules/m/objects/pack/pack-" + strings.Repeat("d", 40) + ".pack"} {
				b.above(mac, p)
				at := b.commit(mac, no, b.signed(mac, b.file(p, "o", none), 0))
				b.commit(gpu, no, b.signed(gpu, contract.Delete(b.at(p), v(at), false), 0))
				b.commit(air, no, b.signed(air, b.file(p, "o", none), 0))
			}
			at := b.commit(mac, no, b.signed(mac, b.file("r/.git/HEAD", "ref: refs/heads/main\n", none), 0))
			b.commit(air, conflict, b.signed(air, b.file("r/.git/HEAD", "ref: refs/heads/x\n", v(at)), 0))
		}},
		{"one conflict stops the whole commit", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			at := b.commit(mac, no, c)
			b.commit(air, conflict, b.signed(air, b.file("b.txt", "two", none), 0), b.signed(air, b.file("a.txt", "two", v(at)), 0),
				b.signed(air, b.file("c.txt", "two", v(at)), 0))
		}},
		{"the same commit twice", func() {
			req := contract.CommitRequest{IdempotencyKey: "hubtest-stories-twice", Changes: []contract.Change{b.signed(mac, b.file("a.txt", "one", none), 0)}}
			if one, two := b.send(mac, no, req), b.send(mac, no, req); one != two {
				t.Errorf("versions %d and %d", one, two)
			}
		}},
		{"the other kind at a path", func() {
			c := b.signed(mac, b.file("a", "one", none), 0)
			at := b.commit(mac, no, c)
			b.commit(air, conflict, b.signed(air, contract.Mkdir(b.at("a"), none, 1), 0))
			b.commit(air, no, b.signed(air, contract.PutSymlink(b.at("a"), v(at), "b", 5), c.Signed.Stamp))
		}},
		{"the hub's own restore", func() {
			c := b.signed(mac, b.file("a.txt", "one", none), 0)
			at := b.commit(mac, no, c)
			req := contract.RestoreRequest{IdempotencyKey: "hubtest-stories-restore", Path: b.at("a.txt"), Seq: at}
			err := mac.Do(http.MethodPost, mac.ns("restore"), req, nil)
			_, err2 := b.st.As(mac.ID, "mac").Restore(t.Context(), b.SpaceID, req)
			b.same("the restore", plain(t, nil, err), plain(t, nil, err2))
			if err == nil {
				t.Error("the hub restored by itself")
			}
		}},
		{"a computer that was taken off", func() {
			c := b.signed(air, b.file("a.txt", "one", none), 0)
			d := b.signed(air, b.file("b.txt", "one", none), 0)
			at := b.commit(air, no, c, d)
			gone := b.signed(air, contract.Delete(b.at("b.txt"), v(at), false), d.Signed.Stamp)
			b.commit(air, no, gone)
			w.Relist(func(l *contract.MachineList) {
				l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == air.ID })
			})
			b.commit(mac, no, b.signed(mac, b.file("a.txt", "two", v(at)), 0))
			b.commit(mac, no, b.signed(mac, b.file("b.txt", "two", none), 0))
		}},
		// The last one: the server does not read any more.
		{"a server without the files", func() {
			c := b.signed(gpu, b.file("a.txt", "one", none), 0)
			at := b.commit(gpu, no, c)
			w.Relist(func(l *contract.MachineList) {
				l.Machines[slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == gpu.ID })].Files = ""
			})
			b.commit(gpu, forbidden, b.signed(gpu, b.file("a.txt", "two", v(at)), c.Signed.Stamp))
			b.look(gpu, at)
			b.commit(mac, no, b.signed(mac, b.file("a.txt", "two", v(at)), 0))
		}},
	}
	b.t, b.dir = t, "begin"
	if at := b.commit(mac, no, b.signed(mac, contract.Mkdir("begin", none, 1), 0)); at != b.st.Head(b.SpaceID) {
		t.Fatalf("the hubs do not begin alike: %d and %d", at, b.st.Head(b.SpaceID))
	}
	for i, s := range stories {
		t.Run(s.name, func(t *testing.T) {
			b.t, b.dir = t, fmt.Sprintf("s%02d", i)
			since := b.st.Head(b.SpaceID)
			b.commit(mac, no, b.signed(mac, contract.Mkdir(b.dir, none, 1), 0))
			s.tell()
			b.look(mac, since)
		})
	}
}
