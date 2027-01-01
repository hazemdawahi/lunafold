package sync

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// More is deleted while the person reads the question. His yes counts for nothing then, and he hears what to do.
func TestALateYesSaysHowItGoesOn(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	bulk(a, "work/shop", 60)
	bulk(a, "work/more", 60)
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop)
	b.apply()
	gone := func(dir string) {
		if err := os.RemoveAll(a.abs(dir)); err != nil {
			t.Fatal(err)
		}
		a.rescan()
		a.flush()
	}
	gone("work/shop")
	asked := a.heldDeletes()
	if len(asked) != 1 {
		t.Fatalf("%d questions wait", len(asked))
	}
	gone("work/more")
	err := a.s.ConfirmDeletes(testCtx(t), testNS, a.signsYes(asked[0].Text))
	var e *contract.Error
	if !errors.As(err, &e) || e.Code != contract.CodeConflict || !strings.Contains(e.Message, "lunafold yes") {
		t.Errorf("he said yes and reads %v", err)
	}
	a.flush()
	b.apply()
	for _, p := range []string{"work/shop", "work/more"} {
		if files, err := os.ReadDir(b.abs(p)); err != nil || len(files) != 60 {
			t.Errorf("%s has %d files on the other computer: %v", p, len(files), err)
		}
	}
}
