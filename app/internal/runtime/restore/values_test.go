package restore

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The words of values.md §10.6, on the computer that they are about.
func TestValuesLines(t *testing.T) {
	now := time.Date(2027, 1, 5, 9, 2, 0, 0, time.UTC)
	devices := []contract.Device{{DeviceID: "pro", Name: "MacBook-Pro"}, {DeviceID: "air", Name: "MacBook-Air"}, {DeviceID: "mini", Name: "Mac-mini"}}
	later, before, two, one := now.Add(2*time.Hour).UnixMilli(), now.Add(-time.Hour).UnixMilli(), int64(3), int64(1)
	wait := func(why contract.ValuesWaitWhy, by string, n int64) contract.ComputerWait {
		return contract.ComputerWait{Why: why, By: by, Projects: n}
	}
	yes := &contract.ComputerYes{ValuesYes: contract.ValuesYes{YesID: "yes_1"}}
	stays := func(root, name, why string, on ...contract.ValuesOn) contract.ValuesFile {
		return contract.ValuesFile{ValuesFileRef: contract.ValuesFileRef{ValuesProject: contract.ValuesProject{Root: root}, Name: name}, By: "pro", Left: why, On: on}
	}
	files := []contract.ValuesFile{stays("shop", ".env", ""), stays("web", ".env", "tracked"), stays("blog", ".env", "tracked", contract.ValuesOn{DeviceID: "air"}),
		stays("", ".env", "tracked"), stays("api", ".env.big", "too_large"), stays("web", ".env.production", "tracked"), stays("api", ".env.$(id)", "tracked")}
	for name, tc := range map[string]struct {
		c    contract.ValuesComputer
		want string // lines
		all  bool
	}{
		"all are here":    {contract.ValuesComputer{Yes: yes, Projects: 12, Here: 12}, "12 of 12 projects have their values", true},
		"one is all":      {contract.ValuesComputer{Yes: yes, Projects: 1, Here: 1}, "1 of 1 project has its values", true},
		"no values":       {contract.ValuesComputer{Yes: yes}, "", true},
		"some are coming": {contract.ValuesComputer{Yes: yes, Projects: 12, Here: 9, Waits: []contract.ComputerWait{wait("coming", "pro", 3)}}, "9 of 12 projects have their values. 3 are on the way.", false},
		"from two computers": {contract.ValuesComputer{Yes: yes, Projects: 12, Here: 9, Waits: []contract.ComputerWait{wait("coming", "pro", 2), wait("coming", "mini", 1)}},
			"9 of 12 projects have their values. 3 are on the way.", false},
		"one of each": {contract.ValuesComputer{Yes: yes, Projects: 5, Here: 1, Openable: &one, Waits: []contract.ComputerWait{wait("coming", "pro", 1), wait("off", "pro", 1), wait("old", "mini", 1), wait("gone", "mini", 1)}},
			"1 of 5 projects have their values. 1 is on the way.\n1 waits for MacBook-Pro to be on\n1 waits for Mac-mini to update\nOnly Mac-mini had the values of 1 project.\n1 can come with Face ID", false},
		"more of each": {contract.ValuesComputer{Yes: yes, Projects: 9, Openable: &two, Waits: []contract.ComputerWait{wait("off", "pro", 3), wait("old", "mini", 4), wait("gone", "nobody", 2)}},
			"0 of 9 projects have their values.\n3 wait for MacBook-Pro to be on\n4 wait for Mac-mini to update\nOnly another computer had the values of 2 projects.\n3 can come with Face ID", false},
		"a new place": {contract.ValuesComputer{Yes: yes, Projects: 3, HeldUntil: &later, Waits: []contract.ComputerWait{wait("coming", "pro", 3)}},
			"Values come at 11:02. This place is new to your computers.\nTo bring them now, run on another of your computers:\nlunafold values allow MacBook-Air", false},
		"the time is over": {contract.ValuesComputer{Yes: yes, Projects: 3, HeldUntil: &before, Waits: []contract.ComputerWait{wait("coming", "pro", 3)}}, "0 of 3 projects have their values. 3 are on the way.", false},
		"no yes counts":    {contract.ValuesComputer{Projects: 3, Waits: []contract.ComputerWait{wait("coming", "pro", 3)}}, "0 of 3 projects have their values. 3 are on the way.", false},
		"nor a refusal":    {contract.ValuesComputer{Yes: yes, RefusedBy: []string{"pro"}, Projects: 3, Here: 2, Waits: []contract.ComputerWait{wait("coming", "pro", 1)}}, "2 of 3 projects have their values. 1 is on the way.", false},
		"gone alone":       {contract.ValuesComputer{Projects: 1, Waits: []contract.ComputerWait{wait("gone", "pro", 1)}}, "0 of 1 project has its values.\nOnly MacBook-Pro had the values of 1 project.", false},
		"a company's":      {contract.ValuesComputer{Yes: yes, Apart: "managed", Projects: 3, Waits: []contract.ComputerWait{wait("coming", "pro", 3)}}, "Managed by a company, so values stay away. To bring them, run there:\nlunafold values bring", false},
		"a shared one":     {contract.ValuesComputer{Yes: yes, Apart: "shared", Projects: 3, Waits: []contract.ComputerWait{wait("coming", "pro", 3)}}, "Another person has admin rights here, so values stay away. To bring them, run there:\nlunafold values bring", false},
		"a removed one": {contract.ValuesComputer{Yes: yes, Projects: 2, Waits: []contract.ComputerWait{{Why: "gone", By: "old", Name: "iMac", Projects: 2}}},
			"0 of 2 projects have their values.\nOnly iMac had the values of 2 projects.", false},
		"only one that is gone has them": {contract.ValuesComputer{Yes: yes, RefusedBy: []string{"mini"}, Projects: 3, Waits: []contract.ComputerWait{wait("gone", "pro", 3)}},
			"0 of 3 projects have their values.\nOnly MacBook-Pro had the values of 3 projects.", false},
		// No copy brings these: neither the hour, nor a yes, nor the command would.
		"no copy brings it": {contract.ValuesComputer{Apart: "managed", HeldUntil: &later, Projects: 4, Here: 2, Waits: []contract.ComputerWait{wait("later", "pro", 1), wait("left", "mini", 1)}},
			"2 of 4 projects have their values.\n1 has a newer value on MacBook-Pro\n1 has a file that stays on Mac-mini", false},
		"nor these": {contract.ValuesComputer{Yes: yes, Projects: 9, Here: 1, Waits: []contract.ComputerWait{wait("later", "mini", 3), wait("left", "pro", 5)}},
			"1 of 9 projects have their values.\n3 have newer values on Mac-mini\n5 have files that stay on MacBook-Pro\n" +
				"Git has web/.env: run `git checkout -- .env` in web\nGit has .env: run `git checkout -- .env` in the linked folder\napi/.env.big: larger than 64 KiB\nAnd 2 more.", false},
	} {
		tc.c.DeviceID = "air"
		view := contract.ValuesView{Files: files, Computers: []contract.ValuesComputer{{DeviceID: "pro"}, tc.c}}
		lines, all := ValuesLines(view, "air", devices, now)
		if got := strings.Join(lines, "\n"); got != tc.want || all != tc.all {
			t.Errorf("%s: all %v\n%s\nwant\n%s", name, all, got, tc.want)
		}
		// Whoever has one computer reads nothing about this, whatever the hub says.
		view.Computers = view.Computers[1:]
		if lines, all := ValuesLines(view, "air", devices, now); lines != nil || !all {
			t.Errorf("%s, with one computer: %q %v", name, lines, all)
		}
	}
	if lines, all := ValuesLines(contract.ValuesView{}, "air", devices, now); lines != nil || !all {
		t.Errorf("an older hub: %q %v", lines, all)
	}
	// A hub that somebody took over writes no command into the owner's terminal.
	if got := staying([]contract.ValuesFile{stays("api", ".env.$(id)", "tracked")}, "air", "pro"); !slices.Equal(got, []string{"api/.env.$(id): " + Stays["tracked"]}) {
		t.Errorf("%q", got)
	}
	devices[1].Name = "Air; id"
	held := contract.ValuesView{Computers: []contract.ValuesComputer{{DeviceID: "pro"}, {DeviceID: "air", Yes: yes, HeldUntil: &later, Projects: 1, Waits: []contract.ComputerWait{wait("coming", "pro", 1)}}}}
	if lines, _ := ValuesLines(held, "air", devices, now); lines[2] != "lunafold values allow air" {
		t.Errorf("%q", lines)
	}
}

// The view shows them, and does not say that everything is back while values wait.
func TestTheViewWithValues(t *testing.T) {
	f := facts()
	allHere(&f)
	f.Cannot, f.Failed = nil, nil
	before := Look(f, View{})
	if !strings.Contains(text(before, 80), "Everything is back on ") {
		t.Fatalf("without values:%s", text(before, 80))
	}
	f.Values, f.ValuesOff = []string{"9 of 12 projects have their values.", "3 wait for MacBook-Pro to be on"}, true
	v := Look(f, before)
	if got := v.Lines(80, false); !slices.Contains(got, f.Values[1]) || !strings.HasPrefix(got[0], "Everything that can come is back on ") {
		t.Errorf("%q", got)
	}
	if got, want := v.Change(before), "9 of 12 projects have their values. 3 wait for MacBook-Pro to be on."; got != want {
		t.Errorf("a pipe says %q, want %q", got, want)
	}
	if got := v.Change(v); got != "" {
		t.Errorf("and again %q", got)
	}
	f.Values = []string{"Managed by a company, so values stay away. To bring them, run there:", "lunafold values bring"}
	if got := Look(f, v).Change(v); !strings.HasSuffix(got, "run there: lunafold values bring") {
		t.Errorf("a pipe says %q", got)
	}
	check(t, Look(f, v).Lines(30, false), 30)
}
