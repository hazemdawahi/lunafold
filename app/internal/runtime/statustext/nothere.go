package statustext

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// stays is why something of another machine is not on this one although nothing of it is on its way, and the way out: for one file, and
// for several. older: this machine can have an older one.
type stays struct {
	why, way   string
	whys, ways string
	older      bool
}

var (
	noName = stays{why: "Windows cannot hold this name", way: renameIt, whys: "Windows cannot hold these names", ways: renameThem}
	// never are the rules of unsafe_path (state.md §8.1) that end only when somebody changes something. The first lines of a command that
	// runs without such a file have the same words as `lunafold status` (jobs.md §13.4).
	never = map[string]stays{
		"windows_char":     noName,
		"windows_reserved": noName,
		"windows_trailing": noName,
		"windows_short_name": {why: "Windows opens another file by this name", way: renameIt,
			whys: "Windows opens other files by these names", ways: renameThem},
		"name_collision": {why: "the disk takes its name for that of another file", way: "Rename one of the two.",
			whys: "the disk takes their names for those of other files", ways: "Rename one of each two."},
		"disk_refused": {why: "the disk cannot hold this name", way: renameIt, whys: "the disk cannot hold these names", ways: renameThem},
		"symlink_unsupported": {why: "Windows does not let Lunafold make this link", way: "Turn on Developer Mode in Windows, or replace the link by what it leads to.",
			whys: "Windows does not let Lunafold make these links", ways: "Turn on Developer Mode in Windows, or replace the links by what they lead to."},
		"not_syncable": {why: "something that does not sync stands in its place", way: "Move that away.",
			whys: "something that does not sync stands in their place", ways: "Move that away."},
		"": {why: "a link stands in its place or in that of a folder above it", way: "Put a folder there.",
			whys: "a link stands in their place or in that of a folder above them", ways: "Put a folder there."},
		contract.ResultLinkHere: {why: "a link stands in its place or in that of a folder above it", way: "Rename the link, then it comes.",
			whys: "a link stands in their place or in that of a folder above them", ways: "Rename the link, then they come."},
		contract.ResultFileHere: {why: "a file has the name of a folder above it", way: "Rename that file, then it comes.",
			whys: "a file has the name of a folder above them", ways: "Rename that file, then they come."},
		"half": {why: "your hub has only a part of this database", way: "Change something in it on the computer that used it last.",
			whys: "your hub has only parts of these databases", ways: "Change something in them on the computer that used them last."},
		contract.RuleReview: {why: "it waits for your OK on that computer", way: "Run lunafold review there.",
			whys: "they wait for your OK on that computer", ways: "Run lunafold review there.", older: true},
		"computers_only": {why: "a file with such a name goes only to your computers", way: "What a command needs of it belongs in .env, whose values go along encrypted.",
			whys: "files with such names go only to your computers", ways: "What a command needs of them belongs in .env, whose values go along encrypted."},
		string(contract.WarnGitdirOutsideSpace): {why: "the repository that it belongs to is outside of your folder", way: "Put that repository into your folder.",
			whys: "the repositories that they belong to are outside of your folder", ways: "Put those repositories into your folder."},
		"only_git": {why: "git tracks it, and Lunafold leaves it to git there", way: "Run git restore there to get it.",
			whys: "git tracks them, and Lunafold leaves them to git there", ways: "Run git restore there to get them.", older: true},
		"big_files_closed": {why: "big files do not work on that machine now", way: "Run lunafold doctor there.",
			whys: "big files do not work on that machine now", ways: "Run lunafold doctor there.", older: true},
	}
	otherRule = stays{why: "its name cannot be used", way: renameIt, whys: "their names cannot be used", ways: renameThem}
)

const (
	renameIt   = "Rename it on a machine that has it."
	renameThem = "Rename them on a machine that has them."
)

// NotHere says which files are not on a machine, why, and what helps. where is "here" or "on My PC", and link the one that stands above
// them, when somebody knows it.
func NotHere(names []string, where, rule, link string) string {
	s, ok := never[rule]
	if !ok {
		s = otherRule
	}
	why, is, way := s.why, " is", s.way
	if len(names) > 1 {
		why, is, way = s.whys, " are", s.ways
	}
	if rule == "" && link != "" {
		why = link + " is a link and no folder"
	}
	text := List(names)
	if s.older {
		text = "The newest " + text
	}
	return text + is + " not " + where + ", since " + why + ". " + way
}

// DeletedThere says that the files names are gone on a machine alone, "" with none: their deletes wait for the owner's yes (state.md §18.7).
func DeletedThere(names []string, machine string) string {
	if len(names) == 0 {
		return ""
	}
	them := "them"
	if len(names) == 1 {
		them = "it"
	}
	return machine + " deleted " + List(names) + ". Your other machines still have " + them + ", and a command there runs without " + them + "."
}

// List is a list of files as a person says it: the first flushPendingMax, and how many more there are.
func List(names []string) string {
	n := min(len(names), contract.FlushPendingMax)
	if more := len(names) - n; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:n], ", "), more)
	}
	if n < 2 {
		return cmp.Or(strings.Join(names, ""), "a file")
	}
	return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
}

// OwnValues say that environment files keep values that a person or a program wrote on the machine itself: they win there (values.md §6.2, §10.5).
func OwnValues(files []string, on string) string {
	keep := " keeps values of its own"
	if len(files) > 1 {
		keep = " keep values of their own"
	}
	return List(files) + " on " + on + keep + ", which can be older than yours. Change them there."
}
