package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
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
