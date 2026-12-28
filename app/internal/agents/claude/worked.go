package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// workedIn is what the lines of one file say of the folders they were written in, and of the plans and task lists that they
// name (state.md §13.3).
type workedIn struct {
	raw, dir string           // the cwd of the last line that has one: as it stands there, and as it is
	last     map[string]int64 // by folder, the time of its newest line
	// names are "plans/<file>" and "tasks/<list>" of any text, and "slug/<name>" of the field.
	names map[string]bool
}

func (w *workedIn) copy() workedIn {
	out := workedIn{raw: w.raw, dir: w.dir, last: make(map[string]int64, len(w.last)), names: clone(w.names)}
	for dir, at := range w.last {
		out.last[dir] = at
	}
	return out
}

// observe looks at one line of a file that was written at fileMs. Almost every line has the folder of the one before it, so
// only another one is decoded.
func (w *workedIn) observe(line []byte, fileMs int64) {
	for rest := line; ; {
		raw, more, ok := nextValue(rest, keyCwd)
		if !ok {
			if len(rest) != len(line) {
				w.note(line, fileMs)
			}
			break
		}
		if rest = more; w.dir != "" && string(raw) == w.raw {
			continue
		}
		var rec struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Cwd == "" {
			break // the cwd of something inside the line
		}
		w.dir, w.raw = rec.Cwd, ""
		var text string
		if json.Unmarshal([]byte(`"`+string(raw)+`"`), &text) == nil && text == rec.Cwd {
			w.raw = string(raw)
		}
		w.note(line, fileMs)
		break
	}
	for _, key := range [][]byte{[]byte("plans/"), []byte("tasks/"), []byte(`plans\\`), []byte(`tasks\\`)} {
		for rest := line; ; {
			i := bytes.Index(rest, key)
			if i < 0 {
				break
			}
			rest = rest[i+len(key):]
			n := 0
			for n < len(rest) && nameByte(rest[n]) {
				n++
			}
			if name := strings.TrimRight(string(rest[:n]), "."); name != "" {
				w.names[string(key[:len("plans")])+"/"+name] = true
			}
		}
	}
	if slug, _, ok := nextValue(line, []byte(`"slug":"`)); ok {
		w.names["slug/"+string(slug)] = true
	}
}

// nameByte: the names of plans and task lists have only these, so a name ends at any other one.
func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
}

// note takes the newest time in the line for its folder. A line without one is as new as its file.
func (w *workedIn) note(line []byte, fileMs int64) {
	at := int64(0)
	for rest := line; ; {
		raw, more, ok := nextValue(rest, keyTimestamp)
		if !ok {
			break
		}
		at, rest = max(at, parseTS(string(raw))), more
	}
	if at == 0 {
		at = fileMs
	}
	w.last[w.dir] = max(w.last[w.dir], at)
}

// nextValue is the text after the next key in line up to its quote, as it stands there, and what follows. A key in a text
// has its quotes escaped, so it is never one.
func nextValue(line, key []byte) (raw, rest []byte, ok bool) {
	i := bytes.Index(line, key)
	if i < 0 {
		return nil, nil, false
	}
	rest = line[i+len(key):]
	for n := 0; n < len(rest); n++ {
		switch rest[n] {
		case '\\':
			n++
		case '"':
			return rest[:n], rest[n:], true
		}
	}
	return rest, nil, true
}

// worked is workedIn of the transcript at p and of all its subagents'.
func (a *Adapter) worked(p string, m *transcriptMeta) (workedIn, error) {
	out := m.worked.copy()
	dir := filepath.Join(strings.TrimSuffix(p, ".jsonl"), "subagents")
	err := filepath.WalkDir(dir, func(f string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(f, ".jsonl") {
			return gone(err)
		}
		sub, err := a.scanTranscript(f)
		if err != nil {
			return gone(err)
		}
		for dir, at := range sub.worked.last {
			out.last[dir] = max(out.last[dir], at)
		}
		for name := range sub.worked.names {
			out.names[name] = true
		}
		return nil
	})
	return out, gone(err)
}

// gone is err, but for a file that is not there any more.
func gone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// LocalSession is ListLocal of one session, without its size.
func (a *Adapter) LocalSession(ctx context.Context, sessionID string) (contract.LocalSession, error) {
	files, err := a.Locate(ctx, sessionID)
	if err != nil {
		return contract.LocalSession{}, err
	}
	ls, _, _, err := a.lookAt(files.Transcript)
	if errors.Is(err, fs.ErrNotExist) {
		return ls, contract.Errorf(contract.CodeNotFound, "transcript: %v", err)
	}
	return ls, err
}

// lookAt is the session of the transcript at p without its size, with what its lines say.
func (a *Adapter) lookAt(p string) (contract.LocalSession, *transcriptMeta, workedIn, error) {
	m, err := a.scanTranscript(p)
	if err != nil {
		return contract.LocalSession{}, nil, workedIn{}, err
	}
	st, err := os.Stat(p)
	if err != nil {
		return contract.LocalSession{}, nil, workedIn{}, err
	}
	w, err := a.worked(p, m)
	return contract.LocalSession{SessionID: strings.TrimSuffix(filepath.Base(p), ".jsonl"), CwdAbs: m.cwd, StartAbs: m.start,
		WorkedIn: w.last, TranscriptPath: p, CreatedAt: m.createdAt, UpdatedAt: st.ModTime().UnixMilli(), Title: m.title(),
		StateBytes: st.Size()}, m, w, err
}

// planNames are those of the files plans, by path, that may go up: a session that syncs names them, and none that is private
// does (state.md §13.3). A transcript that cannot be read may be such a one, so then none goes. What a private one named is
// written down beside it: when it is deleted, nothing else says whose plan that was.
func (a *Adapter) planNames(ctx context.Context, spaces []contract.LocalSpace, plans map[string]string) (func(lp string) bool, error) {
	paths, err := a.transcriptPaths("")
	if err != nil {
		return nil, err
	}
	yes, no, profile := map[string]bool{}, map[string]bool{}, agentstate.ProfileOf(spaces)
	noted := func(name string) bool { return agentstate.Private(profile, contract.LocalSession{SessionID: name}) }
	there := map[string]bool{}
	for lp := range plans {
		there[planName(lp)] = true
	}
	for _, p := range paths {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		ls, _, w, err := a.lookAt(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return func(string) bool { return false }, nil
		}
		names, private := yes, agentstate.Private(profile, ls)
		if private {
			names = no
		} else if _, _, ok := agentstate.SpaceOf(profile, ls.CwdAbs); !ok {
			continue
		}
		w.names["tasks/"+ls.SessionID] = true
		for name := range w.names {
			if slug, ok := strings.CutPrefix(name, "slug/"); ok {
				name = "plans/" + slug + ".md"
			}
			if names[name] = true; private && there[name] && !noted(name) {
				of := contract.LocalSession{SessionID: name, WorkedIn: map[string]int64{ls.StartAbs: math.MaxInt64, ls.CwdAbs: math.MaxInt64}}
				for dir := range ls.WorkedIn {
					of.WorkedIn[dir] = math.MaxInt64 // whenever it was
				}
				agentstate.Private(profile, of)
			}
		}
	}
	return func(lp string) bool {
		name := planName(lp)
		return yes[name] && !no[name] && !noted(name)
	}, nil
}

// planName is what a text calls the file lp of plans/ or tasks/: a plan by its path, a task by its list.
func planName(lp string) string {
	kind, rest, _ := strings.Cut(lp, "/")
	if kind == "tasks" {
		rest, _, _ = strings.Cut(rest, "/")
	}
	return kind + "/" + rest
}
