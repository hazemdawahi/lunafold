package sync

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The space has old entries of a folder that .gitignore leaves out by now. A device that joins does not get them, nor what was
// deleted meanwhile. Once the folder is let in again, they come from the space (state.md §10.1, D-708).
func TestAJoiningDeviceGetsNothingOfAnIgnoredFolder(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			for _, p := range []string{"keep.txt", "app/data/one.csv", "app/data/two.csv", "app/data/deep/three.csv", "app/src/main.go", "lib/out/x.bin",
				"lib/.git/HEAD", "lib/mine/todo.txt"} {
				a.write(p, "text of "+p)
			}
			a.flush()
			a.write("app/.gitignore", "data/\n")
			a.write(".gitignore", "lib/out/\n")
			a.write("lib/.git/info/exclude", "mine/\n")
			a.flush()
			a.remove("app/data/one.csv")
			a.flush()
			b := c.device("Beta", kind)
			b.mustRead("app/src/main.go", "text of app/src/main.go")
			b.mustRead("app/.gitignore", "data/\n")
			for _, p := range []string{"app/data", "lib/out", "lib/mine"} {
				if b.exists(p) {
					t.Errorf("%s is ignored, and came to the device that joined: %q", p, b.names(p))
				}
			}
			b.flush()
			a.apply()
			if a.exists("app/data/one.csv") {
				t.Error("a file that was deleted while its folder was ignored is back")
			}
			a.write("app/.gitignore", "# nothing\n")
			a.rescan()
			a.flush()
			b.arrives("app/data/two.csv", "text of app/data/two.csv")
			b.arrives("app/data/deep/three.csv", "text of app/data/deep/three.csv")
		})
	}
}
