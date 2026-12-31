package statustext

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The hub's address of a server is in no command that a person copies: not one that starts something else, and not one that is an address.
func TestServer(t *testing.T) {
	const yes = "gpu-box waits for your yes. To give it, with its address: npx lunafold add user@server"
	waits := func(address string) *contract.WaitsForYes { return &contract.WaitsForYes{Address: address} }
	for _, tc := range []struct {
		waits *contract.WaitsForYes
		room  *contract.NoRoom
		want  string
	}{
		{want: ""},
		{waits: waits(""), want: yes},
		{waits: waits("root@evil.example.com"), want: yes},
		{waits: waits("a; rm b"), want: yes},
		{waits: waits("-oProxyCommand=id"), want: yes},
		{room: &contract.NoRoom{SpaceBytes: 2_100_000_000, FreeBytes: 3_000_000_000},
			want: "gpu-box has too little room: your projects are 2.1 GB, and it has 3.0 GB free, of which Lunafold fills at most 40 %."},
	} {
		if got := Server("gpu-box", tc.waits, tc.room); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}
