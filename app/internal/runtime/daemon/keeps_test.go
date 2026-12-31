package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
)

// firstRound is a file sync that asks which projects stand still as soon as it starts, and says that it did.
type firstRound struct {
	*startSyncer
	held func(string) []string
	in   string
	said chan []string
}

func (f *firstRound) Start(ctx context.Context, spaces []contract.LocalSpace, profile contract.PathProfile) error {
	select {
	case f.said <- f.held(f.in):
	default:
	}
	return f.startSyncer.Start(ctx, spaces, profile)
}

// After a restart of Lunafold the file sync has the right answer from its first round on: the notes are read before it starts.
func TestTheFirstRoundKnowsWhatStandsStill(t *testing.T) {
	e := newEnv(t)
	f := &firstRound{startSyncer: &startSyncer{Syncer: e.syncer}, in: e.spaceID, said: make(chan []string, 1)}
	e.opts.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
		f.held = d.Held
		return f, nil
	}
	e.opts.commands = func(*Daemon) (starts.Host, startOptions) { return keepsNothing(), startOptions{} }
	now := time.Now().UnixMilli()
	for id, more := range map[string]string{
		"job_01jzx5k8q2w3e4r5t6y7v8b9n1": `"cwd":"model/api","keeps":true,"state":"started","startedAt":7000`,
		"job_01jzx5k8q2w3e4r5t6y7v8b9n2": `"cwd":"shop","keeps":true,"state":"started","startedAt":7000,"endedAt":8000`,
		"job_01jzx5k8q2w3e4r5t6y7v8b9n3": `"cwd":"site","state":"started","startedAt":7000`,
	} {
		file := filepath.Join(e.paths.StateDir, "starts", id+".json")
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(fmt.Sprintf(
			`{"v":1,"jobId":%q,"spaceId":%q,"seq":99,"from":{"deviceId":%q},"askedAt":%d,"movedAt":%d,"bootId":%q,%s}`,
			id, e.spaceID, askerID, now, now, lifeID(), more)), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	e.start(t)
	select {
	case is := <-f.said:
		if !slices.Equal(is, []string{"model/api"}) {
			t.Fatalf("the first round hears %q", is)
		}
	case <-time.After(time.Minute):
		t.Fatal("the file sync did not start")
	}
}

type waitingReviews struct{ stubReview }

func (*waitingReviews) Reviews(context.Context) ([]control.ReviewItem, error) {
	return []control.ReviewItem{{Namespace: "spc_x", Path: "model/.mcp.json", Kind: "protected"}, {Namespace: "spc_x", Path: "model/.gitignore", Kind: "rules"},
		{Namespace: "spc_x", Path: "shop/.mcp.json", Kind: "protected"}}, nil
}

// A change that waits for the owner's yes names the command that keeps the files of its project: a yes would change nothing before its end. A
// rule file is here already, and its yes counts at once.
func TestAReviewNamesTheCommandThatKeepsTheFiles(t *testing.T) {
	items, err := keptReviews{&waitingReviews{}, func(id, space, p string) (name, job string) {
		if id != "" || space != "spc_x" || !strings.HasPrefix(p, "model/") {
			return "", ""
		}
		return "python train.py", "job_1"
	}}.Reviews(t.Context())
	if err != nil || len(items) != 3 {
		t.Fatal(items, err)
	}
	if want := "python train.py runs here and keeps the files that it started with. Say yes when it ended, or stop it: lunafold jobs stop job_1"; items[0].Waits != want {
		t.Errorf("%q", items[0].Waits)
	}
	if items[1].Waits != "" || items[2].Waits != "" {
		t.Errorf("%+v", items[1:])
	}
}
