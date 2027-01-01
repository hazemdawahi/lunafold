package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

// What setup asks before an uninstall: no hub, no daemon, and a computer that was never set up answers too.
func TestRunningOfAComputer(t *testing.T) {
	if code, out, errOut := newRig(t, false).run(t, "", "__running"); code != 0 || strings.Join(strings.Fields(out), "") != `{"jobs":[]}` || errOut != "" {
		t.Errorf("not set up: %d %q %q", code, out, errOut)
	}
	r := newRig(t, true)
	dir, app := filepath.Join(r.home, ".lunafold", "jobs"), filepath.Join(r.home, "work", "app")
	if err := os.MkdirAll(app, 0o700); err != nil {
		t.Fatal(err)
	}
	command := func(text string) contract.JobRecord {
		return contract.JobRecord{Command: text, Cwd: app, StartedAt: time.Now().Add(-time.Minute).UnixMilli()}
	}
	storetest.Put(t, dir, command("npm test"), "", storetest.Ended(time.Now(), 0))
	storetest.Put(t, dir, command("npm run lost"), "", nil)
	ofSession := command("npm run dev")
	ofSession.SessionID = new("ses_1")
	storetest.Start(t, dir, ofSession)
	train := storetest.Start(t, dir, command(`python train.py --name "my shop"`))
	quoted := storetest.Start(t, dir, command(`"./my tool" --key x`))
	if err := os.WriteFile(filepath.Join(dir, "notes"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	running := func() map[string]string {
		t.Helper()
		code, out, errOut := r.run(t, "", "__running")
		var list struct{ Jobs []struct{ ID, Name string } }
		if code != 0 || json.Unmarshal([]byte(out), &list) != nil {
			t.Fatalf("%d %q %q", code, out, errOut)
		}
		names := map[string]string{}
		for _, j := range list.Jobs {
			names[j.ID] = j.Name
		}
		return names
	}
	if got, want := running(), map[string]string{train.ID: `"python train.py"`, quoted.ID: "a command"}; !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	train.Lose()
	quoted.Lose()
	if got := running(); len(got) != 0 {
		t.Errorf("after their end: %v", got)
	}
}
