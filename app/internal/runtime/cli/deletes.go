package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// `lunafold sync confirm` and `lunafold sync reject` without an id: the owner's answer to many deletes that wait on this machine
// (state.md §18.7).

// openAsker opens what asks the owner on this computer for his yes; the caller ends it. nil: this build has nothing that asks.
var openAsker func(ctx context.Context, e *Env) (signing.Asker, func(), error)

const nothingHeld = "No deletes wait here."

// nothingHere is the answer where no deletes wait: what servers changed can wait at the hub all the same.
func (e *Env) nothingHere(ctx context.Context) {
	lines := e.serversHold(ctx)
	if len(lines) == 0 {
		lines = []string{nothingHeld}
	}
	e.printf("%s\n", strings.Join(lines, "\n"))
}

// nothingDeleted begins the answer to a no: the files stay everywhere.
const nothingDeleted = "Nothing is deleted on your other machines. "

// confirmDeletes asks for the yes, with the finger or the password, and gives it to the daemon.
func confirmDeletes(ctx context.Context, e *Env) error {
	if e.onMachine() {
		fmt.Fprintln(e.Stderr, "Only a computer can say yes to this. Delete the files there.")
		return exitStatus(exitUsage)
	}
	held, err := e.client().HeldDeletes(ctx)
	if err != nil {
		return err
	}
	if len(held) == 0 {
		e.nothingHere(ctx)
		return nil
	}
	if openAsker == nil {
		return errors.New("this version cannot ask for your yes")
	}
	ask, done, err := openAsker(ctx, e)
	if err != nil {
		return err
	}
	defer done()
	for _, h := range held {
		if err := confirmHeld(ctx, e, ask, h); err != nil {
			return err
		}
	}
	return nil
}

func confirmHeld(ctx context.Context, e *Env, ask signing.Asker, h contract.HeldDeletes) error {
	text, err := json.Marshal(h.Text)
	if err != nil {
		return err
	}
	signed, err := askWhere(ctx, ask, string(text), e.whereHeld(h))
	if errors.Is(err, yes.ErrNo) { // the button says "Bring them back"
		return bringBack(ctx, e, h)
	}
	if err != nil {
		return err
	}
	if _, err := e.client().AnswerDeletes(ctx, contract.HeldDeletesAnswer{SpaceID: h.Text.SpaceID, Yes: &signed}); err != nil {
		return err
	}
	e.printf("%s will be deleted on all your machines. Older versions stay for %d days.\n", statustext.Count(h.Text.Count, "file", "files"), contract.HistoryRetentionDays)
	return nil
}

// askWhere asks for the yes to many deletes, and says in the person's own names where the files are.
func askWhere(ctx context.Context, ask signing.Asker, text, where string) (contract.Signed, error) {
	a, ok := ask.(*yes.Asker)
	if !ok {
		return ask.Yes(ctx, contract.PurposeDeletes, text)
	}
	_, s, err := a.Ask(ctx, yes.Question{Purpose: contract.PurposeDeletes, Texts: []string{text}, Where: where})
	return s, err
}

// whereHeld names the folder of the files as `lunafold status` does: "photos in ~/dev", or the first two of several with their number.
func (e *Env) whereHeld(h contract.HeldDeletes) string {
	space := "your folder"
	if cfg, err := e.loadConfig(); err == nil {
		if i := slices.IndexFunc(cfg.Spaces, func(s contract.LocalSpace) bool { return s.SpaceID == h.Text.SpaceID }); i >= 0 {
			space = e.words().Folder(cfg.Spaces[i].Path)
		}
	}
	names := make([]string, len(h.Folders))
	for i, f := range h.Folders {
		names[i] = yes.Name(f)
	}
	switch more := h.FolderCount - int64(len(names)); {
	case h.Place != "":
		return yes.Name(h.Place) + " in " + space
	case len(names) == 0:
		return space
	case more > 0:
		return strings.Join(names, ", ") + " and " + statustext.Count(more, "more folder", "more folders") + " in " + space
	}
	return strings.Join(names, " and ") + " in " + space
}

// rejectDeletes brings the files back. On a server the runner does it when it finds the request of this command.
func rejectDeletes(ctx context.Context, e *Env) error {
	if e.onMachine() {
		return rejectOnServer(ctx, e)
	}
	held, err := e.client().HeldDeletes(ctx)
	if err != nil {
		return err
	}
	if len(held) == 0 {
		e.nothingHere(ctx)
		return nil
	}
	for _, h := range held {
		if err := bringBack(ctx, e, h); err != nil {
			return err
		}
	}
	return nil
}

func bringBack(ctx context.Context, e *Env, h contract.HeldDeletes) error {
	done, err := e.client().AnswerDeletes(ctx, contract.HeldDeletesAnswer{SpaceID: h.Text.SpaceID})
	if err != nil {
		return err
	}
	e.printf("%s%s back here from your hub.\n", nothingDeleted, statustext.Count(done.Files, "file comes", "files come"))
	return nil
}

// bringBackWait is how long the command waits for the runner, which looks every contract.BringBackLookMs.
const bringBackWait = 30 * time.Second

func rejectOnServer(ctx context.Context, e *Env) error {
	file := contract.BringBackFile(e.Home)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		return err
	}
	for end := time.Now().Add(bringBackWait); time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(contract.BringBackLookMs * time.Millisecond / 4):
		}
		if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
			e.printf(nothingDeleted + "The files that were deleted here come back from your hub.\n")
			return nil
		}
	}
	return errors.New("Lunafold on this server did not answer yet. It brings the files back as soon as it runs")
}
