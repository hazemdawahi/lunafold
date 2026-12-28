package contract

import (
	"slices"
	"testing"
	"time"
)

func init() {
	registry["jobs/JobRecord"] = ctor[JobRecord]()
	registry["jobs/JobMain"] = ctor[JobMain]()
	registry["jobs/JobStop"] = ctor[JobStop]()
	registry["jobs/JobSeen"] = ctor[JobSeen]()
	registry["jobs/JobEnd"] = ctor[JobEnd]()
	registry["jobs/JobCounts"] = ctor[JobCounts]()
	registry["jobs/JobRunRecord"] = ctor[JobRunRecord]()
	registry["jobs/JobWord"] = ctor[JobWord]()
	registry["jobs/JobRef"] = ctor[JobRef]()
	registry["jobs/JobElsewhere"] = ctor[JobElsewhere]()
	registry["jobs/JobView"] = ctor[JobView]()
	registry["jobs/JobReadResult"] = ctor[JobReadResult]()
	registry["jobs/JobStopResult"] = ctor[JobStopResult]()
	registry["jobs/JobsResponse"] = ctor[JobsResponse]()
	registry["jobs/JobOutputResponse"] = ctor[JobOutputResponse]()
	registry["jobs/JobStopResponse"] = ctor[JobStopResponse]()
	registry["stream/JobReadMsg"] = ctor[JobReadMsg]()
	registry["stream/JobStopMsg"] = ctor[JobStopMsg]()
	registry["stream/JobEndedMsg"] = ctor[JobEndedMsg]()
}

func TestJobEnumsMatchSchema(t *testing.T) {
	s := schemas(t)
	var words, stoppers []string
	for _, w := range JobWords {
		words = append(words, string(w))
	}
	for _, b := range JobStoppers {
		stoppers = append(stoppers, string(b))
	}
	if got := enumOf(t, s.def("jobs/JobWord")); !slices.Equal(got, words) {
		t.Errorf("JobWords %v, schema %v", words, got)
	}
	for def, list := range map[string][]string{"JobStopper": stoppers, "JobWait": JobWaits, "JobNotStarted": JobNotStartedWhys, "JobNote": JobNotes} {
		if got := enumOf(t, s.def("jobs/"+def)); !slices.Equal(got, list) {
			t.Errorf("%s: %v, schema %v", def, list, got)
		}
	}
}

func TestJobNames(t *testing.T) {
	id := NewID(IDPrefixJob, testTime)
	for s, want := range map[string]bool{id: true, id[4:]: false, "job_": false, "job_../../etc/passwd": false, id + "/x": false,
		"job_01M9ZKNW9RNG13FCGT7JP9HJKC": false, NewID(IDPrefixRun, testTime): false} {
		if IsJobID(s) != want {
			t.Errorf("IsJobID(%q) = %v", s, !want)
		}
	}
	for s, want := range map[string]string{"5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73": "5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73",
		"thread:7/../x": "thread_7_.._x", "é": "_"} {
		if got := JobSeenKey(s); got != want {
			t.Errorf("JobSeenKey(%q) = %q, want %q", s, got, want)
		}
	}
	j := Job{State: JobRunning, WorkedAt: testTime.UnixMilli(), Seen: map[string]JobSeen{"thread_7": {V: 1, UpTo: 9}}}
	if j.SeenBy("thread:7").UpTo != 9 || j.SeenBy("other").UpTo != 0 {
		t.Errorf("SeenBy: %+v", j.Seen)
	}
	quiet := time.Duration(JobQuietMs) * time.Millisecond
	if j.Quiet(testTime.Add(quiet-1)) || !j.Quiet(testTime.Add(quiet)) {
		t.Error("a job is quiet after JobQuietMs without work, not before")
	}
}
