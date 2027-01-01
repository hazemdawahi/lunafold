package statustext

import (
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ServerState is what the hub says of one server: kinds and numbers (files-api.md §12). A text or a name of a file in it is never shown.
type ServerState struct {
	Warnings []contract.Warning
	// Refused is how many files the hub did not take from it.
	Refused int64
	// Guards are its changes that the hub holds.
	Guards []contract.GuardConfirmation
}

// manyLines is how many lines there are of one kind, or about one server.
const manyLines = 3

// ServerSays are the lines about one server for the person at a computer, the same in `lunafold status`, in `lunafold machines` and at the
// icon. name is that of the signed list, and typed is the same as a shell takes it.
func ServerSays(name, typed string, s ServerState) (lines []string) {
	name = Safe(name)
	there := "lunafold run " + typed + " -- lunafold "
	for _, g := range s.Guards {
		if g.State != contract.GuardPending || !isConfirmationID(g.ConfirmationID) {
			continue
		}
		did, again := name+" changed "+Count(countOf(g.ChangeCount), "file", "files")+" at once", "Keep the older text"
		if g.Reason != contract.GuardMassChange {
			did, again = BigDelete(name)+": it deleted "+Count(g.DeleteCount, "file", "files"), "Bring "+oneOr(g.DeleteCount, "it", "them")+" back"
		}
		lines = append(lines, did+". Your hub holds that until your yes: "+quoted("lunafold sync confirm "+g.ConfirmationID)+". "+again+": "+quoted("lunafold sync reject "+g.ConfirmationID))
	}
	var deletes, unused, full, stay int64
	for _, w := range s.Warnings {
		count := max(number(w.Details["count"]), 1)
		switch rule, reason := w.Details["rule"], w.Details["reason"]; {
		case w.Code == contract.WarnChangeNotUsed && reason == WaitingDeletes:
			deletes += count
		case w.Code == contract.WarnChangeNotUsed && reason != nil && reason != "replaced" && reason != "not_compared" && reason != "opened":
			unused += count
		case w.Code == contract.WarnUnsafePath && rule == "disk_full":
			full += count
		case w.Code == contract.WarnUnsafePath, w.Code == contract.WarnInvalidName, Secret(w):
			stay++
		}
	}
	if deletes > 0 {
		lines = append(lines, BigDelete(name)+": it deleted "+Count(deletes, "file", "files")+". Your other machines still have "+oneOr(deletes, "it", "them")+
			". To delete "+oneOr(deletes, "it", "them")+" there too, delete "+oneOr(deletes, "it", "them")+" on a computer. To bring "+oneOr(deletes, "it", "them")+
			" back, type in a project: "+BringBack(typed))
	}
	if full > 0 {
		lines = append(lines, "The disk of "+name+" is full: "+Count(full, "file waits", "files wait")+" for room. Make room there, and "+oneOr(full, "it comes.", "they come."))
	}
	if stay += s.Refused; stay > 0 {
		lines = append(lines, Count(stay, "file does", "files do")+" not sync on "+name+". To see which, type in a project: "+there+"status")
	}
	if unused > 0 {
		lines = append(lines, name+" did not use "+Count(unused, "change", "changes")+" from your hub. To see why, type in a project: "+there+"status")
	}
	if more := len(lines) - manyLines; more > 0 {
		lines = append(lines[:manyLines:manyLines], "And "+Number(int64(more))+" more about "+name+". To see all, type in a project: "+there+"status")
	}
	return lines
}

// BringBack is what a person types to bring back what was deleted on a server alone, whose name a shell takes as typed. A start in that
// project is refused while the deletes wait, but for one that takes older files (jobs.md §13.11).
func BringBack(typed string) string {
	return "lunafold run --older-files " + typed + " -- lunafold sync reject"
}

// BigDelete says where many deletes wait, as the hub's page does.
func BigDelete(where string) string { return "A big delete waits on " + where }

// quoted is a command inside a sentence: whoever copies it does not take the full stop along.
func quoted(command string) string { return `"` + command + `"` }

func countOf(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

func isConfirmationID(s string) bool {
	id, ok := strings.CutPrefix(s, contract.IDPrefixConfirmation)
	return ok && contract.IsULID(id)
}

func oneOr(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
