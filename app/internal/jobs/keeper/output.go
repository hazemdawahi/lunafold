package keeper

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// restBytes is what a job's output keeps besides its first part. It is given back in whole steps, which every disk can do.
const (
	restBytes = contract.JobOutputMaxBytes - contract.JobOutputHeadBytes
	stepBytes = 1 << 20
)

// bounded is a job's output, which its keeper holds at contract.JobOutputMaxBytes on the disk while the command appends to it
// (jobs.md §4 step 4).
type bounded struct {
	f     *os.File
	size  int64  // when it was looked at last
	freed int64  // where the newest part begins: what is between it and the first part was given back
	last  []byte // the last lines of what was there when it was emptied
}

// keep looks at the output and gives its middle back when it has grown too long. It reports whether anything was written.
func (b *bounded) keep() bool {
	st, err := b.f.Stat()
	if err != nil {
		return false
	}
	was, size := b.size, st.Size()
	if b.size = size; size < was { // the command emptied it, as `echo x > /dev/stderr` does on Linux
		b.freed = 0
	}
	if size-max(b.freed, contract.JobOutputHeadBytes) > restBytes {
		to := (size - restBytes + stepBytes - 1) / stepBytes * stepBytes
		// From the first part on each time: the command can have emptied it and written as much again since the last look.
		if punch(b.f, contract.JobOutputHeadBytes, to-contract.JobOutputHeadBytes) == nil {
			b.freed = to
		} else { // a disk that frees no middle: the command goes on at the beginning
			b.last = lines(b.f.Name())
			_ = empty(b.f)
			b.freed, b.size = 0, 0
		}
	}
	return size != was
}

// lines are the last whole lines of an output, at most 64 KB. It is read by its name: a handle that appends reads nothing on Windows.
func lines(name string) []byte {
	f, err := os.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	for {
		st, err := f.Stat()
		if err != nil {
			return nil
		}
		b := make([]byte, min(st.Size(), 64<<10))
		n, _ := f.ReadAt(b, st.Size()-int64(len(b)))
		if now, err := f.Stat(); err == nil && now.Size() > st.Size() && now.Size() < 4*contract.JobOutputMaxBytes {
			continue // the command wrote more meanwhile
		}
		b = b[:n]
		if at := bytes.IndexByte(b, '\n'); int64(n) < st.Size() && at >= 0 {
			b = b[at+1:]
		}
		return b
	}
}

// shower copies a job's output to the agent, at most contract.JobOutputMaxBytes of it.
type shower struct {
	id      string
	from    *os.File
	to      io.Writer
	pos     int64  // everything before it was shown, or is said to be missing
	last    []byte // what was shown in front of pos, at most lastBytes
	shown   int64
	midLine bool
	over    bool // no more is shown: the limit was reached, or the agent's file takes no more
	unsaid  bool // the last line of Lunafold's own did not get through
	buf     []byte
}

const lastBytes = 64

// show copies what is new, and reports whether there was any.
func (s *shower) show() bool {
	st, err := s.from.Stat()
	if err != nil || s.over {
		return false
	}
	size := st.Size()
	if size < s.pos || !s.same() { // by its keeper or by the command itself: see bounded.keep
		s.say("the output was emptied here and goes on")
		s.pos, s.last = 0, nil
	}
	if s.buf == nil {
		s.buf = make([]byte, 128<<10)
	}
	began := s.pos
	for s.pos < size && !s.over {
		if s.shown == contract.JobOutputMaxBytes {
			s.rest()
			break
		}
		n, _ := s.from.ReadAt(s.buf[:min(int64(len(s.buf)), size-s.pos, contract.JobOutputMaxBytes-s.shown)], s.pos)
		if n == 0 {
			break
		}
		part, next := s.buf[:n], s.pos+int64(n)
		// What the keeper gave back meanwhile, always from the end of the first part on, reads as zeros. A part that is still
		// whole after it was read was whole then.
		if next > contract.JobOutputHeadBytes {
			if gone := jobs.Gone(s.from); gone != nil && gone.From <= contract.JobOutputHeadBytes && gone.To > s.pos {
				if s.write(part[:max(0, gone.From-s.pos)]); !s.over {
					s.say("bytes %d to %d of the output are missing here: only its first and its newest part are kept",
						max(gone.From, s.pos), gone.To)
					s.pos, s.last = gone.To, nil
				}
				continue
			}
		}
		s.write(part)
	}
	return s.pos != began
}

// same reports whether the output still has what was shown last. On Linux a command can empty it, as bounded.keep says, and
// write more than there was before between two looks.
func (s *shower) same() bool {
	from := s.pos - int64(len(s.last))
	now := make([]byte, len(s.last))
	if n, _ := s.from.ReadAt(now, from); n == len(now) && !bytes.Equal(now, s.last) {
		gone := jobs.Gone(s.from) // its keeper gave it back meanwhile
		return gone != nil && gone.From < s.pos && gone.To > from
	}
	return true
}

// write shows a part. pos goes on only as far as the agent got it.
func (s *shower) write(b []byte) {
	if len(b) == 0 {
		return
	}
	n, err := s.to.Write(b)
	b = b[:n]
	s.pos, s.shown = s.pos+int64(n), s.shown+int64(n)
	if s.last = append(s.last, b[max(0, n-lastBytes):]...); len(s.last) > lastBytes {
		s.last = s.last[len(s.last)-lastBytes:]
	}
	if n > 0 {
		s.midLine = b[n-1] != '\n'
	}
	if err != nil { // a full disk, for example: the end of the command is still passed on
		s.rest()
	}
}

// rest says where the agent finds what it is not shown, and nothing more is shown.
func (s *shower) rest() {
	s.say("the rest is in %s: jobs_read gives any part.", s.id)
	s.over = true
}

// say adds a line of Lunafold's own to what the agent reads.
func (s *shower) say(format string, args ...any) {
	line := "[Lunafold: " + fmt.Sprintf(format, args...) + "]\n"
	if s.midLine {
		line = "\n" + line
	}
	_, err := io.WriteString(s.to, line)
	s.unsaid = err != nil
	s.midLine = s.midLine && s.unsaid
}
