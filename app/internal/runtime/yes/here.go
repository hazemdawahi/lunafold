package yes

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// hereWords are the words for what the owner allows on this computer alone (trust.md §5.1), from the very text that is signed.
func hereWords(l contract.MachineList, text string) (said, error) {
	var t contract.HereText
	if err := strict(text, &t); err != nil {
		return said{}, err
	}
	bad := errors.New("Lunafold has no words for this question, so it does not ask for a yes. Nothing was changed")
	if t.Nonce == "" || t.Kind != contract.HereJobsOn && t.Kind != contract.HereOpenPage && t.Kind != contract.HereChanges && t.Kind != contract.HereValues && !slices.ContainsFunc(l.Spaces, func(s contract.ListSpace) bool { return s.ID == t.SpaceID }) {
		return said{}, bad
	}
	from := ""
	if t.From != "" {
		from = "a machine that is not on your list any more"
		if i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == t.From }); i >= 0 {
			from = name(l.Machines[i].Name)
		}
	}
	at := name(t.Path)
	switch {
	case t.Kind == contract.HereReview && t.Path != "":
		w := said{title: "Take " + at + " from your hub?", yes: "Take it", no: "No",
			lines: []string{"Programs on this computer act on this file by themselves, so it waits for you."}}
		if from != "" {
			w.title = "Take the change of " + at + " from " + from + "?"
		}
		if t.Gone {
			w.title, w.yes = "Delete "+at+" here too?", "Delete it"
			if from != "" {
				w.lines = append([]string{"It was deleted on " + from + "."}, w.lines...)
			}
		} else {
			w.lines = append(w.lines, "To see it first, type: lunafold review")
		}
		return w, nil
	case t.Kind == contract.HereSyncAgain && t.Path != "":
		w := said{title: "Sync " + at + " again?", yes: "Sync it", no: "No", lines: []string{"It goes to your hub and to all your machines."}}
		if from != "" {
			w.lines[0] = "It goes to your hub and to all your machines but " + from + "."
		}
		return w, nil
	case t.Kind == contract.HereJobsOn:
		return said{title: "Let your other computers run commands on this computer?", yes: "Let them", no: "No",
			lines: []string{"What they start here can read and change all that you can."}}, nil
	case t.Kind == contract.HereSecret && t.Pattern != "":
		return said{title: "Sync the files that " + "\"" + strings.ReplaceAll(clean(t.Pattern), `"`, "'") + "\"" + " names?", yes: "Sync them", no: "No",
			lines: []string{"Their names look like secrets. Your hub can read them, and your other computers get them."}}, nil
	case t.Kind == contract.HereChanges && from != "" && t.Count > 0:
		files, it, them := statustext.Count(t.Count, "file", "files"), "It goes", "it"
		if t.Count > 1 {
			it, them = "They go", "them"
		}
		w := said{title: "Take the changes of " + files + " from " + from + "?", yes: "Take " + them, no: "Not now",
			lines: []string{it + " to all your machines.", fmt.Sprintf("The older text stays as a version for %d days.", contract.HistoryRetentionDays)}}
		if t.Gone {
			w.title, w.yes = "Delete "+files+" on all your machines?", "Delete "+them
			w.lines[0] = from + " deleted " + them + "."
			w.lines[1] = fmt.Sprintf("You can bring %s back for %d days.", them, contract.HistoryRetentionDays)
		}
		return w, nil
	case t.Kind == contract.HereOpenPage:
		return said{title: "Let a browser on this computer make a passkey for your page?", yes: "Let it", no: "No",
			lines: []string{"With the passkey it sees your machines, your files and your jobs, from anywhere."}}, nil
	case t.Kind == contract.HereValues:
		return said{title: "Bring your .env values to this computer?", yes: "Bring them", no: "No", lines: []string{"Others can read what is on this computer."}}, nil
	}
	return said{}, bad
}
