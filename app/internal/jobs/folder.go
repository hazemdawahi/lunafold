// Package jobs is what the wrapper, the keeper, the store and the engine have in common of contracts/jobs.md: the folder of
// a job (§2.1), its lock and its states (§5), and the file of a run (§2.2). Everything here runs as the user of the agents,
// never as root, but for the run's file.
//
// A server and a computer list, read and stop these jobs (jobs.md §12). The commands of an agent's session are not kept yet.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The names in a jobs folder and in a job's folder (jobs.md §2.1).
const (
	openName  = "open"
	newPrefix = ".new-"
	oldPrefix = ".old-"

	recordName = "job.json"
	outputName = "out.log"
	aliveName  = "alive"
	followName = "follow"
	workedName = "worked"
	mainName   = "main.json"
	stopName   = "stop.json"
	endName    = "end.json"
	roomName   = "end.room" // as long as endName, so that the rename needs no more room in the folder either
	seenPrefix = "seen-"
	seenSuffix = ".json"
	toldPrefix = "told-"
	countsName = "counts.json"
)

// Folder is a job's folder, open. Its files are opened by their names inside it, so a link or another folder that somebody
// puts in its place leads nowhere. Not safe for concurrent use.
type Folder struct {
	ID   string
	jobs string
	name string // in jobs: ID, or .new-ID while only its reader and its keeper know it
	dir  *dir
	// lock is the file whose lock this process holds: follow in the reader, alive in the keeper, nil in everybody else.
	lock *os.File
	// room is the keeper's place for the end, nil without one.
	room *os.File
}

// roomBytes is one block of a disk: an end has a few hundred bytes.
const roomBytes = 4096

// holding keeps every Folder with a lock reachable: a file that nobody refers to is closed by the collector, and then its
// lock is gone while the process still counts on it.
var holding sync.Map

func openFolder(jobs, name, id string) (*Folder, error) {
	if !contract.IsJobID(id) {
		return nil, fmt.Errorf("no job id: %q: %w", id, fs.ErrNotExist)
	}
	d, err := openDir(filepath.Join(jobs, name))
	if err != nil {
		return nil, err
	}
	return &Folder{ID: id, jobs: jobs, name: name, dir: d}, nil
}

// Open opens the folder of a job, fs.ErrNotExist without one.
func Open(jobs, id string) (*Folder, error) { return openFolder(jobs, id, id) }

// OpenNew opens, for its keeper, the folder that Create made.
func OpenNew(jobs, id string) (*Folder, error) { return openFolder(jobs, newPrefix+id, id) }

// Close closes the folder and lets its lock go.
func (f *Folder) Close() {
	holding.Delete(f)
	f.lock.Close() // nil is no harm
	f.room.Close()
	f.dir.close()
}

// path is where the folder is. The keeper gives it its name while the reader has it open under the first one.
func (f *Folder) path() string {
	if f.name != f.ID && f.dir.at(filepath.Join(f.jobs, f.ID)) {
		f.name = f.ID
	}
	return filepath.Join(f.jobs, f.name)
}

func (f *Folder) hold(l *os.File) {
	f.lock = l
	holding.Store(f, true)
}

// ---------------------------------------------------------------------------------------------
// The life of a job, in the order of its steps
// ---------------------------------------------------------------------------------------------

// Create makes the folder of a new job for its reader: the record, an empty output, and the lock that says that somebody
// follows the job, until Close or the end of this process. Nobody else knows the folder before the keeper called Hold. A
// record that is longer than JobRecordMaxBytes is an error, as everything else that goes wrong: the command then runs
// without a keeper (jobs.md §3).
func Create(jobs string, rec contract.JobRecord) (*Folder, error) {
	if !contract.IsJobID(rec.JobID) {
		return nil, fmt.Errorf("no job id: %q", rec.JobID)
	}
	if err := errors.Join(privateDir(jobs), os.MkdirAll(filepath.Join(jobs, openName), 0o700)); err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(jobs, newPrefix+rec.JobID), 0o700); err != nil {
		return nil, err
	}
	f, err := OpenNew(jobs, rec.JobID)
	if err != nil {
		_ = os.Remove(filepath.Join(jobs, newPrefix+rec.JobID))
		return nil, err
	}
	if err := f.fill(rec); err != nil {
		f.Close()
		_ = os.RemoveAll(f.path())
		return nil, err
	}
	return f, nil
}

func (f *Folder) fill(rec contract.JobRecord) error {
	if err := f.write(recordName, rec, false); err != nil {
		return err
	}
	out, err := f.dir.create(outputName)
	if err != nil {
		return err
	}
	out.Close()
	if !follows {
		return nil
	}
	l, err := f.dir.create(followName)
	if err != nil {
		return err
	}
	f.hold(l)
	return flock(l)
}

// Hold makes this process the keeper of a new job: it locks alive, takes room for the end, puts the job on the list of those
// without an end, and gives the folder its name. From then on everybody sees a running job, until this process ends.
//
// The system takes the lock away as soon as this process closes any descriptor of alive. So a keeper never opens its own
// job a second time, and from here on calls neither Look, Keeper nor Stop on it: it reads its record with Look before.
func (f *Folder) Hold() error {
	l, err := f.dir.create(aliveName)
	if err != nil {
		return err
	}
	f.hold(l)
	if err := lockRecord(l); err != nil {
		return err
	}
	open, err := os.OpenFile(filepath.Join(f.jobs, openName, f.ID), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	open.Close()
	if err := f.dir.move(f.path(), filepath.Join(f.jobs, f.ID)); err != nil {
		return errors.Join(err, f.unlist())
	}
	f.name = f.ID
	f.takeRoom() // now: it stays open, and Windows gives no folder another name while a file in it is open
	return nil
}

// takeRoom keeps a block of the disk for the end: nobody knows how full it is by then. A job that gets none runs all the same.
func (f *Folder) takeRoom() {
	r, err := f.dir.create(roomName)
	if err != nil {
		return
	}
	if _, err := r.Write(make([]byte, roomBytes)); err != nil {
		r.Close()
		_ = f.dir.remove(roomName)
		return
	}
	f.room = r
}

// Worked notes that the job works now.
func (f *Folder) Worked() error {
	err := f.dir.touch(workedName)
	if errors.Is(err, fs.ErrNotExist) {
		var w *os.File
		if w, err = f.dir.create(workedName); err == nil {
			w.Close()
		}
	}
	return err
}

// MainEnded notes that the command itself has ended. The keeper does it before the reader hears of the end: else the same
// command, sent again at once, meets a job that seems to run.
func (f *Folder) MainEnded(m contract.JobMain) error {
	m.V = 1
	return f.write(mainName, m, false)
}

// Finish writes the end so that a power cut cannot lose it, and takes the job off the list of those without one. A name that
// stays there does no harm: it leads to a job that has ended.
func (f *Folder) Finish(e contract.JobEnd) error {
	e.V = 1
	if f.intoRoom(e) != nil {
		if err := f.write(endName, e, true); err != nil {
			return err
		}
	}
	_ = f.unlist()
	return nil
}

// intoRoom writes the end into the room that takeRoom took: a full disk has none for a new file. It fails without that room,
// when the name leads to another file by now, and when the end is longer. Only a full disk that puts each change into a new
// block, such as a Mac's or btrfs, can still refuse it.
func (f *Folder) intoRoom(e contract.JobEnd) error {
	b, err := f.encode(endName, e)
	if err != nil {
		return err
	}
	if f.room == nil || len(b) > roomBytes || !f.dir.is(roomName, f.room) {
		return errNotPlain
	}
	if _, err = f.room.WriteAt(b, 0); err != nil {
		return err
	}
	if err = errors.Join(f.room.Truncate(int64(len(b))), f.room.Sync()); err != nil {
		return err
	}
	if err = errors.Join(f.dir.rename(roomName, endName), f.dir.sync()); err == nil {
		f.room.Close() // now others can take the folder away, on Windows too
	}
	return err
}

// Guard sees to it that others find the job and can end it for as long as it runs: with rm, mv or ln a command can take its
// keeper's lock out of their sight, and then the keeper takes a new one. It is false when the job's folder itself was taken
// out of the folder of all jobs: nobody could ever end that job again.
func (f *Folder) Guard() bool {
	if !f.dir.is(aliveName, f.lock) {
		_ = f.lockAnew() // what fails now is tried at the next look
	}
	if !f.dir.gone(f.path()) {
		return true
	}
	_, err := os.Stat(f.jobs)
	return err != nil // the disk went, or somebody moved everything
}

// lockAnew puts a new alive, which this process has locked, in the place of whatever stands there.
func (f *Folder) lockAnew() error {
	tmp := "." + aliveName + "." + contract.NewULID(time.Now())
	l, err := f.dir.create(tmp)
	if err != nil {
		return err
	}
	if err = lockRecord(l); err == nil {
		if err = f.dir.rename(tmp, aliveName); err != nil { // a folder stands there
			err = errors.Join(f.dir.rename(aliveName, tmp+".old"), f.dir.rename(tmp, aliveName))
		}
	}
	if err != nil {
		l.Close()
		return errors.Join(err, f.dir.remove(tmp))
	}
	f.lock.Close()
	f.lock = l
	return nil
}

// Remove takes the folder away: by a rename first, so that whoever looks finds no job, then what is in it.
func (f *Folder) Remove() error {
	f.room.Close() // Windows moves no folder in which a file is open; nil is no harm
	old := filepath.Join(f.jobs, oldPrefix+f.ID)
	if err := f.dir.move(f.path(), old); err != nil {
		return err
	}
	return errors.Join(f.unlist(), os.RemoveAll(old))
}

func (f *Folder) unlist() error {
	if err := os.Remove(filepath.Join(f.jobs, openName, f.ID)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// What others leave in the folder
// ---------------------------------------------------------------------------------------------

// Stop ends a job through its keeper (jobs.md §8): it notes how long the job has, and sends the signal that says who asks to
// the process that the kernel names as the holder of the lock, never to a number from a file. A job that nobody holds is
// over, and nothing happens.
func (f *Folder) Stop(by contract.JobStopper, grace time.Duration) error {
	pid, held, err := f.Keeper()
	if err != nil || !held {
		return err
	}
	if pid <= 0 {
		return fmt.Errorf("%s: its keeper is out of this process's sight", f.ID)
	}
	keeper, err := os.FindProcess(pid) // on Linux a pidfd, which stays with this process whoever gets its number next
	if err != nil {
		if _, held, lookErr := f.Keeper(); lookErr == nil && !held { // Windows finds none that has ended meanwhile
			return nil
		}
		return err
	}
	defer keeper.Release()
	if again, held, err := f.Keeper(); err != nil || !held || again != pid {
		return err // it ended meanwhile, and nobody takes a job over
	}
	if err := signalStop(keeper, by, f.NoteStop(by, grace)); !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

// Outranks reports whether a's word counts more than b's when both end a job. What the owner ends never starts again
// (jobs.md §9.1), whoever was first. And a machine that goes down signals the readers of its agents too, who take that for
// the agent's wish.
func Outranks(a, b contract.JobStopper) bool {
	rank := map[contract.JobStopper]int{contract.JobStopperAgent: 1, contract.JobStopperMachine: 2, contract.JobStopperOwner: 3}
	return rank[a] > rank[b]
}

// NoteStop writes who asks for the job's end and how long the job has, unless somebody did whose word counts as much. Stop
// does it, and a keeper that the machine itself signals: a Mac that goes down gives it 3 s, too few to count on an end.
func (f *Folder) NoteStop(by contract.JobStopper, grace time.Duration) error {
	if s := f.StopAsked(); s != nil && !Outranks(by, s.By) {
		return nil
	}
	return f.write(stopName, contract.JobStop{V: 1, By: by, GraceMs: grace.Milliseconds(), At: time.Now().UnixMilli()}, false)
}

// StopAsked is what whoever ends the job wrote, nil when nobody does.
func (f *Folder) StopAsked() *contract.JobStop { return read[contract.JobStop](f, stopName) }

// Seen adds to what a session has read of the job. It never goes back.
func (f *Folder) Seen(sessionID string, s contract.JobSeen) error {
	name := seenPrefix + contract.JobSeenKey(sessionID) + seenSuffix
	was := read[contract.JobSeen](f, name)
	if was == nil {
		was = &contract.JobSeen{}
	}
	now := was.With(s)
	if now == *was {
		return nil
	}
	return f.write(name, now, false)
}

// Counts is what somebody counted in the output of the job once it was over, nil when nobody has. The command can write that
// file too: what cannot be is none, and whoever asks looks whether the output still has this size.
func (f *Folder) Counts() *contract.JobCounts {
	c := read[contract.JobCounts](f, countsName)
	if c == nil || min(c.Size, c.Lines, c.First, c.Last, c.End, c.Done, c.Total, c.Total-c.Done) < 0 {
		return nil
	}
	return c
}

// NoteCounts writes that, so that nobody has to read the whole output again.
func (f *Folder) NoteCounts(c contract.JobCounts) error {
	c.V = 1
	return f.write(countsName, c, false)
}

// TellOnce is true the first time for each state, so that the wrapper answers a command with a running or a lost job once
// (jobs.md §3.1). When it cannot be noted it is false: the command is not held up for ever.
func (f *Folder) TellOnce(s contract.JobState) bool {
	t, err := f.dir.create(toldPrefix + string(s))
	if err != nil {
		return false
	}
	t.Close()
	return true
}

// Output opens the job's output for reading.
func (f *Folder) Output() (*os.File, error) { return f.dir.open(outputName) }

// AppendOutput opens it for writing at its end: for the command, and for the keeper that gives its middle back.
func (f *Folder) AppendOutput() (*os.File, error) { return f.dir.append(outputName) }

// ---------------------------------------------------------------------------------------------
// Looking
// ---------------------------------------------------------------------------------------------

// Look reads the state of a job as the kernel and the files show it now (jobs.md §5): fs.ErrNotExist when there is none,
// another error for a folder without a record that counts. Of its other files, one that does not pass jobs.md §2.1 counts as
// not there. What needs the output or the command's words is the store's: Failed, Lines, FailLines, FailEnd and Filter.
func (f *Folder) Look() (contract.Job, error) {
	var l contract.Job
	if err := f.read(recordName, &l.JobRecord); err != nil {
		return l, f.gone(err)
	}
	if l.JobID != f.ID {
		return l, fmt.Errorf("%s: its record is the one of %q", f.ID, l.JobID)
	}
	// The lock before the end: a keeper writes the end before it lets go, so a job without both is lost.
	_, held, err := f.Keeper()
	if err != nil {
		return l, f.gone(err)
	}
	// The reader before the command's own end: a keeper writes that before its reader hears of it and goes, so a job without
	// both goes on without a reader.
	l.Followed = f.followed()
	l.Main = read[contract.JobMain](f, mainName)
	l.StopAsked = f.StopAsked()
	l.WorkedAt = l.StartedAt
	if st, err := f.stat(workedName); err == nil {
		l.WorkedAt = max(l.StartedAt, st.ModTime().UnixMilli())
	}
	switch end := read[contract.JobEnd](f, endName); {
	case held:
		l.State = contract.JobRunning
	case end != nil && end.StoppedBy != "":
		l.State, l.End = contract.JobStopped, end
	case end != nil:
		l.State, l.End = contract.JobEnded, end
	case l.Main != nil && (l.StopAsked != nil || !l.Main.Behind): // only the end was not written any more
		l.State, l.End = contract.JobEnded, &contract.JobEnd{V: 1, EndedAt: l.Main.EndedAt, ExitCode: &l.Main.ExitCode}
		if l.StopAsked != nil {
			l.State, l.End.StoppedBy = contract.JobStopped, l.StopAsked.By
			l.End.EndedAt = max(l.End.EndedAt, l.StopAsked.At)
		}
		if l.Main.Behind && l.Main.ExitCode == 0 {
			l.End.ExitCode = nil // of what ran on, nobody knows it
		}
	default: // also when it was something that the command had left behind, such as a training with an & behind it
		l.State = contract.JobLost
	}
	if st, err := f.stat(outputName); err == nil {
		l.Bytes = st.Size()
	}
	names, err := f.dir.names()
	if err != nil {
		return l, f.gone(err)
	}
	l.Seen = map[string]contract.JobSeen{}
	for _, n := range names {
		key, ok := strings.CutPrefix(n, seenPrefix)
		if !ok {
			continue
		}
		if key, ok = strings.CutSuffix(key, seenSuffix); !ok {
			continue
		}
		if s := read[contract.JobSeen](f, n); s != nil {
			l.Seen[key] = *s
		}
	}
	return l, f.gone(nil)
}

func (f *Folder) stat(name string) (fs.FileInfo, error) {
	r, err := f.dir.open(name)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.Stat()
}

// gone is fs.ErrNotExist when the folder is no longer there under its name: a job that went meanwhile can look lost. Else
// it is err.
func (f *Folder) gone(err error) error {
	if !f.dir.at(f.path()) {
		return fmt.Errorf("%s: %w", f.ID, fs.ErrNotExist)
	}
	return err
}

// Keeper is the process that keeps the job, as the kernel names the holder of its lock. Without one the job does not run.
func (f *Folder) Keeper() (pid int, held bool, err error) {
	l, err := f.dir.open(aliveName)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotPlain) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer l.Close()
	return recordHolder(l)
}

func (f *Folder) followed() bool {
	l, err := f.dir.open(followName)
	if err != nil {
		return false
	}
	defer l.Close()
	return flocked(l)
}

// All are the ids of the jobs of a folder, the newest first. Without the folder there are none.
func All(jobs string) ([]string, error) { return ids(jobs) }

// Unended are the ids of the jobs without an end, running or lost, the newest first: those that a new command is compared
// with. Old jobs do not make it slower (jobs.md §2.1).
func Unended(jobs string) ([]string, error) { return ids(filepath.Join(jobs, openName)) }

func ids(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if contract.IsJobID(e.Name()) {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out, nil
}

// ---------------------------------------------------------------------------------------------
// All jobs of a folder
// ---------------------------------------------------------------------------------------------

var errStillRuns = errors.New("it was asked to end and still runs")

// StopJobs asks the jobs to end, all of them at once, and returns once they have, when ctx ends, or JobStopGraceMs after
// their time was over: a folder can hold a lock whose holder is no keeper. nil ids: every job that runs.
func StopJobs(ctx context.Context, jobs string, ids []string, by contract.JobStopper, grace time.Duration) error {
	ctx, cancel := context.WithTimeoutCause(ctx, grace+contract.JobStopGraceMs*time.Millisecond, errStillRuns)
	defer cancel()
	var errs error
	if ids == nil {
		ids, errs = Unended(jobs)
	}
	var asked []*Folder
	for _, id := range ids {
		f, err := Open(jobs, id)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			defer f.Close()
			asked = append(asked, f)
			err = f.Stop(by, grace)
		}
		errs = errors.Join(errs, err)
	}
	// A keeper takes one signal of the machine's without its word for that of a machine that goes down, which signals the command
	// itself (jobs.md §4 step 6). So where a full disk took no word it is asked again, later than it counts two signals as one.
	again := time.NewTicker(250 * time.Millisecond)
	defer again.Stop()
	for _, f := range asked {
		for f.awake() && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-again.C:
				for _, f := range asked {
					if f.StopAsked() == nil {
						_ = f.Stop(by, grace)
					}
				}
			case <-time.After(20 * time.Millisecond):
			}
		}
		if ctx.Err() != nil && f.awake() {
			errs = errors.Join(errs, fmt.Errorf("%s: %w", f.ID, context.Cause(ctx)))
		}
	}
	return errs
}

// awake reports whether the job still runs, and lets its keeper go on when somebody has suspended it: one that is suspended
// ends nothing.
func (f *Folder) awake() bool {
	pid, held, err := f.Keeper()
	if err == nil && held && pid > 0 {
		wake(pid)
	}
	return err == nil && held
}

// Sweep removes what a crash left in a jobs folder before the given time: folders that never got a name or that somebody was
// removing, and names in open/ without a folder.
func Sweep(jobs string, before time.Time) error {
	leftover := func(e fs.DirEntry) bool {
		st, err := e.Info()
		return err == nil && st.ModTime().Before(before)
	}
	entries, errs := os.ReadDir(jobs)
	if errors.Is(errs, fs.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		id, isNew := strings.CutPrefix(e.Name(), newPrefix)
		id, isOld := strings.CutPrefix(id, oldPrefix)
		if (isNew || isOld) && contract.IsJobID(id) && leftover(e) {
			errs = errors.Join(errs, os.RemoveAll(filepath.Join(jobs, e.Name())))
		}
	}
	open := filepath.Join(jobs, openName)
	entries, err := os.ReadDir(open)
	if !errors.Is(err, fs.ErrNotExist) {
		errs = errors.Join(errs, err)
	}
	for _, e := range entries {
		if !contract.IsJobID(e.Name()) || !leftover(e) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(jobs, e.Name())); errors.Is(err, fs.ErrNotExist) {
			errs = errors.Join(errs, os.Remove(filepath.Join(open, e.Name()))) // a file: open can be a link to elsewhere
		}
	}
	return errs
}

// ---------------------------------------------------------------------------------------------
// Records
// ---------------------------------------------------------------------------------------------

// errRecord is a record that does not count.
var errRecord = errors.New("not a record of this version")

// read is a record of a job, nil when there is none that counts.
func read[T any](f *Folder, name string) *T {
	v := new(T)
	if f.read(name, v) != nil {
		return nil
	}
	return v
}

func (f *Folder) read(name string, v any) error {
	r, err := f.dir.open(name)
	if err != nil {
		return err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, contract.JobRecordMaxBytes+1))
	if err != nil {
		return err
	}
	var head struct {
		V int `json:"v"`
	}
	if len(b) > contract.JobRecordMaxBytes || json.Unmarshal(b, &head) != nil || head.V != 1 || json.Unmarshal(b, v) != nil {
		return fmt.Errorf("%s/%s: %w", f.ID, name, errRecord)
	}
	return nil
}

// encode is a record as it stands in its file.
func (f *Folder) encode(name string, v any) ([]byte, error) {
	b, err := contract.Marshal(v)
	if err == nil && len(b) >= contract.JobRecordMaxBytes {
		err = fmt.Errorf("%s/%s: %d bytes, more than a record may have", f.ID, name, len(b)+1)
	}
	return append(b, '\n'), err
}

// write puts a record in its place whole: a new file and a rename. With durable it is on the disk when write returns.
func (f *Folder) write(name string, v any, durable bool) error {
	b, err := f.encode(name, v)
	if err != nil {
		return err
	}
	tmp := "." + name + "." + contract.NewULID(time.Now())
	w, err := f.dir.create(tmp)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	if err == nil && durable {
		err = w.Sync()
	}
	if err = errors.Join(err, w.Close()); err == nil {
		err = f.dir.rename(tmp, name)
	}
	if err != nil {
		_ = f.dir.remove(tmp)
		return err
	}
	if durable {
		return f.dir.sync()
	}
	return nil
}
