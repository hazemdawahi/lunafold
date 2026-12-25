package runner

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// projectNote is what the agents of this server read of their projects, in runDir (environment.md §10.6).
const projectNote = "project.md"

const noteHead = `# The projects on this server

Lunafold wrote this file and keeps it up to date. It says what is here for each project that a session ran in since
Lunafold started on this server. Read the part of your project's folder before you install or start anything.
`

// notePlain is a name of a project that may stand in the note: an agent reads it, so it is no sentence.
var (
	notePlain = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,64}$`)
	noteFrom  = regexp.MustCompile(`^[A-Za-z0-9_]{1,64} in [A-Za-z0-9._/-]{1,64}$`)
)

// note writes it as a whole. It never holds a value, a password, or the user and the database of an address.
func (p *projects) note() {
	p.noteMu.Lock()
	defer p.noteMu.Unlock()
	p.mu.Lock()
	parts := map[string]string{}
	for root, f := range p.found {
		if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) { // renamed or deleted
			delete(p.found, root)
			continue
		}
		if p.running[root] == nil && something(f.needs) {
			parts[root] = f.missing(f.lacks).part()
		}
	}
	for root, j := range p.running {
		parts[root] = j.part()
	}
	p.mu.Unlock()
	text := noteHead
	roots := make([]string, 0, len(parts))
	for root := range parts {
		roots = append(roots, root)
	}
	slices.Sort(roots)
	for _, root := range roots {
		text += "\n" + parts[root]
	}
	err := makeRunDir(p.run)
	if err == nil {
		err = config.WriteFileAtomic(filepath.Join(p.run, projectNote), []byte(text), 0o644)
	}
	if err != nil {
		p.log.Warn("the agents' note about the projects was not written", "error", logsafe.Err(err))
	}
}

// makeRunDir makes /run/lunafold, which goes with the container.
func makeRunDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.Chmod(dir, 0o755)
}

func (p project) heading() string {
	for _, name := range []string{p.root, p.folder} {
		if notePlain.MatchString(name) {
			return "## " + name + "\n\n"
		}
	}
	return "## A project whose folder has a name with other characters than letters, digits and . _ / -\n\n"
}

func (j *job) part() string {
	text := j.heading() + "Lunafold is making it ready since " + clock(j.began) + ". Do not install its packages or start its databases beside that: wait, and read this file again.\n\n"
	if j.now != "" {
		text += "- At work now: " + j.now + ".\n"
	}
	return text + "- It needs: " + cmp.Or(projectenv.Words(j.needs), "its files, which are on their way") + ".\n"
}

func clock(t time.Time) string { return t.UTC().Format("15:04 UTC") }

func (f *found) part() string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, "- "+format+"\n", a...) }
	b.WriteString(f.heading())
	if f.failed() {
		fmt.Fprintf(&b, "Lunafold made it ready at %s, but not all of it: see what is left to do.\n\n", clock(f.at))
	} else {
		fmt.Fprintf(&b, "Ready since %s.\n\n", clock(f.at))
	}
	var tools []string
	for _, t := range f.result.Tools {
		tools = append(tools, t.Name+" "+t.Version)
	}
	if len(tools) > 0 {
		line("On your PATH: %s.", strings.Join(tools, ", "))
	}
	for _, s := range f.result.Steps {
		if s.State != machine.Failed && (strings.HasPrefix(s.What, "Packages") || s.What == "Setup script") {
			line("%s%s: done.", s.What, projectenv.In(s))
		}
	}
	for _, s := range f.needs.Services {
		if !slices.Contains(f.ports, s.Port) {
			continue
		}
		from := ""
		if noteFrom.MatchString(s.From) {
			from = ", at the address of " + s.From
		}
		line("%s runs on 127.0.0.1:%d%s. The address works as it stands.", s.Kind.Title(), s.Port, from)
		if slices.Contains(f.new, s.Port) {
			line("That %s was made here and began empty: when its tables are not there, run the project's own migrations.", s.Kind.Title())
		}
	}
	if len(f.result.NotDone)+len(f.needs.Other) > 0 || f.failed() {
		b.WriteString("\nLeft to do:\n\n")
		said := strings.Join(f.result.NotDone, "\n")
		for _, s := range f.failures() {
			if !strings.Contains(said, s.What+projectenv.In(s)+":") {
				line("%s%s: %s.", s.What, projectenv.In(s), strings.TrimSuffix(s.Why, "."))
			}
		}
		for _, s := range f.result.NotDone {
			line("%s", machine.Line(s))
		}
		for _, o := range f.needs.Other {
			in := ""
			if notePlain.MatchString(o.In) {
				in = " (" + o.In + ")"
			}
			line("%s%s", machine.Line(o.What), in)
		}
	}
	if m := f.needs.Missing; len(m) > 0 {
		var names []string
		for _, one := range m[:min(len(m), contract.ProjectNamesShownMax)] {
			if one.Example {
				names = append(names, one.Name+" (the example file has a value)")
			} else {
				names = append(names, one.Name)
			}
		}
		more := ""
		if left := len(m) - len(names); left > 0 {
			more = fmt.Sprintf(" and %d more", left)
		}
		b.WriteString("\nNames in the example files without a value on this server: " + strings.Join(names, ", ") + more +
			". Only the person can give those that the project needs.\n")
	}
	return b.String()
}
