package ports

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A port is named without its folder when the project is kept on one computer.
func TestTheFolderOfAKeptProject(t *testing.T) {
	kept := &fakes.Kept{}
	kept.Set("zebra", contract.KeepStopping)
	root := t.TempDir()
	spaces := []contract.LocalSpace{{SpaceID: "spc_1", Path: root, Kept: kept}}
	if id, cwd := folder(root+"/zebra/web", spaces); id != nil || cwd != nil {
		t.Errorf("it names %v %v", id, cwd)
	}
	if id, cwd := folder(root+"/app", spaces); id == nil || cwd == nil || *cwd != "app" {
		t.Errorf("a project beside it: %v %v", id, cwd)
	}
}
