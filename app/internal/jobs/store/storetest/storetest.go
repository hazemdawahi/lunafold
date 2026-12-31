// Package storetest puts jobs into a folder for the tests of whoever reads them. The lock of a job does not stand in the way
// of the process that holds it, so a job that runs has another process as its keeper: the test's own program, started again.
package storetest

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

const keeperEnv = "LUNAFOLD_TEST_KEEPS_JOB"

// Main is the first line of a TestMain: a program that was started as a keeper never comes back from it.
func Main() {
	if folder := os.Getenv(keeperEnv); folder != "" {
		if err := keep(filepath.Dir(folder), filepath.Base(folder)); err != nil {
			fmt.Println("the keeper:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// keep holds a job until its input has the exit code of the end, or until a Stop. When the input ends without one, so does
// the keeper, and the job is lost: nothing outlives a test.
func keep(dir, id string) error {
	f, err := jobs.OpenNew(dir, id)
	if err != nil {
		return err
	}
	stopped := stops(dir, id) // before anybody can ask
	if err := f.Hold(); err != nil {
		return err
	}
	fmt.Println("ready")
	codes := make(chan int64)
	go func() {
		var code int64
		if _, err := fmt.Scan(&code); err != nil {
			os.Exit(0)
		}
		codes <- code
	}()
	var end contract.JobEnd
	select {
	case code := <-codes:
		end.ExitCode = &code
	case end = <-stopped:
	}
	end.EndedAt = time.Now().UnixMilli()
	return f.Finish(end)
}

// Job is a job that runs until End, Lose or a Stop.
type Job struct {
	ID  string
	dir string
	t   testing.TB
	out *os.File
	cmd *exec.Cmd
	in  io.WriteCloser
}

// Fill completes a record: a job needs an id, a time and a line.
func Fill(rec contract.JobRecord) contract.JobRecord {
	rec.V = 1
	if rec.StartedAt == 0 {
		rec.StartedAt = time.Now().UnixMilli()
	}
	if rec.JobID == "" {
		rec.JobID = contract.NewID(contract.IDPrefixJob, time.UnixMilli(rec.StartedAt))
	}
	if rec.Shell == "" {
		rec.Shell = "/bin/sh"
	}
	rec.Line = rec.Command
	return rec
}

// Start starts a job that nobody follows.
func Start(t testing.TB, dir string, rec contract.JobRecord) *Job {
	t.Helper()
	rec = Fill(rec)
	reader, err := jobs.Create(dir, rec)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	j := &Job{ID: rec.JobID, dir: dir, t: t, cmd: exec.Command(os.Args[0])}
	// The race detector lets each program wait a second at its end, for reports that nobody reads here.
	j.cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0", keeperEnv+"="+filepath.Join(dir, rec.JobID))
	j.cmd.Stderr = os.Stderr
	if j.in, err = j.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	says, err := j.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := j.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(j.Lose)
	if line, err := bufio.NewReader(says).ReadString('\n'); line != "ready\n" {
		t.Fatalf("the keeper says %q, %v", line, err)
	}
	f, err := jobs.Open(dir, rec.JobID) // by its name now
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if j.out, err = f.AppendOutput(); err != nil {
		t.Fatal(err)
	}
	return j
}

// Folder is that of the job.
func (j *Job) Folder() string { return filepath.Join(j.dir, j.ID) }

// Print is what the command prints.
func (j *Job) Print(text string) {
	j.t.Helper()
	if _, err := j.out.WriteString(text); err != nil {
		j.t.Fatal(err)
	}
}

// End ends the command with an exit code.
func (j *Job) End(code int64) {
	j.t.Helper()
	fmt.Fprintln(j.in, code)
	if err := j.cmd.Wait(); err != nil {
		j.t.Fatal(err)
	}
}

// Lose ends the keeper without an end of the job. After another end it does nothing.
func (j *Job) Lose() {
	_ = j.in.Close()
	_ = j.cmd.Wait()
	_ = j.out.Close()
}

// Put puts a job there that is over, lost without an end, and returns its id.
func Put(t testing.TB, dir string, rec contract.JobRecord, output string, end *contract.JobEnd) string {
	t.Helper()
	rec = Fill(rec)
	folder := filepath.Join(dir, rec.JobID)
	files := map[string]any{"job.json": rec}
	if end != nil {
		end.V = 1
		files["end.json"] = end
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, v := range files {
		b, err := contract.Marshal(v)
		if err == nil {
			err = os.WriteFile(filepath.Join(folder, name), b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(folder, "out.log"), []byte(output), 0o600); err != nil {
		t.Fatal(err)
	}
	return rec.JobID
}

// Ended is the end of a job with this exit code at this time.
func Ended(at time.Time, code int64) *contract.JobEnd {
	return &contract.JobEnd{EndedAt: at.UnixMilli(), ExitCode: &code}
}
