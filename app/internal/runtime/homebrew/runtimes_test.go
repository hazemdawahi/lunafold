package homebrew

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRuntimesAreThoseOfTheHomeFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins are shell scripts")
	}
	home := t.TempDir()
	t.Setenv("NVM_DIR", t.TempDir()) // not in the home folder: it does not count
	t.Setenv("FNM_DIR", filepath.Join(home, "fnm"))
	program := func(path, says string) {
		write(t, filepath.Join(home, filepath.FromSlash(path)), "#!/bin/sh\necho x >> '"+home+"/asked'\necho '"+says+"'\n", 0o755)
	}
	program(".nvm/versions/node/v22.22.1/bin/node", "")
	program(".nvm/versions/node/v9-half/lib/x", "") // still coming
	program("fnm/node-versions/v24.1.0/installation/bin/node", "")
	program(".local/share/fnm/node-versions/v18.0.0/installation/bin/node", "") // FNM_DIR is another place
	program(".volta/tools/image/node/20.1.0/bin/node", "")
	program(".local/share/uv/python/cpython-3.13.9-macos-aarch64-none/bin/python3", "")
	program(".local/share/uv/python/pypy-3.10.16-macos-aarch64-none/bin/pypy", "")
	if err := os.Symlink("cpython-3.13.9-macos-aarch64-none", filepath.Join(home, ".local/share/uv/python/cpython-3.13-macos-aarch64-none")); err != nil {
		t.Fatal(err)
	}
	program(".bun/bin/bun", "1.4.4")
	program(".rustup/toolchains/nightly-aarch64-apple-darwin/bin/rustc", "rustc 1.96.0-nightly (abc 2026-05-01)")
	program(".rustup/toolchains/broken/bin/rustc", "error: no such toolchain")
	write(t, filepath.Join(home, ".bun", "bin", "pad"), "", 0o644)

	look := func() (all []string) {
		for _, r := range Runtimes(context.Background(), home) {
			if r.Bytes == nil || *r.Bytes != 1_000_000 {
				t.Errorf("%s %s has no size in whole megabytes", r.Name, r.Version)
			}
			all = append(all, r.Name+" "+r.Version+" "+string(r.Manager))
		}
		return all
	}
	want := []string{"node 22.22.1 nvm", "node 24.1.0 fnm", "node 20.1.0 volta", "python 3.13.9 uv", "bun 1.4.4 bun", "rust 1.96.0-nightly rustup"}
	if got := look(); !slices.Equal(got, want) {
		t.Fatalf("runtimes %q, want %q", got, want)
	}
	asked := func() int {
		b, _ := os.ReadFile(filepath.Join(home, "asked"))
		return strings.Count(string(b), "x")
	}
	before := asked()
	if look(); asked() != before+1 { // the broken one, which has no answer to keep
		t.Errorf("%d programs were asked again although their files are the same", asked()-before)
	}
	program(".bun/bin/bun", "1.5.0 ")
	if got := look(); !slices.Contains(got, "bun 1.5.0 bun") {
		t.Errorf("after an upgrade: %q", got)
	}
	if got := Runtimes(context.Background(), t.TempDir()); got == nil || len(got) != 0 {
		t.Errorf("an empty home folder gave %#v", got)
	}
}
