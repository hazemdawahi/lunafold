package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
)

// Wire carries what this computer asks other machines, and what they answer (routerapi.Client). It is the hub, which can hold
// back and read all of it. So nothing that it says by itself counts here.
type Wire interface {
	StartJob(ctx context.Context, deviceID, jobID string, r contract.SignedAsk) (contract.SignedAnswer, error)
	Jobs(ctx context.Context) (contract.JobsResponse, error)
	JobOutput(ctx context.Context, deviceID, jobID, ask string, part contract.JobRead, wait time.Duration) (contract.SignedAnswer, error)
	StopJob(ctx context.Context, deviceID, jobID string, r contract.SignedAsk) (contract.SignedAnswer, error)
	DataMissing(ctx context.Context, spaceID, cwd, on string) (contract.DataMissing, error)
}

// Signed is the Hub of a computer (jobs.md §15): it signs what goes out, and gives on only what a machine of the list signed.
type Signed struct {
	wire Wire
	book signed.Book

	mu   sync.Mutex
	sent map[string]sentOrder           // by job, the starts of this process
	said map[string]contract.ReportText // by device, the last list of its jobs: a report never goes back
}

type sentOrder struct {
	text  contract.Signed
	until int64
}

var _ Hub = (*Signed)(nil)

func NewSigned(w Wire, b signed.Book) *Signed {
	return &Signed{wire: w, book: b, sent: map[string]sentOrder{}, said: map[string]contract.ReportText{}}
}

// signedNo is a refusal that the target signed, in words with %T for its name: nothing runs, also when an answer was lost before.
type signedNo string

func (n signedNo) Error() string { return string(n) }

// hubSays is an error of the hub about something that was signed. It proves nothing: the hub can still deliver it. Reason is
// that of the target by the hub's word (stream.md §13), "" without one.
type hubSays struct{ reason string }

func (h hubSays) Error() string { return "there is no answer of the machine" }

// notYet is the target's own "not found" about a start that the hub can still deliver until then, by this computer's clock.
type notYet struct{ until int64 }

func (n notYet) Error() string { return "the machine does not have it yet" }

// unproved is an error of the wire about a start or a stop that was signed. Only what this computer could not even send is certain.
func unproved(err error) error {
	var t Trouble
	var line *net.OpError
	if errors.As(err, &t) || errors.As(err, &line) && line.Op == "dial" {
		return err
	}
	says := hubSays{}
	if e := (*contract.Error)(nil); errors.As(err, &e) && e.Code == contract.CodeForbidden {
		reason, _ := e.Details["reason"].(string)
		if no := signed.No(reason); slices.Contains([]signed.No{signed.Unsigned, signed.Signer, signed.Lists, signed.MayNot, signed.Update}, no) {
			says.reason = reason
		}
	}
	return says
}

// StartJob signs the start at the first call, and sends the same text at each later one (jobs.md §15.1).
func (h *Signed) StartJob(ctx context.Context, deviceID, jobID string, r contract.JobStartRequest) (res contract.JobStartResult, _ error) {
	h.mu.Lock()
	o, again := h.sent[jobID]
	if !again {
		at := time.Now().UnixMilli()
		o.until = at + contract.OrderValidMs
		var err error
		if o.text, err = signed.Sign(h.book, contract.PurposeStart, contract.StartText{Job: jobID, To: deviceID, SpaceID: r.SpaceID, Cwd: r.Cwd,
			Command: r.Command, Seq: r.Seq, WithoutEnv: r.WithoutEnv, Live: r.Live, OlderFiles: r.OlderFiles, Results: r.Results, Stays: r.Stays, Git: r.Git, Agent: r.Agent, At: at, Until: o.until}); err != nil {
			h.mu.Unlock()
			return res, cannotSign
		}
		h.sent[jobID] = o
	}
	h.mu.Unlock()
	ask := signed.NewAsk()
	a, err := h.wire.StartJob(ctx, deviceID, jobID, contract.SignedAsk{Signed: o.text, Ask: ask})
	if err != nil {
		return res, unproved(err)
	}
	at, err := h.read(ctx, deviceID, contract.AnswerText{Ask: ask, Of: contract.OfStart, Job: jobID}, a, &res)
	if err != nil {
		return contract.JobStartResult{}, hubSays{}
	}
	if res.State == contract.JobStartRefused && res.Why == contract.JobStartClock {
		return res, signedNo(wrongClock(at - time.Now().UnixMilli()))
	}
	return res, nil
}

// Ordered: this process did not sign it, so it knows of the start only until when the order holds.
func (h *Signed) Ordered(jobID string, until int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, mine := h.sent[jobID]; !mine {
		h.sent[jobID] = sentOrder{until: until}
	}
}

const cannotSign = Trouble("the key of this computer cannot be read, so it cannot sign the command. See why: lunafold status")

// wrongClock is what the caller says of a start whose time did not fit there. ahead is how far the target's clock is.
func wrongClock(ahead int64) string {
	how := "ahead of"
	if ahead < 0 {
		ahead, how = -ahead, "behind"
	}
	if ahead <= contract.TrustClockSlackMs {
		return "the command reached %T too late. Run it again."
	}
	by := took(ahead)
	if ahead < time.Hour.Milliseconds() {
		by = fmt.Sprintf("%d minutes", ahead/time.Minute.Milliseconds())
	}
	return "the clock of %T is " + by + " " + how + " this computer's. Set the one that is wrong, then run it again."
}

// read takes the answer to a question. What is not the machine's own answer is signed.ErrNoAnswer.
func (h *Signed) read(ctx context.Context, deviceID string, q contract.AnswerText, a contract.SignedAnswer, result any) (at int64, err error) {
	return signed.Question{Machine: deviceID, AnswerText: q}.Read(ctx, h.book, a.Answer, result)
}

// JobOutput: a "not found" is the machine's own word, and final or a notYet when this process made the start (jobs.md §15.6).
func (h *Signed) JobOutput(ctx context.Context, deviceID, jobID string, part contract.JobRead, wait time.Duration) (out contract.JobOutputResponse, _ error) {
	q := contract.AnswerText{Ask: signed.NewAsk(), Of: contract.OfRead, Job: jobID, From: part.From, Find: part.Find}
	if part.From == nil && part.Find == "" {
		q.Tail = new(int64(part.Max))
	}
	a, err := h.wire.JobOutput(ctx, deviceID, jobID, q.Ask, part, wait)
	switch {
	case contract.IsCode(err, contract.CodeNotFound): // the hub's word alone
		return out, hubSays{}
	case err != nil:
		return out, err
	case a.Answer == nil && a.Kept != nil:
		by, r, err := signed.Report(ctx, h.book, a.Kept)
		if err != nil || by.ID != deviceID || r.End == nil || r.Jobs[0].JobID != jobID {
			return out, signed.ErrNoAnswer
		}
		return contract.JobOutputResponse{Job: contract.JobView{JobRef: r.Jobs[0], DeviceID: deviceID, AsOf: r.At}, From: r.End.From,
			To: r.End.Size, Size: r.End.Size, Text: r.End.Text, Kept: true}, nil
	}
	var r contract.JobReadResult
	at, err := h.read(ctx, deviceID, q, a, &r)
	if contract.IsCode(err, contract.CodeNotFound) {
		h.mu.Lock()
		o, mine := h.sent[jobID]
		h.mu.Unlock()
		if last := o.until + contract.TrustClockSlackMs; mine && at <= last {
			return out, notYet{last}
		}
	}
	if err != nil {
		return out, err
	}
	return contract.JobOutputResponse{Job: contract.JobView{JobRef: r.Job, DeviceID: deviceID, AsOf: at}, From: r.From, To: r.To, Size: r.Size,
		Text: r.Text, Gone: r.Gone}, nil
}

// StopJob: a "not found" is final, since the machine takes no start with this id any more (jobs.md §15.5).
func (h *Signed) StopJob(ctx context.Context, deviceID, jobID string) (j contract.JobView, _ error) {
	text, err := signed.Sign(h.book, contract.PurposeStop, contract.StopText{Job: jobID, To: deviceID})
	if err != nil {
		return j, cannotSign
	}
	ask := signed.NewAsk()
	a, err := h.wire.StopJob(ctx, deviceID, jobID, contract.SignedAsk{Signed: text, Ask: ask})
	if err != nil {
		return j, unproved(err)
	}
	var r contract.JobStopResult
	at, err := h.read(ctx, deviceID, contract.AnswerText{Ask: ask, Of: contract.OfStop, Job: jobID}, a, &r)
	if contract.IsCode(err, contract.CodeNotFound) {
		return j, err
	} else if err != nil {
		return j, hubSays{}
	}
	return contract.JobView{JobRef: r.Job, DeviceID: deviceID, AsOf: at}, nil
}

// Jobs are those of the last report of each machine that is on the list now.
func (h *Signed) Jobs(ctx context.Context) ([]contract.JobView, error) {
	said, err := h.Reports(ctx)
	if err != nil {
		return nil, err
	}
	out := []contract.JobView{}
	for _, m := range h.book.List().Machines {
		for _, j := range said[m.ID].Jobs {
			out = append(out, contract.JobView{JobRef: j, DeviceID: m.ID, AsOf: said[m.ID].At})
		}
	}
	slices.SortStableFunc(out, func(a, b contract.JobView) int { return cmp.Compare(b.StartedAt, a.StartedAt) })
	return out, nil
}

// Reports asks for the last report of each machine and gives, by its id, the newest one that this process saw. One from the time to
// come is shown and never counts as the newest.
func (h *Signed) Reports(ctx context.Context) (map[string]contract.ReportText, error) {
	got, err := h.wire.Jobs(ctx)
	if err != nil {
		return nil, err
	}
	ahead := map[string]contract.ReportText{}
	for i := range got.Reports {
		by, r, err := signed.Report(ctx, h.book, &got.Reports[i])
		if err != nil || r.End != nil {
			continue
		}
		// Without a list it began again a moment ago and has not read its jobs yet: the ones it had are what is known.
		if r.At > time.Now().UnixMilli()+contract.TrustClockSlackMs { // a clock that was wrong once would hide every later one
			ahead[by.ID] = r
			continue
		}
		h.mu.Lock()
		if old := h.said[by.ID]; r.At > old.At && (r.Jobs != nil || old.Jobs == nil) {
			h.said[by.ID] = r
		}
		h.mu.Unlock()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := ahead
	for _, m := range h.book.List().Machines {
		if r, ok := h.said[m.ID]; ok && out[m.ID].At == 0 {
			out[m.ID] = r
		}
	}
	return out, nil
}

func (h *Signed) DataMissing(ctx context.Context, spaceID, cwd, on string) (contract.DataMissing, error) {
	return h.wire.DataMissing(ctx, spaceID, cwd, on)
}
