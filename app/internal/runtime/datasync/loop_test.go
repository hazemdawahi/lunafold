package datasync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The loop by itself, on every system: the layer, the store, the pipe and the router are stand-ins that a test sets up, and the
// time is a bubble's.

const (
	here    = "dev_01jx0000000000000000000001"
	server  = "dev_01jx0000000000000000000003"
	aSpace  = "spc_01jx0000000000000000000000"
	bSpace  = "spc_01jx0000000000000000000001"
	settle  = contract.DataSettleMs * time.Millisecond
	oneLook = contract.DataLookEveryMs * time.Millisecond
	still   = contract.DataStandstillMs * time.Millisecond
)

// stage is a loop with stand-ins for all that is around it. Its functions may be nil.
type stage struct {
	t    *testing.T
	loop *Loop
	stop func()
	from time.Time

	mu       sync.Mutex
	look     func(ctx context.Context, spaceID string) (Look, error)
	looks    []string // space and second
	hows     []How
	sets     map[string]contract.DataSet
	answered []string
	say      func([]contract.DataChange) ([]contract.DataAnswer, error)
	said     [][]contract.DataChange
	hold     func(contract.DataHold) (contract.DataHoldResult, error)
	holds    []contract.DataHold
	reports  []contract.DataReport
	moved    func(contract.DataMoved) error
	words    []string
	place    func(sets []contract.DataSet) error
	open     []string // the databases that a program has open
	did      []string
	run      func(ctx context.Context, s contract.DataStore, t contract.DataTransfer) error
	runs     []string
	closed   int
	busy     []contract.DataProject
	apart    map[string]bool // paths that are no part of this server's projects
	free     int64
	tidied   int
	served   contract.DataStore
}

func newStage(t *testing.T, kind contract.DeviceKind) *stage {
	s := &stage{t: t, from: time.Now(), sets: map[string]contract.DataSet{}, free: gib100}
	o := Options{Self: here, Spaces: func() []string { return []string{aSpace} }, Hub: stageHub{s}, Layer: stageLayer{s}, Store: stageStore{s},
		Busy:      func() []contract.DataProject { s.mu.Lock(); defer s.mu.Unlock(); return s.busy },
		Elsewhere: func(_, path string) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.apart[path] },
		Told: func(_ string, sets []contract.DataSet) {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, set := range sets {
				if set.Entry != nil {
					s.note(&s.did, "entry %d", *set.Entry)
				} else {
					s.note(&s.did, "told %s", set.Path)
				}
			}
		}}
	if kind == contract.DeviceLaptop {
		o.Pipe = func(machineID string, background bool, store contract.DataStore) (Pipe, error) {
			return stagePipe{s, background, store}, nil
		}
		o.Reach = func() []contract.DataReach { return []contract.DataReach{{DeviceID: server}} }
	} else {
		o.Self = server
	}
	s.loop = New(o)
	return s
}

const gib100 = 100 << 30

func (s *stage) start() {
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { defer close(done); _ = s.loop.Run(ctx) }()
	synctest.Wait()
	s.stop = sync.OnceFunc(func() { cancel(); <-done })
	s.t.Cleanup(s.stop)
	s.served = s.loop.Served()
}

// note adds a line with the second in which it happened.
func (s *stage) note(to *[]string, format string, args ...any) {
	*to = append(*to, fmt.Sprintf("%d ", int(time.Since(s.from).Seconds()))+fmt.Sprintf(format, args...))
}

// after waits and takes the notes since.
func (s *stage) after(d time.Duration, of *[]string) []string {
	time.Sleep(d)
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := *of
	*of = nil
	return out
}

func (s *stage) want(got []string, want ...string) {
	s.t.Helper()
	if !slices.Equal(got, want) {
		s.t.Fatalf("got\n %s\nwant\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
}

type stageLayer struct{ s *stage }

func (l stageLayer) Look(ctx context.Context, spaceID string, how How) (Look, error) {
	l.s.mu.Lock()
	if l.s.note(&l.s.looks, "%s", spaceID[len(spaceID)-1:]); how.Now {
		l.s.looks[len(l.s.looks)-1] += " now"
	}
	l.s.hows = append(l.s.hows, how)
	look := l.s.look
	l.s.mu.Unlock()
	if look == nil {
		return Look{}, nil
	}
	return look(ctx, spaceID)
}

func (l stageLayer) Answer(c contract.DataChange, now contract.DataSet) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.answered = append(l.s.answered, fmt.Sprintf("%s %s v%d", c.Op, c.Path, now.Version))
	return nil
}

func (l stageLayer) Older(c contract.DataChange, now contract.DataSet) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.answered = append(l.s.answered, fmt.Sprintf("older %s v%d", c.Path, now.Version))
	return nil
}

func (l stageLayer) Release(_ context.Context, _, path string, _ int64) (contract.DataStat, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.note(&l.s.did, "release %s", path)
	delete(l.s.sets, path)
	return contract.DataStat{Size: 7}, nil
}

func (l stageLayer) Here(_, path string) (contract.DataSet, bool) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	set, ok := l.s.sets[path]
	return set, ok && set.Version > 0
}

func (l stageLayer) Held() iter.Seq[contract.DataSet] {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	var all []contract.DataSet
	for _, set := range l.s.sets {
		all = append(all, set)
	}
	return slices.Values(all)
}

type stageHub struct{ s *stage }

func (h stageHub) Say(_ context.Context, cs []contract.DataChange) ([]contract.DataAnswer, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	h.s.said = append(h.s.said, slices.Clone(cs))
	if h.s.say != nil {
		return h.s.say(cs)
	}
	out := make([]contract.DataAnswer, len(cs))
	for i, c := range cs {
		set := aSet(c.Path, c.Base+1)
		set.ManifestID = cmp.Or(c.ManifestID, set.ManifestID)
		if c.Op == contract.DataDelete {
			set.DeletedAt = new(int64)
		}
		out[i].Set = &set
	}
	return out, nil
}

func (h stageHub) Hold(_ context.Context, p contract.DataHold) (contract.DataHoldResult, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	h.s.holds = append(h.s.holds, p)
	if h.s.hold != nil {
		return h.s.hold(p)
	}
	return contract.DataHoldResult{}, nil
}

func (h stageHub) Report(_ context.Context, r contract.DataReport) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	h.s.reports = append(h.s.reports, r)
	return nil
}

func (h stageHub) Moved(_ context.Context, m contract.DataMoved) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if h.s.moved != nil {
		if err := h.s.moved(m); err != nil {
			return err
		}
	}
	h.s.note(&h.s.words, "%s %s", m.TransferID, strings.TrimSpace(fmt.Sprintf("%s %s", m.State, m.Code)))
	if m.State == contract.DataMoving {
		h.s.words[len(h.s.words)-1] += fmt.Sprintf("%d pieces, %d bytes, %d left", m.Pieces, m.Bytes, m.Left)
	}
	return nil
}

type stageStore struct{ s *stage }

func (r stageStore) change(what string, sets ...contract.DataSet) error {
	r.s.mu.Lock()
	place := r.s.place
	r.s.mu.Unlock()
	var err error
	if place != nil {
		err = place(sets)
	}
	var paths []string
	for _, set := range sets {
		paths = append(paths, set.Path)
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.note(&r.s.did, "%s", strings.TrimSpace(fmt.Sprintf("%s %s %s", what, strings.Join(paths, " "), contract.CodeOf(err))))
	for _, set := range sets {
		if err == nil && set.DeletedAt == nil {
			r.s.sets[set.Path] = set
		} else if err == nil {
			delete(r.s.sets, set.Path)
		}
	}
	return err
}

func (r stageStore) Place(_ context.Context, sets ...contract.DataSet) error {
	return r.change("place", sets...)
}
func (r stageStore) Move(_ context.Context, set contract.DataSet, from string) error {
	return r.change("move "+from+" to", set)
}
func (r stageStore) Drop(_ context.Context, set contract.DataSet) error { return r.change("drop", set) }
func (r stageStore) Restore(_ context.Context, set contract.DataSet) error {
	return r.change("restore", set)
}
func (r stageStore) GiveUp(_, path string) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.note(&r.s.did, "give up %s", path)
	return nil
}
func (r stageStore) OpenDatabase(_ context.Context, _, path string) (f contract.UnsentFile, waits bool) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return contract.UnsentFile{Path: path, Database: strings.HasSuffix(path, ".db")}, slices.Contains(r.s.open, path)
}
func (r stageStore) Tidy(context.Context) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.tidied++
	return nil
}
func (r stageStore) ReadManifest(_ contract.DataSet, fn func(contract.DataFile) error) error {
	for _, f := range twoFiles {
		if err := fn(f); err != nil {
			return err
		}
	}
	return nil
}
func (r stageStore) Disks(ids []string) ([]contract.DataDisk, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return []contract.DataDisk{{SpaceIDs: ids, Free: r.s.free, Total: 2 * gib100}}, nil
}
func (r stageStore) Source(context.Context, contract.DataTransfer) (contract.DataSource, error) {
	return nil, contract.NewError(contract.CodeNotFound, "not here")
}
func (r stageStore) Sink(context.Context, contract.DataTransfer) (contract.DataSink, error) {
	return &stageSink{}, nil
}

// twoFiles are a version of five pieces: 10 and 5 bytes, and three of a big file.
var twoFiles = []contract.DataFile{
	{Path: "a", Size: 15, Pieces: []contract.Chunk{{Size: 10}, {Size: 5}}},
	{Path: "b", Size: 300, Pieces: []contract.Chunk{{Size: 100}, {Size: 100}, {Size: 100}}},
}

// stageSink has the first piece already and wants the others, two at a time.
type stageSink struct{ at int64 }

func (k *stageSink) NeedsManifest() bool                           { return false }
func (k *stageSink) TakeManifest(context.Context, io.Reader) error { return nil }
func (k *stageSink) Next(context.Context) (int64, []contract.Chunk, error) {
	k.at++
	switch k.at {
	case 1:
		return 1, []contract.Chunk{{Size: 5}, {Size: 100}}, nil
	case 2:
		return 3, []contract.Chunk{{Size: 100}, {Size: 100}}, nil
	}
	return 0, nil, nil
}
func (k *stageSink) Take(context.Context, []byte) error { return nil }
func (k *stageSink) Finish(context.Context) error       { return nil }
func (k *stageSink) Close() error                       { return nil }

type stagePipe struct {
	s          *stage
	background bool
	store      contract.DataStore
}

func (p stagePipe) Run(ctx context.Context, t contract.DataTransfer) error {
	p.s.mu.Lock()
	p.s.note(&p.s.runs, "%s background %v", t.TransferID, p.background)
	run := p.s.run
	p.s.mu.Unlock()
	if run != nil {
		return run(ctx, p.store, t)
	}
	return bring(ctx, p.store, t)
}

func (p stagePipe) Close() error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	p.s.closed++
	return nil
}

// bring does what a receiver's end of the pipe does.
func bring(ctx context.Context, store contract.DataStore, t contract.DataTransfer) error {
	k, err := store.Sink(ctx, t)
	if err != nil {
		return err
	}
	defer k.Close()
	for {
		_, pieces, err := k.Next(ctx)
		if err != nil {
			return err
		}
		if len(pieces) == 0 {
			return k.Finish(ctx)
		}
		for _, p := range pieces {
			if err := k.Take(ctx, make([]byte, p.Size)); err != nil {
				return err
			}
		}
	}
}

func aSet(path string, version int64) contract.DataSet {
	return contract.DataSet{SpaceID: aSpace, Path: path, Kind: contract.DataFileSet, Version: version, ManifestID: contract.SHA256Hex([]byte(path)),
		Size: 315, Files: 1, Origin: here, Home: here, ChangedAt: 1, GoneIn: version}
}

func aPut(path string, base int64) contract.DataChange {
	return putOf(aSet(path, 0), base, time.Time{})
}

// order lets the router order a transfer to this device (or, with give, from it).
func (s *stage) order(id, path string, version int64, change ...func(*contract.DataTransferOrder)) contract.DataTransferResult {
	s.t.Helper()
	o := contract.DataTransferOrder{Transfer: contract.DataTransfer{TransferID: id, Set: aSet(path, version), From: server, To: here}, Background: true}
	for _, c := range change {
		c(&o)
	}
	r, err := s.loop.OnTransfer(context.Background(), o)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

func give(o *contract.DataTransferOrder) {
	o.Transfer.From, o.Transfer.To = o.Transfer.To, o.Transfer.From
}

func bubble(t *testing.T, name string, kind contract.DeviceKind, fn func(t *testing.T, s *stage)) {
	t.Run(name, func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) { fn(t, newStage(t, kind)) })
	})
}

func TestLooks(t *testing.T) {
	bubble(t, "when", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.start()
		s.want(s.after(time.Second, &s.looks), "0 0")
		s.loop.Changed(aSpace, nil)
		time.Sleep(time.Minute)
		s.loop.Changed(aSpace, nil) // a second one does not put it off
		s.want(s.after(2*time.Minute, &s.looks), "121 0")
		s.loop.Scanned(aSpace)
		s.want(s.after(time.Second, &s.looks), "181 0")
		s.want(s.after(oneLook, &s.looks), "3781 0")
		if s.tidied != 4 {
			t.Errorf("%d clean-ups", s.tidied)
		}
	})
	bubble(t, "what is not settled", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		waiting := 2
		s.look = func(context.Context, string) (Look, error) { waiting--; return Look{Waiting: max(waiting, 0)}, nil }
		s.start()
		s.want(s.after(oneLook/2, &s.looks), "0 0", "120 0")
	})
	bubble(t, "a database that a program has open", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		looks := 0
		s.look = func(context.Context, string) (Look, error) {
			looks++
			return Look{Open: looks < 3, Again: []string{"data/app.db"}}, nil
		}
		s.start()
		s.want(s.after(oneLook/2, &s.looks), "0 0", "120 0", "240 0")
	})
	bubble(t, "only where something changed", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		var says atomic.Pointer[Look] // nil: the look fails
		says.Store(&Look{})
		s.look = func(context.Context, string) (Look, error) {
			if l := says.Load(); l != nil {
				return *l, nil
			}
			return Look{}, errors.New("no disk")
		}
		at := func(d time.Duration, want ...string) {
			t.Helper()
			s.after(d, &s.looks)
			var got []string
			s.mu.Lock()
			for _, how := range s.hows {
				got = append(got, strings.Join(how.Paths, " "))
			}
			s.hows = nil
			s.mu.Unlock()
			s.want(got, want...)
		}
		s.start()
		at(time.Second, "") // everywhere
		s.loop.Changed(aSpace, []string{"data/b", "data/a"})
		s.loop.Changed(aSpace, []string{"data/a"})
		says.Store(&Look{Again: []string{"data/slow"}, Waiting: 1})
		at(3*time.Minute, "data/a data/b")
		says.Store(&Look{Again: []string{"data/slow"}})
		at(2*time.Minute, "data/slow")
		s.loop.Changed(aSpace, []string{"c"})
		says.Store(nil)
		at(130*time.Second, "c data/slow")
		s.loop.Changed(aSpace, []string{"d"})
		says.Store(&Look{})
		at(time.Minute, "c d data/slow") // the one that failed comes again
		s.loop.Changed(aSpace, []string{"e"})
		s.loop.Changed(aSpace, nil) // events were lost
		at(2*time.Minute, "")
		at(oneLook, "")
		many := make([]string, contract.DataBatchPieces+1)
		for i := range many {
			many[i] = fmt.Sprint("data/", i)
		}
		s.loop.Changed(aSpace, many)
		at(2*time.Minute, "")
	})
	bubble(t, "when the youngest file has rested", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		last := time.Now().Add(121 * time.Second)
		s.look = func(context.Context, string) (Look, error) {
			if time.Now().Before(last.Add(settle)) {
				return Look{Waiting: 1, Next: last.Add(settle)}, nil
			}
			return Look{Waiting: 1, Next: last}, nil // one that a program has open
		}
		s.start()
		s.want(s.after(settle+time.Second, &s.looks), "0 0", "120 0")
		s.want(s.after(5*time.Minute, &s.looks), "240 0", "241 0", "361 0")
	})
	bubble(t, "a folder that is away", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.look = func(context.Context, string) (Look, error) { return Look{}, errors.New("no disk") }
		s.start()
		s.want(s.after(10*time.Minute, &s.looks), "0 0", "60 0", "180 0", "420 0")
	})
	bubble(t, "one at a time, and none while it sleeps", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.loop.o.Spaces = func() []string { return []string{aSpace, bSpace} }
		running := 0
		s.look = func(ctx context.Context, _ string) (Look, error) {
			if running++; running > 1 {
				t.Error("two at once")
			}
			defer func() { running-- }()
			select {
			case <-time.After(100 * time.Second):
				return Look{}, nil
			case <-ctx.Done():
				return Look{}, ctx.Err()
			}
		}
		s.start()
		time.Sleep(150 * time.Second)
		s.loop.Sleeping()
		s.want(s.after(time.Hour, &s.looks), "0 0", "100 1")
		s.loop.Woke()
		s.want(s.after(200*time.Second, &s.looks), "3750 1", "3850 0")
	})
	bubble(t, "what it hands on", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		var got []string
		s.loop.o.Needed = func(_ string, paths []string) { got = append(got, "needed "+strings.Join(paths, " ")) }
		s.loop.o.Ordinary = func(_ string, paths []string) { got = append(got, "ordinary "+strings.Join(paths, " ")) }
		s.look = func(context.Context, string) (Look, error) {
			return Look{Needed: []string{"a"}, Ordinary: []string{"b", "c"}}, nil
		}
		s.start()
		s.want(s.after(time.Second, &got), "needed a", "ordinary b c")
	})
}

func TestWhatItSays(t *testing.T) {
	once := func(cs ...contract.DataChange) func(context.Context, string) (Look, error) {
		return func(context.Context, string) (Look, error) {
			l := Look{Changes: cs}
			cs = nil
			return l, nil
		}
	}
	bubble(t, "in batches, once there is a router, and until it answers", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		var all []contract.DataChange
		for i := range 250 {
			all = append(all, aPut(fmt.Sprintf("data/%03d", i), 0))
		}
		s.look = once(all...)
		s.start()
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(s.said) != 0 {
			t.Fatal("it speaks to nobody")
		}
		lost := 0
		s.say = func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			if lost++; lost == 2 {
				return nil, errors.New("the answer is lost")
			}
			out := make([]contract.DataAnswer, len(cs))
			for i, c := range cs {
				set := aSet(c.Path, 1)
				out[i].Set = &set
			}
			return out, nil
		}
		s.loop.Connected()
		time.Sleep(59 * time.Second)
		synctest.Wait()
		s.mu.Lock()
		if len(s.said) != 2 {
			t.Errorf("%d batches before the wait is over", len(s.said))
		}
		s.mu.Unlock()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		sizes := []int{}
		for _, b := range s.said {
			sizes = append(sizes, len(b))
		}
		if !slices.Equal(sizes, []int{100, 100, 100, 50}) || s.said[2][0].Path != "data/100" || len(s.answered) != 250 {
			t.Errorf("batches %v, the third from %s, %d answers", sizes, s.said[2][0].Path, len(s.answered))
		}
	})
	bubble(t, "again at once with a new connection", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.look = func(context.Context, string) (Look, error) { // as the layer: until it is answered
			return Look{Changes: []contract.DataChange{aPut("data/a", 0)}}, nil
		}
		away := true
		s.say = func([]contract.DataChange) ([]contract.DataAnswer, error) {
			set := aSet("data/a", 1)
			if away {
				return nil, errors.New("away")
			}
			return []contract.DataAnswer{{Set: &set}}, nil
		}
		s.start()
		s.loop.Connected()
		time.Sleep(time.Second)
		s.loop.Disconnected()
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if len(s.said) != 1 {
			t.Fatalf("said %d times", len(s.said))
		}
		s.mu.Lock()
		away = false
		s.mu.Unlock()
		s.loop.Connected()
		s.want(s.after(time.Second, &s.answered), "put data/a v1")
	})
	answer := func(a contract.DataAnswer) func([]contract.DataChange) ([]contract.DataAnswer, error) {
		return func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			return slices.Repeat([]contract.DataAnswer{a}, len(cs)), nil
		}
	}
	refused := func(code contract.ErrorCode) contract.DataAnswer {
		set := aSet("data/a", 7)
		return contract.DataAnswer{Set: &set, Error: &contract.DataAnswerError{Code: code}}
	}
	// rounds lets each look find these changes, and counts the looks of the first minute.
	rounds := func(t *testing.T, s *stage, cs ...contract.DataChange) {
		looks := 0
		s.look = func(ctx context.Context, _ string) (Look, error) {
			if looks++; looks > 50 { // or the test never ends
				<-ctx.Done()
			}
			return Look{Changes: cs}, ctx.Err()
		}
		s.start()
		s.loop.Connected()
		time.Sleep(time.Minute)
		synctest.Wait()
		if looks < 2 || looks > 5 {
			t.Errorf("%d looks one after another", looks)
		}
	}
	for _, c := range []struct {
		name     string
		answer   contract.DataAnswer
		answered []string
		said     int // in the first half hour, with a look every ten minutes that finds the change again
		did      []string
	}{
		{name: "held", answer: contract.DataAnswer{Held: "one"}, said: 3},
		{name: "no room at the router", answer: refused(contract.CodePlatformQuotaExceeded), said: 3},
		{name: "a record that nobody can act on", answer: refused(contract.CodeInvalidPath), said: 3},
	} {
		bubble(t, c.name, contract.DeviceLaptop, func(t *testing.T, s *stage) {
			s.look = func(context.Context, string) (Look, error) {
				return Look{Changes: []contract.DataChange{aPut("data/a", 1)}}, nil
			}
			s.say = answer(c.answer)
			s.start()
			s.loop.Connected()
			for range 2 {
				time.Sleep(10 * time.Minute)
				s.loop.Scanned(aSpace)
			}
			s.want(s.after(time.Minute, &s.answered), c.answered...)
			if len(s.said) != c.said {
				t.Errorf("said %d times, want %d", len(s.said), c.said)
			}
		})
	}
	bubble(t, "the owner said no", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.look = once(contract.DataChange{SpaceID: aSpace, Path: "data/a", Kind: contract.DataFileSet, Op: contract.DataDelete, Base: 7})
		a := refused("")
		a.Error, a.Rejected = nil, true
		s.say = answer(a)
		s.start()
		s.loop.Connected()
		s.want(s.after(time.Second, &s.did), "0 restore data/a")
		s.want(s.after(0, &s.answered), "delete data/a v7")
		s.want(s.after(0, &s.looks), "0 0", "0 0") // the next one says that it is back
	})
	bubble(t, "the owner said no, and the version before is not in the trash", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		a := refused("")
		a.Error, a.Rejected = nil, true
		s.say = answer(a)
		s.place = func([]contract.DataSet) error { return contract.NewError(contract.CodeNotFound, "") }
		rounds(t, s, aPut("data/a", 7))
	})
	bubble(t, "a conflict is said again until the version is here", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.sets["data/a"] = aSet("data/a", 6)
		s.look = func(context.Context, string) (Look, error) { // as the layer: until the version is here
			if h, _ := (stageLayer{s}).Here("", "data/a"); h.Version != 6 {
				return Look{}, nil
			}
			return Look{Changes: []contract.DataChange{aPut("data/a", 6)}}, nil
		}
		s.say = answer(refused(contract.CodeConflict))
		s.start()
		s.loop.Connected()
		time.Sleep(time.Second)
		synctest.Wait()
		if n := len(s.said); n < 2 || n > 5 {
			t.Fatalf("said %d times at once", n)
		}
		s.said = nil
		s.order("one", "data/a", 7)
		time.Sleep(oneLook)
		synctest.Wait()
		if len(s.said) != 0 {
			t.Errorf("said %d times after the version came", len(s.said))
		}
	})
	for _, at := range []string{"first", "last"} {
		bubble(t, "a conflict that stays "+at+" among more changes than go at once", contract.DeviceLaptop, func(t *testing.T, s *stage) {
			changes := []contract.DataChange{aPut("data/a", 6)}
			for i := range contract.DataSayMax {
				changes = append(changes, aPut(fmt.Sprintf("data/held%d", i), 0))
			}
			if at == "last" {
				slices.Reverse(changes)
			}
			s.say = func(cs []contract.DataChange) (out []contract.DataAnswer, _ error) {
				for _, c := range cs {
					if c.Path == "data/a" {
						out = append(out, refused(contract.CodeConflict))
					} else {
						out = append(out, contract.DataAnswer{Held: "one"})
					}
				}
				return out, nil
			}
			rounds(t, s, changes...)
		})
	}
	bubble(t, "another data set is at the new path of a move", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		m := aPut("data/b", 3)
		m.Op, m.From = contract.DataMove, "data/a"
		s.look = once(m)
		s.say = func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			if cs[0].Op == contract.DataDelete {
				if cs[0].Path != "data/a" || cs[0].Base != 3 {
					t.Errorf("it says %+v", cs[0])
				}
				if len(s.answered) != 0 {
					t.Error("the layer forgot the move before the router heard of the old path")
				}
				return []contract.DataAnswer{{}}, nil
			}
			return answer(refused(contract.CodeConflict))(cs)
		}
		s.start()
		s.loop.Connected()
		s.want(s.after(time.Second, &s.answered), "move data/b v7")
		if len(s.said) != 2 {
			t.Errorf("it says %+v", s.said)
		}
	})
	bubble(t, "a move whose old path has the version again", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		m := aPut("data/b", 3)
		m.Op, m.From = contract.DataMove, "data/a"
		s.look = once(m)
		s.sets["data/a"] = aSet("data/a", 3)
		s.start()
		s.loop.Connected()
		s.want(s.after(time.Second, &s.answered), "move data/b v0", "put data/b v1")
		if len(s.said) != 1 || s.said[0][0].Op != contract.DataPut || s.said[0][0].Base != 0 || s.said[0][0].From != "" {
			t.Errorf("it says %+v", s.said)
		}
	})
	bubble(t, "a big file of an input folder waits for the small ones beside it", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		big, result := aPut("data/a", 0), aPut("runs/a", 0)
		pack := aPut("data", 0)
		pack.Kind = contract.DataPack
		looks := 0
		s.look = func(context.Context, string) (Look, error) {
			switch looks++; looks {
			case 1:
				return Look{Changes: []contract.DataChange{big, result}, Waiting: 1}, nil
			case 2:
				return Look{Changes: []contract.DataChange{pack, big}}, nil
			case 3: // one that never settles
				return Look{Changes: []contract.DataChange{big}, Waiting: 1}, nil
			case 4:
				return Look{Changes: []contract.DataChange{big}, Waiting: 1}, nil
			}
			return Look{}, nil
		}
		s.start()
		s.loop.Connected()
		s.want(s.after(time.Second, &s.answered), "put runs/a v1")
		s.want(s.after(oneLook, &s.answered), "put data v1", "put data/a v1")
		s.loop.Scanned(aSpace)
		s.want(s.after(time.Second, &s.answered))
		s.want(s.after(oneLook, &s.answered), "put data/a v1")
	})
	bubble(t, "the router lost the record of a move", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		m := aPut("data/b", 3)
		m.Op, m.From = contract.DataMove, "data/a"
		s.look = once(m)
		s.say = func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			if cs[0].Op == contract.DataMove {
				return []contract.DataAnswer{{Error: &contract.DataAnswerError{Code: contract.CodeNotFound}}}, nil
			}
			if cs[0].Base != 0 || cs[0].From != "" {
				t.Errorf("it says %+v", cs[0])
			}
			set := aSet("data/b", 1)
			return []contract.DataAnswer{{Set: &set}}, nil
		}
		s.start()
		s.loop.Connected()
		s.want(s.after(time.Second, &s.answered), "move data/b v0", "put data/b v1")
	})
	bubble(t, "a change of a copy that a delete took away", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.look = once(aPut("data/a", 1), aPut("data/b", 1)) // changed here since version 1, and gone from the disk by now
		s.start()
		time.Sleep(time.Second)
		synctest.Wait()
		gone := aSet("data/a", 2)
		gone.DeletedAt = new(int64)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: gone}}})
		time.Sleep(time.Second)
		s.loop.Connected()
		s.want(s.after(time.Second, &s.answered), "put data/b v2")
	})
	bubble(t, "a change that a placed version overtook", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.look = once(aPut("data/a", 1))
		s.start()
		time.Sleep(time.Second)
		synctest.Wait()
		s.sets["data/a"] = aSet("data/a", 2)
		s.loop.Connected()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(s.said) != 0 {
			t.Errorf("it says %+v", s.said)
		}
	})
}

func TestAConnection(t *testing.T) {
	bubble(t, "what it holds", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		var held []contract.DataHeldVersion
		for i := range 230 {
			p := fmt.Sprintf("data/%03d", i)
			s.sets[p] = aSet(p, int64(i+1))
			held = append(held, contract.DataHeldVersion{Path: p, Version: int64(i + 1), ManifestID: s.sets[p].ManifestID})
		}
		s.sets["data/new"] = aSet("data/new", 0) // nobody heard of it yet
		s.hold = func(h contract.DataHold) (contract.DataHoldResult, error) {
			r := contract.DataHoldResult{More: !h.Last}
			if h.After == "data/099" {
				r.Unknown = []string{"data/150"}
			}
			return r, nil
		}
		s.start()
		s.loop.Connected()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(s.reports) == 0 || len(s.holds) != 4 {
			t.Fatalf("%d reports, %d messages", len(s.reports), len(s.holds))
		}
		for i, h := range s.holds {
			if h.Count != 230 || h.Digest != contract.DataHoldDigest(held) || h.Last != (i == 3) {
				t.Errorf("message %d: count %d, last %v", i, h.Count, h.Last)
			}
		}
		if s.holds[0].Held != nil || s.holds[1].After != "" || s.holds[2].After != "data/099" || !slices.Equal(s.holds[3].Held, held[200:]) {
			t.Error("the pages are not in order")
		}
		if len(s.said) != 1 || len(s.said[0]) != 1 || s.said[0][0].Path != "data/150" || s.said[0][0].Base != 151 || s.said[0][0].Op != contract.DataPut {
			t.Errorf("it says %+v", s.said)
		}
	})
	// It says a copy again while a newer version takes its place: first the one, then the other. Else the answer to the old copy
	// and the version that was placed meanwhile are taken for one, and this device keeps another file than all the others.
	wants := func(s *stage) {
		s.sets["data/a"] = aSet("data/a", 1)
		s.hold = func(h contract.DataHold) (r contract.DataHoldResult, _ error) {
			if r.More = h.Held == nil && len(s.holds) == 1; h.Last {
				r.Unknown = []string{"data/a"}
			}
			return r, nil
		}
	}
	bubble(t, "a copy that it says again keeps its place until the answer", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		wants(s)
		s.place = func([]contract.DataSet) error {
			if time.Since(s.from) < time.Second {
				return contract.NewError(contract.CodeLocked, "") // so it is tried again after a minute
			}
			return nil
		}
		s.say = func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			s.mu.Unlock()
			time.Sleep(5 * time.Second)
			s.mu.Lock()
			set := aSet("data/a", 3)
			return []contract.DataAnswer{{Set: &set}}, nil
		}
		s.start()
		s.order("one", "data/a", 2)
		s.after(58*time.Second, &s.words)
		s.loop.Connected()
		s.want(s.after(time.Minute, &s.did), "0 place data/a locked", "63 place data/a")
		if len(s.said) != 1 || s.said[0][0].Base != 1 {
			t.Errorf("it says %+v", s.said)
		}
	})
	bubble(t, "a copy that is being replaced when it should say it again", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		for _, err := range []error{nil, contract.NewError(contract.CodeLocked, "")} {
			wants(s)
			s.said, s.holds = nil, nil
			s.place = func([]contract.DataSet) error { time.Sleep(5 * time.Second); return err }
			if s.stop == nil {
				s.start()
			}
			s.order("one", "data/a", 2)
			s.after(time.Second, &s.did)
			s.loop.Connected()
			if s.after(time.Second, &s.did); len(s.said) != 0 {
				t.Errorf("%v: it says %+v while the next one takes its place", err, s.said)
			}
			s.after(20*time.Second, &s.did)
			// The router hears what is here once that is over, whatever came of it.
			if n := len(s.holds); n < 3 || n > 4 {
				t.Errorf("%v: it says %d times what it holds", err, n)
			}
			s.loop.Disconnected()
		}
	})
	bubble(t, "nothing to compare", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.hold = func(h contract.DataHold) (contract.DataHoldResult, error) {
			return contract.DataHoldResult{More: true}, nil
		}
		s.start()
		s.loop.Connected()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(s.holds) != 2 || s.holds[1].Held == nil || !s.holds[1].Last {
			t.Errorf("%+v", s.holds)
		}
	})
	bubble(t, "the report", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			<-ctx.Done()
			return ctx.Err()
		}
		s.start()
		s.loop.Connected()
		count := func(d time.Duration) (int, contract.DataReport) {
			time.Sleep(d)
			synctest.Wait()
			s.mu.Lock()
			defer s.mu.Unlock()
			n, last := len(s.reports), contract.DataReport{}
			if n > 0 {
				last = s.reports[n-1]
			}
			s.reports = nil
			return n, last
		}
		if n, r := count(time.Second); n != 1 || r.Disks == nil || r.Reach == nil || r.Busy == nil || r.Transfers == nil {
			t.Fatalf("%d, %+v", n, r)
		}
		if n, _ := count(oneLook); n != 0 {
			t.Errorf("%d reports about nothing", n)
		}
		s.order("one", "data/a", 1)
		if n, r := count(time.Second); n != 1 || !slices.Equal(r.Transfers, []string{"one"}) {
			t.Errorf("%d, %+v", n, r)
		}
		s.loop.OnCancel("one")
		if n, r := count(time.Second); n != 1 || len(r.Transfers) != 0 {
			t.Errorf("%d, %+v", n, r)
		}
		s.mu.Lock()
		s.busy = []contract.DataProject{{SpaceID: aSpace, Root: "p"}}
		s.mu.Unlock()
		if n, r := count(time.Minute); n != 1 || len(r.Busy) != 1 {
			t.Errorf("%d, %+v", n, r)
		}
		room := func(more int64) (int, contract.DataReport) {
			s.mu.Lock()
			s.free += more
			s.mu.Unlock()
			s.loop.Scanned(aSpace) // after a look the disk is asked again
			return count(time.Minute)
		}
		if n, _ := room(-contract.DataBatchBytes); n != 0 {
			t.Errorf("%d reports about less room, for which nothing waits", n)
		}
		if n, r := room(2 * contract.DataBatchBytes); n != 1 || r.Disks[0].Free != gib100+contract.DataBatchBytes {
			t.Errorf("%d, %+v", n, r)
		}
	})
	// A job that writes all day is no reason to report all day: the router hears how much room is left once in dataLookEveryMs,
	// and at once when a transfer found too little.
	bubble(t, "a disk that fills", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.loop.o.Free = func() int64 { s.mu.Lock(); defer s.mu.Unlock(); return s.free }
		s.place = func([]contract.DataSet) error { return contract.NewError(contract.CodeInsufficientStorage, "") }
		s.start()
		s.loop.Connected()
		fill := func(d time.Duration) (free []int64) {
			for range d / (10 * time.Second) {
				s.mu.Lock()
				s.free -= 100e6
				s.mu.Unlock()
				s.after(10*time.Second, &s.runs)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, r := range s.reports {
				free = append(free, r.Disks[0].Free)
			}
			s.reports = nil
			return free
		}
		fill(time.Minute)
		if said := fill(5 * time.Hour); len(said) < 4 || len(said) > 6 || !slices.IsSortedFunc(said, func(a, b int64) int { return cmp.Compare(b, a) }) {
			t.Errorf("in five hours it said %d", said)
		}
		s.mu.Lock()
		left := s.free
		s.mu.Unlock()
		s.order("one", "data/a", 1)
		s.after(time.Second, &s.did)
		s.mu.Lock()
		defer s.mu.Unlock()
		if n := len(s.reports); n == 0 || s.reports[n-1].Disks[0].Free != left {
			t.Errorf("after a transfer that found no room it said %+v, and %d is free", s.reports, left)
		}
	})
	bubble(t, "somebody else makes room on the disk", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		more := func(n int64) { s.mu.Lock(); defer s.mu.Unlock(); s.free += n }
		said := func(d time.Duration) (free []int64) {
			time.Sleep(d)
			synctest.Wait()
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, r := range s.reports {
				free = append(free, r.Disks[0].Free)
			}
			s.reports = nil
			return free
		}
		want := func(got []int64, want ...int64) {
			t.Helper()
			if !slices.Equal(got, want) {
				t.Fatalf("it said %d free, want %d", got, want)
			}
		}
		const batch = contract.DataBatchBytes
		asks, last := true, int64(0)
		s.loop.o.Free = func() int64 {
			s.mu.Lock()
			defer s.mu.Unlock()
			if asks {
				last = s.free
			}
			return last
		}
		s.start()
		s.loop.Connected()
		want(said(time.Minute), gib100)
		more(batch - 1)
		want(said(5 * time.Minute))
		more(1)
		want(said(time.Minute), gib100+batch)
		more(-batch)
		want(said(5 * time.Minute)) // nothing waits for less room
		want(said(time.Hour), gib100)

		s.mu.Lock()
		asks = false // as without Free
		s.mu.Unlock()
		more(batch)
		want(said(5 * time.Minute))
		s.loop.Disconnected()
		s.loop.Connected()
		want(said(time.Second), gib100+batch)
		more(batch)
		s.loop.Woke()
		want(said(time.Minute), gib100+2*batch)
	})
	bubble(t, "on another network", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		costly := false
		s.loop.o.Costly = func() bool { s.mu.Lock(); defer s.mu.Unlock(); return costly }
		s.start()
		s.loop.Connected()
		first := func(change func()) bool {
			time.Sleep(time.Second) // the loop looked at the facts a moment ago
			s.mu.Lock()
			costly, s.reports = !costly, nil
			s.mu.Unlock()
			change()
			time.Sleep(time.Second)
			synctest.Wait()
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.reports) == 1 && s.reports[0].Costly == costly
		}
		time.Sleep(time.Second)
		for range 2 {
			if !first(func() { s.loop.Disconnected(); s.loop.Connected() }) || !first(s.loop.Woke) {
				t.Fatalf("the first word is about the network before: %+v", s.reports)
			}
		}
	})
}

func TestATransferToThisDevice(t *testing.T) {
	for kind, unknown := range map[contract.DeviceKind]contract.ErrorCode{contract.DeviceLaptop: contract.CodeUnavailable, contract.DeviceMachine: ""} {
		bubble(t, "a side that nobody knows, on a "+string(kind), kind, func(t *testing.T, s *stage) {
			s.start()
			self := s.loop.o.Self
			for id, want := range map[string]contract.ErrorCode{"../../dev/site": contract.CodeInvalidRequest, "dev_": contract.CodeInvalidRequest,
				server + "/..": contract.CodeInvalidRequest, "dev_01jx0000000000000000000009": unknown} {
				for _, sides := range [][2]string{{id, self}, {self, id}} {
					tr := contract.DataTransfer{TransferID: "x" + sides[0], Set: aSet("data/a", 1), From: sides[0], To: sides[1]}
					if _, err := s.loop.OnTransfer(context.Background(), contract.DataTransferOrder{Transfer: tr}); contract.CodeOf(err) != want {
						t.Errorf("%q to %q: %v, want %q", sides[0], sides[1], err, want)
					}
				}
			}
			if n := len(s.after(time.Minute, &s.runs)); n != 0 {
				t.Errorf("%d runs", n)
			}
		})
	}
	bubble(t, "nobody wants it any more", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, store contract.DataStore, tr contract.DataTransfer) error {
			k, err := store.Sink(ctx, tr)
			if err != nil {
				return err
			}
			defer k.Close()
			time.Sleep(time.Second)
			_, _, _ = k.Next(ctx)
			for _, size := range []int{5, 100} {
				time.Sleep(20 * time.Second)
				_ = k.Take(ctx, make([]byte, size))
			}
			<-ctx.Done()
			return ctx.Err()
		}
		var last []contract.DataMoved
		s.moved = func(m contract.DataMoved) error {
			if m.State == contract.DataFailed {
				last = append(last, m)
			}
			return nil
		}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1)
		time.Sleep(45 * time.Second)
		s.loop.OnCancel("one")
		if _, ok := s.loop.Lookup("one"); ok {
			t.Error("it can still be carried")
		}
		// The router counts what left the server, so it hears of the 100 bytes that came since the last word. Once.
		s.want(s.after(time.Hour, &s.words), "0 one moving0 pieces, 0 bytes, 315 left", "30 one moving1 pieces, 5 bytes, 300 left", "45 one failed unavailable")
		if len(last) != 1 || last[0].Pieces != 2 || last[0].Bytes != 105 || last[0].Left != 200 {
			t.Errorf("%+v", last)
		}
		s.order("two", "data/b", 1)
		time.Sleep(time.Second)
		s.loop.OnCancel("two")
		s.want(s.after(time.Hour, &s.words), "3645 two moving0 pieces, 0 bytes, 315 left")
		if len(s.loop.moves) != 0 {
			t.Errorf("%d transfers", len(s.loop.moves))
		}
	})
	bubble(t, "the words", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, store contract.DataStore, tr contract.DataTransfer) error {
			k, err := store.Sink(ctx, tr)
			if err != nil {
				return err
			}
			defer k.Close()
			time.Sleep(70 * time.Second) // it reads its own disk
			for range 2 {
				_, _, _ = k.Next(ctx)
			}
			_ = k.Take(ctx, make([]byte, 5))
			time.Sleep(25 * time.Second)
			for range 3 {
				_ = k.Take(ctx, make([]byte, 100))
			}
			_, _, _ = k.Next(ctx)
			return k.Finish(ctx)
		}
		s.place = func([]contract.DataSet) error { time.Sleep(time.Second); return nil }
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1)
		s.want(s.after(2*time.Minute, &s.words), "0 one moving0 pieces, 0 bytes, 315 left", "30 one moving0 pieces, 0 bytes, 315 left",
			"60 one moving0 pieces, 0 bytes, 315 left", "90 one moving1 pieces, 5 bytes, 300 left", "95 one whole", "96 one placed")
		s.want(s.after(0, &s.did), "96 place data/a")
		if _, ok := s.loop.Lookup("one"); ok {
			t.Error("it is still known")
		}
	})
	bubble(t, "a folder at once", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.start()
		s.loop.Connected()
		folder := func(id string, n int64) func(*contract.DataTransferOrder) {
			return func(o *contract.DataTransferOrder) {
				o.Together = &contract.DataTogether{ID: id, Path: "data", Count: n}
			}
		}
		s.order("1", "data/a", 1, folder("x", 3))
		s.order("2", "data/b", 1, folder("x", 3))
		s.want(s.after(time.Hour, &s.did))
		if c := s.loop.Coming(aSpace, ""); len(c) != 1 || c[0] != (Coming{Path: "data", Size: 630}) {
			t.Errorf("%+v", c)
		}
		// One changed meanwhile, so the folder is another one. What is whole does not come twice.
		if !s.order("3", "data/a", 1, folder("y", 2)).Whole {
			t.Error("it asks for bytes that it has")
		}
		s.loop.OnCancel("2")
		if !s.order("4", "data/b", 1, folder("y", 2)).Whole {
			t.Error("it asks for bytes that it has")
		}
		s.want(s.after(time.Second, &s.did), "3600 place data/a data/b")
		if len(s.runs) != 2 {
			t.Errorf("%q", s.runs)
		}
	})
	bubble(t, "in use", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		locked := true
		s.place = func([]contract.DataSet) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if locked {
				return contract.NewError(contract.CodeLocked, "")
			}
			return nil
		}
		s.busy = []contract.DataProject{{SpaceID: aSpace}}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1)
		s.want(s.after(8*time.Minute, &s.did), "0 place data/a locked", "60 place data/a locked", "180 place data/a locked", "420 place data/a locked")
		s.mu.Lock()
		locked, s.busy = false, nil
		s.mu.Unlock()
		s.want(s.after(time.Minute, &s.did), "510 place data/a") // the program ended, as the next look at the facts shows
		s.mu.Lock()
		defer s.mu.Unlock()
		if n := len(s.words); !strings.HasSuffix(s.words[n-1], "placed") || !strings.HasSuffix(s.words[n-2], "later locked") {
			t.Errorf("%q", s.words)
		}
	})
	// A command does not wait for the program that has a database open, and for everything else that is in use it does.
	bubble(t, "databases in use", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.place = func(sets []contract.DataSet) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if p := sets[0].Path; slices.Contains(s.open, p) || p == "p/film.mp4" {
				return contract.NewError(contract.CodeLocked, "")
			}
			return nil
		}
		is := func(want string, others bool) {
			t.Helper()
			dbs, more := s.loop.databasesInUse(t.Context(), aSpace, "p")
			var names []string
			for _, f := range dbs {
				names = append(names, f.Path)
			}
			if strings.Join(names, " ") != want || more != others {
				t.Fatalf("%q, and others: %v; want %q, %v", names, more, want, others)
			}
		}
		s.open = []string{"p/b.db", "p/a.db", "q/other.db"}
		s.start()
		s.loop.Connected()
		is("", false)
		for i, p := range []string{"p/b.db", "p/a.db", "q/other.db"} {
			s.order(fmt.Sprint("db", i), p, 1)
		}
		s.after(time.Second, &s.did)
		is("p/a.db p/b.db", false)
		s.order("film", "p/film.mp4", 1)
		s.after(time.Second, &s.did)
		is("p/a.db p/b.db", true)

		s.mu.Lock()
		s.open = []string{"p/a.db"}
		s.mu.Unlock()
		is("p/a.db", true) // the other one was closed: it does not wait for its next try
		s.want(s.after(time.Second, &s.did), "2 place p/b.db")
	})
	for _, c := range []struct {
		code      contract.ErrorCode
		did, last string
	}{
		{contract.CodeInvalidState, "0 place data/a invalid_state", "0 one failed invalid_state"},
		{contract.CodeForbidden, "0 place data/a forbidden", "0 one failed forbidden"},
		{contract.CodeConflict, "0 place data/a conflict,0 place data/a conflict", "0 one failed conflict"}, // after a look
		{contract.CodeInsufficientStorage, "0 place data/a insufficient_storage", "0 one later insufficient_storage"},
		{contract.CodeUnavailable, "0 place data/a unavailable", "0 one later unavailable"},
	} {
		bubble(t, string(c.code), contract.DeviceLaptop, func(t *testing.T, s *stage) {
			s.place = func([]contract.DataSet) error { return contract.NewError(c.code, "") }
			s.start()
			s.loop.Connected()
			s.order("one", "data/a", 1)
			s.want(s.after(time.Second, &s.did), strings.Split(c.did, ",")...)
			if words := s.after(0, &s.words); words[len(words)-1] != c.last {
				t.Errorf("%q", words)
			}
		})
	}
	bubble(t, "its last word is lost", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		away := true
		s.moved = func(contract.DataMoved) error {
			if away {
				return errors.New("away")
			}
			return nil
		}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1)
		s.want(s.after(30*time.Second, &s.words))
		s.mu.Lock()
		away = false
		s.mu.Unlock()
		s.want(s.after(time.Minute, &s.words), "60 one placed")
	})
	bubble(t, "the router does not know it any more", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.moved = func(m contract.DataMoved) error {
			if m.State != contract.DataPlaced {
				return nil
			}
			return contract.NewError(contract.CodeNotFound, "no such transfer")
		}
		s.start()
		s.loop.Connected()
		time.Sleep(time.Second)
		s.order("one", "data/a", 1)
		time.Sleep(time.Hour)
		synctest.Wait()
		// The first is that of the connection. The other one says what is here, once.
		if len(s.holds) != 2 || s.holds[1].Count != 1 || len(s.loop.moves) != 0 {
			t.Errorf("%d transfers, %+v", len(s.loop.moves), s.holds)
		}
	})
}

func TestALaptopCarries(t *testing.T) {
	lost := contract.NewError(contract.CodeUnavailable, "lost")
	bubble(t, "again after a wait that grows, and at once with a connection or a wake", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(context.Context, contract.DataStore, contract.DataTransfer) error { return lost }
		s.start()
		s.order("one", "data/a", 1)
		s.want(s.after(8*time.Minute, &s.runs), "0 one background true", "60 one background true", "180 one background true", "420 one background true")
		s.loop.Connected()
		s.want(s.after(61*time.Second, &s.runs), "480 one background true", "540 one background true")
		s.loop.Woke()
		s.want(s.after(time.Second, &s.runs), "541 one background true")
		if s.closed != 1 {
			t.Errorf("%d lines closed", s.closed)
		}
	})
	bubble(t, "two lines, each one after another", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, store contract.DataStore, tr contract.DataTransfer) error {
			time.Sleep(10 * time.Second)
			return bring(ctx, store, tr)
		}
		s.start()
		now := func(o *contract.DataTransferOrder) { o.Background = false }
		s.order("1", "data/a", 1)
		synctest.Wait()
		s.order("2", "data/b", 1)
		s.order("3", "data/c", 1, now)
		s.want(s.after(time.Minute, &s.runs), "0 1 background true", "0 3 background false", "10 2 background true")
	})
	bubble(t, "nothing moves", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			<-ctx.Done()
			return ctx.Err()
		}
		s.start()
		s.order("one", "data/a", 1, give)
		s.want(s.after(still-time.Second, &s.runs), "0 one background true")
		s.want(s.after(time.Minute+still, &s.runs), "660 one background true") // and this one has twice the time
		s.want(s.after(still+3*time.Minute, &s.runs), "1980 one background true")
	})
	bubble(t, "its own disk is at work", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, store contract.DataStore, tr contract.DataTransfer) error {
			s.loop.mu.Lock()
			s.loop.moves[tr.TransferID].working++ // a call that takes five hours
			s.loop.mu.Unlock()
			select {
			case <-ctx.Done():
				t.Error("it was ended")
			case <-time.After(5 * time.Hour):
			}
			s.loop.mu.Lock()
			s.loop.moves[tr.TransferID].working--
			s.loop.mu.Unlock()
			return bring(ctx, store, tr)
		}
		s.start()
		s.order("one", "data/a", 1)
		s.want(s.after(6*time.Hour, &s.runs), "0 one background true")
	})
	bubble(t, "refused", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(context.Context, contract.DataStore, contract.DataTransfer) error {
			return contract.NewError(contract.CodeNotFound, "the machine started anew")
		}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, give)
		s.want(s.after(time.Hour, &s.words), "0 one failed not_found")
		s.want(s.after(0, &s.runs), "0 one background true")
	})
	bubble(t, "a network that costs money", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		costly, ended := false, 0
		s.loop.o.Costly = func() bool { s.mu.Lock(); defer s.mu.Unlock(); return costly }
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			select {
			case <-ctx.Done():
				s.mu.Lock()
				defer s.mu.Unlock()
				ended++
				return ctx.Err()
			case <-time.After(5 * time.Minute):
				return nil
			}
		}
		s.start() // without a router: nobody but the laptop can stop it
		s.order("one", "data/a", 1, give)
		time.Sleep(time.Second)
		s.order("asked", "data/b", 1, give, func(o *contract.DataTransferOrder) { o.Asked, o.Background = true, false })
		s.want(s.after(time.Minute, &s.runs), "0 one background true", "1 asked background false")
		change := func(to bool) {
			s.mu.Lock()
			costly = to
			s.mu.Unlock()
		}
		change(true)
		s.want(s.after(time.Minute, &s.runs)) // seen with the next look at the facts
		if ended != 1 {
			t.Errorf("%d runs ended", ended)
		}
		s.order("late", "data/c", 1, give)
		s.loop.Connected() // no wake and no connection makes it go on
		s.want(s.after(8*time.Hour, &s.runs))
		change(false)
		s.loop.Woke()
		if runs := s.after(time.Second, &s.runs); len(runs) != 1 { // the two share a line
			t.Errorf("%q", runs)
		}
	})
	bubble(t, "it may sleep while nothing moves", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		var held []string
		s.loop.o.Awake = func() func() {
			s.note(&held, "awake")
			return func() { s.note(&held, "may sleep") }
		}
		s.run = func(ctx context.Context, _ contract.DataStore, tr contract.DataTransfer) error {
			piece := func(after time.Duration) {
				time.Sleep(after)
				s.loop.mu.Lock()
				defer s.loop.mu.Unlock()
				s.loop.flows(s.loop.moves[tr.TransferID])
			}
			piece(still / 2)
			piece(still * 3) // the machine reads its disk
			piece(still / 2)
			return nil
		}
		s.start()
		s.order("one", "data/a", 1, give, func(o *contract.DataTransferOrder) { o.Background = false })
		s.want(s.after(time.Hour, &held), "0 awake", "900 may sleep", "2100 awake", "2400 may sleep")
	})
	bubble(t, "given", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		held := 0
		s.loop.o.Awake = func() func() { held++; return func() { held-- } }
		s.run = func(context.Context, contract.DataStore, contract.DataTransfer) error {
			if held != 1 {
				t.Error("the laptop may fall asleep")
			}
			time.Sleep(time.Minute)
			return nil
		}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, give, func(o *contract.DataTransferOrder) { o.Background = false })
		s.want(s.after(3*time.Minute, &s.words)) // the receiver says how it goes
		if held != 0 || len(s.loop.moves) != 0 {
			t.Errorf("%d holds, %d transfers", held, len(s.loop.moves))
		}
	})
}

func TestWhatOthersDid(t *testing.T) {
	bubble(t, "a delete and a move", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.sets["data/a"], s.sets["data/b"] = aSet("data/a", 1), aSet("data/b", 1)
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		gone := aSet("data/a", 2)
		gone.DeletedAt = new(int64)
		holds := len(s.holds)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: gone}, {Set: aSet("data/c", 2), From: "data/b"}}})
		s.want(s.after(time.Second, &s.did), "1 move data/b to data/c", "1 give up data/a", "1 place data/a")
		if len(s.said) != 1 || s.said[0][0].Op != contract.DataDrop || s.said[0][0].Path != "data/a" || len(s.holds) != holds+1 {
			t.Errorf("it says %+v, and %d times what it holds", s.said, len(s.holds)-holds)
		}
	})
	bubble(t, "copies that make room for each other", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		news := func(path, from string) contract.DataNews { return contract.DataNews{Set: aSet(path, 2), From: from} }
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{news("runs/b", "runs/a"), news("runs/c", "runs/b"), news("runs/d", "runs/c")}})
		s.want(s.after(time.Second, &s.did), "1 move runs/c to runs/d", "1 move runs/b to runs/c", "1 move runs/a to runs/b")
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{news("runs/x", "runs/y"), news("runs/y", "runs/x")}}) // each waits for the other
		s.want(s.after(time.Second, &s.did), "2 move runs/y to runs/x", "2 move runs/x to runs/y")
	})
	bubble(t, "a move that it cannot follow", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.sets["data/a"] = aSet("data/a", 1)
		s.place = func([]contract.DataSet) error { return contract.NewError(contract.CodeInvalidState, "") }
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		held := func() int64 {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.holds[len(s.holds)-1].Count
		}
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("data/c", 2), From: "data/a"}}})
		s.want(s.after(2*time.Hour, &s.did), "1 move data/a to data/c invalid_state")
		if n := held(); n != 0 {
			t.Errorf("it holds %d, so the router does not send the version", n)
		}
		s.loop.Disconnected()
		s.loop.Connected()
		s.want(s.after(time.Second, &s.did))
		if n := held(); n != 1 {
			t.Errorf("it holds %d on the next connection", n)
		}
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("data/c", 2), From: "data/a"}}})
		s.want(s.after(time.Second, &s.did), "7202 move data/a to data/c invalid_state")
		s.mu.Lock()
		s.place = nil
		s.mu.Unlock()
		s.order("one", "data/c", 2)
		s.want(s.after(time.Second, &s.did), "7203 place data/c")
		if n := held(); n != 2 {
			t.Errorf("it holds %d, so the router does not hear of the old copy", n)
		}
	})
	bubble(t, "a move out of the projects of this server", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.sets["data/a"], s.sets["data/b"] = aSet("data/a", 1), aSet("data/b", 1)
		s.apart = map[string]bool{"data/c": true, "data/d": true, "data/e": true}
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("data/c", 2), From: "data/a"}}})
		s.want(s.after(time.Second, &s.did), "1 place data/a")
		if _, here := s.sets["data/a"]; here || len(s.said) != 1 || s.said[0][0].Op != contract.DataDrop || s.said[0][0].Path != "data/c" || s.said[0][0].Base != 2 {
			t.Errorf("it says %+v, and holds %v", s.said, s.sets)
		}
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("data/e", 2), From: "data/none"}}})
		s.want(s.after(time.Second, &s.did)) // it has no copy of that one
		// A program has the copy open, and meanwhile a job brings the project: then the copy moves with it.
		s.place = func([]contract.DataSet) error { return contract.NewError(contract.CodeLocked, "") }
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("data/d", 2), From: "data/b"}}})
		s.want(s.after(time.Second, &s.did), "3 place data/b locked")
		s.mu.Lock()
		s.place, s.apart = nil, nil
		s.mu.Unlock()
		s.want(s.after(2*time.Minute, &s.did), "63 move data/b to data/d")
	})
	bubble(t, "a version whose project is not on this server yet", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.apart = map[string]bool{"data/a": true}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, give)
		tr, _ := s.loop.Lookup("one")
		if err := bring(context.Background(), s.served, tr); err != nil {
			t.Fatal(err)
		}
		s.want(s.after(time.Hour, &s.did)) // whole, and nothing of it is written
		s.mu.Lock()
		s.apart = nil
		s.mu.Unlock()
		s.loop.Changed(aSpace, nil) // the files of the project come
		s.want(s.after(time.Second, &s.did), "3600 place data/a")
	})
	bubble(t, "a delete of what was on its way", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.place = func(sets []contract.DataSet) error {
			if sets[0].DeletedAt == nil {
				return contract.NewError(contract.CodeLocked, "")
			}
			return nil
		}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1)
		s.after(time.Second, &s.did)
		gone := aSet("data/a", 2)
		gone.DeletedAt = new(int64)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: gone}}})
		s.loop.OnCancel("one")
		s.want(s.after(time.Hour, &s.did), "1 told data/a", "1 give up data/a", "1 place data/a")
	})
	// The pack can have a new file of that name, and leaves alone what is there (data.md §2.3).
	bubble(t, "a file goes from a folder before the folder's pack comes", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.place = func(sets []contract.DataSet) error {
			if sets[0].DeletedAt != nil {
				return contract.NewError(contract.CodeLocked, "")
			}
			return nil
		}
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		gone := aSet("data/a", 2)
		gone.DeletedAt = new(int64)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: gone}}})
		s.order("one", "data", 2, func(o *contract.DataTransferOrder) { o.Transfer.Set.Kind = contract.DataPack })
		s.order("two", "data/b", 1)
		s.want(s.after(time.Second, &s.did), "1 told data/a", "1 give up data/a", "1 place data/a locked", "1 place data/b")
		s.mu.Lock()
		s.place = nil
		s.mu.Unlock()
		s.want(s.after(2*time.Minute, &s.did), "61 give up data/a", "61 place data/a", "61 place data")
	})
}

func TestNeeded(t *testing.T) {
	const pack = "p/.git/objects/pack/pack-0123456789012345678901234567890123456789.pack"
	big := func(o *contract.DataTransferOrder) { o.Transfer.Set.Size = contract.MaxFileBytes + 1 }
	bubble(t, "only what git needs", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.loop.o.Tracked = func(_, path string) bool { return path == "p/film.mov" }
		s.run = func(ctx context.Context, store contract.DataStore, tr contract.DataTransfer) error {
			time.Sleep(50 * time.Second)
			return bring(ctx, store, tr)
		}
		s.look = func(ctx context.Context, _ string) (Look, error) { // of 2 TB
			select {
			case <-time.After(24 * time.Hour):
			case <-ctx.Done():
			}
			return Look{}, ctx.Err()
		}
		s.loop.spots[aSpace] = &spot{seen: 1}
		s.start()
		s.order("1", pack, 1, big)
		synctest.Wait()
		s.order("2", "p/film.mov", 1, big)
		synctest.Wait()
		s.order("3", "p/data/a", 1, big)
		s.order("4", "q/film.mov", 1, big)
		if err := s.loop.Needed(context.Background(), aSpace, "p"); err != nil {
			t.Fatal(err)
		}
		if at := time.Since(s.from); at != 100*time.Second {
			t.Errorf("it waited %s", at)
		}
		s.want(s.after(time.Second, &s.looks), "0 0", "100 0") // the look made room, and goes on
		if err := s.loop.Needed(context.Background(), aSpace, "p"); err != nil || time.Since(s.from) != 101*time.Second {
			t.Error("it waits for data that git does not need", err)
		}
	})
	bubble(t, "it does not come", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			<-ctx.Done()
			return ctx.Err()
		}
		s.start()
		s.order("1", pack, 1, big)
		err := s.loop.Needed(context.Background(), aSpace, "p/src")
		if !contract.IsCode(err, contract.CodeSyncTimeout) || time.Since(s.from) != contract.HandoffSyncStallMs*time.Millisecond {
			t.Errorf("%v after %s", err, time.Since(s.from))
		}
	})
	bubble(t, "nobody wants it any more", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			<-ctx.Done()
			return ctx.Err()
		}
		s.start()
		s.order("1", pack, 1, big)
		go func() { time.Sleep(time.Second); s.loop.OnCancel("1") }()
		if err := s.loop.Needed(context.Background(), aSpace, "p"); err != nil || time.Since(s.from) != time.Second {
			t.Errorf("%v after %s", err, time.Since(s.from))
		}
	})
}

func TestAMachineServes(t *testing.T) {
	bubble(t, "", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, give)
		tr, ok := s.loop.Lookup("one")
		if !ok {
			t.Fatal("it does not know the transfer")
		}
		if err := bring(context.Background(), s.served, tr); err != nil {
			t.Fatal(err)
		}
		s.want(s.after(time.Second, &s.did), "0 place data/a")
		if _, err := s.served.Sink(context.Background(), tr); err == nil {
			t.Error("it takes a transfer that is over")
		}
		s.order("two", "data/b", 1)
		if _, err := s.served.Source(context.Background(), contract.DataTransfer{TransferID: "two", Set: aSet("data/b", 1)}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("%v", err)
		}
		if words := s.after(time.Second, &s.words); words[len(words)-1] != "1 two failed not_found" {
			t.Errorf("%q", words)
		}
	})
}

func TestItEnds(t *testing.T) {
	bubble(t, "", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			<-ctx.Done()
			return ctx.Err()
		}
		s.look = func(ctx context.Context, _ string) (Look, error) { <-ctx.Done(); return Look{}, ctx.Err() }
		s.start()
		s.order("one", "data/a", 1)
		s.loop.Close()
		s.loop.Close()
		if _, err := s.loop.OnTransfer(context.Background(), contract.DataTransferOrder{Transfer: contract.DataTransfer{Set: aSet("data/a", 1), From: server, To: here}}); err == nil {
			t.Error("it takes a transfer after its end")
		}
		if err := s.loop.Run(context.Background()); err == nil {
			t.Error("it runs twice")
		}
	})
	bubble(t, "while it places", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		stop, tries := make(chan struct{}), 0
		s.place = func([]contract.DataSet) error {
			tries++
			if tries == 1 {
				<-stop
			}
			return context.Canceled
		}
		s.start()
		s.order("one", "data/a", 1)
		synctest.Wait()
		go func() { time.Sleep(time.Second); close(stop) }()
		s.loop.Close()
		if tries != 1 { // it stays for the next start
			t.Errorf("it was placed %d times", tries)
		}
	})
	bubble(t, "before it began", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.loop.Close()
		if err := s.loop.Run(context.Background()); err == nil {
			t.Error("it runs")
		}
	})
}
