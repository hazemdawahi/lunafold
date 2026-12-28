//go:build !windows

package jobs

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A lock of this process does not stand in its own way, so a job's keeper is always another process here: this test's own
// program, started again with keeperEnv.
const keeperEnv = "LUNAFOLD_TEST_JOB_KEEPER"

func TestMain(m *testing.M) {
	if folder := os.Getenv(keeperEnv); folder != "" {
		if err := keeperMain(filepath.Dir(folder), filepath.Base(folder)); err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// keeperMain holds the job and does what its input says, one word a line, until the input ends. It answers each with a line.
func keeperMain(jobs, id string) error {
	signals := make(chan os.Signal, 4)
	for s := range StopSignals {
		signal.Notify(signals, s)
	}
	f, err := OpenNew(jobs, id)
	if err != nil {
		return err
	}
	if l, err := f.Look(); err != nil || l.Line == "" { // how a keeper gets its record: before Hold it has no lock to lose
		return fmt.Errorf("its record: %+v, %v", l.JobRecord, err)
	}
	if err := f.Hold(); err != nil {
		return err
	}
	fmt.Println("ready")
	go func() {
		for s := range signals {
			note := "nothing"
			if n := f.StopAsked(); n != nil {
				note = fmt.Sprint(n.By, " ", n.GraceMs)
			}
			fmt.Println("asked by", StopSignals[s], "and there stands", note)
		}
	}()
	code := int64(3)
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		switch in.Text() {
		case "worked":
			err = f.Worked()
		case "main":
			err = f.MainEnded(contract.JobMain{ExitCode: code, EndedAt: 1000})
		case "finish":
			err = f.Finish(contract.JobEnd{ExitCode: &code, EndedAt: 2000})
		case "finish long":
			err = f.Finish(contract.JobEnd{ExitCode: &code, EndedAt: 2000, Left: []string{strings.Repeat("x", roomBytes)}})
		case "remove":
			err = f.Remove()
		case "guard":
			if !f.Guard() {
				err = errors.New("the job is gone")
			}
		}
		if err != nil {
			return err
		}
		fmt.Println("done")
	}
	return nil
}

type keeper struct {
	t   *testing.T
	in  io.WriteCloser
	out *bufio.Reader
	cmd *exec.Cmd
}

func keep(t *testing.T, f *Folder) *keeper {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), keeperEnv+"="+filepath.Join(f.jobs, f.ID))
	cmd.Stderr = os.Stderr
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	k := &keeper{t, in, bufio.NewReader(out), cmd}
	t.Cleanup(k.leave)
	k.expect("ready")
	return k
}

func (k *keeper) expect(line string) {
	k.t.Helper()
	if got, err := k.out.ReadString('\n'); err != nil || strings.TrimSpace(got) != line {
		k.t.Fatalf("the keeper says %q, %v; want %q", got, err, line)
	}
}

func (k *keeper) do(word string) {
	k.t.Helper()
	fmt.Fprintln(k.in, word)
	k.expect("done")
}

// leave ends the keeper, and with it its lock.
func (k *keeper) leave() {
	k.in.Close()
	_ = k.cmd.Wait()
}

func newRecord() contract.JobRecord {
	run, session, agent := contract.NewID(contract.IDPrefixRun, time.Now()), "5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73", "claude"
	return contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, time.Now()), Command: "npm test", Line: "eval 'npm test'",
		Shell: "/bin/bash", Cwd: "/w/app", StartedAt: time.Now().UnixMilli(), RunID: &run, SessionID: &session,
		ConversationID: &session, Agent: &agent, AgentTaskID: "b1x", Copy: &contract.JobCopy{Path: "/tmp/b1x.output", Dev: 5, Ino: 7}}
}

// newJob makes a job as its reader does it. Nobody keeps it yet.
func newJob(t *testing.T) (jobs string, reader *Folder) {
	t.Helper()
	jobs = filepath.Join(t.TempDir(), "jobs")
	reader, err := Create(jobs, newRecord())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	return jobs, reader
}

func open(t *testing.T, jobs, id string) *Folder {
	t.Helper()
	f, err := Open(jobs, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

// look closes the folder again at once: a test that looks as long as something goes on would else open files without an end.
func look(t *testing.T, jobs, id string) contract.Job {
	t.Helper()
	f, err := Open(jobs, id)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l, err := f.Look()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestFolderRoundTrip(t *testing.T) {
	jobs, want := filepath.Join(t.TempDir(), "jobs"), newRecord()
	id := want.JobID
	reader, err := Create(jobs, want)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := Open(jobs, id); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a job without a keeper has its name already: %v", err)
	}
	out, err := reader.Output() // before the start, as the reader does it
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	k := keep(t, reader)
	got := look(t, jobs, id)
	if !reflect.DeepEqual(got.JobRecord, want) {
		t.Errorf("record\n%+v\nwant\n%+v", got.JobRecord, want)
	}
	if got.State != contract.JobRunning || !got.Followed || got.Main != nil || got.End != nil || got.WorkedAt != want.StartedAt {
		t.Errorf("a new job: %+v", got)
	}
	if l, err := reader.Look(); err != nil || l.State != contract.JobRunning {
		t.Errorf("the reader's own folder after it got its name: %v %v", l.State, err)
	}
	for name, list := range map[string]func(string) ([]string, error){"All": All, "Unended": Unended} {
		if ids, err := list(jobs); err != nil || !slices.Equal(ids, []string{id}) {
			t.Errorf("%s %v %v", name, ids, err)
		}
	}

	if err := os.WriteFile(filepath.Join(jobs, id, outputName), []byte("ok 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	k.do("worked")
	if got = look(t, jobs, id); got.Bytes != 5 || got.WorkedAt <= got.StartedAt {
		t.Errorf("%d bytes, worked at %d, started at %d", got.Bytes, got.WorkedAt, got.StartedAt)
	}
	reader.Close()
	if look(t, jobs, id).Followed {
		t.Error("followed without its reader")
	}
	k.do("main")
	if got = look(t, jobs, id); got.State != contract.JobRunning || got.Main == nil || *got.Main != (contract.JobMain{V: 1, ExitCode: 3, EndedAt: 1000}) {
		t.Errorf("the command ended, what it left behind runs: %v %+v", got.State, got.Main)
	}
	k.do("finish")
	if ids, err := Unended(jobs); err != nil || len(ids) != 0 {
		t.Errorf("a job with an end is still on the list: %v %v", ids, err)
	}
	k.leave()
	if got = look(t, jobs, id); got.State != contract.JobEnded || got.End == nil || *got.End.ExitCode != 3 || got.End.EndedAt != 2000 {
		t.Errorf("the end: %v %+v", got.State, got.End)
	}
	if b, err := io.ReadAll(out); err != nil || string(b) != "ok 1\n" {
		t.Errorf("the output %q %v", b, err)
	}

	if err := open(t, jobs, id).Remove(); err != nil {
		t.Fatal(err)
	}
	if ids, err := All(jobs); err != nil || len(ids) != 0 {
		t.Errorf("after the removal: %v %v", ids, err)
	}
	if left, _ := filepath.Glob(filepath.Join(jobs, ".*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// A folder that goes while somebody looks is no job, never a lost one.
func TestAFolderThatGoesIsNoJob(t *testing.T) {
	jobs, reader := newJob(t)
	k := keep(t, reader)
	f := open(t, jobs, reader.ID)
	here, old := filepath.Join(jobs, f.ID), filepath.Join(jobs, oldPrefix+f.ID)
	if err := os.Rename(here, old); err != nil {
		t.Fatal(err)
	}
	if l, err := f.Look(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("on its way out: %q, %v", l.State, err)
	}
	if err := os.Rename(old, here); err != nil {
		t.Fatal(err)
	}
	k.do("remove") // as the keeper of a short command does it
	k.leave()
	if l, err := f.Look(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("gone: %q, %v", l.State, err)
	}
	if ids, _ := Unended(jobs); len(ids) != 0 {
		t.Errorf("still on the list: %v", ids)
	}
	if ids, err := All(filepath.Join(jobs, "none")); err != nil || len(ids) != 0 {
		t.Errorf("no jobs folder: %v %v", ids, err)
	}
}

// The keeper took the room for the end at the start, so the end needs none on a disk that is full by now. What the command puts
// in the place of that room, or in a second place, is left alone.
func TestTheEndHasItsRoom(t *testing.T) {
	for _, c := range []struct {
		name  string
		does  func(room, aside string) error
		says  string
		moves bool // the room itself becomes the end
	}{
		{"nothing", func(_, _ string) error { return nil }, "finish", true},
		{"an end that is longer than the room", func(_, _ string) error { return nil }, "finish long", false},
		{"rm", func(room, _ string) error { return os.Remove(room) }, "finish", false},
		{"mv", func(room, aside string) error { return os.Rename(room, aside) }, "finish", false},
		{"ln", func(room, aside string) error { return os.Link(room, aside) }, "finish", false},
		{"ln -s", func(room, aside string) error { return errors.Join(os.Rename(room, aside), os.Symlink(aside, room)) }, "finish", false},
		{"another file", func(room, _ string) error {
			return errors.Join(os.Remove(room), os.WriteFile(room, make([]byte, roomBytes), 0o600))
		}, "finish", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			jobs, reader := newJob(t)
			k := keep(t, reader)
			path := func(name string) string { return filepath.Join(jobs, reader.ID, name) }
			before, err := os.Stat(path(roomName))
			if err != nil || before.Size() != roomBytes {
				t.Fatalf("the room at the start: %v, %v", before, err)
			}
			if err := c.does(path(roomName), path("aside")); err != nil {
				t.Fatal(err)
			}
			k.do(c.says)
			k.leave()
			after, err := os.Stat(path(endName))
			if err != nil || os.SameFile(before, after) != c.moves {
				t.Errorf("the end is the room itself: %v, want %v, %v", os.SameFile(before, after), c.moves, err)
			}
			if l := look(t, jobs, reader.ID); l.State != contract.JobEnded || l.End == nil || *l.End.ExitCode != 3 || l.End.EndedAt != 2000 || (len(l.End.Left) == 1) != (c.says == "finish long") {
				t.Errorf("%s: %+v", l.State, l.End)
			}
			for _, name := range []string{roomName, "aside"} { // what is left of it is as the command left it
				if b, err := os.ReadFile(path(name)); err == nil && (c.moves || !bytes.Equal(b, make([]byte, roomBytes))) {
					t.Errorf("%s has %.60q", name, b)
				}
			}
		})
	}
}

func TestARecordHasALimit(t *testing.T) {
	jobs, rec := filepath.Join(t.TempDir(), "jobs"), newRecord()
	rec.Line = strings.Repeat("x", contract.JobRecordMaxBytes)
	if _, err := Create(jobs, rec); err == nil {
		t.Error("a record that nobody would read was written")
	}
	rec.Line, rec.JobID = "true", "job_../../x"
	if _, err := Create(jobs, rec); err == nil {
		t.Error("a path as an id")
	}
	if left, _ := filepath.Glob(filepath.Join(jobs, ".*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// Whatever stands in the place of a job's file: nobody follows it, waits for it or takes it for a record.
func TestOpensOnlyPlainFiles(t *testing.T) {
	record := func(id string) []byte {
		rec := newRecord()
		rec.JobID = id
		b, _ := contract.Marshal(rec)
		return b
	}
	// elsewhere is a good record outside the job's folder.
	elsewhere := func(t *testing.T, id string) string {
		path := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.WriteFile(path, record(id), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ways := []struct {
		name  string
		plant func(t *testing.T, path, id string) error
		// recordOnly: in the place of another file it is only a record of the wrong shape.
		recordOnly bool
	}{
		{"a link", func(t *testing.T, path, id string) error { return os.Symlink(elsewhere(t, id), path) }, false},
		{"a second name", func(t *testing.T, path, id string) error { return os.Link(elsewhere(t, id), path) }, false},
		{"a named pipe", func(_ *testing.T, path, _ string) error { return syscall.Mkfifo(path, 0o600) }, false},
		{"a folder", func(_ *testing.T, path, _ string) error { return os.Mkdir(path, 0o700) }, false},
		{"too long", func(_ *testing.T, path, id string) error {
			return os.WriteFile(path, append(record(id), strings.Repeat(" ", contract.JobRecordMaxBytes)...), 0o600)
		}, false},
		{"of a later version", func(_ *testing.T, path, id string) error {
			return os.WriteFile(path, []byte(strings.Replace(string(record(id)), `"v":1`, `"v":2`, 1)), 0o600)
		}, false},
		{"of another job", func(_ *testing.T, path, _ string) error {
			return os.WriteFile(path, record(contract.NewID(contract.IDPrefixJob, time.Now())), 0o600)
		}, true},
		{"of another owner", func(t *testing.T, path, id string) error {
			if os.Geteuid() != 0 {
				t.Skip("only root can give a file away")
			}
			return errors.Join(os.WriteFile(path, record(id), 0o600), os.Chown(path, 1234, -1))
		}, false},
	}
	for _, w := range ways {
		t.Run(w.name, func(t *testing.T) {
			waits := time.AfterFunc(20*time.Second, func() { panic("somebody waits for " + w.name) })
			defer waits.Stop()
			jobs, reader := newJob(t)
			keep(t, reader).leave()
			f := open(t, jobs, reader.ID)
			plant := func(name string) {
				t.Helper()
				path := filepath.Join(jobs, f.ID, name)
				os.Remove(path)
				if err := w.plant(t, path, f.ID); err != nil {
					t.Fatal(err)
				}
			}
			if !w.recordOnly {
				for _, name := range []string{aliveName, followName, workedName, mainName, stopName, endName, "seen-x.json"} {
					plant(name)
				}
				l, err := f.Look()
				if err != nil || l.State != contract.JobLost || l.Followed || l.Main != nil || l.StopAsked != nil || len(l.Seen) != 0 {
					t.Errorf("everything but job.json is %s: %+v, %v", w.name, l, err)
				}
			}
			plant(recordName)
			if l, err := f.Look(); err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("job.json is %s and counts: %+v, %v", w.name, l.JobRecord, err)
			}
		})
	}
	t.Run("a link as the folder", func(t *testing.T) {
		jobs, reader := newJob(t)
		keep(t, reader).leave()
		id := contract.NewID(contract.IDPrefixJob, time.Now())
		if err := os.Symlink(filepath.Join(jobs, reader.ID), filepath.Join(jobs, id)); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(jobs, id); err == nil {
			t.Error("a link opens as a job")
		}
	})
}

func TestTheKernelSaysWhatRuns(t *testing.T) {
	jobs, reader := newJob(t)
	id, code := reader.ID, int64(0)
	k := keep(t, reader)
	f := open(t, jobs, id)
	writeEnd := func(by contract.JobStopper) { // as the job itself could do it
		t.Helper()
		if err := f.write(endName, contract.JobEnd{V: 1, EndedAt: 1, ExitCode: &code, StoppedBy: by}, false); err != nil {
			t.Fatal(err)
		}
	}
	writeEnd("")
	if l := look(t, jobs, id); l.State != contract.JobRunning || l.End != nil {
		t.Errorf("a running job that wrote its own end: %v %+v", l.State, l.End)
	}
	if err := os.Remove(filepath.Join(jobs, id, endName)); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(t.TempDir(), "jobs")
	if err := os.CopyFS(filepath.Join(copied, id), os.DirFS(filepath.Join(jobs, id))); err != nil {
		t.Fatal(err)
	}
	if l := look(t, copied, id); l.State != contract.JobLost {
		t.Errorf("the copy of a running job: %v", l.State)
	}
	if l := look(t, jobs, id); l.State != contract.JobRunning {
		t.Errorf("after a copy was made: %v", l.State)
	}

	_ = k.cmd.Process.Kill()
	k.leave()
	if l := look(t, jobs, id); l.State != contract.JobLost || l.End != nil {
		t.Errorf("a killed keeper: %v %+v", l.State, l.End)
	}
	if err := f.MainEnded(contract.JobMain{ExitCode: 7, EndedAt: 1000}); err != nil {
		t.Fatal(err)
	}
	if l := look(t, jobs, id); l.State != contract.JobEnded || *l.End.ExitCode != 7 || l.End.EndedAt != 1000 {
		t.Errorf("the end was not written any more: %v %+v", l.State, l.End)
	}
	if err := f.MainEnded(contract.JobMain{EndedAt: 1000, Behind: true}); err != nil {
		t.Fatal(err)
	}
	if l := look(t, jobs, id); l.State != contract.JobLost || l.End != nil {
		t.Errorf("what the command left behind had run on, and was cut off: %v %+v", l.State, l.End)
	}
	// A Mac that goes down ends the command and, before the keeper has written the end, the keeper.
	if err := f.NoteStop(contract.JobStopperMachine, time.Second); err != nil {
		t.Fatal(err)
	}
	if l := look(t, jobs, id); l.State != contract.JobStopped || l.End.StoppedBy != contract.JobStopperMachine || l.End.ExitCode != nil {
		t.Errorf("cut off after somebody asked for its end: %v %+v", l.State, l.End)
	}
	if err := f.MainEnded(contract.JobMain{ExitCode: 7, EndedAt: 1000}); err != nil {
		t.Fatal(err)
	}
	if l := look(t, jobs, id); l.State != contract.JobStopped || *l.End.ExitCode != 7 {
		t.Errorf("the command's own end after somebody asked for it: %v %+v", l.State, l.End)
	}
	writeEnd("")
	if l := look(t, jobs, id); l.State != contract.JobEnded {
		t.Errorf("an end: %v", l.State)
	}
	writeEnd(contract.JobStopperOwner)
	if l := look(t, jobs, id); l.State != contract.JobStopped {
		t.Errorf("an end with stoppedBy: %v", l.State)
	}
}

func TestStopReachesTheHolder(t *testing.T) {
	jobs, reader := newJob(t)
	k := keep(t, reader)
	f := open(t, jobs, reader.ID)
	if os.Geteuid() != 0 { // nothing can be written, as on a full disk: the signal goes out all the same
		if err := errors.Join(os.Chmod(filepath.Join(jobs, f.ID), 0o500), f.Stop(contract.JobStopperOwner, time.Second)); err != nil {
			t.Fatal(err)
		}
		k.expect("asked by owner and there stands nothing")
		if err := os.Chmod(filepath.Join(jobs, f.ID), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Whose word counts more stands there, whoever was first.
	for _, s := range []struct {
		by    contract.JobStopper
		grace time.Duration
		note  string
	}{
		{contract.JobStopperAgent, 9 * time.Second, "agent 9000"},
		{contract.JobStopperMachine, 20 * time.Second, "machine 20000"},
		{contract.JobStopperAgent, 9 * time.Second, "machine 20000"},
		{contract.JobStopperOwner, time.Second, "owner 1000"},
		{contract.JobStopperMachine, 20 * time.Second, "owner 1000"},
	} {
		if err := f.Stop(s.by, s.grace); err != nil {
			t.Fatal(err)
		}
		k.expect(fmt.Sprintf("asked by %s and there stands %s", s.by, s.note))
	}
	if err := errors.Join(k.cmd.Process.Signal(syscall.SIGSTOP), f.Stop(contract.JobStopperOwner, time.Second)); err != nil {
		t.Fatal(err)
	}
	k.expect("asked by owner and there stands owner 1000") // also by a keeper that was suspended
	k.leave()
	if l := look(t, jobs, f.ID); l.State != contract.JobLost || l.StopAsked == nil || l.StopAsked.By != contract.JobStopperOwner {
		t.Errorf("lost on its way out, and nobody can see who asked: %v %+v", l.State, l.StopAsked)
	}
	if err := os.Remove(filepath.Join(jobs, f.ID, stopName)); err != nil {
		t.Fatal(err)
	}
	if err := f.Stop(contract.JobStopperOwner, time.Second); err != nil || f.StopAsked() != nil {
		t.Errorf("a job that is over: %v %+v", err, f.StopAsked())
	}
}

func TestStopJobsAsksAllAtOnce(t *testing.T) {
	jobs, reader := newJob(t)
	second, err := Create(jobs, newRecord())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	keepers := []*keeper{keep(t, reader), keep(t, second)}
	stopped := make(chan error, 1)
	go func() { stopped <- StopJobs(t.Context(), jobs, nil, contract.JobStopperMachine, 20*time.Second) }()
	for _, k := range keepers { // the second is asked while the first still runs
		k.expect("asked by machine and there stands machine 20000")
	}
	keepers[0].leave()
	select {
	case err := <-stopped:
		t.Fatalf("it returned while a job runs: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := StopJobs(ctx, jobs, []string{second.ID, contract.NewID(contract.IDPrefixJob, time.Now())}, contract.JobStopperOwner,
		time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a job that does not end: %v", err)
	}
	// The same without a limit of the caller's: whoever holds the lock may be no keeper. This grace leaves 0.2 s of the limit.
	if err := StopJobs(t.Context(), jobs, []string{second.ID}, contract.JobStopperOwner, (200-contract.JobStopGraceMs)*time.Millisecond); !errors.Is(err, errStillRuns) || !strings.Contains(err.Error(), second.ID) {
		t.Errorf("a job that never ends: %v", err)
	}
	keepers[1].leave()
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}

// With rm, mv or ln a command can take its keeper's lock out of everybody's sight. The job must not look lost then: its command
// would be started a second time, and nobody could end the first.
func TestAKeeperTakesItsLockBack(t *testing.T) {
	jobs, reader := newJob(t)
	k := keep(t, reader)
	here := filepath.Join(jobs, reader.ID)
	alive, aside := filepath.Join(here, aliveName), filepath.Join(here, "aside")
	for what, do := range map[string]func() error{
		"nothing":       func() error { return nil },
		"removed":       func() error { return os.Remove(alive) },
		"another file":  func() error { return errors.Join(os.Rename(alive, aside), os.WriteFile(alive, nil, 0o600)) },
		"a second name": func() error { return os.Link(alive, filepath.Join(here, "second")) },
		"a link":        func() error { return errors.Join(os.Rename(alive, aside), os.Symlink(aside, alive)) },
		"a folder":      func() error { return errors.Join(os.Remove(alive), os.MkdirAll(filepath.Join(alive, "x"), 0o700)) },
	} {
		if err := do(); err != nil {
			t.Fatal(what, err)
		}
		k.do("guard")
		if pid, held, err := open(t, jobs, reader.ID).Keeper(); err != nil || !held || pid != k.cmd.Process.Pid {
			t.Errorf("%s: pid %d, held %v, %v", what, pid, held, err)
		}
	}
	k.do("finish")
	if l := look(t, jobs, reader.ID); l.State != contract.JobRunning {
		t.Errorf("its keeper lives: %v", l.State)
	}

	// All jobs together can move and come back, as with a disk. One that is taken away alone can never be ended again.
	moved := jobs + ".moved"
	if err := os.Rename(jobs, moved); err != nil {
		t.Fatal(err)
	}
	k.do("guard")
	if err := errors.Join(os.Rename(moved, jobs), os.Rename(here, filepath.Join(jobs, "elsewhere"))); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(k.in, "guard")
	k.expect("error: the job is gone")
}

func TestSweepTakesOnlyOldLeftovers(t *testing.T) {
	jobs, reader := newJob(t)
	keep(t, reader)
	id := func() string { return contract.NewID(contract.IDPrefixJob, time.Now()) }
	named, removed, listed, young := newPrefix+id(), oldPrefix+id(), filepath.Join(openName, id()), newPrefix+id()
	strange, strangeOpen, full := newPrefix+"job", filepath.Join(openName, "notes"), filepath.Join(openName, id()) // not ours
	for _, dir := range []string{named, removed, young, strange, strangeOpen, full} {
		if err := os.MkdirAll(filepath.Join(jobs, dir, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(jobs, listed), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{named, removed, listed, strange, strangeOpen, full, reader.ID, filepath.Join(openName, reader.ID)} {
		if err := os.Chtimes(filepath.Join(jobs, name), long, long); err != nil {
			t.Fatal(err)
		}
	}
	if err := Sweep(jobs, time.Now().Add(-time.Hour)); err == nil || !strings.Contains(err.Error(), full) {
		t.Errorf("a folder with something in it stands in open/: %v", err)
	}
	for name, want := range map[string]bool{named: false, removed: false, listed: false, young: true, reader.ID: true,
		filepath.Join(openName, reader.ID): true, strange: true, strangeOpen: true, full: true} {
		if _, err := os.Lstat(filepath.Join(jobs, name)); (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := Sweep(filepath.Join(jobs, "none"), time.Now()); err != nil {
		t.Errorf("no jobs folder: %v", err)
	}
}

func TestOutputKeepsItsPositions(t *testing.T) {
	_, f := newJob(t)
	for _, line := range []string{"first\n", "second\n"} { // two that write each append, as the command and what it starts do
		w, err := f.AppendOutput()
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		if _, err := w.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	out, err := f.Output()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if b, _ := io.ReadAll(out); string(b) != "first\nsecond\n" || Gone(out) != nil {
		t.Errorf("%q, gone %v", b, Gone(out))
	}
	w, err := f.AppendOutput()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Truncate(64 << 20); err != nil { // a hole stands for what a keeper gives back
		t.Fatal(err)
	}
	if _, err := w.WriteString("last\n"); err != nil {
		t.Fatal(err)
	}
	gone := Gone(out)
	if gone == nil || gone.From < 13 || gone.From > 1<<20 || gone.To <= 60<<20 || gone.To > 64<<20 {
		t.Errorf("gone %+v", gone)
	}
}

func TestSeenNeverGoesBack(t *testing.T) {
	jobs, reader := newJob(t)
	keep(t, reader).leave()
	for _, s := range []contract.JobSeen{{UpTo: 500, Main: true}, {UpTo: 200, End: true}, {UpTo: 300}} {
		if err := reader.Seen("thread:7", s); err != nil {
			t.Fatal(err)
		}
	}
	if err := reader.Seen("other", contract.JobSeen{UpTo: 1}); err != nil {
		t.Fatal(err)
	}
	l := look(t, jobs, reader.ID)
	if got := l.SeenBy("thread:7"); len(l.Seen) != 2 || got != (contract.JobSeen{V: 1, UpTo: 500, End: true, Main: true}) {
		t.Errorf("seen %+v", l.Seen)
	}

	// A record that is written anew at the moment of the look is there all the same, the old one or the new one.
	done := make(chan error, 1)
	go func() {
		var err error
		for i := int64(0); i < 3000 && err == nil; i++ {
			err = reader.Seen("other", contract.JobSeen{UpTo: 2 + i})
		}
		done <- err
	}()
	for looks := 0; ; looks++ {
		select {
		case err := <-done:
			if err != nil || looks == 0 {
				t.Errorf("%d looks: %v", looks, err)
			}
			return
		default:
		}
		if got := look(t, jobs, reader.ID).SeenBy("other"); got.UpTo == 0 {
			t.Fatalf("look %d finds no record while it is written anew", looks)
		}
	}
}

func TestTellOnce(t *testing.T) {
	_, f := newJob(t)
	for i, want := range []bool{true, false, false} {
		if got := f.TellOnce(contract.JobRunning); got != want {
			t.Errorf("running, try %d: %v", i, got)
		}
	}
	if !f.TellOnce(contract.JobLost) {
		t.Error("lost was never told")
	}
}
