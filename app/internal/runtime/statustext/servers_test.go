package statustext

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// An address of the hub goes into a command that the owner copies, so only one that is an address does.
func TestServer(t *testing.T) {
	waits := func(address string) *contract.WaitsForYes { return &contract.WaitsForYes{Address: address} }
	for _, tc := range []struct {
		waits *contract.WaitsForYes
		room  *contract.NoRoom
		want  string
	}{
		{want: ""},
		{waits: waits("sam@gpu-box"), want: "gpu-box waits for your yes. To give it: npx lunafold add sam@gpu-box"},
		{waits: waits(""), want: "gpu-box waits for your yes. To give it: npx lunafold add user@server"},
		{waits: waits("a; rm b"), want: "gpu-box waits for your yes. To give it: npx lunafold add user@server"},
		{waits: waits("-oProxyCommand=id"), want: "gpu-box waits for your yes. To give it: npx lunafold add user@server"},
		{waits: waits("sam@[fd00::1]"), want: "gpu-box waits for your yes. To give it: npx lunafold add 'sam@[fd00::1]'"},
		{room: &contract.NoRoom{SpaceBytes: 2_100_000_000, FreeBytes: 3_000_000_000},
			want: "gpu-box has too little room: your projects are 2.1 GB, and it has 3.0 GB free, of which Lunafold fills at most 40 %."},
	} {
		if got := Server("gpu-box", tc.waits, tc.room); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}
