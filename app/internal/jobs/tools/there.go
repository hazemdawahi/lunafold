package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
)

// Source is what the four tools of a computer do (jobs.md §14). An error is an answer that says no, in words for the person.
type Source interface {
	Machines(ctx context.Context) (string, error)
	// Run starts a command on another machine. say hears each new state before the answer.
	Run(ctx context.Context, a RunAsk, say func(string)) (string, error)
	Jobs(ctx context.Context, a JobsAsk) (string, error)
	Stop(ctx context.Context, id string) (string, error)
}

// RunAsk is the input of run.
type RunAsk struct {
	Machine, Command string
	// Words, in the place of Command, are what a person typed behind --: they are quoted for the system of the machine.
	Words      []string
	Folder     string // absolute
	WithoutEnv bool
	Live       bool // the command has to see each change of its project while it runs
	OlderFiles bool // it may start with older files, while newer ones wait there for another command
	// Results are files and folders that come back although git ignores them, seen from Folder.
	Results []string
	Agent   string // the name that the agent gave, "" when a person typed the command
}

// JobsAsk is the input of jobs.
type JobsAsk struct {
	ID     string
	Wait   bool
	Folder string // of the project of which the jobs are asked for; "": all projects
	From   *int64 // the byte of the output from which on it is asked for; nil: its end, or with Wait what is new
}

// thereTool is the tool of that name, nil without one. The jobs tool shows those of the folder in which the server runs, and of
// the folders in which it started one.
func (s *server) thereTool(name string, a arguments, token json.RawMessage) func(context.Context) (result, error) {
	text := func(t string, err error) (result, error) { return result{text: t}, err }
	switch name {
	case "machines":
		return func(ctx context.Context) (result, error) { return text(s.There.Machines(ctx)) }
	case "run":
		s.mu.Lock()
		agent := s.client
		s.mu.Unlock()
		n := 0
		var say func(string)
		if len(token) > 0 {
			say = func(state string) {
				n++
				s.send(message{Method: "notifications/progress", Params: must(map[string]any{"progressToken": token, "progress": n, "message": state})})
			}
		}
		return func(ctx context.Context) (result, error) {
			return text(s.There.Run(ctx, RunAsk{Machine: a.Machine, Command: a.Command, Folder: a.Folder, WithoutEnv: a.WithoutEnv, Live: a.Live, OlderFiles: a.OlderFiles, Results: a.Results, Agent: agent}, say))
		}
	case "jobs":
		return func(ctx context.Context) (result, error) {
			folder, _ := os.Getwd()
			return text(s.There.Jobs(ctx, JobsAsk{ID: a.ID, Wait: a.Wait, Folder: folder, From: a.From}))
		}
	case "stop_job":
		return func(ctx context.Context) (result, error) { return text(s.There.Stop(ctx, a.ID)) }
	}
	return nil
}

func must(v any) json.RawMessage {
	b, _ := contract.Marshal(v) // of texts, numbers and what the client sent as JSON
	return b
}

// Hub is what the tools ask the router (routerapi.Client).
type Hub interface {
	StartJob(ctx context.Context, deviceID, jobID string, r contract.JobStartRequest) (contract.JobStartResult, error)
	Jobs(ctx context.Context) ([]contract.JobView, error)
	// JobOutput asks for one part: the last Max bytes, or with From what stands from that byte on.
	JobOutput(ctx context.Context, deviceID, jobID string, part contract.JobRead, wait time.Duration) (contract.JobOutputResponse, error)
	StopJob(ctx context.Context, deviceID, jobID string) (contract.JobView, error)
	DataMissing(ctx context.Context, spaceID, cwd, on string) (contract.DataMissing, error)
	// Ordered tells of a start that another program sent: until then a machine that does not know it can still take it.
	Ordered(jobID string, until int64)
}

// Folder is a folder of a linked folder of this computer.
type Folder struct {
	Dir     string // absolute, its links resolved
	SpaceID string
	Cwd     string // its space path
	Project string // the space path of its project: the closest folder with a .git around it, else itself
	Name    string // of the project's folder
}

// root is the project as `lunafold values allow` takes it.
func (f Folder) root() string { return cmp.Or(f.Project, ".") }

// Here is what the tools ask this computer. An error can be a Trouble.
type Here interface {
	// Machines are the owner's devices, in the order in which they are shown.
	Machines(ctx context.Context) ([]Machine, error)
	// Folder finds an absolute folder in the linked ones.
	Folder(dir string) (Folder, error)
	// Place is the same for a folder of a space that need not be here.
	Place(spaceID, cwd string) Folder
	Flush(ctx context.Context, r contract.FlushRequest) (contract.FlushResponse, error)
	// Applied is what has arrived here of a folder.
	Applied(ctx context.Context, spaceID, folder string) (contract.AppliedResponse, error)
	// Results says whether results can come, or whether they are here (config.md §3).
	Results(ctx context.Context, r contract.SyncResultsRequest) (contract.SyncResultsResponse, error)
	// Git is the author that git uses in dir, nil when it does not say it whole.
	Git(ctx context.Context, dir string) *contract.GitAuthor
	// Packages names the tools of the project's packages, such as uv; "" when nobody knows.
	Packages(ctx context.Context, f Folder) string
	// Sending tells every program of this computer that a start needs it, until done is called, once or more, or this process ends.
	// It returns at once. An error: nobody could be told, so nothing may begin.
	Sending(s Sending) (done func(), err error)
	// SendingNow are the starts of all programs of this computer that need it now, those of this one too.
	SendingNow() []Sending
}

// Sending is a start that a program of this computer has on its way to a machine, which does not have it whole yet.
type Sending struct {
	JobID, DeviceID, Machine string
	Name                     string // the command's short name, never the command
	SpaceID                  string
	Since                    int64
}

// ThereOptions are what the tools of a computer work with.
type ThereOptions struct {
	Hub      Hub
	Here     Here
	StateDir string // ~/.lunafold/state: whoever cannot write there runs in a sandbox
	// Settle is how long a big file stands still before it goes; 0: contract.DataSettleMs.
	Settle time.Duration
	// BigFiles: the separate way for very large files is awake (config.md §3). Else the hub is not asked for any.
	BigFiles bool
	// Awake is how long this computer has been awake, from any moment on (Awake).
	Awake func() time.Duration
	// Patient: a person in a terminal. Run waits as long as it takes, and the words are his.
	Patient bool
	// Sleeping are the features that this version does not have (launch.md): the words offer none of them.
	Sleeping contract.Sleeping
	// Removed reports whether the signed list had a machine that was taken off; nil: nobody knows.
	Removed func() bool
	// NoIcon: Lunafold's icon is not on this computer now, so the words name only the command (trust.md §12).
	NoIcon bool
}

// There starts commands on the owner's other machines, and tells of them.
type There struct {
	ThereOptions
	Ended string // the job of a patient Run whose command was over when Run came back

	ctx  context.Context
	stop context.CancelFunc
	work sync.WaitGroup

	mu   sync.Mutex
	mine []*start // the starts of this process, the oldest first
	all  []Machine
	seen map[string]Machine // of every list so far: a machine that was removed still has a name
	home map[string]ends    // by job, the words for results that were proved to be here: they stay
	none map[string]int64   // by job, the commit at which the hub first counted no big result of it any more

	given map[string]given // by job, how much of its output was given out (follow.go)
}

var _ Source = (*There)(nil)

// NewThere works until Close or the end of ctx: a start that has not gone out by then never does.
func NewThere(ctx context.Context, o ThereOptions) *There {
	if o.Settle == 0 {
		o.Settle = contract.DataSettleMs * time.Millisecond
	}
	if o.Awake == nil {
		born := time.Now()
		o.Awake = func() time.Duration { return time.Since(born) }
	}
	t := &There{ThereOptions: o, seen: map[string]Machine{}, home: map[string]ends{}, none: map[string]int64{}, given: map[string]given{}}
	t.ctx, t.stop = context.WithCancel(ctx)
	return t
}

func (t *There) Close() {
	t.mu.Lock() // no start begins behind it
	t.stop()
	t.mu.Unlock()
	t.work.Wait()
	for _, s := range t.starts() {
		s.done()
	}
}

// start is a start of this process.
type start struct {
	ask    RunAsk
	folder Folder
	names  []string             // of the results, as whoever named them reads them; those of ask are space paths
	stop   context.CancelFunc   // ends what is done before the PUT
	done   func()               // of Sending
	known  func()               // takes the note of noteAsked away
	until  int64                // of a start of askedBefore: no machine takes it after that
	began  time.Duration        // when it was asked for, by the clock that stands still while this computer sleeps (Awake)
	stays  []contract.HomeFiles // for the target

	mu   sync.Mutex
	v    view
	once []string // sentences that the answer says beside the state
	// asked is began by the clock on the wall, which goes on while this computer sleeps.
	asked int64
	// first is the first PUT by the clock on the wall, zero before it: from then on the start cannot be taken back. sent: no more
	// of them goes out, the last one at last.
	first time.Time
	sent  bool
	last  time.Time
	soon  bool          // done is called in a moment
	news  chan struct{} // closed at the next change
}

func (s *start) look() (view, []string, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.v, slices.Clone(s.once), s.news
}

// now is look with the start's machine as the last list has it.
func (t *There) now(s *start) (view, []string, <-chan struct{}) {
	v, once, news := s.look()
	return v.on(t.machine(v.machine.ID)), once, news
}

func (s *start) change(fn func(*view)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.v)
	s.changed()
}

// changed is called behind each change, with s.mu held.
func (s *start) changed() {
	close(s.news)
	s.news = make(chan struct{})
	switch {
	case s.v.free():
		s.done()
		s.known()
	case s.v.phase == waits && !s.soon: // from then on the hub's list has it, for the other programs of this computer too
		s.soon = true
		time.AfterFunc(2*contract.JobProgressMs*time.Millisecond, func() { s.done(); s.known() })
	}
}

// mention adds a sentence that the answer says beside the state.
func (s *start) mention(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.once, text) {
		s.once = append(s.once, text)
	}
}

// refuse ends the start: it is certain that nothing runs.
func (s *start) refuse(why string) { s.change(func(v *view) { v.phase, v.text = refused, why }) }

// takeBack ends a start that has not gone out, and reports whether it did.
func (s *start) takeBack(why string) bool {
	s.mu.Lock()
	gone := !s.first.IsZero() || s.v.phase != sending
	if !gone {
		s.v.phase, s.v.text = refused, why
		s.changed()
	}
	s.mu.Unlock()
	if !gone {
		s.stop()
	}
	return !gone
}

func (t *There) Run(ctx context.Context, a RunAsk, say func(string)) (string, error) {
	end := time.Now().Add(contract.RunAnswerMs * time.Millisecond)
	s, own, err := t.begin(ctx, a, end)
	if ctx.Err() != nil && s == nil {
		return "Nothing was started.", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	if own { // an earlier call said that this start is on its way, and only that one can take it back
		defer context.AfterFunc(ctx, func() { s.takeBack(cancelled) })()
	}

	key, before, named, notes := "", 0, false, ""
	var changed time.Time             // the first change that was not said yet
	mentions := func(once []string) { // the sentences beside the states, for a person each once
		for ; t.Patient && say != nil && before < len(once); before++ {
			say(once[before])
		}
	}
	// tell says each new state, but not to an agent that the target is being asked: that is over in a moment. What a person in a terminal
	// reads stood for hold, or came within it, so a quick command shows its end alone. Only that nobody has to stay any more is said at once.
	// tell returns how long until there is something to say, 0 for nothing.
	tell := func(hold time.Duration) time.Duration {
		v, once, _ := t.now(s)
		v.quiet()
		if t.Patient && v.phase == asking { // as long as nobody answers, this window is needed
			v.phase = sending
		}
		now := fmt.Sprint(v.phase, v.machine.State, v.waits, v.canClose, v.text, v.notes)
		if say == nil || v.phase == asking || now == key {
			changed = time.Time{}
			return 0
		}
		if t.Patient && !named && v.phase == waits && v.canClose {
			mentions(once)
			say(v.has())
			named, changed = true, time.Time{}
		}
		if changed.IsZero() {
			changed = time.Now()
		}
		if left := hold - time.Since(changed); left > 0 {
			return left
		}
		key, changed = now, time.Time{}
		mentions(once)
		if v.named, v.nameIt = named, t.Patient && !named && v.phase == ended; t.Patient && fmt.Sprint(v.notes) == notes { // he read them above
			v.notes = nil
		} else {
			notes = fmt.Sprint(v.notes)
		}
		text := t.words(ctx, v, nil)
		named = t.Patient && (named || strings.Contains(text, v.id))
		say(text)
		return 0
	}
	// The last words need the hub's list, so the waiting ends a little earlier than the answer.
	wait, stop := context.WithDeadline(ctx, end.Add(-lidMs*time.Millisecond))
	hold := time.Duration(0)
	if t.Patient {
		wait, stop = context.WithCancel(ctx)
		hold = contract.RunSayMs * time.Millisecond
	}
	defer stop()
	const look = contract.RunFirstLookMs * time.Millisecond
	failed := 0                             // questions, one after the other
	ask := func(most, soon time.Duration) { // a question that hangs holds back no line that is due soon
		done := make(chan int, 1)
		go func(failed int) { done <- t.ask(wait, s, most, failed) }(failed)
		for {
			var late <-chan time.Time
			if soon > 0 {
				late = time.After(soon + contract.JobScanMs*time.Millisecond)
			}
			select {
			case failed = <-done:
				return
			case <-late:
				soon = tell(hold)
			}
		}
	}
	for began := (time.Time{}); wait.Err() == nil; {
		v, _, news := t.now(s)
		if v.phase == runs && began.IsZero() {
			began = time.Now()
		}
		if v.final() || v.phase == runs && time.Since(began) >= look {
			break
		}
		soon := tell(hold)
		switch {
		case v.phase == waits && (soon == 0 || failed == 0):
			ask(cmp.Or(soon, look), soon)
		case v.phase == runs && (soon == 0 || failed == 0):
			ask(min(cmp.Or(soon, look), look-time.Since(began)), soon)
		default:
			var stood <-chan time.Time
			if soon > 0 {
				stood = time.After(soon)
			}
			select {
			case <-news:
			case <-stood:
			case <-wait.Done():
			}
		}
	}
	if ctx.Err() != nil {
		text := t.left(s)
		if v, once, _ := t.now(s); v.phase != refused {
			mentions(once) // what no line said yet
		}
		return text, ctx.Err()
	}
	last, stopLast := context.WithDeadline(ctx, end)
	if t.Patient {
		last, stopLast = context.WithCancel(ctx)
	}
	defer stopLast()
	v, once, _ := t.now(s)
	if v.phase == refused || v.phase == never {
		t.forget(s)  // this answer tells it
		if v.heard { // it ended before its command: that something stays here can be why
			mentions(once)
		}
		return "", refusal(v.state())
	}
	v.heads = t.first(last, v)
	if t.Patient {
		if v.phase == ended {
			t.Ended = v.id
		}
		tell(0) // and nothing twice
		if first := v.before(); first != "" && say != nil {
			say(first)
		}
		switch {
		case v.phase == unknown || v.phase == gone:
			return "", ErrUnsure
		case v.phase == ended && how(v.job.JobRef) != "done":
			return "", ErrEnded
		}
		return "", nil
	}
	v.quiet()
	if v.phase == ended && v.out != nil {
		t.showed(v)
	}
	if v.phase != unknown && v.phase != gone {
		once = append([]string{s.folder.goes()}, once...)
	}
	return t.words(last, v, once), nil
}

// ErrUnsure ends a Run in a terminal when nobody knows whether the machine has the start: its last words said so.
var ErrUnsure = errors.New("nobody knows whether the command was started")

// ErrEnded ends a Run in a terminal when the command ended within the first look and is not done: `run ... && git push` pushes nothing.
var ErrEnded = errors.New("the command failed")

// quiet takes the output of a command that runs out of the words of run: jobs shows it.
func (v *view) quiet() {
	if v.phase == runs {
		v.out = nil
	}
}

const cancelled = "the call was ended before the command went out."

// left is what a person hears who waits no longer: the start goes on without him, once it went out.
func (t *There) left(s *start) string {
	if s.takeBack(cancelled) {
		t.forget(s)
		return "Nothing was started."
	}
	for wait := time.After(contract.RunAskMs * time.Millisecond); ; {
		v, _, news := t.now(s)
		switch v.phase {
		case asking:
			select {
			case <-news:
				continue
			case <-wait:
			}
		case waits:
			if v.waits == "env" { // it goes on only with his yes
				return line(v.state(), v.its(v.state()), v.machine.keepOn())
			}
			if v.canClose {
				return v.has() + " Look with " + v.machine.jobs() + "."
			}
			return v.has() + " " + v.machine.keepOn()
		case refused:
			if v.text == cancelled { // it was taken back in this moment
				t.forget(s)
				return "Nothing was started."
			}
		case runs:
			return v.state() + " " + goesOn
		}
		return v.state()
	}
}

// forget drops a start of which nothing is left to say.
func (t *There) forget(s *start) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.mine = slices.DeleteFunc(t.mine, func(o *start) bool { return o == s })
}

// lidMs is what the last words of an answer may take: the hub is asked what else needs this computer.
const lidMs = contract.RunAnswerMs / 9

// begin checks everything that needs no file to be sent (jobs.md §14.2) and sends the start on its way. The same command that
// is on its way already is that one: own is false then.
func (t *There) begin(ctx context.Context, a RunAsk, end time.Time) (_ *start, own bool, _ error) {
	no := func(why string) (*start, bool, error) { return nil, false, refusal(notStarted(why)) }
	if err := probe(t.StateDir); err != nil {
		return no(probed(err))
	}
	look, stop := context.WithDeadline(ctx, end.Add(-lidMs*time.Millisecond))
	defer stop()
	machines, err := t.machines(look)
	if err != nil {
		return no(trouble(err, Machine{}))
	}
	m, why := pick(machines, a.Machine, t.Patient)
	if why == "" {
		why = m.notThere()
	}
	if why != "" {
		return no(why)
	}
	folder, why := t.folder(a.Folder, m)
	if why != "" {
		return no(why)
	}
	folder.Name = nameOf(folder.Name)
	if m.pc() && strings.Contains(a.Command+strings.Join(a.Words, " "), "\n") {
		return no("on " + m.Name + " a command is one line. Join the parts with &&.")
	}
	if len(a.Words) > 0 {
		if a.Command, err = Quote(string(m.OS), a.Words); err != nil {
			return no("write the command for " + m.Name + " as one text in quotes.")
		}
	}
	if !utf8.ValidString(a.Command) || strings.TrimSpace(a.Command) == "" || utf8.RuneCountInString(a.Command) > contract.RunCommandMaxChars ||
		strings.ContainsFunc(a.Command, func(r rune) bool { return r < ' ' && r != '\t' && r != '\n' || r == 0x7f }) {
		return no(badCommand)
	}
	if agentstate.DetectSecret(a.Command) != "" {
		return no("the command holds a key or a password. It belongs in .env, where the command can read it.")
	}
	results, names, why := t.named(look, folder, a)
	if why != "" {
		return no(why)
	}
	a.Results = results

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil {
		return no(cancelled)
	}
	for _, s := range t.mine {
		if v, _, _ := s.look(); (v.phase == sending || v.phase == asking) && v.machine.ID == m.ID && s.folder.Dir == folder.Dir &&
			s.ask.Command == a.Command && s.ask.WithoutEnv == a.WithoutEnv && s.ask.Live == a.Live && s.ask.OlderFiles == a.OlderFiles && slices.Equal(s.ask.Results, a.Results) {
			s.mention("This is the command that you started a moment ago. What you changed since then can be missing in it.")
			return s, false, nil
		}
	}
	name := a.Command
	if m.pc() { // as the PC itself will name it
		name = strings.ReplaceAll(name, `\`, "/")
	}
	now := time.Now()
	s := &start{ask: a, folder: folder, names: names, began: t.Awake(), asked: now.UnixMilli(), news: make(chan struct{}),
		v: view{id: contract.NewID(contract.IDPrefixJob, now), name: NameOfCommand(name), project: folder.Name, root: folder.root(), machine: m, ours: true, live: a.Live, older: olderAgain(a, names, m)}}
	// From here on every program of this computer knows that it is needed, until the target has the start.
	s.done, err = t.Here.Sending(Sending{JobID: s.v.id, DeviceID: m.ID, Machine: m.Name, Name: shortName(name), SpaceID: folder.SpaceID, Since: s.asked})
	if err != nil {
		return no(probed(err))
	}
	id := s.v.id
	s.known = func() { t.forgetAsked(id) }
	before, cancel := context.WithCancel(t.ctx)
	s.stop = cancel
	t.mine = append(t.mine, s)
	t.work.Go(func() {
		defer cancel()
		t.send(before, s)
	})
	return s, true, nil
}

// folder is the folder of a start on m, or why nothing starts there: a project can be one that stays on this computer only.
func (t *There) folder(name string, m Machine) (_ Folder, why string) {
	f, err := t.Here.Folder(name)
	var words Trouble
	switch {
	case err == nil:
		return f, ""
	case errors.As(err, &words):
		return f, strings.ReplaceAll(string(words), "%T", m.Name)
	}
	return f, "this folder cannot be read."
}

// probe writes and removes a small file: a sandbox that writes only in the project does not let it.
func probe(dir string) error {
	f, err := os.CreateTemp(dir, "run-*")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

// pick finds a machine by its name, in any letters. A person can type the beginning of it when only one fits; an agent gives the
// whole name, since it read it. why says what else.
func pick(all []Machine, name string, typed bool) (_ Machine, why string) {
	name = strings.ToLower(strings.TrimSpace(name))
	var same, begin []Machine
	var names []string
	for _, m := range all {
		has := strings.ToLower(m.Name)
		m.Name = nameOf(m.Name)
		if !m.This {
			names = append(names, m.Name)
		}
		if has == name {
			same = append(same, m)
		}
		if typed && name != "" && strings.HasPrefix(has, name) {
			begin = append(begin, m)
		}
	}
	fit := same
	if len(fit) == 0 {
		fit = begin
	}
	switch {
	case len(fit) == 1:
		return fit[0], ""
	case len(fit) > 1:
		names = nil
		for _, m := range fit {
			names = append(names, m.Name)
		}
		return Machine{}, "more than one machine fits: " + and(names) + "."
	case len(names) == 0:
		return Machine{}, "you have no other machine yet. To connect a server: " + contract.SetupCommand("add user@server")
	}
	return Machine{}, "no machine has this name. There is " + and(names) + "."
}

// slept reports whether this computer slept for long since the start was asked for: nobody expects it to begin then.
func (t *There) slept(s *start) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Since(time.UnixMilli(s.asked))-(t.Awake()-s.began) > contract.RunDataFreshMaxMs*time.Millisecond
}

// send brings the files up and then asks the target. ctx ends only what comes before the PUT.
func (t *There) send(ctx context.Context, s *start) {
	seq, databases, why := t.files(ctx, s)
	if ctx.Err() != nil {
		s.takeBack(cancelled)
		return
	}
	v, _, _ := s.look()
	r := contract.JobStartRequest{SpaceID: s.folder.SpaceID, Cwd: s.folder.Cwd, Command: s.ask.Command, Seq: seq, Agent: s.ask.Agent, WithoutEnv: s.ask.WithoutEnv, Live: s.ask.Live,
		OlderFiles: s.ask.OlderFiles, Stays: s.stays, Databases: databases, Results: s.ask.Results}
	if why == "" && v.machine.Kind == contract.DeviceMachine {
		r.Git = t.Here.Git(ctx, s.folder.Dir)
	}
	if why == "" && t.slept(s) {
		why = "this computer slept while your files were on their way. Run it again."
	}
	if why != "" {
		s.refuse(why)
		return
	}
	if !s.goesOut(ctx) {
		s.takeBack(cancelled)
		return
	}
	t.noteAsked(s)
	t.put(ctx, s, v.machine, r)
}

// goesOut notes that the start goes to the hub now, unless somebody took it back.
func (s *start) goesOut(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.v.phase != sending || ctx.Err() != nil {
		return false
	}
	s.first, s.v.phase = time.Now().Round(0), asking
	s.changed()
	return true
}

// files returns once every file of the project is in the hub (jobs.md §14.3), with the commit that holds them and the big databases of
// which the hub keeps an older version, since a program here has them open; or why nothing can be started.
func (t *There) files(ctx context.Context, s *start) (seq int64, databases []string, why string) {
	ns, T := s.folder.SpaceID, s.v.machine.Name
	r := contract.FlushRequest{Namespace: &ns, Folder: &s.folder.Cwd, Data: t.BigFiles, For: s.v.machine.ID}
	fresh, often := time.Now(), contract.JobProgressMs*time.Millisecond
	for {
		got, err := t.Here.Flush(ctx, r)
		if err != nil {
			return 0, nil, trouble(err, Machine{})
		}
		refuse, beside := conflicts(got.Conflicts, got.ConflictsMore)
		if refuse != "" {
			return 0, nil, strings.TrimSpace(refuse + " " + beside)
		}
		if beside != "" {
			s.mention(beside)
		}
		if n := int64(len(got.SecretSettings)); n > 0 {
			var list []contract.FlushFile
			for _, p := range got.SecretSettings {
				list = append(list, contract.FlushFile{Path: p})
			}
			s.mention(files(list, n) + many(n, " holds a key, so it stays on this computer.", " hold keys, so they stay on this computer."))
		}
		if len(got.Values) > 0 && !s.ask.WithoutEnv {
			var names []string
			for _, p := range got.Values {
				names = append(names, nameOf(p))
			}
			return 0, nil, "the newest values of " + and(names) + " have not reached your hub. Run it again in a minute, or with " + s.v.machine.flag("without_env") + "."
		}
		p := cmp.Or(got.Pending, &contract.FlushPending{})
		// of are those of one kind. When all that are named are of it, the others count as such too.
		of := func(is func(contract.FlushFile) bool) ([]contract.FlushFile, int64) {
			list := slices.DeleteFunc(slices.Clone(p.Files), func(f contract.FlushFile) bool { return !is(f) })
			if len(list) == len(p.Files) {
				return list, p.Count
			}
			return list, int64(len(list))
		}
		never := func(f contract.FlushFile) bool { return f.Data && f.ChangedAt != nil && *f.ChangedAt == 0 }
		if list, n := of(func(f contract.FlushFile) bool { return !f.Data && f.Size == nil }); n > 0 {
			return 0, nil, notSent(list, n, T)
		}
		if list, n := of(func(f contract.FlushFile) bool { return never(f) && f.Input }); n > 0 {
			return 0, nil, files(list, n) + many(n, " does not go to your hub. This computer cannot read it, or its name does not sync.",
				" do not go to your hub. This computer cannot read them, or their names do not sync.")
		}
		if t.BigFiles && !got.Data {
			text := noDataHere
			if s.v.machine.Kind != contract.DeviceMachine { // what another computer made does come
				text = noDataFrom + "."
			}
			s.mention(text)
		}
		if list, n := of(func(f contract.FlushFile) bool { return never(f) && !f.Input }); n > 0 {
			s.mention(files(list, n) + many(n, " does not go up, so "+T+" does not have it.", " do not go up, so "+T+" does not have them."))
		}
		if list, n := of(func(f contract.FlushFile) bool { return !f.Data }); n > 0 { // they move, and each look goes through the whole folder
			s.change(func(v *view) {
				v.text = files(list, n) + many(n, " is", " are") + " still on " + many(n, "its", "their") + " way to your hub."
			})
			if !pause(ctx, often) {
				return 0, nil, cancelled
			}
			fresh, often = time.Now(), min(2*often, contract.RunRetryMaxMs*time.Millisecond)
			continue
		}
		// The last word, since a program can close its database while the others are waited for. And the project can stay on this
		// computer by now: the mark of a copy of a private one comes last (D-1179), and somebody can choose it meanwhile. Nothing is on
		// its way any more then, and nobody may hear of the command.
		ready := func() (int64, []string, string) {
			if _, why := t.folder(s.ask.Folder, s.v.machine); why != "" {
				return 0, nil, why
			}
			for _, text := range databasesHere(got.Databases, got.BigDatabases, s.folder.Project, T) {
				s.mention(text)
			}
			if n := len(got.ValuesGone); n > 0 {
				var names []string
				for _, p := range got.ValuesGone {
					names = append(names, nameOf(p))
				}
				s.mention(T + " still has " + and(names) + many(int64(n), ", which is gone here.", ", which are gone here."))
			}
			says, stays := s.goes(got, t.BigFiles)
			for _, text := range says {
				s.mention(text)
			}
			s.stays = stays
			return got.Applied[ns], got.BigDatabases, ""
		}
		young, n := of(func(f contract.FlushFile) bool { return f.Data && !never(f) })
		if n == 0 {
			return ready()
		}
		// The youngest of them says when the next look can find all of them still.
		left := contract.RunDataFreshMaxMs*time.Millisecond - time.Since(fresh)
		if left <= 0 {
			if i := slices.IndexFunc(young, func(f contract.FlushFile) bool { return f.Input }); i >= 0 {
				return 0, nil, nameOf(young[i].Path) + " is still being written. Run it again when it is finished."
			}
			s.mention(files(young, n) + many(n, " still changes here, so "+T+" has an older one.", " still change here, so "+T+" has older ones."))
			return ready()
		}
		youngest := int64(0)
		for _, f := range young {
			if f.ChangedAt != nil {
				youngest = max(youngest, *f.ChangedAt)
			}
		}
		s.change(func(v *view) {
			v.text = files(young, n) + " changed a moment ago. " + many(n, "It goes", "They go") + " in a few minutes."
		})
		again := time.Until(time.UnixMilli(youngest).Add(t.Settle))
		if !pause(ctx, min(max(again, t.Settle/12), left)) {
			return 0, nil, cancelled
		}
	}
}

func many(n int64, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

// pause waits for d; false when ctx ends before.
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// put asks the target, and after a lost answer again with the same id, for runSendMaxMs, in which a sleep of this computer counts.
// A target whose line closed a moment ago is asked again too, for wsCloseGraceMs (jobs.md §13.2).
// From the first lost answer on only the target's own word counts (jobs.md §13.2).
func (t *There) put(ctx context.Context, s *start, m Machine, r contract.JobStartRequest) {
	id, began := s.v.id, s.first
	over := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return time.Since(s.first) >= contract.RunSendMaxMs*time.Millisecond
	}
	gone := func() bool { return time.Since(began) >= contract.WsCloseGraceMs*time.Millisecond }
	lost := false
	for wait := contract.JobScanMs * time.Millisecond; ; wait = min(2*wait, contract.JobProgressMs*time.Millisecond) {
		one, stop := context.WithTimeout(t.ctx, 3*contract.RunAskMs*time.Millisecond/2)
		res, err := t.Hub.StartJob(one, m.ID, id, r)
		stop()
		s.mu.Lock()
		s.last = time.Now()
		s.mu.Unlock()
		if err == nil && (res.State == contract.JobStartWaits || res.State == contract.JobStartRuns || res.State == contract.JobStartRefused) {
			t.answered(s, m, res)
			break
		}
		var no signedNo
		if errors.As(err, &no) {
			s.refuse(strings.ReplaceAll(string(no), "%T", nameOf(m.Name)))
			break
		}
		if err != nil && !lost && certain(err) {
			if !offline(err) || gone() {
				s.refuse(trouble(err, m))
				break
			}
			// The list said that it is there: its line closed a moment ago, and mostly it is back in the next one. Nothing went out,
			// so until then the start can be taken back.
			s.change(func(v *view) { s.first, v.phase = time.Time{}, sending })
			if pause(ctx, wait) && !gone() && s.goesOut(ctx) {
				continue
			}
			s.takeBack(trouble(err, m)) // when nobody did yet
			break
		}
		var says hubSays
		if errors.As(err, &says) && says.reason != "" { // a later one without a reason takes back nothing
			s.mu.Lock()
			s.v.hub = says.reason
			s.mu.Unlock()
		}
		lost = true
		if over() || !pause(t.ctx, wait) || over() {
			s.change(func(v *view) { v.phase = unknown })
			break
		}
	}
	s.mu.Lock()
	s.sent = true
	unsure := s.v.phase == unknown
	s.mu.Unlock()
	// It may need this computer, and every program here says so. So the target is asked until it can say more.
	for wait := contract.JobProgressMs * time.Millisecond; unsure && pause(t.ctx, wait); wait = min(2*wait, contract.RunDataFreshMaxMs*time.Millisecond) {
		one, stop := context.WithTimeout(t.ctx, contract.RunAskMs*time.Millisecond)
		t.settle(one, s, nil)
		stop()
		v, _, _ := t.now(s)
		unsure = v.phase == unknown && v.text == ""
	}
}

// offline reports whether the router refused by itself because the target has no line now.
func offline(err error) bool {
	var e *contract.Error
	return errors.As(err, &e) && e.Code == contract.CodeMachineUnavailable && e.Details["reason"] == "offline"
}

// certain reports whether an error proves that the target was not asked: this computer or the router refused by itself.
func certain(err error) bool {
	var t Trouble
	var e *contract.Error
	var line *net.OpError
	switch {
	case errors.As(err, &t), errors.As(err, &line) && line.Op == "dial": // this computer could not even ask
		return true
	case !errors.As(err, &e):
		return false
	}
	if asked, says := e.Details["asked"].(bool); says || e.Code == contract.CodePlatformQuotaExceeded {
		return says && !asked
	}
	return e.Status >= 400 && e.Status < 500 || e.Code == contract.CodeNotSupported
}

// answered takes the target's own word.
func (t *There) answered(s *start, m Machine, res contract.JobStartResult) {
	at := int64(0)
	if res.StartedAt != nil {
		at = *res.StartedAt
	}
	if res.State != contract.JobStartRefused {
		s.come(m, res)
	}
	switch {
	case res.State == contract.JobStartRuns:
		s.change(func(v *view) { v.phase, v.startedAt, v.notes, v.heard = runs, at, res.Notes, true })
	case res.State == contract.JobStartWaits:
		s.change(func(v *view) {
			v.phase, v.startedAt, v.notes, v.waits, v.canClose, v.text, v.heard = waits, at, res.Notes, res.Waits, res.CanClose, "", true
		})
	case res.Why == contract.JobStartOver: // it has the start already, and only the job says what became of it
		ctx, stop := context.WithTimeout(t.ctx, contract.RunAskMs*time.Millisecond)
		defer stop()
		out, err := t.Hub.JobOutput(ctx, m.ID, s.v.id, theEnd, 0)
		s.change(func(v *view) {
			if v.phase, v.heard = unknown, true; err == nil {
				v.take(out)
			}
		})
	case res.Why == contract.JobStartSame && len(s.names) > 0:
		text, look, _ := strings.Cut(m.refusal(res, s.ask.Live), " Look: ") // a line that somebody copies stands at the end
		if text += " Of what git ignores only what that start named comes back."; look != "" {
			text += " Look: " + look
		}
		s.refuse(text)
	default:
		s.refuse(m.refusal(res, s.ask.Live))
	}
}

// take is what the target or the hub says of the job.
func (v *view) take(o contract.JobOutputResponse) {
	j := o.Job
	v.job, v.out, v.startedAt, v.notes, v.waits, v.canClose, v.text, v.heard = &j, &o, j.StartedAt, j.Notes, j.Waits, j.CanClose, "", true
	v.hub, v.until, v.forged = "", 0, false
	if first := heads(o); first != "" {
		v.heads = first
	}
	switch {
	case j.NotStarted == "unknown":
		v.phase, v.text = unknown, "Nobody knows whether "+v.name+" began on "+v.machine.Name+" ("+v.id+"): Lunafold was cut off there at that moment. Look there before you start it again."
	case j.NotStarted != "":
		v.phase, v.text = refused, "it ended on "+v.machine.Name+" before the command began."
		if said(o.Text) != "" {
			v.text = v.machine.says(o.Text)
		}
		if j.OlderFiles {
			v.ways = v.olderWays(o.Text)
		}
	case j.EndedAt != nil:
		v.phase = ended
	case j.Waits != "":
		v.phase, v.text = waits, o.Text
	default:
		v.phase = runs
	}
}

// last takes what the hub's list says of a job whose machine cannot be asked, unless more is known already.
func (v *view) last(j contract.JobView) {
	next := *v
	next.take(contract.JobOutputResponse{Job: j})
	if before, after := v.order(), next.order(); after > before || after == before && (next.canClose || !v.canClose) {
		*v = next
	}
}

// ask waits for news of a start that the target has, at most most. A question that fails changes nothing but what is known of the
// machine. After failed of them, one after the other, the next one comes later: it returns how many there are now.
func (t *There) ask(ctx context.Context, s *start, most time.Duration, failed int) int {
	v, _, _ := t.now(s)
	began := time.Now()
	most = max(most, time.Millisecond)
	one, stop := context.WithTimeout(ctx, most+contract.RunAskMs*time.Millisecond)
	defer stop()
	part := behind(v)
	out, err := t.Hub.JobOutput(one, v.machine.ID, v.id, part, most)
	if err == nil && out.Job.EndedAt != nil && part.From != nil { // the last words show the end of it
		if last, no := t.Hub.JobOutput(one, v.machine.ID, v.id, theEnd, 0); no == nil {
			out = last
		}
	}
	least := contract.JobScanMs * time.Millisecond // a command that prints all the time has news each moment
	if err == nil {
		failed = 0
		s.change(func(v *view) { v.take(out) })
		if v.machine.State != "online" { // it is back
			_, _ = t.machines(one)
		}
	} else {
		least = min(contract.JobProgressMs*time.Millisecond<<min(failed, 8), contract.RunRetryMaxMs*time.Millisecond)
		if v.phase == waits {
			most = least
		}
		again, stop := context.WithTimeout(ctx, contract.RunAskMs*time.Millisecond)
		defer stop()
		t.unanswered(again, s, err, failed > 0)
		failed++
	}
	if v, _, _ := t.now(s); !v.final() {
		pause(ctx, min(least, most)-time.Since(began))
	}
	return failed
}

// settle asks the target of a start that went out what it knows of it now. When it cannot be asked, the hub's list has what it said
// last. f, when there is one, gets the output.
func (t *There) settle(ctx context.Context, s *start, f *follower) {
	v, _, _ := s.look()
	var out contract.JobOutputResponse
	var err error
	if f != nil {
		out, err = f.ask(ctx, v.machine, 0)
	} else {
		out, err = t.Hub.JobOutput(ctx, v.machine.ID, v.id, theEnd, 0)
	}
	if err == nil {
		s.change(func(v *view) { v.take(out) })
		return
	}
	if t.unanswered(ctx, s, err, true) {
		return
	}
	if list, err := t.Hub.Jobs(ctx); err == nil {
		if i := slices.IndexFunc(list, func(j contract.JobView) bool { return j.JobID == v.id }); i >= 0 {
			s.change(func(v *view) { v.last(list[i]) })
		}
	}
}

// unanswered takes what the error of a question proves of a start that went out, and reports whether it was the target's own word.
// The hub says the same "not found" of a machine that was removed. again: a target that had the start said it before.
func (t *There) unanswered(ctx context.Context, s *start, err error, again bool) bool {
	v, _, _ := s.look()
	var later notYet
	if errors.As(err, &later) || errors.Is(err, signed.ErrNoAnswer) {
		s.change(func(v *view) { v.until, v.forged = later.until, later.until == 0 })
		return later.until > 0
	}
	if _, no := t.machines(ctx); no != nil {
		return false
	}
	m := t.machine(v.machine.ID)
	if m.State == removed {
		s.change(func(v *view) { *v = v.on(m) })
	}
	if !contract.IsCode(err, contract.CodeNotFound) || m.State != "online" {
		return false
	}
	s.mu.Lock()
	// A PUT whose line was cut can still be on its way for as long as the hub asks.
	over := s.sent && time.Since(s.last) >= contract.RunAskMs*time.Millisecond
	s.mu.Unlock()
	switch {
	case over && v.phase == unknown && !v.heard:
		s.change(func(v *view) { v.phase = never })
	case over && again && (v.phase == waits || v.phase == runs || v.phase == unknown):
		s.change(func(v *view) { v.phase = gone })
	}
	return true
}

// machines are the owner's machines, with names that may stand in an answer.
func (t *There) machines(ctx context.Context) ([]Machine, error) {
	all, err := t.Here.Machines(ctx)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range all {
		all[i].typed, all[i].noStart, all[i].noIcon = t.Patient, !t.Sleeping.Awake(contract.FeaturePower), t.NoIcon
		t.seen[all[i].ID] = all[i]
	}
	t.all = all
	return all, nil
}

// machine is one of the last list. What is not in it was removed.
func (t *There) machine(id string) Machine {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, known := t.seen[id]
	if !known {
		m = Machine{ID: id, Name: nameless, typed: t.Patient, noIcon: t.NoIcon}
	}
	if !slices.ContainsFunc(t.all, func(m Machine) bool { return m.ID == id }) {
		m.State = removed
	}
	m.Name = nameOf(m.Name)
	return m
}

func (t *There) self() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := slices.IndexFunc(t.all, func(m Machine) bool { return m.This }); i >= 0 {
		return t.all[i].ID
	}
	return ""
}

func (t *There) starts() []*start {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.mine)
}

func (t *There) find(id string) *start {
	for _, s := range t.starts() {
		if v, _, _ := s.look(); v.id == id {
			return s
		}
	}
	return nil
}

// first are the lines that the target puts in front of a command's output. When what v has of it begins behind them, they are read once.
func (t *There) first(ctx context.Context, v view) string {
	if v.heads == "" && v.out != nil && v.out.From > 0 && !v.follow.whole() { // whoever follows it reads each part, or is told what stands before it
		if o, err := t.Hub.JobOutput(ctx, v.machine.ID, v.id, contract.JobRead{From: new(int64), Max: contract.JobToolChars, Follow: true}, 0); err == nil {
			return heads(o)
		}
	}
	return v.heads
}

// before is what first found, when the output that is shown does not show it.
func (v view) before() string {
	if v.heads == "" || v.phase != runs && v.phase != ended || v.out != nil && v.out.From == 0 {
		return ""
	}
	return sentence(v.machine.says(v.heads))
}

// words are a start or a job in full: its state, what it means for this computer, the notes, and the output at the end.
func (t *There) words(ctx context.Context, v view, once []string) string {
	text, home := v.state(), true
	switch v.phase {
	case waits:
		text = line(text, v.away(), t.lid(ctx, v))
	case runs:
		if v.job != nil && far(v.job.JobRef) != "" {
			text += " So far: " + far(v.job.JobRef) + "."
		}
		gone, lid := v.away(), t.lid(ctx, v)
		if text = line(text, gone, lid); gone == "" {
			text = line(text, t.edits(ctx, v))
		}
		if !v.machine.typed {
			text = line(text, v.before())
		}
	case ended:
		if !v.machine.typed {
			text = line(text, v.before())
		}
		if how(v.job.JobRef) == "done" || v.job.Results != nil || v.job.Behind != nil {
			var ends string
			ends, home = t.results(ctx, *v.job, v.machine, nil)
			text = line(text, ends)
		}
	}
	if v.phase == sending && !v.machine.typed || v.phase == waits || !home || v.nameIt {
		text = line(text, v.its(text))
	}
	text = line(append([]string{text, t.notes(ctx, v), v.notShown()}, once...)...)
	if v.out != nil && (v.phase == ended || v.phase == runs || v.follow != nil && v.follow.gave) {
		text += output(*v.out, v.machine, v.follow)
	}
	if v.phase == ended && how(v.job.JobRef) == "failed" { // at once: only run tells an end with these words
		says := v.machine.forCmd()
		if v.out != nil && aboutCard.MatchString(v.out.Text) {
			says = line(says, v.machine.forCard())
		}
		if says != "" {
			text += "\n" + says
		}
	}
	return text
}

// notes are those of a start that goes on, and of one that failed what can be the reason. That it ran without the newest edits is
// said of every end: a test that is green with the code of before is worse than none.
func (t *There) notes(ctx context.Context, v view) string {
	if v.phase == ended && !v.job.Failed {
		v.notes = slices.DeleteFunc(slices.Clone(v.notes), func(n string) bool { return n != "changes" && n != "deletes" })
	}
	if len(v.notes) == 0 || v.final() && v.phase != ended {
		return ""
	}
	manager := ""
	if slices.Contains(v.notes, "packages") {
		if s := t.find(v.id); s != nil {
			manager = t.Here.Packages(ctx, s.folder)
		} else if v.job != nil {
			manager = t.Here.Packages(ctx, t.Here.Place(v.job.SpaceID, v.job.Cwd))
		}
	}
	return v.noteWords(manager)
}

// known is the hub's list, and the starts that programs of this computer send now. These are read first: what is in neither began
// later.
func (t *There) known(ctx context.Context) (now []Sending, list []contract.JobView, err error) {
	now = t.Here.SendingNow()
	list, err = t.Hub.Jobs(ctx)
	return now, list, err
}

// edits is view.edits. That an edit goes in at once is said only when no other command can keep the files of the project there: one that this
// process did not start may keep them, and nobody says so in doubt. Its machine is asked: one that was stopped a moment ago keeps nothing.
func (t *There) edits(ctx context.Context, v view) string {
	s := t.find(v.id)
	if !v.ours || !v.live || s == nil {
		return v.edits()
	}
	list, err := t.Hub.Jobs(ctx)
	if err != nil {
		return ""
	}
	mine, ended := map[string]bool{}, map[string]bool{}
	for _, j := range list {
		ended[j.JobID] = j.EndedAt != nil
	}
	for _, o := range t.starts() {
		w, _, _ := o.look()
		if mine[w.id] = true; w.phase == runs && !w.live && !ended[w.id] && w.machine.ID == v.machine.ID && o.folder.SpaceID == s.folder.SpaceID && around(o.folder.Project, s.folder.Project) {
			return ""
		}
	}
	list = slices.DeleteFunc(list, func(j contract.JobView) bool {
		return mine[j.JobID] || j.DeviceID != v.machine.ID || j.SpaceID != s.folder.SpaceID || j.From == nil || j.EndedAt != nil || j.Waits != "" ||
			!around(t.Here.Place(j.SpaceID, j.Cwd).Project, s.folder.Project)
	})
	t.newest(ctx, list)
	if slices.ContainsFunc(list, func(j contract.JobView) bool { return j.EndedAt == nil }) {
		return ""
	}
	return v.edits()
}

// lid is the sentence about this computer behind a start that waits or runs. It can be closed only when no start of it needs it
// any more, in any project and on any machine (jobs.md §14.7), and nobody says so in doubt.
func (t *There) lid(ctx context.Context, v view) string {
	if v.free() {
		if now, list, err := t.known(ctx); err == nil {
			return t.needs(ctx, now, list, v.id)
		}
	}
	return v.machine.keepOn()
}

// needs is lid with what is known. but is the start of which it is known that it needs nothing.
func (t *There) needs(ctx context.Context, now []Sending, list []contract.JobView, but string) string {
	var surely, maybe []string
	listed, self := map[string]bool{}, t.self()
	for _, j := range list {
		listed[j.JobID] = true
		here := self != "" && j.DeviceID == self // a command of another computer, which runs or waits on this one
		if j.JobID == but || j.From == nil || !sends(j, here) && (j.EndedAt != nil || !here && (j.Waits == "" || j.CanClose)) {
			continue
		}
		m := t.machine(j.DeviceID)
		if s := t.find(j.JobID); s != nil { // this process can know more than the list
			if v, _, _ := t.now(s); v.free() {
				continue
			}
		} else if m.State == removed {
			continue
		}
		name := NameOfCommand(j.Name) + " on " + m.Name
		if here || self == "" || j.From.DeviceID == self {
			surely = append(surely, name)
		} else if j.Waits == "data" { // of another computer's start nobody says here from where its data comes
			maybe = append(maybe, name)
		}
	}
	for _, s := range t.starts() {
		v, _, _ := t.now(s)
		if v.id == but || listed[v.id] || v.free() {
			continue
		}
		if v.phase == unknown || v.phase == waits {
			t.settle(ctx, s, nil)
			v, _, _ = t.now(s)
		}
		if !v.free() {
			surely = append(surely, v.name+" on "+v.machine.Name)
		}
	}
	for _, s := range t.others(now, listed) {
		if s.JobID != but {
			surely = append(surely, NameOfCommand(s.Name)+" on "+nameOf(s.Machine))
		}
	}
	for _, s := range t.askedBefore(now, listed) { // its machine can take it, and need what is here
		if v, _, _ := s.look(); v.id != but && time.Now().UnixMilli() < s.until {
			surely = append(surely, v.name+" on "+v.machine.Name)
		}
	}
	text := ""
	switch len(surely) {
	case 0:
		if len(maybe) == 0 {
			return canClose
		}
	case 1:
		text = surely[0] + " still needs it"
	default:
		text = and(surely) + " still need it"
	}
	if len(maybe) > 0 {
		text = strings.TrimPrefix(text+". "+and(maybe)+" may get data from here", ". ")
	}
	return "Keep this computer on: " + text + "."
}

// sends reports whether a command that ended here has files that are nowhere else yet.
func sends(j contract.JobView, here bool) bool {
	return here && j.EndedAt != nil && j.EndSeq == nil && !j.Lost && j.NotStarted == ""
}

// others are the starts that other programs of this computer send now and no list has yet.
func (t *There) others(now []Sending, listed map[string]bool) (out []Sending) {
	for _, s := range now {
		if !listed[s.JobID] && t.find(s.JobID) == nil {
			out = append(out, s)
		}
	}
	return out
}

// results says where the results of a job are that a start made, "" for any other job. home: that is all, and it is proved. list
// is the hub's list, nil when it has to be asked for.
func (t *There) results(ctx context.Context, j contract.JobView, m Machine, list []contract.JobView) (text string, home bool) {
	is, home := t.ends(ctx, j, m, list)
	return is.text, home
}

// ends are the words about the results of a job: whole, and short for a list, which says once under it what ignored is about.
type ends struct {
	text, short string
	ignored     bool // what git ignores stays on its machine
}

func (t *There) ends(ctx context.Context, j contract.JobView, m Machine, list []contract.JobView) (is ends, home bool) {
	if j.From == nil {
		return is, true
	}
	t.mu.Lock()
	is, home = t.home[j.JobID]
	t.mu.Unlock()
	if home {
		return is, true
	}
	j = t.find(j.JobID).asNamed(j)
	var a arrived
	project := t.Here.Place(j.SpaceID, j.Cwd)
	if j.EndSeq == nil && m.State == "online" && !forHub(j.Behind) {
		if list == nil {
			list, _ = t.Hub.Jobs(ctx)
		}
		if slices.ContainsFunc(list, func(o contract.JobView) bool {
			return o.JobID != j.JobID && o.DeviceID == j.DeviceID && o.SpaceID == j.SpaceID && o.EndedAt == nil && o.Waits == "" &&
				(m.pc() && t.Here.Place(o.SpaceID, o.Cwd).Project == project.Project ||
					slices.Contains(o.Notes, "changes") && around(t.Here.Place(o.SpaceID, o.Cwd).Project, project.Project))
		}) {
			text := "The results come when nothing runs in " + nameOf(project.Name) + " on " + m.Name + " any more."
			return ends{text: text, short: text}, false
		}
	}
	if j.EndSeq != nil && m.State != removed {
		last := *j.EndSeq
		if !t.BigFiles {
			a.ignored = true
		} else if d, err := t.Hub.DataMissing(ctx, j.SpaceID, j.Cwd, m.ID); err == nil {
			a.missing, last = &d, max(last, t.counted(j.JobID, d))
		} else {
			a.plain, a.renamed = contract.IsCode(err, contract.CodeNotSupported), contract.IsCode(err, contract.CodeNotFound)
		}
		if at, err := t.Here.Applied(ctx, j.SpaceID, project.Project); err == nil {
			a.applied, a.refused, a.notHere = at.Seq >= last, at.Refused, at.NotHere
		}
		if j.Results != nil {
			res, err := t.Here.Results(ctx, contract.SyncResultsRequest{Namespace: j.SpaceID, Folder: j.Cwd, Paths: j.Results.Named})
			if a.looked, a.lacks = err == nil, res.Missing; res.Here != nil {
				a.here = *res.Here
			}
		}
	}
	// A database that waits here for its program comes in a moment that nobody tells this process, and so does a file after a yes.
	is.text, home = results(j, m, project, a)
	a.listed, is.ignored = true, a.ignored && a.applied
	is.short, _ = results(j, m, project, a)
	if home && a.refused == nil && a.notHere == nil {
		t.mu.Lock()
		t.home[j.JobID] = is
		t.mu.Unlock()
	}
	return is, home
}

// around reports whether one of two projects is the other or lies in it: what stands still is the outermost one (state.md §8.4).
func around(a, b string) bool {
	return a == b || a == "" || b == "" || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// counted is the commit that has to be here too when the hub counts no big result of a job any more: one that is an ordinary file
// now came with a commit up to it (data-moves.md §8.1). What others send later is not waited for.
func (t *There) counted(id string, d contract.DataMissing) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if d.Files > 0 || d.Bytes > 0 {
		delete(t.none, id)
		return 0
	}
	if _, known := t.none[id]; !known && d.Seq != nil {
		t.none[id] = *d.Seq
	}
	return t.none[id]
}

func (t *There) Machines(ctx context.Context) (string, error) {
	ctx, stop := context.WithTimeout(ctx, contract.RunAnswerMs*time.Millisecond)
	defer stop()
	all, err := t.machines(ctx)
	if err != nil {
		return "", InWords(err)
	}
	now, list, err := t.known(ctx)
	working := map[string][]contract.JobView{}
	listed := map[string]bool{}
	for _, j := range list {
		listed[j.JobID] = true
		if j.EndedAt == nil {
			working[j.DeviceID] = append(working[j.DeviceID], j)
		}
	}
	for _, s := range t.starts() { // what no list has yet
		if v, _, _ := t.now(s); !listed[v.id] && !v.final() {
			j := contract.JobView{JobRef: contract.JobRef{Name: s.ask.Command, StartedAt: v.startedAt}}
			if v.phase != runs {
				j.Waits = "files"
			}
			working[v.machine.ID] = append(working[v.machine.ID], j)
		}
	}
	for _, s := range t.others(now, listed) {
		working[s.DeviceID] = append(working[s.DeviceID], contract.JobView{JobRef: contract.JobRef{Name: s.Name, Waits: "files"}})
	}
	var lines []string
	for _, m := range all {
		m.Name = nameOf(m.Name)
		of := working[m.ID]
		if of == nil && err == nil {
			of = []contract.JobView{}
		}
		lines = append(lines, machineLine(m, of))
	}
	return strings.Join(lines, "\n"), nil
}

// capital is a sentence that stands alone.
func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return strings.ToUpper(string(r)) + s[n:]
}

// InWords is an error of the hub or of this computer as the person reads it.
func InWords(err error) error { return refusal(capital(trouble(err, Machine{}))) }

func (t *There) Jobs(ctx context.Context, a JobsAsk) (string, error) {
	end := time.Now().Add(contract.RunAnswerMs * time.Millisecond)
	ctx, stop := context.WithDeadline(ctx, end)
	defer stop()
	wait, stopWait := context.WithDeadline(ctx, end.Add(-lidMs*time.Millisecond))
	defer stopWait()
	if _, err := t.machines(wait); err != nil {
		return "", InWords(err)
	}
	if a.ID != "" {
		f := &follower{t: t, id: a.ID, wait: a.Wait, from: a.From}
		text, err := t.job(ctx, wait, a, f)
		if ranOut(ctx) {
			f.back()
		}
		return text, err
	}
	return t.list(ctx, wait, a)
}

// jobKey is what is news of a job.
func jobKey(j contract.JobView) string {
	return fmt.Sprint(j.JobID, j.Waits, j.CanClose, j.EndedAt != nil, j.EndSeq != nil, j.NotStarted, j.StoppedBy)
}

// entry is a line of a list: what failed or did not start (rank 0), then what waits or runs, then the newest.
type entry struct {
	rank int
	at   int64
	text func() string
}

func inOrder(list []entry) {
	slices.SortStableFunc(list, func(a, b entry) int { return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.at, a.at)) })
}

// list are the jobs of a project on all machines. In a folder that holds projects it is those of all of them.
func (t *There) list(ctx, wait context.Context, a JobsAsk) (string, error) {
	now, all, err := t.known(wait)
	for first := newsOf(t, all); err == nil && a.Wait && t.open(all); {
		if !pause(wait, contract.JobProgressMs*time.Millisecond) {
			break
		}
		if n, next, again := t.known(wait); again == nil {
			now, all = n, next
		}
		if newsOf(t, all) != first {
			break
		}
	}
	if err != nil {
		return "", InWords(err)
	}

	var folders []Folder
	if a.Folder != "" {
		if f, err := t.Here.Folder(a.Folder); err == nil { // else it is none of a project, and all are asked for
			folders = append(folders, f)
			for _, s := range t.starts() {
				folders = append(folders, s.folder)
			}
		}
	}
	mine := func(j contract.JobView) bool {
		p := t.Here.Place(j.SpaceID, j.Cwd)
		return len(folders) == 0 || slices.ContainsFunc(folders, func(f Folder) bool {
			return f.SpaceID == p.SpaceID && (f.Project == "" || f.Project == p.Project || strings.HasPrefix(p.Project, f.Project+"/"))
		})
	}
	ask, stop := context.WithTimeout(ctx, lidMs*time.Millisecond/2)
	defer stop()
	t.newest(ask, all)
	if wait.Err() == nil {
		ask = wait
	}
	self := t.self()
	var here, elsewhere []entry
	needed, ignored, listed := false, false, map[string]bool{}
	for _, j := range all {
		listed[j.JobID] = true
		needed = needed || j.From != nil && sends(j, j.DeviceID == self) || j.EndedAt == nil && j.From != nil && (j.From.DeviceID == self || j.DeviceID == self || j.Waits == "data" && !j.CanClose)
		rank := 2
		switch {
		case j.EndedAt == nil:
			rank = 1
		case j.Failed || j.Lost || j.NotStarted != "":
			rank = 0
		}
		say := func(full bool) func() string {
			return func() string {
				name, m := NameOfCommand(j.Name), t.machine(j.DeviceID)
				return head(name, m, j.JobID) + t.brief(ctx, name, j, m, full, all, &ignored)
			}
		}
		if mine(j) {
			here = append(here, entry{rank, j.StartedAt, say(true)})
		} else if j.From != nil {
			elsewhere = append(elsewhere, entry{rank, j.StartedAt, say(false)})
		}
	}
	for _, s := range slices.Concat(t.starts(), t.askedBefore(now, listed)) {
		v, _, _ := s.look()
		if listed[v.id] {
			continue
		}
		if v.phase == waits || v.phase == runs || v.phase == unknown {
			t.settle(ask, s, nil)
		}
		v, once, _ := t.now(s)
		rank := 0
		if v.phase == sending || v.phase == asking || v.phase == waits || v.phase == runs {
			rank, needed = 1, true
		} else if v.phase == unknown {
			needed = true
		} else if v.phase == ended && how(v.job.JobRef) == "done" {
			rank = 2
		}
		here = append(here, entry{rank, s.asked, func() string {
			return line(append([]string{head(v.name, v.machine, v.id) + t.own(ctx, v, all, &ignored)}, once...)...)
		}})
	}
	for _, s := range t.others(now, listed) {
		needed = true
		here = append(here, entry{1, s.Since, func() string { return anotherWindow(s) }})
	}
	inOrder(here)
	inOrder(elsewhere)
	var text strings.Builder
	if len(here) == 0 {
		fmt.Fprintf(&text, "No command of this project runs on another machine, and none ended in the last %d days.\n", contract.JobKeepDays)
		if len(folders) == 0 {
			text.Reset()
			fmt.Fprintf(&text, "No command runs on a machine, and none ended in the last %d days.\n", contract.JobKeepDays)
		}
		if t.Removed != nil && t.Removed() {
			text.WriteString("The commands of a machine that was removed since are not in this list.\n") // the router forgot them with it
		}
	}
	for i, e := range here {
		one := e.text() + "\n"
		if text.Len()+len(one) > contract.JobToolChars*4/5 {
			fmt.Fprintf(&text, "and %d more\n", len(here)-i)
			break
		}
		text.WriteString(one)
	}
	for i, e := range elsewhere {
		if i == 0 {
			text.WriteString("In other projects:\n")
		} else if i == contract.FlushPendingMax {
			fmt.Fprintf(&text, "and %d more\n", len(elsewhere)-i)
			break
		}
		text.WriteString(e.text() + "\n")
	}
	if ignored {
		text.WriteString(t.ofIgnored() + "\n")
	}
	if needed {
		text.WriteString(t.needs(ctx, now, all, "") + "\n")
	}
	return strings.TrimSuffix(text.String(), "\n"), nil
}

// newest asks each machine that is there about its commands that the list calls open. The list has the last report of a machine, which can be
// some seconds old: it said "getting ready" of a command that run had called over a second before (D-1492).
func (t *There) newest(ctx context.Context, all []contract.JobView) {
	var work sync.WaitGroup
	for i, j := range all {
		if j.EndedAt == nil && j.From != nil && t.machine(j.DeviceID).State == "online" {
			work.Go(func() {
				if out, err := t.Hub.JobOutput(ctx, j.DeviceID, j.JobID, contract.JobRead{Max: 1}, 0); err == nil {
					all[i] = out.Job
				}
			})
		}
	}
	work.Wait()
}

// open reports whether something can still change in the list.
func (t *There) open(all []contract.JobView) bool {
	return slices.ContainsFunc(all, func(j contract.JobView) bool {
		return j.EndedAt == nil || j.From != nil && j.EndSeq == nil && j.NotStarted == ""
	}) ||
		slices.ContainsFunc(t.starts(), func(s *start) bool { v, _, _ := t.now(s); return !v.final() })
}

func newsOf(t *There, all []contract.JobView) string {
	var keys []string
	for _, j := range all {
		keys = append(keys, jobKey(j))
	}
	slices.Sort(keys)
	for _, s := range t.starts() {
		v, _, _ := t.now(s)
		keys = append(keys, fmt.Sprint(v.id, v.phase))
	}
	return strings.Join(keys, "\n")
}

// head is how a line of a list begins.
func head(name string, m Machine, id string) string {
	return fmt.Sprintf("%s on %s (%s): ", name, m.Name, id)
}

// ofIgnored stands once under the list, when a command of it left something that git ignores.
func (t *There) ofIgnored() string {
	const stays = "What git ignores stays on the machine where a command ran. To get a file or a folder of it"
	if t.Patient {
		return stays + ": lunafold run <machine> --results <path> -- echo"
	}
	return stays + ", call run with its path in results and the command echo."
}

// brief is what stands behind the head of a job in a list. full: also where its results are, by the hub's list. ignored becomes true when
// what git ignores stays on its machine.
func (t *There) brief(ctx context.Context, name string, j contract.JobView, m Machine, full bool, list []contract.JobView, ignored *bool) string {
	switch {
	case j.NotStarted == "unknown":
		return "nobody knows whether it began. Look there before you start it again."
	case j.NotStarted != "" && m.typed:
		return "it did not start. lunafold jobs read " + j.JobID + " says why."
	case j.NotStarted != "":
		return "it did not start. jobs with this id says why."
	case j.EndedAt != nil:
		text := "ended after " + took(*j.EndedAt-j.StartedAt) + ", " + how(j.JobRef) + "."
		if full {
			is, _ := t.ends(ctx, j, m, list)
			text, *ignored = line(text, is.short), *ignored || is.ignored
		}
		if slices.Contains(j.Notes, "changes") {
			text = line(text, ranWithout)
		}
		return text
	case m.State == removed:
		return "the machine was removed, so nobody knows what became of it."
	case j.Waits == "env":
		m.noIcon = m.noIcon || j.From != nil && j.From.DeviceID != t.self() // it waits at the icon of the computer that started it
		give := m.giveYes(t.Here.Place(j.SpaceID, j.Cwd).root())
		if gone := m.away(name, true, j.AsOf); gone != "" {
			return gone + " It needs your yes for the .env values. " + give
		}
		return "needs your yes for the .env values. " + give
	case j.Waits != "":
		return line("getting ready"+since(j.StartedAt)+map[string]string{"files": ", waits for its files", "setup": ", installs packages", "data": ", waits for data"}[j.Waits]+m.asSaid(j.AsOf)+".",
			m.away(name, true, j.AsOf))
	}
	text := "runs" + since(j.StartedAt)
	if m.State != "online" {
		text = "began" + at(j.StartedAt)
	}
	if f := far(j.JobRef); f != "" {
		text += ", " + f
	}
	wait := ""
	if slices.Contains(j.Notes, "changes") {
		wait = changesWait(m.Name)
	}
	return line(text+m.asSaid(j.AsOf)+".", m.away(name, false, j.AsOf), wait)
}

// own is what stands behind the head of a start of this process that no list has.
func (t *There) own(ctx context.Context, v view, list []contract.JobView, ignored *bool) string {
	switch {
	case v.phase == sending:
		return cmp.Or(v.text, "its files are on their way.")
	case v.phase == unknown && v.until > 0:
		return v.state()
	case v.phase == asking || v.phase == unknown && v.text == "":
		return line("nobody knows yet if "+v.machine.Name+" has it. Do not start it again.", v.machine.notThere())
	case v.phase == gone && v.machine.State != removed:
		return v.machine.Name + " does not know it now, so nobody knows what became of it."
	case v.phase == refused || v.phase == never:
		return v.state()
	}
	j := contract.JobView{JobRef: contract.JobRef{JobID: v.id, Waits: v.waits, StartedAt: v.startedAt}}
	if v.job != nil {
		j = *v.job
	}
	return t.brief(ctx, v.name, j, v.machine, true, list, ignored)
}

// anotherWindow is a start that another program of this computer sends.
func anotherWindow(s Sending) string {
	return head(NameOfCommand(s.Name), Machine{Name: nameOf(s.Machine)}, said(s.JobID)) + "its files are on their way from another window."
}

// job is one job: its state, how far it is and its last output.
func (t *There) job(ctx, wait context.Context, a JobsAsk, f *follower) (string, error) {
	if !contract.IsJobID(a.ID) {
		return "", refusal("An id looks like job_01kd3v.... " + t.lister() + " lists the commands.")
	}
	if a.From != nil && *a.From < 0 {
		return "", refusal("from is a byte of the output: 0 or more.")
	}
	if s := cmp.Or(t.find(a.ID), t.asked(a.ID)); s != nil {
		v, once, news := t.now(s)
		for a.Wait && wait.Err() == nil && (v.phase == sending || v.phase == asking) {
			select {
			case <-news:
			case <-wait.Done():
			}
			if v, once, news = t.now(s); v.phase != sending && v.phase != asking {
				a.Wait = false // that is news enough
			}
		}
		if v.phase == waits || v.phase == runs || v.phase == ended || v.phase == unknown || v.phase == gone {
			t.settle(wait, s, f)
			v, once, _ = t.now(s)
			if v.follow = f; v.out != nil && (v.phase == waits || v.phase == runs || v.phase == ended) {
				return t.shown(ctx, wait, v, once, a.Wait), nil
			}
		}
		return t.words(ctx, v, once), nil
	}

	v := view{id: a.ID, name: "a command", follow: f}
	now, all, err := t.known(wait)
	if err != nil {
		return "", InWords(err)
	}
	if i := slices.IndexFunc(all, func(j contract.JobView) bool { return j.JobID == a.ID }); i >= 0 {
		v.machine = t.machine(all[i].DeviceID)
		t.about(&v, contract.JobOutputResponse{Job: all[i]})
		out, err := f.ask(wait, v.machine, 0)
		if err == nil {
			t.about(&v, out)
		}
		v.forged = errors.Is(err, signed.ErrNoAnswer)
		return t.shown(ctx, wait, v.on(v.machine), nil, a.Wait), nil
	}
	if i := slices.IndexFunc(now, func(s Sending) bool { return s.JobID == a.ID }); i >= 0 {
		v.machine = t.machine(now[i].DeviceID)
		if out, err := f.ask(wait, v.machine, 0); err == nil {
			t.about(&v, out)
			return t.shown(ctx, wait, v, nil, a.Wait), nil
		}
		return line(anotherWindow(now[i]), v.machine.keepOn()), nil
	}
	return t.unlisted(ctx, wait, v, a.Wait)
}

// lister is the name of what lists the commands, for whoever reads the answer.
func (t *There) lister() string { return Machine{typed: t.Patient}.jobs() }

func (t *There) about(v *view, out contract.JobOutputResponse) {
	at := t.Here.Place(out.Job.SpaceID, out.Job.Cwd)
	v.name, v.project, v.root = NameOfCommand(out.Job.Name), nameOf(at.Name), at.root()
	v.take(out)
}

// unlisted asks each machine that can have it for a start that no list has, as after a restart of this process.
func (t *There) unlisted(ctx, wait context.Context, v view, more bool) (string, error) {
	t.mu.Lock()
	all := slices.Clone(t.all)
	t.mu.Unlock()
	var silent []string
	for _, m := range all {
		if m.This || !m.Starts && m.OS == contract.OSWindows {
			continue
		}
		m.Name = nameOf(m.Name)
		err := error(contract.NewError(contract.CodeUnavailable, "")) // of one that takes no question before it is updated
		if m.Starts {
			var out contract.JobOutputResponse
			if out, err = v.follow.ask(wait, m, 0); err == nil {
				v.machine = m
				t.about(&v, out)
				return t.shown(ctx, wait, v, nil, more), nil
			}
		}
		if !contract.IsCode(err, contract.CodeNotFound) || m.State != "online" {
			silent = append(silent, m.Name)
		}
	}
	switch {
	case len(silent) > 0:
		return "I do not know yet if " + v.id + " was started: " + and(silent) + " cannot be asked now. " + Machine{typed: t.Patient}.inDoubt(v.id), nil
	case v.id < contract.NewID(contract.IDPrefixJob, time.Now().AddDate(0, 0, -contract.JobKeepDays)):
		return "", refusal(fmt.Sprintf("No machine has %s any more: a command is kept for %d days.", v.id, contract.JobKeepDays))
	}
	end := "end it with stop_job"
	if t.Patient {
		end = "type: lunafold jobs stop " + v.id
	}
	return "No machine of yours has " + v.id + ". It can still come within ten minutes of its start. To be sure, " + sentence(end) +
		" If it went to a machine that was removed since, nobody knows what became of it.", nil
}

// shown is a job in full. more: after news of it, or when wait ends.
func (t *There) shown(ctx, wait context.Context, v view, once []string, more bool) string {
	v.heads = t.first(ctx, v)
	ends, home := "", false
	if v.phase == ended {
		ends, home = t.results(ctx, *v.job, v.machine, nil)
	}
	for first := v; more && !v.follow.gave && (v.phase == waits || v.phase == runs || v.phase == ended && !home); {
		began := time.Now()
		if v.phase != ended {
			out, err := v.follow.ask(wait, v.machine, contract.RunFirstLookMs*time.Millisecond)
			if err == nil {
				t.about(&v, out)
			} else {
				_, _ = t.machines(wait) // it can have gone away
			}
			v.forged = errors.Is(err, signed.ErrNoAnswer)
			v = v.on(t.machine(v.machine.ID))
			if v.phase != first.phase || v.machine.State != first.machine.State || jobKey(*v.job) != jobKey(*first.job) || v.out.Size != first.out.Size || v.text != first.text {
				if v.phase == ended {
					ends, home = t.results(ctx, *v.job, v.machine, nil)
				}
				break
			}
		} else {
			list, err := t.Hub.Jobs(wait)
			if err == nil { // the commit behind the end comes with the list
				for _, j := range list {
					if j.JobID == v.id && j.EndedAt != nil { // the list can be behind the machine
						v.job = &j
					}
				}
			}
			next, all := t.results(wait, *v.job, v.machine, list)
			if wait.Err() != nil {
				break
			}
			before := ends
			if ends, home = next, all; ends != before {
				break
			}
		}
		if !pause(wait, contract.JobProgressMs*time.Millisecond-time.Since(began)) {
			break
		}
	}
	if v.phase != ended {
		return t.words(ctx, v, once)
	}
	text := head(v.name, v.machine, v.id) + "ended after " + took(*v.job.EndedAt-v.job.StartedAt) + ", " + how(v.job.JobRef) + "."
	return line(append([]string{text, ends, v.before(), t.notes(ctx, v), v.notShown()}, once...)...) + output(*v.out, v.machine, v.follow)
}

func (t *There) Stop(ctx context.Context, id string) (string, error) {
	ctx, stop := context.WithTimeout(ctx, contract.RunAnswerMs*time.Millisecond)
	defer stop()
	if !contract.IsJobID(id) {
		return "", refusal("An id looks like job_01kd3v.... " + t.lister() + " lists the commands.")
	}
	nothing := func(why string) (string, error) { return "", refusal("Nothing was stopped: " + sentence(why)) }
	if _, err := t.machines(ctx); err != nil {
		return nothing(trouble(err, Machine{}))
	}
	v := view{id: id}
	var found *contract.JobView // stopped already
	s := cmp.Or(t.find(id), t.asked(id))
	if s != nil {
		if s.takeBack("it was stopped before the command went out.") {
			return "Stopped before the command went out. Nothing was started.", nil
		}
		if v, _, _ = t.now(s); v.phase == asking {
			return "", refusal(v.machine.Name + " is being asked in this moment. Ask again in a minute: nothing was stopped yet.")
		}
	} else {
		now, all, err := t.known(ctx)
		if err != nil {
			return nothing(trouble(err, Machine{}))
		}
		if i := slices.IndexFunc(all, func(j contract.JobView) bool { return j.JobID == id }); i >= 0 {
			v.machine = t.machine(all[i].DeviceID)
			t.about(&v, contract.JobOutputResponse{Job: all[i]})
			v = v.on(v.machine)
		} else if i := slices.IndexFunc(now, func(s Sending) bool { return s.JobID == id }); i >= 0 {
			return nothing(NameOfCommand(now[i].Name) + " is on its way from another window. Stop it there.")
		} else {
			m, j, text := t.stopAnywhere(ctx, id)
			if text != "" {
				return text, nil
			}
			v.machine, found = m, &j
			t.about(&v, contract.JobOutputResponse{Job: j})
		}
	}
	if v.phase == gone {
		return "", refusal(v.state())
	}
	var j contract.JobView
	var err error
	if found != nil {
		j = *found
	} else {
		j, err = t.Hub.StopJob(ctx, v.machine.ID, id)
	}
	if err != nil {
		if s != nil && !v.heard && contract.IsCode(err, contract.CodeNotFound) { // and it takes no start with this id any more
			s.change(func(v *view) { v.phase = never })
			v, _, _ = t.now(s)
			return v.state(), nil
		}
		_, _ = t.machines(ctx) // it can be gone since
		switch v = v.on(t.machine(v.machine.ID)); {
		case v.phase == gone:
			return "", refusal(v.state())
		case contract.IsCode(err, contract.CodeNotFound):
			return nothing(v.machine.Name + " does not know " + id + ".")
		case certain(err):
			return nothing(trouble(err, v.machine))
		}
		return "", refusal("There is no answer from " + v.machine.Name + " about " + v.name + ". It may have been stopped. It can still end the command later. Look with " + v.machine.jobs() + ".")
	}
	if s != nil {
		s.change(func(v *view) { v.take(contract.JobOutputResponse{Job: j}) })
	}
	v.take(contract.JobOutputResponse{Job: j})
	switch v.phase {
	case unknown:
		return v.text, nil
	case refused:
		return v.name + " was stopped on " + v.machine.Name + " before it began. Nothing was started.", nil
	case waits, runs:
		return v.name + " on " + v.machine.Name + " was told to stop and has not ended yet. Look with " + v.machine.jobs() + ".", nil
	}
	ends, home := t.results(ctx, j, v.machine, nil)
	if text := line(v.state(), ends); home {
		return text, nil
	} else {
		return line(text, v.its(text)), nil
	}
}

// stopAnywhere asks every machine to end a start that no list has, as after a restart of this process. One that does not know it takes
// no start with this id any more (jobs.md §15.5), so when all of them said so, nothing was started. text is the answer, "" for a job
// that ended on m.
func (t *There) stopAnywhere(ctx context.Context, id string) (m Machine, j contract.JobView, text string) {
	t.mu.Lock()
	all := slices.DeleteFunc(slices.Clone(t.all), func(m Machine) bool { return m.This })
	t.mu.Unlock()
	jobs, errs := make([]contract.JobView, len(all)), make([]error, len(all))
	var work sync.WaitGroup
	for i, m := range all {
		work.Go(func() { jobs[i], errs[i] = t.Hub.StopJob(ctx, m.ID, id) })
	}
	work.Wait()
	var silent []string
	for i, m := range all {
		m.Name = nameOf(m.Name)
		if errs[i] == nil {
			return m, jobs[i], ""
		} else if !contract.IsCode(errs[i], contract.CodeNotFound) {
			silent = append(silent, m.Name)
		}
	}
	if len(silent) > 0 {
		return m, j, "I do not know yet if " + id + " was started: there is no answer from " + and(silent) + ". " + Machine{typed: t.Patient}.inDoubt(id)
	}
	return m, j, "No machine of yours has " + id + ", and none takes it any more. Unless it went to one that was removed since, nothing was started."
}
