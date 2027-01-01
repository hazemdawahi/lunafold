package statustext

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestWaits(t *testing.T) {
	join := contract.WaitingYes{Kind: contract.WaitsJoin, Text: "My PC wants to join."}
	deletes := contract.WaitingYes{Kind: contract.WaitsDeletes, ID: "spc_a", Text: "You deleted 400 files in photos. Your other machines still have them."}
	news := contract.WaitingYes{Kind: contract.WaitsNews, Text: "nas was added on My PC. Not you? Type: lunafold remove nas"}
	gone := contract.WaitingYes{Kind: contract.WaitsNews, Text: "nas was added on My PC."}
	for _, c := range []struct{ got, want string }{
		{WaitLine(join), "My PC wants to join. To answer, type: lunafold yes"},
		{WaitLine(news), "nas was added on My PC. Not you? Type: lunafold remove nas. Seen it? Type: lunafold yes"},
		{WaitLine(gone), "nas was added on My PC. Seen it? Type: lunafold yes"},
		{Waits(nil), ""},
		{Waits([]contract.WaitingYes{deletes}), deletes.Text},
		{Waits([]contract.WaitingYes{gone, gone}), "2 things changed on your machines"},
		{Waits([]contract.WaitingYes{join, news}), "1 thing waits for your yes"},
		{Waits([]contract.WaitingYes{join, deletes}), "2 things wait for your yes"},
		{GuardLine(contract.LocalGuard{DeleteCount: 1}), "1 deletion waits for your answer."},
	} {
		if c.got != c.want {
			t.Errorf("got  %q\nwant %q", c.got, c.want)
		}
	}
	warn := func(reason, space string) contract.Warning {
		return contract.Warning{Code: contract.WarnChangeNotUsed, Details: map[string]any{"reason": reason, "spaceId": space}}
	}
	all := []contract.WaitingYes{join, deletes}
	if !Asked(all, warn(WaitingDeletes, "spc_a")) || Asked(all, warn(WaitingDeletes, "spc_b")) || Asked(all, warn("other", "spc_a")) || Asked(nil, warn(WaitingDeletes, "spc_a")) {
		t.Error("a warning is left out only where a question says the same")
	}
}
