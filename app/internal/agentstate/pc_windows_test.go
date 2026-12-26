package agentstate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A session of a real PC, begun in VS Code with a small drive letter, goes to a server and comes back: into the folder that
// Claude Code made for it, with the disk's own letters in every line (D-858).
func TestAPCsSessionComesBackIntoItsFolder(t *testing.T) {
	ctx := t.Context()
	w := newWorld()
	pc := w.device(t, contract.DeviceLaptop, laptopID, "PC", `dev\app`)
	typed := strings.ToLower(pc.space[:1]) + pc.space[1:]
	made := filepath.Join(pc.cfg, "projects", agentstate.Enc(typed))
	if err := os.MkdirAll(made, 0o700); err != nil {
		t.Fatal(err)
	}
	pc.lease(1, "")
	own := prompt(t, "u1", typed, 1, `look at `+typed+`\src\main.go`) + reply(t, "a1", "msg_1", typed, 2, text("done in "+typed))
	pc.writeTranscript(t, own)
	first, err := pc.s.FlushSession(ctx, sid, 1)
	must(t, err)
	pc.release(1)
	stored, _ := w.stored(t, transcriptLP)
	if strings.Contains(stored, `\\`) || strings.Contains(stored, ":/") || strings.Count(stored, contract.PathTokenSpace(spaceID)) != 4 {
		t.Fatalf("stored: %s", stored)
	}

	const server = "/work/app"
	added := strings.ReplaceAll(reply(t, "a2", "msg_2", server, 3, text("and "+server+"/src/util.go")), server, contract.PathTokenSpace(spaceID))
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	w.commitAs(t, machineID, "cloud", 2, stored+added)
	w.storage.SetSessionLease(sid, 2, "", machineID, "")
	pc.lease(3, machineID)
	must(t, pc.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{AgentSeq: first.AgentSeq}, true))

	want := strings.ReplaceAll(own, inJSON(typed), inJSON(pc.space)) + reply(t, "a2", "msg_2", pc.space, 3, text("and "+pc.space+`\src\util.go`))
	if got := pc.readTranscript(t); got != want {
		t.Errorf("the transcript on the PC:\n%s\nwant:\n%s", got, want)
	}
	names, err := os.ReadDir(filepath.Join(pc.cfg, "projects"))
	if err != nil || len(names) != 1 || names[0].Name() != filepath.Base(made) {
		t.Errorf("the folders of projects: %v, %v", names, err)
	}
}
