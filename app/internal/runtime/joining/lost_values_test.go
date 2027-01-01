package joining

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// codeCopies is a hub that has copies for the recovery code and nothing else.
type codeCopies struct {
	values.API
	copies []contract.Signed
}

func (h *codeCopies) RecoveryValues(context.Context, string) (contract.RecoveryCopies, error) {
	return contract.RecoveryCopies{Copies: h.copies}, nil
}

func (h *codeCopies) PutValuesFile(_ context.Context, r contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error) {
	h.copies = []contract.Signed{*r.Copies[0].Signed}
	return contract.PutValuesFileResponse{Copies: []contract.CopyResult{{To: contract.ToRecovery, Status: contract.CopyStored}}}, nil
}

// The only computer with the .env values is gone, and its owner sits at a new one with the recovery code. What he says about it decides
// whether they come (values.md §12.3), the first time and with `lunafold yes --code` later on.
func TestTheValuesOfTheOnlyComputer(t *testing.T) {
	for name, x := range map[string]struct {
		out, why, files int
		was             bool // the hub has the copy with the new computer's own signature at the end
	}{
		"it is his": {-1, 0, 1, false}, "he lost it": {0, 1, 1, true}, "he removed it before": {0, 0, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			p, own := pairWithCode(t)
			top := t.TempDir()
			state := filepath.Join(top, "state")
			if err := os.MkdirAll(state, 0o700); err != nil {
				t.Fatal(err)
			}
			p.new.Dir, p.new.Disk = state, signing.Open(state)
			p.new.Disk.Hub = p.hub.client("")
			p.newP.code, p.newP.why = own, func(string) int { return x.why }
			p.newP.mine = func(buttons []string) int {
				if i := slices.Index(buttons, "Take out computer-1"); x.out == 0 && i >= 0 {
					return i
				}
				return len(buttons) - 1
			}

			ref := contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: signtest.SpaceID, Root: "shop"}, Name: ".env"}
			sealed, err := contract.Seal(p.hub.newest().Recovery.Seal, contract.EnvSealContext(signtest.Workspace, contract.ToRecovery, ref, 7), []byte("KEY=s3cret-only\n"))
			if err != nil {
				t.Fatal(err)
			}
			text, err := contract.Marshal(contract.ValuesText{To: contract.ToRecovery, ValuesFileRef: ref, Version: 7, Edited: 7, Sealed: sealed})
			if err != nil {
				t.Fatal(err)
			}
			copied, err := p.w.M[0].Sign(contract.PurposeValues, string(text))
			if err != nil {
				t.Fatal(err)
			}

			hub, ran := &codeCopies{copies: []contract.Signed{copied}}, 0
			p.new.Values = func(ctx context.Context, private string) error {
				c := &values.Computer{API: hub, Book: p.new.Disk, Dir: top, DeploymentID: signtest.Workspace, DeviceID: p.new.Disk.Me(), Now: time.Now}
				for range 2 {
					ran++
					came, err := c.Recover(ctx, private)
					if err != nil || came.Files != x.files || len(came.Failed) != 1-x.files || c.Opened() != x.files {
						t.Errorf("time %d: %+v %v, %d opened", ran, came, err, c.Opened())
					}
				}
				return nil
			}
			if _, err, _ := p.run(true); err != nil {
				t.Fatal(err)
			}
			if again := hub.copies[0]; ran != 2 || (again.By == p.new.Disk.Me()) != x.was || strings.Contains(again.Text, `"was":"`+p.w.M[0].ID) != x.was {
				t.Errorf("it ran %d times, and the hub has %s", ran, again.Text)
			}
		})
	}
}
