package config

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"golang.org/x/sys/windows"
)

func accessList(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// config.md §1 (D-427): ~/.lunafold and its folders name this user and the system only, and so does
// everything in them, new or there before.
func TestPrivateDirsNameOnlyTheUserAndTheSystem(t *testing.T) {
	p := PathsIn(filepath.Join(t.TempDir(), ".lunafold"))
	if err := os.MkdirAll(p.RunDir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, fresh := filepath.Join(p.RunDir, "old"), filepath.Join(p.StateDir, "fresh")
	if err := os.WriteFile(old, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Everyone may read this folder, and what will be in it.
	open, err := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, _ := open.DACL()
	if err := windows.SetNamedSecurityInfo(p.RunDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time everything is in place
		if err := p.EnsureDirs(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fresh, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		want, err := ownerOnly()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{p.Root, p.RunDir, p.StateDir, p.LogDir} {
			if got := regexp.MustCompile(`^D:PAI?`).ReplaceAllString(accessList(t, d), "D:P"); got != want.String() {
				t.Fatalf("%s: %s, want %s", d, got, want)
			}
		}
		entry := regexp.MustCompile(`\([^)]*\)`)
		for _, f := range []string{old, fresh} {
			list := entry.FindAllString(accessList(t, f), -1)
			if len(list) != 2 {
				t.Fatalf("%s: %v, want the user and the system", f, list)
			}
			for _, ace := range list {
				if !regexp.MustCompile(`^\(A;ID;FA;;;`).MatchString(ace) {
					t.Fatalf("%s: %s is not inherited", f, ace)
				}
			}
		}
	}
}
