package daemon

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/asked"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// trust.md §12: the status says what waits for the person, from this computer's own list, files and starts, the oldest first.
func TestWhatWaitsAtThisComputer(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Name, l.Machines[2].Name = "My PC", "gpu-box" })
	d := &Daemon{book: w.M[0].Disk, log: slog.New(slog.DiscardHandler), Node: &node.Node{}}
	d.opts.Paths.StateDir = w.M[0].Dir
	d.opts.Review = func(contract.Syncer) control.ReviewBackend { // the change that the question below is about still waits
		return &heldReview{item: control.ReviewItem{Namespace: signtest.SpaceID, Path: "shop/.mcp.json", Writer: w.M[1].ID}}
	}
	if got := d.waits(nil); got != nil {
		t.Fatalf("nothing waits: %+v", got)
	}
	shop := contract.ValuesProject{SpaceID: signtest.SpaceID, Root: "shop"}
	d.waiting.values = []asked.Start{{JobID: "job_a", DeviceID: w.M[2].ID, Project: shop, At: 7}, {JobID: "job_b", DeviceID: w.M[2].ID, Project: shop, At: 8}}
	d.joins.open = []contract.JoinRequest{{RequestID: "jrq_a", Name: "iMac"}}
	d.here = []contract.HereText{{HereAsk: contract.HereAsk{Kind: contract.HereReview, SpaceID: signtest.SpaceID, Path: "shop/.mcp.json"}, From: w.M[1].ID, Nonce: "n"}}
	held := contract.Warning{Code: contract.WarnChangeNotUsed, Message: `A big delete waits on this computer: you deleted 400 files in photos. Your other machines still have them. Delete them there too: "lunafold sync confirm". Bring them back: "lunafold sync reject"`,
		Details: map[string]any{"reason": "deletes", "spaceId": signtest.SpaceID}}
	got := d.waits([]contract.Warning{{Code: contract.WarnChangeNotUsed, Message: "something else"}, held})
	var said []string
	for _, w := range got {
		said = append(said, string(w.Kind)+" "+w.ID+": "+w.Text)
		if w.Since == 0 {
			t.Errorf("no time: %+v", w)
		}
	}
	want := []string{
		"values job_a: gpu-box needs your yes to use the .env values of shop.",
		"join jrq_a: iMac wants to join.",
		"deletes " + signtest.SpaceID + ": A big delete waits on this computer: you deleted 400 files in photos. Your other machines still have them.",
		"here n: A change of shop/.mcp.json by My PC needs your yes before this computer uses it.",
	}
	if !slices.Equal(said, want) {
		t.Fatalf("%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
	time.Sleep(3 * time.Millisecond)
	if again := d.waits([]contract.Warning{held}); !slices.Equal(again, got) {
		t.Errorf("the times moved: %+v\nbefore %+v", again, got)
	}
	d.waiting.values, d.joins.open, d.here = nil, nil, nil
	if got := d.waits(nil); got != nil {
		t.Errorf("all of it is over: %+v", got)
	}

	// Another computer added a server, and removed it again: that line has nothing left to remove.
	before := d.book.List()
	after := before
	after.Machines = append(slices.Clone(before.Machines), contract.Machine{ID: "dev_n", Name: "old", Kind: contract.KindServer})
	if _, err := yes.KeepNews(signing.Dir(w.M[0].Dir), w.M[0].ID, before, after, w.M[1].ID); err != nil {
		t.Fatal(err)
	}
	if got := d.waits(nil); len(got) != 1 || got[0].Kind != contract.WaitsNews || got[0].Text != "old was added on My PC." || got[0].Since == 0 {
		t.Errorf("news: %+v", got)
	}
}

// A job that this computer started and that waits on its server for .env values is in the status, until the server may use them.
// While no start can wait, the hub is not asked for one.
func TestAStartThatWaitsForValuesIsInTheStatus(t *testing.T) {
	e := newEnv(t)
	w, change := e.onList(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	box := w.M[2]
	var looks atomic.Int32
	var mu sync.Mutex
	const job, unknown = "job_01kdq0000000000000000000aa", "job_01kdq0000000000000000000bb"
	jobs := []contract.JobRef{{JobID: job, SpaceID: e.spaceID, Cwd: "shop", Waits: "env"}}
	e.router.Handle("GET /v1/jobs", func(rw http.ResponseWriter, _ *http.Request) {
		looks.Add(1)
		mu.Lock()
		defer mu.Unlock()
		s, err := signed.Sign(box, contract.PurposeJobs, contract.ReportText{At: time.Now().UnixMilli(), OS: contract.OSLinux, Jobs: jobs})
		if err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(rw).Encode(contract.JobsResponse{Jobs: []contract.JobView{}, Reports: []contract.Signed{s}})
	})
	c, _ := e.start(t)
	waitFor(t, e.router.Connected)
	status := func() []contract.WaitingYes {
		st, err := c.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return st.Yes
	}
	time.Sleep((contract.JobProgressMs + 1000) * time.Millisecond)
	if n := looks.Load(); n != 0 || len(status()) != 0 {
		t.Fatalf("without a start the hub was asked %d times, %+v", n, status())
	}
	shop := contract.ValuesProject{SpaceID: e.spaceID, Root: "shop"}
	if err := asked.Keep(e.paths.StateDir, asked.Start{JobID: job, DeviceID: box.ID, Project: shop, Name: "npm test", At: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	jobs = append(jobs, contract.JobRef{JobID: unknown, SpaceID: e.spaceID, Cwd: "shop", Waits: "env"}) // nobody here started it: no question
	mu.Unlock()
	waitFor(t, func() bool {
		all := status()
		return len(all) == 1 && all[0].Kind == contract.WaitsValues && all[0].ID == job && strings.HasSuffix(all[0].Text, "needs your yes to use the .env values of shop.")
	})
	change(func(l *contract.MachineList) {
		l.Machines[2].Values = contract.ValuesScope{Only: []contract.ValuesProject{shop}}
	})
	if err := e.router.Push(&contract.TrustChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return !slices.ContainsFunc(status(), func(w contract.WaitingYes) bool { return w.Kind == contract.WaitsValues })
	})
	waitFor(t, func() bool {
		left, _ := filepath.Glob(filepath.Join(e.paths.StateDir, "asked", "*"))
		return len(left) == 0
	})
}
