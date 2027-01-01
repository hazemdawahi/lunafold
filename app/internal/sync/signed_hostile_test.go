package sync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// lies are what a hub that somebody took over says to one device (state.md §18.15). The hub behind it stays honest, so a test can let it
// tell the truth again. The zero value and nil lie about nothing. d.lie() gives a device its own.
type lies struct {
	mu gosync.Mutex
	// say changes what the hub says of the entry of a path, wherever it says it.
	say map[string]func(e *contract.Entry)
	// instead is what the hub shows at a path in the place of what is there: in the index, and it says nothing of it in the feed.
	instead map[string]shown
	// more are items that the next page of the feed has besides, behind its own.
	more []contract.ChangeItem
	// hid: the feed or a listing left out what instead has another word for, so only the next listing brings it.
	hid bool
	// expired: the feed is over, once. empty: the index has nothing at all. asOf: the number that the index and the feed name.
	expired, empty bool
	asOf           *int64
	// answer is what a commit gets in the place of the hub's work; lied false: the hub does its work.
	answer func(req contract.CommitRequest) (res contract.CommitResult, err error, lied bool)
	// piece changes the bytes of a piece.
	piece func(sha string, b []byte) []byte
}

// shown is an entry or a signed delete; the zero value: nothing.
type shown struct {
	entry *contract.Entry
	gone  *contract.SignedGone
}

func (d *device) lie(set func(l *lies)) {
	d.t.Helper()
	d.st.mu.Lock()
	if d.st.lies == nil {
		d.st.lies = &lies{say: map[string]func(*contract.Entry){}, instead: map[string]shown{}}
	}
	l := d.st.lies
	d.st.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	set(l)
}

// truth ends every lie.
func (d *device) truth() {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.lies = nil
}

func (l *lies) entry(e *contract.Entry) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.saying(e)
}

func (l *lies) saying(e *contract.Entry) {
	if say := l.say[e.Path]; say != nil {
		e.Chunks = slices.Clone(e.Chunks)
		if e.Signed != nil {
			s := *e.Signed
			e.Signed = &s
		}
		say(e)
	}
}

func (l *lies) commit(req contract.CommitRequest) (res contract.CommitResult, err error, lied bool) {
	if l == nil {
		return res, nil, false
	}
	l.mu.Lock()
	answer := l.answer
	l.mu.Unlock()
	if answer == nil {
		return res, nil, false
	}
	return answer(req)
}

func (l *lies) changes(page *contract.ChangesPage, since int64) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.expired {
		l.expired = false
		return contract.NewError(contract.CodeFeedExpired, "the feed is over")
	}
	var recs []contract.ChangeRecord
	for _, rec := range page.Changes {
		var items []contract.ChangeItem
		for _, it := range rec.Items {
			if _, other := l.instead[it.Path]; other {
				l.hid = true
				continue
			}
			if it.Entry != nil {
				e := *it.Entry
				l.saying(&e)
				it.Path, it.Entry = e.Path, &e
			}
			items = append(items, it)
		}
		rec.Items = items
		recs = append(recs, rec)
	}
	if n := len(recs); n > 0 && !page.HasMore {
		recs[n-1].Items, l.more = append(recs[n-1].Items, l.more...), nil
	}
	page.Changes = recs
	if l.asOf != nil {
		page.Head = *l.asOf
	}
	return nil
}

func (l *lies) index(page *contract.IndexPage, opts contract.IndexOptions) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.asOf != nil {
		page.AsOfSeq = *l.asOf
	}
	if l.empty {
		page.Entries, page.Gone, page.NextCursor = nil, nil, nil
		return
	}
	other := func(p string) bool { _, ok := l.instead[p]; return ok }
	l.hid = l.hid || opts.Limit != 1 && len(l.instead) > 0
	page.Entries = slices.DeleteFunc(page.Entries, func(e contract.Entry) bool { return other(e.Path) })
	page.Gone = slices.DeleteFunc(page.Gone, func(g contract.SignedGone) bool { return other(g.Path) })
	for i := range page.Entries {
		l.saying(&page.Entries[i])
	}
	if page.NextCursor != nil && opts.Limit != 1 { // with 1 the device asks for one path, which comes before all that begin like it
		return
	}
	for p, s := range l.instead {
		if !strings.HasPrefix(p, opts.Prefix) {
			continue
		}
		if s.entry != nil {
			page.Entries = append(page.Entries, *s.entry)
		}
		if s.gone != nil {
			page.Gone = append(page.Gone, *s.gone)
		}
	}
	slices.SortFunc(page.Entries, func(a, b contract.Entry) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(page.Gone, func(a, b contract.SignedGone) int { return strings.Compare(a.Path, b.Path) })
}

func (l *lies) blob(sha string, body io.ReadCloser) io.ReadCloser {
	if l == nil {
		return body
	}
	l.mu.Lock()
	piece := l.piece
	l.mu.Unlock()
	if piece == nil {
		return body
	}
	defer body.Close()
	b, err := io.ReadAll(body)
	if err != nil {
		return io.NopCloser(iotestErr{err})
	}
	return &verifyingReader{rc: io.NopCloser(bytes.NewReader(piece(sha, b))), h: sha256.New(), want: sha} // as the client of the hub does
}

type iotestErr struct{ err error }

func (r iotestErr) Read([]byte) (int, error) { return 0, r.err }

// tells lets the hub say items to d in its feed, beside an honest file of another computer, which has to arrive whatever they are.
func (d *device) tells(items ...contract.ChangeItem) {
	d.t.Helper()
	d.lie(func(l *lies) { l.more = append(l.more, items...) })
	d.hears()
}

// insists is tells by a hub that says the same when d asks it again for one of those paths.
func (d *device) insists(items ...contract.ChangeItem) {
	d.t.Helper()
	d.lie(func(l *lies) {
		for _, it := range items {
			l.instead[it.Path] = shownIn(it)
		}
	})
	d.tells(items...)
}

// shownIn is what the index shows at the path of it, an item of the feed.
func shownIn(it contract.ChangeItem) (s shown) {
	if it.Entry != nil {
		e := *it.Entry
		e.Path = it.Path
		s.entry = &e
	} else if it.Signed != nil {
		s.gone = &contract.SignedGone{Path: it.Path, Signed: *it.Signed}
	}
	return s
}

// hears brings a new honest file of another computer to d, and has d ask once more for what it did not use.
func (d *device) hears() {
	d.t.Helper()
	p := fmt.Sprintf("honest-%d.txt", d.c.base.Head(testNS))
	d.c.commitAs("dev_other", "Other", d.c.fileChange(p, p, contract.BaseAbsent()))
	d.apply()
	d.mustRead(p, p)
	d.apply()
}

// relists has d list the index as the hub shows it.
func (d *device) relists() {
	d.t.Helper()
	d.lie(func(l *lies) { l.expired = true })
	d.apply()
}

// shows has the hub show s at p from now on, and d list the index.
func (d *device) shows(p string, s shown) {
	d.t.Helper()
	d.lie(func(l *lies) { l.instead[p] = s })
	d.relists()
}

// whyNot is the reason that d noted for a change at p that it did not use.
func (d *device) whyNot(p string) (why reason) {
	d.t.Helper()
	d.inEngine(func(e *engine) {
		notes, err := e.stamps.allNotes()
		if err != nil {
			d.t.Fatal(err)
		}
		why = notes[p].Reason
	})
	return why
}

// knows is what d knows of p for good.
func (d *device) knows(p string) (k known) {
	d.t.Helper()
	d.inEngine(func(e *engine) {
		var err error
		if k, err = e.stamps.at(p); err != nil {
			d.t.Fatal(err)
		}
	})
	return k
}

func (d *device) inEngine(fn func(e *engine)) {
	d.t.Helper()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(d.t), func(context.Context) error { fn(e); return nil }); err != nil {
		d.t.Fatal(err)
	}
}

// wantNot checks why a change at p was not used. The note is over once d has sent its own file again, on top of what the hub showed: that
// says as much.
func (d *device) wantNot(p string, want reason) {
	d.t.Helper()
	got := d.whyNot(p)
	if e, there := d.c.entry(p); got == "" && want != "" && there && e.Signed != nil && e.Signed.By == d.id && d.isAt(p, e) {
		return
	}
	if got != want {
		d.t.Errorf("%s: %s was not used because of %q, want %q", d.name, p, got, want)
	}
}

// isAt says whether the file of d at p is the version e.
func (d *device) isAt(p string, e contract.Entry) bool {
	text, here := d.read(p)
	return here && digestBytes([]byte(text)).ContentID == e.ContentID
}

// itemOf is a change as the feed has it, without that anybody committed it.
func itemOf(ch contract.Change, version int64) contract.ChangeItem {
	if ch.Op == contract.OpDelete {
		return contract.ChangeItem{Path: ch.Path, Op: ch.Op, Signed: ch.Signed}
	}
	e := sentEntry(ch)
	e.Version, e.CRC32, e.Signed, e.CommittedAt, e.DeviceID, e.DeviceName = version, ch.CRC32, ch.Signed, *ch.MtimeMs, "dev_other", "Other"
	if e.Kind != contract.EntryDir {
		etag := contract.ETag(e.ContentID)
		e.Etag = &etag
	}
	return contract.ChangeItem{Path: ch.Path, Op: ch.Op, Entry: &e}
}

// nowAt is what the honest hub has at p.
func (c *cluster) nowAt(p string) shown {
	if e, ok := c.entry(p); ok {
		return shown{entry: &e}
	}
	if g, ok := c.base.Gone(testNS, p); ok {
		return shown{gone: &g}
	}
	return shown{}
}

func (s shown) item(p string) contract.ChangeItem {
	if s.entry != nil {
		op := contract.OpPut
		if s.entry.Kind == contract.EntryDir {
			op = contract.OpMkdir
		}
		return contract.ChangeItem{Path: p, Op: op, Entry: s.entry}
	}
	return contract.ChangeItem{Path: p, Op: contract.OpDelete, Signed: &s.gone.Signed}
}

// keptTexts are the texts in d's kept/files, and how often each is there.
func (d *device) keptTexts() map[string]int {
	d.t.Helper()
	all := map[string]int{}
	var dir string
	d.inEngine(func(e *engine) { dir = e.keptFiles.dir })
	_ = filepath.WalkDir(dir, func(p string, en os.DirEntry, err error) error {
		if err == nil && en.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			all[string(b)]++
		}
		return nil
	})
	return all
}
