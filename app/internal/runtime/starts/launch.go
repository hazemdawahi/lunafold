package starts

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
)

// begin is what a Place gave for the command.
type begin struct {
	env   []string
	first string
}

// launch starts the keeper of the command, once (jobs.md §13.5).
func (s *Starts) launch(ctx context.Context, j *one, b begin) error {
	st := s.start(j)
	s.at(j.JobID, launching)
	record := contract.JobRecord{V: 1, JobID: st.JobID, Command: st.Command, Line: st.Command, Cwd: st.Dir, StartedAt: s.now().UnixMilli()}
	record.Masked = s.masks().Remember(contract.Job{JobRecord: record})
	in, err := json.Marshal(keeper.Begin{Record: record, Env: b.env, First: b.first})
	if err != nil {
		return s.cannot("")
	}
	if moved, err := s.toLaunching(j, record.StartedAt); err != nil {
		return errAgain
	} else if !moved {
		return context.Canceled // it ended meanwhile
	}
	args := []string{"__start", s.o.Dir}
	if s.o.Server {
		args = append(args, "machine")
	}
	said, ran := s.shell(ctx, in, args)
	word, why, _ := strings.Cut(said, "\n")
	switch {
	case word == keeper.Began:
		s.started(j, record.StartedAt)
		return nil
	case word == keeper.NotStarted || !ran:
		if there, err := s.isThere(st); err != nil || !there {
			return s.notThere(st)
		}
		return s.cannot(why)
	}
	return s.resolve(ctx, j)
}

func (s *Starts) cannot(why string) error {
	text := s.Name() + " could not start the command"
	if why = strings.TrimSuffix(contract.OneLine(why, contract.JobToolChars/20), "."); why != "" {
		text += ": " + why
	}
	return &Ended{Why: target, Text: text + "."}
}

// toLaunching notes that the command is being started now, on the disk before anything is. moved is false when the start does
// not wait any more.
func (s *Starts) toLaunching(j *one, at int64) (moved bool, err error) {
	j.file.Lock()
	defer j.file.Unlock()
	s.mu.Lock()
	if j.State != waits {
		s.mu.Unlock()
		return false, nil
	}
	j.State, j.StartedAt = launching, at
	n := j.note
	s.mu.Unlock()
	if err := s.write(n); err != nil {
		s.o.Logger.Warn("a command does not start: its note cannot be written", "job", j.JobID, "err", err)
		s.mu.Lock()
		j.State, j.StartedAt = waits, 0
		j.letGo()
		s.changed()
		s.mu.Unlock()
		return false, err
	}
	s.mu.Lock()
	j.disk = launching
	s.mu.Unlock()
	s.at(j.JobID, "noted")
	return true, nil
}

// shell runs lunafold-sh and gives what it said. ran is false when not even that program ran.
func (s *Starts) shell(life context.Context, in []byte, args []string) (said string, ran bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(life), contract.RunLaunchMs*time.Millisecond)
	cmd := s.o.Shell(ctx, bytes.NewReader(in), args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.WaitDelay = &out, time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		s.o.Logger.Warn("lunafold-sh does not run", "err", err)
		return "", false
	}
	done := make(chan string, 1)
	go func() {
		defer cancel()
		_ = cmd.Wait()
		done <- string(bytes.TrimSpace(out.Bytes()))
	}()
	select {
	case said = <-done:
		return said, true
	case <-life.Done():
	}
	t := s.o.Clock.NewTimer(contract.RunLaunchLeaveMs * time.Millisecond)
	defer t.Stop()
	select {
	case said = <-done:
	case <-t.C(): // it goes on without this program, and the next one finds out
	}
	return said, true
}

// started notes that the command began, for certain. One that began late was taken for ended before.
func (s *Starts) started(j *one, at int64) {
	s.at(j.JobID, started)
	s.mu.Lock()
	j.State, j.StartedAt = started, at
	j.Command, j.Git, j.Stays = "", nil, nil
	j.EndedAt, j.Why, j.Text, j.Older, j.StoppedBy, j.EndSeq = 0, "", "", false, "", 0
	s.changed()
	s.mu.Unlock()
	s.keep(j)
	s.look()
}

// resolve finds out what became of a start in launching: a folder that is there at two looks a second apart means that it
// started. It is never started again.
func (s *Starts) resolve(ctx context.Context, j *one) error {
	dir := filepath.Join(s.o.Dir, j.JobID)
	for seen, look := 0, 0; look < 10; look++ {
		switch _, err := os.Lstat(dir); {
		case err == nil:
			seen++
		case errors.Is(err, fs.ErrNotExist):
			seen = 0
		}
		if seen == 2 {
			s.mu.Lock()
			at := j.StartedAt
			s.mu.Unlock()
			s.started(j, cmp.Or(at, s.now().UnixMilli()))
			return nil
		}
		if !s.wait(ctx, lookEvery) {
			return ctx.Err()
		}
	}
	return &Ended{Why: unknown, Text: "Nobody knows whether the command began: " + s.Name() + " was cut off while it started it."}
}
