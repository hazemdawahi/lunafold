package agentstate

import (
	"context"
	"fmt"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// releasingStorage is a router where newer versions release the first file of the first commit from
// the history (hours, with the lid closed), and the cleanup takes its chunk (state.md §7.4).
type releasingStorage struct {
	*fakes.Storage
	commits int
}

func (r *releasingStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	res, err := r.Storage.Commit(ctx, ns, req)
	if r.commits++; r.commits == 1 {
		r.DropBlob(req.Changes[0].Chunks[0].SHA256)
	}
	return res, err
}

// A pass of more than CommitMaxChanges files takes several commits, and files with the same text can
// be in two of them. An upload covers a chunk only until a commit names it (state.md §2.2): the
// second commit has a check of its own and stores the chunk again.
func TestEachCommitOfAPassChecksItsOwnChunks(t *testing.T) {
	st := &releasingStorage{Storage: fakes.NewStorage("dev_laptop", "MacBook", nil)}
	s, err := NewSync(contract.AgentDeps{Storage: st, StateDir: t.TempDir(), Role: contract.DeviceLaptop})
	if err != nil {
		t.Fatal(err)
	}
	var puts []put
	for i := range contract.CommitMaxChanges + 1 { // the last file has the text of the first
		c := memContent([]byte(fmt.Sprintf("skill %d", i%contract.CommitMaxChanges)))
		puts = append(puts, put{change: putContent(fmt.Sprintf("config/skills/s%d/SKILL.md", i), contract.BaseAny(), c, 1), content: c})
	}
	auto := true
	if err := s.commit(context.Background(), puts, nil, &contract.CommitOptions{AutoParents: &auto}, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Blob(contract.SHA256Hex([]byte("skill 0"))); !ok || st.commits != 2 {
		t.Fatalf("after %d commits, want 2: the last file names a chunk that the router does not have", st.commits)
	}
}
