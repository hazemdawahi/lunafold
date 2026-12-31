//go:build darwin || linux

package runner

import (
	"context"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// holdSyncer lets a command keep its files, and says what stands still right after.
type holdSyncer struct {
	startSyncer
	held func(string) []string
	said chan []string
}

func (h *holdSyncer) Hold(_ context.Context, ns, folder string, upTo int64, begin func()) (int64, error) {
	begin()
	h.said <- append([]string{folder}, h.held(ns)...)
	return upTo, nil
}
func (h *holdSyncer) AppliedPast(ns, folder string) (int64, string) { return h.AppliedIn(ns, folder) }
func (h *holdSyncer) WaitsIn(string, string) string                 { return "" }

// A command on a server keeps its files: the starts reach the file sync of the node that is there now, and that one asks the notes.
func TestACommandOnAServerKeepsItsFiles(t *testing.T) {
	s := newStartRig(t)
	h := &holdSyncer{startSyncer: startSyncer{s.g.syncer}, said: make(chan []string, 1)}
	s.g.opts.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
		h.held = d.Held
		return h, nil
	}
	s.g.run(t)
	eventually(t, "ready", func() bool { return s.g.health(t).State == StateReady })
	m := s.msg()
	m.WithoutEnv = true
	s.ask(t, m)
	s.given(t)
	if is := <-h.said; !slices.Equal(is, []string{"shop", "shop"}) {
		t.Fatalf("Hold was asked for, and then held are, %q", is)
	}
}
