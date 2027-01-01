package cli

import (
	"context"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// unheard says which of the owner's machines have not heard of a removal, by what each one signed last (trust.md §11.3).
func unheard(ctx context.Context, api *routerapi.Client, book *signing.Disk) (lines []string) {
	me := book.Me()
	if me == "" {
		return nil
	}
	last := map[string]*contract.SignedHead{}
	if got, err := api.Jobs(ctx); err == nil { // without an answer nobody has said that he heard of it
		at := map[string]int64{}
		for _, s := range got.Reports {
			by, r, err := signed.Report(ctx, book, &s)
			if err == nil && r.At > at[by.ID] && r.At <= time.Now().UnixMilli()+contract.TrustClockSlackMs {
				at[by.ID], last[by.ID] = r.At, &s.SignedHead
			}
		}
	}
	for _, m := range book.List().Machines {
		if m.ID == me {
			continue
		}
		if gone := book.Unheard(m.ID, last[m.ID]); len(gone) > 0 {
			who, name := contract.HardwareText(strings.Join(gone, " or ")), contract.HardwareText(m.Name)
			lines = append(lines, name+" has not heard yet that "+who+" was removed. Open Lunafold there, or turn it off. Until then whoever has "+who+
				" and your Cloudflare account can use "+name+", and through it your other machines.")
		}
	}
	return lines
}
