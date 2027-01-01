// Package callertest is a computer that sends commands to the machine under test, with real keys and a real list. No program
// imports it.
package callertest

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// Caller is that computer. W has it as machine 0, and the machine under test as machine 1.
type Caller struct {
	t testing.TB
	W *signtest.World

	newest atomic.Pointer[contract.Signed]
	gone   atomic.Bool
	// Lies: the hub says that the machine under test was removed, and has no list that says so.
	Lies atomic.Bool
}

// New makes both, and puts the keys and the list of the one under test into its state folder. It has to be before that one
// starts.
func New(t testing.TB, kind contract.MachineKind, stateDir string) *Caller {
	t.Helper()
	w := signtest.New(t, contract.KindComputer, kind)
	w.Change(0, func(l *contract.MachineList) {
		l.Machines[1].Name = map[contract.MachineKind]string{contract.KindComputer: "My PC", contract.KindServer: "gpu-box"}[kind]
	})
	if err := os.CopyFS(stateDir, os.DirFS(w.M[1].Dir)); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"trust/key", "trust/lists.json", "values/key"} { // the copy lets others read them
		if err := os.Chmod(filepath.Join(stateDir, file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &Caller{t: t, W: w}
}

// Serve is what a hub answers to the machine under test: there is no newer list and its key gets it this token, until Remove.
func (c *Caller) Serve(handle func(string, http.HandlerFunc), token string) {
	say := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	lists := func() []contract.Signed {
		if l := c.newest.Load(); l != nil {
			return []contract.Signed{*l}
		}
		return []contract.Signed{}
	}
	handle("GET /v1/trust", func(w http.ResponseWriter, _ *http.Request) { say(w, http.StatusOK, map[string]any{"lists": lists()}) })
	handle("POST /v1/trust/token", func(w http.ResponseWriter, _ *http.Request) {
		if c.gone.Load() || c.Lies.Load() {
			e := contract.NewError(contract.CodeUnauthorized, "no").WithDetails(map[string]any{"reason": "not_on_list", "lists": lists()})
			say(w, http.StatusUnauthorized, contract.ErrorResponse{Error: e.Body()})
			return
		}
		say(w, http.StatusCreated, map[string]string{"token": token})
	})
}

// Remove signs a list without the machine under test, and the hub of Serve has it from now on.
func (c *Caller) Remove() {
	gone := c.W.Next(0, func(l *contract.MachineList) { l.Machines = l.Machines[:1] })
	c.newest.Store(&gone)
	c.gone.Store(true)
}

// Change signs the next list, and the hub of Serve has it from now on.
func (c *Caller) Change(change func(l *contract.MachineList)) contract.Signed {
	c.t.Helper()
	next := c.W.Change(0, change)
	c.newest.Store(&next)
	return next
}

// ID is the computer that asks.
func (c *Caller) ID() string { return c.W.M[0].ID }

// To is the machine under test.
func (c *Caller) To() string { return c.W.M[1].ID }

// Start is a start with what m says beside its id, signed now.
func (c *Caller) Start(m contract.JobStartMsg) *contract.JobStartMsg {
	c.t.Helper()
	at := time.Now().UnixMilli()
	s := c.sign(contract.PurposeStart, contract.StartText{Job: m.JobID, To: c.To(), SpaceID: m.SpaceID, Cwd: m.Cwd, Command: m.Command, Seq: m.Seq,
		WithoutEnv: m.WithoutEnv, Live: m.Live, Results: m.Results, Git: m.Git, Agent: m.From.Agent, At: at, Until: at + contract.OrderValidMs})
	return &contract.JobStartMsg{JobID: m.JobID, Signed: &s, Ask: signed.NewAsk()}
}

// Stop is a stop of this job.
func (c *Caller) Stop(jobID string) *contract.JobStopMsg {
	c.t.Helper()
	s := c.sign(contract.PurposeStop, contract.StopText{Job: jobID, To: c.To()})
	return &contract.JobStopMsg{JobID: jobID, Signed: &s, Ask: signed.NewAsk()}
}

func (c *Caller) sign(purpose contract.SignedPurpose, text any) contract.Signed {
	c.t.Helper()
	s, err := signed.Sign(c.W.M[0], purpose, text)
	if err != nil {
		c.t.Fatal(err)
	}
	return s
}

// Read reads the result of an ack into result, which it is when the machine under test signed it as the answer to this
// question.
func (c *Caller) Read(ack json.RawMessage, of contract.SignedQuestion, jobID, ask string, result any) bool {
	var a contract.SignedAnswer
	if json.Unmarshal(ack, &a) != nil || a.Answer == nil {
		return false
	}
	_, err := signed.Question{Machine: c.To(), AnswerText: contract.AnswerText{Of: of, Job: jobID, Ask: ask}}.Read(context.Background(), c.W.M[0], a.Answer, result)
	return err == nil
}

// End is the end in a job.ended, which the machine under test signed; false for one that it did not.
func (c *Caller) End(m *contract.JobEndedMsg) (end contract.JobKeptEnd, ok bool) {
	by, r, err := signed.Report(context.Background(), c.W.M[0], m.Signed)
	if err != nil || by.ID != c.To() || r.End == nil || len(r.Jobs) != 1 || r.Jobs[0].JobID != m.JobID {
		return end, false
	}
	return *r.End, true
}

// Jobs are those of a report that the machine under test signed; nil when it named none yet.
func (c *Caller) Jobs(s *contract.Signed) []contract.JobRef {
	if by, r, err := signed.Report(context.Background(), c.W.M[0], s); err == nil && by.ID == c.To() {
		return r.Jobs
	}
	return nil
}
