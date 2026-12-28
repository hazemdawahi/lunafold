package firstlook

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// askAgents asks every agent that is on (AgentProfile.On) and here, each for itself: one that hangs holds up no other, and is there
// as unknown. all is false when it is not known for some agent whether it is here. spaces are the folders whose programs are
// not the person's.
func askAgents(look, answer context.Context, o Options, spaces []string) (out []contract.LookAgent, all bool) {
	type asked struct {
		i     int
		agent *contract.LookAgent
	}
	var on []int
	for i, p := range o.Profiles {
		// On a PC no agent of the level basic runs yet (D-434), so setup promises none.
		if p.On() && (o.Goos != "windows" || p.Level == contract.AgentLevelFull) {
			on = append(on, i)
		}
	}
	found := make([]*contract.LookAgent, len(o.Profiles))
	all = each(answer, on, func(i int) asked { return asked{i, askAgent(look, o, o.Profiles[i], spaces)} },
		func(a asked) { found[a.i] = a.agent })
	out = []contract.LookAgent{}
	for _, a := range found {
		if a != nil {
			out = append(out, *a)
		}
	}
	return out, all
}

// askAgent returns nil for an agent that is not on this computer.
func askAgent(look context.Context, o Options, p contract.AgentProfile, spaces []string) *contract.LookAgent {
	scan := func(ctx context.Context, p contract.AgentProfile) (none profiles.Found) {
		s := profiles.NewScanner(o.env("PATH"), func() []string { return spaces }, contract.SystemClock)
		if found := s.Scan(ctx, []contract.AgentProfile{p}); len(found) > 0 {
			return found[0]
		}
		return none
	}
	where := p
	where.Find.VersionArgs = nil // so nothing is started
	program := scan(look, where).Path
	if program != "" && o.Goos == "windows" {
		program, _ = profiles.Program(p.Kind, o.env("PATH"), spaces) // what the daemon starts, so never a .cmd (D-866)
	}
	if program == "" {
		return nil
	}
	command := filepath.Base(program)
	if o.Goos == "windows" {
		command = strings.TrimSuffix(command, filepath.Ext(command))
	}
	a := &contract.LookAgent{Kind: p.Kind, Name: p.Name, Command: command, State: contract.LookUnknown}

	// A program that hangs is stopped with its children before the look ends.
	end, _ := look.Deadline()
	probe, stop := context.WithDeadline(look, end.Add(probeFor-lookFor))
	defer stop()
	found, ok := try(look, func() profiles.Found { return scan(probe, p) })
	if !ok || found.Version == "" {
		return a
	}
	a.Version = &found.Version
	if found.TooOld {
		a.State, a.MinVersion = contract.LookTooOld, &p.Find.MinVersion
		return a
	}
	if p.SignIn.Status == nil || o.SignedIn == nil {
		return a
	}

	// The agent may renew its sign-in while it is asked, and one that is stopped then can lose it (agent-profiles.md §2.2). So
	// nobody stops it: the look only does not wait any longer.
	type answer struct {
		signedIn bool
		err      error
	}
	says, ok := try(look, func() answer {
		signedIn, err := o.SignedIn(p, program)
		return answer{signedIn, err}
	})
	switch {
	case !ok || says.err != nil:
	case says.signedIn:
		a.State = contract.LookSignedIn
	default:
		a.State = contract.LookSignedOut
		for _, way := range p.SignIn.Ways {
			if way.Way == "own_login" && slices.Contains(way.On, contract.DeviceLaptop) {
				a.SignIn = &contract.LookSignIn{Program: program, Args: append([]string{}, way.Args...)}
				break
			}
		}
	}
	return a
}
