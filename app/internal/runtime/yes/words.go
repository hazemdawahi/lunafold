package yes

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// The words of a question (trust.md §13.6), worked out from the list that is here and the very text that is signed. A text
// with something that these words cannot say is refused, so no question ever says less than what is signed.

type said struct {
	title   string
	lines   []string
	yes, no string
	short   string // the yes button where the question has several of them
}

type kind int

const (
	joined     kind = iota // a computer or a server that was not there
	gone                   // a machine that is not there any more
	moreValues             // .env values of more projects
	lessValues
	moreFiles // the whole folder, for a server that had none of it
	lessFiles
	newYes  // another key for the yes of a computer
	newCode // another recovery code
	folders // where the workspace lies on a computer
	other   // anything else
)

type change struct {
	kind   kind
	m      contract.Machine // as it is after the change; one that is gone as it was
	values contract.ValuesScope
}

// changes are the differences of two lists. Whatever has no kind of its own is one change of the kind other.
func changes(old, new contract.MachineList) []change {
	var out []change
	was := map[string]contract.Machine{}
	for _, m := range old.Machines {
		was[m.ID] = m
	}
	strange := len(was) != len(old.Machines) || !reflect.DeepEqual(old.Spaces, new.Spaces)
	is := map[string]bool{}
	for _, m := range new.Machines {
		strange = strange || is[m.ID]
		is[m.ID] = true
		o, there := was[m.ID]
		if !there {
			out = append(out, change{kind: joined, m: m})
			continue
		}
		if !reflect.DeepEqual(o.Values, m.Values) {
			more, less := beyond(m.Values, o.Values), beyond(o.Values, m.Values)
			if more.All || len(more.Only) > 0 {
				out = append(out, change{moreValues, m, more})
			}
			if less.All || len(less.Only) > 0 {
				out = append(out, change{lessValues, m, less})
			}
		}
		if o.Files != m.Files {
			k := moreFiles
			if m.Files == "" {
				k = lessFiles
			}
			out = append(out, change{kind: k, m: m})
		}
		if m.Yes != nil && !reflect.DeepEqual(o.Yes, m.Yes) {
			out = append(out, change{kind: newYes, m: m})
			o.Yes = m.Yes
		}
		if m.Kind == contract.KindComputer && !maps.Equal(o.Folders, m.Folders) {
			out = append(out, change{kind: folders, m: m})
		}
		o.Values, o.Files, o.Folders = m.Values, m.Files, m.Folders
		strange = strange || !reflect.DeepEqual(o, m)
	}
	for _, m := range old.Machines {
		if !is[m.ID] {
			out = append(out, change{kind: gone, m: m})
		}
	}
	if old.Recovery != new.Recovery {
		out = append(out, change{kind: newCode})
	}
	if strange {
		out = append(out, change{kind: other})
	}
	return out
}

// beyond is what a has and b has not.
func beyond(a, b contract.ValuesScope) (out contract.ValuesScope) {
	if b.All || a.All {
		return contract.ValuesScope{All: a.All && !b.All}
	}
	for _, p := range a.Only {
		if !slices.Contains(b.Only, p) {
			out.Only = append(out.Only, p)
		}
	}
	return out
}

// strict reads one JSON text into v and refuses a field that this version does not know: it could not say what that means.
func strict(text string, v any) error {
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return signing.ErrUpdate
	}
	if _, err := d.Token(); err != io.EOF {
		return signing.ErrUpdate
	}
	return nil
}

func words(old contract.MachineList, me string, purpose contract.SignedPurpose, text string) (said, error) {
	switch purpose {
	case contract.PurposeList:
		var l contract.MachineList
		if err := strict(text, &l); err != nil {
			return said{}, err
		}
		if l.N != old.N+1 || l.Before == "" {
			return said{}, ErrChanged
		}
		cs := changes(old, l)
		// Each list says where the workspace lies on the computer that makes it. That is one more line, never a question.
		var more []string
		cs = slices.DeleteFunc(cs, func(c change) bool {
			if c.kind == folders && c.m.ID == me {
				for _, dir := range slices.Sorted(maps.Values(c.m.Folders)) {
					more = append(more, "This computer's folder is "+name(dir)+".")
				}
				return true
			}
			return false
		})
		if len(cs) == 0 || slices.ContainsFunc(cs, func(c change) bool { return c.kind == other || c.kind == folders }) {
			return said{}, fmt.Errorf("this list of machines holds a change without words, so Lunafold does not ask for a yes. Nothing was changed")
		}
		if len(cs) == 1 {
			w := ask(cs[0], me)
			w.lines = append(w.lines, more...)
			return w, nil
		}
		w := said{title: "Change what your machines may do?", yes: "Yes, all of it", no: "No"}
		for _, c := range cs {
			q := ask(c, me)
			w.lines = append(append(w.lines, q.title), q.lines...)
			w.short = cmp.Or(w.short, q.short) // two texts have two buttons, and each says which one it is
		}
		w.lines = append(w.lines, more...)
		return w, nil
	case contract.PurposeDeletes:
		var d Deletes
		if err := strict(text, &d); err != nil {
			return said{}, err
		}
		i := slices.IndexFunc(old.Spaces, func(s contract.ListSpace) bool { return s.ID == d.SpaceID })
		if i < 0 || d.Count < 1 || !hashForm.MatchString(d.Sha256) {
			return said{}, fmt.Errorf("these deletes are of no folder that you linked. Nothing was changed")
		}
		return said{title: fmt.Sprintf("Delete %s on all your machines?", files(d.Count)),
			lines: []string{theyAreIn(name(old.Spaces[i].Name))},
			yes:   "Delete them", no: "Bring them back"}, nil
	}
	if purpose == contract.PurposeHere {
		return hereWords(old, text)
	}
	return said{}, fmt.Errorf("a yes is never given for %q", purpose)
}

func theyAreIn(where string) string {
	return fmt.Sprintf("They are in %s. Older versions stay for %d days.", where, contract.HistoryRetentionDays)
}

// Deletes is the text of a yes to many deletes (state.md §18.7). Sha256 names each of them.
type Deletes struct {
	SpaceID string `json:"spaceId"`
	Count   int64  `json:"count"`
	Sha256  string `json:"sha256"`
}

var hashForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

func files(n int64) string {
	if n == 1 {
		return "1 file"
	}
	return number(n) + " files"
}

func ask(c change, me string) said {
	n := name(c.m.Name)
	switch c.kind {
	case joined:
		if c.m.Kind == contract.KindComputer {
			w := said{title: "Let " + n + " in?", yes: "Yes, let it in", no: "No",
				lines: []string{"It gets your projects and their .env values, and can start commands on your machines."}}
			if !c.m.Values.All {
				w.lines[0] = "It gets your projects, and can start commands on your machines. It gets " + values(c.m.Values) + "."
			}
			return w
		}
		w := said{title: "Add " + n + "?", yes: "Add " + n, no: "No"}
		if c.m.Files == contract.FilesAll {
			w.lines = append(w.lines, "It gets your whole folder. What runs there can change your files. Projects that you keep on one computer stay out.")
		} else {
			w.lines = append(w.lines, "It gets none of your files.")
		}
		w.lines = append(w.lines, "It gets "+values(c.m.Values)+".")
		return w
	case gone:
		w := said{title: "Remove " + n + "?", yes: "Remove " + n, no: "Keep it",
			lines: []string{"It gets nothing new, and nothing that it sends counts any more. The files that it has stay on it."}}
		if c.m.Kind == contract.KindServer {
			w.lines = append(w.lines, "The .env values that you gave it are taken out there when it is on.")
		}
		return w
	case moreValues:
		w := said{title: "Let " + n + " use " + values(c.values) + "?", yes: "Allow it", no: "No", short: "Only " + projects(c.values),
			lines: []string{"Everything that runs on " + n + " can read them."}}
		if c.values.All {
			w.short = "All my .env values"
		}
		return w
	case lessValues:
		return said{title: "Take " + values(c.values) + " away from " + n + "?", yes: "Take them away", no: "No"}
	case moreFiles:
		return said{title: "Give " + n + " your whole folder?", yes: "Give it the whole folder", no: "No",
			lines: []string{"What runs there can change your files. Projects that you keep on one computer stay out."}}
	case lessFiles:
		return said{title: "Give " + n + " none of your files any more?", yes: "Stop it", no: "No", lines: []string{"The files that it has stay on its disk."}}
	case newYes:
		if c.m.ID == me {
			return said{title: "Use your new key for the yes on this computer?", yes: "Use the new one", no: "No",
				lines: []string{"The old one says yes to nothing any more."}}
		}
		return said{title: "Did you make a new key for your yes on " + n + " just now?", yes: "Yes, I did", no: "No",
			lines: []string{"Whoever has that key can add and remove machines."}}
	default: // newCode; words refuses other
		return said{title: "Use the new recovery code?", yes: "Use the new code", no: "Keep the old one",
			lines: []string{"The old code lets nobody in any more."}}
	}
}

func projects(v contract.ValuesScope) string {
	var out []string
	for _, p := range v.Only {
		out = append(out, name(p.Root))
	}
	if len(out) == 0 {
		return "all projects"
	}
	return strings.Join(out, ", ")
}

func values(v contract.ValuesScope) string {
	switch {
	case v.All:
		return "all your .env values" // also those of a folder that is no project
	case len(v.Only) == 0:
		return "no .env values"
	}
	return "the .env values of " + projects(v)
}

// notYou stands before the name in the words that say how to take a machine off.
const notYou = " Not you? Type: lunafold remove "

// typed is the name of a machine as a person types it. A list has only names of letters, digits, spaces, - and _ (trust.md §3.1).
func typed(name string) string {
	name = strings.ReplaceAll(clean(name), `"`, "")
	if strings.Contains(name, " ") {
		return `"` + name + `"`
	}
	return name
}

// News are the words for each change that another computer made to the list (trust.md §11.4); by signed the new one.
func News(old, new contract.MachineList, by string) []string {
	byCode, on := by == contract.ByRecovery, "another computer"
	for _, m := range slices.Concat(old.Machines, new.Machines) {
		if m.ID == by {
			on = m.Name
			break
		}
	}
	if byCode {
		on = "a computer with the recovery code"
	}
	off := notYou + typed(on)
	if byCode {
		off = " Not you? Make a new recovery code: lunafold yes --new-code"
	}
	on = name(on)
	words := map[string]bool{}
	var out []string
	for _, c := range changes(old, new) {
		n, line := name(c.m.Name), ""
		switch c.kind {
		case joined:
			switch {
			case c.m.Kind == contract.KindServer:
				line = n + " was added on " + on + "." + notYou + typed(c.m.Name)
			case byCode:
				line = n + " joined with the recovery code." + notYou + typed(c.m.Name)
			default:
				line = n + " joined." + notYou + typed(c.m.Name)
			}
		case gone:
			line = n + " was removed on " + on + "."
		case moreValues:
			line = n + " may now use " + values(c.values) + "."
		case moreFiles:
			line = n + " now gets your whole folder."
		case lessValues, lessFiles:
			line = n + " may do less now."
		case folders:
			if c.m.ID == by {
				continue // its own, with whatever else it changed
			}
			line = "The list of machines was changed on " + on + "." + off
		case newYes:
			line = n + " has a new key for your yes." + notYou + typed(c.m.Name)
		case newCode:
			line = "A new recovery code was made on " + on + ". The old one lets nobody in any more." + off
		default:
			line = "The list of machines was changed on " + on + "." + off
		}
		if !words[line] {
			words[line], out = true, append(out, line)
		}
	}
	return out
}

var plain = regexp.MustCompile(`^[\p{L}\p{N}._/~-]+( [\p{L}\p{N}._/~-]+){0,3}$`)

// Name is a name of outside for words that this package does not write.
func Name(s string) string { return name(s) }

// name shows a name as a name: in quotes when it could pass for a sentence, without what a terminal acts on.
func name(s string) string {
	s = clean(s)
	if plain.MatchString(s) && !strings.HasSuffix(s, ".") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, "'") + `"`
}
