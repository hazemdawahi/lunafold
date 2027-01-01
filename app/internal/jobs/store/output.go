package store

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// blockBytes is how much of an output is looked at in one piece.
const blockBytes = 256 << 10

// output is a job's output, open for reading.
type output struct {
	f    *os.File
	size int64
	gone *contract.JobSpan // what its keeper gave back to the disk, nil with none
	err  error             // the first read that failed
	runs bool              // more can be printed
}

func openOutput(f *jobs.Folder) (*output, error) {
	r, err := f.Output()
	if err != nil {
		return nil, err
	}
	st, err := r.Stat()
	if err != nil {
		r.Close()
		return nil, err
	}
	o := &output{f: r, size: st.Size(), gone: jobs.Gone(r)}
	// A keeper leaves no more than this beside the one hole that it makes. The command itself can make a file that says it is as
	// long as a disk, and whoever reads that through sees nothing else any more.
	if o.gone == nil || o.gone.From >= contract.JobOutputMaxBytes {
		o.gone, o.size = nil, min(o.size, contract.JobOutputMaxBytes)
	} else {
		o.size = min(o.size, o.gone.To+contract.JobOutputMaxBytes-o.gone.From)
	}
	return o, nil
}

func (o *output) close() { o.f.Close() }

// bytes are the bytes from..to. What the keeper gives back just now reads as zeros, which clean takes out.
func (o *output) bytes(from, to int64) []byte {
	b := make([]byte, max(to-from, 0))
	n, err := o.f.ReadAt(b, from)
	if err != nil && !errors.Is(err, io.EOF) {
		o.err = cmp.Or(o.err, err)
	}
	return b[:n]
}

// piece is the stretch around a byte that is there without a gap. A byte that is there no more counts to the later one.
func (o *output) piece(at int64) (from, to int64) {
	switch {
	case o.gone == nil:
		return 0, o.size
	case at < o.gone.From:
		return 0, o.gone.From
	}
	return min(o.gone.To, o.size), o.size
}

// text is what the bytes from..to say, clean and masked. The bytes around them are looked at too, so that a secret that
// runs over an end of the part is known as one. Where nothing is around them, at the end of the output and at an edge of what
// the keeper gave back, a secret can be there only in part.
func (o *output) text(from, to int64, m masking) string {
	first, last := o.piece(from)
	begin, end := max(from-contract.JobMaskMarginBytes, first), min(to+contract.JobMaskMarginBytes, last)
	b := o.bytes(begin, end)
	says := func(from, to int64) string {
		text := uncoded(b[min(from-begin, int64(len(b))):min(to-begin, int64(len(b)))])
		return m.mask(m.maskEdges(text, from == first && first > 0, to == last))
	}
	all, head, tail := says(begin, end), says(begin, from), says(to, end)
	n := 0
	for n < len(head) && n < len(all) && head[n] == all[n] {
		n++
	}
	all = all[n:]
	for n = 0; n < len(tail) && n < len(all) && tail[len(tail)-1-n] == all[len(all)-1-n]; {
		n++
	}
	return clean([]byte(all[:len(all)-n]))
}

// lineStart is where the line begins that a byte is in, or its last state when it rewrites itself; the byte itself when
// that is too far back.
func (o *output) lineStart(at int64) int64 {
	first, _ := o.piece(at)
	from := max(at-contract.JobMaskMarginBytes, first)
	// Behind a last state with its \r the next one begins, and whoever reads on puts it in the place of that one.
	if i := bytes.LastIndexAny(bytes.TrimRight(o.bytes(from, at), "\r"), "\n\r"); i >= 0 {
		return from + int64(i) + 1
	}
	if from == first {
		return first
	}
	return at
}

// until is where a part ends that begins at from and has at most n bytes of text: behind a whole line where there is one.
// A progress bar has a hundred times more bytes than text, so the part grows as long as it fits.
func (o *output) until(from int64, n int) int64 {
	_, last := o.piece(from)
	to := from
	for w := int64(n); to < last; w *= 2 {
		next := min(from+w, last)
		b := o.bytes(from, next)
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 && next < last {
			next, b = from+int64(i)+1, b[:i+1]
		}
		if to > from && len(clean(b)) > n {
			break
		}
		to = next
	}
	return to
}

// wholeRune is where a part from at to to ends when a character is there only in part: the next one has it whole. The last one of
// an output that is over has what there is, and so has the one in front of what was given back.
func (o *output) wholeRune(at, to int64) int64 {
	if _, last := o.piece(at); to == last && (to < o.size || !o.runs) {
		return to
	}
	b := o.bytes(max(at, to-utf8.UTFMax), to)
	for i := len(b) - 1; i >= 0; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return to - int64(len(b)-i)
			}
			break
		}
	}
	return to
}

// since is where a part begins that ends with the output and has at most n bytes of text.
func (o *output) since(n int) int64 {
	first, _ := o.piece(o.size)
	from := o.size
	for w := int64(n); from > first; w *= 2 {
		next := max(o.size-w, first)
		b := o.bytes(next, o.size)
		if i := bytes.IndexByte(b, '\n'); i >= 0 && i+1 < len(b) && next > first {
			next, b = next+int64(i)+1, b[i+1:]
		}
		if from < o.size && len(clean(b)) > n {
			break
		}
		from = next
	}
	return from
}

// read is the part of the output that r names.
func (o *output) read(ctx context.Context, r contract.JobRead, m masking) (contract.JobOutput, error) {
	n := max(cmp.Or(r.Max, contract.JobToolChars), 2) // each half has room for something
	out := contract.JobOutput{To: o.size, Size: o.size}
	switch {
	case r.Find != "":
		out.Text = o.find(ctx, r.Find, n, m)
	case r.From == nil:
		out.From = o.since(n)
		out.Text = o.text(out.From, o.size, m)
	case *r.From >= o.size:
		out.From = o.size
	default:
		at := max(*r.From, 0)
		first, _ := o.piece(at)
		at = max(at, first)
		out.From = o.lineStart(at)
		if r.Follow {
			// The line can begin further back than a part is long: what counts is how far the part goes behind the byte.
			out.To = o.wholeRune(at, o.until(at, n))
			out.Text = o.text(out.From, out.To, m)
			break
		}
		head, tail := o.until(out.From, n), o.size
		if head < o.size { // more than fits: the first half and the last
			head, tail = o.until(out.From, n/2), o.since(n/2)
		}
		if tail <= head {
			out.Text = o.text(out.From, o.size, m)
			break
		}
		out.Text = o.text(out.From, head, m)
		if !strings.HasSuffix(out.Text, "\n") {
			out.Text += "\n"
		}
		out.Text += fmt.Sprintf("[Lunafold: bytes %d to %d are left out here.]\n", head, tail) + o.text(tail, o.size, m)
	}
	asked := out.From
	if r.From != nil { // a part can begin behind what is gone
		asked = min(asked, max(*r.From, 0))
	}
	if g := o.gone; g != nil && g.From < out.To && g.To > asked {
		out.Gone = &contract.JobSpan{From: max(g.From, asked), To: min(g.To, out.To)}
	}
	return out, cmp.Or(ctx.Err(), o.err)
}

// blocks calls each for one piece of the output after the other, whole lines but for one that is longer than a block.
func (o *output) blocks(ctx context.Context, from int64, each func(from, to int64, b []byte)) {
	for from < o.size && ctx.Err() == nil && o.err == nil {
		first, last := o.piece(from)
		from = max(from, first)
		b := o.bytes(from, min(from+blockBytes, last))
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 && from+int64(len(b)) < last {
			b = b[:i+1]
		}
		if len(b) == 0 {
			return // it is shorter than it was
		}
		each(from, from+int64(len(b)), b)
		from += int64(len(b))
	}
}

// find is the lines that hold a text, each behind the byte it begins at: when they are too many, the first ones and the
// last ones.
func (o *output) find(ctx context.Context, text string, n int, m masking) string {
	var first, last []string
	firstLen, lastLen, left := 0, 0, 0
	o.blocks(ctx, 0, func(from, to int64, b []byte) {
		if !strings.Contains(clean(b), text) {
			return
		}
		lines := strings.SplitAfter(o.text(from, to, m), "\n")
		raw := bytes.SplitAfter(b, []byte("\n"))
		lines = lines[max(len(lines)-len(raw), 0):] // of a key that began before the block
		for i, l := range lines {
			at := from
			from += int64(len(raw[i]))
			hit := strings.Index(l, text)
			if hit < 0 {
				continue
			}
			if len(l) > n/4 { // a line without an end, such as a file of data
				l = strings.ToValidUTF8("…"+l[max(hit-n/8, 0):min(hit+n/8, len(l))]+"…", "")
			}
			l = fmt.Sprintf("%d: %s\n", at, strings.TrimSuffix(l, "\n"))
			if len(last) == 0 && firstLen+len(l) <= n/2 {
				first, firstLen = append(first, l), firstLen+len(l)
				continue
			}
			for last, lastLen = append(last, l), lastLen+len(l); lastLen > n/2; left++ {
				last, lastLen = last[1:], lastLen-len(last[0])
			}
		}
	})
	if left > 0 {
		first = append(first, fmt.Sprintf("[Lunafold: %d more lines with it are left out here.]\n", left))
	}
	return strings.Join(first, "") + strings.Join(last, "")
}
