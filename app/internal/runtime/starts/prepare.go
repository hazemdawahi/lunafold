package starts

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// errAgain: the note could not be written, so nothing was started, and everything is looked at once more.
var errAgain = errors.New("the note cannot be written now")

// bring takes a start to its command, or to its end. When ctx ends without a word it stays as it is.
func (s *Starts) bring(ctx context.Context, j *one) {
	s.mu.Lock()
	state, boot := j.State, j.BootID
	s.mu.Unlock()
	var err error
	switch {
	case state == launching:
		err = s.resolve(ctx, j)
	case boot != s.o.BootID:
		was := " started anew"
		if s.o.PC {
			was = " was restarted or signed out"
		}
		err = &Ended{Why: target, Text: s.Name() + was + " before everything was ready."}
	default:
		for err = errAgain; err == errAgain || err == errNews; {
			pause := pauseMax
			if err = s.prepare(ctx, j); err == errNews {
				pause = lookEvery
			}
			if (err == errAgain || err == errNews) && !s.wait(ctx, pause) {
				return
			}
		}
	}
	var e *Ended
	if errors.As(err, &e) && !s.end(j, waits, e, "") {
		s.end(j, launching, e, "")
	}
}

// prepare does the steps of jobs.md §13.4 and starts the command.
func (s *Starts) prepare(life context.Context, j *one) error {
	eyes := &look{s: s, j: j}
	if err := eyes.once(life); err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(life)
	defer stop(nil)
	looked := make(chan struct{})
	go func() {
		defer close(looked)
		for s.wait(ctx, lookEvery) {
			if err := eyes.once(ctx); err != nil {
				stop(err)
				return
			}
		}
	}()
	defer func() { stop(nil); <-looked }()

	if err := s.step(ctx, j, files, s.files); err != nil {
		return err
	}
	if err := s.older(j, ""); err != nil { // before anything is installed for it
		return err
	}
	big := make(chan error, 1)
	go func() {
		err := s.step(ctx, j, data, s.data)
		if err != nil {
			stop(err) // it cannot come: nothing else has to be ready
		}
		big <- err
	}()
	err := s.step(ctx, j, env, s.o.Place.Values)
	if err == nil {
		err = s.step(ctx, j, setup, s.o.Place.Packages)
	}
	if err != nil {
		stop(err)
	}
	if e := <-big; err == nil {
		err = e
	}
	if err != nil {
		return err
	}

	// Time went by: what was ready first can have changed.
	b, err := s.last(ctx, j)
	if err != nil {
		return err
	}
	if err := s.hold(ctx, j, &b); err != nil {
		return err
	}
	// That can have taken as long as a large file, and whoever asked for it can have been removed meanwhile (jobs.md §15.2).
	if err := s.again(ctx, j, setup, func(ctx context.Context, st Start, say func(State)) ([]string, error) {
		s.mu.Lock()
		notes := j.Notes[setup]
		s.mu.Unlock()
		return notes, s.known(ctx, st, say)
	}); err != nil {
		return err
	}
	// Whatever the looks see from here on comes too late, so the one that counts is made here. This computer can have slept.
	stop(nil)
	<-looked
	if err := eyes.once(life); err != nil {
		return err
	}
	return s.launch(life, j, b)
}

// last asks once more, right before the command, and gives its environment.
func (s *Starts) last(ctx context.Context, j *one) (b begin, err error) {
	s.at(j.JobID, "last")
	if s.o.Place.Use != nil {
		if err := s.again(ctx, j, files, s.o.Place.Use); err != nil {
			return b, err
		}
	}
	if err := s.again(ctx, j, setup, s.o.Place.Packages); err != nil {
		return b, err
	}
	if s.unseen(j) {
		if err := s.again(ctx, j, data, s.data); err != nil {
			return b, err
		}
	}
	err = s.again(ctx, j, setup, func(ctx context.Context, st Start, say func(State)) ([]string, error) {
		if err := s.known(ctx, st, say); err != nil {
			return nil, err
		}
		if there, err := s.isThere(st); err != nil || !there {
			return nil, s.notThere(st)
		}
		b.env, b.first, err = s.o.Place.Env(ctx, st)
		s.mu.Lock()
		defer s.mu.Unlock()
		return j.Notes[setup], err
	})
	if err != nil {
		return b, err
	}
	s.mu.Lock()
	m := j.missing
	s.mu.Unlock()
	st, tell := s.start(j), func(text string) {
		if text != "" {
			b.first = strings.TrimPrefix(b.first+"\n[Lunafold: "+strings.TrimSuffix(s.line(j, text), ".")+".]", "\n")
		}
	}
	if m != nil {
		tell(s.elsewhere(*m, st.Project, "did not come here"))
	}
	for _, text := range append(s.inUse(ctx, st), s.notHere(st)...) {
		tell(text)
	}
	for _, h := range st.Stays {
		h.Files = h.Files[:min(len(h.Files), contract.FlushPendingMax)]
		tell(statustext.AtHome(h, s.name(st.From.DeviceID), func(p string) string { return inProject(p, st.Project) }))
	}
	tell(s.olderResults(st))
	return b, nil
}

// start is the start as a Place gets it, with the folder where the space is now.
func (s *Starts) start(j *one) Start {
	s.mu.Lock()
	n := j.note
	s.mu.Unlock()
	st := Start{Dir: n.Dir, AskedAt: time.UnixMilli(n.AskedAt)}
	st.JobID, st.SpaceID, st.Cwd, st.Command, st.Seq = n.JobID, n.SpaceID, n.Cwd, n.Command, n.Seq
	st.WithoutEnv, st.Git, st.From, st.Live, st.Stays = n.WithoutEnv, n.Git, n.From, !n.Keeps, n.Stays
	st.Project = s.project(n.SpaceID, n.Cwd)
	if path, ok := s.space(n.SpaceID); ok {
		st.Cwd = s.spelled(path, n.Cwd)
		st.Dir = filepath.Join(path, filepath.FromSlash(st.Cwd))
	}
	return st
}

// step does one step until it is over.
func (s *Starts) step(ctx context.Context, j *one, name string, do Step) error {
	s.at(j.JobID, name)
	return s.again(ctx, j, name, do)
}

// again asks a step until it says that it is over.
func (s *Starts) again(ctx context.Context, j *one, name string, do Step) error {
	for pause := lookEvery; ; pause = min(2*pause, pauseMax) {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if !s.o.Place.Allowed(ctx) {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return s.offHere()
		}
		notes, err := do(ctx, s.start(j), func(st State) { s.say(j, name, st) })
		if err == nil && ctx.Err() == nil {
			s.overWith(j, name, notes)
			return nil
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		var e *Ended
		if errors.As(err, &e) {
			return e
		}
		s.o.Logger.Debug("a step of a start is tried again", "job", j.JobID, "step", name, "error", logsafe.Err(err))
		if !s.wait(ctx, pause) {
			return context.Cause(ctx)
		}
	}
}

func (s *Starts) offHere() error {
	return &Ended{Why: target, Text: s.Name() + " takes no commands any more."}
}

// say takes what a step says of itself. A step that was over waits again then.
func (s *Starts) say(j *one, step string, st State) {
	s.mu.Lock()
	before, had := j.says[step]
	s.mu.Unlock()
	is := said{State: st, text: before.text}
	if !had || st.Text != before.Text {
		is.text = s.line(j, st.Text)
	}
	s.mu.Lock()
	if j.State != waits {
		s.mu.Unlock()
		return
	}
	j.says[step] = is
	begins := j.setOver(step, false)
	// The first word after a restart is no movement: this process does not know what was said before.
	if had && st.Mark != before.Mark || !had && !j.resumed {
		j.moved(s.now())
	}
	if now := s.now(); !st.Until.IsZero() && !j.expired(now) { // no router can stop the clock for longer than a day
		j.Until = max(j.Until, min(st.Until.UnixMilli(), now.Add(24*time.Hour).UnixMilli()))
	}
	if begins || is.text != before.text {
		s.changed()
	}
	s.mu.Unlock()
	if begins {
		_ = s.save(j)
	}
}

// line is a text as the owner may read it, on one line.
func (s *Starts) line(j *one, text string) string {
	return contract.OneLine(s.masked(j.Dir, text), contract.JobToolChars/20)
}

func (s *Starts) overWith(j *one, step string, notes []string) {
	s.mu.Lock()
	delete(j.says, step)
	is := j.setOver(step, true)
	if is {
		j.moved(s.now())
	}
	if !slices.Equal(notes, j.Notes[step]) {
		j.setNotes(step, notes)
		is = true
	}
	if is {
		s.changed()
	}
	s.mu.Unlock()
	if is {
		_ = s.save(j)
	}
}

// text is what a start that waits waits for. The caller holds Starts.mu.
func (j *one) text() string {
	step := j.step()
	if t := j.says[step].text; t != "" {
		return t
	}
	if j.asks != "" && step == setup {
		return j.asks
	}
	return map[string]string{files: "waiting for your files", env: "looking for the .env values", setup: "looking at the packages",
		data: "looking for big files"}[step]
}

// ---------------------------------------------------------------------------------------------
// Files
// ---------------------------------------------------------------------------------------------

// files waits until the project is here up to the commit that the start needs. A file that waits in another project holds
// nothing up.
func (s *Starts) files(ctx context.Context, st Start, say func(State)) ([]string, error) {
	if s.o.Place.Use != nil {
		if notes, err := s.o.Place.Use(ctx, st, say); err != nil {
			return notes, err
		}
	}
	return nil, s.here(ctx, st, say)
}

// here waits until the project is here up to the commit of the start. The command stands in a folder of the project and uses files
// beside it, so one of those ends the start too when this device could not write it.
func (s *Starts) here(ctx context.Context, st Start, say func(State)) error {
	defer s.waitFor(st.JobID, 0)
	var want, seqWas int64
	var holdWas string
	tried := false
	stood, last := time.Duration(0), s.now()
	loaded, came := int64(-1), s.now() // how much of the results of other commands is here, and since when
	for {
		seq, err := s.o.Place.Files(ctx, st)
		if err != nil {
			return err
		}
		if want == 0 {
			want = max(seq, st.Seq) // what other computers send later is not waited for
		}
		s.waitFor(st.JobID, want)
		applied, holds := AppliedPast(s.o.Sync, st.SpaceID, st.Project)
		root := s.project(st.SpaceID, st.Cwd) // the file that makes a folder a project can be one of those that come
		if applied >= want && root == st.Project && (holds == "" || !s.onWhole(st.JobID)) {
			if _, err := s.o.Place.Files(ctx, st); err != nil {
				return err
			}
			if there, err := s.isThere(st); err != nil || !there {
				return s.notThere(st)
			}
			end := s.refused(st)
			if end == nil {
				if n := s.o.Sync.DownloadedBytes(st.SpaceID); n != loaded {
					loaded, came = n, s.now()
				}
				if !s.resultsCome(st) || s.now().Sub(came).Abs() >= contract.GitLockMaxWaitMs*time.Millisecond {
					return nil
				}
				say(State{Text: "waiting for the results of another command"})
				if !s.wait(ctx, lookEvery) {
					return ctx.Err()
				}
				continue
			}
			if tried {
				return end
			}
			tried = true
			s.tryAgain(ctx, st)
			continue
		}
		st.Project = root
		text := s.Comes(st.SpaceID, st.Cwd, "waiting for your files")
		now := s.now()
		if holds != "" {
			text = s.held(st, holds)
			// Only the time in which this program looked counts: a computer that slept could not sync.
			if stood += min(max(now.Sub(last), 0), 5*lookEvery); holds != holdWas || applied != seqWas {
				stood = 0
			}
			if stood >= contract.GitLockMaxWaitMs*time.Millisecond {
				return &Ended{Why: files, Text: text}
			}
		}
		say(State{Text: text})
		seqWas, holdWas, last = applied, holds, now
		if !s.wait(ctx, lookEvery) {
			return ctx.Err()
		}
	}
}

// resultsCome reports whether the result of another command is on its way into the project. No applied position waits for one (state.md
// §10.5), and this command would read the one before.
func (s *Starts) resultsCome(st Start) bool {
	files, ok := s.o.Sync.(contract.SyncerResults)
	return ok && files.ResultsIn(st.SpaceID, []string{st.Project}, false).Coming > 0
}

// waitFor notes the commit that a start waits for now: until then the files that come are its own movement.
func (s *Starts) waitFor(id string, want int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.all[id]; j != nil {
		j.feed = want
	}
}

// tryAgain sends the project. In a flush the file sync also writes again what it could not write before, else only after hours: the
// person can have repaired it a moment ago.
func (s *Starts) tryAgain(ctx context.Context, st Start) {
	ctx, cancel := context.WithTimeout(ctx, contract.RunResultsSendMs*time.Millisecond)
	defer cancel()
	select {
	case s.sending <- struct{}{}:
		defer func() { <-s.sending }()
		_, _ = s.o.Sync.Flush(contract.WithFlushFolder(ctx, st.Project), st.SpaceID)
	case <-ctx.Done():
	}
}

// refused ends a start when this device could not write a file of its project; nil: there is none.
func (s *Starts) refused(st Start) error {
	sync, ok := s.o.Sync.(contract.SyncerRefused)
	if !ok {
		return nil
	}
	p, rule := sync.RefusedIn(st.SpaceID, st.Project)
	if p == "" {
		return nil
	}
	return &Ended{Why: files, Text: s.notWritten(st, p, rule)}
}

func (s *Starts) isThere(st Start) (bool, error) {
	space, ok := s.space(st.SpaceID)
	if !ok {
		return false, nil
	}
	return folderIn(space, st.Cwd)
}

// keptHere ends a start whose project is kept on one computer since it was asked for.
func keptHere() error { return &Ended{Why: files, Text: statustext.StaysHere} }

func (s *Starts) notThere(st Start) error {
	if st.Cwd == "" {
		return &Ended{Why: files, Text: "The workspace is not on " + s.Name() + "."}
	}
	return &Ended{Why: files, Text: s.NoFolder(st, s.Name())}
}

// ---------------------------------------------------------------------------------------------
// Big files
// ---------------------------------------------------------------------------------------------

// data asks the router until nothing of the project is missing here: at once, when nothing comes any more, and from time to time.
func (s *Starts) data(ctx context.Context, st Start, say func(State)) ([]string, error) {
	if s.o.Place.Said == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if j := s.all[st.JobID]; j != nil && j.Counted { // the program before this one waited for it, and nobody brings it now
			return nil, &Ended{Why: data, Text: "a large file had not come yet when Lunafold was updated. Run it again."}
		}
		return nil, nil
	}
	if err := s.lookOnce(ctx, st); err != nil {
		return nil, err
	}
	var asked, noWay time.Time // the last answer, and the first of those in a row that nothing can come
	// A file can be here between two looks, and then nothing is seen coming: so the first questions come soon after each other.
	for pause := lookEvery; ; {
		if s.outside(st.SpaceID, st.Cwd) {
			return nil, keptHere()
		}
		m, err := s.o.Hub.DataMissing(ctx, st.SpaceID, st.Cwd, "")
		if err != nil {
			return nil, err
		}
		root, now := s.project(st.SpaceID, st.Cwd), s.now()
		slept := now.Sub(asked) > pause+contract.RunAskMs*time.Millisecond
		asked, pause = now, min(2*pause, contract.RunDataAskMs*time.Millisecond)
		counted := s.answered(st.JobID, m)
		if m.Files == 0 || s.onlyDatabases(ctx, st, m) {
			if !counted { // else a file that is no big one any more can be among those that still come
				return nil, nil
			}
			if m.Seq != nil {
				st.Seq = max(st.Seq, *m.Seq)
			}
			return nil, s.here(ctx, st, say)
		}
		state := State{Text: s.missing(m, root)}
		switch m.Why {
		case contract.DataWhyRefused: // this device knows it for sure
			return nil, &Ended{Why: data, Text: s.never(st, m, root)}
		case contract.DataWhyNoPath, contract.DataWhyNoRoom, contract.DataWhyMonthLimit:
			// In its first seconds, and after a sleep, the router does not know yet who can send it.
			if slept || noWay.IsZero() {
				noWay, pause = now, 2*lookEvery
			}
			left := contract.RunNoWayMs*time.Millisecond - now.Sub(noWay)
			if left <= 0 {
				return nil, &Ended{Why: data, Text: s.never(st, m, root)}
			}
			pause, state.Text = min(pause, left), "looking for the way to "+what(m.Folder, root)
		case contract.DataWhyDay:
			if m.AgainAt != nil {
				state.Until = time.UnixMilli(*m.AgainAt)
			}
			noWay = time.Time{}
		default:
			noWay = time.Time{}
		}
		if text := s.elsewhere(m, root, "will not come here"); text != "" {
			state.Text += ". " + text
		}
		say(state)
		if !s.untilStill(ctx, st, root, state.Until, pause) {
			return nil, ctx.Err()
		}
	}
}

// onlyDatabases reports whether each big file that is missing is a database that a program here has open. The program can run for days,
// so the command does not wait for it: it finds the database as that program has it, like one of the file sync, and its output says so
// first. The router only knows that the files are here and in use. Whose they are, this device looks up itself.
func (s *Starts) onlyDatabases(ctx context.Context, st Start, m contract.DataMissing) bool {
	if m.Why != contract.DataWhyInUse || s.o.InUse == nil {
		return false
	}
	dbs, others := s.o.InUse(ctx, st.SpaceID, st.Project)
	return !others && len(dbs) > 0 && int64(len(dbs)) == m.Files // else another file is still on its way
}

// answered takes what the router said of the big files, and reports whether it counted one before.
func (s *Starts) answered(id string, m contract.DataMissing) (counted bool) {
	s.mu.Lock()
	j := s.all[id]
	if j == nil {
		s.mu.Unlock()
		return false
	}
	// Without a reason it moves or waits for its turn.
	// Only another number is a movement. An answer without a reason is none: such a file can fail at each try.
	if before := j.missing; before != nil && (before.Bytes != m.Bytes || before.Files != m.Files) {
		j.moved(s.now())
	}
	counted = j.Counted
	j.missing, j.Counted = &m, counted || m.Files > 0
	s.mu.Unlock()
	if m.Files > 0 && !counted {
		_ = s.save(j)
	}
	return counted
}

// lookOnce is Place.Look, once for each start. Without it, what the person removed here to make room would be told as deleted
// after the command. The start of a command that runs in the project already had the look, and now nothing is opened there.
func (s *Starts) lookOnce(ctx context.Context, st Start) error {
	s.mu.Lock()
	j := s.all[st.JobID]
	over := s.o.Place.Look == nil || j == nil || j.looked
	if !over {
		j.project = nil // Spans can know it from before the files came
	}
	s.mu.Unlock()
	if over {
		return nil
	}
	if root := s.project(st.SpaceID, st.Cwd); !s.RunsIn(st.SpaceID, root) {
		if err := s.o.Place.Look(ctx, st.SpaceID, root); err != nil {
			return err
		}
	}
	s.mu.Lock()
	j.looked = true
	s.mu.Unlock()
	return nil
}

// unseen has the data looked at once more when something changed in the project since the look: what the person did there until
// the command begins is not the command's doing.
func (s *Starts) unseen(j *one) bool {
	st := s.start(j)
	root := s.project(st.SpaceID, st.Cwd)
	if s.o.Place.Unseen == nil || s.RunsIn(st.SpaceID, root) || !s.o.Place.Unseen(st.SpaceID, root) {
		return false
	}
	s.mu.Lock()
	j.looked = false
	s.mu.Unlock()
	return true
}

// untilStill waits until big files came and then none for two looks, until again, or for most.
func (s *Starts) untilStill(ctx context.Context, st Start, root string, again time.Time, most time.Duration) bool {
	begun, was, still := s.now(), s.big(st.SpaceID, root), -1
	for s.wait(ctx, lookEvery) {
		now, is := s.now(), s.big(st.SpaceID, root)
		switch {
		case is != was:
			was, still = is, 0
			s.mu.Lock()
			if j := s.all[st.JobID]; j != nil {
				j.moved(now)
			}
			s.mu.Unlock()
		case still >= 0:
			still++
		}
		if still >= 2 || now.Sub(begun).Abs() >= most || !again.IsZero() && begun.Before(again) && !now.Before(again) {
			return true
		}
	}
	return false
}

func (s *Starts) big(spaceID, root string) int64 {
	if s.o.Moved == nil {
		return 0
	}
	return s.o.Moved(spaceID, root)
}

// known waits until this device has the newest list, and looks whether the caller still is a computer of it (jobs.md §15.2). A
// start of before the signatures names nobody who signed it, and never begins.
func (s *Starts) known(ctx context.Context, st Start, say func(State)) error {
	if err := s.o.Book.Fresh(ctx); err != nil {
		say(State{Text: "waiting for the connection"})
		return err
	}
	s.mu.Lock()
	by := ""
	if j := s.all[st.JobID]; j != nil {
		by = j.By
	}
	s.mu.Unlock()
	if m, ok := signed.Machine(s.o.Book.List(), by); !ok || m.Kind != contract.KindComputer {
		if by == "" {
			return &Ended{Why: target, Text: "It was asked for before commands were signed. Run it again."}
		}
		return &Ended{Why: target, Text: "The computer that asked for it was removed from your workspace."}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// Looks
// ---------------------------------------------------------------------------------------------

// look is what a start that waits sees around itself, once a second.
type look struct {
	s       *Starts
	j       *one
	was     [2]int64 // how far the files were at the last look, and how many bytes came
	feed    int64    // the commit that it waited for then
	savedAt int64    // MovedAt on the disk
}

// once ends the start when nothing moved for too long or this device takes no commands any more, and else notes what moved.
// The clock comes first: after a long sleep the files move at once, and it is too late.
func (l *look) once(ctx context.Context) error {
	s, j := l.s, l.j
	s.mu.Lock()
	now := s.now()
	if j.expired(now) {
		text := "Nothing moved for 24 hours. " + saidOf(j.text())
		why := j.step()
		s.mu.Unlock()
		return &Ended{Why: why, Text: text}
	}
	space, cwd, feed := j.SpaceID, j.Cwd, j.feed
	s.mu.Unlock()
	if s.outside(space, cwd) {
		return keptHere()
	}
	if !s.o.Place.Allowed(ctx) && ctx.Err() == nil {
		return s.offHere()
	}
	var is [2]int64
	if feed > 0 { // only until its own files are here: another project can sync all day
		applied, _ := AppliedPast(s.o.Sync, space, s.project(space, cwd))
		is = [2]int64{min(applied, feed), s.o.Sync.DownloadedBytes(space)}
	}
	s.mu.Lock()
	if l.feed == feed && is != l.was {
		j.moved(now)
	}
	l.was, l.feed = is, feed
	if l.savedAt == 0 {
		l.savedAt = j.MovedAt
	}
	save := j.State == waits && j.MovedAt-l.savedAt >= contract.RunDataAskMs
	if save {
		l.savedAt = j.MovedAt
	}
	s.mu.Unlock()
	if save {
		_ = s.save(j)
	}
	return nil
}
