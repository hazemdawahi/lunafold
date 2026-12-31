package contract

import "testing"

func TestThiefLostSinceEdges(t *testing.T) {
	const day = 24 * 3600 * 1000
	mac, desk, one, two := Machine{ID: "mac"}, Machine{ID: "desk"}, Machine{ID: "one"}, Machine{ID: "two"}
	list := func(n, at int64, by string, lost []string, on ...Machine) TakenList {
		return TakenList{MachineList: MachineList{N: n, At: at, Machines: on, Lost: lost}, By: by}
	}
	first := list(1, 0, ByRecovery, nil, mac, desk)
	came := list(2, 400*day, ByRecovery, []string{"mac"}, desk, one)
	// The next computer comes two years later with a clock that is years behind.
	if got := LostSince([]TakenList{first, came, list(3, 5*day, ByRecovery, nil, desk, one, two)}, "two", 0); len(got) != 0 {
		t.Errorf("HOLE (clock): a new computer whose clock is behind counts what was lost long ago: %+v", got)
	}
	// One that was there, whose place in the lists is not known any more, years later.
	later := []TakenList{first, came, list(3, 900*day, "one", nil, desk, one), list(4, 1500*day, "one", nil, desk, one)}
	if got := LostSince(later, "one", 0); len(got) != 0 {
		t.Errorf("HOLE (no limit): read 0 brings the lost one back after three years: %+v", got)
	}
}
