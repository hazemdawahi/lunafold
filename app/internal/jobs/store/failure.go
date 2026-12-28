package store

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/progress"
)

// failing is what a line with a failure has (jobs.md §6.3), but for progress.
var failing = regexp.MustCompile(`\b(?:FAIL|FAILED|FAILURE)\b|\bnot ok\b|Traceback|panic:|fatal error` +
	`|^\s*(?:\S+:\d+:\d+: )?error(?:\[E\d+\])?:|error TS\d|^\s*npm (?:ERR!|error)` +
	`|^\s*[✕✗✘✖×] |^\s+\d+\) |\b[1-9]\d* failed\b`)

// signs are short texts of which every such line has one: the expression is slow, and most lines are fine.
var signs = []string{"FAIL", "not ok", "Traceback", "panic:", "error", "ERR!", "✕ ", "✗ ", "✘ ", "✖ ", "× ", ") ", " failed"}

// testDots is a line of pytest or unittest, one character for each test: "tests/test_a.py ..F.   [ 60%]", "..E.".
var testDots = regexp.MustCompile(`^(\S+\.py )?([.·sxXFE]*[FE])[.·sxXFE]*\s*(\[\s*\d+%\])?$`)

// failure is the place behind the last failure in a line without control codes, 0 with none, and whether the line is progress.
func failure(line string) (end int, dots bool) {
	if strings.ContainsAny(line, "FE") {
		if m := testDots.FindStringSubmatchIndex(line); m != nil && (m[2] >= 0 || m[6] >= 0 || strings.ContainsAny(line, ".·")) {
			return m[5], true
		}
	}
	if slices.ContainsFunc(signs, func(s string) bool { return strings.Contains(line, s) }) && failing.MatchString(line) {
		return len(line), false
	}
	return 0, false
}

// looked is how far an output was looked through for failures, so that a long one is read once.
type looked struct {
	next        int64 // the byte to go on at: where a line begins that had no end yet
	inside      bool  // next is in the middle of a line, whose beginning was looked at
	lines       int64 // with an end
	first, last int64 // the lines with a failure, 0 with none
	at          int64 // the byte that the first one begins at
	end         int64 // the byte behind the last one
	after       int64 // what ends before this byte does not count
	// count follows how far the job is (jobs.md §10); nil: nobody asks. It counts only over lines that it saw all of.
	count *progress.Counter
	noted bool // the counts were written into the job's folder once
}

// counts is what was counted up to here in an output of size bytes.
func (l *looked) counts(size int64) contract.JobCounts {
	c, _ := l.count.Count()
	return contract.JobCounts{Size: size, Lines: l.lines, First: l.first, Last: l.last, End: l.end, Done: c.Done, Total: c.Total, Tests: c.Tests}
}

// anew begins to count again, behind a part that nobody saw.
func (l *looked) anew() {
	if l.count != nil {
		l.count = progress.New(contract.JobFormsMax)
	}
}

// look goes on through the output. over: nothing more comes, so its last line has ended too. mask is asked only for lines
// that look like a failure.
func (l *looked) look(ctx context.Context, o *output, over bool, mask func(string) string) {
	if o.size < l.next { // on a disk that cannot give a middle back the keeper empties the file
		*l = looked{after: l.after, count: l.count}
		l.anew()
	}
	o.blocks(ctx, l.next, func(from, _ int64, b []byte) {
		if from != l.next { // it begins behind what was given back
			l.inside = true
			l.anew()
		}
		for line := range bytes.Lines(b) {
			ended := line[len(line)-1] == '\n'
			switch {
			case ended || over && from+int64(len(line)) == o.size:
				l.line(line, from, mask, true, true)
				l.lines++
				l.inside = false
			case from+int64(len(line)) == o.size && len(line) < blockBytes: // it may go on: only progress counts already
				l.line(line, from, mask, false, false)
				l.next = from
				return
			default:
				l.line(line, from, mask, true, false)
				l.inside = true
			}
			from += int64(len(line))
			l.next = from
		}
	})
}

// line looks at a line, or at a piece of a long one. Of a line that may still go on (not whole) only progress counts, and not
// while it rewrites itself: else a bar that says "1 failed" would be news with each step. ended: nothing more comes of it. The
// counter gets the lines unmasked, since only its numbers leave it.
func (l *looked) line(b []byte, from int64, mask func(string) string, whole, ended bool) {
	rewritten := bytes.IndexByte(bytes.TrimRight(b, "\r\n"), '\r') >= 0
	if l.inside && !rewritten {
		return
	}
	text := cleanLine(bytes.TrimSuffix(b, []byte("\n")))
	switch {
	case l.count == nil:
	case ended:
		l.count.Line(text)
	case rewritten || !whole:
		l.count.Open(text)
	}
	n, dots := failure(text)
	if n == 0 || !whole && (!dots || rewritten) {
		return
	}
	if m, _ := failure(mask(text)); m == 0 { // it was in a secret
		return
	}
	end := from + int64(len(b))
	if dots && bytes.HasPrefix(b, []byte(text[:n])) { // the rest of the line is no news
		end = from + int64(n)
	}
	if end <= l.after {
		return
	}
	if l.first == 0 {
		l.first, l.at = l.lines+1, from
	}
	l.last, l.end = l.lines+1, end
}

// failed is what jobs.md §5 calls so.
func failed(j contract.Job) bool {
	switch e := j.End; {
	case e == nil:
		return false
	case e.Signal != nil, e.OutOfMemory:
		return true
	case e.ExitCode == nil: // nobody knows it, so the output has the word
		return len(j.FailLines) > 0
	case *e.ExitCode != 0:
		return true
	}
	return hiddenBy(j) != ""
}

// hiddenBy is the last filter of a command whose exit code 0 is the filter's, while the output has a failure; "" else.
func hiddenBy(j contract.Job) string {
	if j.End == nil || j.End.ExitCode == nil || *j.End.ExitCode != 0 || len(j.FailLines) == 0 {
		return ""
	}
	return j.Filter
}
