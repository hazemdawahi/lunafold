package tools

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Three files that both lists have hide the fourth one.
func TestZWhatThreeNamesHide(t *testing.T) {
	type stay = contract.JobResultFile
	file := func(p string) stay { return stay{Path: "search-model/" + p, Why: contract.JobResultPrivate} }
	three := []stay{file("out/a.key"), file("out/b.key"), file("out/c.key")}
	j := contract.JobView{JobRef: contract.JobRef{Cwd: "search-model", EndSeq: num(9), Notes: []string{"left"},
		Results: &contract.JobResults{Named: []string{"search-model/out/"}, Files: num(3), Bytes: num(5), Stays: &contract.JobResultStays{Count: 3, Files: three}},
		Behind:  &contract.JobResultStays{Count: 4, Files: three}}}
	text, home := results(j, Machine{Name: "My PC", State: "online"}, Folder{Name: "search-model", Project: "search-model"}, arrived{applied: true, looked: true, here: 3, ignored: true})
	t.Logf("ATTACK hidden: home %v: %s", home, text)
}
