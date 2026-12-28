package datasync

import (
	"cmp"
	"context"
	"errors"
	"io"
	"iter"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Served is the loop's Store as an end of the data pipe uses it: only for transfers that the router ordered, and the loop sees
// what comes and when a version is whole.
func (l *Loop) Served() contract.DataStore { return served{l} }

type served struct{ l *Loop }

func ended() error {
	return contract.NewError(contract.CodeUnavailable, "nobody wants this transfer any more")
}

// opens finds the transfer of an end that opens.
func (l *Loop) opens(t contract.DataTransfer) (*move, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if m := l.moves[t.TransferID]; m != nil && !m.over() && !l.paused[m.set.SpaceID] {
		return m, nil
	}
	return nil, ended()
}

// at runs a call of the store for m. A refusal that is final ends the transfer.
func (l *Loop) at(m *move, call func() error) error {
	if err := l.works(m, 1); err != nil {
		return err
	}
	err := call()
	l.works(m, -1)
	if err == nil {
		return nil
	}
	if !m.takes {
		err = l.cannotGive(m, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch code := contract.CodeOf(err); {
	case slices.Contains(final, code) || code == contract.CodeInvalidRequest:
		l.refuses(m.set, err)
		l.word(m, contract.DataFailed, code)
	case code == contract.CodeUnavailable: // a folder that no look has seen yet
		l.lookBy(m.set.SpaceID, 0)
	}
	return err
}

// cannotGive is what a version that this device gives met. On a Windows PC it can be a command that began: then the transfer goes on
// later, and the router hears at once that something works there. And no look says that a file is another one by now while none
// goes there, so the router hears it from here.
func (l *Loop) cannotGive(m *move, err error) error {
	code := contract.CodeOf(err)
	if l.o.Runs == nil || code != contract.CodeConflict && code != contract.CodeLocked {
		return err
	}
	runs := l.o.Runs(m.set.SpaceID, m.set.Path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if k := (key{m.set.SpaceID, m.set.Path}); runs {
		l.stale = true
		err = contract.NewError(contract.CodeLocked, "a command runs in the project")
	} else if code == contract.CodeConflict && l.torn[k] != m.set.Version {
		l.torn[k] = m.set.Version
		l.drops = append(l.drops, contract.DataChange{SpaceID: k.spaceID, Path: k.path, Kind: m.set.Kind, Op: contract.DataDrop, Base: m.set.Version})
	}
	l.tell()
	return err
}

// isTorn reports whether this device has only a part of the version of s any more, as cannotGive found.
func (l *Loop) isTorn(s contract.DataSet) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.torn[key{s.SpaceID, s.Path}] == s.Version // which is never 0 here
}

// refusal is a file that this device could not keep, of the data set at key.
type refusal struct {
	key
	name string // of the file, or the link that stands where one of its folders has to be
	link bool
}

// refuses remembers it when that is what err says. l.mu is held.
func (l *Loop) refuses(set contract.DataSet, err error) {
	names := []contract.ErrorCode{contract.CodeInvalidPath, contract.CodeCaseConflict, contract.CodeNeverSyncedPath, contract.CodeProtectedPath, contract.CodeParentNotDir}
	if !slices.Contains(names, contract.CodeOf(err)) {
		return
	}
	r := refusal{key: key{set.SpaceID, set.Path}}
	var e *contract.Error
	if errors.As(err, &e) {
		if r.name, r.link = e.Details["blockingPath"].(string); !r.link {
			r.name, _ = e.Details["path"].(string)
		}
	}
	if r.name == "" && set.Kind == contract.DataFileSet {
		r.name = set.Path
	}
	l.keeps(r.key)
	if r.name != "" {
		l.refusals = append(l.refusals, r)
	}
}

// keeps forgets what was refused of a data set. l.mu is held.
func (l *Loop) keeps(k key) {
	l.refusals = slices.DeleteFunc(l.refusals, func(r refusal) bool { return r.key == k })
}

// refused is Device.Refused.
func (l *Loop) refused(spaceID, path string) (name string, link bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range slices.Backward(l.refusals) {
		if r.spaceID == spaceID && isUnder(r.path, path) {
			return r.name, r.link
		}
	}
	return "", false
}

// works notes that a call of the store begins (1) or ends (-1).
func (l *Loop) works(m *move, n int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > 0 && (m.over() || l.paused[m.set.SpaceID]) {
		return ended()
	}
	m.working += n
	m.last = l.o.Clock.Now()
	return nil
}

// away runs a part of a call that waits for the line and not for the disk.
func (l *Loop) away(m *move, part func() error) error {
	l.works(m, -1)
	err := part()
	if over := l.works(m, 1); over != nil {
		l.mu.Lock()
		m.working++ // the call that this is a part of ends as every other
		l.mu.Unlock()
		return errors.Join(err, over)
	}
	return err
}

func (l *Loop) opened(m *move, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if m.open += n; m.open == 1 && n > 0 {
		l.tell() // the first word
	}
}

func (s served) Source(ctx context.Context, t contract.DataTransfer) (contract.DataSource, error) {
	m, err := s.l.opens(t)
	if err != nil {
		return nil, err
	}
	var src contract.DataSource
	if err := s.l.at(m, func() (err error) { src, err = s.l.o.Store.Source(ctx, t); return err }); err != nil {
		if contract.IsCode(err, contract.CodeNotFound) { // the router thinks that it is here
			s.l.mu.Lock()
			s.l.holds[t.Set.SpaceID] = true
			s.l.lookBy(t.Set.SpaceID, 0)
			s.l.mu.Unlock()
		}
		return nil, err
	}
	s.l.opened(m, 1)
	return &source{src, s.l, m}, nil
}

type source struct {
	src contract.DataSource
	l   *Loop
	m   *move
}

func (s *source) Manifest(w io.Writer) error {
	return s.l.over(s.m, func(ln *wire) error { return s.src.Manifest(writer{ln, w}) })
}

func (s *source) Pieces(ctx context.Context, from, count int64, fn func([]byte) error) error {
	return s.l.over(s.m, func(ln *wire) error {
		return s.src.Pieces(ctx, from, count, func(piece []byte) error {
			err := ln.use(func() error { return fn(piece) })
			if err == nil {
				s.l.o.Bytes.Add(int64(len(piece)))
				s.l.mu.Lock()
				s.m.pieces++
				s.m.bytes += int64(len(piece))
				s.l.flows(s.m)
				s.l.mu.Unlock()
			}
			return err
		})
	})
}

func (s *source) Close() error {
	s.l.opened(s.m, -1)
	return s.src.Close()
}

// wire is the line inside a call of the store. err is its own error, which says nothing about the version.
type wire struct {
	l   *Loop
	m   *move
	err error
}

func (ln *wire) use(part func() error) error {
	err := ln.l.away(ln.m, part)
	if err != nil && !errors.Is(err, io.EOF) {
		ln.err = err
	}
	return err
}

// over is at for a call that uses the line.
func (l *Loop) over(m *move, call func(ln *wire) error) error {
	ln := &wire{l: l, m: m}
	err := l.at(m, func() error {
		if err := call(ln); ln.err == nil {
			return err
		}
		return nil
	})
	return cmp.Or(ln.err, err)
}

type writer struct {
	ln *wire
	w  io.Writer
}

func (w writer) Write(p []byte) (n int, err error) {
	err = w.ln.use(func() (err error) { n, err = w.w.Write(p); return err })
	return n, err
}

type reader struct {
	ln *wire
	r  io.Reader
}

func (r reader) Read(p []byte) (n int, err error) {
	err = r.ln.use(func() (err error) { n, err = r.r.Read(p); return err })
	return n, err
}

func (s served) Sink(ctx context.Context, t contract.DataTransfer) (contract.DataSink, error) {
	m, err := s.l.opens(t)
	if err != nil {
		return nil, err
	}
	var k contract.DataSink
	if err := s.l.at(m, func() (err error) { k, err = s.l.o.Store.Sink(ctx, t); return err }); err != nil {
		return nil, err
	}
	s.l.opened(m, 1)
	return &sink{k: k, l: s.l, m: m}, nil
}

type sink struct {
	k contract.DataSink
	l *Loop
	m *move

	// The walk through the manifest that says how much is still to come. done is the size of the pieces before number at, and
	// file the rest of the file that number at is in.
	next     func() (contract.DataFile, error, bool)
	stop     func()
	file     []contract.Chunk
	at, done int64
	asked    int64 // the size of the pieces that were asked for and are not here
	finished bool
	closed   bool
}

func (s *sink) NeedsManifest() bool { return s.k.NeedsManifest() }

func (s *sink) TakeManifest(ctx context.Context, r io.Reader) error {
	return s.l.over(s.m, func(ln *wire) error { return s.k.TakeManifest(ctx, reader{ln, r}) })
}

func (s *sink) Next(ctx context.Context) (from int64, pieces []contract.Chunk, err error) {
	err = s.l.at(s.m, func() (err error) {
		from, pieces, err = s.k.Next(ctx)
		if err == nil {
			s.reach(from+int64(len(pieces)), len(pieces) == 0)
		}
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	for _, p := range pieces {
		s.asked += p.Size
	}
	s.count(0, 0)
	return from, pieces, nil
}

// reach goes on through the manifest up to piece number to, or to its end.
func (s *sink) reach(to int64, end bool) {
	if end {
		s.at, s.done, s.file = 0, s.m.set.Size, nil
		return
	}
	if s.next == nil {
		s.next, s.stop = iter.Pull2(s.files)
	}
	for s.at < to {
		for len(s.file) == 0 {
			f, err, ok := s.next()
			if err != nil || !ok {
				return // it is only for the word on the page
			}
			s.file = f.Pieces
		}
		n := min(int64(len(s.file)), to-s.at)
		for _, p := range s.file[:n] {
			s.done += p.Size
		}
		s.file, s.at = s.file[n:], s.at+n
	}
}

var errEnough = errors.New("enough")

func (s *sink) files(yield func(contract.DataFile, error) bool) {
	err := s.l.o.Store.ReadManifest(s.m.set, func(f contract.DataFile) error {
		if !yield(f, nil) {
			return errEnough
		}
		return nil
	})
	if err != nil && !errors.Is(err, errEnough) {
		yield(contract.DataFile{}, err)
	}
}

func (s *sink) count(pieces, bytes int64) {
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	s.m.pieces += pieces
	s.m.bytes += bytes
	s.m.left = max(s.m.set.Size-s.done+s.asked, 0)
}

func (s *sink) Take(ctx context.Context, piece []byte) error {
	size := int64(len(piece))
	s.l.o.Bytes.Add(size)
	if err := s.l.at(s.m, func() error { return s.k.Take(ctx, piece) }); err != nil {
		return err
	}
	s.asked = max(s.asked-size, 0)
	s.count(1, size)
	return nil
}

func (s *sink) Finish(ctx context.Context) error {
	err := s.l.at(s.m, func() error { return s.k.Finish(ctx) })
	s.finished = err == nil
	return err
}

func (s *sink) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	if s.stop != nil {
		s.stop()
	}
	err := s.k.Close()
	s.l.opened(s.m, -1)
	if s.finished {
		s.l.arrived(s.m)
	}
	return err
}
