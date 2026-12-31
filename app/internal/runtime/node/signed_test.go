package node

import (
	"context"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type compares struct {
	contract.Syncer
	asked contract.CompareRequest
	told  int
}

func (c *compares) CompareAnswer(q contract.CompareRequest) (contract.Signed, error) {
	c.asked = q
	return contract.Signed{Text: "the answer"}, nil
}

func (c *compares) ListsChanged() { c.told++ }

// The question of another machine goes to the file sync, and its answer back (state.md §18.10).
func TestCompareAndNewLists(t *testing.T) {
	n, _ := newNode(t, nil)
	was := n.Syncer
	q := contract.CompareRequest{SpaceID: "spc_1", Ask: "00112233445566778899aabbccddeeff"}
	n.Syncer = struct{ contract.Syncer }{was}
	if _, err := n.onCompare(context.Background(), &contract.StateCompareMsg{CompareRequest: q}); !contract.IsCode(err, contract.CodeNotSupported) {
		t.Fatalf("a Syncer that compares nothing: %v", err)
	}
	n.ListsChanged()
	c := &compares{Syncer: was}
	n.Syncer = c
	got, err := n.onCompare(context.Background(), &contract.StateCompareMsg{CompareRequest: q})
	if a, ok := got.(contract.SignedAnswer); err != nil || !ok || a.Answer == nil || a.Answer.Text != "the answer" || c.asked != q {
		t.Fatalf("%+v %v, asked %+v", got, err, c.asked)
	}
	if n.ListsChanged(); c.told != 1 {
		t.Fatalf("told %d times", c.told)
	}
	n.Syncer = was
}

// Every file of the hub would count in a program of the launch that knows no machines, so there is none.
func TestNoLaunchWithoutTheListOfMachines(t *testing.T) {
	n, _ := newNode(t, func(c *Config) { c.BackgroundOnly = true })
	cfg := n.cfg
	if cfg.Book == nil {
		t.Fatal("no Book")
	}
	cfg.Book = nil
	if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), "list of machines") {
		t.Fatalf("it starts without: %v", err)
	}
}
