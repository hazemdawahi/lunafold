package imagetest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sourceBuild builds the lunafold stage of machine/Dockerfile with LUNAFOLD_BINARY=source, as image.yml does, from a
// build context whose app/ holds files (path below app/ → content), and returns what the built binary prints.
func sourceBuild(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	p := platform(t)
	dir := t.TempDir()
	for path, content := range files {
		full := filepath.Join(dir, "app", filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	img := testPrefix() + "source:" + name
	t.Cleanup(func() { _, _ = docker("image", "rm", "-f", img) })
	mustDocker(t, "buildx", "build", "-f", filepath.Join(repoDir, "machine", "Dockerfile"), "--target", "lunafold",
		"--platform", p, "--build-arg", "LUNAFOLD_BINARY=source",
		"--build-arg", "LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=1.2.3-source", "--load", "-t", img, dir)
	arch := p[strings.LastIndex(p, "/")+1:]
	return strings.TrimSpace(mustDocker(t, "run", "--rm", "--name", containerName(t), "--platform", p,
		"--entrypoint", "/out/linux-"+arch+"/lunafold", img))
}

// TestSourceBuildWiring: the image's source build passes the build tag lunafold_wire while a file in
// app/cmd/lunafold carries that constraint, as `make binaries-linux` and release.yml build the binary, and no tag once
// none does (security-supply.md open item: the image shipped the runner's stub wiring).
func TestSourceBuildWiring(t *testing.T) {
	testImage(t)
	module := map[string]string{
		"go.mod": "module example.invalid/lunafold\n\ngo 1.27\n",
		"go.sum": "",
		"cmd/lunafold/main.go": "package main\n\nimport \"fmt\"\n\nvar version = \"0.0.0-dev\"\n\n" +
			"func main() { fmt.Println(\"lunafold\", version, wiring) }\n",
	}
	with := func(extra map[string]string) map[string]string {
		files := map[string]string{}
		for k, v := range module {
			files[k] = v
		}
		for k, v := range extra {
			files[k] = v
		}
		return files
	}
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"wired", with(map[string]string{
			"cmd/lunafold/wire.go":      "//go:build lunafold_wire\n\npackage main\n\nconst wiring = \"wired\"\n",
			"cmd/lunafold/wire_stub.go": "//go:build !lunafold_wire\n\npackage main\n\nconst wiring = \"stub\"\n",
		}), "lunafold 1.2.3-source wired"},
		{"untagged", with(map[string]string{
			"cmd/lunafold/wiring.go": "//go:build !lunafold_wire\n\npackage main\n\nconst wiring = \"untagged\"\n",
		}), "lunafold 1.2.3-source untagged"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := sourceBuild(t, c.name, c.files); got != c.want {
				t.Errorf("the source-built binary printed %q, want %q", got, c.want)
			}
		})
	}
}
