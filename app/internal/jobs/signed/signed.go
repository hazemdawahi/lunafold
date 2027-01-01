// Package signed is what a computer and the machine that it commands say to each other through a hub that neither of them
// believes (jobs.md §15): a start, a stop, an answer and a report, each signed by the one who says it. The hub carries them and
// can change none.
package signed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Book is what this package asks the list of machines and this machine's own key (internal/signing).
type Book interface {
	// Me is this machine's id in the list, "" while it is on none.
	Me() string
	List() contract.MachineList
	Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error)
	// Check gives the machine of the list whose day key signed s for the purpose.
	Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error)
	// Fresh takes the lists after the known one from the hub. An error: the hub did not answer.
	Fresh(ctx context.Context) error
}

// No is why something signed counts for nothing (stream.md §13.1).
type No string

const (
	Unsigned No = "unsigned" // no signature, a wrong one, or a text without the shape, the id or the target of the message
	Signer   No = "signer"   // the signer is on no list that this device could get
	Lists    No = "lists"    // it names a list that this device could not get now
	MayNot   No = "may_not"  // the signer is on the list and may not send this
	Update   No = "update"   // a format, a key number or a field that this device does not know
)

func (n No) Error() string { return "not signed as it has to be: " + string(n) }

// Answer is the plain error for whoever sent it. It is not signed, so it proves nothing.
func (n No) Answer() error {
	return contract.NewError(contract.CodeForbidden, "this device takes only what a computer of its list signed").
		WithDetails(map[string]any{"reason": string(n)})
}

// Check finds who signed s for a purpose, in the newest list that this device can get. Its error is a No.
func Check(ctx context.Context, b Book, purpose contract.SignedPurpose, s *contract.Signed) (contract.Machine, error) {
	var none contract.Machine
	if s == nil {
		return none, Unsigned
	}
	m, err := b.Check(purpose, *s)
	if errors.Is(err, signing.ErrNewerList) || errors.Is(err, signing.ErrNotOnList) {
		fresh := b.Fresh(ctx)
		if m, err = b.Check(purpose, *s); fresh != nil && errors.Is(err, signing.ErrNotOnList) {
			return none, Lists // it can be a machine that joined a moment ago
		}
	}
	switch {
	case err == nil && m.ID == s.By && s.With == contract.WithDay:
		return m, nil
	case errors.Is(err, signing.ErrUpdate):
		return none, Update
	case errors.Is(err, signing.ErrNoList), errors.Is(err, signing.ErrNotOnList):
		return none, Signer
	case errors.Is(err, signing.ErrNewerList), errors.Is(err, signing.ErrUnreadable), errors.Is(err, signing.ErrTwoLists):
		return none, Lists
	case errors.Is(err, signing.ErrMayNot) && s.With == contract.WithDay:
		return none, MayNot
	}
	return none, Unsigned
}

// Machine finds a machine in a list.
func Machine(l contract.MachineList, id string) (contract.Machine, bool) {
	i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	if i < 0 {
		return contract.Machine{}, false
	}
	return l.Machines[i], true
}

// Start reads the start of a job.start for this device: rows 1 to 5 of jobs.md §15.2. Its error is a No.
func Start(ctx context.Context, b Book, s *contract.Signed, jobID string) (by contract.Machine, t contract.StartText, err error) {
	if by, err = order(ctx, b, contract.PurposeStart, s); err != nil {
		return by, t, err
	}
	if err = strict(s.Text, &t, "job", "to", "spaceId", "cwd", "command", "seq", "at", "until"); err != nil {
		return by, t, err
	}
	// The folder, the space and the command are looked at with the start itself: what is wrong there gets a signed answer.
	if t.Job != jobID || !contract.IsJobID(t.Job) || t.To != b.Me() || t.Seq < 0 || utf8.RuneCountInString(t.Agent) > agentMax || len(t.Results) > contract.RunResultsMax ||
		t.At < 0 || t.Until < t.At || t.Until-t.At > contract.OrderValidMs {
		return by, t, Unsigned
	}
	return by, t, nil
}

// agentMax is the longest name of an agent, in characters (jobs.md §15.1).
const agentMax = 64

// Stop reads the stop of a job.stop for this device, as Start does.
func Stop(ctx context.Context, b Book, s *contract.Signed, jobID string) (by contract.Machine, err error) {
	if by, err = order(ctx, b, contract.PurposeStop, s); err != nil {
		return by, err
	}
	var t contract.StopText
	if err = strict(s.Text, &t, "job", "to"); err != nil {
		return by, err
	}
	if t.Job != jobID || !contract.IsJobID(t.Job) || t.To != b.Me() {
		return by, Unsigned
	}
	return by, nil
}

// order is Check for something that only another computer may send. A computer also stops what runs on itself so, for whoever sits there:
// a command that another one asked for, or that waits still.
func order(ctx context.Context, b Book, purpose contract.SignedPurpose, s *contract.Signed) (contract.Machine, error) {
	by, err := Check(ctx, b, purpose, s)
	if err == nil && (by.Kind != contract.KindComputer || by.ID == b.Me() && purpose != contract.PurposeStop) {
		err = MayNot
	}
	return by, err
}

// strict reads an order. A field that it does not know is one that this device cannot do: Update.
func strict(text string, into any, needs ...string) error {
	var has map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &has) != nil || json.Unmarshal([]byte(text), into) != nil {
		return Unsigned
	}
	for _, k := range needs {
		if contract.RawIsNull(has[k]) {
			return Unsigned
		}
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil {
		return Update
	}
	return nil
}

// Sign signs a text of jobs.md §15.
func Sign(b Book, purpose contract.SignedPurpose, text any) (contract.Signed, error) {
	raw, err := contract.Marshal(text)
	if err != nil {
		return contract.Signed{}, err
	}
	return b.Sign(purpose, string(raw))
}

// Answer signs what this device says to a question: the result, or an error of the three that an answer can have. Any other
// error is unavailable: nobody knows then what became of it.
func Answer(b Book, a contract.AnswerText, result any, failed error) (contract.SignedAnswer, error) {
	switch code := contract.CodeOf(failed); {
	case failed == nil:
		raw, err := contract.Marshal(result)
		if err != nil {
			return contract.SignedAnswer{}, err
		}
		a.Result = raw
	case code == contract.CodeNotFound, code == contract.CodeForbidden:
		a.Error = code
	default:
		a.Error = contract.CodeUnavailable
	}
	s, err := Sign(b, contract.PurposeAnswer, a)
	return contract.SignedAnswer{Answer: &s}, err
}

// Refusals are what this device did not do since nobody of its list signed it (jobs.md §15.8): the number and the last time for
// each No, and never a text. A nil one counts nothing.
type Refusals struct {
	mu   sync.Mutex
	last map[No]refusal
}

type refusal struct {
	times int
	at    time.Time
}

// Note counts a No, and gives what the sender hears.
func (r *Refusals) Note(err error, now time.Time) error {
	var n No
	if !errors.As(err, &n) {
		return err
	}
	if r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.last == nil {
			r.last = map[No]refusal{}
		}
		r.last[n] = refusal{r.last[n].times + 1, now}
	}
	return n.Answer()
}

// Lines are one sentence for each kind of the last day, with the time and the number.
func (r *Refusals) Lines(now time.Time) (lines []string) {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	said := map[string]refusal{}
	for n, one := range r.last {
		if now.Sub(one.at) >= contract.JobReportMs*time.Millisecond {
			continue
		}
		text := "A command came that none of your computers signed. It did not run."
		switch n {
		case Lists:
			text = "A command came, but the list of your machines could not be read. It did not run."
		case Update:
			text = "A command came from a newer Lunafold. Update this one."
		}
		all := said[text]
		if all.times += one.times; one.at.After(all.at) {
			all.at = one.at
		}
		said[text] = all
	}
	for _, text := range slices.Sorted(maps.Keys(said)) {
		when := said[text].at.Local().Format("15:04")
		if n := said[text].times; n > 1 {
			when = fmt.Sprintf("%d times, last at %s", n, when)
		}
		lines = append(lines, text+" ("+when+")")
	}
	return lines
}
