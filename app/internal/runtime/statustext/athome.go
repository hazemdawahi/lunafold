package statustext

import (
	"strings"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// AtHome is the sentence about files that never leave a computer (config.md §3), with their names as name writes them. where is that
// computer: "this computer", or its name on another one.
func AtHome(h contract.HomeFiles, where string, name func(string) string) string {
	var names []string
	for _, p := range h.Files {
		names = append(names, name(p))
	}
	one := h.Count <= 1
	list := strings.Join(names, ", ")
	if more := h.Count - int64(len(names)); more > 0 {
		list += " and " + Number(more) + " more"
	} else if n := len(names); n > 1 {
		list = strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	stay := list + map[bool]string{true: " stays on ", false: " stay on "}[one] + where
	pick := func(single, several string) string {
		if one {
			return single
		}
		return several
	}
	switch h.Why {
	case contract.HomePrivate:
		return stay + ", since " + pick("its name says that it can hold a key or a password.", "their names say that they can hold keys or passwords.")
	case contract.HomeValues:
		return stay + ", since " + pick("git tracks it, it is no plain text file, or it needs a yes for its own folder.", "git tracks them, they are no plain text files, or they need a yes for their own folder.")
	case contract.HomeLink:
		return "What is behind " + list + " stays on " + where + ", since " + pick("the link leads", "the links lead") + " to a place that does not go along."
	case contract.HomeElsewhere:
		return stay + ", since Windows keeps " + pick("it", "them") + " at another place, such as another disk or OneDrive. Your other machines can have an older one."
	case contract.HomeLeft:
		return stay + ", since git ignored " + pick("it", "them") + " in a folder that another machine renamed or deleted."
	case contract.HomeServer:
		return stay + ", since a database server keeps its files " + pick("there.", "in them.")
	case contract.HomeIgnored:
		return "Ignored files stay on " + where + ": " + list + "."
	}
	return stay + "."
}

// AtHomeWayOut is what the owner can do about it, "" for nothing.
func AtHomeWayOut(why contract.HomeWhy) string {
	switch why {
	case contract.HomePrivate:
		return "What a command needs of it belongs in .env, whose values go along encrypted. If git tracks it, your other machines have it as it was last committed."
	case contract.HomeValues:
		return "See why: lunafold values send"
	case contract.HomeLink, contract.HomeElsewhere:
		return "Put the files themselves there, then they go along."
	case contract.HomeLeft:
		return "Move what you still need into a project."
	case contract.HomeServer:
		return "To have its data elsewhere, let the database write a dump into the folder."
	}
	return ""
}

// LetSync is the command that lets the first file of a list go to the person's other computers although its name looks like a secret's;
// "" for every other list. It asks for the person's yes. Only `lunafold status` says it: an agent has no use for it.
func LetSync(h contract.HomeFiles, space string) string {
	if h.Why != contract.HomePrivate || len(h.Files) == 0 {
		return ""
	}
	file := h.Files[0]
	if strings.ContainsFunc(file, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" ._-/", r)
	}) {
		file = "<file>" // a shell or the pattern would read it in another way
	}
	return "If it holds no secret, it can go to your other computers: lunafold spaces allow-secret " + Safe(space) + " '" + file + "'"
}
