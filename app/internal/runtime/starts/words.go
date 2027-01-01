package starts

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

var (
	openWord = regexp.MustCompile(`^[\p{L}\p{N}._/+:][\p{L}\p{N}._/+:-]*$`)
	assigned = regexp.MustCompile(`^[A-Za-z_]\w*=`)
)

// nameOf is the short name of a masked command, which the router may know (D-852): its words before the first one that is more
// than a word; "" for none.
func nameOf(command string) (name string) {
	words := jobs.Words(strings.TrimSpace(command))
	if len(words) > 3 && words[0] == "cd" && words[2] == "&&" {
		words = words[3:]
	}
	for len(words) > 0 && assigned.MatchString(words[0]) {
		words = words[1:]
	}
	for _, w := range words {
		next := strings.TrimPrefix(name+" "+w, " ")
		if !openWord.MatchString(w) || strings.Contains(w, "://") || utf8.RuneCountInString(next) > contract.JobNameMaxChars {
			break
		}
		name = next
	}
	return name
}

// Name is what this device is called.
func (s *Starts) Name() string { return s.name(s.o.Book.Me()) }

// name is a machine's name in the list, the last one of a machine that was removed since. The caller does not hold mu.
func (s *Starts) name(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.o.Book.List().Machines {
		s.names[m.ID] = contract.OneLine(m.Name, contract.JobNameMaxChars)
	}
	if n := s.names[id]; n != "" {
		return n
	}
	if id == s.o.Book.Me() {
		return "This machine"
	}
	return "another machine"
}

// saidOf is the text of a state as a sentence about what was.
func saidOf(text string) string {
	if strings.HasSuffix(text, ".") {
		return text
	}
	return "It was " + text + "."
}

// held says which file cannot be written here.
func (s *Starts) held(st Start, holds string) string {
	T := s.Name()
	space, _ := s.space(st.SpaceID)
	root := s.project(st.SpaceID, st.Cwd)
	repo, _, inGit := strings.Cut(holds+"/", ".git/")
	if there, _ := exists(filepath.Join(space, filepath.FromSlash(repo), ".git", "index.lock")); inGit && there {
		return fmt.Sprintf("git holds .git/index.lock in %s on %s. Delete it when no git runs there.", projectName(repo, space), T)
	}
	return fmt.Sprintf("%s cannot be written in %s on %s now.", strings.TrimPrefix(holds, root+"/"), projectName(root, space), T)
}

// Comes says what a start of cwd waits for: the large file that comes down now, since the others come after it, or else what other says.
func (s *Starts) Comes(space, cwd, other string) string {
	sync, ok := s.o.Sync.(contract.SyncerComing)
	if !ok {
		return other
	}
	f := sync.ComesNow(space)
	if f == nil {
		return other
	}
	of := ""
	name, own := strings.CutPrefix(f.Path, s.project(space, cwd)+"/")
	if !own {
		dir, _ := path.Split(f.Path)
		root := s.project(space, strings.TrimSuffix(dir, "/"))
		at, _ := s.space(space)
		name, of = strings.TrimPrefix(f.Path, root+"/"), " of "+projectName(root, at)
	}
	return fmt.Sprintf("waiting for %s (%s)%s to come down", name, size(f.Bytes), of)
}

// notWritten says which file this device could not write, so that an older one or none is here.
func (s *Starts) notWritten(st Start, p, rule string) string {
	T, name := s.Name(), strings.TrimPrefix(p, st.Project+"/")
	if rule == "kept_local" {
		return fmt.Sprintf("%s keeps its own %s, which git ignores there. Rename that one, then run it again.", T, name)
	}
	if rule == "newer_elsewhere" { // the hub has no newer one than this
		return fmt.Sprintf("%s has an older %s, since the newer one is only on another machine. Update Lunafold there, then run it again.", T, name)
	}
	if rule == contract.RuleNotUsed {
		what := "the " + name
		if p == st.Project {
			what = "a change of " + name
		}
		return fmt.Sprintf("%s could not use %s that your hub sent. Type lunafold status on %s to see why.", T, what, T)
	}
	may, repair := "could not write", "Repair that there"
	if rule == "no_permission" {
		may, repair = "may not write", "Repair its rights there"
	}
	if rule == "in_use" { // on Windows a program keeps others from a file that it has open
		repair = "A program there has it open. Close that"
	}
	space, _ := s.space(st.SpaceID)
	has := "does not have it"
	if there, _ := exists(filepath.Join(space, filepath.FromSlash(p))); there {
		has = "has an older one"
	}
	return fmt.Sprintf("%s %s %s, so it %s. %s, then run it again.", T, may, name, has, repair)
}

// olderResults says that the results of another command could not land here before this one begins, "" when all did.
func (s *Starts) olderResults(st Start) string {
	files, ok := s.o.Sync.(contract.SyncerResults)
	if !ok {
		return ""
	}
	m := files.ResultsIn(st.SpaceID, []string{st.Project}, false)
	if m.Coming == 0 && slices.Contains([]string{"", contract.ResultDeleted, string(contract.ResultRule)}, m.Rule) {
		return ""
	}
	name := strings.TrimPrefix(m.Path, st.Project+"/")
	if m.Count > 1 {
		return fmt.Sprintf("the newest results of another command, such as %s, are not on %s yet", name, s.Name())
	}
	return fmt.Sprintf("the newest %s of another command is not on %s yet", name, s.Name())
}

// inUse names the databases of the project that a program here has open, big ones too, and those that nobody has open and whose last
// changes are in the file beside them: the command finds them as they are here, whatever the others have.
func (s *Starts) inUse(ctx context.Context, st Start) (texts []string) {
	_, dbs, _ := contract.StaysHere(s.o.Sync, st.SpaceID)
	if s.o.InUse != nil {
		big, _ := s.o.InUse(ctx, st.SpaceID, st.Project)
		for _, db := range big {
			dbs[db.Path] = db
		}
	}
	var open, killed []string
	for _, p := range slices.Sorted(maps.Keys(dbs)) {
		if name := strings.TrimPrefix(p, st.Project+"/"); concerns(p, st.Project) && dbs[p].Unfinished {
			killed = append(killed, name)
		} else if concerns(p, st.Project) {
			open = append(open, name)
		}
	}
	T := s.Name()
	own := func(names []string, one, more string) string {
		if len(names) == 1 {
			return one + "on " + T + ", so its own one stays there"
		}
		return more + "on " + T + ", so its own ones stay there"
	}
	if len(open) > 0 {
		texts = append(texts, contract.FirstNames(open, len(open))+own(open, " is in use ", " are in use "))
	}
	if len(killed) > 0 {
		stays := " stays as it is on " + T + " until a program opens it once"
		if len(killed) > 1 {
			stays = " stay as they are on " + T + " until a program opens them once"
		}
		texts = append(texts, contract.FirstNames(killed, len(killed))+stays)
	}
	return texts
}

// neverHere are the files of the project that this device does not have although nothing of them is on its way.
func (s *Starts) neverHere(st Start) []contract.NotHere {
	if sync, ok := s.o.Sync.(contract.SyncerNotHere); ok {
		return sync.NotHereIn(st.SpaceID, st.Project)
	}
	return nil
}

// notHere says which files the command does not find here, one text for each reason.
func (s *Starts) notHere(st Start) (texts []string) {
	type reason struct{ rule, link string }
	var order []reason
	names := map[reason][]string{}
	for _, n := range s.neverHere(st) {
		r := reason{n.Rule, inProject(n.Link, st.Project)}
		if names[r] == nil {
			order = append(order, r)
		}
		names[r] = append(names[r], inProject(n.Path, st.Project))
	}
	for _, r := range order {
		texts = append(texts, statustext.NotHere(names[r], "on "+s.Name(), r.rule, r.link))
	}
	if gone := s.deleted(st); gone != "" {
		texts = append(texts, gone)
	}
	return texts
}

// deleted says which files of the project somebody deleted here while all others still have them, "" with none: so many that the person
// has to say yes first (state.md §18.7).
func (s *Starts) deleted(st Start) string {
	sync, ok := s.o.Sync.(contract.SyncerDeletes)
	if !ok {
		return ""
	}
	names := sync.DeletedHere(st.SpaceID, st.Project)
	for i, p := range names {
		names[i] = inProject(p, st.Project)
	}
	return statustext.DeletedThere(names, s.Name())
}

// inProject is a file as its project calls it, short enough that the words behind it stay on the line.
func inProject(p, project string) string {
	return contract.OneLine(strings.TrimPrefix(p, project+"/"), contract.JobToolChars/100)
}

func projectName(root, space string) string {
	if root = strings.Trim(root, "/"); root != "" {
		return path.Base(root)
	}
	return filepath.Base(space)
}

// what is a big file or a folder with them, as the project calls it.
func what(folder, root string) string {
	p := strings.TrimPrefix(folder, root+"/")
	switch {
	case p == "":
		return "big files"
	case path.Ext(p) == "" && !strings.HasSuffix(p, "/"):
		return p + "/"
	}
	return p
}

// missing says what a start waits for. It stands behind "It is getting ready: ".
func (s *Starts) missing(m contract.DataMissing, root string) string {
	text := fmt.Sprintf("waiting for %s (%s left)", what(m.Folder, root), size(m.Bytes))
	from := "another machine"
	if m.From != "" {
		from = s.name(m.From)
	}
	switch m.Why {
	case contract.DataWhyAsleep:
		text += " from " + from + ", which is asleep or off. It goes on when " + from + " is awake"
	case contract.DataWhyCostly:
		text += " from " + from + ". It waits, because the network costs money now"
	case contract.DataWhyInUse:
		text += " from " + from + ". It goes on when nothing uses it on " + s.Name() + " any more"
	case contract.DataWhyPaced:
		text += " from " + from + ". It goes on when nothing runs in the project there any more"
	default:
		text += " from " + from + ", which has to stay on"
	}
	if m.AtLeastDays != nil && *m.AtLeastDays > 1 {
		text += fmt.Sprintf(". Your free hub passes on only a part of that each day, so it takes at least %d days", *m.AtLeastDays)
	}
	if m.Why == contract.DataWhyDay {
		text += ". The rest comes after 00:00 UTC"
	}
	return text
}

// never says why a big file does not come here at all.
func (s *Starts) never(st Start, m contract.DataMissing, root string) string {
	T, it, from := s.Name(), fmt.Sprintf("%s (%s)", what(m.Folder, root), size(m.Bytes)), "another machine"
	if m.From != "" {
		from = s.name(m.From)
	}
	switch m.Why {
	case contract.DataWhyRefused:
		name, link := "", false
		if s.o.Refused != nil {
			name, link = s.o.Refused(st.SpaceID, m.Folder)
			name = strings.TrimPrefix(name, root+"/")
		}
		switch one := what(m.Folder, root); {
		case link:
			return fmt.Sprintf("%s cannot keep %s, because %s is a link to another place there. Make it a folder, then start it again.", T, it, name)
		case name != "" && !strings.HasPrefix(name, strings.TrimSuffix(one, "/")+"/"), name == "" && path.Ext(one) != "":
			return fmt.Sprintf("%s cannot keep %s (%s) under this name. Give it another name, then start it again.", T, cmp.Or(name, one), size(m.Bytes))
		case name != "":
			return fmt.Sprintf("%s cannot keep %s, because of the name of %s. Give it another name, then start it again.", T, it, name)
		}
		return fmt.Sprintf("%s cannot keep %s, because of a name in it.", T, it)
	case contract.DataWhyNoRoom:
		return fmt.Sprintf("%s has too little free space for %s. Make room there, then start it again.", T, it)
	case contract.DataWhyMonthLimit:
		return fmt.Sprintf("%s is on %s, which sent as much as it may this month.", it, from)
	}
	return fmt.Sprintf("%s is on %s, and does not come to %s by itself.", it, from, T)
}

// elsewhere says which big files only a machine without a way to this one has, and that they come or came not; "" for none.
func (s *Starts) elsewhere(m contract.DataMissing, root, not string) string {
	e := m.Elsewhere
	if e == nil || e.Files == 0 {
		return ""
	}
	it, where := what(e.Folder, root), "is on no machine any more"
	if e.From != "" {
		where = "is only on " + s.name(e.From)
	}
	if e.Files > 1 { // they can be on other machines each
		return fmt.Sprintf("%d big files (%s) %s, such as %s, which %s", e.Files, size(e.Bytes), not, it, where)
	}
	return fmt.Sprintf("%s (%s) %s and %s", it, size(e.Bytes), where, not)
}

func size(bytes int64) string {
	units, v := []string{"B", "KB", "MB", "GB", "TB"}, float64(max(bytes, 0))
	for v >= 1024 && len(units) > 1 {
		v, units = v/1024, units[1:]
	}
	if v >= 10 || v == float64(int64(v)) {
		return fmt.Sprintf("%.0f %s", v, units[0])
	}
	return fmt.Sprintf("%.1f %s", v, units[0])
}

func isBelow(p, folder string) bool { return strings.HasPrefix(p, folder+"/") }

func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	return err == nil, err
}
