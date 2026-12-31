package contract

import (
	"slices"
	"testing"
)

// Who was lost since this machine looked at everything: the list of the recovery code says it, and nobody else.
func TestLostSince(t *testing.T) {
	const day = 24 * 3600 * 1000
	mac, desk, box, one, two := Machine{ID: "mac", Name: "MacBook Pro"}, Machine{ID: "desk"}, Machine{ID: "box", Kind: KindServer}, Machine{ID: "one"}, Machine{ID: "two"}
	list := func(n, at int64, by string, lost []string, on ...Machine) TakenList {
		return TakenList{MachineList: MachineList{N: n, At: at, Machines: on, Lost: lost}, By: by}
	}
	first := list(1, 0, ByRecovery, nil, mac)
	all := list(2, 0, "mac", nil, mac, desk, box)
	came := list(3, day, ByRecovery, []string{"mac", "box"}, desk, one)
	after := list(4, 2*day, "one", nil, desk, one, two)
	for name, x := range map[string]struct {
		lists []TakenList
		me    string
		read  int64
		want  []string
	}{
		"the one that the code brought in":            {[]TakenList{first, all, came}, "one", 0, []string{"mac", "box"}},
		"one that was on the list before":             {[]TakenList{first, all, came}, "desk", 0, []string{"mac", "box"}},
		"a later list changes nothing":                {[]TakenList{first, all, came, after}, "desk", 2, []string{"mac", "box"}},
		"it has looked at everything since":           {[]TakenList{first, all, came, after}, "desk", 3, nil},
		"one that another computer let in afterwards": {[]TakenList{came, after}, "two", 0, nil},
		"the lost one itself":                         {[]TakenList{first, all, came}, "mac", 0, []string{"box"}},
		"a computer cannot say it":                    {[]TakenList{first, all, list(3, day, "desk", []string{"mac"}, desk)}, "desk", 0, nil},
		"one that the list before does not name":      {[]TakenList{first, list(2, day, ByRecovery, []string{"box"}, one)}, "one", 0, nil},
		"one that stays on the list":                  {[]TakenList{first, list(2, day, ByRecovery, []string{"mac"}, mac, one)}, "one", 0, nil},
		"nobody who is on no list":                    {[]TakenList{first, all, came}, "stranger", 0, nil},
		"the first computer after the code broke too": {[]TakenList{first, all, came, list(4, 9*day, ByRecovery, []string{"one"}, desk, two)}, "two", 0, []string{"mac", "box", "one"}},
		"and it was not taken out":                    {[]TakenList{first, all, came, list(4, 9*day, ByRecovery, nil, desk, one, two)}, "two", 0, []string{"mac", "box"}},
		"but that was long ago":                       {[]TakenList{first, all, came, list(4, 32*day, ByRecovery, []string{"one"}, desk, two)}, "two", 0, []string{"one"}},
	} {
		var got []string
		for _, m := range LostSince(x.lists, x.me, x.read) {
			got = append(got, m.ID)
		}
		if !slices.Equal(got, x.want) {
			t.Errorf("%s: %q, want %q", name, got, x.want)
		}
	}
	if got := LostSince([]TakenList{first, all, came}, "one", 0)[0]; got.Name != "MacBook Pro" {
		t.Errorf("it comes with its name and its keys: %+v", got)
	}
}
