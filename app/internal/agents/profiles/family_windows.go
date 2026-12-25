package profiles

import "os/exec"

// EndLeft: an agent ends with the program that started it here, so nothing is left.
func EndLeft(string) {}

// startAgent starts cmd. A program has no signal that asks it to end here, so ask ends it at once, with all that it started.
func startAgent(cmd *exec.Cmd) (*running, error) {
	end, err := startOwned(cmd)
	if err != nil {
		return nil, err
	}
	return &running{look: func() {}, ask: end, rest: func(leave bool) {
		if !leave {
			end()
		}
	}}, nil
}

// Family is for the agents of the package basic, none of which starts here (contracts/DECISIONS.md D-434).
type Family struct{ Agent int }

func (*Family) Look() {}

func (*Family) End() {}

func (*Family) Note(string) (gone func()) { return func() {} }
