package homebrew

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// fakeBrew is a folder of Homebrew whose brew leaves a file when somebody starts it.
func fakeBrew(t *testing.T) (prefix, started string) {
	prefix = t.TempDir()
	started = filepath.Join(prefix, "started")
	write(t, filepath.Join(prefix, "bin", "brew"), "#!/bin/sh\ntouch '"+started+"'\n", 0o755)
	return prefix, started
}

func keg(t *testing.T, prefix, name, version, tap string, onRequest bool, at int64) {
	t.Helper()
	dir := filepath.Join(prefix, "Cellar", name, version)
	write(t, filepath.Join(dir, "INSTALL_RECEIPT.json"), fmt.Sprintf(
		`{"installed_as_dependency":%v,"installed_on_request":%v,"time":%d,"source":{"tap":%q}}`, !onRequest, onRequest, at, tap), 0o644)
	write(t, filepath.Join(dir, "bin", "x"), strings.Repeat("x", 1_200_000), 0o755)
}

func caskOf(t *testing.T, prefix, name, version, receipt string) string {
	t.Helper()
	dir := filepath.Join(prefix, "Caskroom", name)
	if receipt != "" {
		write(t, filepath.Join(dir, ".metadata", "INSTALL_RECEIPT.json"), receipt, 0o644)
	}
	if err := os.MkdirAll(filepath.Join(dir, version), 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, version)
}

func packagesOf(list []contract.HomebrewPackage) (all []string) {
	for _, p := range list {
		all = append(all, p.Name+" "+p.Version+" "+p.Tap)
	}
	return all
}

func TestReadTellsWhatTheOwnerAskedFor(t *testing.T) {
	prefix, started := fakeBrew(t)
	keg(t, prefix, "jq", "1.7", "homebrew/core", true, 100)
	keg(t, prefix, "jq", "1.8.1_1", "homebrew/core", true, 200)
	keg(t, prefix, "oniguruma", "6.9.10", "homebrew/core", false, 100) // came along with jq
	keg(t, prefix, "python@3.13", "3.13.9_1", "homebrew/core", true, 100)
	keg(t, prefix, "terraform", "1.16.2", "hashicorp/tap", true, 100)
	keg(t, prefix, "gemini-cli", "0.74.1", "homebrew/core", true, 100) // an agent, by its package
	keg(t, prefix, "codex", "0.179.0", "homebrew/core", true, 100)     // and by its command
	keg(t, prefix, "mine", "1.0", "", true, 100)                       // from a file of the owner
	keg(t, prefix, "-force", "1.0", "homebrew/core", true, 100)
	keg(t, prefix, "Upper", "1.0", "homebrew/core", true, 100)
	keg(t, prefix, "odd", "1.0 --HEAD", "homebrew/core", true, 100)
	keg(t, prefix, "oddtap", "1.0", "a/b/c --x", true, 100)
	write(t, filepath.Join(prefix, "Cellar", "torn", "1.0", "INSTALL_RECEIPT.json"), `{"installed_on_req`, 0o644)
	write(t, filepath.Join(prefix, "Cellar", "bare", "1.0", "bin", "bare"), "x", 0o755)

	apps := t.TempDir()
	write(t, filepath.Join(apps, "Rectangle.app", "Contents", "x"), strings.Repeat("x", 3_100_000), 0o644)
	at := caskOf(t, prefix, "rectangle", "0.95,102", `{"installed_on_request":true,"source":{"tap":"homebrew/cask","version":"0.90,1"}}`)
	if err := os.Symlink(filepath.Join(apps, "Rectangle.app"), filepath.Join(at, "Rectangle.app")); err != nil {
		t.Skip("no links here: ", err)
	}
	caskOf(t, prefix, "old", "2.0", `{"source":{"tap":"homebrew/cask"}}`) // says nothing of who asked
	caskOf(t, prefix, "along", "2.0", `{"installed_on_request":false,"source":{"tap":"homebrew/cask"}}`)
	caskOf(t, prefix, "nothing", "2.0", "")
	caskOf(t, prefix, "claude-code@latest", "2.1.341", `{"installed_on_request":true,"source":{"tap":"homebrew/cask"}}`)
	claude := caskOf(t, prefix, "claude", "1.0", `{"installed_on_request":true,"source":{"tap":"homebrew/cask"}}`)
	write(t, filepath.Join(claude, "Claude.app", "x"), "x", 0o644) // the app is not the agent
	if err := os.Symlink("rectangle", filepath.Join(prefix, "Caskroom", "renamed")); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{"hashicorp/homebrew-tap", "homebrew/homebrew-core", "someone/other"} {
		if err := os.MkdirAll(filepath.Join(prefix, "Library", "Taps", filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	h := Read(context.Background(), prefix, true)
	if got, want := packagesOf(h.Formulae), []string{"jq 1.8.1_1 ", "python@3.13 3.13.9_1 ", "terraform 1.16.2 hashicorp/tap"}; !slices.Equal(got, want) {
		t.Errorf("formulae %q, want %q", got, want)
	}
	if got, want := packagesOf(h.Casks), []string{"claude 1.0 ", "old 2.0 ", "rectangle 0.95,102 "}; !slices.Equal(got, want) {
		t.Errorf("casks %q, want %q", got, want)
	}
	if !slices.Equal(h.Taps, []string{"hashicorp/tap"}) {
		t.Errorf("taps %q", h.Taps)
	}
	if b := *h.Formulae[0].Bytes; b != 2_000_000 {
		t.Errorf("jq has %d bytes, want its own version alone in whole megabytes", b)
	}
	if b := *h.Casks[2].Bytes; b != 4_000_000 {
		t.Errorf("rectangle has %d bytes, want those of its app", b)
	}
	if _, err := os.Stat(started); err == nil {
		t.Error("brew was started")
	}
	h = Read(context.Background(), prefix, false)
	if got := packagesOf(h.Formulae); len(got) != 3 || h.Formulae[0].Bytes != nil || h.Casks[2].Bytes != nil {
		t.Errorf("without sizes: %q, %v", got, h.Formulae[0].Bytes)
	}
	ended, end := context.WithCancel(context.Background())
	end()
	keg(t, prefix, "fd", "10.4.2", "homebrew/core", true, 100) // whose size nobody knows yet
	if h := Read(ended, prefix, true); h != nil {
		t.Errorf("a stop in the middle gave %+v", h)
	}
}

func TestReadWithoutHomebrewAndWithAnEmptyOne(t *testing.T) {
	if h := Read(context.Background(), "", true); h != nil {
		t.Errorf("no Homebrew gave %+v", h)
	}
	prefix, _ := fakeBrew(t)
	want := &contract.HomebrewList{Formulae: []contract.HomebrewPackage{}, Casks: []contract.HomebrewPackage{}, Taps: []string{}}
	if h := Read(context.Background(), prefix, true); !reflect.DeepEqual(h, want) { // the schema wants three lists
		t.Errorf("an empty one gave %+v", h)
	}
}

func TestReadFindsTheTapsOfAnIntelMac(t *testing.T) {
	prefix, _ := fakeBrew(t)
	if err := os.MkdirAll(filepath.Join(prefix, "Homebrew", "Library", "Taps", "stripe", "homebrew-stripe-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if h := Read(context.Background(), prefix, true); !slices.Equal(h.Taps, []string{"stripe/stripe-cli"}) {
		t.Errorf("taps %q", h.Taps)
	}
}

func TestFindTakesTheHomebrewOfThisProcessor(t *testing.T) {
	for _, c := range []struct {
		os, arch string
		want     []string
	}{{"darwin", "arm64", []string{"/opt/homebrew"}}, {"darwin", "amd64", []string{"/usr/local"}}, {"linux", "amd64", nil}, {"windows", "arm64", nil}} {
		if got := places(c.os, c.arch); !slices.Equal(got, c.want) {
			t.Errorf("%s %s: %q, want %q", c.os, c.arch, got, c.want)
		}
	}
	real := Places
	t.Cleanup(func() { Places = real })
	prefix, _ := fakeBrew(t)
	if err := os.Chmod(filepath.Join(prefix, "bin", "brew"), 0o755); err != nil {
		t.Fatal(err)
	}
	Places = []string{t.TempDir(), prefix}
	if got, ok := Find(); !ok && os.PathSeparator == '/' || ok && got != prefix {
		t.Errorf("Find = %q, %v", got, ok)
	}
	Places = []string{t.TempDir()}
	if got, ok := Find(); ok {
		t.Errorf("Find = %q without a brew", got)
	}
}

func TestChangedTellsEachInstall(t *testing.T) {
	prefix, _ := fakeBrew(t)
	home := t.TempDir()
	keg(t, prefix, "jq", "1.7", "homebrew/core", false, 100)
	caskOf(t, prefix, "rectangle", "1", `{"source":{"tap":"homebrew/cask"}}`)
	old := time.Now().Add(-time.Hour)
	age := func() { // so that each change has another time, also on a disk with coarse ones
		for _, root := range []string{prefix, home} {
			_ = filepath.WalkDir(root, func(path string, _ os.DirEntry, _ error) error { return os.Chtimes(path, old, old) })
		}
	}
	age()
	last := Changed(prefix, home)
	if Changed(prefix, home) != last {
		t.Fatal("nothing changed, and it says so")
	}
	for name, change := range map[string]func(){
		"a new version": func() { keg(t, prefix, "jq", "1.8", "homebrew/core", false, 200) },
		"now asked for": func() {
			_ = os.Remove(filepath.Join(prefix, "Cellar", "jq", "1.7", "INSTALL_RECEIPT.json"))
			keg(t, prefix, "jq", "1.7", "homebrew/core", true, 300)
		},
		"a removed cask": func() { _ = os.RemoveAll(filepath.Join(prefix, "Caskroom", "rectangle")) },
		"a tap":          func() { _ = os.MkdirAll(filepath.Join(prefix, "Library", "Taps", "a", "homebrew-b"), 0o755) },
		"a Node":         func() { write(t, filepath.Join(home, ".nvm", "versions", "node", "v22.1.0", "bin", "node"), "", 0o755) },
		"a Bun":          func() { write(t, bunIn(home), "x", 0o755) },
	} {
		age()
		before := Changed(prefix, home)
		if change(); Changed(prefix, home) == before {
			t.Errorf("%s is no change", name)
		}
	}
	if Changed("", home) == Changed(prefix, home) {
		t.Error("Homebrew itself is no change")
	}
}
