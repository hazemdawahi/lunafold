package manager

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Standing is how an agent stood when its device last wrote it down: for the command line and doctor, which run beside the
// daemon or the runner.
type Standing struct {
	Kind    string
	Name    string
	State   contract.AgentState
	Problem contract.AgentProblem
	// Program is what starts the agent.
	Program string
}

// Standings are the agents that the device with this state folder keeps, in the owner's order.
func Standings(state string) (out []Standing) {
	for _, r := range readFile(state).Agents {
		s := Standing{Kind: r.Kind, Name: r.Name, State: r.State, Problem: r.Problem}
		if s.Name == "" {
			s.Name = nameOf(r.Kind)
		}
		if len(r.Argv) > 0 {
			s.Program = r.Argv[len(r.Argv)-1]
		}
		out = append(out, s)
	}
	return out
}

// String is how the agent stands, in words.
func (s Standing) String() string {
	switch s.State {
	case contract.AgentReady:
		return "ready"
	case contract.AgentInstalling:
		return "Lunafold sets it up"
	case contract.AgentNeedsSignIn:
		return "sign in with: lunafold agent login " + s.Kind
	}
	switch s.Problem {
	case contract.ProblemNoBuild:
		return "it does not run on this system"
	case contract.ProblemOutdated:
		return "it needs a newer Lunafold on this device"
	case contract.ProblemNodeMissing:
		return "it needs a newer Node.js on this device"
	case contract.ProblemDiskFull:
		return "the disk is full"
	case contract.ProblemDownloadFailed:
		return "the download did not work, Lunafold tries again"
	case contract.ProblemNoAnswer:
		return "it does not answer, Lunafold tries again"
	case contract.ProblemWrongVersion:
		return "it is another version than the one Lunafold installed"
	case contract.ProblemProgramTooOld:
		return "your own version is too old"
	case contract.ProblemProgramTooNew:
		return "your own version is newer than this Lunafold knows"
	case contract.ProblemNoMode:
		return "it has no mode in which it asks you first"
	case contract.ProblemOwnFileWrong:
		return "its file is wrong: `lunafold doctor` says why"
	case contract.ProblemSignInFailed:
		return "the sign-in did not work"
	}
	return "it did not start, Lunafold tries again"
}

func nameOf(kind string) string {
	if p, ok := profileOf(kind); ok {
		return p.Name
	}
	return kind
}

// ProfileHere is the profile of an agent on the device of these folders, also of one the person added.
func ProfileHere(f Folders, kind string) (contract.AgentProfile, bool) {
	if p, ok := profileOf(kind); ok {
		return p, true
	}
	if f.Own != "" {
		ps, _ := profiles.Load(f.Own, agentstate.DetectSecret)
		for _, p := range ps {
			if p.Own != nil && p.Kind == kind {
				return p, true
			}
		}
	}
	return contract.AgentProfile{}, false
}

// OwnFileProblems says what is wrong with the person's own files, by file.
func OwnFileProblems(f Folders) []profiles.Problem {
	if f.Own == "" {
		return nil
	}
	_, wrong := profiles.Load(f.Own, agentstate.DetectSecret)
	return wrong
}

// Open returns an agent as the device of o set it up, for a sign-in in this process. o needs no Node.
func Open(o Options, kind string) (*Adapter, error) {
	if p, known := ProfileHere(o.Folders, kind); known {
		for _, r := range readFile(o.State).Agents {
			if r.Kind == kind && len(r.Argv) > 0 && r.Stamp == stamp(p) {
				return newAdapter(o, p, program{r.Argv, r.Copied})
			}
		}
	}
	return nil, contract.Errorf(contract.CodeInvalidState, "%s is not set up on this device yet", nameOf(kind))
}

// KeysFrom reads the keys that the owner gave for an agent from store, each time anew, so that a new one counts at the next
// start. keep hears of them first: they are secrets of this device.
func KeysFrom(store contract.SecretStore, keep func([]string)) func(ctx context.Context, p contract.AgentProfile) map[string]string {
	return func(ctx context.Context, p contract.AgentProfile) map[string]string {
		out := map[string]string{}
		var values []string
		for _, w := range p.SignIn.Ways {
			if w.Way != "api_key" || p.Listed != nil || p.Own != nil {
				continue
			}
			if v, err := store.Get(ctx, contract.AgentKeyAccount(p.Kind, w.Env)); err == nil && w.Takes(v) {
				out[w.Env], values = v, append(values, v)
			}
		}
		if len(values) > 0 && keep != nil {
			keep(values)
		}
		return out
	}
}
