package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// On a machine the runner is root, and root never opens anything in a job's folder: it asks a helper that runs as the
// agents' user (jobs.md §6), one JSON object a line. The first line is the runner's hello with what the helper has to
// mask, because no secret may be an argument. Both ends are the same file on the disk, but an update can replace it while a
// runner lives. So the hello names the version of these lines, and a helper that does not know it says so and ends.
const linesVersion = 1

type hello struct {
	V       int                 `json:"v"`
	Owner   *contract.FileOwner `json:"owner,omitempty"` // whom the helper becomes before it opens anything
	Secrets []string            `json:"secrets"`
	Spaces  []string            `json:"spaces"`
}

type question struct {
	ID    int64               `json:"id"`
	Op    string              `json:"op"` // the name of the method, or cancel for the question with this id
	Job   string              `json:"job,omitempty"`
	Jobs  []string            `json:"jobs"` // null: every job that runs
	Read  contract.JobRead    `json:"read"`
	By    contract.JobStopper `json:"by,omitempty"`
	Grace time.Duration       `json:"grace,omitempty"`
	Who   string              `json:"who,omitempty"` // the session that has read
	Seen  contract.JobSeen    `json:"seen"`
	Of    contract.Job        `json:"of"` // Mask: whose text it is
	Text  string              `json:"text,omitempty"`
}

type answer struct {
	ID     int64               `json:"id"` // 0 answers the hello
	Error  *contract.ErrorBody `json:"error,omitempty"`
	Jobs   []contract.Job      `json:"jobs,omitempty"`
	Output contract.JobOutput  `json:"output"`
	Text   string              `json:"text,omitempty"`
	More   bool                `json:"more,omitempty"` // Watch: something changed, and the question stays open
}

// Help is `lunafold-sh __help <jobs>`: it answers on out what the runner asks on in, until in ends.
func Help(ctx context.Context, jobs string, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	var calls sync.WaitGroup
	defer calls.Wait()
	defer cancel()

	// Reading never waits for writing, on either end: else two full pipes would hold both up for good.
	var writing, mu sync.Mutex
	open := map[int64]context.CancelFunc{}
	say := func(a answer, err error) {
		if err != nil {
			known := new(contract.Error)
			if !errors.As(err, &known) {
				known = contract.NewError(contract.CodeInternal, err.Error())
			}
			body := known.Body()
			a.Error = &body
		}
		writing.Lock()
		defer writing.Unlock()
		_ = json.NewEncoder(out).Encode(a) // when nobody reads any more, in ends too
	}

	lines := json.NewDecoder(in)
	var h hello
	if err := lines.Decode(&h); err != nil {
		return err
	}
	if h.V != linesVersion {
		err := fmt.Errorf("the runner speaks version %d of these lines, and this program version %d", h.V, linesVersion)
		say(answer{}, err)
		return err
	}
	if h.Owner != nil {
		if err := become(*h.Owner); err != nil {
			err = fmt.Errorf("the helper cannot become the user of the jobs: %w", err)
			say(answer{}, err)
			return err
		}
	}
	say(answer{}, nil)
	s := New(jobs, Options{Secrets: h.Secrets, Spaces: h.Spaces, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))})
	for {
		var q question
		if err := lines.Decode(&q); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		mu.Lock()
		stop := open[q.ID]
		if q.Op == "cancel" {
			if stop != nil {
				stop()
			}
			mu.Unlock()
			continue
		}
		ctx, stop := context.WithCancel(ctx)
		open[q.ID] = stop
		mu.Unlock()
		calls.Go(func() {
			a := answer{ID: q.ID}
			err := s.answer(ctx, q, &a, func() { say(answer{ID: q.ID, More: true}, nil) })
			say(a, err)
			stop()
			mu.Lock()
			delete(open, q.ID)
			mu.Unlock()
		})
	}
}

func (s *Store) answer(ctx context.Context, q question, a *answer, changed func()) (err error) {
	switch q.Op {
	case "List":
		a.Jobs, err = s.List(ctx)
	case "Read":
		a.Output, err = s.Read(ctx, q.Job, q.Read)
	case "Stop":
		err = s.Stop(ctx, q.Jobs, q.By, q.Grace)
	case "Seen":
		err = s.Seen(ctx, q.Job, q.Who, q.Seen)
	case "Mask":
		a.Text = s.Mask(q.Of, q.Text)
	case "Watch":
		err = s.Watch(ctx, changed)
	case "Clean":
		err = s.Clean(ctx)
	default:
		err = contract.Errorf(contract.CodeNotSupported, "the helper of the jobs has no %q", q.Op)
	}
	return err
}

// Remote is a contract.JobStore over a helper, which it starts at the first question, and again when it has ended.
type Remote struct {
	start  func() *exec.Cmd
	o      Options
	log    *slog.Logger
	answer time.Duration // how often a watch checks its helper, which has half of it to answer; a test sets it lower

	mu     sync.Mutex
	h      *helper // the last one
	closed bool
	logged string // why there was no helper
}

var _ contract.JobStore = (*Remote)(nil)

// Connect is the store of the jobs folder that the command of start serves with Help. The command is started without its
// pipes set; its errors are the caller's to keep. A runner that is root starts it as root and names the folder's user as
// Options.Owner.
func Connect(start func() *exec.Cmd, o Options) *Remote {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Remote{start: start, o: o, log: o.Log, answer: contract.JobAnswerMs * time.Millisecond}
}

// Rest ends a helper that nobody asks anything now: the next question starts another one. So it costs no memory while no job
// runs.
func (r *Remote) Rest() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.h == nil {
		return
	}
	r.h.mu.Lock()
	asked := len(r.h.open) > 0
	r.h.mu.Unlock()
	if !asked { // who asks just now hears that it has ended, and asks the next one
		_ = r.h.cmd.Process.Kill()
		<-r.h.ended
		r.h = nil
	}
}

// Close ends the helper. What it was writing is whole or not there, so nobody waits for it.
func (r *Remote) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.h != nil {
		_ = r.h.cmd.Process.Kill()
		<-r.h.ended
	}
}

var (
	errClosed = errors.New("the store is closed")
	errEnded  = errors.New("the helper of the jobs has ended")
)

// helper is one process and the questions that it has not answered.
type helper struct {
	cmd     *exec.Cmd
	writing sync.Mutex
	in      io.WriteCloser

	mu    sync.Mutex
	last  int64
	open  map[int64]chan answer
	ready chan struct{} // closed when it has taken the hello
	ended chan struct{} // closed when it has ended
	err   error         // why: errEnded, or what it had against the hello
}

// running is the helper that runs, a new one when there is none. The reason for a new one is in the log once.
func (r *Remote) running() (*helper, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errClosed
	}
	var why error
	if r.h != nil {
		select {
		case <-r.h.ended:
			why = r.h.err
		default:
			return r.h, nil
		}
	}
	h, err := r.launch()
	if why = cmp.Or(err, why); why != nil && why.Error() != r.logged {
		r.log.Warn("the helper of the jobs ended or did not start", "err", why)
		r.logged = why.Error()
	}
	r.h = h
	return h, err
}

func (r *Remote) launch() (*helper, error) {
	h := &helper{cmd: r.start(), open: map[int64]chan answer{}, ready: make(chan struct{}), ended: make(chan struct{}), err: errEnded}
	in, inErr := h.cmd.StdinPipe()
	out, outErr := h.cmd.StdoutPipe()
	if err := errors.Join(inErr, outErr); err != nil {
		return nil, err
	}
	h.in = in
	if err := h.cmd.Start(); err != nil {
		return nil, err
	}
	go h.listen(out)
	secrets, spaces := r.o.fresh()
	go h.say(hello{V: linesVersion, Owner: r.o.Owner, Secrets: secrets, Spaces: spaces})
	return h, nil
}

// say sends a line. A helper that does not take it has ended, and listen notices that.
func (h *helper) say(line any) {
	h.writing.Lock()
	defer h.writing.Unlock()
	_ = json.NewEncoder(h.in).Encode(line)
}

func (h *helper) listen(out io.Reader) {
	lines := json.NewDecoder(out)
	for {
		var a answer
		if lines.Decode(&a) != nil {
			break
		}
		if a.ID == 0 {
			if a.Error != nil {
				h.err = contract.ErrorFromBody(*a.Error, 0)
				break
			}
			select {
			case <-h.ready:
			default:
				close(h.ready)
			}
			continue
		}
		h.mu.Lock()
		waits := h.open[a.ID]
		h.mu.Unlock()
		if a.More && len(waits) > 0 { // one change is enough, and the last answer needs its room
			continue
		}
		select {
		case waits <- a:
		default: // nobody waits any more
		}
	}
	_ = h.cmd.Process.Kill()
	_ = h.cmd.Wait()
	close(h.ended)
}

// ask puts a question and hears its answers, until the last one or until ctx ends: a helper that hangs holds up nobody for
// longer.
func (h *helper) ask(ctx context.Context, q question, changed func()) (answer, error) {
	select {
	case <-h.ready:
	case <-h.ended:
		return answer{}, h.err
	case <-ctx.Done():
		return answer{}, ctx.Err()
	}
	answers := make(chan answer, 2)
	h.mu.Lock()
	h.last++
	q.ID = h.last
	h.open[q.ID] = answers
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.open, q.ID)
		h.mu.Unlock()
	}()
	asked := make(chan struct{})
	go func() { defer close(asked); h.say(q) }()
	for {
		select {
		case a := <-answers:
			switch {
			case a.Error != nil:
				return a, contract.ErrorFromBody(*a.Error, 0)
			case !a.More:
				return a, nil
			}
			changed()
		case <-h.ended:
			return answer{}, h.err
		case <-ctx.Done():
			go func() { <-asked; h.say(question{ID: q.ID, Op: "cancel"}) }()
			return answer{}, ctx.Err()
		}
	}
}

// ask asks the helper, and once more when that one ends before it has answered: every question may be asked twice.
func (r *Remote) ask(ctx context.Context, q question, changed func()) (a answer, err error) {
	for range 2 {
		var h *helper
		if h, err = r.running(); err != nil {
			return a, err
		}
		// A suspended one would use up the time of the question, and the owner's first Stop would end nothing. The look ends with the
		// question: Rest counts what is asked, and leaves the helper for another round otherwise.
		asks, stop := context.WithCancel(context.Background())
		looked := make(chan struct{})
		look := time.AfterFunc(r.answer/10, func() {
			defer close(looked)
			select {
			case <-h.ready:
				r.check(asks, r.answer/10)
			default: // it only begins
			}
		})
		a, err = h.ask(ctx, q, changed)
		if stop(); !look.Stop() {
			<-looked
		}
		if !errors.Is(err, errEnded) {
			break
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		go r.check(context.Background(), r.answer/2)
	}
	return a, err
}

// check ends a helper that answers nothing any more: a program of its user can have suspended it, and then no question would
// ever get an answer again. One that only takes long for a question answers this one, to which it knows no answer, at once.
func (r *Remote) check(ctx context.Context, limit time.Duration) {
	r.mu.Lock()
	h := r.h
	r.mu.Unlock()
	if h == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if _, err := h.ask(ctx, question{Op: "Lives"}, nil); errors.Is(err, context.DeadlineExceeded) {
		r.log.Warn("the helper of the jobs answers nothing, so it is ended")
		_ = h.cmd.Process.Kill()
	}
}

func (r *Remote) List(ctx context.Context) ([]contract.Job, error) {
	a, err := r.ask(ctx, question{Op: "List"}, nil)
	return a.Jobs, err
}

func (r *Remote) Read(ctx context.Context, jobID string, read contract.JobRead) (contract.JobOutput, error) {
	a, err := r.ask(ctx, question{Op: "Read", Job: jobID, Read: read}, nil)
	return a.Output, err
}

func (r *Remote) Stop(ctx context.Context, jobIDs []string, by contract.JobStopper, grace time.Duration) error {
	_, err := r.ask(ctx, question{Op: "Stop", Jobs: jobIDs, By: by, Grace: grace}, nil)
	return err
}

func (r *Remote) Seen(ctx context.Context, jobID, sessionID string, seen contract.JobSeen) error {
	_, err := r.ask(ctx, question{Op: "Seen", Job: jobID, Who: sessionID, Seen: seen}, nil)
	return err
}

// Mask takes what is secret out of a text that belongs to a job (Words.Mask): root opens no environment file. It is "" when
// the helper says nothing for as long as a look at the folders may take.
func (r *Remote) Mask(j contract.Job, text string) string {
	ctx, cancel := context.WithTimeout(context.Background(), contract.JobScanMs*time.Millisecond)
	defer cancel()
	a, err := r.ask(ctx, question{Op: "Mask", Of: j, Text: text}, nil)
	if err != nil {
		r.log.Warn("the helper of the jobs has masked nothing, so a command is not named", "err", err)
	}
	return a.Text
}

func (r *Remote) Clean(ctx context.Context) error {
	_, err := r.ask(ctx, question{Op: "Clean"}, nil)
	return err
}

// Watch goes on with a new helper when one ends. A new one calls changed first, as Store.Watch does. The question itself has no
// time limit, so nothing else would find out that its helper is suspended, and a job that is over would run for ever.
func (r *Remote) Watch(ctx context.Context, changed func()) error {
	ctx, stop := context.WithCancel(ctx)
	var checks sync.WaitGroup
	defer checks.Wait() // else Rest finds a question that nobody asks any more
	defer stop()
	checks.Go(func() {
		tick := time.NewTicker(r.answer)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				r.check(ctx, r.answer/2)
			}
		}
	})
	for {
		_, err := r.ask(ctx, question{Op: "Watch"}, changed)
		if ctx.Err() != nil || errors.Is(err, errClosed) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(contract.JobScanMs * time.Millisecond):
		}
	}
}
