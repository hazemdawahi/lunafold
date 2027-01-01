package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Whoever follows a command gets each byte of its output once, whatever becomes of the answers on their way (jobs.md §14.9). The
// order is that of the bytes. A position never comes from the length of a text: a text is masked, so it can be longer.

// given is what this process gave out of a command's output.
type given struct {
	begun bool
	end   int64  // the byte behind the last part
	size  int64  // the most that the output had so far
	line  string // what was given out of the line in which end is
	least int64  // where that line begins at the earliest
	kept  int64  // where the end begins that the hub kept and that was given out, while the bytes in front of it were not; else 0
}

// follower is one question about a command. It gives out one part of the output at most.
type follower struct {
	t    *There
	id   string
	wait bool
	from *int64

	before given
	gave   bool // out, or something to say of the output, was given out for this answer
	out    contract.JobOutputResponse
	says   string // in front of the output, or in its place
}

// whole reports whether the part is shown as it came. The last output of a look without wait is cut where it is too long.
func (f *follower) whole() bool { return f != nil && (f.wait || f.from != nil) }

// tooLong reports whether an agent gets only the last part of the end that the hub kept: that can be longer than an answer may be.
func (f *follower) tooLong(o contract.JobOutputResponse) bool {
	return o.Kept && !f.t.Patient && utf8.RuneCountInString(o.Text) > contract.JobToolChars
}

// ask is JobOutput with what this process has not given out yet. What it gives out counts as read until back is called.
func (f *follower) ask(ctx context.Context, m Machine, wait time.Duration) (out contract.JobOutputResponse, err error) {
	emptied := false // an answer said that there is less than there was, and the next one has to say so too
	early := 0       // answers that go on behind his byte in a line that begins before the one in which he is
	for tries := 0; ; tries++ {
		f.t.mu.Lock()
		was := f.t.given[f.id]
		f.t.mu.Unlock()
		part := contract.JobRead{Max: contract.JobToolChars}
		switch {
		case f.from != nil:
			part = contract.JobRead{From: f.from}
		case emptied:
			part = contract.JobRead{From: new(int64)}
		case f.wait && was.begun:
			part = contract.JobRead{From: &was.end}
		}
		if out, err = f.t.Hub.JobOutput(ctx, m.ID, f.id, part, wait); err != nil {
			if f.whole() && !f.gave {
				f.says = "Its output cannot be read now."
			}
			return out, err
		}
		if out.Job.Waits != "" || out.Job.NotStarted != "" { // the text is what the start says of itself
			f.says = ""
			return out, nil
		}
		next, says, fits := was, "", true
		switch {
		case f.whole() && len(out.Text) > 2*contract.JobReadMaxBytes: // no machine says so much
			fits = false
		case emptied && early < 2 && out.Size >= was.size: // the answer before came late
			emptied, fits = false, false
		case emptied:
			next, says, fits = given{begun: true}.take(f, part.From, &out, m)
			says = line(wasEmptied, says)
		case f.from == nil && part.From != nil && !out.Kept && out.Size < was.size:
			emptied, fits = out.From == out.Size || out.To > was.end, false
		default:
			next, says, fits = was.take(f, part.From, &out, m)
			if !fits && f.from == nil && out.To > was.end && out.From < was.least { // late too, or it was emptied and has grown past his byte
				early++
				emptied = early == 2
			}
		}
		if fits {
			f.t.mu.Lock()
			if fits = f.t.given[f.id] == was; fits { // else another call gave something out meanwhile
				f.t.given[f.id] = next
			}
			f.t.mu.Unlock()
		}
		if fits {
			f.before, f.gave, f.says, f.out = was, out.Text != "" || next.end < was.end, says, out
			return out, nil
		}
		if wait = 0; tries == 4 {
			at := was.end
			if f.from != nil {
				at = *f.from
			}
			out.Text = ""
			f.says = fmt.Sprintf("The answers about its output do not fit together, so nothing of it is shown. Ask again: %s.", f.t.next(f.id, at))
			return out, nil
		}
	}
}

// back undoes what ask gave out, when nobody read it. Another call can have gone on behind it: then a part comes twice.
func (f *follower) back() {
	if f.gave {
		f.t.mu.Lock()
		defer f.t.mu.Unlock()
		f.t.given[f.id] = f.before
	}
}

// ranOut reports whether nobody waits for an answer any more. One that took too long is still read.
func ranOut(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

// theEnd is the last output, for whoever does not follow it.
var theEnd = contract.JobRead{Max: contract.JobToolChars}

// behind is what run asks for while its command runs: the same output does not come at each look.
func behind(v view) contract.JobRead {
	if v.phase == runs && v.out != nil && v.out.To > 0 {
		return contract.JobRead{From: &v.out.To}
	}
	return theEnd
}

const wasEmptied = "The output was emptied there, so it begins anew at byte 0."

// next is how whoever reads the answer gets the output from a byte on.
func (t *There) next(id string, from int64) string {
	if t.Patient {
		return fmt.Sprintf("lunafold jobs read %s --from %d", id, from)
	}
	return fmt.Sprintf("jobs with this id and from %d", from)
}

// take leaves in o what is new for whoever has g. It returns what was given out then, and what has to be said of it. fits is false
// when o cannot be the answer to the question, which was for the output from the byte from on, or for its end (nil).
func (g given) take(f *follower, from *int64, o *contract.JobOutputResponse, m Machine) (_ given, says string, fits bool) {
	text, own := o.Text, f.from != nil // own: somebody named the byte, and gets the part as it is
	g.size = max(g.size, o.Size)
	next := given{begun: true, end: o.To, size: g.size, least: o.From, kept: g.kept}
	if o.Kept { // it always goes to the end
		next.end = o.Size
	}
	if at := strings.LastIndexByte(text, '\n') + 1; at > 0 {
		next.line, next.least = text[at:], o.From+1
		if at == len(text) && int64(at) == next.end-o.From && !strings.Contains(text, "[redacted]") { // each byte is in it, so the next line begins at end
			next.least = next.end
		}
	} else {
		next.line = text
	}
	all := func(at int64) string {
		return fmt.Sprintf("All that the hub kept, in a terminal: lunafold jobs read %s --from %d.", f.id, at)
	}
	const lastPart = "Only its last part is here."
	tooLong := f.tooLong(*o)
	if from == nil {
		next.kept = 0
		switch {
		case !f.whole() && utf8.RuneCountInString(text) > contract.JobToolChars: // only the end of it is shown
			return g, "", true
		case o.Kept && g.begun && o.From > g.end:
			return g, "", true
		case g.begun && o.Size < g.size:
			next.size, says = o.Size, wasEmptied
		case g.begun && o.From > g.end:
			says = fmt.Sprintf("Bytes %d to %d were not shown: %s.", g.end, o.From, f.t.next(f.id, g.end))
		case f.whole() && tooLong:
			says = line(lastPart, all(0))
		case f.wait && o.From > 0:
			says = fmt.Sprintf("What stands before it: %s.", f.t.next(f.id, 0))
		}
		return next, says, true
	}

	at := *from
	if own && !g.begun && at <= o.Size { // whoever follows from here on goes on at the byte that he named
		g = given{begun: true, end: at, size: g.size}
	}
	nothing := func(says string) (given, string, bool) {
		o.From, o.To, o.Text, o.Gone = at, at, "", nil
		return g, says, true
	}
	switch {
	case o.Size == 0:
		return nothing("There is no output.")
	case own && o.Size < at:
		return nothing(fmt.Sprintf("It has no byte %d: there are %d so far.", at, o.Size))
	case o.Size == at || o.To == at && !o.Kept:
		return nothing(fmt.Sprintf("No new output since byte %d.", at))
	case o.To <= at && !o.Kept:
		return g, "", false
	case o.Kept && (o.From > at || tooLong): // the byte stays: the machine has what is not shown here
		if o.From > at {
			says = fmt.Sprintf("Bytes %d to %d are only on %s: ask again when it is there.", at, o.From, m.Name)
		}
		if tooLong {
			says = line(says, all(at))
		}
		if !own && g.kept > 0 {
			return nothing(line("No new output.", m.Name+" cannot be asked now.", says))
		}
		shown := o.From
		if tooLong { // nobody knows from which byte on
			says, shown = line(lastPart, says), o.Size
		}
		if next = g; at == g.end {
			next.kept = shown
		}
		return next, says, true
	case o.From > at:
		if o.Gone == nil || o.Gone.From > at || o.Gone.To < o.From {
			return g, "", false
		}
	case own:
	case o.Kept:
		if says = "Some of it was given before."; o.From == at {
			says = ""
		}
	case o.From == at:
		if g.line != "" { // a line that is too long to come again from its beginning
			says = goesOnThere
			if !strings.Contains(text, "\n") {
				next.line, next.least = g.line+text, g.least
			}
		}
	case o.From < g.least:
		return g, "", false
	default:
		rest, same := strings.CutPrefix(text, g.line)
		if !same || g.line == "" { // a value in it is masked by now, or it was written over: nobody knows where the new part begins
			says = "The first line is here again, as it is now."
			break
		}
		o.From, o.Text, says = at, rest, goesOnThere
	}
	if gone := o.Gone; gone != nil {
		says = line(fmt.Sprintf("Bytes %d to %d are gone: %s keeps the beginning and the newest part.", gone.From, gone.To, m.Name), says)
	}
	if g.kept > 0 && !own && o.To > g.kept {
		says = line(says, fmt.Sprintf("What is behind byte %d was given before, as the hub kept it.", g.kept))
	}
	if next.end == o.Size {
		next.kept = 0
	}
	if o.To < o.Size {
		end := "jobs with only this id"
		if f.t.Patient {
			end = "lunafold jobs read " + f.id
		}
		says = line(says, fmt.Sprintf("There is more: %s. Its end: %s.", f.t.next(f.id, o.To), end))
	}
	if own && (at > g.end || o.To <= g.end) { // a part from elsewhere: whoever follows goes on where he was
		next = g
	}
	return next, says, true
}

const goesOnThere = "The first line goes on from the part before."

// part is what an answer shows of an output that was o: what f got, with what has to be said of it, and how much of it at most.
func (f *follower) part(o contract.JobOutputResponse) (_ contract.JobOutputResponse, says string, most int) {
	most = contract.JobToolChars
	if f == nil {
		return o, "", most
	}
	if f.gave {
		o = f.out
	} else if f.whole() {
		o.Text = ""
	}
	if f.whole() && !f.tooLong(o) {
		most = max(len(o.Text), 1)
	}
	return o, f.says, most
}

// showed is for an output that run gave out with an end.
func (t *There) showed(v view) {
	o := *v.out
	t.mu.Lock()
	defer t.mu.Unlock()
	t.given[v.id], _, _ = t.given[v.id].take(&follower{t: t, id: v.id}, nil, &o, v.machine)
}
