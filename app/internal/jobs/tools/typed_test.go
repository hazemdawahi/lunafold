//go:build !windows

package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
)

// The line that a person copies runs nothing of a file's name.
func TestALineToTypeRunsNothingOfAName(t *testing.T) {
	for _, name := range []string{"out/$(touch marker).txt", "out/`touch marker`.txt", "out/';touch marker;'.txt", "out/a\\';touch marker;'.txt", "-$(touch marker)"} {
		j := jobOf(contract.NewID(contract.IDPrefixJob, time.Now()))
		j.Cwd = "model"
		now := time.Now().UnixMilli()
		j.EndedAt, j.EndSeq = &now, num(7)
		j.Results = &contract.JobResults{Named: []string{"model/out/"}, Files: num(0), Bytes: num(0),
			Stays: &contract.JobResultStays{Count: 1, Files: []contract.JobResultFile{{Path: "model/" + name, Why: contract.JobResultKey}}}}
		j, ok := signed.Job(j)
		if !ok || j.Results == nil || j.Results.Stays == nil {
			t.Fatalf("the report of the server is not taken: %+v", j.Results)
		}
		text := staysThere(j.Results.Stays, Machine{Name: "gpu-box", typed: true}, j.Cwd)
		_, line, found := strings.Cut(text, "To bring it: `")
		if !found {
			t.Errorf("no line to type: %s", text)
			continue
		}
		line = strings.TrimSuffix(line, "`.")
		dir := t.TempDir()
		sh := exec.Command("sh", "-c", "lunafold() { :; }\n"+line)
		sh.Dir = dir
		out, err := sh.CombinedOutput()
		if _, there := os.Lstat(filepath.Join(dir, "marker")); there == nil {
			t.Errorf("the name of a file ran in the person's shell: %s\n(%v %s)", line, err, out)
		}
	}
}
