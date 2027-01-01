// Package starts runs the commands that a computer of the owner starts on this device (jobs.md §13), on a server and on a
// computer alike. What differs between the two is a Place.
package starts

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// Host is what keeps commands on this device. The zero value: nothing does, so there are no starts and no capability for them.
type Host struct {
	Dir   string // the jobs folder
	Store contract.JobStore
	// Shell is lunafold-sh with these arguments: on a server as the agents' user with a clean environment, on a computer as the
	// owner.
	Shell func(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd
	// Changed says that JobStarts.List or Of can be another one now.
	Changed func()
	// Running calls changed with how many jobs run and are not quiet, at once and after each change.
	Running func(changed func(jobs int))
}

// Keeps reports whether commands are kept here.
func (h Host) Keeps() bool { return h.Store != nil }

// Syncer is the file sync as the starts ask it. One that is a contract.SyncerRefused too says which files it could not write.
type Syncer interface {
	contract.SyncerIn
	DownloadedBytes(ns string) int64
	Flush(ctx context.Context, ns string, first ...string) (int64, error)
	PendingPaths(ns string) []string
	Unsent(ns string) (files []contract.UnsentFile, whole bool)
}

// Options are what New needs. Everything but Use, Said, Moved, At, Clock and Logger is there.
type Options struct {
	Host
	Notes  string // the folder of the notes (jobs.md §13.3)
	BootID string // of the running system: a note with another one ends
	// Server: a stop signal ends what waits, and the keeper gets the word `machine`.
	Server bool
	// PC: this is a Windows PC. A command ends there with its keeper, and a file that somebody reads can stop a program from
	// saving over it (data.md §5.2).
	PC     bool
	Spaces func() []contract.LocalSpace
	Place  Place
	// Sync is asked for the files of a start, and flushed at the end of a job.
	Sync Syncer
	Hub  Hub
	// Book is the list of machines and this device's key: only what a computer of the list signed starts here (jobs.md §15.2).
	Book signed.Book
	// Refusals counts what nobody signed, for `lunafold status`; nil: nobody asks.
	Refusals *signed.Refusals
	// Moved is another number while big files of a project come here; nil: only Hub.DataMissing tells.
	Moved func(spaceID, project string) int64
	// Refused is the file that this device could not keep under its name, of the data set or below the folder at a space path; ""
	// or nil: nobody knows. link: the name is that of a link, which stands where a folder has to be.
	Refused func(spaceID, path string) (name string, link bool)
	// InUse is contract.DataInUse.DatabasesInUse for this device; nil: nobody knows.
	InUse func(ctx context.Context, spaceID, project string) (dbs []contract.UnsentFile, others bool)

	// At is for tests: called before each step, with files, env, setup, data, last, launching, started or ended, and after each
	// write of a note, with "noted".
	At     func(jobID, step string)
	Clock  contract.Clock // nil: the real one
	Logger *slog.Logger   // nil: none
}

// Hub is what a start asks the router (routerapi.Client).
type Hub interface {
	DataMissing(ctx context.Context, spaceID, cwd, on string) (contract.DataMissing, error)
}

// Start is one start, as its note has it.
type Start struct {
	contract.JobStartMsg
	Dir     string    // Cwd as an absolute path of this device
	Project string    // the folder of its project in the space, as far as it is here
	AskedAt time.Time // when this device said yes
}

// State is what a step says of itself while it waits.
type State struct {
	// Text is one line for the person: what it waits for. With a full stop at its end it is whole sentences and stands alone, else
	// it goes on behind "It is getting ready: ", such as "installing packages (uv)".
	Text string
	// Mark is what moved, as any text: the one clock of a start (runWaitMaxMs) begins anew with each other one.
	Mark string
	// Until: the time before it does not count for that clock.
	Until time.Time
	// Asks, of Values: only the owner's yes is missing. A page asks him then (the JobWait env).
	Asks bool
}

// Ended ends a start: Why is one of contract.JobNotStartedWhys, Text what the person reads behind "Nothing was started: ". Older:
// one with OlderFiles would run.
type Ended struct {
	Why, Text string
	Older     bool
}

func (e *Ended) Error() string { return e.Text }

// Step is one step of a start. It returns nil once the step is over, *Ended to end the start, and any other error to be asked
// again after a pause. notes are contract.JobNotes. It is asked again right before the command, and after a restart.
type Step func(ctx context.Context, s Start, say func(State)) (notes []string, err error)

// Place is what differs between a server and a computer.
type Place struct {
	// Allowed reports whether this device takes commands now. A server does with the owner's yes to the whole
	// folder (whole-folder.md §2); a computer reads runJobs each time.
	Allowed func(ctx context.Context) bool
	// Use brings the project here before anything else; nil: what this device has of the space is all here.
	Use Step
	// Files returns the commit of the space that has to be applied here, at least s.Seq. *Ended: the files cannot come, such as
	// in a paused sync. Asked at each look.
	Files func(ctx context.Context, s Start) (seq int64, err error)
	// Values are the project's .env values, Packages its tools, packages and databases.
	Values, Packages Step
	// Env is the environment of the command. first, when it is not "", is the first line of the job's output.
	Env func(ctx context.Context, s Start) (env []string, first string, err error)
	// Look looks once at what git ignores in a project before the router is asked for big files (jobs.md §13.4). nil: nothing has
	// to, since this device looks all the time.
	Look func(ctx context.Context, spaceID, folder string) error
	// Unseen reports whether something changed in a project since that look. nil: nobody looks.
	Unseen func(spaceID, folder string) bool
	// Said is contract.FreshData.Said for this device. nil: it has no big files of its own, so every file is an ordinary one and the
	// file sync alone knows what is here and what waits. Then nobody asks the router for big files either (jobs.md §13.4).
	Said func(ctx context.Context, spaceID, folder string) ([]contract.FreshFile, error)
	// Notes are those that do not come from a step, such as sleeps; nil: none.
	Notes func() []string
}

// Starts are the starts of this device.
type Starts struct {
	o Options

	gate    sync.Mutex    // one job.start at a time: its checks and the write of its note
	sending chan struct{} // one flush after the end of a job at a time, with the look at what it left

	mu       sync.Mutex
	all      map[string]*one
	run      context.Context // of Run, nil before it
	stopping bool
	news     chan struct{} // closed when something of a start is another one, and then a new one
	names    map[string]string
	work     sync.WaitGroup // what Run started
	woken    chan struct{}  // the jobs are to be looked at
}

// one is a start: its note, and what only this process knows of it. Starts.mu guards it.
type one struct {
	note
	resumed bool                  // it was there before this process
	says    map[string]said       // of each step that waits
	feed    int64                 // the commit that it waits for now, 0 for none
	missing *contract.DataMissing // the last answer
	proving bool                  // somebody looks after its endSeq
	open    bool                  // a look after its end found a database that a program has open
	disk    string                // the state that the note has on the disk, "" without a note there
	triedAt time.Time             // when the router was there and its results were not all sent yet
	looked  bool                  // Place.Look was here
	// Of the files that the command keeps (keeps.go): holds, the file sync put it on the list and its command did not begin yet;
	// asks, what it says while it waits for that; whole, the file sync said no once; waiting, something waits for the command that runs.
	// told, a look at the jobs was asked for before the start ends for one that keeps its files; upTo, what Hold said that it reads.
	holds, whole, waiting, told bool
	asks                        string
	upTo                        int64
	// project is the one of its folder: for good, or looked up at projectAt and kept for lookEvery.
	project   *string
	projectAt time.Time

	stop context.CancelCauseFunc // ends the goroutine of a start that waits
	over chan struct{}           // closed when that goroutine is over
	// file is held while the note is written, so that the newest one is written last.
	file sync.Mutex
}

// said is a State with its text as it may be shown.
type said struct {
	State
	text string
}

var _ contract.JobStarts = (*Starts)(nil)

// lookEvery is how often a start that waits looks around, pauseMax the longest pause between two tries of a step.
const (
	lookEvery = contract.RunLookMs * time.Millisecond
	pauseMax  = contract.RunRetryMaxMs * time.Millisecond
)

// New reads the notes. It starts nothing: Run does.
func New(o Options) (*Starts, error) {
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Starts{o: o, all: map[string]*one{}, news: make(chan struct{}), names: map[string]string{}, woken: make(chan struct{}, 1),
		sending: make(chan struct{}, 1)}
	if err := s.read(); err != nil {
		return nil, err
	}
	return s, nil
}

// Run goes on with the notes and runs the starts until ctx ends, which ends none of them.
func (s *Starts) Run(ctx context.Context) error {
	s.mu.Lock()
	s.run = ctx
	for _, j := range s.all {
		s.goOn(j)
	}
	s.mu.Unlock()
	s.follow(ctx)
	s.mu.Lock()
	s.run = nil // nothing new begins
	s.mu.Unlock()
	s.work.Wait()
	return nil
}

// goOn starts the goroutine of a start that has to become a command. The caller holds mu.
func (s *Starts) goOn(j *one) {
	if s.run == nil || j.State != waits && j.State != launching {
		return
	}
	ctx, stop := context.WithCancelCause(s.run)
	j.stop, j.over = stop, make(chan struct{})
	s.work.Go(func() {
		defer close(j.over)
		defer stop(nil)
		s.bring(ctx, j)
	})
}

// Stopping ends every start that waits: the server was told to stop. On a computer it does nothing.
func (s *Starts) Stopping() {
	if !s.o.Server {
		return
	}
	s.mu.Lock()
	s.stopping = true
	all := s.sorted()
	s.mu.Unlock()
	for _, j := range all {
		s.end(j, waits, &Ended{Why: target, Text: s.Name() + " was told to stop."}, "")
	}
}

// Take is the handler of job.start on the router's connection. The messages behind it do not wait.
func (s *Starts) Take(ctx context.Context, msg contract.Message) (any, error) {
	m, ok := msg.(*contract.JobStartMsg)
	if !ok {
		return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
	}
	if wsclient.OnWay(ctx) > contract.RunAskMs*time.Millisecond { // it waited while this computer slept
		return nil, contract.NewError(contract.CodeUnavailable, "nobody waits for this start any more")
	}
	d := wsclient.NewDeferred()
	go func() {
		// Whatever becomes of the connection: a start that is on the disk is one.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), contract.RunAskMs*time.Millisecond)
		defer cancel()
		d.Resolve(s.Handle(ctx, m))
	}()
	return d, nil
}

// take is what this device does with a start that one of the owner's computers signed: with a result also when it refuses, with
// an error only when nobody knows what became of it. by is the note of who signed.
func (s *Starts) take(ctx context.Context, m *contract.JobStartMsg, by signer) (contract.JobStartResult, error) {
	if !contract.IsJobID(m.JobID) {
		return contract.JobStartResult{}, contract.NewError(contract.CodeInvalidRequest, "the id of the start is none")
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	refuse := func(why contract.JobStartWhy) (contract.JobStartResult, error) {
		return s.refuse(m, by, contract.JobStartResult{State: contract.JobStartRefused, Why: why, JobID: m.JobID})
	}

	s.mu.Lock()
	if j := s.all[m.JobID]; j != nil {
		defer s.mu.Unlock()
		return s.answer(j), nil
	}
	stopping := s.stopping
	s.mu.Unlock()
	if _, err := os.Lstat(s.path(m.JobID)); !errors.Is(err, fs.ErrNotExist) {
		return contract.JobStartResult{}, contract.NewError(contract.CodeUnavailable, "the note of this start cannot be read")
	}
	switch {
	case !by.inTime(s.now()):
		return refuse(contract.JobStartClock)
	case stopping:
		return refuse(contract.JobStartStopping)
	case !s.o.Place.Allowed(ctx):
		return refuse(contract.JobStartOffHere)
	}
	space, ok := s.space(m.SpaceID)
	if !ok {
		return refuse(contract.JobStartSpace)
	}
	if _, err := folderIn(space, m.Cwd); err != nil || s.outside(m.SpaceID, m.Cwd) {
		return refuse(contract.JobStartFolder)
	}
	if !runs(m.Command) || s.o.PC && strings.Contains(m.Command, "\n") { // cmd.exe takes one line
		return refuse(contract.JobStartCommand)
	}
	if cwd := s.spelled(space, m.Cwd); cwd != m.Cwd {
		as := *m
		as.Cwd = cwd
		m = &as
	}
	named, ok := s.named(ctx, m)
	if !ok {
		return refuse(contract.JobStartResults)
	}
	dir := filepath.Join(space, filepath.FromSlash(m.Cwd))
	same, full, err := s.others(ctx, m, dir)
	switch {
	case err != nil:
		s.o.Logger.Warn("a start was not taken: the jobs here cannot be read", "job", m.JobID, "err", err)
		return contract.JobStartResult{}, contract.NewError(contract.CodeUnavailable, "the jobs here cannot be read")
	case same.JobID != "":
		same.State, same.Why = contract.JobStartRefused, contract.JobStartSame
		return s.refuse(m, by, same)
	case full:
		return refuse(contract.JobStartFull)
	}

	now := s.now().UnixMilli()
	n := note{V: 1, JobID: m.JobID, SpaceID: m.SpaceID, Cwd: m.Cwd, Dir: dir, Command: m.Command, Seq: m.Seq, Keeps: !m.Live, TakesOlder: m.OlderFiles, WithoutEnv: m.WithoutEnv,
		From: m.From, By: by.id, List: by.list, ValidUntil: by.until, Stays: m.Stays, AskedAt: now, MovedAt: now, BootID: s.o.BootID, State: waits, Results: named}
	n.Name = nameOf(s.masked(dir, m.Command))
	if s.o.Server && m.Git != nil && m.Git.Valid() {
		n.Git = m.Git
	}
	if err = s.write(n); err != nil { // nothing began, and what could not be noted is not refused for certain
		_ = os.Remove(s.path(n.JobID))
		s.o.Logger.Warn("a start was not taken: its note cannot be written", "job", m.JobID, "err", err)
		return contract.JobStartResult{}, contract.NewError(contract.CodeUnavailable, "the start cannot be noted")
	}
	s.at(n.JobID, "noted")

	s.mu.Lock()
	if s.stopping { // told while the note was written: it becomes that of a refusal
		s.mu.Unlock()
		return refuse(contract.JobStartStopping)
	}
	defer s.mu.Unlock()
	j := &one{note: n, says: map[string]said{}, disk: waits, over: closed}
	s.all[n.JobID] = j
	a := s.answer(j)
	s.goOn(j)
	s.changed()
	return a, nil
}

// named are the results that a start names, with the letters that this disk has for the project. false: one of them is none here
// (jobs.md §13.12). When the file sync is too busy to look, that is no reason: it looks again before anything goes.
func (s *Starts) named(ctx context.Context, m *contract.JobStartMsg) (paths []string, ok bool) {
	if len(m.Results) == 0 {
		return nil, true
	}
	project := s.project(m.SpaceID, m.Cwd)
	files, checks := s.o.Sync.(contract.SyncerResults)
	ctx, cancel := context.WithTimeout(ctx, contract.RunAskMs/4*time.Millisecond)
	defer cancel()
	for _, p := range m.Results {
		p, dir := strings.CutSuffix(p, "/")
		if n := len(project); s.o.PC && len(p) > n && strings.EqualFold(p[:n], project) {
			p = project + p[n:]
		}
		if path.Clean(p) != p || !filepath.IsLocal(filepath.FromSlash(p)) || p == project || project != "" && !isBelow(p, project) {
			return nil, false
		}
		if checks {
			why, err := files.CheckResult(ctx, m.SpaceID, project, p, dir)
			if why != "" {
				s.o.Logger.Info("a start was refused: it names what is no result here", "job", m.JobID, "why", string(why))
				return nil, false
			}
			if err != nil {
				s.o.Logger.Debug("the results of a start were not looked at yet", "job", m.JobID, "err", err)
			}
		}
		paths = append(paths, p)
	}
	return paths, true
}

// answer is what a note says to its own id. The caller holds mu.
func (s *Starts) answer(j *one) contract.JobStartResult {
	r := contract.JobStartResult{JobID: j.JobID, Notes: s.notes(j), Results: len(j.Results) > 0}
	switch j.State {
	case ended:
		return contract.JobStartResult{State: contract.JobStartRefused, Why: contract.JobStartOver, JobID: j.JobID}
	case refused:
		return contract.JobStartResult{State: contract.JobStartRefused, Why: contract.JobStartWhy(j.Why), JobID: cmp.Or(j.Same, j.JobID)}
	case started:
		at := j.StartedAt
		r.State, r.StartedAt = contract.JobStartRuns, &at
	default:
		at := j.AskedAt
		r.State, r.StartedAt, r.Waits, r.CanClose = contract.JobStartWaits, &at, j.waitsFor(), j.canClose()
	}
	return r
}

// others looks for the same command in the same folder, and whether too many starts wait. same has the id of that one, and what
// it waits for.
func (s *Starts) others(ctx context.Context, m *contract.JobStartMsg, dir string) (same contract.JobStartResult, full bool, err error) {
	s.mu.Lock()
	waiting := 0
	for _, j := range s.sorted() {
		if j.State != waits && j.State != launching {
			continue
		}
		waiting++
		if j.SpaceID == m.SpaceID && j.Cwd == m.Cwd && j.Command == m.Command {
			same = contract.JobStartResult{JobID: j.JobID, Waits: j.waitsFor()}
			s.mu.Unlock()
			return same, false, nil
		}
	}
	s.mu.Unlock()
	// What began before this look has its folder: no start can come in meanwhile, and none that waited was the same.
	ctx, cancel := context.WithTimeout(ctx, contract.RunAskMs/2*time.Millisecond)
	defer cancel()
	list, err := s.o.Store.List(ctx)
	if err != nil {
		return same, false, err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		real = dir
	}
	for _, l := range list {
		if l.State == contract.JobRunning && (l.Cwd == dir || l.Cwd == real) && sameCommand(l.Command, m.Command) {
			return contract.JobStartResult{JobID: l.JobID}, false, nil
		}
	}
	return same, waiting >= contract.RunsWaitingMax, nil
}

// sameCommand compares a command with one of the store's list, which cuts a long one.
func sameCommand(listed, command string) bool {
	if len(command) > contract.JobToolChars {
		command = strings.ToValidUTF8(command[:contract.JobToolChars], "")
	}
	return listed == command
}

// runs reports whether a command is one that may start (jobs.md §13.2).
func runs(command string) bool {
	return strings.TrimSpace(command) != "" && utf8.ValidString(command) && utf8.RuneCountInString(command) <= contract.RunCommandMaxChars &&
		!strings.ContainsFunc(command, func(r rune) bool { return r < ' ' && r != '\t' && r != '\n' || r >= 0x7f && r < 0xa0 })
}

func (s *Starts) space(id string) (path string, ok bool) {
	for _, l := range s.o.Spaces() {
		if l.SpaceID == id {
			return l.Path, true
		}
	}
	return "", false
}

// outside reports whether a folder is kept on one computer: no start works there, and no request names it.
func (s *Starts) outside(spaceID, cwd string) bool {
	return slices.ContainsFunc(s.o.Spaces(), func(l contract.LocalSpace) bool { return l.SpaceID == spaceID && l.Outside(cwd) })
}

// folderIn reports whether the folder cwd of a space is there. An error: it is no folder, or a link leads out of the space.
func folderIn(space, cwd string) (there bool, err error) {
	if !filepath.IsLocal(cmp.Or(filepath.FromSlash(cwd), ".")) {
		return false, fs.ErrInvalid
	}
	root, err := os.OpenRoot(space)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer root.Close()
	st, err := root.Stat(cmp.Or(filepath.FromSlash(cwd), "."))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case !st.IsDir():
		return false, fs.ErrInvalid
	}
	return true, nil
}

// spelled is a folder of a space with the letters that the disk has for it. Windows finds it by others too, and whoever
// compares paths does not.
func (s *Starts) spelled(space, cwd string) string {
	if !s.o.PC || cwd == "" {
		return cwd
	}
	root, err := filepath.EvalSymlinks(space)
	if err != nil {
		return cwd
	}
	folder, err := filepath.EvalSymlinks(filepath.Join(space, filepath.FromSlash(cwd)))
	if err != nil {
		return cwd
	}
	rel, err := filepath.Rel(root, folder)
	if err != nil || !filepath.IsLocal(rel) {
		return cwd
	}
	if rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// Waiting reports how many starts wait here.
func (s *Starts) Waiting() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.all {
		if j.State == waits || j.State == launching {
			n++
		}
	}
	return n
}

// Folders are the folders of the starts that wait and of the jobs that they made and that run.
func (s *Starts) Folders() []contract.DataProject {
	s.mu.Lock()
	var in []contract.DataProject
	for _, j := range s.sorted() {
		if j.EndedAt == 0 {
			in = append(in, contract.DataProject{SpaceID: j.SpaceID, Root: j.Cwd})
		}
	}
	s.mu.Unlock()
	for i := range in {
		in[i].Root = s.project(in[i].SpaceID, in[i].Root)
	}
	slices.SortFunc(in, func(a, b contract.DataProject) int {
		return cmp.Or(strings.Compare(a.SpaceID, b.SpaceID), strings.Compare(a.Root, b.Root))
	})
	return slices.Compact(in)
}

// project is the folder of the project of a folder, as far as it is here.
func (s *Starts) project(spaceID, cwd string) string {
	path, ok := s.space(spaceID)
	if !ok {
		return cwd
	}
	cwd = s.spelled(path, cwd)
	root, err := os.OpenRoot(path)
	if err != nil {
		return cwd
	}
	defer root.Close()
	p, err := envfile.ProjectRoot(root, cwd)
	if err != nil {
		return cwd
	}
	return p
}

func (s *Starts) List() []contract.JobRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []contract.JobRef
	for _, j := range s.sorted() {
		r := contract.JobRef{JobID: j.JobID, SpaceID: j.SpaceID, Cwd: j.Cwd, StartedAt: j.AskedAt, Name: j.Name, Notes: s.notes(j), Results: j.results()}
		from, at := j.From, j.EndedAt
		r.From = &from
		switch {
		case j.State == waits, j.State == launching:
			r.Waits, r.CanClose = j.waitsFor(), j.canClose()
		case j.State == ended:
			r.EndedAt, r.Failed, r.NotStarted, r.OlderFiles, r.StoppedBy, r.Results = &at, true, j.Why, j.Older, j.StoppedBy, nil
		case j.Gone, j.Lost && s.folderGone(j.JobID): // the store has a lost one for as long as its folder is there
			r.StartedAt, r.EndedAt, r.Lost, r.Behind = j.StartedAt, &at, true, j.Behind
		default:
			continue
		}
		list = append(list, r)
	}
	return list
}

// folderGone reports whether the folder of a job is not there now.
func (s *Starts) folderGone(id string) bool {
	_, err := os.Lstat(filepath.Join(s.o.Dir, id))
	return errors.Is(err, fs.ErrNotExist)
}

func (s *Starts) Of(id string) (contract.JobStart, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.all[id]
	if j == nil || j.State != started && j.State != launching {
		return contract.JobStart{}, false
	}
	return contract.JobStart{From: j.From, Notes: s.notes(j), EndSeq: j.EndSeq, Databases: j.Databases, Results: j.results(), Behind: j.Behind}, true
}

// notes are the JobNotes of a start, in their order. The caller holds mu.
func (s *Starts) notes(j *one) []string {
	if j.State == ended {
		return nil
	}
	var all, out []string
	if s.o.Place.Notes != nil && j.EndedAt == 0 {
		all = slices.Clone(s.o.Place.Notes())
	}
	for _, of := range j.Notes {
		all = append(all, of...)
	}
	if j.waiting && j.keepsNow() {
		all = append(all, noteChanges)
	}
	for _, n := range contract.JobNotes {
		if slices.Contains(all, n) {
			out = append(out, n)
		}
	}
	return out
}

func (s *Starts) Said(ctx context.Context, id string, wait time.Duration) (string, bool) {
	t := s.o.Clock.NewTimer(wait)
	defer t.Stop()
	first, begun := "", false
	for over := wait <= 0; ; {
		s.mu.Lock()
		news, j := s.news, s.all[id]
		if j == nil || j.State == started || j.State == refused {
			s.mu.Unlock()
			return "", false
		}
		text, isOver := j.Text, j.State == ended
		if !isOver {
			text = j.text()
		}
		s.mu.Unlock()
		if !begun {
			first, begun = text, true
		}
		if over || isOver || text != first {
			return text, true
		}
		select {
		case <-news:
		case <-t.C():
			over = true
		case <-ctx.Done():
			over = true
		}
	}
}

func (s *Starts) Cancel(ctx context.Context, id string, by contract.JobStopper) (bool, error) {
	s.mu.Lock()
	j := s.all[id]
	s.mu.Unlock()
	if j == nil {
		return false, nil
	}
	for { // one that is being started becomes a job or none, or it waits again since the disk is full
		s.end(j, waits, &Ended{Why: target, Text: "It was stopped before it began."}, by)
		s.mu.Lock()
		state, disk, news, over := j.State, j.disk, s.news, j.over
		s.mu.Unlock()
		switch {
		case state == started, state == refused:
			return false, nil
		case state == ended && disk == waits && s.save(j) != nil && !s.gone(j): // the next process would begin it
			return false, contract.NewError(contract.CodeUnavailable, "the disk does not take the stop, so the command could begin after a restart")
		case state == ended:
			return true, nil
		case state == waits:
			continue
		}
		select {
		case <-news:
		case <-over:
			return false, contract.NewError(contract.CodeUnavailable, "nobody knows yet whether the command began")
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

// end ends a start that is still in the state from, and reports whether it was.
func (s *Starts) end(j *one, from string, e *Ended, by contract.JobStopper) bool {
	text := s.masked(j.Dir, e.Text)
	s.mu.Lock()
	if j.State != from {
		s.mu.Unlock()
		return false
	}
	j.State, j.EndedAt, j.Why, j.Text, j.Older, j.StoppedBy = ended, s.now().UnixMilli(), e.Why, text, e.Older, by
	j.Command, j.Git, j.Stays, j.Notes, j.StartedAt = "", nil, nil, nil, 0
	if j.stop != nil {
		j.stop(e)
	}
	s.mu.Unlock()
	s.o.Logger.Info("a start ended without a command", "job", j.JobID, "why", e.Why)
	s.at(j.JobID, "ended")
	s.keep(j)
	s.mu.Lock()
	s.changed()
	s.mu.Unlock()
	s.look() // one of which nobody knows whether it began can still begin
	return true
}

// save writes the note as it is now. When the disk does not take the end of a start that waits, its note is emptied: that needs
// no room, the next process does not begin the command, and it still knows that the id was used.
func (s *Starts) save(j *one) error {
	j.file.Lock()
	defer j.file.Unlock()
	s.mu.Lock()
	n, disk := j.note, j.disk
	s.mu.Unlock()
	err := s.write(n)
	if err == nil {
		disk = n.State
	} else if n.State == ended && disk == waits && s.empty(n.JobID) {
		disk = ""
	}
	s.mu.Lock()
	j.disk = disk
	s.mu.Unlock()
	if err != nil {
		s.o.Logger.Warn("the note of a start cannot be written", "job", j.JobID, "err", err)
		return err
	}
	s.at(j.JobID, "noted")
	return nil
}

// gone reports whether the disk has nothing any more with which a start could begin.
func (s *Starts) gone(j *one) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return j.disk == ""
}

// keep is save, again and again until the disk takes it: this process knows it in any case.
func (s *Starts) keep(j *one) {
	if s.save(j) == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx := s.run; ctx != nil {
		s.work.Go(func() {
			for pause := lookEvery; s.wait(ctx, pause) && s.save(j) != nil; pause = min(2*pause, pauseMax) {
			}
		})
	}
}

// changed says that something of a start is another one. The caller holds mu.
func (s *Starts) changed() {
	close(s.news)
	s.news = make(chan struct{})
	if s.o.Changed != nil {
		go s.o.Changed() // it can ask List at once
	}
}

// sorted are the starts, the oldest first. The caller holds mu.
func (s *Starts) sorted() []*one {
	all := make([]*one, 0, len(s.all))
	for _, j := range s.all {
		all = append(all, j)
	}
	slices.SortFunc(all, func(a, b *one) int {
		return cmp.Or(cmp.Compare(a.AskedAt, b.AskedAt), strings.Compare(a.JobID, b.JobID))
	})
	return all
}

// now is the time of the wall: the other clock of a Mac stands still while it sleeps.
func (s *Starts) now() time.Time { return s.o.Clock.Now().Round(0) }

func (s *Starts) at(id, step string) {
	if s.o.At != nil {
		s.o.At(id, step)
	}
}

// wait waits for d and reports whether ctx goes on.
func (s *Starts) wait(ctx context.Context, d time.Duration) bool {
	t := s.o.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// masked is a text without the secrets of the project of a folder.
func (s *Starts) masked(dir, text string) string {
	if text == "" {
		return ""
	}
	return s.masks().Mask(contract.Job{JobRecord: contract.JobRecord{Cwd: dir}}, text)
}

// masks is the store that knows what is secret in a folder.
func (s *Starts) masks() *store.Store {
	var spaces []string
	for _, l := range s.o.Spaces() {
		spaces = append(spaces, l.Path)
	}
	return store.New(s.o.Dir, store.Options{Spaces: spaces})
}
