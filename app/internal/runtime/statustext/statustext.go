// Package statustext is how a device's sync status reads to a person: the same words in the terminal, in the menu bar and in
// a server's own check. What a status means is in config.md §3 (D-680).
package statustext

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Words are for one person at one device.
type Words struct {
	Now  time.Time // in the person's zone
	Home string
	// NoWay is why nothing goes up now, "" where something can (Under).
	NoWay string
}

// Folder is the path as a person writes it: ~/dev.
func (w Words) Folder(p string) string {
	home := strings.TrimRight(w.Home, `/\`)
	if rest, ok := strings.CutPrefix(p, home); ok && home != "" && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		p = "~" + rest
	}
	return Safe(p)
}

// At is a moment: 14:02 for today, else with the day.
func (w Words) At(ms int64) string {
	at := time.UnixMilli(ms).In(w.Now.Location())
	clock := at.Format("15:04")
	for days, day := range map[int]string{0: "", -1: "yesterday, ", 1: "tomorrow, "} {
		y, m, d := w.Now.AddDate(0, 0, days).Date()
		if ay, am, ad := at.Date(); ay == y && am == m && ad == d {
			return day + clock
		}
	}
	return at.Format("Jan 2, 15:04")
}

// Number has the separators of an English text: 8,100.
func Number(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// Count is a number with its noun and what they do: "1 file waits", "7 files wait".
func Count(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return Number(n) + " " + many
}

// Size is a size as storage is sold, in steps of 1000: 4.7 GB, 320 MB.
func Size(bytes int64) string {
	v, unit := float64(bytes)/1e6, "MB"
	if v >= 999.5 {
		v, unit = v/1e3, "GB"
	}
	if unit == "GB" && v < 99.95 {
		return fmt.Sprintf("%.1f %s", v, unit)
	}
	return fmt.Sprintf("%.0f %s", max(v, 1), unit)
}

// Safe is s without anything that a terminal would act on or that hides what stands there: names of files come from anywhere.
func Safe(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case unicode.IsPrint(r):
			b.WriteRune(r)
		default:
			b.WriteString(strings.Trim(strconv.QuoteRuneToASCII(r), "'"))
		}
		i += n
	}
	return b.String()
}

// ShellWord is s as one word of a line that a person copies into a shell of goos, and no shell runs anything of it: names come from
// anywhere, also from a server. ok is false for one that no quotes make safe, or that holds what nobody sees: it never stands in such a line.
func ShellWord(goos, s string) (word string, ok bool) {
	if strings.HasPrefix(s, "-") {
		s = "./" + s // no option
	}
	if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) && !unicode.Is(unicode.Zs, r) }) {
		return "", false
	}
	pc := goos == "windows"
	switch {
	case s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._/:+-", r) && (pc || !strings.ContainsRune("%@,", r))
	}):
		return s, true
	case !pc:
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", !strings.Contains(s, `\`) // fish reads \' inside such quotes
	case !strings.ContainsAny(s, "$`\"“”„%"): // cmd.exe writes a quote where %CMDCMDLINE:~0,1% stands, also between quotes
		return `"` + s + `"`, true // PowerShell and cmd.exe
	}
	for _, q := range []string{"'", "‘", "’", "‚", "‛"} { // each of them ends such a word of PowerShell
		s = strings.ReplaceAll(s, q, q+q)
	}
	return "'" + s + "'", !strings.ContainsAny(s, "&|<>^%") // cmd.exe knows no such quotes
}

// Reason is why the hub does not take something.
func Reason(code contract.ErrorCode) string {
	switch code {
	case contract.CodeInsufficientStorage, contract.CodeUploadBudgetExceeded:
		return "your hub is full"
	case contract.CodePlatformQuotaExceeded:
		return "today's free limit is used up"
	case contract.CodeUnavailable, contract.CodeRateLimited:
		return "your hub does not answer"
	case contract.CodeInternal: // of the hub or of this device
		return "something went wrong"
	}
	if strings.HasPrefix(string(code), "provider_") {
		return "your hub does not answer"
	}
	return "your hub refused it"
}

// Stopped is why nothing goes on in the folder s; "" when something does, or a line of its own says it: that of a refused file
// or of a full disk. in puts a path of the folder as the person knows it.
func Stopped(s contract.DaemonSpaceStatus, warnings []contract.Warning, in func(string) string) string {
	e := s.LastError
	if s.State != contract.SyncError || e == nil || DiskFull(warnings, s.SpaceID) {
		return ""
	}
	if e.RouterFull() && s.Waiting != nil {
		return "" // what waits has lines of its own, and everything else goes on
	}
	why := Reason(e.Code)
	if p, _ := e.Details["path"].(string); p != "" && e.Code == contract.CodeInternal {
		return in(p) + " cannot be read"
	}
	if s.ProblemCount != nil && *s.ProblemCount > 0 && why != Reason(contract.CodeUnavailable) && why != Reason(contract.CodeInternal) {
		return ""
	}
	return why
}

// NoRight is who keeps the folder of a last error from Lunafold (contract.NoRightSystem, NoRightUser); "" when the folder is
// missing, or it is another error.
func NoRight(e *contract.ErrorBody) string {
	if e == nil {
		return ""
	}
	who, _ := e.Details["noRight"].(string)
	return who
}

// NoFolder says that a linked folder is gone, or that Lunafold may not read it: that is another thing to do, and no file of it
// counts as deleted (state.md §9).
func (w Words) NoFolder(s contract.DaemonSpaceStatus) string {
	f := w.Folder(s.Path)
	switch NoRight(s.LastError) {
	case "":
		return "The folder " + f + " is missing. Connect its disk, or put the folder back, and it goes on by itself."
	case contract.NoRightSystem:
		if contract.HostOS() == contract.OSDarwin {
			return "macOS does not let Lunafold read " + f + ". Allow it: System Settings, Privacy & Security, Files and Folders."
		}
	}
	return "Lunafold may not read the folder " + f + ". Give your user the right to read and change it, and it goes on by itself."
}

// DiskFull reports whether this device's own disk has no room for what comes to the folder; the warning says for how many.
func DiskFull(warnings []contract.Warning, spaceID string) bool {
	return slices.ContainsFunc(warnings, func(w contract.Warning) bool {
		return w.Code == contract.WarnUnsafePath && w.Details["rule"] == "disk_full" && w.Details["spaceId"] == spaceID
	})
}

// Paused is the owner's own pause of a folder, not that of one that is too big for the disk.
func Paused(s contract.DaemonSpaceStatus) bool {
	return s.State == contract.SyncPaused && s.PausedReason != contract.SyncPauseSpaceTooLarge
}

// Pause says until when, and what gathered.
func (w Words) Pause(what string, s contract.DaemonSpaceStatus) string {
	if s.PausedUntil != nil {
		what += " until " + w.At(*s.PausedUntil)
	}
	what += "."
	if s.PendingUploads > 0 {
		what += " " + Count(s.PendingUploads, "file waits.", "files wait.")
	}
	return what
}

const (
	tooBig    = "too big to sync"
	otherName = "its name cannot sync. Give it another name."
	leaveOut  = "To leave it out, add a line to .lunafoldignore"
	noHistory = "To leave them out, add its .git folder to .lunafoldignore"
)

// Problem is a refused upload in one line; name is the file as Folder or Safe gives it.
func (w Words) Problem(name string, p contract.SyncProblem) string {
	name += " is only here: "
	switch p.Code {
	case contract.CodeTooLarge:
		return name + tooBig + "."
	case contract.CodeInvalidPath, contract.CodeCaseConflict, contract.ErrorCode(contract.WarnInvalidName):
		return name + otherName
	case contract.CodeLocked:
		return name + "another program has it locked. Close that program, then it goes."
	}
	if w.NoWay != "" {
		return name + w.NoWay + "."
	}
	again := "It tries again"
	if p.RetryAt != nil && *p.RetryAt > w.Now.UnixMilli() {
		at := w.At(*p.RetryAt)
		if !strings.Contains(at, ",") { // not "at tomorrow, 01:30"
			again += " at"
		}
		again += " " + at
	}
	return name + Reason(p.Code) + ". " + again + "."
}

// notHere is why a file of another machine is not on this disk now, by the rule of unsafe_path, and what helps; never has the rules that stay.
var notHere = map[string]string{
	"kept_local":       "this machine has its own version of it, which does not sync. Move that one away, then the other comes",
	"no_permission":    "Lunafold may not write there. Give your user the right to change that folder, then it comes",
	"blob_missing":     "its contents have not arrived. Save it once more on a machine that has it",
	"write_failed":     "the disk refused it. It tries again. Run `lunafold doctor` if it stays so",
	"in_use":           "another program is using it. Close it there, then it comes",
	"git_locked":       "Git is busy there. " + leftLock,
	"big_files_closed": "big files do not work there now. Run `lunafold doctor` there",
}

// leftLock is for a Git that was killed: its lock stays, and nothing but the person can take it away.
const leftLock = "If no Git runs there, delete index.lock in its .git folder"

// Secret reports a warning of a file that waits because a password is in it (Keys). A project's own file
// with a password does not wait (files-api.md §3.2).
func Secret(w contract.Warning) bool { return w.Code == contract.WarnSettingsContainsSecret }

// gitName is the branch or the tag at path p inside a .git, as git calls it with its project, or the path as in gives it.
func gitName(p string, in func(string) string) string {
	for kind, dir := range map[string]string{"the branch ": "/.git/refs/heads/", "the tag ": "/.git/refs/tags/"} {
		if project, name, ok := strings.Cut("/"+p, dir); ok {
			return kind + Safe(name) + " of " + in(strings.TrimPrefix(project, "/"))
		}
	}
	return in(p)
}

// Warning is a warning of the file sync in one line, and whether what it names is not level; "" for any other warning, which
// `lunafold doctor` or the page tells. in puts a path of the folder as the person knows it.
func Warning(w contract.Warning, in func(string) string) (line string, held bool) {
	if w.Details["spaceId"] == nil {
		return "", false
	}
	p, _ := w.Details["path"].(string)
	rule, _ := w.Details["rule"].(string)
	count := number(w.Details["count"])
	name := in(p)
	switch w.Code {
	case contract.WarnInvalidName:
		only := name + " is only here"
		if project, git := w.Details["project"].(string); git {
			only = "The newest commits of " + in(project) + " are only here"
		} else if ref := gitName(p, in); ref != name {
			only = strings.Replace(ref, "the", "The", 1) + " is only here"
		}
		bytes, limit := number(w.Details["bytes"]), number(w.Details["limit"])
		switch rule {
		case "maxFileBytes":
			if w.Details["project"] != nil {
				only += ", since " + name + " is"
			} else {
				only += ":"
			}
			if only += " " + tooBig; bytes > 0 {
				only += " (" + Size(bytes) + ")"
			}
			if only += "."; limit > 0 {
				only += " One file can have up to " + Size(limit) + "."
				project, git := w.Details["project"].(string)
				switch {
				case git && strings.HasSuffix(p, ".pack"): // -k: also the commits that no branch has any more
					only += " Run `git repack -adk --max-pack-size=4g` in " + in(project) + ", then its commits go. " + noHistory + "."
				case git:
					only += " " + noHistory + "."
				case strings.Contains("/"+p, "/.git/"): // of git-lfs
					only += " The commits go on without it."
				default:
					only += " " + leaveOut + "."
				}
			}
			return only, true
		case "no_room":
			only += ": your hub has no room for " + Size(bytes)
			if limit > 0 {
				only += ". It holds up to " + Size(limit)
			}
			room := "Make room, or add a card"
			if limit > 0 && bytes > limit {
				room = "Add a card"
			}
			return only + ". " + room + " at Cloudflare for more. " + leaveOut + ".", true
		case "not_whole":
			return only + ": it changes each time that it is about to go up. Close the program that writes it, then it goes.", true
		case "commits_left_out":
			return only + ": a line in .lunafoldignore leaves its commits out. Take that line away, or leave out the whole .git folder.", true
		case "invalid_json":
			return name + " is only here: it is not valid JSON. Repair it, then it goes.", true
		case "unreadable":
			if of, is := rulesOf(p); is { // what stays here is not known then
				return "Lunafold may not read " + name + " here, so what changes in " + in(of) + " does not go up. Give your user the right to read it, then it goes.", true
			}
			return "Lunafold may not read " + name + " here, so it does not sync. Give your user the right to read it, then it goes.", true
		case "in_use":
			if of, is := rulesOf(p); is {
				return "Another program has " + name + " open, so what changes in " + in(of) + " does not go up. Close it there, then it goes.", true
			}
			return only + ": another program has it open, so nobody can read it. Close it there, then it goes.", true
		case "name_collision":
			existing, _ := w.Details["existing"].(string)
			return only + ": your other machines take its name for that of " + in(existing) + ", and Lunafold may not rename it here. Rename one of them.", true
		case "case_conflict":
			existing, _ := w.Details["existing"].(string)
			return only + ": your hub has " + gitName(existing, in) + ", and only capital letters tell the two apart. Rename one of them.", true
		case "commit_missing":
			return only + ": the commit that it names is gone. Delete it, or bring the commit back.", true
		}
		return name + " is only here: " + otherName, true
	case contract.WarnUnsafePath:
		switch {
		case rule == "disk_full":
			which := "" // the first one, by name
			if p != "" {
				which = map[bool]string{true: ", such as ", false: ": "}[count > 1] + name
			}
			return "The disk is full: " + Count(max(count, 1), "file waits", "files wait") + " for room" + which + ". Make room, then the rest comes.", true
		case rule == "refused_folder":
			return "A linked folder does not sync here. `lunafold doctor` says why.", true
		case p == "":
			return "The linked folder, or one above it, is a link. Nothing in it syncs.", true
		case rule == "newer_elsewhere":
			on, _ := w.Details["device"].(string)
			return cmp.Or(Safe(on), "Another machine") + " has a newer " + name + ". Update Lunafold there: `npx lunafold`. If that machine is gone, save the file again here.", true
		case rule == "not_syncable": // it stands here and never goes up: a junction, a link to a drive, a file in the cloud
			return name + " stays only here: it is no ordinary file, or it lies at another place, such as another disk or OneDrive. Put the file itself there, then it syncs.", true
		case rule == "in_use" && w.Details["database"] == true:
			return name + " is in use. It syncs when the program closes it.", true
		case rule == "half" && w.Details["database"] == true: // the Syncer says which half, and what to do
			return name + ": " + Safe(w.Message), true
		}
		if why := notHere[rule]; why != "" {
			return name + " is not here as on your other machines: " + why + ".", true
		}
		return NotHere([]string{name}, "here", rule, ""), true
	case contract.WarnChangeNotUsed: // the Syncer's own line: it knows the machine, the number and the names
		why, _ := w.Details["reason"].(string)
		return Safe(w.Message), why != "replaced" && why != "not_compared"
	case contract.WarnGitLocked:
		return "Git is busy in " + in(gitFolder(p)) + ", so its changes wait. " + leftLock + ".", true
	case contract.WarnGitdirOutsideSpace:
		return "Git does not work in " + in(gitFolder(p)) + " on your other machines: its repository is outside the linked folder. Move the repository into the folder too.", true
	case contract.WarnDeleteKept:
		if w.Details["reason"] == "changed" { // of files: the folders have no such reason
			if more := count - 1; more > 0 {
				return name + " and " + Number(more) + " more are back: they were deleted here, and changed on another machine at the same time.", false
			}
			return name + " is back: it was deleted here, and changed on another machine at the same time.", false
		}
		return name + " is back: it had files that were changed on another machine, or that do not sync.", false
	case contract.WarnConflictBranch:
		ref, _ := w.Details["conflictRef"].(string)
		kept := Safe(strings.TrimPrefix(ref, "refs/heads/"))
		if tree, _ := w.Details["worktree"].(string); tree != "" {
			_, branch, _ := strings.Cut(p, ".git/refs/heads/")
			return "Another machine took over the branch " + Safe(branch) + ". The worktree " + Safe(tree) + " goes on as " + kept + ".", false
		}
		return "Two machines moved a git branch at once. Both are kept: " + kept + ".", false
	case contract.WarnLeaseLostEdits:
		return Count(max(length(w.Details["paths"]), 1), "file", "files") + " changed here after the session had moved. Each is kept as a copy beside the original.", false
	case contract.WarnProjectFileSecret:
		return "", false // the file syncs, and KeysGo says it
	case contract.WarnProtectedChangePending:
		n, which := max(length(w.Details["paths"]), 1), ""
		if first := firstOf(w.Details["paths"]); first != "" {
			which = map[bool]string{true: ", such as ", false: ": "}[n > 1] + in(first)
		}
		return Count(n, "protected file waits", "protected files wait") + " for your OK" + which + ". Run `lunafold review`.", true
	}
	return Safe(w.Message), false
}

// rulesOf is the folder for which the file at p says what stays on this computer; false for any other file.
func rulesOf(p string) (folder string, is bool) {
	if at, ok := strings.CutSuffix("/"+p, "/.git/info/exclude"); ok {
		return strings.TrimPrefix(at, "/"), true
	}
	dir, name := path.Split(p)
	return strings.TrimSuffix(dir, "/"), name == ".gitignore" || name == ".lunafoldignore"
}

// gitFolder is the project of a path in its .git.
func gitFolder(p string) string {
	switch i := strings.Index("/"+p+"/", "/.git/"); {
	case i > 0:
		return p[:i-1]
	case i == 0:
		return ""
	}
	return path.Dir(p)
}

// number and length read details that are Go's own values, or came as JSON.
func number(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}

func length(v any) int64 {
	switch l := v.(type) {
	case []string:
		return int64(len(l))
	case []any:
		return int64(len(l))
	}
	return 0
}

func firstOf(v any) string {
	switch l := v.(type) {
	case []string:
		if len(l) > 0 {
			return l[0]
		}
	case []any:
		if len(l) > 0 {
			s, _ := l[0].(string)
			return s
		}
	}
	return ""
}
