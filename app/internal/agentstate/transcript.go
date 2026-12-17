package agentstate

import (
	"bytes"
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

// updateMirror brings the mirror of sessionID up to the local transcript at localPath (only its
// first limit bytes when limit > 0). It reports whether the mirror changed and whether it was
// rewritten (not a pure append).
func (s *Sync) updateMirror(sessionID, localPath string, limit int64) (changed, rewritten bool, err error) {
	r := s.session(sessionID)
	t := &r.Transcript
	f, err := s.devOpen(localPath)
	if err != nil {
		return false, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, false, err
	}
	size := st.Size()
	if limit > 0 && limit < size {
		size = limit
	}
	mirror := s.mirrorPath(sessionID)
	if ms, err := os.Stat(mirror); t.LocalPath == localPath && err == nil && ms.Size() == t.LogicalSize && size >= t.LocalSize {
		if h, err := tailHash(f, t.LocalSize); err == nil && h == t.LocalTailHash {
			if size == t.LocalSize {
				return false, false, nil
			}
			buf := make([]byte, size-t.LocalSize)
			if _, err := f.ReadAt(buf, t.LocalSize); err != nil && !errors.Is(err, io.EOF) {
				return false, false, err
			}
			fresh := completePrefix(buf)
			if len(fresh) == 0 {
				return false, false, nil
			}
			logical, err := s.tok.TokenizeFile(transcriptLP(sessionID), fresh)
			if err != nil {
				return false, false, err
			}
			if err := s.appendMirror(sessionID, logical); err != nil {
				return false, false, err
			}
			t.LocalSize += int64(len(fresh))
			if t.LocalTailHash, err = tailHash(f, t.LocalSize); err != nil {
				return false, false, err
			}
			return true, false, nil
		}
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, size), data); err != nil {
		return false, false, err
	}
	data = completePrefix(data)
	logical, err := s.tok.TokenizeFile(transcriptLP(sessionID), data)
	if err != nil {
		return false, false, err
	}
	if t.LocalPath == localPath && t.LogicalSize == int64(len(logical)) && t.LocalSize == int64(len(data)) {
		if old, err := os.ReadFile(mirror); err == nil && bytes.Equal(old, logical) {
			t.LocalTailHash = bytesTailHash(data)
			return false, false, nil
		}
	}
	if err := s.setMirror(sessionID, logical); err != nil {
		return false, false, err
	}
	t.LocalPath, t.LocalSize, t.LocalTailHash = localPath, int64(len(data)), bytesTailHash(data)
	return true, true, nil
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

// openCompaction returns the offset of a compact_boundary record among the last lines of a
// logical transcript that has no isCompactSummary record after it (-1 when none, CR-8).
func openCompaction(logical []byte) int64 {
	end := len(logical)
	for lines := 0; end > 0 && lines < 256; lines++ {
		start := bytes.LastIndexByte(logical[:end-1], '\n') + 1
		line := logical[start:end]
		switch {
		case bytes.Contains(line, []byte(`"isCompactSummary":true`)):
			return -1
		case bytes.Contains(line, []byte(`"compact_boundary"`)):
			var rec struct {
				Type    string `json:"type"`
				Subtype string `json:"subtype"`
			}
			if json.Unmarshal(line, &rec) == nil && rec.Type == "system" && rec.Subtype == "compact_boundary" {
				return int64(start)
			}
		}
		end = start
	}
	return -1
}

// compactionWait is how long a flush waits for the summary after an open compaction (handoff.md
// §2.1 R4: "waits up to 5 s").
const compactionWait = 5 * time.Second
