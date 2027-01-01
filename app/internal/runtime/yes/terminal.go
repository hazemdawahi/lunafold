package yes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Terminal asks on the terminal itself, never on stdin or stdout: what another program feeds or reads there is not the
// person.
type Terminal struct {
	in    *bufio.Reader
	out   io.Writer
	quiet func() (back func(), err error) // turns the echo off
	end   func()
	lines chan line
	open  bool // a read is under way that a question before did not wait for
}

type line struct {
	text string
	err  error
}

// NewTerminal is for a terminal that is open already.
func NewTerminal(in io.Reader, out io.Writer, quiet func() (func(), error), end func()) *Terminal {
	return &Terminal{in: bufio.NewReader(in), out: out, quiet: quiet, end: end, lines: make(chan line, 1)}
}

func (t *Terminal) close() { t.end() }

func (t *Terminal) say(text string) { fmt.Fprintln(t.out, text) }

// read gives one line. A read cannot be taken back, so after the end of ctx the next question gets its line.
func (t *Terminal) read(ctx context.Context) (string, error) {
	if !t.open {
		t.open = true
		go func() {
			s, err := t.in.ReadString('\n')
			if s != "" {
				err = nil
			}
			t.lines <- line{strings.TrimRight(s, "\r\n"), err}
		}()
	}
	select {
	case l := <-t.lines:
		t.open = false
		if l.err != nil {
			return "", ErrClosed
		}
		return l.text, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (t *Terminal) secret(ctx context.Context, words string) (string, error) {
	back, err := t.quiet()
	if err != nil {
		return "", ErrNoTerminal // a secret is never shown
	}
	defer func() {
		back()
		fmt.Fprintln(t.out)
	}()
	fmt.Fprintf(t.out, "%s (not shown): ", words)
	said, err := t.read(ctx)
	var taken takenBack
	if err != nil && errors.As(context.Cause(ctx), &taken) {
		// He may be in the middle of it: the rest would stand on the screen and go to the next question, or to his shell. So nothing is
		// shown before that line has ended, and it goes nowhere.
		fmt.Fprint(t.out, "\nThis question is over. Press Enter. ")
		_, _ = t.read(taken.rest)
	}
	return said, err
}

// takenBack is the cause of a question's end that the person did not give. rest is what his command goes on with.
type takenBack struct{ rest context.Context }

func (takenBack) Error() string { return "this question is over" }

// Until gives a context for a question that somebody else can answer meanwhile, and what takes it back then.
func Until(ctx context.Context) (question context.Context, over func()) {
	question, cancel := context.WithCancelCause(ctx)
	return question, func() { cancel(takenBack{ctx}) }
}

func (t *Terminal) ask(ctx context.Context, s *screen) (reply, error) {
	fmt.Fprintf(t.out, "\n%s\n", s.Title)
	for _, l := range s.Lines {
		fmt.Fprintf(t.out, "  %s\n", l)
	}
	if s.Asked != "" {
		fmt.Fprintf(t.out, "  %s\n", s.Asked)
	}
	if s.code != "" {
		fmt.Fprintf(t.out, "\n  %s\n\n", s.code)
	}
	for {
		i, err := t.choose(ctx, s)
		if err != nil || s.buttons[i].need == needClick {
			return reply{button: i}, err
		}
		if s.press != nil {
			if _, err := s.press(i); err != nil {
				return reply{}, err
			}
		}
		r := reply{button: i}
		for {
			if r.secret, err = t.secret(ctx, s.fieldWords()); err != nil {
				return reply{}, err
			}
			if r.secret == "" {
				return reply{}, ErrClosed // no answer, and not the button No
			}
			if s.twice {
				if r.twice, err = t.secret(ctx, "The same once more"); err != nil {
					return reply{}, err
				}
			}
			err = s.check(r)
			if a, ok := err.(again); ok {
				fmt.Fprintf(t.out, "%s Enter alone stops.\n", string(a))
				continue
			}
			r.secret, r.twice = "", ""
			return r, err
		}
	}
}

// choose asks for the number of a button. One that asks for a secret needs none when nothing else but to stop is there.
func (t *Terminal) choose(ctx context.Context, s *screen) (int, error) {
	if s.stop || len(s.buttons) == 1 {
		if s.buttons[0].need != needClick { // no number first: a code that is pasted at once must not be shown
			fmt.Fprint(t.out, "  Enter alone stops.\n")
			return 0, nil
		}
		fmt.Fprintf(t.out, "  %s: press Enter ", s.buttons[0].text)
		_, err := t.read(ctx)
		return 0, err
	}
	for i, b := range s.buttons {
		fmt.Fprintf(t.out, "  %d  %s\n", i+1, b.text)
	}
	for {
		fmt.Fprint(t.out, "Type a number: ")
		text, err := t.read(ctx)
		if err != nil {
			return 0, err
		}
		if n, err := strconv.Atoi(strings.TrimSpace(text)); err == nil && n >= 1 && n <= len(s.buttons) {
			return n - 1, nil
		}
	}
}
