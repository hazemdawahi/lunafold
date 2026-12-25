package ports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Label names the program that holds a socket: its file, and the folder it runs in. Every program of the agents' user can
// tamper with the helper that finds it, so a label decides nothing.
type Label struct {
	Program string `json:"program"`
	Cwd     string `json:"cwd"`
}

// labelled is one line of the helper's answer.
type labelled struct {
	Inode uint64 `json:"inode"`
	Label
}

// LabelsMain is the helper, `lunafold runner port-labels`: it reads the inodes of sockets as a JSON array and prints a JSON
// object for each one whose program it finds. It runs as the agents' user because root on a machine may not look into
// another user's processes (it has no CAP_SYS_PTRACE).
func LabelsMain(in io.Reader, out io.Writer) error {
	var inodes []uint64
	if err := json.NewDecoder(in).Decode(&inodes); err != nil {
		return err
	}
	labels := lsofLabels
	if hasProc() {
		labels = func(inodes []uint64) map[uint64]Label { return procLabels(procDir, inodes) }
	}
	enc := json.NewEncoder(out)
	for inode, l := range labels(inodes) {
		if err := enc.Encode(labelled{inode, l}); err != nil {
			return err
		}
	}
	return nil
}

// Helper is a Config.Labels that runs the helper with the program exe. asUser makes it run as the agents' user, and end
// with all it started. The helper gets an empty environment: the runner's holds the agent's credential.
func Helper(exe string, asUser func(*exec.Cmd)) func(context.Context, []uint64) (map[uint64]Label, error) {
	return func(ctx context.Context, inodes []uint64) (map[uint64]Label, error) {
		ctx, cancel := context.WithTimeout(ctx, ms(contract.PortLabelTimeoutMs))
		defer cancel()
		ask, err := json.Marshal(inodes)
		if err != nil {
			return nil, err
		}
		var out answer
		cmd := exec.CommandContext(ctx, exe, "runner", "port-labels")
		cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout = "/", []string{}, bytes.NewReader(ask), &out
		asUser(cmd)
		cmd.WaitDelay = ms(contract.PortLabelTimeoutMs) // for a pipe that something it started holds open
		if err := cmd.Run(); err != nil {
			return nil, err
		}
		found := map[uint64]Label{}
		for dec := json.NewDecoder(&out.buf); ; {
			var l labelled
			if err := dec.Decode(&l); err == io.EOF {
				return found, nil
			} else if err != nil {
				return nil, err
			}
			found[l.Inode] = l.Label
		}
	}
}

// answer keeps the helper's output and ends a helper that prints without end.
type answer struct{ buf bytes.Buffer }

func (a *answer) Write(p []byte) (int, error) {
	if a.buf.Len()+len(p) > contract.PortLabelAnswerMaxBytes {
		return 0, errors.New("the answer is too long")
	}
	return a.buf.Write(p)
}
