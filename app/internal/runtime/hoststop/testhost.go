package hoststop

import (
	"cmp"
	"os"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hostfacts"
)

// testHostEnv names a folder that stands for the host under LUNAFOLD_TEST_HOOKS=1: its `sys`, and its `proc` when it has
// one, are read in the place of /sys and /proc, and no provider's metadata service is asked. The end to end harness runs
// the runner as a plain process on a computer that is no server of anybody's (docs/integration/harness.md).
const testHostEnv = "LUNAFOLD_TEST_HOST"

func testHost() string {
	if os.Getenv(control.TestHooksEnv) != "1" {
		return ""
	}
	return os.Getenv(testHostEnv)
}

// places is where Facts reads: the real host, but for a test.
func places() hostfacts.Options {
	dir := testHost()
	if dir == "" {
		return hostfacts.Options{}
	}
	o := hostfacts.Options{SysRoot: filepath.Join(dir, "sys"), MetadataURL: "http://127.0.0.1:9"}
	if proc := filepath.Join(dir, "proc"); isDir(proc) {
		o.ProcRoot = proc
	}
	return o
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func procRoot() string { return cmp.Or(places().ProcRoot, "/proc") }
