package daemon

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The folder rules on a real PC (D-426); TestWindowsRefusal has the rules themselves.
func TestSpaceRefusalOnThisPC(t *testing.T) {
	dir := t.TempDir()
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	there, none, deep := spaceRefusal(dir), spaceRefusal(filepath.Join(dir, "none")), spaceRefusal(filepath.Join(dir, "none", "deep"))
	slog.SetDefault(old)
	if there != "" || none != "" || deep != "" || log.Len() > 0 {
		t.Errorf("a folder on the disk of the temp folder: %q; one that does not exist: %q, %q; the log: %q", there, none, deep, log.String())
	}
	f := lookAtFolder(dir)
	if f.remote || f.cloud != "" || f.system != "NTFS" && f.system != "ReFS" || f.profile == "" || !filepath.IsAbs(f.real) {
		t.Errorf("%+v", f)
	}
	if got := spaceRefusal(filepath.VolumeName(dir) + `\`); !strings.Contains(got, "whole drive") {
		t.Errorf("a drive: %q", got)
	}
	profile, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{profile, filepath.Dir(profile), strings.ToUpper(profile)} {
		if got := spaceRefusal(p); !strings.Contains(got, "user profile") {
			t.Errorf("%s: %q", p, got)
		}
	}
	// The disk by way of its own share, which an administrator may open.
	share := `\\localhost\` + strings.Replace(filepath.VolumeName(dir), ":", "$", 1) + dir[2:]
	if got := spaceRefusal(share); !strings.Contains(got, "network drive") {
		t.Errorf("%s: %q", share, got)
	}
}

// A drive made with subst is the folder it stands for.
func TestSpaceRefusalLooksThroughSubst(t *testing.T) {
	profile, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("subst", "Q:", profile).CombinedOutput(); err != nil {
		t.Skipf("subst: %v %s", err, out)
	}
	defer func() { _ = exec.Command("subst", "Q:", "/D").Run() }()
	if got := spaceRefusal(`Q:\`); !strings.Contains(got, "user profile") {
		t.Errorf("%q, %+v", got, lookAtFolder(`Q:\`))
	}
}

// A cloud program's folder, and one below it, by the name the program gave itself. This test is such
// a program for a moment.
func TestSpaceRefusalOfACloudFolder(t *testing.T) {
	api := windows.NewLazySystemDLL("cldapi.dll")
	register, unregister := api.NewProc("CfRegisterSyncRoot"), api.NewProc("CfUnregisterSyncRoot")
	if err := register.Find(); err != nil {
		t.Skip(err)
	}
	root := filepath.Join(t.TempDir(), "cloud")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	path, name, version := windows.StringToUTF16Ptr(root), windows.StringToUTF16Ptr("Lunafold Test Cloud"), windows.StringToUTF16Ptr("1")
	reg := struct { // CF_SYNC_REGISTRATION
		size           uint32
		name, version  *uint16
		rootID         uintptr
		rootIDLength   uint32
		fileID         uintptr
		fileIDLength   uint32
		providerIDZero windows.GUID
	}{name: name, version: version}
	reg.size = uint32(unsafe.Sizeof(reg))
	policies := struct { // CF_SYNC_POLICIES
		size                                                 uint32
		hydration, hydrationMods, population, populationMods uint16
		inSync, hardLink, placeholders                       uint32
	}{hydration: 1, population: 2} // FULL, FULL
	policies.size = uint32(unsafe.Sizeof(policies))
	if hr, _, _ := register.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&reg)), uintptr(unsafe.Pointer(&policies)), 0); hr != 0 {
		t.Skipf("CfRegisterSyncRoot: %#x", hr)
	}
	defer func() { _, _, _ = unregister.Call(uintptr(unsafe.Pointer(path))) }()
	for _, p := range []string{root, filepath.Join(root, "sub")} {
		if got := spaceRefusal(p); !strings.Contains(got, "belongs to Lunafold Test Cloud") {
			t.Errorf("%s: %q", p, got)
		}
	}
	if got := spaceRefusal(filepath.Dir(root)); got != "" {
		t.Errorf("the folder above it: %q", got)
	}
}

func TestSpaceWarningsOnThisPC(t *testing.T) {
	docs, err := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DEFAULT)
	if err != nil {
		t.Skip(err)
	}
	dir, err := os.MkdirTemp(docs, "lunafold")
	if err != nil {
		t.Skip(err)
	}
	defer os.RemoveAll(dir)
	asked := false
	got := SpaceWarnings([]contract.LocalSpace{{SpaceID: "spc_a", Path: dir}}, func(string) string {
		asked = true
		return `C:\` + strings.Repeat("x", 300)
	})
	if len(got) == 0 || !strings.Contains(got[0].Message, "controlled folder access") {
		t.Fatalf("%+v", got)
	}
	if asked == longPaths() || (len(got) == 2) != asked {
		t.Errorf("long paths on %v, asked for the longest path %v: %+v", longPaths(), asked, got)
	}
}
