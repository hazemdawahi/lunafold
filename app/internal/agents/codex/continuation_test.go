package codex

import (
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// handoff.md §11 rules 4, 8, 12 and 13, word for word.
func TestContinuationPrompt(t *testing.T) {
	f := false
	other := contract.OSWindows
	if contract.HostOS() == contract.OSWindows {
		other = contract.OSLinux
	}
	for _, c := range []struct {
		role contract.DeviceKind
		cont contract.Continuation
		want string
	}{
		{contract.DeviceLaptop, contract.Continuation{TurnState: contract.TurnMidTurn},
			"Lunafold stopped your last turn before it ended, and now continues this session on your laptop. " +
				"Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly."},
		{contract.DeviceLaptop, contract.Continuation{TurnState: contract.TurnMidTurn, Reason: contract.ContinuationAgentRestarted},
			"Lunafold restarted this session while you were working, and your last turn was interrupted. " +
				"Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly."},
		{contract.DeviceLaptop, contract.Continuation{TurnState: contract.TurnMidTurn, FromOS: other, PendingPaths: []string{"a.txt"}},
			"Lunafold stopped your last turn before it ended, and now continues this session on your laptop." + contract.OtherSystemText(other, contract.HostOS()) +
				" These files may not have their latest changes: a.txt. " +
				"Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly."},
		{contract.DeviceLaptop, contract.Continuation{TurnState: contract.TurnMidTurn, FromOS: contract.HostOS()},
			"Lunafold stopped your last turn before it ended, and now continues this session on your laptop. " +
				"Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly."},
		{contract.DeviceMachine, contract.Continuation{TurnState: contract.TurnAwaitingPermission, SpaceComplete: &f, PendingPaths: []string{"a.txt", "b/c.txt"}, CutText: "nineteen, tw"},
			"Lunafold stopped your last turn before it ended, and now continues this session on the cloud machine. " +
				"A permission request you made was cancelled; ask again if you still need it. " +
				"These files may not have their latest changes: a.txt, b/c.txt. " +
				"The reply you were writing is not in your history. You had written this much of it, and the user has seen it:\n<your_cut_reply>\nnineteen, tw\n</your_cut_reply>\n" +
				"Check the current state of the files, then continue the task from where you left off. Do not repeat what you had already written. If it was already finished, say so briefly."},
	} {
		home := t.TempDir()
		a, err := New(Options{Role: c.role, Home: home, CodexHome: filepath.Join(home, "codex"), AdapterPrefix: filepath.Join(home, "acp"), Owner: &contract.FileOwner{}})
		if err != nil {
			t.Fatal(err)
		}
		if got := a.ContinuationPrompt(t.Context(), "", c.cont); got != c.want {
			t.Errorf("%s:\n%q\nwant\n%q", c.role, got, c.want)
		}
	}
}
