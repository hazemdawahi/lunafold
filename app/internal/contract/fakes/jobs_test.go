package fakes

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestJobStore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := NewJobStore(func() time.Time { return t0 })
	older, newer := contract.NewID(contract.IDPrefixJob, t0), contract.NewID(contract.IDPrefixJob, t0.Add(time.Second))
	for _, id := range []string{older, newer} {
		s.Put(contract.Job{JobRecord: contract.JobRecord{V: 1, JobID: id}, State: contract.JobRunning})
	}
	changes, done := make(chan bool, 8), make(chan error)
	go func() { done <- s.Watch(ctx, func() { changes <- true }) }()
	for len(changes) == 0 { // until the watch is there
		s.SetOutput(older, "ok 1\nnot ok 2\nok 3\n")
		time.Sleep(time.Millisecond)
	}

	from := int64(5)
	for _, c := range []struct {
		read contract.JobRead
		want contract.JobOutput
	}{
		{contract.JobRead{Max: 5}, contract.JobOutput{From: 14, To: 19, Size: 19, Text: "ok 3\n"}},
		{contract.JobRead{From: &from}, contract.JobOutput{From: 5, To: 19, Size: 19, Text: "not ok 2\nok 3\n"}},
		{contract.JobRead{Find: "not"}, contract.JobOutput{To: 19, Size: 19, Text: "not ok 2\n"}},
	} {
		if got, err := s.Read(ctx, older, c.read); err != nil || got != c.want {
			t.Errorf("%+v: %+v %v", c.read, got, err)
		}
	}
	if _, err := s.Read(ctx, "job_none", contract.JobRead{}); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("no job: %v", err)
	}

	s.Seen(ctx, older, "s1", contract.JobSeen{UpTo: 9, End: true})
	s.Seen(ctx, older, "s1", contract.JobSeen{UpTo: 3})
	s.Stop(ctx, []string{newer}, contract.JobStopperAgent, time.Second)
	jobs, _ := s.List(ctx)
	if len(jobs) != 2 || jobs[0].JobID != newer || jobs[1].JobID != older {
		t.Fatalf("not the newest first: %+v", jobs)
	}
	if e := jobs[0].End; jobs[0].State != contract.JobStopped || e.StoppedBy != contract.JobStopperAgent || e.EndedAt != t0.UnixMilli() ||
		*jobs[0].StopAsked != (contract.JobStop{V: 1, By: contract.JobStopperAgent, GraceMs: 1000, At: t0.UnixMilli()}) {
		t.Errorf("stopped: %+v %+v %+v", jobs[0].State, e, jobs[0].StopAsked)
	}
	if jobs[1].State != contract.JobRunning || jobs[1].Lines != 3 || jobs[1].SeenBy("s1") != (contract.JobSeen{V: 1, UpTo: 9, End: true}) {
		t.Errorf("the other: %+v", jobs[1])
	}
	s.Stop(ctx, nil, contract.JobStopperMachine, time.Second)
	if jobs, _ = s.List(ctx); jobs[1].State != contract.JobStopped || jobs[0].End.StoppedBy != contract.JobStopperAgent {
		t.Errorf("every job that ran: %+v", jobs)
	}
	s.Clean(ctx)
	if stops, cleaned := s.Recorded(); len(stops) != 2 || stops[1].JobIDs != nil || cleaned != 1 {
		t.Errorf("recorded %+v, %d", stops, cleaned)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Errorf("the watch: %v", err)
	}
}

func TestCommandKeeper(t *testing.T) {
	var a contract.AgentAdapter = NewCommandKeeper()
	k, ok := a.(contract.CommandKeeper)
	if _, plain := contract.AgentAdapter(NewAdapter()).(contract.CommandKeeper); !ok || plain {
		t.Fatalf("a keeper %v, a plain adapter %v", ok, plain)
	}
	meta, err := k.KeepCommands(json.RawMessage(`{"fake":true}`), contract.JobRun{File: "/r/run_1"}, "2.1.347")
	if err != nil || string(meta) != `{"fake":true,"run":"/r/run_1"}` || len(a.(*CommandKeeper).Runs()) != 1 {
		t.Errorf("meta %s %v", meta, err)
	}
	if meta, err = k.KeepCommands(nil, contract.JobRun{File: "/r/run_2"}, "2.1.347"); err != nil || string(meta) != `{"run":"/r/run_2"}` {
		t.Errorf("an adapter without a _meta of its own: %s %v", meta, err)
	}
	if got := k.PutBehind(json.RawMessage(`{"sessionUpdate":"tool_call_update","_meta":{"putBehind":"b1x"}}`)); got != "b1x" {
		t.Errorf("PutBehind %q", got)
	}
	if got := k.PutBehind(json.RawMessage(`{"sessionUpdate":"plan"}`)); got != "" {
		t.Errorf("another update: %q", got)
	}
}
