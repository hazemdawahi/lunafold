package profiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// SignedIn asks an agent whether it is signed in on this device (agent-profiles.md §2.1). argv is its program and env what
// the agent itself would get, with HOME: root's runner asks as the owner of that folder. The exit status or the JSON of its
// status command answers, never its text, which can show a part of a key: no error here repeats it. An agent without that
// command is signed in when env holds a key for one of its ways. One the person added and one of the list cannot be asked:
// they count as signed in until they refuse a start.
func SignedIn(ctx context.Context, p contract.AgentProfile, argv, env []string) (contract.AgentAuthStatus, error) {
	st := contract.AgentAuthStatus{Agent: p.Kind, Kind: contract.AuthNone, Warnings: []contract.WarningCode{}, CheckedAt: time.Now().UnixMilli()}
	env, key := usableKeys(p, env)
	var err error
	switch status := p.SignIn.Status; {
	case p.Own != nil || p.Listed != nil:
		st.OK = true
	case status == nil:
		st.OK = key
	case len(argv) == 0:
		err = errors.New("the program is not here")
	default:
		st.OK, err = askStatus(ctx, status.SignedIn, p.SignIn.RefusedProviders, slices.Concat(argv, status.Args), env)
	}
	if err != nil {
		return st, contract.Errorf(contract.CodeInternal, "%s does not say whether it is signed in: %v", p.Name, err)
	}
	switch {
	case st.OK && key:
		st.Kind = contract.AuthAPIKey
	case st.OK:
		st.Kind = contract.AuthOther
	}
	return st, nil
}

// Authenticate signs in to an agent by one of its ways of the type agent: it sends ACP's authenticate once, on a connection
// of its own, and waits for at most agentSignInTimeoutMs. The agent does the rest, such as opening a page. Why it refuses goes
// to o.Log, where the person reads it: it can be the link that he has to open. The error does not have it. Whether a session
// opens now, Hello says.
func Authenticate(ctx context.Context, o HelloOptions, methodID string) error {
	ctx, cancel := context.WithTimeout(ctx, contract.AgentSignInTimeoutMs*time.Millisecond)
	defer cancel()
	c, err := connect(ctx, o)
	if err != nil {
		return err
	}
	if err = c.initialize(o.Version, &HelloResult{}); err == nil {
		_, err = c.call("authenticate", map[string]any{"methodId": methodID})
	}
	c.close(true) // first, so that all that it printed stands before why it refuses
	if no, ok := errors.AsType[*contract.ACPError](err); ok {
		more := string(no.Data)
		_ = json.Unmarshal(no.Data, &more) // most say it as a text
		_, _ = fmt.Fprintln(c.log, strings.TrimSpace(no.Message+" "+more))
		return fmt.Errorf("it refused, with error %d", no.Code)
	}
	return err
}

func askStatus(ctx context.Context, how string, refused, argv, env []string) (bool, error) {
	switch how {
	case "exit_0":
		err := run(ctx, argv, env, nil)
		// 126 and 127 say that the program, or what it is written in, did not start.
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() > 0 && exit.ExitCode() < 126 {
			return false, nil
		}
		return err == nil, err
	case "json_not_empty":
		var out bytes.Buffer
		if err := run(ctx, argv, env, &out); err != nil {
			return false, err
		}
		type entry struct {
			ID string `json:"id"`
		}
		var entries []entry
		if json.Unmarshal(out.Bytes(), &entries) != nil {
			return false, errors.New("its answer is not the list that was expected")
		}
		// A sign-in with nothing but a provider that Lunafold never uses is none.
		return slices.ContainsFunc(entries, func(e entry) bool { return !slices.Contains(refused, e.ID) }), nil
	}
	return false, errors.New("this version cannot read its answer")
}

// usableKeys returns env without the values that none of p's ways takes, such as a plan's token in a key's variable, and
// whether it holds a key.
func usableKeys(p contract.AgentProfile, env []string) (usable []string, key bool) {
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		forKey, taken := false, false
		for _, w := range p.SignIn.Ways {
			if w.Way == "api_key" && w.Env == name {
				forKey, taken = true, taken || w.Takes(value)
			}
		}
		if !forKey || taken {
			usable, key = append(usable, kv), key || taken
		}
	}
	return usable, key
}

// run runs one of an agent's own short commands. It starts in the root folder, which holds no project: OpenCode's status
// command runs the plugins of the folder it starts in and of every folder above. The error does not have the command's text.
func run(ctx context.Context, argv, env []string, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, contract.AgentProbeTimeoutMs*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = filepath.VolumeName(argv[0]) + string(filepath.Separator)
	cmd.Env = append(slices.Clone(env), "PWD="+cmd.Dir)
	cmd.Stdout = stdout
	cmd.WaitDelay = contract.AgentExitWaitMs * time.Millisecond
	inOwnGroup(cmd)
	err := asOwnerOfHome(cmd)
	if err == nil {
		err = cmd.Run()
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New("no answer in time")
	case errors.Is(err, exec.ErrWaitDelay): // it answered; a child that it left running keeps its output open
		return nil
	}
	return cause(err)
}
