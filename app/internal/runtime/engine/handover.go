package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// Another agent goes on with a conversation (handoff.md §13, agent-profiles.md §7): the device that starts the new session
// reads the old ones from the router's storage and makes one text of them, which goes before the owner's first message.
// Nothing here logs that text, or a part of it.

// ReadTranscript reads the events of a stored transcript (contract.AgentAdapter.Tail).
type ReadTranscript func(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error)

// Handovers are what the engine needs to hand a conversation over; without Tail this device does not.
type Handovers struct {
	// Tail reads the transcripts of an agent of kind, which need not be on this device; nil for a kind that this program does
	// not know how to read.
	Tail func(kind string) ReadTranscript
	// Paths puts this device's paths into a stored file, and leaves the marks of secrets in it.
	Paths func(name string, data []byte) ([]byte, error)
	// Redact takes the secrets out of events, as out of those that the router gets (stream.md §8.7).
	Redact func([]contract.CanonicalEventInput) ([]contract.CanonicalEventInput, error)
	// Dir gets the file of a digest, handovers/<session id>.md, which Owner's agent has to read (nil: this process's user).
	Dir   string
	Owner *contract.FileOwner
}

// sweepHandovers deletes the handover files of sessions that the owner deleted, at most once in handoverSweepMs: no message
// tells a device of that. Without such files it asks nothing.
func (e *Engine) sweepHandovers(ctx context.Context) {
	const handoverSweepEvery = contract.HandoverSweepMs * time.Millisecond
	e.mu.Lock()
	due := e.sweptAt.IsZero() || e.now().Sub(e.sweptAt) >= handoverSweepEvery
	if due && e.d.Session != nil && e.d.Router.State() == contract.ConnReady {
		e.sweptAt = e.now()
	} else {
		due = false
	}
	e.mu.Unlock()
	if !due {
		return
	}
	dirs := []string{}
	for _, d := range []string{e.d.StateDir, e.d.Handovers.Dir} {
		if d != "" {
			dirs = append(dirs, filepath.Join(d, "handovers"))
		}
	}
	for _, a := range e.Agents() {
		if k, ok := a.itself().(interface{ HandoverDir() string }); ok {
			dirs = append(dirs, k.HandoverDir())
		}
	}
	gone := map[string]bool{}
	for _, dir := range slices.Compact(dirs) {
		files, _ := os.ReadDir(dir) // none: nothing was handed over there
		for _, f := range files {
			sid := strings.TrimSuffix(strings.TrimSuffix(f.Name(), ".md"), ".json")
			info, err := f.Info()
			if sid == f.Name() || err != nil || time.Since(info.ModTime()) < handoverSweepEvery || e.session(sid) != nil {
				continue // the router may not know a session yet that is just being made
			}
			over, asked := gone[sid]
			if !asked {
				_, err := e.d.Session(ctx, sid)
				over = contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeSessionNotFound)
				gone[sid] = over
			}
			if over {
				_ = os.Remove(filepath.Join(dir, f.Name()))
			}
		}
	}
}

// stint is a session of a conversation, as the router's storage has it.
type stint struct {
	Agent   string `json:"agent"`
	SID     string `json:"sessionId"`
	Version int64  `json:"version"` // of its transcript; 0: the newest
}

// handing is what the first prompt of a session still has to bring along. It is also a file, handovers/<session id>.json
// in the state folder, until the agent has it: a program that starts again goes on with the change.
type handing struct {
	Before []stint `json:"before"`
	Cut    bool    `json:"cut"`
	// Old are files of the cut reply that this device may not have as they were last (HandoverFrom.PendingPaths).
	Old []string `json:"old,omitempty"`

	block contract.PromptContentBlock
}

func (e *Engine) handingPath(sid string) string {
	return filepath.Join(e.d.StateDir, "handovers", filepath.Base(sid)+".json")
}

// keepHanding makes h that of s, before its first prompt.
func (s *session) keepHanding(h *handing) error {
	s.mu.Lock()
	s.handing, s.before = h, h.Before
	s.mu.Unlock()
	if s.e.d.StateDir == "" {
		return nil
	}
	p := s.e.handingPath(s.id)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := os.WriteFile(p+".tmp", data, 0o600); err != nil {
		return err
	}
	return ownfile.Replace(p+".tmp", p)
}

// findHanding makes the block again of a session whose agent did not get it before this program started again, or before
// the lease went. It is before any prompt of this lease.
func (s *session) findHanding(ctx context.Context) error {
	if s.e.d.StateDir == "" {
		return nil
	}
	data, err := os.ReadFile(s.e.handingPath(s.id))
	if err != nil {
		return nil // nothing is owed
	}
	h := &handing{}
	if err := json.Unmarshal(data, h); err != nil {
		return contract.Errorf(contract.CodeInternal, "what the agent still has to get of the conversation: %v", err)
	}
	stints, err := s.e.readStints(ctx, s.id, h.Before, func() bool { return s.ctx.Err() == nil })
	if err == nil {
		h.block, err = s.e.handOver(s.ag, s.id, stints, h)
	}
	if err != nil {
		return handoverFailed(err)
	}
	s.mu.Lock()
	s.handing, s.before = h, h.Before
	s.mu.Unlock()
	return nil
}

// handed ends it: the agent has the conversation.
func (s *session) handed() {
	s.mu.Lock()
	h := s.handing
	s.handing = nil
	s.mu.Unlock()
	if h != nil && s.e.d.StateDir != "" {
		_ = os.Remove(s.e.handingPath(s.id))
	}
}

// withHanding is a prompt's blocks with the conversation before them, while the agent has not got that.
func (s *session) withHanding(blocks []contract.PromptContentBlock) []contract.PromptContentBlock {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handing == nil || s.handing.block == nil {
		return blocks
	}
	return slices.Insert(slices.Clone(blocks), 0, s.handing.block)
}

// goOn is the first prompt of a session that goes on with a conversation when the owner wrote none.
func (s *session) goOn() {
	s.mu.Lock()
	if s.phase != phaseReady || s.turn != nil {
		s.mu.Unlock()
		return
	}
	t := s.continuationLocked()
	t.opens, s.unprompted = s.opensLocked(), false
	s.mu.Unlock()
	s.runTurn(t, []contract.PromptContentBlock{contract.TextBlock(handover.GoOn)}, func(error) {}, nil)
}

func handoverFailed(err error) error {
	return contract.Errorf(contract.CodeCreateFailed, "The conversation so far could not be read, so the new agent did not start: %s", asContractError(err).Message)
}

// stintsOf are the sessions of a change of the agent in which something was said, the first one first.
func stintsOf(from *contract.HandoverFrom) (out []stint) {
	for _, h := range append(slices.Clone(from.Earlier), from.HandoverStint) {
		if h.Transcript != nil {
			out = append(out, stint{h.Agent, h.SessionID, h.Transcript.Version})
		}
	}
	return out
}

// readStints reads what was said in list. While the router cannot be asked it asks again, for as long as stays holds. A
// session that ends here is waited for: two agents never work on one conversation.
func (e *Engine) readStints(ctx context.Context, id string, list []stint, stays func() bool) ([]handover.Stint, error) {
	out := make([]handover.Stint, 0, len(list))
	for _, st := range list {
		if s := e.session(st.SID); s != nil {
			select {
			case <-s.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		evs, err := e.readStint(ctx, id, st, stays)
		if err != nil {
			return nil, err
		}
		out = append(out, handover.Stint{Agent: contract.AgentName(st.Agent), Events: evs})
	}
	return out, nil
}

func (e *Engine) readStint(ctx context.Context, id string, st stint, stays func() bool) ([]contract.CanonicalEventInput, error) {
	h := e.d.Handovers
	var tail ReadTranscript
	if h.Tail != nil {
		tail = h.Tail(st.Agent)
	}
	if tail == nil || e.d.Storage == nil {
		return nil, contract.Errorf(contract.CodeNotSupported, "Lunafold on this %s cannot read a conversation with %s", e.deviceWord(), contract.AgentName(st.Agent))
	}
	var entry contract.Entry
	var data []byte
	err := e.askAgain(ctx, id, stays, sendAgain, func() (err error) {
		if entry, err = e.transcriptEntry(ctx, st); err == nil {
			data, err = e.readEntry(ctx, entry)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if h.Paths != nil {
		if data, err = h.Paths(entry.Path, data); err != nil {
			return nil, err
		}
	}
	res, err := tail(bytes.NewReader(data), int64(len(data)), contract.TailCheckpoint{})
	if err != nil {
		return nil, err
	}
	if h.Redact == nil {
		return res.Events, nil
	}
	return h.Redact(res.Events)
}

// transcriptEntry is the stored transcript of st.
func (e *Engine) transcriptEntry(ctx context.Context, st stint) (contract.Entry, error) {
	ns, path := contract.AgentNamespace(st.Agent), "sessions/"+st.SID+"/transcript.jsonl"
	if st.Version > 0 {
		return e.d.Storage.EntryAt(ctx, ns, path, st.Version)
	}
	page, err := e.d.Storage.Index(ctx, ns, contract.IndexOptions{Prefix: path})
	if err != nil {
		return contract.Entry{}, err
	}
	for _, entry := range page.Entries {
		if entry.Path == path {
			return entry, nil
		}
	}
	return contract.Entry{}, contract.NewError(contract.CodeNotFound, "the router has no transcript of that session")
}

// readEntry reads a stored file.
func (e *Engine) readEntry(ctx context.Context, entry contract.Entry) ([]byte, error) {
	var size int64
	for _, c := range entry.Chunks {
		size += c.Size
	}
	if entry.Kind == contract.EntrySymlink || size != entry.Size {
		return nil, contract.NewError(contract.CodeInvalidState, "the stored transcript is not whole")
	}
	data := make([]byte, size)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(contract.UploadConcurrency)
	at := int64(0)
	for _, c := range entry.Chunks {
		part := data[at : at+c.Size]
		at += c.Size
		g.Go(func() error {
			r, err := e.d.Storage.GetBlob(gctx, c.SHA256, nil)
			if err != nil {
				return err
			}
			_, err = io.ReadFull(r, part)
			if err == nil { // the end is where the client checks the hash
				_, err = io.Copy(io.Discard, r)
			}
			if cerr := r.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return contract.Errorf(contract.CodeUnavailable, "the stored transcript could not be read: %v", err)
			}
			return nil
		})
	}
	return data, g.Wait()
}

// handOver makes the block that begins the first prompt of the session sid with what stints hold, nil when nothing was said.
func (e *Engine) handOver(ag Agent, sid string, stints []handover.Stint, owed *handing) (contract.PromptContentBlock, error) {
	if len(stints) == 0 {
		return nil, nil
	}
	file := ""
	if e.d.Handovers.Dir != "" {
		file = e.handoverFile(sid)
	}
	last := stints[len(stints)-1]
	h, err := handover.Builder{Earlier: stints[:len(stints)-1]}.Build(contract.HandoverInput{SessionID: sid, Agent: last.Agent, Events: last.Events, Cut: owed.Cut, Old: owed.Old, File: file})
	if err != nil || h.Text == "" {
		return nil, err
	}
	if e.d.RedactText != nil { // what makes one text of several can put a secret together again
		h.Text, h.Whole = e.d.RedactText(h.Text), e.d.RedactText(h.Whole)
	}
	if h.Whole != "" && file != "" {
		if err := e.giveHandover(file, []byte(h.Whole)); err != nil {
			return nil, contract.Errorf(contract.CodeInternal, "the conversation could not be written down: %v", err)
		}
	}
	e.log.Info("another agent gets the conversation as text", "agent", ag.Kind(), "sessionId", sid, "form", string(h.Form), "bytes", len(h.Text))
	return contract.Marshal(map[string]any{"type": "text", "text": h.Text, "annotations": map[string]any{"audience": []string{"assistant"}}})
}

func (e *Engine) handoverFile(sid string) string {
	return filepath.Join(e.d.Handovers.Dir, "handovers", filepath.Base(sid)+".md")
}

// giveHandover writes the file of a digest, for the user of the agent alone. On a server that user passes through the
// folder without a look at what else is there.
func (e *Engine) giveHandover(file string, data []byte) error {
	owner, mode := e.d.Handovers.Owner, os.FileMode(0o700)
	if owner != nil {
		mode = 0o711
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	if err := os.Chmod(dir, mode); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".handover-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil && owner != nil {
		err = f.Chown(owner.UID, owner.GID)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return ownfile.Replace(f.Name(), file)
}

// BuildHandover is a contract.BuildHandover for an adapter that gives its agent the conversation as text (a simple agent on
// another device, or one that lost its own session): it adds what the agents before had, unless the agent knows that.
func (e *Engine) BuildHandover(in contract.HandoverInput) (contract.Handover, error) {
	if in.Since {
		return handover.Build(in)
	}
	ctx, cancel := e.withTimeout(e.runCtx(), contract.HandoverReadMaxMs*time.Millisecond)
	defer cancel()
	list, err := e.stintsBefore(ctx, in.SessionID)
	if err != nil {
		return contract.Handover{}, err
	}
	earlier, err := e.readStints(ctx, in.SessionID, list, func() bool { return true })
	if err != nil {
		return contract.Handover{}, err
	}
	return handover.Builder{Earlier: earlier}.Build(in)
}

// stintsBefore are the sessions before sid in its conversation, the first one first: those that its session.create named,
// else those that the router ties to it. The router ties a new session to them only once its agent has answered.
func (e *Engine) stintsBefore(ctx context.Context, sid string) ([]stint, error) {
	if s := e.session(sid); s != nil {
		s.mu.Lock()
		before := s.before
		s.mu.Unlock()
		if before != nil {
			return before, nil
		}
	}
	if e.d.Session == nil {
		return nil, nil
	}
	var out []stint
	for id := sid; len(out) < contract.HandoverEarlierMax; {
		var d contract.SessionDetail
		err := e.askAgain(ctx, sid, func() bool { return true }, sendAgain, func() (err error) {
			d, err = e.d.Session(ctx, id)
			return err
		})
		gone := contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeSessionNotFound)
		if err != nil && !(gone && id != sid) {
			return nil, err
		}
		if id != sid && !gone {
			out = append(out, stint{Agent: d.Agent, SID: id})
		}
		if gone || d.Continues == "" || slices.ContainsFunc(out, func(s stint) bool { return s.SID == d.Continues }) {
			break
		}
		id = d.Continues
	}
	slices.Reverse(out)
	return e.stored(ctx, out)
}

// stored leaves out the sessions of which the router has no transcript: nothing was said there, or the owner deleted it.
func (e *Engine) stored(ctx context.Context, list []stint) (out []stint, err error) {
	for _, st := range list {
		_, err := e.transcriptEntry(ctx, st)
		if contract.IsCode(err, contract.CodeNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}
