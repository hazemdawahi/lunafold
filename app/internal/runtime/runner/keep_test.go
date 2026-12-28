package runner

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// A server hears of the folders that a computer keeps in its welcome: the rule stands in its own list before the file sync
// starts, and it makes no folder for one that it does not have.
func TestAServerHearsWhatAComputerKeeps(t *testing.T) {
	g := newRig(t, nil)
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "demo", DavName: "demo"}}
		w.Kept = &contract.KeptList{Rev: 3, Folders: []contract.KeptFolder{{ID: "kep_a", SpaceID: "spc_1", Path: "ml", Name: "ml", DeviceID: "dev_o", DeviceName: "MacBook Air", Since: 1}}}
	})
	early := make(chan int, 8)
	syncer := g.opts.Components.Syncer
	g.opts.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
		s, err := syncer(d)
		return &toldSyncer{Syncer: s, starts: func(spaces []contract.LocalSpace) {
			kept := 0
			for _, sp := range spaces {
				if sp.Outside("ml/src") && !sp.Outside("app") {
					kept++
				}
			}
			early <- kept
		}}, err
	}
	g.run(t)
	eventually(t, "ready", func() bool { h := g.health(t); return h.State == StateReady && h.RouterConnected })
	for len(early) > 1 {
		<-early
	}
	if n := <-early; n != 1 {
		t.Errorf("the file sync starts with %d spaces that know it", n)
	}
	st, err := keephere.Open(filepath.Join(g.data, "state"))
	if err != nil || len(st.List()) != 1 || st.List()[0].By == nil || st.List()[0].By.Name != "MacBook Air" || st.List()[0].State != contract.KeepKept {
		t.Errorf("its list: %+v %v", st.List(), err)
	}
	if found, _ := filepath.Glob(filepath.Join(g.data, "work", "*", "ml")); len(found) != 0 {
		t.Errorf("it made %q", found)
	}
}

// toldSyncer tells with which spaces the file sync starts.
type toldSyncer struct {
	contract.Syncer
	starts func(spaces []contract.LocalSpace)
}

func (s *toldSyncer) Start(ctx context.Context, spaces []contract.LocalSpace, p contract.PathProfile) error {
	s.starts(spaces)
	return s.Syncer.Start(ctx, spaces, p)
}
