package daemon

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/winstart"
)

// PCFacts are what `lunafold doctor` looks at on a Windows PC only (agents.md §4.6).
type PCFacts struct {
	NoGit   bool     // Git for Windows is not on the PATH that the daemon started with
	NoTask  bool     // the scheduled task that starts Lunafold is missing (D-860)
	Names   []string // entries of other devices that Windows cannot hold (D-423)
	Scripts []string // scripts with Windows line ends (D-859)
	// NoCommands is why this PC takes no commands of the owner's other computers (jobs.md §13.1); nil: it does.
	NoCommands *contract.DoctorCheck
}

// pcFacts asks this PC; nil on every other system.
func (d *Daemon) pcFacts(ctx context.Context) *PCFacts {
	if runtime.GOOS != "windows" {
		return nil
	}
	_, err := exec.LookPath("git")
	f := &PCFacts{NoGit: err != nil, Names: refusedNames(d.Node.Syncer.Warnings()), NoCommands: d.takesWhy}
	tctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
	defer cancel()
	there, err := winstart.HasTask(tctx)
	f.NoTask = err == nil && !there
	if s, ok := d.Node.Syncer.(interface {
		ScriptsWithCRLF(ctx context.Context, ns string) []string
	}); ok {
		ctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
		defer cancel()
		for _, sp := range d.spaces() {
			f.Scripts = append(f.Scripts, s.ScriptsWithCRLF(ctx, sp.SpaceID)...)
		}
	}
	return f
}

// refusedNames are the paths that stay on the other devices since Windows takes no such name.
func refusedNames(warnings []contract.Warning) []string {
	var out []string
	for _, w := range warnings {
		rule, _ := w.Details["rule"].(string)
		if p, _ := w.Details["path"].(string); w.Code == contract.WarnUnsafePath && strings.HasPrefix(rule, "windows_") && p != "" {
			out = append(out, p)
		}
	}
	return out
}

// checks is one line and one fix for each thing that is wrong; what is right needs no line.
func (f *PCFacts) checks() []contract.DoctorCheck {
	if f == nil {
		return nil
	}
	var out []contract.DoctorCheck
	warn := func(id, msg, fix string) {
		out = append(out, contract.DoctorCheck{ID: id, Severity: "warn", Message: msg, Fix: &fix})
	}
	if f.NoGit {
		warn("git", "Lunafold finds no Git for Windows: git and hooks written for a Unix shell do not work in its sessions", "winget install --id Git.Git -e, then sign out of Windows and in again")
	}
	if f.NoTask {
		warn("startup", "Lunafold's scheduled task is missing: started from a terminal, Lunafold can end with that terminal", "run lunafold startup add. Where this PC allows no tasks, Lunafold still starts when you sign in")
	}
	if len(f.Names) > 0 {
		it := "it"
		if len(f.Names) > 1 {
			it = "them"
		}
		warn("names", statustext.List(f.Names)+" cannot be on this PC, since Windows takes no such name. A git commit of everything here takes "+it+" out of the repository", "rename "+it+" on the computer or server that has "+it)
	}
	if len(f.Scripts) > 0 {
		warn("line_ends", andMore(f.Scripts)+" has Windows line ends (CRLF) and does not run on Linux", "save it with LF line ends")
	}
	if f.NoCommands != nil {
		out = append(out, *f.NoCommands)
	}
	return out
}

// andMore names the first of paths and how many others there are.
func andMore(paths []string) string {
	if len(paths) == 1 {
		return paths[0]
	}
	return fmt.Sprintf("%s (and %d more)", paths[0], len(paths)-1)
}
