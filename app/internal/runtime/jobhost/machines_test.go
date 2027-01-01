package jobhost

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/signedtest"
)

const (
	devHere = "dev_01kdq0000000000000000000bb"
	devAir  = "dev_01kdq0000000000000000000ab"
	devBox  = "dev_01kdq0000000000000000000bc"
)

var machines = signedtest.New(signedtest.Computer(devHere, "My PC"), signedtest.Computer(devAir, "MacBook Air"), signedtest.Server(devBox, "gpu-box"))

// endOf is what a computer reads of a job.ended.
func endOf(t testing.TB, m *contract.JobEndedSignedMsg) *contract.JobEndedMsg {
	by, err := signed.Check(context.Background(), machines.Book(devAir), contract.PurposeJobs, &m.Signed)
	var r contract.ReportText
	if err = errors.Join(err, json.Unmarshal([]byte(m.Signed.Text), &r)); err != nil || by.ID != devHere || r.End == nil || len(r.Jobs) != 1 || r.Jobs[0].JobID != m.JobID || r.At == 0 {
		if t != nil {
			t.Errorf("an end is %+v, %v", m, err)
		}
		return &contract.JobEndedMsg{JobID: m.JobID}
	}
	return &contract.JobEndedMsg{JobID: m.JobID, SessionID: r.Jobs[0].SessionID, From: r.End.From, Size: r.End.Size, Text: r.End.Text}
}

// resultOf is what stands in a signed answer.
func resultOf[T any](t testing.TB, s contract.SignedAnswer) (out T, err error) {
	t.Helper()
	if _, err := signed.Check(context.Background(), machines.Book(devAir), contract.PurposeAnswer, s.Answer); err != nil {
		t.Fatalf("the answer is not signed: %+v, %v", s, err)
	}
	var a contract.AnswerText
	if err := json.Unmarshal([]byte(s.Answer.Text), &a); err != nil {
		t.Fatal(err)
	}
	if a.Error != "" {
		return out, contract.NewError(a.Error, "")
	}
	return out, json.Unmarshal(a.Result, &out)
}

func stopOf(t testing.TB, id, by string) *contract.JobStopMsg {
	t.Helper()
	s, err := signed.Sign(machines.Book(by), contract.PurposeStop, contract.StopText{Job: id, To: devHere})
	if err != nil {
		t.Fatal(err)
	}
	return &contract.JobStopMsg{JobID: id, Signed: &s, Ask: signed.NewAsk()}
}
