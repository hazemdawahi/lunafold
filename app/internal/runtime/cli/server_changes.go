package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// The person's answer to many changes of a server, which the hub holds (state.md §9, D-1602).

// serverOf is the name that the signed list has for the machine whose changes g holds, "" for one that is not on it.
func (e *Env) serverOf(g contract.GuardConfirmation) string {
	list := signing.Open(e.paths().StateDir).List()
	i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool {
		return g.Principal.Kind == contract.PrincipalDevice && m.ID == g.Principal.ID
	})
	if i < 0 {
		return ""
	}
	return contract.HardwareText(list.Machines[i].Name)
}

func heldFiles(g contract.GuardConfirmation) int64 {
	if g.Reason == contract.GuardMassChange && g.ChangeCount != nil {
		return *g.ChangeCount
	}
	return g.DeleteCount
}

// askChanges asks for the yes to g. The text stays here: nothing but this command reads the answer (trust.md §5.1). wait: they go on waiting.
func (e *Env) askChanges(ctx context.Context, g contract.GuardConfirmation) (wait bool, err error) {
	if e.serverOf(g) == "" {
		return false, fmt.Errorf("the machine that made these changes is not on your list, so they do not go to the others. To drop them: lunafold sync reject %s", shellWord(g.ConfirmationID))
	}
	if openAsker == nil {
		return false, errors.New("this version cannot ask for your yes")
	}
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	text, err := contract.Marshal(contract.HereText{HereAsk: contract.HereAsk{Kind: contract.HereChanges}, From: g.Principal.ID, Count: heldFiles(g),
		Gone: g.Reason != contract.GuardMassChange, Nonce: base64.RawURLEncoding.EncodeToString(random)})
	if err != nil {
		return false, err
	}
	ask, done, err := openAsker(ctx, e)
	if err != nil {
		return false, err
	}
	defer done()
	_, err = ask.Yes(ctx, contract.PurposeHere, string(text))
	if errors.Is(err, yes.ErrNo) {
		e.printf("They wait on. To drop them: lunafold sync reject %s\n", shellWord(g.ConfirmationID))
		return true, nil
	}
	return false, yesFailed(e, err, "sync", "confirm", g.ConfirmationID)
}

// tookChanges and droppedChanges say what became of them.
func (e *Env) tookChanges(g contract.GuardConfirmation) {
	files := statustext.Count(heldFiles(g), "file", "files")
	if g.Reason != contract.GuardMassChange {
		e.printf("%s will be deleted on all your machines. Older versions stay for %d days.\n", files, contract.HistoryRetentionDays)
		return
	}
	e.printf("The changes of %s go to all your machines. The older text stays as a version for %d days.\n", files, contract.HistoryRetentionDays)
}

func (e *Env) droppedChanges(g contract.GuardConfirmation) {
	from := e.serverOf(g)
	switch {
	case from == "":
		e.printf("Nothing was changed on your machines.\n")
	case g.Reason == contract.GuardMassChange:
		e.printf("Nothing was changed on your other machines, and %s gets the older text again. What it wrote is kept there for %d days. To see where, type in a project: lunafold run %s -- lunafold status\n",
			from, contract.SetupKeptDays, shellWord(from))
	default:
		e.printf("Nothing was deleted on your other machines, and %s gets the files again.\n", from)
	}
}
