package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// helpColumns is the width that no line of the help is longer than, but for the line that an agent's tools are added with: that
// one is copied whole.
const helpColumns = 80

const whatItIs = "Lunafold keeps your projects folder the same on all your computers and servers,\nand runs a command on any of them."

// helpOf is the help of a command that a person types: what it does, its options in words, and an example.
type helpOf struct {
	more []string
	rows [][2]string
	like string
}

// firstHelp is what `lunafold help` lists: what a person types, in the order in which they need it.
var firstHelp = [][2]string{
	{"status", "See if your folder is in sync"},
	{"machines", "List your computers and servers"},
	{"run <machine> -- <command>", "Run a command on another machine"},
	{"jobs", "See your commands on all machines"},
	{"yes", "Answer what waits for your yes"},
	{"projects", "List your projects"},
	{"projects --keep-here <name>", "Keep one on this computer only"},
	{"history <file or folder>", "List older versions"},
	{"restore <file or folder>", "Bring a version or a deleted file back"},
	{"values allow <server>", "Let a server use your .env values"},
	{"add <user@server>", "Connect a server"},
	{"remove <name>", "Take a machine off your list"},
	{"open", "Open your hub's page in your browser"},
	{"doctor", "Find out what is wrong on this computer"},
}

var forScripts = [2]string{"--json", "print it for a script"}

var helps = map[string]helpOf{
	"status": {
		more: []string{"Says if your folder is in sync. If not, it names what waits, and why."},
		rows: [][2]string{{"--watch", "print each change, until you press Ctrl-C"}, forScripts},
	},
	"machines": {
		more: []string{"Lists your computers and servers, what each one has, and if it is there now."},
		rows: [][2]string{forScripts},
	},
	"run": {
		more: []string{"Runs a command on another machine, in the folder where you are now. It starts",
			"as soon as the files of this project are there. When lunafold jobs says so, you",
			"can close this computer.", "",
			"Files that the command writes come back by themselves. What git ignores stays",
			"there, until you name it with --results."},
		rows: [][2]string{
			{"--results <path>...", "bring back these files or folders too"},
			{"--live", "send your edits there while it runs, as for a dev server"},
			{"--older-files", "start without the edits that wait for another command"},
			{"--without-env", "start without the .env values of the project"},
		},
		like: "lunafold run gpu-box --results outputs/ -- python train.py",
	},
	"jobs": {
		more: []string{"Lists the commands that run on your machines, and those of the last 7 days."},
		rows: [][2]string{
			{"read <id or name>", "show what one printed"},
			{"--from <byte>", "show it from there on"},
			{"stop <id or name>", "end one, and everything that it started"},
			{"on", "let your other machines run commands on this computer"},
			{"off", "let none of them do it"},
			forScripts,
		},
		like: "lunafold jobs read \"python train.py\"",
	},
	"yes": {
		more: []string{"Shows what waits for your yes, such as a new computer, and asks you about it."},
		rows: [][2]string{
			{"--waiting", "ask, and say nothing when nothing waits"},
			{"--new-key", "make a new password or passkey for your yes"},
			{"--new-code", "make a new recovery code"},
			{"--code", "open your .env values with your recovery code"},
		},
	},
	"projects": {
		more: []string{"Lists your projects, and on which machines each one is."},
		rows: [][2]string{
			{"--keep-here <name or path>", "keep a project on this computer only"},
			{"--sync-again <name or path>", "let it go to your other machines again"},
			{"--all", "list also those that you did not use for long"},
			forScripts,
		},
	},
	"history": {
		more: []string{"Lists the older versions of a file, or what changed in a folder. Without a", "name: in the folder where you are now. Your hub keeps them for 30 days."},
		rows: [][2]string{{"--all", "list all of them"}, forScripts},
		like: "lunafold history notes.txt",
	},
	"restore": {
		more: []string{"Brings back a version of a file, or a file or folder that was deleted.", "To see the versions: lunafold history <file>"},
		rows: [][2]string{
			{"--all", "bring back every delete in the folder, not only the last"},
			{"--yes", "do not ask first"},
			forScripts,
		},
		like: "lunafold restore notes.txt 12",
	},
	"values": {
		more: []string{"The values in your .env files go sealed from computer to computer. Your hub", "cannot read them. A server gets them only after your yes."},
		rows: [][2]string{
			{"allow <server>", "let a server use them, for one project or for all"},
			{"take-back <server>", "take them back from it"},
			{"send", "send those of a folder now"},
			{"forget", "let your hub forget those of a folder"},
			{"bring", "get those that wait for this computer"},
			{"make NAME...", "write new random values that nobody sees into .env"},
			{"--file <path>", "write them into this file"},
		},
		like: "lunafold values allow gpu-box shop",
	},
	"add": {
		more: []string{"Connects a server over SSH. It gets your whole folder after your yes, without", "the projects that you keep on one computer."},
		rows: [][2]string{{"[add options]", "npx lunafold add --help lists them"}},
		like: "npx lunafold add sam@gpu-box",
	},
	"remove": {
		more: []string{"Takes a machine off your list. It gets nothing new, and the files that it has", "stay on it."},
	},
	"open": {
		more: []string{"Opens your hub's page in your browser: your machines, your jobs, and what waits."},
		rows: [][2]string{{"--new", "let in a browser that is new there"}},
	},
	"doctor": {
		more: []string{"Checks this computer and says under each fault what repairs it."},
		rows: [][2]string{forScripts},
	},
	"sync": {
		rows: [][2]string{
			{"pause", "pause the sync on this computer for 2 hours"},
			{"--for 30m", "pause it for this long"},
			{"resume", "end the pause"},
			{"flush", "send your changes now"},
			{"rescan", "look through the whole folder again"},
			{"confirm", "take what waits: many deletes, or many changes of a server"},
			{"reject", "do not take it: the older files come back"},
		},
	},
	"review": {
		more: []string{"Shows what a server changed that could run a program on this computer, such as a", "git hook. It waits here until you accept or reject it."},
	},
}

// helpAsked is the command whose help a command line wants: "help run", "run --help", "jobs read --help". "" for every other line. What
// stands behind a -- belongs to the command of a run, and the package answers for its own two.
func helpAsked(args []string) string {
	switch {
	case args[0] == "help":
		if len(args) > 1 && args[1] != "help" {
			return args[1]
		}
		return ""
	case slices.Contains([]string{startsAgent, "hook", "setup", "add"}, args[0]):
		return ""
	}
	if cut := slices.Index(args, "--"); cut >= 0 {
		args = args[:cut]
	}
	if len(args) > 1 && slices.ContainsFunc(args[1:], func(a string) bool { return a == "--help" || a == "-h" }) {
		return args[0]
	}
	return ""
}

// firstPage is `lunafold help`.
func (e *Env) firstPage() {
	fmt.Fprintf(e.Stderr, "%s\n\n", whatItIs)
	for _, c := range firstHelp {
		fmt.Fprintf(e.Stderr, "  lunafold %-27s  %s\n", c[0], c[1])
	}
	fmt.Fprintf(e.Stderr, "\nMore about one: lunafold help run\nAll commands: lunafold help --all\n")
	if lines := e.toolLines(); len(lines) > 0 {
		fmt.Fprintf(e.Stderr, "\n%s\n", strings.Join(lines, "\n"))
	}
}

// helpFor is `lunafold help <command>`.
func (e *Env) helpFor(name string, c command) {
	for _, l := range usageLines(usageWords(e.sleeping(), c.usage)) {
		fmt.Fprintln(e.Stderr, l)
	}
	h := helps[name]
	if len(h.more) > 0 {
		fmt.Fprintf(e.Stderr, "\n%s\n", strings.Join(h.more, "\n"))
	}
	wide := 0
	for _, r := range h.rows {
		wide = max(wide, len(r[0]))
	}
	for i, r := range h.rows {
		if i == 0 {
			fmt.Fprintln(e.Stderr)
		}
		fmt.Fprintf(e.Stderr, "  %-*s  %s\n", wide, r[0], r[1])
	}
	if h.like != "" {
		fmt.Fprintf(e.Stderr, "\nFor example: %s\n", h.like)
	}
}

// usageLines are a usage as the help shows it: a line for each form of the command, and what is too long goes on in the next one.
func usageLines(usage string) (out []string) {
	name, _, _ := strings.Cut(usage, " ")
	for _, form := range strings.Split(strings.ReplaceAll(usage, " | "+name+" ", "\n"+name+" "), "\n") {
		l := "  lunafold"
		for _, w := range strings.Fields(form) {
			if len(l)+1+len(w) > helpColumns {
				out = append(out, l)
				l = "     "
			}
			l += " " + w
		}
		out = append(out, l)
	}
	return out
}

// allCommands is `lunafold help --all`: how each command is written, also those that Lunafold and its setup type themselves.
func (e *Env) allCommands(cmds map[string]command) {
	fmt.Fprintln(e.Stderr, "All commands. More about one: lunafold help <command>")
	for _, name := range []string{"status", "machines", "run", "jobs", "yes", "projects", "history", "restore", "values", "add", "remove", "open", "doctor", "sync", "review", "spaces", "stop",
		"mode", "machine", "start", "sessions", "ports", "agent", "bring-back", startsAgent, "daemon", "tray", "runner", "hooks", "hook", "keychain", "devices", "setup", "version"} {
		if _, sleeps := asleepCommands[name]; e.backgroundOnly() && (name == startsAgent || slices.Contains(sessionCommands, name)) || sleeps && !e.sleeping().Awake(asleepCommands[name]) {
			continue
		}
		for _, l := range usageLines(usageWords(e.sleeping(), cmds[name].usage)) {
			fmt.Fprintln(e.Stderr, l)
		}
	}
}

// helpAnswer answers a line that asks for help. false: it asks for none.
func (e *Env) helpAnswer(cmds map[string]command) (code int, asked bool) {
	name := helpAsked(e.Args)
	c, ok := cmds[name]
	switch {
	case name == "" && !slices.Contains([]string{"help", "--help", "-h"}, e.Args[0]):
		return 0, false
	case name == "--all" || name == "" && len(e.Args) > 1 && e.Args[1] == "--all":
		e.allCommands(cmds)
	case name == "" || name == "--help" || name == "-h":
		e.firstPage()
	case !ok:
		return e.unknown(name), true
	case name != "stop" && asleepCommands[name] != "" && !e.sleeping().Awake(asleepCommands[name]):
		return e.notHere(asleepCommands[name]), true
	default:
		e.helpFor(name, c)
	}
	return exitOK, true
}

func (e *Env) unknown(name string) int {
	fmt.Fprintf(e.Stderr, "lunafold: unknown command %q\n\n", name)
	e.firstPage()
	return exitUsage
}

// notHere says of a feature that this version does not have it.
func (e *Env) notHere(f contract.Feature) int {
	if f == contract.FeatureSessions {
		fmt.Fprintln(e.Stderr, noSessions)
	} else {
		fmt.Fprintln(e.Stderr, contract.NotInThisVersion)
	}
	return exitError
}
