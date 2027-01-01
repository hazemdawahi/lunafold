package jobhost

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

var errNoJob = contract.NewError(contract.CodeNotFound, "there is no such command")

// Take answers a job.read or a job.stop, as the handler of both (jobs.md §12). The messages behind it do not wait.
func (h *Host) Take(ctx context.Context, msg contract.Message) (any, error) {
	if wsclient.OnWay(ctx) > contract.JobAnswerMs*time.Millisecond {
		// Whoever asked has given up. A Stop from before a sleep must not end a job the next morning.
		return nil, contract.NewError(contract.CodeUnavailable, "the question was on its way for too long")
	}
	var answer func() (any, error)
	switch m := msg.(type) {
	case *contract.JobReadMsg:
		answer = func() (any, error) { return h.readSigned(ctx, m) }
	case *contract.JobStopMsg:
		answer = func() (any, error) { return h.stopSigned(ctx, m) }
	default:
		return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
	}
	d := wsclient.NewDeferred()
	go func() {
		defer h.rest()
		d.Resolve(answer())
	}()
	return d, nil
}

// find is a job as it is now: the store's, or with a nil j a start's. who is JobReadMsg.For.
func (h *Host) find(ctx context.Context, id, who string) (j *contract.Job, r contract.JobRef, err error) {
	is := func(j contract.Job) bool { return j.JobID == id }
	h.mu.Lock()
	jobs := h.jobs
	h.mu.Unlock()
	at := slices.IndexFunc(jobs, is)
	if at < 0 || jobs[at].State == contract.JobRunning { // one that is over stays as it is
		if jobs, err = h.stored(ctx); err != nil {
			return nil, r, err
		}
		at = slices.IndexFunc(jobs, is)
	}
	if who != contract.JobForOwner && (at < 0 || !store.Session{ID: who}.Owns(jobs[at])) {
		return nil, r, contract.NewError(contract.CodeForbidden, "this command is not one of the session's")
	}
	if at >= 0 {
		r, ok := h.ref(jobs[at], h.o.Spaces(), h.o.Clock.Now())
		if !ok {
			return nil, r, errNoJob
		}
		return &jobs[at], r, nil
	}
	if h.Starts != nil {
		for _, r := range h.Starts.List() {
			if r.JobID == id && inside(h.o.Spaces(), r) {
				return nil, r, nil
			}
		}
	}
	return nil, r, errNoJob
}

// masked is what a start says of itself, as it may leave this device (jobs.md §6): without the secrets of the start's folder, and
// of that the last most bytes. It is "" when the store cannot take them out.
func (h *Host) masked(r contract.JobRef, text string, most int) string {
	root, here := rootsOf(h.o.Spaces())[r.SpaceID]
	s, ok := h.Store.(interface {
		Mask(j contract.Job, text string) string
	})
	if !here || !ok || text == "" {
		return ""
	}
	text = s.Mask(contract.Job{JobRecord: contract.JobRecord{Cwd: filepath.Join(root, filepath.FromSlash(r.Cwd))}}, text)
	return strings.ToValidUTF8(text[max(len(text)-most, 0):], "")
}

func (h *Host) read(ctx context.Context, m *contract.JobReadMsg) (any, error) {
	part, asked := contract.JobRead{From: m.From, Find: m.Find, Max: contract.JobReadMaxBytes}, 0
	for _, is := range []bool{m.Tail != nil, m.From != nil, m.Find != ""} {
		if is {
			asked++
		}
	}
	if asked != 1 {
		return nil, contract.NewError(contract.CodeInvalidRequest, "exactly one of tail, from and find")
	}
	if m.Tail != nil {
		part.Max = int(min(max(*m.Tail, 1), contract.JobReadMaxBytes))
	}
	if m.From != nil {
		part.Max, part.Follow = contract.JobToolChars, true
	}
	wait := time.Duration(0)
	if m.WaitMs != nil {
		wait = time.Duration(min(max(*m.WaitMs, 0), contract.JobRemoteWaitMs)) * time.Millisecond
	}
	until := time.Now().Add(wait)
	ctx, cancel := context.WithTimeout(ctx, wait+askLimit)
	defer cancel()
	seen := int64(-1) // how much the asking side knows of
	if m.From != nil {
		seen = *m.From
	}
	for {
		j, r, err := h.find(ctx, m.JobID, m.For)
		if err != nil {
			return nil, err
		}
		left := time.Until(until)
		if j == nil {
			text, start := h.Starts.Said(ctx, m.JobID, max(left, 0))
			now, r2, err := h.find(ctx, m.JobID, m.For)
			switch {
			case err != nil:
				return nil, err
			case now == nil && (start || r2.EndedAt != nil):
				return &contract.JobReadResult{Job: r2, Text: h.masked(r2, text, contract.JobReadMaxBytes)}, nil
			}
			if err := pause(ctx, scan/20); err != nil { // it is a job by now
				return nil, err
			}
			continue
		}
		if seen < 0 {
			seen = j.Bytes
		}
		if left > 0 && r.EndedAt == nil && j.Bytes <= seen {
			if err := pause(ctx, min(left, scan)); err != nil {
				return nil, err
			}
			continue
		}
		out, err := h.Store.Read(ctx, m.JobID, part)
		if err != nil {
			return nil, err
		}
		return &contract.JobReadResult{Job: r, From: out.From, To: out.To, Size: out.Size, Text: out.Text, Gone: out.Gone}, nil
	}
}

// stop ends a job and comes back when it has ended, or a while after its time was over: the job in the answer says which.
func (h *Host) stop(ctx context.Context, m *contract.JobStopMsg) (any, error) {
	ctx = context.WithoutCancel(ctx) // it has begun, whatever becomes of the connection
	defer h.Changed()
	by := contract.JobStopperOwner
	if m.For != contract.JobForOwner {
		by = contract.JobStopperAgent
	}
	j, r, err := h.find(ctx, m.JobID, m.For)
	if err != nil || r.EndedAt != nil {
		return result(r, err)
	}
	if j == nil {
		cctx, cancel := context.WithTimeout(ctx, askLimit)
		defer cancel()
		done, err := h.Starts.Cancel(cctx, m.JobID, by)
		if err != nil {
			return nil, err
		}
		if j, r, err = h.find(ctx, m.JobID, m.For); err != nil || done || j == nil || r.EndedAt != nil {
			return result(r, err)
		}
	}
	const grace = contract.JobStopGraceMs * time.Millisecond
	sctx, cancel := context.WithTimeout(ctx, grace+askLimit/2)
	defer cancel()
	failed := h.Store.Stop(sctx, []string{m.JobID}, by, grace)
	fctx, cancel := context.WithTimeout(ctx, askLimit/2)
	defer cancel()
	if _, r, err = h.find(fctx, m.JobID, m.For); err == nil && r.EndedAt == nil && r.StoppedBy == "" {
		err = failed // it was not even asked
	}
	return result(r, err)
}

func result(r contract.JobRef, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return &contract.JobStopResult{Job: r}, nil
}
