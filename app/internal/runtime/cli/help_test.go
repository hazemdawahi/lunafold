package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// asPerson runs a line as somebody types it who has Lunafold as people get it.
func asPerson(t *testing.T, r *rig, args ...string) (code int, out, errOut string) {
	t.Helper()
	e, o, eo := r.env("", args...)
	e.Environ = nil
	code = Run(t.Context(), e)
	return code, o.String(), eo.String()
}

// The first page is one sentence and what a person types, in the order in which it is needed.
func TestTheFirstPageOfTheHelp(t *testing.T) {
	r := newRig(t, true)
	const want = `Lunafold keeps your projects folder the same on all your computers and servers,
and runs a command on any of them.

  lunafold status                       See if your folder is in sync
  lunafold machines                     List your computers and servers
  lunafold run <machine> -- <command>   Run a command on another machine
  lunafold jobs                         See your commands on all machines
  lunafold yes                          Answer what waits for your yes
  lunafold projects                     List your projects
  lunafold projects --keep-here <name>  Keep one on this computer only
  lunafold history <file or folder>     List older versions
  lunafold restore <file or folder>     Bring a version or a deleted file back
  lunafold values allow <server>        Let a server use your .env values
  lunafold add <user@server>            Connect a server
  lunafold remove <name>                Take a machine off your list
  lunafold open                         Open your hub's page in your browser
  lunafold doctor                       Find out what is wrong on this computer

More about one: lunafold help run
All commands: lunafold help --all
`
	for _, args := range [][]string{{"help"}, {"--help"}, {"-h"}} {
		if code, out, errOut := asPerson(t, r, args...); code != exitOK || out != "" || errOut != want {
			t.Errorf("%v: exit %d, %q\n%s", args, code, out, errOut)
		}
	}
	if code, _, errOut := asPerson(t, r, "sttus"); code != exitUsage || errOut != "lunafold: unknown command \"sttus\"\n\n"+want {
		t.Errorf("a word that is no command: exit %d\n%s", code, errOut)
	}
	if code, _, errOut := asPerson(t, r, "help", "sttus"); code != exitUsage || !strings.HasPrefix(errOut, "lunafold: unknown command \"sttus\"\n") {
		t.Errorf("its help: exit %d\n%s", code, errOut)
	}
}

// Every command that the first page names has its own help, with each of its options in words, and no line is too wide for a window.
func TestTheHelpOfEachCommand(t *testing.T) {
	r := newRig(t, true)
	fits := func(what, text string) {
		t.Helper()
		for _, l := range strings.Split(text, "\n") {
			if utf8.RuneCountInString(l) > helpColumns {
				t.Errorf("%s has a line of %d characters: %s", what, utf8.RuneCountInString(l), l)
			}
		}
	}
	_, _, all := asPerson(t, r, "help", "--all")
	fits("help --all", all)
	cmds, option := commands(), regexp.MustCompile(`--[a-z][a-z-]*`)
	for _, c := range firstHelp {
		name, _, _ := strings.Cut(c[0], " ")
		if _, ok := cmds[name]; !ok || len(helps[name].more) == 0 {
			t.Errorf("the first page names %s: there %v, its help %v", name, ok, helps[name])
			continue
		}
		if !strings.Contains(all, "\n  lunafold "+name) {
			t.Errorf("help --all leaves out %s:\n%s", name, all)
		}
		code, out, errOut := asPerson(t, r, "help", name)
		if code != exitOK || out != "" || !strings.HasPrefix(errOut, "  lunafold "+name) {
			t.Errorf("help %s: exit %d, %q\n%s", name, code, out, errOut)
		}
		fits("help "+name, errOut)
		usage, words, _ := strings.Cut(errOut, "\n\n")
		for _, o := range option.FindAllString(usage, -1) {
			if !strings.Contains(words, o) {
				t.Errorf("help %s does not say what %s does:\n%s", name, o, errOut)
			}
		}
		if name == "add" { // the package answers for this one
			continue
		}
		if code, _, same := asPerson(t, r, name, "--help"); code != exitOK || same != errOut {
			t.Errorf("%s --help: exit %d, not the same as help %s:\n%s", name, code, name, same)
		}
	}
	for name := range helps {
		if _, ok := cmds[name]; !ok {
			t.Errorf("a help for %s, which is no command", name)
		}
	}
}

func TestTheHelpOfRun(t *testing.T) {
	r := newRig(t, true)
	const want = `  lunafold run <machine> [--results <path>...] [--live] [--older-files]
      [--without-env] -- <command>

Runs a command on another machine, in the folder where you are now. It starts
as soon as the files of this project are there. When lunafold jobs says so, you
can close this computer.

Files that the command writes come back by themselves. What git ignores stays
there, until you name it with --results.

  --results <path>...  bring back these files or folders too
  --live               send your edits there while it runs, as for a dev server
  --older-files        start without the edits that wait for another command
  --without-env        start without the .env values of the project

For example: lunafold run gpu-box --results outputs/ -- python train.py
`
	for _, args := range [][]string{{"help", "run"}, {"run", "--help"}, {"run", "-h"}, {"run", "gpu-box", "--help"}, {"run", "gpu-box", "--help", "--", "ls"}} {
		if code, out, errOut := asPerson(t, r, args...); code != exitOK || out != "" || errOut != want {
			t.Errorf("%v: exit %d, %q\n%s", args, code, out, errOut)
		}
	}
	// What stands behind the -- belongs to the command.
	if got := helpAsked([]string{"run", "gpu-box", "--", "python", "--help"}); got != "" {
		t.Errorf("the help of the command was taken for ours: %q", got)
	}
	for _, args := range [][]string{{"claude", "--help"}, {"add", "--help"}, {"setup", "--help"}, {"status"}, {"hook", "Stop", "--help"}, {"help", "help"}, {"help"}} {
		if got := helpAsked(args); got != "" {
			t.Errorf("%v asks for our help of %q", args, got)
		}
	}
	for _, args := range [][]string{{"jobs", "read", "--help"}, {"values", "allow", "-h"}, {"sync", "pause", "--help"}, {"history", "x", "--help"}, {"projects", "--keep-here", "--help"}} {
		_, _, want := asPerson(t, r, "help", args[0])
		if code, out, errOut := asPerson(t, r, args...); code != exitOK || out != "" || errOut != want {
			t.Errorf("%v: exit %d, %q\n%s", args, code, out, errOut)
		}
	}
	if code, _, errOut := asPerson(t, r, "help", "help"); code != exitOK || !strings.HasPrefix(errOut, whatItIs) {
		t.Errorf("help help: exit %d\n%s", code, errOut)
	}
}

// Who forgets the -- reads what to type.
func TestRunSaysHowItIsTyped(t *testing.T) {
	r := newRig(t, true)
	for want, args := range map[string][]string{
		"put your command behind --, for example: lunafold run gpu-box -- python train.py":   {"run", "gpu-box", "python", "train.py"},
		"name a machine and a command, for example: lunafold run gpu-box -- python train.py": {"run"},
	} {
		if code, _, errOut := asPerson(t, r, args...); code != exitUsage || !strings.HasPrefix(errOut, "lunafold: "+want+"\n") {
			t.Errorf("%v: exit %d\n%s", args, code, errOut)
		}
	}
}

// ours are words of the code, of Go and of the network, which no line for a person has.
var ours = regexp.MustCompile(`(?i)\b(router|daemon is|namespace|dial|tcp|EOF|invalid character|unmarshal)\b|https?://|127\.0\.0\.1|localhost`)

// What goes wrong between this computer and its hub is told in plain words, whatever the network said.
func TestNoRawErrorOfTheHub(t *testing.T) {
	r := newRig(t, true)
	cut := func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}
	page := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			fmt.Fprint(w, body)
		}
	}
	taken := `{"error":{"code":"unauthorized","message":"the device token is not valid"}}`
	var answer atomic.Pointer[http.HandlerFunc] // a try that nobody waits for any more can still come
	r.router.Handle("GET /v1/status", func(w http.ResponseWriter, req *http.Request) { (*answer.Load())(w, req) })
	for name, c := range map[string]struct {
		answer http.HandlerFunc
		want   string
	}{
		"no answer":              {cut, "this computer has no connection to your hub"},
		"a page of somebody":     {page(http.StatusForbidden, "<html>Access denied</html>"), ""},
		"a page that says ok":    {page(http.StatusOK, "<html>Sign in to this WiFi</html>"), ""},
		"taken off the machines": {page(http.StatusUnauthorized, taken), statustext.TakenOff},
	} {
		answer.Store(&c.answer)
		code, out, errOut := asPerson(t, r, "machines")
		if code != exitError || !strings.HasPrefix(errOut, "lunafold: ") || c.want != "" && errOut != "lunafold: "+c.want+"\n" || ours.MatchString(out+errOut) {
			t.Errorf("%s: exit %d, %q, %q", name, code, out, errOut)
		}
	}
	for want, err := range map[string]error{
		notRunning: control.ErrDaemonDown,
		"no answer came in time. Try again in a minute": fmt.Errorf("get: %w", context.DeadlineExceeded),
		"it was stopped":                    context.Canceled,
		statustext.TakenOff:                 contract.NewError(contract.CodeUnauthorized, "the device token is not valid"),
		"no such project":                   errors.New("no such project"),
		"/a/b: " + fs.ErrPermission.Error(): &fs.PathError{Op: "open", Path: "/a/b", Err: fs.ErrPermission},
	} {
		if got := message(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// The commands that a person types are each in the help of all, and the inner ones go on working behind it.
func TestHelpAllNamesWhatIsThere(t *testing.T) {
	r := newRig(t, true)
	_, _, all := asPerson(t, r, "help", "--all")
	for _, name := range []string{"sync", "review", "spaces", "daemon", "tray", "runner", "keychain", "version"} {
		if !strings.Contains(all, "\n  lunafold "+name) {
			t.Errorf("help --all leaves out %s:\n%s", name, all)
		}
	}
	first := strings.Split(all, "\n")
	if !slices.Contains(first, "  lunafold status [--watch] [--json]") {
		t.Errorf("status:\n%s", all)
	}
}

// Settings that are damaged are named with their file, and not with what a decoder says of them.
func TestDamagedSettings(t *testing.T) {
	r := newRig(t, true)
	e, _, _ := r.env("")
	file := e.paths().ConfigFile
	if err := os.WriteFile(file, []byte("{\"version\": 1,,}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := asPerson(t, r, "machines"); code != exitError || out != "" || errOut != "lunafold: the settings in "+file+" are damaged, so Lunafold cannot read them\n" {
		t.Errorf("exit %d, %q, %q", code, out, errOut)
	}
}
