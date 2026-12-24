package keeper

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// The same command again (jobs.md §3.1).

const (
	stillRuns = "[Lunafold: not started. The same command has been running here since %s (%s). Wait for it with jobs_wait. " +
		"To run it on newer files, end it with jobs_stop first.]\n"
	alsoRuns = "[Lunafold: not started. The same command has been running here since %s (%s). Follow it with jobs_wait. " +
		"To run a second one, send the command again.]\n"
	wasCutOff = "[Lunafold: not started. The same command was cut off, and nobody knows whether it finished (%s). " +
		"Check what it changed. To run it, send the command again.]\n"
)

// again is what the agent reads in the place of a command that is not started, "" for one that is. ids are the jobs without an
// end, and stops waits for one that somebody is ending already.
func again(dir string, ids []string, rec contract.JobRecord, stops func(*jobs.Folder, *contract.JobStop)) string {
	command := shown(rec.Cwd, rec.Command)
	if rec.Command == unnamed || slices.ContainsFunc(command.words, isScript) {
		return ""
	}
	type found struct {
		*jobs.Folder
		look contract.Job
	}
	var others []found // these hold up the first try only
	for _, id := range ids {
		f, err := jobs.Open(dir, id)
		if err != nil {
			continue
		}
		defer f.Close()
		l, err := f.Look()
		switch {
		case err != nil || !command.same(shown(l.Cwd, l.Command)):
		case l.State == contract.JobLost:
			if !command.isTestRun() {
				others = append(others, found{f, l})
			}
		case l.State != contract.JobRunning || l.Main != nil || l.Followed:
		case l.StopAsked != nil:
			stops(f, l.StopAsked)
		case !l.Quiet(time.Now()) && l.ConversationID != nil && rec.ConversationID != nil && *l.ConversationID == *rec.ConversationID:
			return fmt.Sprintf(stillRuns, since(l.StartedAt), id)
		default:
			others = append(others, found{f, l})
		}
	}
	answer := ""
	for _, o := range others { // all of them are told now, so the next try is started
		switch {
		case !o.TellOnce(o.look.State) || answer != "":
		case o.look.State == contract.JobLost:
			answer = fmt.Sprintf(wasCutOff, o.ID)
		default:
			answer = fmt.Sprintf(alsoRuns, since(o.look.StartedAt), o.ID)
		}
	}
	return answer
}

// since is a time as a person of this machine writes it, with the day when it is not today.
func since(ms int64) string {
	t, now := time.UnixMilli(ms), time.Now()
	if t.YearDay() != now.YearDay() || t.Year() != now.Year() {
		return t.Format("Jan 2, 15:04")
	}
	return t.Format("15:04")
}

// aCommand is a command without what only changes how its output is shown, and the folder that it works in.
type aCommand struct {
	folder string
	words  []string
}

func shown(cwd, command string) aCommand {
	c := aCommand{cwd, slices.DeleteFunc(jobs.Words(strings.TrimSpace(command)), func(w string) bool { return w == "2>&1" })}
	for len(c.words) > 3 && c.words[0] == "cd" && c.words[2] == "&&" {
		dir, ok := folderOf(c.words[1])
		if !ok {
			break
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(c.folder, dir)
		}
		c.folder, c.words = filepath.Clean(dir), c.words[3:]
	}
	for {
		rest, filter := jobs.CutFilter(c.words)
		if filter == "" {
			return c
		}
		c.words = rest
	}
}

// folderOf is the folder that a word of a command names, false for one that only the shell can tell.
func folderOf(w string) (string, bool) {
	home := ""
	if rest, ok := strings.CutPrefix(w, "~"); ok && (rest == "" || rest[0] == '/') {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return "", false
		}
		if w = strings.TrimPrefix(rest, "/"); w == "" {
			return home, true
		}
	}
	dir, rest, ok := word(w)
	return filepath.Join(home, dir), ok && rest == ""
}

func (c aCommand) same(d aCommand) bool {
	if !slices.Equal(c.words, d.words) {
		return false
	}
	if c.folder == d.folder {
		return true
	}
	a, err := os.Stat(c.folder)
	b, err2 := os.Stat(d.folder)
	return err == nil && err2 == nil && os.SameFile(a, b)
}

// scripts are Lunafold's own steps of a project: each run counts.
var scripts = []string{"machine-setup.sh", "setup.sh", "start.sh", "check.sh"}

func isScript(w string) bool {
	name, rest, ok := word(w)
	return ok && rest == "" && slices.Contains(scripts, filepath.Base(name))
}

var (
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	python     = regexp.MustCompile(`^python[0-9.]*$`)
	runners    = []string{"pytest", "jest", "vitest", "mocha", "ava"}
	// runnersOf are the programs that run tests with the word behind them.
	runnersOf = map[string]string{"playwright": "test", "node": "--test", "go": "test", "cargo": "test"}
)

// isTestRun reports whether the command is one plain run of tests. That does no harm when it runs twice, so one that was cut
// off starts again without a word.
func (c aCommand) isTestRun() bool {
	text := strings.Join(c.words, " ") // with an operator as a word of its own
	if strings.ContainsAny(text, ";&|<>`\n") || strings.Contains(text, "$(") || slices.Contains(c.words, "(") {
		return false
	}
	at := slices.IndexFunc(c.words, func(w string) bool { return !assignment.MatchString(w) })
	if at < 0 {
		return false
	}
	words := append(slices.Clone(c.words[at:]), "", "", "") // so that three more can be asked for
	switch words[0] {
	case "npm", "pnpm", "yarn", "bun":
		script := words[1]
		if script == "run" {
			script = words[2]
		}
		if script == "test" || strings.HasPrefix(script, "test:") {
			return true
		}
	}
	switch {
	case slices.Contains([]string{"npx", "pnpm", "yarn", "bunx"}, words[0]):
		words = words[1:]
	case words[0] == "uv" && words[1] == "run":
		words = words[2:]
	}
	program := filepath.Base(words[0])
	return slices.Contains(runners, program) || words[1] != "" && runnersOf[program] == words[1] ||
		python.MatchString(program) && words[1] == "-m" && (words[2] == "pytest" || words[2] == "unittest")
}
