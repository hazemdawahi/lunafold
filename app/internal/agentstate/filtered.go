package agentstate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What is taken out of an older session before it goes up (state.md §13.3, D-878), and how a copy of a conversation keeps
// the lines that were sent.

const (
	// filterBlock is how much of a conversation is filtered between two looks at ctx.
	filterBlock = 1 << 20
	// filterOverlap is how much of a block of another file is looked at again with the next one: a key can lie across.
	filterOverlap = 16 << 10
	// firstRecords is how many records of a transcript are read for its first time.
	firstRecords = 50
)

// old reports whether a session was at work or began longer ago than sessionRecentDays; created 0: not known.
func (s *Sync) old(updated, created int64) bool {
	cutoff := s.clock.Now().Add(-contract.SessionRecentDays * 24 * time.Hour).UnixMilli()
	return updated < cutoff || created > 0 && created < cutoff
}

// noteOld marks an older session of this computer that nobody stored yet: from now on what goes up of it is filtered. The
// mirror from before goes, since it is not.
func (s *Sync) noteOld(sid string, updated, created int64) error {
	r := s.session(sid)
	if s.deps.Role != contract.DeviceLaptop || r.Filtered || r.Transcript.RemoteVersion > 0 || !s.old(updated, created) {
		return nil
	}
	return s.filterFromNow(sid)
}

// filterFromNow marks sid, and forgets the mirror of one that nobody stored yet.
func (s *Sync) filterFromNow(sid string) error {
	r := s.session(sid)
	if r.Transcript.RemoteVersion > 0 {
		r.Filtered = true
		return nil
	}
	if err := os.Remove(s.mirrorPath(sid)); err != nil && !os.IsNotExist(err) {
		return contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	r.Filtered, r.Transcript, r.Tail = true, transcriptRec{}, contract.TailCheckpoint{}
	return nil
}

// keepOut has the values of the project at cwd replaced, once for each folder in a run: the router lists a new project, and
// the daemon reads the environment files of those, only long after its first conversation went up. What the conversation says
// from here on has a look of its own at the projects around (keepOutAround).
func (s *Sync) keepOut(ctx context.Context, cwd string) {
	s.keptAll = false
	if s.deps.KeepOut == nil || cwd == "" || s.keptOut[cwd] || ctx.Err() != nil {
		return
	}
	if s.deps.KeepOut(ctx, cwd); ctx.Err() == nil {
		note(&s.keptOut, cwd, true)
	}
}

// firstTime is when the first record of the transcript r with a time was written; 0: none of the first ones says it.
func firstTime(r io.Reader) int64 {
	dec := json.NewDecoder(r)
	for range firstRecords {
		var rec struct {
			Timestamp time.Time `json:"timestamp"`
		}
		if dec.Decode(&rec) != nil {
			return 0
		}
		if !rec.Timestamp.IsZero() {
			return rec.Timestamp.UnixMilli()
		}
	}
	return 0
}

// filtered reports whether the file at lp is of a session that goes up filtered, one of its tasks too.
func (s *Sync) filtered(lp string) bool { return s.sessionOf(lp).Filtered }

// sessionOf is the record of the session that the file at lp belongs to, one of its tasks too; an empty one for a file of none.
func (s *Sync) sessionOf(lp string) sessRec {
	class, rest, _ := strings.Cut(lp, "/")
	sid, _, ok := strings.Cut(rest, "/")
	if r := s.st.Sessions[sid]; ok && (class == "sessions" || class == "tasks") && r != nil {
		return *r
	}
	return sessRec{}
}

// filter is data in its stored form without what looks like a key. cut says that a value before data was replaced, and
// after it whether one was up to its end: from there on the thinking blocks go, which are signed for the text before them.
func (s *Sync) filter(ctx context.Context, lp string, data []byte, cut *bool) ([]byte, error) {
	if path.Ext(lp) != ".jsonl" || IsToolResult(lp) {
		out, err := s.tok.TokenizeFile(lp, data)
		if err != nil {
			return nil, err
		}
		if IsToolResult(lp) {
			if text, n := ReplaceKeysText(string(out)); n > 0 {
				return []byte(text), nil
			}
			return out, nil
		}
		out, _ = ReplaceKeys(out)
		return out, nil
	}
	var out bytes.Buffer
	out.Grow(len(data))
	for len(data) > 0 {
		if ctx.Err() != nil {
			return nil, ctxError(ctx)
		}
		end := len(data)
		if end > filterBlock {
			if i := bytes.IndexByte(data[filterBlock:], '\n'); i >= 0 {
				end = filterBlock + i + 1
			}
		}
		block, err := s.tok.TokenizeFile(lp, data[:end])
		if err != nil {
			return nil, err
		}
		data = data[end:]
		for line := range bytes.Lines(block) {
			text := bytes.TrimSuffix(line, []byte("\n"))
			kept, _ := ReplaceKeys(text)
			if *cut = *cut || bytes.Contains(kept, []byte(secretTokenPre)); *cut {
				kept = withoutThinking(kept)
			}
			out.Write(kept)
			out.Write(line[len(text):])
		}
	}
	return out.Bytes(), nil
}

// logical is the stored form of the file of a session at lp; cut is as in filter.
func (s *Sync) logical(lp string, data []byte, cut *bool) ([]byte, error) {
	if !s.filtered(lp) {
		return s.tok.TokenizeFile(lp, data)
	}
	return s.filter(context.Background(), lp, data, cut)
}

// contentOf is the file f of a session, which info is about, in its stored form. nil: the session goes up filtered, and f, no
// file that the agent writes for itself, has a key in it or in its name. So it stays here (state.md §13.3): with a
// placeholder in it, a copy of a file from before an edit would be put back broken. cwd is the folder of the session.
func (s *Sync) contentOf(ctx context.Context, f contract.StateFile, info fs.FileInfo, cwd string, filtered bool) (*content, error) {
	if filtered && s.hasKeyText([]byte(f.LogicalPath)) {
		return nil, nil
	}
	if f.Tokenize || secretsOnly(f.LogicalPath) {
		data, err := s.devReadFile(f.DevicePath)
		if err != nil {
			return nil, err
		}
		s.keepOutIn(ctx, cwd, data, path.Ext(f.LogicalPath) == ".jsonl" && !IsToolResult(f.LogicalPath)) // a helper reads files too
		if cut := false; filtered {
			data, err = s.filter(ctx, f.LogicalPath, data, &cut)
		} else {
			data, err = s.tok.TokenizeFile(f.LogicalPath, data)
		}
		if err != nil {
			return nil, err
		}
		return memContent(data), nil
	}
	open := func() (*os.File, error) { return s.devOpen(f.DevicePath) }
	if filtered {
		if key, err := s.hasKeyFile(ctx, open); key || err != nil {
			return nil, err
		}
	}
	c, err := fileContent(open)
	if err != nil || !filtered {
		return c, err
	}
	if now, err := s.devLstat(f.DevicePath); err != nil || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
		return nil, contract.Errorf(contract.CodeInvalidState, "%s changes just now", f.LogicalPath)
	}
	return c, nil
}

// hasKeyText reports whether text has a value of this computer's .env files in it, or what looks like a key.
func (s *Sync) hasKeyText(text []byte) bool { return !bytes.Equal(s.withoutKeys(text), text) }

// hasKeyFile is hasKeyText for a whole file, a text or not.
func (s *Sync) hasKeyFile(ctx context.Context, open func() (*os.File, error)) (bool, error) {
	f, err := open()
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, 0, filterBlock+filterOverlap)
	for {
		if ctx.Err() != nil {
			return false, ctxError(ctx)
		}
		n, err := io.ReadFull(f, buf[len(buf):cap(buf)])
		if buf = buf[:len(buf)+n]; s.hasKeyText(buf) {
			return true, nil
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		buf = append(buf[:0], buf[len(buf)-filterOverlap:]...)
	}
}

// withoutThinking is a line of a conversation without its thinking and redacted_thinking blocks. The record stays, also
// with an empty list, since the ones after it name it.
func withoutThinking(line []byte) []byte {
	if !bytes.Contains(line, []byte(`thinking"`)) {
		return line
	}
	var rec struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	var blocks, kept []json.RawMessage
	if json.Unmarshal(line, &rec) != nil || json.Unmarshal(rec.Message.Content, &blocks) != nil {
		return line
	}
	for _, b := range blocks {
		var t struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(b, &t) != nil || t.Type != "thinking" && t.Type != "redacted_thinking" {
			kept = append(kept, b)
		}
	}
	at := bytes.LastIndex(line, rec.Message.Content)
	if len(kept) == len(blocks) || at < 0 {
		return line
	}
	out := append([]byte{}, line[:at]...)
	out = append(append(append(out, '['), bytes.Join(asBytes(kept), []byte(","))...), ']')
	return append(out, line[at+len(rec.Message.Content):]...)
}

func asBytes(list []json.RawMessage) [][]byte {
	out := make([][]byte, len(list))
	for i, m := range list {
		out[i] = m
	}
	return out
}

// keepSent is mine, a copy of a conversation in its stored form, with each line at its beginning as it was sent. What
// counts as a secret changes with the files of the owner: a line from before must not become another one because of it,
// or this copy would count as one that somebody changed, and a value could go up that was kept back.
func keepSent(mine, sent []byte) []byte {
	if bytes.HasPrefix(mine, sent) {
		return mine
	}
	var out []byte
	rest, changed := mine, false
	for len(rest) > 0 && len(sent) > 0 {
		a, b := firstLine(rest), firstLine(sent)
		if !bytes.Equal(a, b) {
			if !alike(a, b) && !alike(withoutThinking(a), b) && !alike(a, withoutThinking(b)) {
				break
			}
			changed = true
		}
		out = append(out, b...)
		rest, sent = rest[len(a):], sent[len(b):]
	}
	if !changed {
		return mine
	}
	return append(out, rest...)
}

func firstLine(b []byte) []byte {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[:i+1]
	}
	return b
}

// escapedSecret is how a placeholder that is text here goes up (Tokenizer.escape).
const escapedSecret = contract.PathTokenEscape + "SECRET:"

const secretTokenLen = len(secretTokenPre) + 8 + len("@@")

// alike reports whether two lines are the same but for placeholders: where one has a value, the other has its placeholder.
func alike(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if !bytes.Contains(a, []byte("SECRET:")) && !bytes.Contains(b, []byte("SECRET:")) {
		return false
	}
	as, aok := scanJSON(a)
	bs, bok := scanJSON(b)
	if !aok || !bok {
		return alikeText(string(a), string(b))
	}
	if len(as) != len(bs) {
		return false
	}
	i, j := 0, 0
	for k := range as {
		if !bytes.Equal(a[i:as[k].start], b[j:bs[k].start]) ||
			!alikeText(decodeJSONString(a[as[k].start:as[k].end], as[k].escaped), decodeJSONString(b[bs[k].start:bs[k].end], bs[k].escaped)) {
			return false
		}
		i, j = as[k].end, bs[k].end
	}
	return bytes.Equal(a[i:], b[j:])
}

func alikeText(a, b string) bool {
	if a == b {
		return true
	}
	a, b = strings.ReplaceAll(a, escapedSecret, secretTokenPre), strings.ReplaceAll(b, escapedSecret, secretTokenPre)
	for a != b {
		n := 0
		for n < len(a) && n < len(b) && a[n] == b[n] {
			n++
		}
		// A value can begin as its placeholder does: the placeholder may begin before the difference.
		k := n
		for ; k >= 0 && !strings.HasPrefix(a[k:], secretTokenPre) && !strings.HasPrefix(b[k:], secretTokenPre); k-- {
			if n-k == secretTokenLen {
				return false
			}
		}
		if k < 0 {
			return false
		}
		a, b = a[k:], b[k:]
		if !strings.HasPrefix(a, secretTokenPre) {
			a, b = b, a
		}
		if len(a) < secretTokenLen {
			return false
		}
		token := a[:secretTokenLen]
		a = a[secretTokenLen:]
		end := valueOf(token, a, b)
		if end < 0 {
			return false
		}
		b = b[end:]
	}
	return true
}

// valueOf is the length of the value at the start of b whose placeholder token is, when after comes behind it; -1: none.
func valueOf(token, after, b string) int {
	if after == "" {
		if SecretToken(b) == token {
			return len(b)
		}
		return -1
	}
	const window, more = 32, len(tokenPrefix) - 1 // that many further, a placeholder that begins in the window is seen whole
	next, longest := after[:min(len(after), window)], 16<<10
	if i := strings.Index(after[:min(len(after), window+more)], tokenPrefix); i >= 0 && i < len(next) {
		next, longest = next[:i], 1<<10
	}
	for end := 1; end <= min(len(b), longest); end++ {
		rest, same := b[end:min(len(b), end+len(next)+more)], next
		if i := strings.Index(rest, tokenPrefix); i >= 0 && i < len(next) {
			same = next[:i] // there the other line can have a value
		}
		if strings.HasPrefix(rest, same) && SecretToken(b[:end]) == token {
			return end
		}
	}
	return -1
}
