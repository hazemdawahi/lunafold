package sync

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Getting a file of several pieces (state.md §5.5): what a cut download left and what the disk has at the path already is not
// fetched again. A piece from the disk counts only by the hash of the bytes that are written.

// partPrefix begins the name of the temp file of such a download. The name is the same for every try, so the next one goes on in
// it, and another one for each device: two of them can have one folder (a shared disk), and neither writes into the other's file.
const partPrefix = tmpPrefix + "part-"

func partName(device, name string) string {
	h := sha256.Sum256([]byte(device + "\n" + name))
	return partPrefix + hex.EncodeToString(h[:16])
}

func isPart(name string) bool { return strings.HasPrefix(name, partPrefix) }

// downloadMax bounds one request for contents, also while bytes still come (a variable so tests can shorten it).
var downloadMax = contract.DownloadRequestMaxS * time.Second

// forContents is the context of one request for contents: it ends when nothing comes any more (stallWatch), when it keeps failing
// for opTimeout, and after downloadMax in any case (files-api.md §1).
func forContents(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(withRetryLimit(ctx, opTimeout), downloadMax)
}

// writeFile creates or replaces rel by writing a temp file in the same directory and renaming it over the target (state.md §5.4).
// check sees the target's stat right before the rename; an error from it aborts. mtimeMs (if > 0) becomes the file's modification
// time.
func (l *localFS) writeFile(rel string, exec bool, mtimeMs int64, write func(w io.Writer) error, check func(cur localStat) error) (localStat, error) {
	return l.writeTemp(rel, tempName(), exec, mtimeMs, func(f *os.File) error { return write(f) }, check, func(error) bool { return false })
}

// downloadParts is download for a file of several pieces.
func (e *engine) downloadParts(ctx context.Context, j *dlJob, mtimeMs int64, check func(localStat) error) (localStat, error) {
	from := cmp.Or(j.from, j.name)
	some := false // a whole piece is in the temp file
	var last error
	return e.fs.writeTemp(j.name, partName(e.deviceID(), baseOf(from)), j.it.entry.Exec, mtimeMs, func(f *os.File) error {
		if st, err := f.Stat(); err == nil && st.Size() >= j.it.entry.Chunks[0].Size {
			some = true // an earlier try left it: it stays too when this one ends before its first look (a round that gives way)
		}
		return e.fillPart(ctx, f, from, j.it.entry.Chunks, &some)
	}, func(cur localStat) error {
		last = check(cur)
		return last
	}, func(err error) bool { return some && !noSpace(err) && !noSpace(last) })
}

// fillPart makes f the file that chunks describe: with what is in it already, with the pieces of the file from, and with what the
// router sends for the rest. some is set once one piece is whole.
func (e *engine) fillPart(ctx context.Context, f *os.File, from string, chunks []contract.Chunk, some *bool) error {
	w := downloadWriter(f)
	buf := make([]byte, contract.ChunkMaxBytes)
	var off int64
	for _, c := range chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		known := c.Size > 0 && c.Size <= contract.ChunkMaxBytes
		if !known || !hasPiece(f, off, buf[:c.Size], c.SHA256) {
			if _, err := f.Seek(off, io.SeekStart); err != nil {
				return err
			}
			var err error
			if known && e.pieceHere(from, off, buf[:c.Size], c.SHA256) {
				_, err = w.Write(buf[:c.Size])
			} else {
				err = e.writeChunks(ctx, w, []contract.Chunk{c})
			}
			if err != nil {
				return err
			}
		}
		*some = true
		off += c.Size
	}
	return f.Truncate(off) // an earlier version was longer
}

// hasPiece reads the piece at off of r into buf, and reports whether it has the hash sha.
func hasPiece(r io.ReaderAt, off int64, buf []byte, sha string) bool {
	n, _ := r.ReadAt(buf, off)
	return n == len(buf) && contract.SHA256Hex(buf) == sha
}

// pieceHere is hasPiece for the file name of the space. The file is open for this one piece only: on a Windows PC no program saves
// over an open one.
func (e *engine) pieceHere(name string, off int64, buf []byte, sha string) bool {
	f, st, err := e.fs.openFile(name)
	if err != nil {
		return false
	}
	defer f.Close()
	return off+int64(len(buf)) <= st.Size && hasPiece(f, off, buf, sha)
}
