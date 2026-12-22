package agentstate_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Uploads and the router's cleanup (state.md §2.2, §7.4): a chunk that no commit named goes after
// gcGraceDays, and one that a commit named goes as soon as history released it.

// cleanedStorage is a laptop's storage client on a router whose cleanup runs between the laptop's
// requests: after runs after each check and put, with the chunks it named. The router refuses a
// commit that names a chunk it does not have.
type cleanedStorage struct {
	*fakes.Storage
	after func(request string, hashes []string)
}

func (s *cleanedStorage) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	missing, err := s.Storage.MissingBlobs(ctx, hashes)
	s.after("check", hashes)
	return missing, err
}

func (s *cleanedStorage) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	err := s.Storage.PutBlobs(ctx, blobs)
	var hashes []string
	for _, b := range blobs {
		hashes = append(hashes, b.SHA256)
	}
	s.after("put", hashes)
	return err
}

func (s *cleanedStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	for _, c := range req.Changes {
		for _, ch := range c.Chunks {
			if _, ok := s.Blob(ch.SHA256); !ok {
				return contract.CommitResult{}, contract.NewError(contract.CodeBlobMissing, c.Path).
					WithDetails(map[string]any{"sha256": ch.SHA256})
			}
		}
	}
	return s.Storage.Commit(ctx, ns, req)
}

func (w *world) cleanedLaptop(t *testing.T) (*device, *cleanedStorage) {
	t.Helper()
	st := &cleanedStorage{Storage: w.storage.As(laptopID, "MacBook")}
	return w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st }), st
}

var (
	sessionPNG  = "\x89PNG fake image bytes"
	toolResults = []string{"the output of command 1", "the output of command 2", "the output of command 3"}
)

// writeSession gives the device the lease of a session whose prompt has an image and whose commands
// left toolResults, files that never change again. It returns the transcript.
func (d *device) writeSession(t *testing.T) string {
	t.Helper()
	d.w.storage.SetSessionLease(sid, 1, d.id, "", "")
	d.leases.Grant(sid, 1)
	transcript := prompt(t, "u1", d.space, 1, []map[string]any{text("look at this"), {"type": "image", "source": map[string]any{
		"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString([]byte(sessionPNG))}}})
	d.writeTranscript(t, transcript)
	for i, out := range toolResults {
		writeFile(t, filepath.Join(filepath.Dir(d.transcriptPath()), sid, "tool-results", fmt.Sprintf("r%d.txt", i)), out)
	}
	return transcript
}

// sessionStored fails unless the router has the session's transcript and tool results, and the image
// that its prompt's event names.
func (w *world) sessionStored(t *testing.T) {
	t.Helper()
	files := w.storedUnder(t, "sessions/"+sid+"/")
	if len(files) != 1+len(toolResults) {
		t.Fatalf("stored files of the session: %v", files)
	}
	for _, lp := range files {
		w.stored(t, lp) // fails on a chunk that is gone
	}
	if _, ok := w.storage.Blob(hashOf(sessionPNG)); !ok || len(w.events.Stored(sid)) == 0 {
		t.Fatal("the prompt's event names an image that the router does not have")
	}
}

// The lid closes in the middle of a request, for longer than the router keeps a chunk that no commit
// named: what the request had stored, or had found there, is gone when the lid opens. The same pass
// checks again and stores it before a commit or an event names it.
func TestASleepInTheMiddleOfAnUploadLosesNothing(t *testing.T) {
	for _, tc := range []struct{ name, request, chunk string }{
		{"while the session's files go up", "put", hashOf(toolResults[0])},
		{"while the image of an event goes up", "put", hashOf(sessionPNG)},
		{"during a check that finds everything", "check", hashOf(toolResults[0])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			lap, st := w.cleanedLaptop(t)
			transcript := lap.writeSession(t)
			if tc.request == "check" {
				for _, content := range append([]string{lap.logical(t, transcript)}, toolResults...) {
					w.storage.AddBlob([]byte(content))
				}
			}
			slept := false
			st.after = func(request string, hashes []string) {
				if slept || request != tc.request || !slices.Contains(hashes, tc.chunk) {
					return
				}
				slept = true
				w.clock.Advance((contract.GcGraceDays + 1) * 24 * time.Hour)
				for _, h := range hashes {
					if _, ok := w.storage.Blob(h); !ok {
						t.Errorf("chunk %s was not there before the sleep", h)
					}
					w.storage.DropBlob(h)
				}
			}
			lap.run(t)
			if !slept {
				t.Fatal("no such request")
			}
			w.sessionStored(t)
		})
	}
}

// The router's cleanup takes a chunk between the check and the commit (a purge does that), so the
// commit is refused with blob_missing. The device checks, uploads and commits again at once: the
// flush that hands a session over has no next pass, and the next holder would go on without the last
// turn. A router that refuses every time gets three tries.
func TestARefusedCommitIsRepairedInTheSameFlush(t *testing.T) {
	for _, everyTime := range []bool{false, true} {
		w := newWorld()
		lap, st := w.cleanedLaptop(t)
		lap.writeSession(t)
		purges := 0
		st.after = func(request string, hashes []string) {
			if request == "put" && slices.Contains(hashes, hashOf(toolResults[0])) && (everyTime || purges == 0) {
				purges++
				w.storage.DropBlob(hashOf(toolResults[0]))
			}
		}
		_, err := lap.s.FlushSession(context.Background(), sid, 1)
		if everyTime {
			if !contract.IsCode(err, contract.CodeBlobMissing) || purges != 3 {
				t.Fatalf("a chunk that goes after every upload: %v after %d uploads, want blob_missing after 3", err, purges)
			}
			continue
		}
		if err != nil || purges != 1 {
			t.Fatalf("the flush of a release whose chunk was purged %d times: %v", purges, err)
		}
		w.sessionStored(t)
	}
}
