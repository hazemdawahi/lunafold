package machine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ExitError is a program that did not end well: Err is the reason (context.DeadlineExceeded at its limit), Tail the last of
// its output, which is shown through Words only.
type ExitError struct {
	Name string
	Err  error
	Tail string
}

func (e *ExitError) Error() string { return e.Name + ": " + e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

var (
	nameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	passwordRe = regexp.MustCompile(`://[^/\s]*@`)
)

// Words is a failure in one line for the person: the last useful line that the program wrote, without the user and the
// password of an address.
func Words(err error) string {
	text := err.Error()
	var e *ExitError
	if errors.As(err, &e) {
		switch l := usefulLine(e.Tail); {
		case errors.Is(err, context.DeadlineExceeded):
			text = "it did not end in time and was stopped"
		case errors.Is(err, context.Canceled):
			text = "it was stopped"
		case errors.Is(err, ErrIdle):
			text = ErrIdle.Error()
		case l != "":
			text = l
		}
	}
	return Line(text)
}

// Why is Words with a program's own line in quotation marks: a script of the project can write it, and both the person and
// the agent read it.
func Why(err error) string {
	var e *ExitError
	if l := Words(err); errors.As(err, &e) && l == Line(usefulLine(e.Tail)) && l != "" {
		return `it said "` + strings.ReplaceAll(l, `"`, "'") + `"`
	} else {
		return l
	}
}

// Line is text as one line: no control characters, no user and password of an address, at most ProjectWordsMax characters.
func Line(text string) string {
	text = passwordRe.ReplaceAllString(text, "://")
	r := []rune(strings.Join(strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }), " "))
	return string(r[:min(len(r), ProjectWordsMax)])
}

var (
	colorRe = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")
	npmRe   = regexp.MustCompile(`^npm (?:error|ERR!) ?(.*)$`)
	// What npm says about itself, not about the failure.
	npmAsideRe = regexp.MustCompile(`^(?:$|(?:errno|syscall|path|dest|command|cwd|signal) |A complete log |Run "npm help|command failed|404 Note)`)
	// The first line of these says it, and the rest is advice: pnpm, yarn 1, bun, uv, pip, git. pnpm 12 and uv say the reason
	// after "╰─▶".
	errorRe = regexp.MustCompile(`^(?:\[?ERR_PNPM\w*|(?i:error: )|error |fatal: |Unable to find installation candidates )`)
	// pnpm says in these which version it wants.
	wantedRe = regexp.MustCompile(`^(?:Expected version|Got): \S`)
	// poetry names the package in its advice only.
	poetryRe = regexp.MustCompile(`^Note: This error originates from the build backend.* with (\S+ \([^()\s]+\))`)
	// yarn 2 and later: YN0000 is its progress.
	yarnRe = regexp.MustCompile(`^➤ (YN\d{4}): [│└┌ ·]*(.+)$`)
)

// usefulLine finds the line that says why in the last of a program's output.
func usefulLine(text string) string {
	last, code, first, cross, why, fromNpm, fromYarn, fromPoetry := "", "", "", "", "", "", "", ""
	for _, l := range strings.Split(colorRe.ReplaceAllString(text, ""), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		last = l
		if m := npmRe.FindStringSubmatch(l); m != nil {
			c, isCode := strings.CutPrefix(m[1], "code ")
			switch {
			case isCode:
				code, fromNpm = c, ""
			case npmAsideRe.MatchString(m[1]) || strings.HasPrefix(code, "E") && fromNpm != "":
			default:
				fromNpm = m[1] // of npm's own errors (EUSAGE, E404) the first line, of a script's the last
			}
		} else if m := yarnRe.FindStringSubmatch(l); m != nil && m[1] != "YN0000" {
			fromYarn = m[2]
		} else if c, ok := strings.CutPrefix(l, "× "); ok && cross+why == "" {
			cross = c
		} else if c, ok := strings.CutPrefix(l, "╰─▶ "); ok && cross != "" {
			why, cross = cross+": "+c, ""
		} else if m := poetryRe.FindStringSubmatch(l); m != nil {
			fromPoetry = m[1] + " could not be built"
		} else if first == "" && errorRe.MatchString(l) {
			first = l
		} else if first != "" && wantedRe.MatchString(l) {
			first += ", " + l
		}
	}
	return cmp.Or(fromNpm, fromYarn, fromPoetry, why, cross, first, last)
}

// Exec makes a machine's Run: a program starts as uid and gid when this process is root, with env (the caller's PATH in it)
// and nothing else of this process, in a process group of its own. The group ends with the program, at its limit and with
// ctx: SIGTERM, then SIGKILL after ProjectKillGraceMs. A program that must live on leaves the group (setsid). The output
// goes to <logs>/<name>.log, at most contract.LogMaxBytes of it.
func Exec(uid, gid int, env []string, logs string) func(context.Context, Command) error {
	return run(func(cmd *exec.Cmd) { inOwnGroup(cmd, uid, gid) }, env, logs)
}

// ExecHere is Exec on a person's own computer: a program runs as this process does, in a session of its own, so that none can
// ask at a terminal. Gently is behind all that the person does there.
func ExecHere(env []string, logs string, gently bool) func(context.Context, Command) error {
	return run(func(cmd *exec.Cmd) {
		inOwnSession(cmd)
		first := []string{"/usr/bin/nice", "-n", "10"}
		if runtime.GOOS == "darwin" {
			first = []string{"/usr/sbin/taskpolicy", "-b"}
		}
		if _, err := os.Stat(first[0]); gently && err == nil {
			cmd.Path, cmd.Args = first[0], append(append(first, cmd.Path), cmd.Args[1:]...)
		}
	}, env, logs)
}

func run(apart func(*exec.Cmd), env []string, logs string) func(context.Context, Command) error {
	return func(ctx context.Context, c Command) error {
		if !nameRe.MatchString(c.Name) || len(c.Args) == 0 || !filepath.IsAbs(c.Dir) || c.Limit <= 0 {
			return fmt.Errorf("projectenv: incomplete command %q", c.Name)
		}
		if err := os.MkdirAll(logs, 0o700); err != nil {
			return err
		}
		path := filepath.Join(logs, c.Name+".log")
		if st, err := os.Lstat(path); err == nil && st.Size() > contract.LogMaxBytes {
			_ = os.Rename(path, path+".1")
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer file.Close()
		fmt.Fprintf(file, "=== %s %s\n", time.Now().UTC().Format(time.RFC3339), c.Name)
		out := &output{file: file, left: contract.LogMaxBytes}

		vars := append([]string{}, env...)
		dirs := append(append([]string{}, c.Path...), pathOf(env))
		vars = append(append(vars, "PATH="+strings.Join(dirs, ":")), c.Env...)
		exe, err := find(c.Args[0], strings.Join(dirs, ":"))
		if err != nil {
			return &ExitError{Name: c.Name, Err: err}
		}
		ctx, cancel := context.WithTimeout(ctx, c.Limit)
		defer cancel()
		ctx, idle := context.WithCancelCause(ctx)
		defer idle(nil)
		cmd := exec.CommandContext(ctx, exe, c.Args[1:]...)
		cmd.Args[0] = c.Args[0]
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = c.Dir, vars, out, out
		if c.Stdin != nil {
			cmd.Stdin = bytes.NewReader(c.Stdin)
		} else if c.Input != nil {
			cmd.Stdin = c.Input
		}
		if c.Stdout != nil {
			cmd.Stdout = c.Stdout
		}
		apart(cmd)
		grace := ProjectKillGraceMs * time.Millisecond
		stopped := false // set while the program still ran; Run returns after it
		cmd.Cancel = func() error { stopped = true; return signalGroup(cmd.Process.Pid, syscall.SIGTERM) }
		cmd.WaitDelay = grace
		if err = cmd.Start(); err == nil {
			if !c.Lasts { // Linux only; what the program starts has it too
				_ = os.WriteFile(fmt.Sprintf("/proc/%d/oom_score_adj", cmd.Process.Pid), []byte(strconv.Itoa(contract.ProjectOomScoreAdj)), 0)
			}
			if c.Idle > 0 {
				go watchIdle(ctx, idle, cmd.Process.Pid, out, c.Idle)
			}
			err = cmd.Wait()
		}
		if cmd.Process != nil {
			endGroup(cmd.Process.Pid, grace)
		}
		if stopped || cmd.Process == nil && ctx.Err() != nil {
			err = context.Cause(ctx)
		} else if errors.Is(err, exec.ErrWaitDelay) {
			err = nil // it ended well, and something it left behind held its output
		}
		if err != nil {
			return &ExitError{Name: c.Name, Err: err, Tail: out.text()}
		}
		return nil
	}
}

// watchIdle ends a program with ErrIdle when its group neither wrote nor used a processor for so long.
func watchIdle(ctx context.Context, end context.CancelCauseFunc, group int, out *output, limit time.Duration) {
	since, written, used := time.Now(), int64(0), time.Duration(0)
	for t := time.Tick(limit / 12); ; {
		select {
		case <-ctx.Done():
			return
		case <-t:
		}
		n, cpu, known := out.count(), time.Duration(0), false
		if cpu, known = processorTime(group); !known {
			return
		}
		if n != written || cpu < used || cpu-used > ProjectIdleCPUMs*time.Millisecond {
			since, written, used = time.Now(), n, cpu
		} else if time.Since(since) >= limit {
			end(ErrIdle)
			return
		}
	}
}

// processorTime is what the programs of a group and their ended children had of the processors; known is false on a system
// that does not say it.
func processorTime(group int) (sum time.Duration, known bool) {
	if runtime.GOOS == "darwin" {
		return askPs(group)
	}
	all, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, p := range all {
		b, _ := os.ReadFile(p)
		// proc(5): the program's name stands in brackets, and it may have some in it. After it: state, ppid, pgrp, and as the
		// 12th to 15th the times, in 1/100 of a second.
		f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
		if len(f) < 15 || f[2] != strconv.Itoa(group) {
			continue
		}
		for _, v := range f[11:15] {
			n, _ := strconv.ParseInt(v, 10, 64)
			sum += time.Duration(n) * 10 * time.Millisecond
		}
	}
	return sum, len(all) > 0
}

// askPs is processorTime on a Mac, which has no /proc: without the children that ended.
func askPs(group int) (sum time.Duration, known bool) {
	ctx, cancel := context.WithTimeout(context.Background(), ProjectAskLimitMs*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-A", "-o", "pgid=,time=").Output()
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line) // "4711 12:34.56"
		if len(f) != 2 || f[0] != strconv.Itoa(group) {
			continue
		}
		minutes, seconds, _ := strings.Cut(f[1], ":")
		if d, err := time.ParseDuration(minutes + "m" + seconds + "s"); err == nil {
			sum += d
		}
	}
	return sum, err == nil
}

// endGroup ends what is left of a program's process group.
func endGroup(pgid int, grace time.Duration) {
	if signalGroup(pgid, syscall.SIGTERM) != nil {
		return
	}
	for end := time.Now().Add(grace); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if signalGroup(pgid, 0) != nil {
			return
		}
	}
	_ = signalGroup(pgid, syscall.SIGKILL)
}

func pathOf(env []string) string {
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	return path
}

// find looks a program up in the PATH that it will get, not in this process's.
func find(name, path string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}
	if !strings.Contains(name, "/") {
		for _, dir := range filepath.SplitList(path) {
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); filepath.IsAbs(dir) && err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
				return p, nil
			}
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// output writes to the log until its limit, and keeps the last of what came.
type output struct {
	mu   sync.Mutex
	file io.Writer
	left int64
	came int64
	tail []byte
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if n := min(int64(len(p)), o.left); n > 0 {
		_, _ = o.file.Write(p[:n]) // a log that cannot be written stops no program
		if o.left -= n; o.left == 0 {
			_, _ = io.WriteString(o.file, "\n=== the rest is left out\n")
		}
	}
	o.came += int64(len(p))
	o.tail = append(o.tail, p[max(0, len(p)-ProjectTailBytes):]...)
	o.tail = o.tail[max(0, len(o.tail)-ProjectTailBytes):]
	return len(p), nil
}

func (o *output) count() int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.came
}

func (o *output) text() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.tail)
}
