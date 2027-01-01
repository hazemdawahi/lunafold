package jobhost

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
)

// readSigned is read, with the answer signed for the computer that asked (jobs.md §15.6). A page asks without Ask: it could not
// check a signature.
func (h *Host) readSigned(ctx context.Context, m *contract.JobReadMsg) (any, error) {
	if m.Ask == "" {
		return h.read(ctx, m)
	}
	if !signed.IsAsk(m.Ask) {
		return nil, contract.NewError(contract.CodeInvalidRequest, "ask is none")
	}
	r, err := h.read(ctx, m)
	return h.answer(contract.AnswerText{Ask: m.Ask, Of: contract.OfRead, Job: m.JobID, Tail: m.Tail, From: m.From, Find: m.Find}, r, err)
}

func (h *Host) answer(a contract.AnswerText, r any, failed error) (any, error) {
	a.At = h.o.Clock.Now().UnixMilli()
	s, err := signed.Answer(h.o.Book, a, r, failed)
	if err != nil {
		return nil, contract.NewError(contract.CodeUnavailable, "this device cannot sign now")
	}
	return s, nil
}

// stopSigned is stop for one that a computer of the list signed (jobs.md §15.5). It closes an id that nobody here knows, so
// "not found" is the last word: a start that the hub still holds does nothing any more.
func (h *Host) stopSigned(ctx context.Context, m *contract.JobStopMsg) (any, error) {
	by, err := signed.Stop(ctx, h.o.Book, m.Signed, m.JobID)
	if err == nil && !signed.IsAsk(m.Ask) {
		err = signed.Unsigned
	}
	if err != nil {
		return nil, h.o.Refusals.Note(err, h.o.Clock.Now())
	}
	stop := &contract.JobStopMsg{JobID: m.JobID, For: contract.JobForOwner}
	r, err := h.stop(ctx, stop)
	if s, ok := h.Starts.(interface {
		Close(id, by string) (known bool, err error)
	}); ok && contract.IsCode(err, contract.CodeNotFound) {
		known, failed := s.Close(m.JobID, by.ID)
		if failed != nil {
			err = contract.NewError(contract.CodeUnavailable, "the stop cannot be noted")
		} else if known { // its start came in this moment
			r, err = h.stop(ctx, stop)
		}
	}
	return h.answer(contract.AnswerText{Ask: m.Ask, Of: contract.OfStop, Job: m.JobID}, r, err)
}

// Report is what this device says of itself in a device.status (jobs.md §15.6), with its jobs; nil while it cannot sign.
func (h *Host) Report(r contract.ReportText) *contract.Signed {
	r.At, r.Jobs = h.o.Clock.Now().UnixMilli(), h.List()
	s, err := signed.Sign(h.o.Book, contract.PurposeJobs, r)
	if err != nil {
		return nil
	}
	return &s
}
