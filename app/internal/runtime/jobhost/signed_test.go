//go:build !windows

package jobhost

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
)

// Nobody ends a command but a computer of the list, and only the one that it names (jobs.md §15.9, 10).
func TestOnlyASignedStopEndsAJob(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		goOn := filepath.Join(d.dir, "go")
		id := d.start("echo began; while [ ! -e "+goOn+" ]; do sleep 0.05; done", d.space)
		d.run()
		eventually(t, "the list has it", func() bool { _, ok := d.last(id); return ok })
		other := stopOf(t, contract.NewID(contract.IDPrefixJob, time.Now()), devAir)
		elsewhere, err := signed.Sign(machines.Book(devAir), contract.PurposeStop, contract.StopText{Job: id, To: devBox})
		if err != nil {
			t.Fatal(err)
		}
		for name, m := range map[string]*contract.JobStopMsg{
			"the older form, for the owner": {JobID: id, For: contract.JobForOwner},
			"a server":                      stopOf(t, id, devBox),
			"the stop for another machine":  {JobID: id, Signed: &elsewhere, Ask: other.Ask},
			"the stop of another job":       {JobID: id, Signed: other.Signed, Ask: other.Ask},
			"without a question":            {JobID: id, Signed: stopOf(t, id, devAir).Signed},
		} {
			if r, err := ask[contract.JobStopResult](t, d.Host, m); !contract.IsCode(err, contract.CodeForbidden) {
				t.Errorf("%s: %+v, %v", name, r, err)
			}
		}
		if lines := d.o.Refusals.Lines(time.Now()); len(lines) != 1 || !strings.Contains(lines[0], "5 times") {
			t.Errorf("the status says %q", lines)
		}
		if got, err := d.read(contract.JobReadMsg{JobID: id, Tail: p(int64(10))}); err != nil || got.Job.EndedAt != nil || got.Job.StoppedBy != "" {
			t.Fatalf("somebody ended it: %+v, %v", got, err)
		}
		if got, err := d.stop(contract.JobStopMsg{JobID: id}); err != nil || got.Job.EndedAt == nil || got.Job.StoppedBy != contract.JobStopperOwner {
			t.Fatalf("a true one: %+v, %v", got, err)
		}
		// Whoever sits at this computer ends what another one started here, with this computer's own (D-1718).
		id = d.start("sleep 60", d.space)
		eventually(t, "the list has the second", func() bool { _, ok := d.last(id); return ok })
		if got, err := ask[contract.JobStopResult](t, d.Host, stopOf(t, id, devHere)); err != nil || got.Job.EndedAt == nil || got.Job.StoppedBy != contract.JobStopperOwner {
			t.Fatalf("its own: %+v, %v", got, err)
		}
	})
}

type closer struct {
	*fakeStarts
	closed []string
	fails  error
}

func (c *closer) Close(id, by string) (bool, error) {
	if c.fails != nil {
		return false, c.fails
	}
	c.closed = append(c.closed, id+" "+by)
	return false, nil
}

// A stop of an id that nobody here knows closes it, before "not found" is said. When that cannot be noted, nobody says so.
func TestAStopClosesAnIdThatNobodyKnows(t *testing.T) {
	d := newDevice(t, t.TempDir(), kinds["computer"])
	c := &closer{fakeStarts: d.starts}
	d.Starts = c
	id := contract.NewID(contract.IDPrefixJob, time.Now())
	if _, err := d.stop(contract.JobStopMsg{JobID: id}); !contract.IsCode(err, contract.CodeNotFound) || !slices.Equal(c.closed, []string{id + " " + devAir}) {
		t.Fatalf("%v, closed are %v", err, c.closed)
	}
	c.fails = errors.New("the disk is full")
	if _, err := d.stop(contract.JobStopMsg{JobID: id}); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatal(err)
	}
}

// A computer gets the answer to its own question, signed, also when it is a no. A page gets it as before.
func TestASignedRead(t *testing.T) {
	d := newDevice(t, t.TempDir(), kinds["computer"])
	id := d.start("echo one; echo two", d.space)
	d.run()
	eventually(t, "its end", func() bool { return len(d.ends(id)) == 1 })
	for name, c := range map[string]struct {
		m    contract.JobReadMsg
		text string
		code contract.ErrorCode
	}{
		"the end":     {contract.JobReadMsg{JobID: id, Tail: p(int64(100))}, "one\ntwo\n", ""},
		"from a byte": {contract.JobReadMsg{JobID: id, From: p(int64(4))}, "two\n", ""},
		"a word":      {contract.JobReadMsg{JobID: id, Find: "tw"}, "4: two\n", ""},
		"nobody":      {contract.JobReadMsg{JobID: contract.NewID(contract.IDPrefixJob, time.Now()), Tail: p(int64(9))}, "", contract.CodeNotFound},
	} {
		c.m.For, c.m.Ask = contract.JobForOwner, signed.NewAsk()
		res, err := d.readSigned(t.Context(), &c.m)
		if err != nil {
			t.Fatal(name, err)
		}
		var a contract.AnswerText
		s := res.(contract.SignedAnswer)
		if err := json.Unmarshal([]byte(s.Answer.Text), &a); err != nil || a.Ask != c.m.Ask || a.Of != contract.OfRead || a.Job != c.m.JobID || a.At == 0 ||
			(a.Tail == nil) != (c.m.Tail == nil) || (a.From == nil) != (c.m.From == nil) || a.Find != c.m.Find {
			t.Errorf("%s: it repeats %+v, %v", name, a, err)
		}
		if got, err := resultOf[contract.JobReadResult](t, s); c.code != "" && !contract.IsCode(err, c.code) || c.code == "" && (err != nil || got.Text != c.text) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if _, err := d.readSigned(t.Context(), &contract.JobReadMsg{JobID: id, For: contract.JobForOwner, Tail: p(int64(9)), Ask: "x"}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Error("a question that is none got an answer", err)
	}
}

// A report says what stands in it, with the time of this device, and nobody can take it for something else.
func TestTheReportOfADevice(t *testing.T) {
	d := newDevice(t, t.TempDir(), kinds["computer"])
	d.run()
	d.Look() // until then it says no list, and not that there is no job
	s := d.Report(contract.ReportText{OS: contract.OSLinux, Jobs: []contract.JobRef{}})
	by, r, err := signed.Report(t.Context(), machines.Book(devAir), s)
	if err != nil || by.ID != devHere || r.OS != contract.OSLinux || r.Jobs == nil || time.Since(time.UnixMilli(r.At)) > time.Minute {
		t.Fatalf("%+v, %+v, %v", by, r, err)
	}
}
