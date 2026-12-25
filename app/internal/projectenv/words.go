package projectenv

import (
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// Words is what a project needs, for the person: "Node 22, packages (npm), Postgres".
func Words(n Needs) string {
	var all []string
	add := func(what string) {
		if !slices.Contains(all, what) {
			all = append(all, what)
		}
	}
	for _, u := range n.Units {
		add(toolName(u.Language, u.Asked))
		add("packages (" + string(u.Manager) + ")")
	}
	for _, s := range n.Services {
		add(s.Kind.Title())
	}
	if n.Setup {
		add("setup script")
	}
	return machine.Line(strings.Join(all, ", "))
}

// In names the folder of a step in a sentence: " in web", "" for the project's own.
func In(s Step) string { return in(s.Folder) }
