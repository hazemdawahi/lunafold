//go:build !windows

package keeper

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// begins runs `lunafold-sh __start` as a daemon does, and gives what it said.
func (w *world) begins(b Begin) string {
	w.t.Helper()
	in, err := json.Marshal(b)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.beginsWith(in)
}

func (w *world) beginsWith(in []byte) string {
	w.t.Helper()
	c := exec.Command(w.sh, startCall, w.jobs)
	c.Env, c.Dir, c.Stdin = append(w.env, "ONLY_THE_DAEMON=1"), "/", bytes.NewReader(in)
	var errs bytes.Buffer
	c.Stderr = &errs
	out, err := c.Output()
	said, why, _ := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	if (said == Began) != (err == nil) || (said == NotStarted) != (why != "") || strings.Contains(why, "\n") {
		w.t.Fatalf("it says %q and ends with %v: %s", out, err, &errs)
	}
	return said
}

// a start of the world: the record and the environment of a command in its work folder.
func (w *world) a(command string, env ...string) Begin {
	return Begin{Env: append(w.env, env...), Record: contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, time.Now()),
		Command: command, Line: command, Cwd: w.work, StartedAt: time.Now().UnixMilli()}}
}

func (w *world) ended(id string) contract.Job {
	w.t.Helper()
	var l contract.Job
	eventually(w.t, "the end of "+id, func() bool {
		var err error
		l, err = w.look(id)
		return err == nil && l.State != contract.JobRunning
	})
	return l
}

func TestAStartKeepsItsCommand(t *testing.T) {
	w := newWorld(t)
	b := w.a(`echo "$GIVEN ${ONLY_THE_DAEMON-none} ${LUNAFOLD_X-none} $PWD"; sleep 1000`, "GIVEN=yes = really", "LUNAFOLD_X=1")
	b.First = "[a line of ours]"
	if said := w.begins(b); said != Began {
		t.Fatalf("it says %q", said)
	}
	l, err := w.look(b.Record.JobID)
	if err != nil || l.State != contract.JobRunning || l.Followed || l.Shell == "" || l.RunID != nil {
		t.Fatalf("the job is %+v, %v", l, err)
	}
	want := "[a line of ours]\nyes = really none none " + w.work + "\n"
	eventually(t, "its output", func() bool { return w.read(b.Record.JobID) == want })
	if err := jobs.StopJobs(t.Context(), w.jobs, []string{b.Record.JobID}, contract.JobStopperOwner, time.Second); err != nil {
		t.Fatal(err)
	}
	if l := w.ended(b.Record.JobID); l.State != contract.JobStopped {
		t.Fatalf("it is %s", l.State)
	}
}

// Nobody has read the end of a short command, so its folder stays.
func TestAShortStartStays(t *testing.T) {
	w := newWorld(t)
	atOnce(20, 5, func(int) {
		b := w.a("exit 3")
		if said := w.begins(b); said != Began {
			t.Errorf("it says %q", said)
			return
		}
		if l := w.ended(b.Record.JobID); l.End == nil || l.End.ExitCode == nil || *l.End.ExitCode != 3 {
			t.Errorf("it ended with %+v", l.End)
		}
	})
}

func TestAStartSaysWhenNothingRuns(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	cases := map[string]struct {
		env    string
		change func(*Begin)
	}{
		"a shell that is not there":  {change: func(b *Begin) { b.Record.Shell = "/nowhere/bash" }},
		"a folder that is not there": {change: func(b *Begin) { b.Record.Cwd = "/nowhere/project" }},
		"an id that is none":         {change: func(b *Begin) { b.Record.JobID = "../job" }},
		"the helper does not work":   {env: jobTest + "FAILS=" + launchCall},
		"the keeper does not work":   {env: jobTest + "FAILS=" + keepCall},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, append([]string{}, c.env)...)
			b := w.a("touch " + quote(ran))
			if c.change != nil {
				c.change(&b)
			}
			if said := w.begins(b); said != NotStarted {
				t.Fatalf("it says %q", said)
			}
			w.empty()
			if _, err := os.Stat(ran); err == nil {
				t.Fatal("the command ran")
			}
		})
	}
	t.Run("no start at all", func(t *testing.T) {
		if said := newWorld(t).beginsWith([]byte(`{"record": 1`)); said != NotStarted {
			t.Fatalf("it says %q", said)
		}
	})
}

// A command can take its own folder away as its first step. It began, and nobody may start it again.
func TestAStartThatTakesItsFolderAway(t *testing.T) {
	w := newWorld(t)
	log := filepath.Join(w.work, "starts.log")
	b := w.a("echo one >> starts.log; rm -rf \"$" + contract.JobEnv + "\"")
	if said := w.begins(b); said != Began {
		t.Fatalf("it says %q", said)
	}
	eventually(t, "its line", func() bool { got, _ := os.ReadFile(log); return string(got) == "one\n" })
	// The keeper can write into it at the same moment, so something of it can stay: a job without a record is none.
	eventually(t, "the end of its record", func() bool {
		_, err := os.Lstat(filepath.Join(w.jobs, b.Record.JobID, "job.json"))
		return errors.Is(err, fs.ErrNotExist)
	})
	eventually(t, "the end of the rest", func() bool { return os.RemoveAll(filepath.Join(w.jobs, b.Record.JobID)) == nil })
}
