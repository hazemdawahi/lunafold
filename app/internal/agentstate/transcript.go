package agentstate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The transcript mirror (state.md §15.4): the logical (tokenized) copy of a session transcript up
// to the local file's last complete line, with its chunks and CRC kept incrementally.

// tailHash is the SHA-256 of the last min(65536, size) bytes before size.
func tailHash(r io.ReaderAt, size int64) (string, error) {
	n := max(min(size, 65536), 0)
	buf := make([]byte, n)
	if n > 0 {
		if k, err := r.ReadAt(buf, size-n); int64(k) < n {
			if err == nil || errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

func bytesTailHash(b []byte) string {
	h, _ := tailHash(bytes.NewReader(b), int64(len(b)))
	return h
}

// completePrefix is b up to and including its last newline.
func completePrefix(b []byte) []byte {
	i := bytes.LastIndexByte(b, '\n')
	return b[:i+1]
}

// takeable is what a device takes of b, the next bytes of a transcript: its complete lines, up to an
// open compaction (state.md §15.4). open reports one.
func takeable(b []byte) (lines []byte, open bool) {
	lines = completePrefix(b)
	if off := openCompaction(lines); off >= 0 {
		return lines[:off], true
	}
	return lines, false
}

// updateMirror brings the mirror of sessionID up to the local transcript at localPath, without an
// open compaction at its end: open reports one. Everything that is stored, branched or sent as
// events comes from the mirror, so none of them holds half a compaction (D-409).
func (s *Sync) updateMirror(sessionID, localPath string) (open bool, err error) {
	r := s.session(sessionID)
	t := &r.Transcript
	f, err := s.devOpen(localPath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !r.Filtered && t.RemoteVersion == 0 { // one that went on just now can be an old one too
		if err := s.noteOld(sessionID, st.ModTime().UnixMilli(), firstTime(io.NewSectionReader(f, 0, st.Size()))); err != nil {
			return false, err
		}
	}
	defer func() {
		if err == nil {
			r.LookSize, r.LookTime = st.Size(), st.ModTime().UnixNano()
		}
	}()
	s.keepOut(context.Background(), r.Cwd)
	size := st.Size()
	mirror := s.mirrorPath(sessionID)
	if ms, err := os.Stat(mirror); t.LocalPath == localPath && err == nil && ms.Size() == t.LogicalSize && size >= t.LocalSize {
		if h, err := tailHash(f, t.LocalSize); err == nil && h == t.LocalTailHash {
			if size == t.LocalSize {
				return false, nil
			}
			buf := make([]byte, size-t.LocalSize)
			if _, err := f.ReadAt(buf, t.LocalSize); err != nil && !errors.Is(err, io.EOF) {
				return false, err
			}
			fresh, open := takeable(buf)
			if len(fresh) == 0 {
				return open, nil
			}
			s.addFolder(s.cwdOf(fresh)) // a session can move to another folder
			s.keepOutNamed(context.Background(), r.Cwd, fresh)
			logical, err := s.logical(transcriptLP(sessionID), fresh, &r.Cut)
			if err != nil {
				return false, err
			}
			if err := s.appendMirror(sessionID, logical); err != nil {
				return false, err
			}
			t.LocalSize += int64(len(fresh))
			if t.LocalTailHash, err = tailHash(f, t.LocalSize); err != nil {
				return false, err
			}
			return open, nil
		}
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, size), data); err != nil {
		return false, err
	}
	data, open = takeable(data)
	cut := false
	s.addFolder(s.cwdOf(data)) // no pass may have seen the session yet
	s.keepOutNamed(context.Background(), r.Cwd, data)
	logical, err := s.logical(transcriptLP(sessionID), data, &cut)
	if err != nil {
		return false, err
	}
	if before, err := os.ReadFile(mirror); err == nil {
		logical = keepSent(logical, before)
	}
	if err := s.setMirror(sessionID, logical); err != nil {
		return false, err
	}
	r.Cut = cut
	t.LocalPath, t.LocalSize, t.LocalTailHash = localPath, int64(len(data)), bytesTailHash(data)
	return open, nil
}

// cwdOf is the folder that lines of a transcript name last, "" for none.
func (s *Sync) cwdOf(lines []byte) string {
	if p, ok := s.adapter.(Placer); ok {
		return p.TranscriptCwd(lines)
	}
	return ""
}

func transcriptLP(sessionID string) string { return "sessions/" + sessionID + "/transcript.jsonl" }

// setMirror replaces the mirror and recomputes its chunks.
func (s *Sync) setMirror(sessionID string, logical []byte) error {
	if err := writeAtomic(s.mirrorPath(sessionID), logical, 0o600); err != nil {
		return err
	}
	t := &s.session(sessionID).Transcript
	c := memContent(logical)
	t.Chunks, t.CRC, t.LogicalSize = c.chunks, c.crc, c.size
	return nil
}

// appendMirror appends complete logical lines and re-chunks from the last chunk boundary.
func (s *Sync) appendMirror(sessionID string, logical []byte) error {
	t := &s.session(sessionID).Transcript
	f, err := os.OpenFile(s.mirrorPath(sessionID), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(logical); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	keep := t.LogicalSize / contract.WorkerChunkBytes
	from := keep * contract.WorkerChunkBytes
	newSize := t.LogicalSize + int64(len(logical))
	tail := make([]byte, newSize-from)
	mf, err := os.Open(s.mirrorPath(sessionID))
	if err != nil {
		return err
	}
	defer mf.Close()
	if _, err := mf.ReadAt(tail, from); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	chunks := append([]contract.Chunk(nil), t.Chunks[:min(int(keep), len(t.Chunks))]...)
	for off := int64(0); off < int64(len(tail)); off += contract.WorkerChunkBytes {
		end := min(off+contract.WorkerChunkBytes, int64(len(tail)))
		sum := sha256.Sum256(tail[off:end])
		chunks = append(chunks, contract.Chunk{SHA256: hex.EncodeToString(sum[:]), Size: end - off})
	}
	t.Chunks, t.CRC, t.LogicalSize = chunks, crc32.Update(t.CRC, crc32.IEEETable, logical), newSize
	return nil
}

// mirrorContent is the mirror as upload content.
func (s *Sync) mirrorContent(sessionID string) *content {
	t := s.session(sessionID).Transcript
	c := &content{path: s.mirrorPath(sessionID), size: t.LogicalSize, chunks: t.Chunks, crc: t.CRC}
	for i := range t.Chunks {
		c.offsets = append(c.offsets, int64(i)*contract.WorkerChunkBytes)
	}
	return c
}

// openCompaction is where an open compaction begins in complete lines of a transcript, or -1
// (state.md §15.4): a compact_boundary with neither a summary nor an assistant record after it. The
// lines before it do not end in one either: of two open ones in a row, it is the first.
func openCompaction(lines []byte) int {
	open := -1
	if !bytes.Contains(lines, []byte(`"compact_boundary"`)) {
		return open // as nearly always: no line is parsed
	}
	for end := len(lines); end > 0; {
		start := bytes.LastIndexByte(lines[:end-1], '\n') + 1
		var rec struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
			Summary bool   `json:"isCompactSummary"`
		}
		_ = json.Unmarshal(lines[start:end], &rec) // a line that is no record ends nothing
		switch {
		case rec.Summary, rec.Type == "assistant":
			return open
		case rec.Type == "system" && rec.Subtype == "compact_boundary":
			open = start
		}
		end = start
	}
	return open
}

// compactionWait is how long a flush waits for the end of an open compaction (handoff.md §2.1 R4:
// "waits up to 5 s").
const compactionWait = 5 * time.Second
