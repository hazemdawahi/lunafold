package hardware

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The answer counts for the agents only when nvidia-smi runs as their user.
func TestNvidiaAsTheAgentsUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	o := smi(t, "usr/bin", `echo "$(id -u) $(id -g) $(id -G), 1024"`+"\n")
	for dir := o.Root; dir != "/" && dir != os.TempDir(); dir = filepath.Dir(dir) {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	o.User = &contract.FileOwner{UID: 1000, GID: 1000}
	if got := Nvidia(t.Context(), o); len(got) != 1 || got[0].Model != "NVIDIA 1000 1000 1000" {
		t.Errorf("it ran as %+v", got)
	}
}
