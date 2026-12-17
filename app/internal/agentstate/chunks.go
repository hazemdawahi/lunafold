package agentstate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"hash/crc32"
	"io"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Chunking (D-76): a file of at most SingleChunkMaxBytes is one chunk (an empty file none); a larger
// one is cut into fixed WorkerChunkBytes chunks. CRC-32 (IEEE) covers the whole file.

func chunkSize(total int64) int64 {
	if total <= contract.SingleChunkMaxBytes {
		return total
	}
	return contract.WorkerChunkBytes
}

// content is file content to upload: in memory, or a local file read by range.
type content struct {
	data   []byte // nil: read from open, else from path (the syncer's own files)
	path   string
	open   func() (*os.File, error)
	size   int64
	chunks []contract.Chunk
	crc    uint32
	// offsets[i] is where chunks[i] starts.
	offsets []int64
}

func (c *content) contentID() string { return contract.ContentID(c.chunks) }

// memContent chunks bytes held in memory.
func memContent(data []byte) *content {
	c := &content{data: data, size: int64(len(data)), crc: crc32.ChecksumIEEE(data)}
	cs := chunkSize(c.size)
	for off := int64(0); off < c.size; off += cs {
		end := min(off+cs, c.size)
		sum := sha256.Sum256(data[off:end])
		c.chunks = append(c.chunks, contract.Chunk{SHA256: hex.EncodeToString(sum[:]), Size: end - off})
		c.offsets = append(c.offsets, off)
	}
	return c
}

// fileContent chunks a local file by streaming it.
func fileContent(open func() (*os.File, error)) (*content, error) {
	f, err := open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	c := &content{open: open, size: st.Size()}
	cs := chunkSize(c.size)
	buf := make([]byte, cs)
	var off int64
	for off < c.size {
		n := min(cs, c.size-off)
		if _, err := io.ReadFull(f, buf[:n]); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(buf[:n])
		c.crc = crc32.Update(c.crc, crc32.IEEETable, buf[:n])
		c.chunks = append(c.chunks, contract.Chunk{SHA256: hex.EncodeToString(sum[:]), Size: n})
		c.offsets = append(c.offsets, off)
		off += n
	}
	return c, nil
}

// blobs are the BlobSources of the chunks whose hashes are in want.
func (c *content) blobs(want map[string]bool) []contract.BlobSource {
	var out []contract.BlobSource
	seen := map[string]bool{}
	for i, ch := range c.chunks {
		if !want[ch.SHA256] || seen[ch.SHA256] {
			continue
		}
		seen[ch.SHA256] = true
		off, size := c.offsets[i], ch.Size
		open := func() (io.ReadCloser, error) {
			if c.data != nil {
				return io.NopCloser(bytes.NewReader(c.data[off : off+size])), nil
			}
			openFile := c.open
			if openFile == nil {
				openFile = func() (*os.File, error) { return os.Open(c.path) }
			}
			f, err := openFile()
			if err != nil {
				return nil, err
			}
			return struct {
				io.Reader
				io.Closer
			}{io.NewSectionReader(f, off, size), f}, nil
		}
		out = append(out, contract.BlobSource{SHA256: ch.SHA256, Size: size, Open: open})
	}
	return out
}
