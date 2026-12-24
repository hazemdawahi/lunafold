package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/agentlist"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// boxFolder is the only folder that a container shares: a volume of this one agent, for its two containers.
const boxFolder = "/work"

// box is the image of tools/agents/box.sh, which holds this program and the list.
type box string

// try tests an agent in two containers. The first installs it and starts nothing of it. The second starts it, without a
// network: a program that has to load more would not be what we pinned.
func (b box) try(ctx context.Context, a contract.ListedAgent) agentlist.Result {
	name := strings.ReplaceAll(string(b), ":", "-") + "-" + a.Kind
	defer docker(context.WithoutCancel(ctx), "volume", "rm", "--force", name)
	docker(ctx, "volume", "rm", "--force", name) // of a run that was cut
	if _, err := docker(ctx, "volume", "create", name); err != nil {
		return failed("install", err)
	}
	if r := b.half(ctx, "install", name, a); r.Error != "" {
		return r
	}
	return b.half(ctx, "start", name, a, "--network", "none")
}

func (b box) half(ctx context.Context, part, name string, a contract.ListedAgent, more ...string) agentlist.Result {
	ctx, cancel := context.WithTimeout(ctx, installLimit+5*time.Minute)
	defer cancel()
	defer docker(context.WithoutCancel(ctx), "rm", "--force", name)
	out, err := docker(ctx, slices.Concat([]string{"run", "--rm", "--init", "--name", name, "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--pids-limit", "1000", "--memory", "3g", "--volume", name + ":" + boxFolder}, more,
		[]string{string(b), "--part", part, "--only", a.Kind})...)
	if err != nil {
		return failed(part, err)
	}
	r, err := said(out)
	if err != nil {
		return failed(part, err)
	}
	return r
}

// said is the result that a container gave. The agent ran in there as the same user as the test, so it can have written that
// itself: it says nothing of another agent, and no way to sign in that would move the program is taken from it.
func said(out []byte) (agentlist.Result, error) {
	var r struct {
		agentlist.Result
		Passed bool `json:"passed"`
	}
	if err := json.Unmarshal(out, &r); err != nil || r.Passed != (r.Error == "") {
		return r.Result, errors.New("the container gave no result")
	}
	r.SignIn = slices.DeleteFunc(r.SignIn, func(w contract.ListedSignIn) bool {
		return !profiles.UsableSignIn(w) || w.Type == contract.SignInCommand
	})
	return r.Result, nil
}

// docker runs one command of Docker. Its error is Docker's last line.
func docker(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	var words bytes.Buffer
	cmd.Stderr = &words
	out, err := cmd.Output()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(words.String()), "\n")
		err = errors.New(lines[len(lines)-1] + " (" + err.Error() + ")")
	}
	return out, err
}
