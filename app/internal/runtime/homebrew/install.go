package homebrew

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// How an Install ends without the tool. machine.Why has the words of an ErrFailed that a program said. Every other error is
// none of the tool's: a stop, or a *machine.NoRoom.
var (
	ErrBusy     = errors.New("another program of Homebrew is at work")
	ErrPassword = errors.New("it wants the Mac's password")
	ErrFailed   = errors.New("it did not install")
	ErrUnbuilt  = errors.New("Homebrew would build it here")
)

// quiet are Homebrew's own switches: it does not update itself, upgrades and removes nothing that is here, and never asks.
var quiet = []string{"HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_INSTALL_UPGRADE=1", "HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1",
	"HOMEBREW_NO_INSTALL_CLEANUP=1", "HOMEBREW_NO_AUTOREMOVE=1", "HOMEBREW_NO_ASK=1", "HOMEBREW_NO_ENV_HINTS=1", "HOMEBREW_NO_ANALYTICS=1"}

type brew struct {
	m      machine.Machine
	prefix string
	name   string
	cask   bool
}

// Install installs one of Homebrew's own tools. nil also means that it was here already.
func Install(ctx context.Context, m machine.Machine, name string, cask bool) error {
	prefix, ok := Find()
	if !ok {
		return ErrBusy // it is being installed or taken away
	}
	if !(contract.HomebrewPackage{Name: name, Version: "0"}).Valid() {
		return fmt.Errorf("%w: its name is not one of Homebrew's", ErrFailed)
	}
	b, kind := brew{m, prefix, name, cask}, "--formula"
	if cask {
		kind = "--cask"
		if here, err := b.plain(ctx); here || err != nil {
			return err
		}
	}
	// HOMEBREW_NO_INSTALL_UPGRADE holds for the tool alone: what it needs would still be upgraded. Only a dry run says so, and
	// that something would be built here, for up to hours: on a Mac that Homebrew has no finished builds for.
	would, err := b.ask(ctx, "install", "--dry-run", kind, name)
	if err != nil {
		return b.verdict(ctx, err)
	}
	why, not := "that would upgrade tools that are here", error(ErrFailed)
	if strings.Contains(would, " would build from source") {
		why, not = "it has no finished build for this Mac", ErrUnbuilt
	} else if !strings.Contains(would, "Would upgrade ") {
		return b.verdict(ctx, b.do(ctx, machine.Command{Args: []string{"install", kind, name}}))
	}
	would += "\nLunafold did not install " + name + ": " + why + ".\n"
	_ = m.Run(ctx, machine.Command{Name: logName, Dir: prefix, Args: []string{"/bin/cat"}, Stdin: []byte(would), Limit: limit})
	return fmt.Errorf("%w: %s", not, why)
}

const (
	logName = "homebrew" // the log that restore.Notes names
	limit   = contract.HomebrewInstallTimeoutMs * time.Millisecond
	idle    = contract.HomebrewIdleMs * time.Millisecond
)

func (b brew) do(ctx context.Context, c machine.Command) error {
	c.Name, c.Dir, c.Env, c.Limit, c.Idle = logName, b.prefix, quiet, limit, idle
	c.Args = append([]string{filepath.Join(b.prefix, "bin", "brew")}, c.Args...)
	return b.m.Do(ctx, c)
}

// ask has the time of an install, and not machine.Ask's: the first question fetches the list of all tools.
func (b brew) ask(ctx context.Context, args ...string) (string, error) {
	var out strings.Builder
	err := b.do(ctx, machine.Command{Args: args, Stdout: &out})
	return out.String(), err
}

var (
	busyRe = regexp.MustCompile(`process has already locked |[Pp]lease wait for it to finish or terminate it`)
	sudoRe = regexp.MustCompile(`(?m)^sudo: .*(?:terminal|password|tty)`)
	hereRe = regexp.MustCompile(`(?m)^Error: (\S+) \S+ is already installed`)
)

// verdict makes one of this package's errors of a program's end.
func (b brew) verdict(ctx context.Context, err error) error {
	var full *machine.NoRoom
	if err == nil || ctx.Err() != nil || errors.As(err, &full) {
		return err
	}
	said := ""
	var e *machine.ExitError
	if errors.As(err, &e) {
		said = e.Tail
	}
	here := hereRe.FindStringSubmatch(said)
	switch {
	case here != nil && here[1] == b.name: // an older one, which stays
		return nil
	case busyRe.MatchString(said):
		return fmt.Errorf("%w: %w", ErrBusy, err)
	case b.cask && sudoRe.MatchString(said):
		return fmt.Errorf("%w: %w", ErrPassword, err)
	}
	return fmt.Errorf("%w: %w", ErrFailed, err)
}

// appsFolder is where Homebrew puts an app whose answer does not say it.
const appsFolder = "/Applications"

// plain asks Homebrew what the cask does. here means that the app is here already, from whomever. The error is nil for a
// plain app: one that is only copied and linked, to places where this person may write.
func (b brew) plain(ctx context.Context) (here bool, err error) {
	out, err := b.ask(ctx, "info", "--json=v2", "--cask", b.name)
	if err != nil {
		return false, b.verdict(ctx, err)
	}
	var info struct {
		Casks []struct {
			Tap       string                       `json:"tap"`
			Installed string                       `json:"installed"`
			DependsOn map[string]json.RawMessage   `json:"depends_on"`
			Artifacts []map[string]json.RawMessage `json:"artifacts"`
		} `json:"casks"`
	}
	if err := json.Unmarshal([]byte(out[max(0, strings.Index(out, "{")):]), &info); err != nil || len(info.Casks) != 1 {
		return false, fmt.Errorf("%w: Homebrew's answer about it has another form", ErrFailed)
	}
	c := info.Casks[0]
	if c.Installed != "" {
		return true, nil
	}
	if c.Tap != "homebrew/cask" {
		return false, fmt.Errorf("%w: it is not one of Homebrew's own", ErrFailed)
	}
	comes, password := false, len(c.DependsOn["cask"]) > 0 // of another cask nobody asked what it does
	for _, artifact := range c.Artifacts {
		for kind, value := range artifact {
			switch kind {
			case "app", "binary", "font":
				comes = true
				at := target(kind, value, artifact["target"])
				if _, err := os.Lstat(at); err == nil && kind == "app" {
					here = true
				}
				password = password || at != "" && !mayWrite(filepath.Dir(at))
			case "target", "zap", "uninstall", "manpage", "bash_completion", "zsh_completion", "fish_completion", "pwsh_completion",
				"generate_completions_from_executable":
			default: // a package, an installer, a script
				password = true
			}
		}
	}
	if !here && (password || !comes) {
		return false, ErrPassword
	}
	return here, nil
}

// target is where an artifact goes, "" when nobody says it.
func target(kind string, value, target json.RawMessage) string {
	var at string
	var names []json.RawMessage
	if json.Unmarshal(target, &at) == nil && filepath.IsAbs(at) {
		return at
	}
	if kind != "app" || json.Unmarshal(value, &names) != nil || len(names) == 0 || json.Unmarshal(names[0], &at) != nil {
		return ""
	}
	return filepath.Join(appsFolder, filepath.Base(at))
}
