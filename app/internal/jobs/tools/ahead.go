package tools

import (
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// What a start says of the files that the target does not get, or not for certain (jobs.md §14.3).

// goes says once with each start which files it takes along: a command that needs a folder beside it fails there, or finds an old one.
func (f Folder) goes() string { return "The folder " + f.Name + " goes along, nothing beside it." }

// goes are the sentences about what does not go along, and the entries that the target puts in front of the output: what somebody left
// out with an ignore file is said here alone. bigToo: files that git ignores have a way of their own.
func (s *start) goes(got contract.FlushResponse, bigToo bool) (says []string, stays []contract.HomeFiles) {
	if out := pathsOutside(s.ask, s.folder); len(out) > 0 {
		var names []string
		for _, p := range out[:min(len(out), contract.FlushPendingMax)] {
			names = append(names, nameOf(p))
		}
		if more := len(out) - len(names); more > 0 {
			names = append(names, strconv.Itoa(more)+" more")
		}
		says = append(says, and(names)+many(int64(len(out)), " is", " are")+" outside of "+s.folder.Name+", so nobody looked whether "+s.v.machine.Name+" has the same files there.")
	}
	for _, h := range got.Stays {
		switch {
		case h.Why != contract.HomeIgnored:
			stays = append(stays, h)
			says = append(says, line(statustext.AtHome(h, "this computer", nameOf), statustext.AtHomeWayOut(h.Why)))
		case !bigToo:
			says = append(says, statustext.AtHome(h, "this computer", nameOf))
		}
	}
	return says, stays
}

var (
	wordEnds  = regexp.MustCompile("[\\s\"'`=;&|()<>,{}\\[\\]]+")
	drive     = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
	inQuotes  = regexp.MustCompile(`"[^"\n]+"|'[^'\n]+'`)
	fullPath  = regexp.MustCompile(`^(/[^/]+/|~(/|$)|[A-Za-z]:/)`)
	ofSystems = regexp.MustCompile(`^/(bin|dev|etc|lib|lib64|opt|proc|run|sbin|sys|usr)/`) // every machine has its own
)

// pathsOutside are the paths in the words of a command that lead out of its project to something that is there on this computer.
func pathsOutside(a RunAsk, f Folder) (out []string) {
	home, _ := os.UserHomeDir()
	below := strings.FieldsFunc(strings.TrimPrefix(f.Cwd, f.Project), func(r rune) bool { return r == '/' })
	top := filepath.Join(f.Dir, strings.Repeat("../", len(below)))
	text := strings.Join(append([]string{a.Command}, a.Words...), " ")
	var words []string
	for _, w := range wordEnds.Split(text, -1) {
		if drive.MatchString(w) {
			words = append(words, w)
		} else { // PYTHONPATH=../common:src, -v ../common:/data
			words = append(words, strings.Split(w, ":")...)
		}
	}
	for _, w := range append(inQuotes.FindAllString(text, -1), a.Words...) { // a path with a space, as in the name of a person's folder
		if w = strings.Trim(w, `"'`); strings.Contains(w, " ") {
			words = append(words, w)
		}
	}
	for _, word := range words {
		p := strings.ReplaceAll(word, `\`, "/")
		var at string
		switch {
		case ofSystems.MatchString(p):
			continue
		case strings.HasPrefix(p, "~"):
			at = filepath.Join(home, strings.TrimPrefix(p, "~"))
		case fullPath.MatchString(p):
			at = p
		case slices.Contains(strings.Split(p, "/"), ".."):
			at = filepath.Join(f.Dir, filepath.FromSlash(p))
		default:
			continue
		}
		at, err := filepath.EvalSymlinks(at)
		if err != nil {
			continue
		}
		if in, err := filepath.Rel(top, at); (err != nil || !filepath.IsLocal(in)) && !slices.Contains(out, word) {
			out = append(out, word)
		}
	}
	return out
}

// olderAgain is how a person starts the same command with the files that are there; "" when only he can quote it.
// results are those that he named, as he named them.
func olderAgain(a RunAsk, results []string, m Machine) string {
	if !m.typed || len(a.Words) == 0 || slices.ContainsFunc(slices.Concat([]string{m.Name}, results, a.Words), func(w string) bool { return !plainWord.MatchString(w) }) {
		return ""
	}
	flags := " --older-files"
	if a.WithoutEnv {
		flags += " --without-env"
	}
	if a.Live {
		flags += " --live"
	}
	for _, p := range results {
		flags += " --results=" + p
	}
	return "lunafold run" + flags + " " + m.Name + " -- " + strings.Join(a.Words, " ")
}

// bringsBack is what brings the files back that were deleted on a machine alone (state.md §18.7). They keep a start there from running, so
// it has to go past that.
func (m Machine) bringsBack() string {
	if !m.typed {
		return "call run with the command lunafold sync reject and older_files: true, when the owner says so."
	}
	name := strconv.Quote(m.Name) // quotes that every shell reads
	if plainWord.MatchString(m.Name) {
		name = m.Name
	} else if shortName(m.Name) != m.Name {
		name = "<machine>"
	}
	return "lunafold run --older-files " + name + " -- lunafold sync reject"
}

// olderWays are the two ways on for a start that ended since newer files wait on the target for another command (jobs.md §13.11), or since
// many are gone there alone. text is what the target said, which begins with the name of that command. They stand on lines of their own: each
// ends with what is typed.
func (v view) olderWays(text string) string {
	if strings.HasPrefix(text, v.machine.Name+" deleted ") {
		older := "call run again with older_files: true."
		if v.machine.typed {
			older = cmp.Or(v.older, "run it again with --older-files.")
		}
		return "\nTo run without them: " + older + "\nTo bring them back there: " + v.machine.bringsBack()
	}
	if !v.machine.typed {
		return "\nTo run with the older files, call run again with older_files: true. To let the edits in, end that command with stop_job, when the owner says so."
	}
	older := "\nTo run with the older files, run it again with --older-files."
	if v.older != "" {
		older = "\nTo run with the older files: " + v.older
	}
	stop := "lunafold jobs"
	if name, _, ok := strings.Cut(text, " runs on "); ok && name != "" && shortName(name) == name {
		stop = "lunafold jobs stop " + strconv.Quote(name)
	}
	return older + "\nTo let the edits in: " + stop
}
