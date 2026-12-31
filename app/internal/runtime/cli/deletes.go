package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// `lunafold sync confirm` and `lunafold sync reject` without an id: the owner's answer to many deletes that wait on this machine
// (state.md §18.7).

// openAsker opens what asks the owner on this computer for his yes; the caller ends it. nil: this build has nothing that asks.
var openAsker func(ctx context.Context, e *Env) (signing.Asker, func(), error)

const nothingHeld = "No deletes wait here.\n"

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
		e.printf(nothingHeld)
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
	signed, err := ask.Yes(ctx, contract.PurposeDeletes, string(text))
	if errors.Is(err, yes.ErrNo) { // the button says "Bring them back"
		return bringBack(ctx, e, h)
	}
	if err != nil {
		return err
	}
	if _, err := e.client().AnswerDeletes(ctx, contract.HeldDeletesAnswer{SpaceID: h.Text.SpaceID, Yes: &signed}); err != nil {
		return err
	}
	e.printf("%s will be deleted on all your machines. Older versions stay for %d days.\n", fileCount(h.Text.Count), contract.HistoryRetentionDays)
	return nil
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
		e.printf(nothingHeld)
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
	e.printf("%s come back from your cloud copy.\n", fileCount(done.Files))
	return nil
}

func fileCount(n int64) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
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
			e.printf("The files whose deletes waited here come back from your cloud copy.\n")
			return nil
		}
	}
	return errors.New("Lunafold on this server did not answer yet. It brings the files back as soon as it runs")
}
