package hoststop

import (
	"os"
	"path/filepath"
	"testing"
)

// The folder that stands for the host counts under the test switch only.
func TestPlacesNeedTheTestSwitch(t *testing.T) {
	dir := t.TempDir()
	check := func(when, sys, metadata, proc string) {
		t.Helper()
		if o := places(); o.SysRoot != sys || o.MetadataURL != metadata || procRoot() != proc {
			t.Errorf("%s: %q, %q, %q; want %q, %q, %q", when, o.SysRoot, o.MetadataURL, procRoot(), sys, metadata, proc)
		}
	}
	t.Setenv("LUNAFOLD_TEST_HOST", dir)
	t.Setenv("LUNAFOLD_TEST_HOOKS", "")
	check("without the switch", "", "", "/proc")
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	check("a folder without proc", filepath.Join(dir, "sys"), "http://127.0.0.1:9", "/proc")
	if err := os.Mkdir(filepath.Join(dir, "proc"), 0o700); err != nil {
		t.Fatal(err)
	}
	check("a folder with proc", filepath.Join(dir, "sys"), "http://127.0.0.1:9", filepath.Join(dir, "proc"))
}
