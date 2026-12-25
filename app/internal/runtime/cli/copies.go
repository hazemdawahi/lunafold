package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/copies"
)

const (
	copiesUsage = "copies [list] [--all] [--json] | make <title> [--json] | update|check|merge|undo|keep|discard|restore <copy> [--json]"
	// exitCopyStands: the copy stands at something that is in the way of what the command does (copies.md §13).
	exitCopyStands = 3
)

// runCopies is `lunafold copies` (copies.md §13): own copies of a project, by hand. It needs no daemon, no router and no
// config file. Not switched on, and not in the list of `lunafold help`.
func runCopies(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f, "all", "json")
	}
	if err != nil {
		return err
	}
	_, all := f["all"]
	_, asJSON := f["json"]
	verb, name := "list", ""
	if len(pos) > 0 {
		verb, name = pos[0], strings.Join(pos[1:], " ")
	}
	switch known := slices.Contains([]string{"make", "update", "check", "merge", "undo", "keep", "discard", "restore"}, verb); {
	case !known && (verb != "list" || name != ""):
		return usageError{"expected list, or what to do and with which copy"}
	case known && name == "":
		return usageError{"copies " + verb + " needs a name"}
	case known && all:
		return usageError{"--all goes with list"}
	}

	run := copiesRun{ctx: ctx, e: e, verb: verb, json: asJSON, asks: e.Interactive && e.Live && !asJSON}
	run.eng, err = copies.New(contract.CopiesDeps{StateDir: e.paths().StateDir, Env: e.Environ, HasKey: agentstate.HasKeyShape, Changed: run.changed,
		Logger: slog.New(slog.NewTextHandler(e.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))})
	if err == nil {
		err = run.eng.Sweep(ctx)
	}
	if err == nil && verb == "list" {
		return run.list(all)
	}
	var c contract.LocalCopy
	if err == nil {
		c, err = run.do(name)
	}
	if err != nil {
		return run.failed(err)
	}
	if asJSON {
		err = e.printJSON(c)
	} else {
		run.say(c)
	}
	if err == nil && slices.Contains([]contract.CopyState{contract.CopyStateConflicts, contract.CopyStateCheckFailed, contract.CopyStateReview, contract.CopyStateWaiting}, c.State) {
		return exitStatus(exitCopyStands)
	}
	return err
}

type copiesRun struct {
	ctx  context.Context
	e    *Env
	eng  contract.Copies
	verb string
	json bool
	// asks: a person is there. Without a terminal, and with --json, an agent can be there instead: it must not answer for him.
	asks bool
	// checking is the commit whose check was told of last.
	checking string
}

func (r *copiesRun) do(name string) (contract.LocalCopy, error) {
	if r.verb == "make" {
		dir, err := os.Getwd()
		if err != nil {
			return contract.LocalCopy{}, err
		}
		return r.eng.Make(r.ctx, dir, name)
	}
	id, err := r.find(name)
	if err != nil {
		return contract.LocalCopy{}, err
	}
	switch r.verb {
	case "update":
		return r.eng.Update(r.ctx, id)
	case "check":
		return r.reviewed(id, r.eng.Check)
	case "merge":
		return r.reviewed(id, r.eng.Merge)
	case "undo":
		return r.eng.Undo(r.ctx, id)
	case "restore":
		return r.eng.Restore(r.ctx, id)
	}
	return r.eng.Remove(r.ctx, id, r.verb == "keep")
}

// find gives the id of a copy: by its name in the project around this folder, or the id itself.
func (r *copiesRun) find(name string) (string, error) {
	if strings.HasPrefix(name, contract.IDPrefixCopy) {
		return name, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	list, err := r.eng.List(r.ctx, dir)
	if err != nil {
		return "", err
	}
	for _, c := range list {
		if c.Name == name {
			return c.CopyID, nil
		}
	}
	return "", fmt.Errorf("no copy is called %q here: `lunafold copies` lists them", name)
}

// reviewed calls check or merge, shows a person what waits for his eyes, and calls it again with his yes. The yes names
// what he saw: when that changed meanwhile, he is shown the new one.
func (r *copiesRun) reviewed(id string, call func(ctx context.Context, id, reviewed string) (contract.LocalCopy, error)) (contract.LocalCopy, error) {
	for seen := ""; ; {
		c, err := call(r.ctx, id, seen)
		if err != nil || c.State != contract.CopyStateReview || !r.asks {
			return c, err
		}
		r.showReview(c)
		merges := "merge " + c.Name + " into " + visible(c.Target)
		question := "Is that all right? [y/N] "
		switch first := c.Review.Reasons[0].Reason == contract.CopyReasonCheckNew; {
		case first && r.verb == "merge":
			question = "Run it now, and " + merges + " when it passes?" + everyCopy
		case first:
			question = "Run it now?" + everyCopy
		case r.verb == "merge":
			question = strings.ToUpper(merges[:1]) + merges[1:] + "? [y/N] "
		}
		ask := powerRun{ctx: r.ctx, io: powerIO{Out: r.e.Stdout, Err: r.e.Stderr, Ask: r.e.ask}}
		if code := ask.yes(question); code == exitInterrupted {
			return c, exitStatus(code)
		} else if code != exitOK {
			return c, exitStatus(exitCopyStands)
		}
		seen = c.Review.ID
	}
}

// everyCopy is what a yes to new scripts also says (copies.md §6).
const everyCopy = " From then on it runs for every copy of this project: their code, as you, with your .env files, before you look at it. [y/N] "

// changed says that a check runs, since that can take long.
func (r *copiesRun) changed(c contract.LocalCopy) {
	if r.json || c.State != contract.CopyStateChecking || c.Check == nil || c.Check.Commit == r.checking {
		return
	}
	r.checking = c.Check.Commit
	fmt.Fprintf(r.e.Stderr, "Checking %s together with %s. Its output: %s\n", c.Name, visible(c.Target), r.log(c))
}

func (r *copiesRun) log(c contract.LocalCopy) string {
	return r.e.short(filepath.Join(r.e.paths().StateDir, "copies", c.CopyID+".log"))
}

// failed prints an error of the engine, with the files that it names.
func (r *copiesRun) failed(err error) error {
	var stop exitStatus
	if errors.As(err, &stop) {
		return stop
	}
	if r.ctx.Err() != nil {
		fmt.Fprintln(r.e.Stderr, "\nStopped.")
		return exitStatus(exitInterrupted)
	}
	fmt.Fprintf(r.e.Stderr, "lunafold: %s\n", visible(message(err)))
	var ce *contract.Error
	if errors.As(err, &ce) {
		paths, _ := ce.Details["paths"].([]string)
		files(r.e.Stderr, paths)
	}
	return errSilent
}

func (r *copiesRun) list(all bool) error {
	dir := ""
	if !all {
		var err error
		if dir, err = os.Getwd(); err != nil {
			return err
		}
	}
	list, err := r.eng.List(r.ctx, dir)
	if err != nil {
		return r.failed(err)
	}
	if r.json {
		return r.e.printJSON(contract.CopyList{Copies: list})
	}
	if len(list) == 0 {
		r.e.printf("no copies\n")
	}
	for _, c := range list {
		call, where := c.Name, ""
		if all {
			call, where = c.CopyID, " ("+c.CopyID+" of "+r.e.short(c.Project)+")"
		}
		r.e.printf("%s %s%s\n", c.Name, r.stands(c, call), where)
	}
	return nil
}

// stands says in one sentence where a copy stands, and its folder. call is how a command names it.
func (r *copiesRun) stands(c contract.LocalCopy, call string) string {
	target, folder := visible(c.Target), ". "+r.e.short(c.Path)
	switch c.State {
	case contract.CopyStateMaking:
		return "is being made" + folder
	case contract.CopyStateConflicts:
		return "does not fit together with " + target + folder
	case contract.CopyStateChecking:
		return "is being checked" + folder
	case contract.CopyStateCheckFailed:
		return "failed its check" + folder
	case contract.CopyStateReview:
		return "waits for you: `lunafold copies merge " + call + "` shows why" + folder
	case contract.CopyStateReady:
		return "passed its check" + folder
	case contract.CopyStateWaiting:
		return "waits to get into " + target + folder
	case contract.CopyStateMerged:
		return "is merged into " + target + folder
	case contract.CopyStateKept:
		return "has no folder any more, only its branch " + visible(c.Branch) + ". " + r.until(c, call)
	case contract.CopyStateSaved:
		return "is gone. " + r.until(c, call)
	}
	var has []string
	if c.Work != nil && c.Work.Commits > 0 {
		has = append(has, plural(c.Work.Commits, "commit"))
	}
	if c.Work != nil && c.Work.Files > 0 {
		has = append(has, plural(c.Work.Files, "file")+" not committed")
	}
	if len(has) == 0 {
		return "has nothing new yet" + folder
	}
	return "has " + strings.Join(has, " and ") + folder
}

func (r *copiesRun) until(c contract.LocalCopy, call string) string {
	if c.SavedUntil == nil {
		return "`lunafold copies restore " + call + "` brings it back"
	}
	return "`lunafold copies restore " + call + "` brings it back until " + time.UnixMilli(*c.SavedUntil).Local().Format("January 2")
}

// say prints where a copy stands after the command.
func (r *copiesRun) say(c contract.LocalCopy) {
	e, target := r.e, visible(c.Target)
	switch c.State {
	case contract.CopyStateConflicts:
		e.printf("%s and %s do not fit together, so nothing is merged:\n", c.Name, target)
		files(e.Stdout, c.Conflicts.Paths)
		e.printf("In %s, run `git merge %s`, put that right and commit. Then try again.\n", e.short(c.Path), c.Conflicts.Commit)
	case contract.CopyStateCheckFailed:
		r.sayFailed(c)
	case contract.CopyStateReview:
		if !r.asks { // else he was asked, and saw it
			r.showReview(c)
			e.printf("Nothing is merged. The owner answers in a terminal: `lunafold copies %s %s`\n", r.verb, c.Name)
		}
	case contract.CopyStateWaiting:
		switch c.Waiting.Reason {
		case contract.CopyWaitFiles:
			e.printf("%s is not merged yet. These files are changed, or in the way, where %s is checked out:\n", c.Name, target)
			files(e.Stdout, c.Waiting.Paths)
			e.printf("Commit them or put them away, then try again.\n")
		case contract.CopyWaitTarget:
			e.printf("%s is not merged yet: %s went on during every check. Try again.\n", c.Name, target)
		default:
			e.printf("%s is not merged yet: another git works where %s is checked out. Try again when it is done.\n", c.Name, target)
		}
	case contract.CopyStateReady:
		e.printf("%s passed its check together with %s.\n", c.Name, target)
	case contract.CopyStateMerged:
		if r.verb == "merge" && c.Merge != nil && c.Merge.Undone == nil {
			e.printf("%s is merged into %s. `lunafold copies undo %s` takes it back.\n", c.Name, target, c.Name)
		} else {
			e.printf("%s has everything of %s.\n", target, c.Name)
		}
	case contract.CopyStateKept, contract.CopyStateSaved:
		if r.verb == "undo" {
			e.printf("The merge of %s is taken back from %s.\n", c.Name, target)
		}
		e.printf("%s %s\n", c.Name, r.stands(c, c.Name))
	default:
		switch r.verb {
		case "make":
			e.printf("%s is at %s, on the branch %s. It merges into %s.\n", c.Name, e.short(c.Path), visible(c.Branch), target)
			if c.Uncommitted > 0 {
				e.printf("Not in it: %s not committed in %s\n", plural(c.Uncommitted, "file"), e.short(c.Project))
			}
			if len(c.Lacks) > 0 {
				e.printf("Not in it: %s\n", strings.Join(c.Lacks, ", "))
			}
		case "undo":
			e.printf("The merge of %s is taken back from %s. The copy keeps its work.\n", c.Name, target)
		case "restore":
			e.printf("%s is back at %s.\n", c.Name, e.short(c.Path))
		default:
			e.printf("%s has everything from %s.\n", c.Name, target)
		}
		if len(c.LeftOut) > 0 {
			e.printf("These files of it are in no commit:\n")
			files(e.Stdout, c.LeftOut)
		}
	}
}

// sayFailed prints how a check failed, and the end of what it said.
func (r *copiesRun) sayFailed(c contract.LocalCopy) {
	e, k := r.e, c.Check
	code := func() string {
		if k.ExitCode == nil {
			return "without a status"
		}
		return "with " + strconv.FormatInt(*k.ExitCode, 10)
	}
	switch k.Failure {
	case contract.CopyFailureTimeout:
		e.printf("%s failed its check: it ran longer than %v and was stopped.\n", c.Name, contract.CopyScriptTimeoutMs*time.Millisecond)
	case contract.CopyFailurePrepare:
		e.printf("%s was not checked: `%s make` ended %s.\n", c.Name, contract.CopyCopyScript, code())
	case contract.CopyFailureChangedFiles:
		e.printf("%s failed its check, which changed files that git has:\n", c.Name)
		files(e.Stdout, k.Paths)
	default:
		e.printf("%s failed its check: %s ended %s.\n", c.Name, contract.CopyCheckScript, code())
	}
	text, err := os.ReadFile(filepath.Join(e.paths().StateDir, "copies", c.CopyID+".log"))
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimRight(string(text), "\n"), "\n")
	if n := len(lines) - contract.CopyLogLinesShown; n > 0 {
		lines = lines[n:]
	}
	quoted(e.Stdout, lines)
	e.printf("All of its output: %s\n", r.log(c))
}

// copyReasons say why a copy waits for the owner (copies.md §7). The files, or the texts, stand below.
var copyReasons = map[contract.CopyReason]string{
	contract.CopyReasonCheckNew:     "The project's own check runs, which you did not see here yet",
	contract.CopyReasonNoCopyScript: "The project has no " + contract.CopyCopyScript + ", so its check may use the same database as you.\n  If it uses none, add one that only says `exit 0`: then nobody asks this again",
	contract.CopyReasonChecks:       "It changes the project's check, or what that runs",
	contract.CopyReasonTests:        "It changes tests that were there, or their settings",
	contract.CopyReasonBuild:        "It changes how the project is built",
	contract.CopyReasonRuns:         "It changes files that a tool runs by itself",
	contract.CopyReasonKey:          "It adds something shaped like a key, or changes a file for keys",
	contract.CopyReasonLeftOut:      "These files are in no commit, so they are neither checked nor merged",
}

// showReview prints everything that a yes is about.
func (r *copiesRun) showReview(c contract.LocalCopy) {
	r.e.printf("Before %s goes into %s:\n", c.Name, visible(c.Target))
	for _, item := range c.Review.Reasons {
		r.e.printf("- %s\n", copyReasons[item.Reason])
		if item.Reason != contract.CopyReasonCheckNew {
			files(r.e.Stdout, item.Paths)
			continue
		}
		for _, path := range slices.Sorted(maps.Keys(c.Review.Texts)) {
			r.e.printf("  %s\n", path)
			quoted(r.e.Stdout, strings.Split(strings.TrimRight(c.Review.Texts[path], "\n"), "\n"))
		}
	}
}

// files prints one path in each line.
func files(w io.Writer, paths []string) {
	for _, path := range paths {
		fmt.Fprintf(w, "  %s\n", visible(path))
	}
}

// quoted prints lines of somebody else, so that none passes for Lunafold's own.
func quoted(w io.Writer, lines []string) {
	for _, line := range lines {
		fmt.Fprintf(w, "  | %s\n", visible(line))
	}
}

// visible is a text of somebody else for a terminal. What cannot be seen there, or does something, stands as Go writes it,
// such as \x1b: so it hides nothing from who says yes.
func visible(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		c, n := utf8.DecodeRuneInString(s)
		switch {
		case c == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[0])
		case c == '\t', strconv.IsPrint(c):
			b.WriteRune(c)
		default:
			q := strconv.QuoteRune(c)
			b.WriteString(q[1 : len(q)-1])
		}
		s = s[n:]
	}
	return b.String()
}

// short is a path as a person writes it.
func (e *Env) short(path string) string {
	if rel, err := filepath.Rel(e.Home, path); err == nil && filepath.IsLocal(rel) {
		path = filepath.Join("~", rel)
	}
	return visible(path)
}
