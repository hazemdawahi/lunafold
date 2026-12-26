package cli

import (
	"context"
	"io"
	"runtime"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// lookBack is `lunafold back --look`: what of each project waits for the owner's look or failed, one after the other
// (environment.md §11.6). His Enter is for what he saw: when something of it changed since, it is shown again. Without a
// terminal it only lists.
func lookBack(ctx context.Context, e *Env) error {
	items, err := e.askLook(ctx)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		if e.readyOff() {
			e.printf("%s\n", readyIsOff)
		} else {
			e.printf("Nothing waits for you.\n")
		}
		return nil
	}
	if !e.Interactive || !e.Live {
		for _, it := range items {
			e.printItem(it)
		}
		return nil
	}
	here := "computer"
	if runtime.GOOS == "darwin" {
		here = "Mac"
	}
	ran, seen := false, map[string]bool{}
	for {
		// What changed since has another id, so it comes again.
		i := slices.IndexFunc(items, func(it control.LookItem) bool { return !seen[it.ID] })
		if i < 0 {
			break
		}
		it := items[i]
		seen[it.ID] = true
		e.printItem(it)
		does := "Enter runs it. s and Enter skips it."
		switch {
		case it.Yours:
			does = "Enter goes on."
		case it.Command == "":
			does = "Enter tries it again. s and Enter skips it."
		}
		e.printf("%s n and Enter: not on this %s. Ctrl+C ends.\n", does, here)
		var line string
		for line = "?"; line != "" && line != "s" && line != "n"; line = strings.ToLower(strings.TrimSpace(line)) {
			if line, err = readLine(ctx, e.Stdin); err != nil {
				return nil // Ctrl+C, or the terminal is gone: nothing runs
			}
		}
		if line == "s" || line == "" && it.Yours {
			continue
		}
		err := e.answerLook(ctx, it.ID, line == "")
		switch {
		case err == nil && line == "n":
			e.printf("Not on this %s.\n", here)
		case err == nil:
			ran = true
			e.printf("It runs now.\n")
		case contract.IsCode(err, contract.CodeConflict):
			e.printf("Something of it changed, so nothing was done.\n")
			if items, err = e.askLook(ctx); err != nil {
				return err
			}
		default:
			return err
		}
	}
	if ran {
		e.printf("See how far it is: lunafold back\n")
	}
	return nil
}

func (e *Env) askLook(ctx context.Context) ([]control.LookItem, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return e.client().BackLook(ctx)
}

func (e *Env) answerLook(ctx context.Context, id string, yes bool) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	if yes {
		return e.client().BackLookYes(ctx, id)
	}
	return e.client().BackLookNot(ctx, id)
}

// printItem shows all of what the owner says yes to: nothing of a script is cut, and no letter that he could not see is
// left out without a word.
func (e *Env) printItem(it control.LookItem) {
	e.printf("%s: %s\n", restore.Clean(it.Project), restore.Clean(it.Why))
	switch {
	case it.Command == "":
	case it.Yours:
		e.printf("  Run it yourself: %s\n", restore.Shown(it.Command))
	default:
		e.printf("  It runs: %s\n", restore.Shown(it.Command))
	}
	for _, s := range it.Scripts {
		for i, line := range strings.Split(strings.TrimRight(s.Line, "\n"), "\n") {
			if i == 0 {
				e.printf("  %s: %s\n", restore.Shown(s.Name), restore.Shown(line))
			} else {
				e.printf("    %s\n", restore.Shown(line))
			}
		}
	}
	if len(it.Hosts) > 0 {
		e.printf("  Packages come from: %s\n", restore.Shown(strings.Join(it.Hosts, ", ")))
	}
	if len(it.Files) > 0 {
		e.printf("  A server changed:\n")
		for _, f := range it.Files {
			e.printf("    %s\n", restore.Shown(f))
		}
		if it.More > 0 {
			e.printf("    and %d more\n", it.More)
		}
	}
}

// readLine reads one line and no byte more. The end of ctx ends it: the read itself goes on until the command does.
func readLine(ctx context.Context, in io.Reader) (string, error) {
	type read struct {
		line string
		err  error
	}
	got := make(chan read, 1)
	go func() {
		var line []byte
		one := make([]byte, 1)
		for {
			n, err := in.Read(one)
			if n == 1 && one[0] == '\n' {
				got <- read{string(line), nil}
				return
			}
			if n == 1 {
				line = append(line, one[0])
			}
			if err != nil {
				got <- read{"", err}
				return
			}
		}
	}()
	select {
	case r := <-got:
		return r.line, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
