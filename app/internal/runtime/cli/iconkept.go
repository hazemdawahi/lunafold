package cli

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
)

// keepsIcon reports whether the daemon that this program becomes starts Lunafold's icon (config.md §7): on a Mac, where the program
// has one and a person sits at the screen. On a PC the supervisor does it.
func (e *Env) keepsIcon(built bool, goos string) bool {
	return built && contract.OS(goos) == contract.OSDarwin && yes.HasScreen(e.getenv)
}

// bringIcon is `lunafold tray`. The icon belongs to the background program, never to this terminal: so it has that one's
// environment and version, and ends with it.
func (e *Env) bringIcon(ctx context.Context) error {
	if e.iconRuns() {
		e.printf("Lunafold's icon is there already.\n")
		return nil
	}
	err := e.client().BringIcon(ctx)
	if contract.IsCode(err, contract.CodeNotSupported) {
		return errors.New("Lunafold has no icon now, since it was not started at this computer's screen. There, type lunafold daemon stop and then lunafold daemon start")
	}
	if err != nil {
		return err
	}
	e.printf("Lunafold brings its icon back.\n")
	return nil
}

// endAtEOF ends this program when its input ends: the daemon that started the icon holds the other end, so the icon goes with it,
// also after kill -9. At once: with an open menu the icon would go on until that is closed.
func endAtEOF(in io.Reader) {
	_, _ = io.Copy(io.Discard, in)
	os.Exit(exitOK)
}
