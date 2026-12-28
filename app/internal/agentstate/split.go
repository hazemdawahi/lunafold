package agentstate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// splitOff makes a second session out of the closed copy of sid that went its own way (state.md §13.9). copied is the copy
// as it stands at path, own its lines that the stored text lacks (ownLines). made: the second session is on this disk. Not
// made without an error: it cannot be split, and the copy goes to conflicts/ before anything replaces it.
func (s *Sync) splitOff(ctx context.Context, sid, path string, copied, own []byte) (made bool, err error) {
	splitter, ok := s.adapter.(contract.SessionSplitter)
	placer, places := s.adapter.(Placer)
	if !ok || !places || len(own) == 0 {
		return false, nil
	}
	first, err := s.firstSaid(own)
	if err != nil {
		return false, err
	}
	text, _ := takeable(copied)
	for _, from := range [][]byte{first, text} {
		split := secondSession{by: splitter, sid: sid, suffix: s.lastWelcome().DeviceName, seed: splitSeed(sid, s.id, from)}
		id, out, err := split.of(text)
		if contract.IsCode(err, contract.CodeNotSupported) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		cwd := folderAt(placer, sid, path, out)
		target, ok := placer.SessionDevicePath(id, cwd, "transcript.jsonl")
		if !ok {
			continue
		}
		there, err := s.devReadFile(target)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		switch {
		case bytes.Equal(there, out):
		case len(there) == 0:
			if err := s.writeSecond(ctx, path, target, out); err != nil {
				return false, err
			}
		case bytes.HasPrefix(out, there): // an earlier try had a shorter copy
			if err := s.growSecond(target, there, out); err != nil {
				return false, err
			}
		case split.began(there, text, out): // the same, with a title behind it
			if open, pids := s.openLocally(id); open {
				return false, openErr(id, pids)
			}
			if err := s.writeSecond(ctx, path, target, out); err != nil {
				return false, err
			}
		case bytes.HasPrefix(there, out): // somebody went on in it, and every word of this copy is there
		default:
			continue
		}
		if s.session(sid).Filtered {
			s.session(id).Filtered = true // what stays out of the one stays out of the other
		}
		if err := s.copySessionFiles(ctx, sid, id, cwd, placer); err != nil {
			return false, err
		}
		s.flushChanged() // the old place is written over next: the names of these files have to be on the disk before
		s.logf().Info("two computers went on with a session: the copy here is a session of its own now", "sessionId", sid, "newSessionId", id)
		return true, nil
	}
	return false, nil
}

// folderAt is the folder of a session by which its transcript is at path: the second session goes beside the first one. An
// agent can name the file after the folder that the session began in, and the session is in another one by now.
func folderAt(placer Placer, sid, path string, text []byte) string {
	last := placer.TranscriptCwd(text)
	at := func(cwd string) bool {
		p, ok := placer.SessionDevicePath(sid, cwd, "transcript.jsonl")
		return ok && p == path
	}
	if at(last) {
		return last
	}
	for line := range bytes.Lines(text) {
		if first := placer.TranscriptCwd(line); first != "" {
			if at(first) {
				return first
			}
			break
		}
	}
	return last
}

// secondSession is what the adapter makes of a copy, the same each time.
type secondSession struct {
	by          contract.SessionSplitter
	sid, suffix string
	seed        [16]byte
}

func (p secondSession) of(text []byte) (id string, out []byte, err error) {
	return p.by.Split(p.sid, text, p.seed, p.suffix)
}

// began reports whether there is what an earlier try made of the beginning of text, of which out is made now, and nobody
// went on in it. With the title that the adapter puts at the end it is not the beginning of out.
func (p secondSession) began(there, text, out []byte) bool {
	end := 0
	for rest := there; ; {
		line := firstLine(out)
		if len(line) == 0 || end == len(text) || !bytes.HasPrefix(rest, line) {
			break
		}
		rest, out = rest[len(line):], out[len(line):]
		end += len(firstLine(text[end:]))
	}
	_, made, err := p.of(text[:end])
	return err == nil && bytes.Equal(made, there)
}

// splitSeed is what the id of a second session is made from: no clock, and not the length of the text.
func splitSeed(sid, deviceID string, from []byte) (seed [16]byte) {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s", sid, deviceID, from))
	copy(seed[:], sum[:])
	return seed
}

// firstSaid is the first of lines in which somebody said something, else the first one.
func (s *Sync) firstSaid(lines []byte) ([]byte, error) {
	for line := range bytes.Lines(lines) {
		if said, err := s.spoken(line); err != nil || said {
			return line, err
		}
	}
	return firstLine(lines), nil
}

// writeSecond writes the second session at target with the time of the copy at path: its last activity.
func (s *Sync) writeSecond(ctx context.Context, path, target string, text []byte) error {
	info, err := s.devLstat(path)
	if err != nil {
		return err
	}
	at := info.ModTime().UnixMilli()
	if s.swept(ctx, at) {
		at = 0 // the agent would delete it by that time
	}
	return s.devWriteAt(target, text, false, at)
}

// growSecond puts what text has behind there to the end of the file at target. The file itself stays, since a program can
// have it open: the caller has the agent's locks by now, so nobody can be asked.
func (s *Sync) growSecond(target string, there, text []byte) error {
	f, err := s.devOpenRW(target)
	if err != nil {
		return err
	}
	defer f.Close()
	size := int64(len(there))
	if st, err := f.Stat(); err != nil || st.Size() != size {
		return errAhead // somebody goes on in it just now
	}
	_, err = s.appendWhole(f, size, text[size:], 0)
	return err
}

// copySessionFiles gives the session id the files of sid but its lazy set. One that is there is from an earlier try.
func (s *Sync) copySessionFiles(ctx context.Context, sid, id, cwd string, placer Placer) error {
	files, err := s.adapter.StateMap(ctx, sid)
	if err != nil {
		return err
	}
	for _, f := range files {
		if ctx.Err() != nil {
			return ctxError(ctx)
		}
		rest, own := strings.CutPrefix(f.LogicalPath, "sessions/"+sid+"/")
		to, ok := placer.SessionDevicePath(id, cwd, rest)
		if !own || !ok || rest == "transcript.jsonl" || lazyPath(f.LogicalPath) {
			continue
		}
		if _, err := s.devLstat(to); err == nil {
			continue
		}
		if err := s.copyFile(f.DevicePath, to); err != nil && !errors.Is(err, fs.ErrNotExist) && !unsafePath(err) {
			return err
		}
	}
	return nil
}

func (s *Sync) copyFile(from, to string) error {
	info, err := s.devLstat(from)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := s.devReadlink(from)
		if err != nil {
			return err
		}
		if err = s.devSymlink(to, target); lfsync.NoLink(err) {
			return nil // this PC cannot make a link
		}
		return err
	}
	data, err := s.devReadFile(from)
	if err != nil {
		return err
	}
	return s.devWriteAt(to, data, false, info.ModTime().UnixMilli())
}

// StringsWith calls each with every string value of a line of JSON that has word in it: its place as a JSON pointer, and
// its bytes in line with the quotes, for an adapter that writes others of the same length over them (contract.
// SessionSplitter). Keys do not count. What comes behind a fault in the line is not looked at.
func StringsWith(line, word []byte, each func(at string, raw []byte)) {
	if !bytes.Contains(line, word) {
		return
	}
	dec := jsontext.NewDecoder(bytes.NewReader(line), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	for {
		if dec.PeekKind() != '"' {
			if _, err := dec.ReadToken(); err != nil {
				return
			}
			continue
		}
		value, err := dec.ReadValue()
		if err != nil {
			return
		}
		if in, n := dec.StackIndex(dec.StackDepth()); in == '{' && n%2 == 1 || !bytes.Contains(value, word) {
			continue
		}
		end := int(dec.InputOffset())
		each(string(dec.StackPointer()), line[end-len(value):end])
	}
}
