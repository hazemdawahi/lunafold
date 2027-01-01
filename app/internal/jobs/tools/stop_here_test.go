package tools

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/signedtest"
)

// atHome is the liar's hub, and this computer answers a stop of its own as jobhost.stopSigned does.
type atHome struct {
	*liar
	me       *signedtest.Book
	refusals signed.Refusals
}

func (h *atHome) StopJob(ctx context.Context, device, id string, r contract.SignedAsk) (contract.SignedAnswer, error) {
	if device != devSelf {
		return h.liar.StopJob(ctx, device, id, r)
	}
	if _, err := signed.Stop(ctx, h.me, &r.Signed, id); err != nil {
		return contract.SignedAnswer{}, h.refusals.Note(err, time.Now())
	}
	j := jobOf(id)
	j.EndedAt, j.StoppedBy = num(time.Now().UnixMilli()), contract.JobStopperOwner
	return signed.Answer(h.me, contract.AnswerText{Ask: r.Ask, Of: contract.OfStop, Job: id, At: time.Now().UnixMilli()}, contract.JobStopResult{Job: j}, nil)
}

// My PC started a command on this computer. Whoever sits here stops it, or hears how it can be stopped.
func TestStopOfACommandOnThisComputer(t *testing.T) {
	t.Run("it runs, an agent", func(t *testing.T) { stopHere(t, "", false) })
	t.Run("it waits, a person", func(t *testing.T) { stopHere(t, "setup", true) })
}

func stopHere(t *testing.T, waits string, person bool) {
	synctest.Test(t, func(t *testing.T) {
		l, me := newLiar()
		l.target = knowsNothing
		id := contract.NewID(contract.IDPrefixJob, time.Now())
		j := jobOf(id)
		j.From, j.Waits = &contract.JobFrom{DeviceID: devPC}, waits
		l.reports = []contract.Signed{l.report(devSelf, contract.ReportText{At: time.Now().UnixMilli(), Jobs: []contract.JobRef{j}})}
		w := newWorld()
		w.machines = w.machines[:3]
		home := &atHome{liar: l, me: me}
		there := thereOf(t, w, func(o *ThereOptions) { o.Hub, o.Patient = NewSigned(home, me), person })
		list, err := there.Jobs(t.Context(), JobsAsk{})
		t.Logf("jobs: %s %v", list, err)
		text, err := there.Stop(t.Context(), id)
		t.Logf("stop: %q %v", text, err)
		if err != nil || !strings.Contains(text, "stopped") {
			t.Errorf("it runs here and cannot be stopped here: %q, %v", text, err)
		}
		if lines := home.refusals.Lines(time.Now()); len(lines) > 0 {
			t.Errorf("status then says: %q", lines)
		}
	})
}
