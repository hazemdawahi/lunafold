package agentstate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func shortName(t *testing.T, p string) string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	s, err := windowsName(func(buf *uint16, n uint32) (uint32, error) { return windows.GetShortPathName(name, buf, n) })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWindowsDiskNames(t *testing.T) {
	root := canonicalPath(t.TempDir())
	home := filepath.Join(root, "John Smith Übung")
	if err := os.MkdirAll(filepath.Join(home, "Dev"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := canonicalPath(strings.ToUpper(root) + `\john smith übung\DEV`); got != home+`\Dev` {
		t.Errorf("the disk's letters: %q, want %q", got, home+`\Dev`)
	}
	missing := home + `\not there`
	if got := canonicalPath(missing); got != missing {
		t.Errorf("a missing folder: %q", got)
	}
	// mklink /J needs no right. cmd.exe reads the quotes that Go writes.
	link := filepath.Join(root, "link")
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, home).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	if got := canonicalPath(link + `\dev`); got != home+`\Dev` {
		t.Errorf("through a junction: %q", got)
	}

	profile := contract.PathProfile{Home: link, Spaces: map[string]string{"spc_A": home + `\Dev`}, TmpRoot: home + `\Temp\claude`}
	win, paths, err := newWindowsPaths(profile, otherSpellings)
	if err != nil {
		t.Fatal(err)
	}
	if paths[contract.PathTokenHome] != link {
		t.Errorf("written back: %q", paths[contract.PathTokenHome])
	}
	if got := win.tokenize(home + `\x`); got != contract.PathTokenHome+"/x" {
		t.Errorf("the real name of a linked home: %q", got)
	}
	short := shortName(t, home)
	if strings.EqualFold(short, home) {
		t.Skip("this disk makes no short names")
	}
	if got := win.tokenize(short + `\Temp\claude\a.txt`); got != contract.PathTokenTmp+"/a.txt" {
		t.Errorf("the short name of a folder that is not there yet: %q", got)
	}
}

func TestWindowsSpaceOfOnDisk(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "dev", "Shop"), 0o700); err != nil {
		t.Fatal(err)
	}
	id, rel, ok := windowsSpaceOf(map[string]string{"spc_A": filepath.Join(root, "dev")}, strings.ToUpper(filepath.Join(root, "dev", "shop")), canonicalPath)
	if id != "spc_A" || rel != "Shop" || !ok {
		t.Errorf("%q %q %v", id, rel, ok)
	}
}
