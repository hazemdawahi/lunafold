package disk

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// volume is the top folder of a small virtual disk of its own, as an external drive is one. Only an administrator can make it.
func volume(t *testing.T, _, _ string) string {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an administrator can make a virtual disk")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir()) // DiskPart finds an attached disk by the long name of its file alone
	must(t, err)
	drives, err := windows.GetLogicalDrives()
	must(t, err)
	letter := ""
	for l := 'Z'; l > 'F' && letter == ""; l-- {
		if drives&(1<<(l-'A')) == 0 {
			letter = string(l)
		}
	}
	file, script := filepath.Join(dir, "disk.vhdx"), filepath.Join(dir, "script.txt")
	diskpart := func(lines ...string) error {
		text := fmt.Sprintf("select vdisk file=\"%s\"\r\n", file) + strings.Join(lines, "\r\n") + "\r\n"
		if lines[0] == "attach vdisk" {
			text = fmt.Sprintf("create vdisk file=\"%s\" maximum=100 type=expandable\r\n", file) + text
		}
		must(t, os.WriteFile(script, []byte(text), 0o644))
		out, err := exec.Command("diskpart", "/s", script).CombinedOutput()
		if err != nil {
			err = fmt.Errorf("%w\n%s", err, out)
		}
		return err
	}
	if err := diskpart("attach vdisk", "create partition primary", "format fs=ntfs quick", "assign letter="+letter); err != nil {
		t.Skipf("this machine makes no virtual disk: %v", err)
	}
	t.Cleanup(func() { _ = diskpart("detach vdisk") })
	return letter + `:\`
}
