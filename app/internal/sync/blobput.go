package sync

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	gosync "sync"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// uploadBlobs stores the chunks of batch that the router lacks before a commit names them (state.md
// §2.2): the missing check, then the puts (send). It returns the batch as it went up: a file that
// changed since the scan as it is now, and without those that have to wait (leave).
//
// Only the check is bounded by opTimeout. The puts get the round's context: one deadline for all
// the pieces cut a large file on a slow link again and again, and the router stores nothing of a
// request that was cut, so the same pieces started over in every round (D-99, D-322). The round
// still ends when the router is away: a put that keeps failing is given up opTimeout after its
// first failed attempt (withRetryLimit), and every attempt has the client's no-progress limit.
//
// When the check and the puts took longer than blobRecheckAfterMs by the wall clock (the device
// slept in the middle of them), the check runs again before the caller commits, also when it found
// nothing missing: the router's cleanup may have removed chunks that no entry names yet.
func (e *engine) uploadBlobs(ctx context.Context, batch []change) ([]change, error) {
	if e.sending != nil {
		return e.uploadFirst(ctx, batch)
	}
	ctx = contract.WithUpload(ctx, true) // only a first copy can wait (state.md §2.5)
	for {
		hashes := hashesOf(batch)
		if len(hashes) == 0 {
			return batch, nil
		}
		checked := e.clock().Now().Round(0) // wall time: Round drops the reading that stands still in a suspend
		list, err := e.askMissing(ctx, hashes)
		if err == nil && len(list) > 0 {
			batch = e.putAside(batch, list, false)
			missing := make(map[string]bool, len(list))
			for _, h := range list {
				missing[h] = true
			}
			batch, err = e.send(withRetryLimit(ctx, opTimeout), batch, missing)
			if contract.IsRouterFull(err) && !e.handing {
				if list, err = e.askMissing(ctx, hashesOf(batch)); err == nil {
					batch = e.putAside(batch, list, true) // nothing is missing of what is left
					continue
				}
			}
		}
		if err != nil || e.clock().Now().Round(0).Sub(checked) < contract.BlobRecheckAfterMs*time.Millisecond {
			return batch, err
		}
		e.log.Info("the check is older than blobRecheckAfterMs; checking the chunks again", "chunks", len(hashes))
	}
}

// chunksOf are the chunks of the files that batch puts.
func chunksOf(batch []change) (list []contract.Chunk) {
	for _, c := range batch {
		if c.op == contract.OpPut && c.kind == contract.EntryFile {
			list = append(list, c.digest.Chunks...)
		}
	}
	return list
}

func hashesOf(batch []change) (list []string) {
	for _, ch := range chunksOf(batch) {
		list = append(list, ch.SHA256)
	}
	return list
}

// send puts the missing chunks of batch, uploadConcurrency requests at a time: the small files as they
// are right before their request (reread), many to a request, then the larger ones chunk by chunk. No
// file that changes meanwhile fails the round (state.md §4.1). Only the requests that run are in memory.
// Every request asks the rules as they are on the disk then: the owner may have saved one since the batch began.
func (e *engine) send(ctx context.Context, batch []change, missing map[string]bool) ([]change, error) {
	type piece struct {
		file int
		src  contract.BlobSource
	}
	out := slices.Clone(batch)
	var small []int
	var pieces []piece
	for i, c := range out {
		if c.op != contract.OpPut || c.kind != contract.EntryFile {
			continue
		}
		var off int64
		for _, ch := range c.digest.Chunks {
			switch {
			case !missing[ch.SHA256]:
			case c.digest.Size <= contract.BlobBatchItemMaxBytes: // one chunk
				small = append(small, i)
			default:
				pieces = append(pieces, piece{i, contract.BlobSource{SHA256: ch.SHA256, Size: ch.Size, Open: e.chunkOpener(c.name, off, ch.Size)}})
			}
			off += ch.Size
		}
	}

	// mu guards the rest, and what reading a file uses of the engine, whose goroutine waits here meanwhile.
	var mu gosync.Mutex
	waits, home := map[int]bool{}, map[int]bool{} // the files that leave the batch: for a later round, or for good
	e.blamed = nil
	put := func(err error, files ...int) error { // notes whose piece the router refused, but not what a refusal cut
		if ce := (*contract.Error)(nil); errors.As(err, &ce) {
			mu.Lock()
			defer mu.Unlock()
			for _, i := range files {
				e.blamed = append(e.blamed, out[i].path)
			}
		}
		return err
	}
	sent := map[string]bool{}
	stays := func(i int) bool {
		home[i] = home[i] || e.staysNow(out[i])
		return home[i]
	}
	// again is read for an attempt of a request, which can come minutes after the one before it. When all of them are over, one
	// that was cut can still ask for its files, but the engine goes on by then.
	over := false
	again := func(i int, first bool, read func() (io.ReadCloser, error)) func() (io.ReadCloser, error) {
		return func() (io.ReadCloser, error) {
			mu.Lock()
			defer mu.Unlock()
			if first && !over {
				e.upRules.reset()
			}
			if over || stays(i) {
				return nil, errFileChanged
			}
			return read()
		}
	}
	fill := func() (req []contract.BlobSource, files []int) {
		e.upRules.reset()
		for room := contract.BlobBatchMaxBytes - manifestFrameBytes; len(small) > 0 && len(req) < contract.BlobBatchMaxCount; small = small[1:] {
			i := small[0]
			if stays(i) {
				continue
			}
			c, data, ok := e.reread(out[i])
			switch {
			case !ok:
				waits[i] = true
				continue
			case c.digest.ContentID != out[i].digest.ContentID && !e.mayLeave(c, data):
				home[i] = true
				continue
			}
			for _, ch := range c.digest.Chunks { // none for an empty file
				if sent[ch.SHA256] {
					continue
				}
				if room -= ch.Size + manifestItemBytes(ch.Size); room < 0 && len(req) > 0 {
					return req, files // read again for the next request
				}
				sent[ch.SHA256] = true
				req = append(req, contract.BlobSource{SHA256: ch.SHA256, Size: ch.Size, Open: again(i, len(req) == 0, func() (io.ReadCloser, error) {
					return io.NopCloser(bytes.NewReader(data)), nil
				})})
			}
			out[i], files = c, append(files, i)
		}
		return req, files
	}
	// without has the files of a request that failed go again without those that stay here by now, if there are any.
	without := func(files []int) bool {
		mu.Lock()
		defer mu.Unlock()
		if !slices.ContainsFunc(files, func(i int) bool { return home[i] }) {
			return false
		}
		for _, i := range files {
			for _, ch := range out[i].digest.Chunks {
				delete(sent, ch.SHA256)
			}
		}
		small = append(slices.Clone(files), small...)
		return true
	}
	next := func() func(context.Context) error { // the next request; nil: there is none left
		mu.Lock()
		defer mu.Unlock()
		if req, files := fill(); len(req) > 0 {
			return func(ctx context.Context) error {
				err := e.putSmall(ctx, req)
				if err != nil && without(files) {
					return nil
				}
				return put(err, files...)
			}
		}
		for len(pieces) > 0 {
			p := pieces[0]
			pieces = pieces[1:]
			if e.upRules.reset(); waits[p.file] || sent[p.src.SHA256] || stays(p.file) {
				continue
			}
			p.src.Open = again(p.file, true, p.src.Open)
			return func(ctx context.Context) error {
				ok, err := e.putPiece(ctx, out[p.file], p.src)
				err = put(err, p.file)
				mu.Lock()
				defer mu.Unlock()
				sent[p.src.SHA256] = sent[p.src.SHA256] || ok
				waits[p.file] = waits[p.file] || !ok && err == nil
				return err
			}
		}
		return nil
	}
	g, gctx := errgroup.WithContext(ctx)
	for range max(e.s.opts.UploadConcurrency, 1) {
		g.Go(func() error {
			for gctx.Err() == nil {
				request := next()
				if request == nil {
					return nil
				}
				if err := request(gctx); err != nil {
					return err
				}
			}
			return gctx.Err()
		})
	}
	err := g.Wait()
	mu.Lock()
	over = true
	mu.Unlock()
	var rest []change
	for i, c := range out {
		switch {
		case home[i]:
			e.hold(c.path)
			e.paid(c.path)
		case waits[i] && e.fs.windows && (gitObject(c.path) || e.heldNow(c.name)):
			// What makes no sense without it waits with it (stillIncluded), and nobody tells when it is free (D-424).
			e.noteHeld(c.path)
			e.movedOn(c)
		case waits[i]:
			e.leave(c)
		default:
			rest = append(rest, c)
		}
	}
	return rest, err
}

// heldNow reports whether the file name is there and cannot be opened: a program on a Windows PC keeps it to itself.
func (e *engine) heldNow(name string) bool {
	f, _, err := e.fs.openFile(name)
	if err == nil {
		f.Close()
	}
	return e.fs.unread(err)
}

// leave takes a file that changed out of its round: the next one looks at it again.
func (e *engine) leave(c change) {
	e.left[c.path] = true
	e.movedOn(c)
	e.notify([]string{c.name}, false)
}

// putSmall sends one request of files that are in memory: a digest_mismatch is no change of a file.
func (e *engine) putSmall(ctx context.Context, req []contract.BlobSource) error {
	var err error
	for range contract.BlobSendTries {
		if err = e.s.deps.Storage.PutBlobs(ctx, req); !contract.IsCode(err, contract.CodeDigestMismatch) {
			return err
		}
	}
	broken := contract.NewError(contract.CodeDigestMismatch, "sync: the router got other bytes than were sent, again and again").WithDetails(errDetails(err))
	broken.Retryable = true // the round after the backoff sends them again
	return broken
}

// putPiece sends one chunk of a larger file. ok is false when the file changed since the scan hashed it.
func (e *engine) putPiece(ctx context.Context, c change, src contract.BlobSource) (ok bool, err error) {
	for range contract.BlobSendTries {
		if st, err := e.fs.lstat(c.name); err != nil || !st.sameFile(c.st) {
			return false, nil
		}
		if err := e.s.deps.Storage.PutBlobs(ctx, []contract.BlobSource{src}); !contract.IsCode(err, contract.CodeDigestMismatch) {
			return err == nil, err
		}
	}
	return false, nil // written without a trace in its time or size (a mapped file)
}

// reread reads the small file of c once more, whole, and returns c as the file is now. ok is false when it
// has to wait for a later round: it is gone, too large by now, or being written while it is read. So does
// one that would be taken with less than it says: a ref or an index names objects that may not be up yet, a
// change that is committed alone goes as it was decided (commitExact), and a program empties a file first
// when it saves it.
func (e *engine) reread(c change) (_ change, data []byte, ok bool) {
	var st localStat
	err := errFileChanged
	for i := 0; i < contract.BlobSendTries && errors.Is(err, errFileChanged); i++ {
		data, st, err = e.readWhole(c.name)
	}
	if err != nil {
		return c, nil, false
	}
	d := digestBytes(data)
	if d.ContentID != c.digest.ContentID && (gitMeta(c.path) || c.message != "" || d.Size == 0) {
		return c, nil, false
	}
	st.Mounted = c.st.Mounted
	if e.fs.windows {
		st.Mode = c.st.Mode // windowsFile's: the disk has none
	}
	c.digest, c.st = d, st
	return c, data, true
}

// readWhole reads a file of up to blobBatchItemMaxBytes that stands still meanwhile, with the stat it was read at.
func (e *engine) readWhole(name string) ([]byte, localStat, error) {
	f, st, err := e.fs.openFile(name)
	if err != nil {
		return nil, st, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, contract.BlobBatchItemMaxBytes+1))
	var after localStat
	if err == nil {
		after, err = statHandle(dirHandle(f.Fd()))
	}
	switch {
	case err != nil:
		return nil, st, err
	case len(data) > contract.BlobBatchItemMaxBytes:
		return nil, st, syscall.EFBIG
	case int64(len(data)) != st.Size || !after.sameFile(st):
		return nil, st, errFileChanged
	}
	return e.asStored(name, data), st, nil
}

// askMissing asks which of hashes the router lacks. Its answer tells the room too.
func (e *engine) askMissing(ctx context.Context, hashes []string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	missing, err := e.s.deps.Storage.MissingBlobs(ctx, hashes)
	if err == nil {
		e.heard++
	}
	return missing, err
}
