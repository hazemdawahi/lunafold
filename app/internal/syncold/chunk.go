package sync

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errFileChanged: a local file changed while it was read; the scanner retries after the debounce.
var errFileChanged = errors.New("file changed while reading")

// Digest describes a file's content in the one chunking profile of state.md §2.3 (D-76).
type Digest struct {
	Size      int64
	Chunks    []contract.Chunk
	CRC32     string
	ContentID string
}

// chunkLen is the chunk size for a file of size bytes: one chunk up to singleChunkMaxBytes, else
// fixed workerChunkBytes chunks with a shorter last one.
func chunkLen(size int64) int64 {
	if size <= contract.SingleChunkMaxBytes {
		return max(size, 1)
	}
	return contract.WorkerChunkBytes
}

// digestReader reads exactly size bytes from r and returns their digest; any other length (the
// file changed while it was read) is errFileChanged.
func digestReader(r io.Reader, size int64) (Digest, error) {
	d := Digest{Size: size, Chunks: []contract.Chunk{}}
	crc := crc32.NewIEEE()
	clen := chunkLen(size)
	buf := make([]byte, min(clen, contract.SingleChunkMaxBytes))
	for left := size; left > 0; {
		n := min(clen, left)
		h := sha256.New()
		got, err := io.CopyBuffer(io.MultiWriter(h, crc), io.LimitReader(r, n), buf)
		if err != nil {
			return Digest{}, err
		}
		if got != n {
			return Digest{}, errFileChanged
		}
		d.Chunks = append(d.Chunks, contract.Chunk{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n})
		left -= n
	}
	var one [1]byte
	if k, _ := r.Read(one[:]); k > 0 {
		return Digest{}, errFileChanged
	}
	d.CRC32 = contract.CRC32Hex(crc.Sum32())
	d.ContentID = contract.ContentID(d.Chunks)
	return d, nil
}

// digestBytes is the digest of in-memory content.
func digestBytes(b []byte) Digest {
	d, _ := digestReader(bytes.NewReader(b), int64(len(b)))
	return d
}

// chunkOffset returns the byte offset of chunk i of a chunk list.
func chunkOffset(chunks []contract.Chunk, i int) int64 {
	var off int64
	for _, c := range chunks[:i] {
		off += c.Size
	}
	return off
}
