package sync

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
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

// partOf is the temp file for a download of the file name of the space.
func (e *engine) partOf(name string) string {
	return joinPath(parentOf(name), partName(e.deviceID(), baseOf(name)))
}

// partSize is the room that what a cut download left of en has on the disk already.
func (e *engine) partSize(en contract.Entry) int64 {
	if len(en.Chunks) < 2 {
		return 0
	}
	st, err := e.fs.lstat(e.partOf(e.localPath(en.Path)))
	if err != nil || st.Kind != kindFile {
		return 0
	}
	return min(st.Size, en.Size)
}

// begunPiece is what a request that was cut brought of a piece. It lies at the piece's place in the temp file.
type begunPiece struct {
	sha       string
	off, came int64
}

// hasBegun reports whether a cut request left something of the file of j, so that its next one goes on there.
func (e *engine) hasBegun(j *dlJob) bool {
	_, ok := e.begun.Load(e.partOf(cmp.Or(j.from, j.name)))
	return ok
}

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

// downloadParts is download for a file that is fetched by itself.
func (e *engine) downloadParts(ctx context.Context, j *dlJob, mtimeMs int64, check func(localStat) error) (localStat, error) {
	from := cmp.Or(j.from, j.name)
	some := false // something came, now or for an earlier try, also when this one ends before its first look (a round that gives way)
	var last error
	return e.fs.writeTemp(j.name, baseOf(e.partOf(from)), j.it.entry.Exec, mtimeMs, func(f *os.File) error {
		err := e.fillPart(ctx, f, from, j.it.entry.Chunks)
		st, serr := f.Stat()
		some = serr == nil && st.Size() > 0
		return err
	}, func(cur localStat) error {
		last = check(cur)
		return last
	}, func(err error) bool { return some && !fromDisk(err) && !noSpace(last) })
}

// fromDisk reports an error of the disk, such as a full one or one that failed to write. The system can go on showing bytes that such a
// disk never took, with the right hash, and the next fsync says nothing of them: what they are in is never used again.
func fromDisk(err error) bool { return errors.As(err, new(syscall.Errno)) }

// fillPart makes f the file that chunks describe: with what is in it already, with the pieces of the file from, and with what the
// router sends for the rest.
func (e *engine) fillPart(ctx context.Context, f *os.File, from string, chunks []contract.Chunk) error {
	w := downloadWriter(f)
	buf := make([]byte, contract.ChunkMaxBytes)
	var off int64
	for _, c := range chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		known := c.Size > 0 && c.Size <= contract.ChunkMaxBytes
		var err error
		switch {
		case known && hasPiece(f, off, buf[:c.Size], c.SHA256):
			e.downloaded.Add(c.Size) // reading a big file is progress too
		case known && e.pieceHere(from, off, buf[:c.Size], c.SHA256):
			if _, err = f.Seek(off, io.SeekStart); err == nil {
				_, err = w.Write(buf[:c.Size])
			}
			e.downloaded.Add(c.Size)
		default:
			err = e.getPiece(ctx, f, w, e.partOf(from), off, buf, c)
		}
		if err != nil {
			return err
		}
		off += c.Size
	}
	return f.Truncate(off) // an earlier version was longer
}

// getPiece has the router's piece c written at off of f, the temp file part, through w. What a cut request brought of it is there already,
// and only the rest is asked for. It too counts only by the hash of the whole piece.
func (e *engine) getPiece(ctx context.Context, f *os.File, w io.Writer, part string, off int64, buf []byte, c contract.Chunk) error {
	left, _ := e.begun.LoadAndDelete(part)
	was, _ := left.(begunPiece)
	cut := was.sha == c.SHA256 && was.off == off
	n := 0
	if cut {
		n, _ = f.ReadAt(buf[:was.came], off)
	}
	fetch := func() error {
		if _, err := f.Seek(off+int64(n), io.SeekStart); err != nil {
			return err
		}
		came, err := restOfPiece(ctx, e.s.deps.Storage, w, c, buf[:n])
		e.downloaded.Add(came)
		n += int(came)
		return err
	}
	begun := n > 0
	err := fetch()
	if begun && err != nil && ctx.Err() == nil && !endsRound(err) && !fromDisk(err) {
		n = 0 // what was there is something else: all of it comes
		err = fetch()
	}
	if err != nil && (n > 0 || cut) && int64(n) < c.Size && c.Size <= contract.ChunkMaxBytes {
		e.begun.Store(part, begunPiece{c.SHA256, off, int64(n)})
	}
	return err
}

// restOfPiece writes the piece c into w, but for its beginning begun, which is there already. The hash of all of it is looked at.
func restOfPiece(ctx context.Context, st contract.Storage, w io.Writer, c contract.Chunk, begun []byte) (int64, error) {
	cctx, cancel := forContents(ctx)
	defer cancel()
	var rest *contract.ByteRange
	if len(begun) > 0 {
		rest = &contract.ByteRange{Offset: int64(len(begun))}
	}
	rc, err := st.GetBlob(cctx, c.SHA256, rest)
	if err != nil {
		return 0, err
	}
	if rest != nil {
		v := &verifyingReader{rc: rc, h: sha256.New(), want: c.SHA256}
		v.h.Write(begun)
		rc = v
	}
	n, err := io.Copy(w, rc)
	cerr := rc.Close()
	switch {
	case err != nil:
		return n, err
	case cerr != nil:
		return n, cerr
	case int64(len(begun))+n != c.Size:
		return n, contract.NewError(contract.CodeDigestMismatch, "blob "+c.SHA256+" has the wrong size").
			WithDetails(map[string]any{"sha256": c.SHA256})
	}
	return n, nil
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
