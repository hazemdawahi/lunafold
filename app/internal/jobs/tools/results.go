package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// The results that a start names (jobs.md §13.12), and their words (§14.8).

// named are the results of a start as space paths, and as whoever named them reads them; or why nothing can be started with them.
func (t *There) named(ctx context.Context, f Folder, a RunAsk) (paths, shown []string, why string) {
	inside := "name a file or a folder inside of " + f.Name + " for the results, such as outputs/."
	for _, raw := range a.Results {
		p := filepath.ToSlash(strings.TrimSpace(raw))
		if strings.ContainsAny(p, "*?") {
			return nil, nil, "results are files or folders without * and ?. Write them into one folder and name that, such as outputs/."
		}
		if filepath.IsAbs(raw) {
			rel, err := filepath.Rel(a.Folder, raw)
			if err != nil || !filepath.IsLocal(rel) {
				rel, err = filepath.Rel(f.Dir, raw)
			}
			if err != nil {
				return nil, nil, inside
			}
			p = filepath.ToSlash(rel) + map[bool]string{true: "/"}[strings.HasSuffix(p, "/")]
		}
		at := path.Join("/", f.Cwd, "x")[1:]
		at = path.Join(path.Dir(at), p) // "../" can leave the folder of the command, and not the project
		if p == "" || path.IsAbs(p) || at == "." || at == ".." || strings.HasPrefix(at, "../") || at == f.Project || f.Project != "" && !strings.HasPrefix(at, f.Project+"/") {
			return nil, nil, inside
		}
		if slices.Contains(paths, at) {
			continue
		}
		name := path.Clean(p)
		if st, err := os.Stat(filepath.Join(f.Dir, filepath.FromSlash(name))); strings.HasSuffix(p, "/") || strings.HasSuffix("/"+name, "/.") || strings.HasSuffix(name, "..") || err == nil && st.IsDir() {
			name += "/"
		}
		paths, shown = append(paths, at), append(shown, name)
	}
	if len(paths) > contract.RunResultsMax {
		return nil, nil, fmt.Sprintf("a command brings at most %d results. Write them into one folder and name that.", contract.RunResultsMax)
	}
	if len(paths) == 0 {
		return nil, nil, ""
	}
	ask := contract.SyncResultsRequest{Namespace: f.SpaceID, Folder: f.Cwd, Check: true}
	for i, p := range paths {
		if strings.HasSuffix(shown[i], "/") {
			p += "/"
		}
		ask.Paths = append(ask.Paths, p)
	}
	ctx, stop := context.WithTimeout(ctx, contract.RunSmallAskMs*time.Millisecond)
	defer stop()
	res, err := t.Here.Results(ctx, ask)
	if err != nil || res.Refused == nil { // when nobody here can look now, the target does
		return paths, shown, ""
	}
	name := resultName(res.Refused.Path)
	if i := slices.Index(paths, res.Refused.Path); i >= 0 {
		name = resultName(shown[i])
	}
	switch res.Refused.Why {
	case contract.ResultPrivate:
		return nil, nil, name + " can hold a secret, so it does not travel as a result."
	case contract.ResultGit:
		return nil, nil, strings.TrimSuffix(name, "/") + " goes by itself with the project and is no result."
	case contract.ResultBuiltin:
		return nil, nil, name + " is made anew on each machine, so it does not travel as a result."
	case contract.ResultRule:
		return nil, nil, name + " stays on its machine: a line in .lunafoldignore says so."
	case contract.ResultProtected:
		return nil, nil, name + " holds settings that a program follows, so it does not travel as a result."
	case contract.ResultLink:
		return nil, nil, strings.TrimSuffix(name, "/") + " is a link to another place, so nothing of it can come."
	case contract.ResultRepo:
		return nil, nil, name + " is a git repository of its own, so it does not travel as a result. Name the files in it that you need."
	}
	return nil, nil, inside
}

// resultName is nameOf for a path that can lead out of the folder first.
func resultName(p string) string {
	rest := strings.TrimPrefix(p, "./")
	for strings.HasPrefix(rest, "../") {
		rest = rest[len("../"):]
	}
	if rest == "" || nameOf(rest) == rest {
		return p
	}
	return nameOf(p)
}

// listed are results as one text, at most contract.FlushPendingMax with their names.
func listed(names []string) string {
	var out []string
	for _, n := range names[:min(len(names), contract.FlushPendingMax)] {
		out = append(out, resultName(n))
	}
	if more := len(names) - len(out); more > 0 {
		out = append(out, fmt.Sprintf("%d more", more))
	}
	return and(out)
}

// come says once what becomes of the results that a start named, by the answer of its machine.
func (s *start) come(m Machine, res contract.JobStartResult) {
	if len(s.names) == 0 {
		return
	}
	n, what := int64(len(s.names)), listed(s.names)
	if res.Results {
		s.mention(what + many(n, " comes", " come") + " to your folder when the command has ended. What you wrote there yourself stays beside " + many(n, "it", "them") + ".")
		return
	}
	s.mention(what + " will stay on " + m.Name + ": update Lunafold on " + m.Name + " and your hub. After that this brings " + many(n, "it", "them") + ": " + m.brings(s.names))
}

// asNamed is j with the "/" of the folders that whoever named its results gave them. Its machine says only after the end which is one.
func (s *start) asNamed(j contract.JobView) contract.JobView {
	if s == nil || j.Results == nil || j.Results.Files != nil {
		return j
	}
	r := *j.Results
	r.Named = slices.Clone(r.Named)
	for i, p := range r.Named {
		if folder := p + "/"; slices.Contains(s.names, fromFolder(j.Cwd, folder)) {
			r.Named[i] = folder
		}
	}
	j.Results = &r
	return j
}

// brings is how what lies on a machine already comes.
func (m Machine) brings(names []string) string {
	if !m.typed {
		list, _ := json.Marshal(names)
		return "call run again with results " + string(list) + " and the command echo"
	}
	text := "lunafold run " + inShell(m.Name, "<machine>")
	for _, n := range names {
		text += " --results " + inShell(n, "<its path>")
	}
	return text + " -- echo"
}

// inShell is a name for the shell of the person who copies the line, or else when no quotes make it safe there: a server can choose one.
func inShell(name, otherwise string) string {
	if word, ok := statustext.ShellWord(runtime.GOOS, name); ok {
		return word
	}
	return otherwise
}

// again is brings as a sentence.
func (m Machine) again(names []string, them string) string {
	if m.typed {
		return "`" + m.brings(names) + "` brings " + them + " again."
	}
	return "To have " + them + " again, " + m.brings(names) + "."
}

// toBring is brings as a sentence for what did not come.
func (m Machine) toBring(names []string, them string) string {
	if m.typed {
		return "To bring " + them + ": `" + m.brings(names) + "`."
	}
	return "To bring " + them + ", " + m.brings(names) + "."
}

// broughtHome says where the results are that a start named, and whether all of them that can come are here.
func broughtHome(j contract.JobView, m Machine, project Folder, a arrived) (text string, home bool) {
	T, r := m.Name, j.Results
	seen := func(p string) string { return resultName(fromFolder(j.Cwd, p)) }
	var names, none []string
	for _, p := range r.Named {
		if name := fromFolder(j.Cwd, p); r.Stays != nil && slices.ContainsFunc(r.Stays.Files, func(f contract.JobResultFile) bool {
			return f.Why == contract.JobResultMissing && f.Path == strings.TrimSuffix(p, "/")
		}) {
			none = append(none, name)
		} else {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		names = none
	}
	n, what, stays := int64(len(names)), listed(names), staysThere(r.Stays, m, j.Cwd)
	if len(none) > 0 && r.Stays.Count > int64(len(r.Stays.Files)) { // not every name with nothing behind it is listed
		n, what = 1, "What "+T+" has of them"
	}
	sized, files := what, int64(-1)
	if r.Files != nil && r.Bytes != nil {
		if files = *r.Files; files > 0 {
			sized += " (" + size(*r.Bytes) + ")"
		}
	}
	switch {
	case j.EndSeq == nil && forHub(r.Stays):
		return stays, false
	case j.EndSeq == nil && m.State != "online":
		return line("Some of "+what+" can be only on "+T+". "+many(n, "It comes", "They come")+" when "+T+" is back.", stays), false
	case j.EndSeq == nil && j.Lost:
		return line("What it wrote comes into your folder while "+T+" is on, but nobody can say when all of it is here.", stays), false
	case j.EndSeq == nil:
		return line(what+many(n, " is", " are")+" still on "+many(n, "its", "their")+" way. Keep "+T+" on.", stays), false
	case !a.looked:
		return line("Nobody can say now if "+what+many(n, " is", " are")+" here. Ask again in a minute.", stays), false
	case a.lacks != nil:
		l := a.lacks
		first, more := seen(l.Path), ""
		if l.Count > 1 {
			more = fmt.Sprintf(" and %d more", l.Count-1)
		}
		here := int64(l.Count)
		switch l.Rule {
		case "":
			text = sized + many(n, " is", " are") + " in your hub and on " + many(n, "its", "their") + " way here. " + T + " is not needed."
		case contract.ResultBusy:
			text = first + more + many(here, " waits", " wait") + " in your hub until the command that runs in " + nameOf(project.Name) + " here has ended."
		case contract.ResultDeleted:
			text = first + more + many(here, " was", " were") + " deleted here after " + many(here, "it", "they") + " came. " + m.again(names, many(here, "it", "them"))
		case string(contract.ResultRule):
			text = first + more + many(here, " stays", " stay") + " in your hub: a rule on this computer keeps " + many(here, "it", "them") + " out of the sync."
		case "disk_full":
			text = "This computer has too little free space for " + first + more + " (" + size(l.Size) + "). Make room, and " + many(here, "it comes.", "they come.")
		case "in_use":
			text = first + more + many(here, " comes", " come") + " when nothing uses " + many(here, "it", "them") + " on this computer."
		default:
			text = first + more + many(here, " is", " are") + " in your hub and cannot be written here: `lunafold status` says why."
		}
		return line(text, stays), false
	case !a.applied:
		return line(sized+many(n, " is", " are")+" in your hub and on "+many(n, "its", "their")+" way here. "+T+" is not needed.", stays), false
	case files == 0 && len(none) == len(r.Named):
		return T + " has no " + what + ", so nothing came.", true
	case files == 0 && stays == "":
		return T + " has nothing in " + what + ", so nothing came.", true
	case files == 0:
		return "Nothing of " + what + " came. " + stays, true
	case int64(a.here) < files:
		gone := files - int64(a.here)
		text = fmt.Sprintf("%d of the %d files of %s", gone, files, what)
		if files == 1 {
			text = "The file of " + what
		}
		return line(text+many(gone, " is not here: it was", " are not here: they were")+" moved or deleted since.", stays), false
	}
	of := ""
	if files > 0 {
		of = fmt.Sprintf(": %d %s, %s", files, many(files, "file", "files"), size(*r.Bytes))
	}
	return line(what+many(n, " is", " are")+" here"+of+".", stays), true
}

// forHub reports whether files that did not go do so by themselves once the hub takes them.
func forHub(s *contract.JobResultStays) bool {
	return s != nil && slices.ContainsFunc(s.Files, func(f contract.JobResultFile) bool { return f.Why.Waits() })
}

// leftBehind is JobRef.Behind without what the named results say already: of more files than are listed, how many they do not count. It is
// empty and not nil when they said all of it.
func leftBehind(j contract.JobView) *contract.JobResultStays {
	s := j.Behind
	if s == nil || j.Results == nil || j.Results.Stays == nil {
		return s
	}
	files := slices.DeleteFunc(slices.Clone(s.Files), func(f contract.JobResultFile) bool {
		return slices.ContainsFunc(j.Results.Stays.Files, func(o contract.JobResultFile) bool { return o.Path == f.Path })
	})
	said := int64(len(s.Files) - len(files))
	if len(files) == 0 {
		said = max(said, j.Results.Stays.Count)
	}
	return &contract.JobResultStays{Count: max(0, s.Count-said), Files: files}
}

// staysThere says which files of a command that ran in cwd did not go, and why.
func staysThere(s *contract.JobResultStays, m Machine, cwd string) (text string) {
	if s == nil {
		return ""
	}
	T := m.Name
	more := s.Count - int64(len(s.Files))
	alone := !slices.ContainsFunc(s.Files, func(f contract.JobResultFile) bool { return f.Why != s.Files[0].Why })
	for _, why := range contract.JobResultWhys {
		var names, paths []string
		for _, f := range s.Files {
			if f.Why != why {
				continue
			}
			paths = append(paths, fromFolder(cwd, f.Path))
			name := resultName(paths[len(paths)-1])
			if f.Size != nil && (why.Waits() || why == contract.JobResultTooLarge) {
				name += " (" + size(*f.Size) + ")"
			}
			names = append(names, name)
		}
		if len(names) == 0 {
			continue
		}
		n := int64(len(names))
		if alone && more > 0 {
			names, n, more = append(names, fmt.Sprintf("%d more", more)), n+more, 0
		}
		what, stay := and(names), many(n, " stays on ", " stay on ")+T+": "
		switch why {
		case contract.JobResultNoRoom:
			text = line(text, what+many(n, " waits on ", " wait on ")+T+": your hub has no room for "+many(n, "it. It comes", "them. They come")+" when there is room and "+T+" is on.")
		case contract.JobResultDay:
			text = line(text, what+many(n, " waits on ", " wait on ")+T+": your free hub is used up for today. "+many(n, "It comes", "They come")+" after 00:00 UTC, when "+T+" is on.")
		case contract.JobResultTooLarge:
			text = line(text, what+stay+"a file can have at most "+size(contract.MaxFileBytes)+".")
		case contract.JobResultPrivate:
			text = line(text, what+stay+many(n, "it", "they")+" can hold a secret.")
		case contract.JobResultKey:
			text = line(text, what+many(n, " looks like a key, so it stays on ", " look like keys, so they stay on ")+T+". "+m.toBring(paths, many(n, "it", "them")))
		case contract.JobResultLink:
			text = line(text, what+many(n, " is a link: what it points to", " are links: what they point to")+" stays on "+T+".")
		case contract.JobResultDatabase:
			text = line(text, what+stay+many(n, "it was not closed, so a part of it is still in a file beside it. It comes", "they were not closed, so a part of them is still in files beside them. They come")+
				" when a program there has opened and closed "+many(n, "it", "them")+" and you ask again.")
		case contract.JobResultTaken:
			text = line(text, what+stay+"your hub has a file where "+T+" has a folder, or the other way round. Let the command use another name.")
		case contract.JobResultMissing:
			text = line(text, T+" has no "+what+".")
		case contract.JobResultRepository:
			text = line(text, what+stay+many(n, "it is a repository of its own.", "they are repositories of their own."))
		case contract.JobResultRule:
			text = line(text, what+stay+"a rule there keeps "+many(n, "it", "them")+" out of the sync.")
		default:
			if m.Kind != contract.DeviceLaptop { // nothing of a computer waits for the yes at the hub
				stay = many(n, " stays on ", " stay on ") + T + ". If " + many(n, "it waits", "they wait") + " for your yes, lunafold status says so. Else "
			}
			text = line(text, what+stay+
				many(n, "it cannot be read there, its name does not sync, or a program still writes it.", "they cannot be read there, their names do not sync, or a program still writes them."))
		}
	}
	if more > 0 {
		text = line(text, fmt.Sprintf("%d more %s on %s.", more, many(more, "stays", "stay"), T))
	}
	return text
}

// fromFolder is a space path as somebody in the folder cwd of the space writes it. A folder keeps its "/".
func fromFolder(cwd, p string) string {
	rel, err := filepath.Rel("/"+cwd, "/"+strings.TrimSuffix(p, "/"))
	if err != nil {
		return p
	}
	return cmp.Or(filepath.ToSlash(rel), p) + map[bool]string{true: "/"}[strings.HasSuffix(p, "/")]
}
