package asked

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const box, now = "dev_box", int64(1_800_000_000_000)

var shop = contract.ValuesProject{SpaceID: "spc_a", Root: "shop"}

func withServer(may contract.ValuesScope) contract.MachineList {
	return contract.MachineList{Machines: []contract.Machine{{ID: "dev_mac", Kind: contract.KindComputer}, {ID: box, Kind: contract.KindServer, Values: may}}}
}

// Only the list and the server's own report say whether a start still waits.
func TestLook(t *testing.T) {
	ref := func(waits string, ended bool) map[string]contract.ReportText {
		j := contract.JobRef{JobID: "job_a", Waits: waits}
		if ended {
			j.EndedAt = new(now)
		}
		return map[string]contract.ReportText{box: {At: now, Jobs: []contract.JobRef{{JobID: "job_other", Waits: "env"}, j}}}
	}
	without := func(at int64) map[string]contract.ReportText { return map[string]contract.ReportText{box: {At: at}} }
	const late = contract.OrderValidMs + contract.TrustClockSlackMs
	none := withServer(contract.ValuesScope{Only: []contract.ValuesProject{}})
	for name, c := range map[string]struct {
		list        contract.MachineList
		said        map[string]contract.ReportText
		at          int64
		waits, over bool
	}{
		"it waits for them":           {none, ref("env", false), now, true, false},
		"it gets ready":               {none, ref("setup", false), now, false, false},
		"it runs":                     {none, ref("", false), now, false, true},
		"it was stopped":              {none, ref("env", true), now, false, true},
		"on its way":                  {none, without(now), now, false, false},
		"the server never took it":    {none, without(now + late + 1), now + late + 1, false, true},
		"no word of the server":       {none, nil, now + late, false, false},
		"no word for too long":        {none, nil, now + late + contract.JobReportMs + 1, false, true},
		"the server may use them":     {withServer(contract.ValuesScope{Only: []contract.ValuesProject{shop}}), ref("env", false), now, false, true},
		"it may use all":              {withServer(contract.ValuesScope{All: true}), ref("env", false), now, false, true},
		"the server is off the list":  {contract.MachineList{}, ref("env", false), now, false, true},
		"it may use those of another": {withServer(contract.ValuesScope{Only: []contract.ValuesProject{{SpaceID: "spc_b", Root: "shop"}}}), ref("env", false), now, true, false},
	} {
		waits, over := Look([]Start{{JobID: "job_a", DeviceID: box, Project: shop, At: now}}, c.list, c.said, c.at)
		if len(waits) == 1 != c.waits || len(over) == 1 != c.over {
			t.Errorf("%s: waits %v, over %v", name, waits, over)
		}
	}
	if Needs(none, "dev_mac", shop) {
		t.Error("a computer needs no yes for its values")
	}
}

func TestKeepListForget(t *testing.T) {
	state := t.TempDir()
	if got := List(state); got != nil {
		t.Fatalf("%+v", got)
	}
	second, first := Start{V: 1, JobID: "job_b", DeviceID: box, Project: shop, At: 2}, Start{V: 1, JobID: "job_a", DeviceID: box, Project: shop, Agent: "claude", At: 1}
	for _, s := range []Start{second, first} {
		if err := Keep(state, s); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{"job_c.json": "{", "job_d.json": `{"jobId":"job_a"}`, "job_e.tmp": "{}"} {
		if err := os.WriteFile(filepath.Join(state, "asked", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := List(state); len(got) != 2 || got[0] != first || got[1] != second {
		t.Fatalf("%+v", got)
	}
	Forget(state, first)
	if got := List(state); len(got) != 1 || got[0] != second {
		t.Fatalf("%+v", got)
	}
}
