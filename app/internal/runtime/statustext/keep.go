package statustext

import (
	"fmt"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The words of a project that stays on one computer (contracts/keep-here.md), for the terminal, the menu bar and an agent.
const (
	KeepHere     = "Keep on this computer only"
	SyncAgain    = "Sync again"
	SyncIt       = "Sync it" // the menu bar's yes to AskAgain
	HubAsked     = "Asking your hub, a few seconds."
	HubSilent    = "Your hub does not answer. Try again."
	HubCopy      = "Your hub still has the old copy."
	SameName     = "Your workspace has a project of this name too."
	StaysHere    = "This project stays on this computer only."
	hereOnly     = "This computer only"
	allComputers = "All computers"
	// maxServersNamed is how many servers stand in a project's line by name.
	maxServersNamed = 2
)

// StaysOn is StaysHere for a project that another computer keeps.
func StaysOn(computer string) string { return "This project stays on " + Safe(computer) + " only." }

// PartOf is why a folder cannot be kept alone: it is a part of a repository, or a submodule in it.
func PartOf(name, repository string) string {
	return Safe(name) + " belongs to the repository " + Safe(repository) + ", so it cannot stay on this computer alone."
}

// SyncsAgain is the answer to a yes to AskAgain.
func SyncsAgain(name string) string { return Safe(name) + " syncs again." }

// Kept is what a click came to. name is the project's own, the last part of its path.
func Kept(name string, a contract.KeepAnswer) string {
	name = Safe(name)
	if why := KeepWaits(name, a.Reason, a.DeviceName); why != "" || a.State == contract.KeepRefused {
		return why // also of a click that goes on: the reason says what to do
	}
	switch {
	case a.State != contract.KeepKept:
		return "Nothing of " + name + " goes up any more. The rest follows by itself."
	case !a.HubCopy:
		return name + " stays on this computer only."
	case a.Others:
		return name + " is on this computer only now. The copies on your other machines stay there and stop syncing. " + HubCopy
	}
	return name + " is on this computer only now. " + HubCopy
}

// KeepWaits is why a click is refused, or is not at its end; "" for a reason that this version does not know.
func KeepWaits(name string, why contract.KeepReason, device string) string {
	name, device = Safe(name), Safe(device)
	if device == "" {
		device = "another machine"
	}
	switch why {
	case contract.KeepReasonSession:
		return "A session is working in " + name + " on " + device + ". Stop it first."
	case contract.KeepReasonCommand:
		return "A command is running in " + name + " on " + device + ". Wait for it or stop it first."
	case contract.KeepReasonResults:
		return "Results from " + device + " are still on their way to " + name + ". Try again when they are here."
	case contract.KeepReasonReview:
		return "A change in " + name + " waits for your yes. Answer it first."
	}
	return ""
}

// AskAgain is the one question before a project syncs again. keeper is the computer that keeps it, "" for this one.
func AskAgain(name, keeper string) string {
	but := ""
	if keeper != "" {
		but = " but " + Safe(keeper)
	}
	return Safe(name) + " goes to your hub and to all your computers" + but + ". Sync again?"
}

// NoProject and ManyProjects say why a name is not one project.
func NoProject(name, folder string) string {
	return "There is no project " + Safe(name) + " in " + folder + "."
}

func ManyProjects(name string, paths []string) string {
	return fmt.Sprintf("%d projects are called %s. Name one by its path: %s.", len(paths), Safe(name), Safe(strings.Join(paths, ", ")))
}

// MoreProjects is the last line of the menu bar's list, which has room for some of them.
func MoreProjects(n int) string { return fmt.Sprintf("%d more: lunafold projects", n) }

// Place is where a project goes, in a few words; "" where only its notes are right: a click that is not at its end, and the old name of
// a project that is private under another one.
func Place(p contract.LocalProject) string {
	if p.Stopping || p.SameName && p.Missing {
		return ""
	}
	switch p.Place {
	case contract.PlaceHere:
		return hereOnly
	case contract.PlaceElsewhere:
		return "Only on " + Safe(p.DeviceName)
	case contract.PlaceComing:
		return "On its way"
	}
	switch n := len(p.Servers); {
	case n == 0:
		return allComputers
	case n <= maxServersNamed:
		return allComputers + " + " + Safe(strings.Join(p.Servers, " + "))
	default:
		return fmt.Sprintf("%s + %d servers", allComputers, n)
	}
}

// PlaceNotes are the sentences under a project's line: why its click waits, the old copy and the same name.
func PlaceNotes(p contract.LocalProject) []string {
	var out []string
	if p.Stopping {
		out = append(out, Kept(p.Name, contract.KeepAnswer{State: contract.KeepStopping, Reason: p.Reason, DeviceName: p.ReasonDevice}))
	}
	if p.HubCopy {
		out = append(out, HubCopy)
	}
	if p.SameName {
		out = append(out, SameName)
	}
	return out
}
