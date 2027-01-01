package imagetest

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// repoDir is the repository root, where .github/workflows lives.
var repoDir = filepath.Join("..", "..", "..")

func workflowLines(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoDir, ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(b), "\n")
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// blockScalar returns the lines of the `key: |` block of the step named step in a workflow, without their indent.
func blockScalar(t *testing.T, lines []string, step, key string) []string {
	t.Helper()
	start := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSpace(l) == "- name: "+step })
	if start < 0 {
		t.Fatalf("no step %q", step)
	}
	stepIndent := indentOf(lines[start])
	for i := start + 1; i < len(lines) && (strings.TrimSpace(lines[i]) == "" || indentOf(lines[i]) > stepIndent); i++ {
		if strings.TrimSpace(lines[i]) != key+": |" {
			continue
		}
		keyIndent := indentOf(lines[i])
		var block []string
		for _, l := range lines[i+1:] {
			if strings.TrimSpace(l) != "" && indentOf(l) <= keyIndent {
				break
			}
			block = append(block, strings.TrimPrefix(l, strings.Repeat(" ", keyIndent+2)))
		}
		return block
	}
	t.Fatalf("step %q has no %s block", step, key)
	return nil
}

// code is the lines of a workflow without comments, for "does it ever do X" checks.
func code(lines []string) string {
	var out []string
	for _, l := range lines {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// image.yml stamps the release binary with its version, outputs the index digest, and leaves release-digests.json
// to release.yml, its one writer (machine.md §1.1, architecture.md §4.2, decisions-machine.md #6 and #25).
func TestWorkflowsAgreeOnTheImageDigest(t *testing.T) {
	image := workflowLines(t, "image.yml")
	args := blockScalar(t, image, "Build and push ${{ matrix.platform }} by digest", "build-args")
	for _, want := range []string{"LUNAFOLD_BINARY=source", "LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=${{ inputs.version }}", "LUNAFOLD_VERSION=${{ inputs.version }}"} {
		if !slices.Contains(args, want) {
			t.Errorf("image.yml build-args %q lack %q", args, want)
		}
	}
	imageCode := code(image)
	for _, want := range []string{
		"        value: ${{ jobs.merge.outputs.digest }}",
		"        value: ${{ jobs.merge.outputs.reference }}",
		"      digest: ${{ steps.index.outputs.digest }}",
		`          echo "digest=$digest" >> "$GITHUB_OUTPUT"`,
		`          echo "reference=$IMAGE:$VERSION@$digest" >> "$GITHUB_OUTPUT"`,
	} {
		if !strings.Contains(imageCode, "\n"+want+"\n") {
			t.Errorf("image.yml lacks the line %q", want)
		}
	}
	if strings.Contains(imageCode, "release-digests") {
		t.Error("image.yml writes release-digests.json; release.yml is its only writer")
	}

	release := code(workflowLines(t, "release.yml"))
	if n := strings.Count(release, "uses: ./.github/workflows/image.yml"); n != 1 {
		t.Errorf("release.yml calls image.yml %d times, want once", n)
	}
	for _, want := range []string{"DIGEST: ${{ needs.image.outputs.digest }}", `--image-digest "$DIGEST"`, "setup/scripts/write-release-digests.mjs"} {
		if !strings.Contains(release, want) {
			t.Errorf("release.yml lacks %q", want)
		}
	}
	others, err := filepath.Glob(filepath.Join(repoDir, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range others {
		name := filepath.Base(path)
		if name == "release.yml" {
			continue
		}
		text := code(workflowLines(t, name))
		if !strings.Contains(text, "write-release-digests") {
			continue
		}
		// These two build a package of their own for a test on clean machines, and can publish nothing.
		if name != "proof.yml" && name != "launch-windows.yml" {
			t.Errorf("%s writes release-digests.json; release.yml is its only writer", name)
			continue
		}
		for _, no := range []string{"npm publish", "gh release", "id-token", ": write", "secrets.", "docker push", "--push"} {
			if strings.Contains(text, no) {
				t.Errorf("%s has %q; only release.yml and image.yml publish", name, no)
			}
		}
		if !strings.Contains(text, "contents: read") {
			t.Errorf("%s does not say that it only reads the repository", name)
		}
	}
}

// A release runs run.sh on a machine with nothing but a checkout, and no pull request does: every folder whose packages run.sh
// asks for is installed there before it.
func TestTheReleaseInstallsWhatItsImageTestsNeed(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(machineDir, "test", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	needs := regexp.MustCompile(`(?m)^for need in (.+); do$`).FindSubmatch(script)
	if needs == nil {
		t.Fatal("machine/test/run.sh does not say which packages it needs")
	}
	image := workflowLines(t, "image.yml")
	steps := strings.Join(blockScalar(t, image, "Install what the image tests need", "run"), "\n")
	for _, need := range strings.Fields(string(needs[1])) {
		folder, _, _ := strings.Cut(need, "/node_modules/")
		if !strings.Contains(steps, "(cd "+folder+" && npm ci ") {
			t.Errorf("run.sh needs %s, and image.yml does not install the packages of %s", need, folder)
		}
	}
	text := code(image)
	if strings.Index(text, "- name: Install what the image tests need") > strings.Index(text, "run: sh machine/test/run.sh") {
		t.Error("image.yml installs the packages after the tests that need them")
	}
}

// The published index carries the image's own description: the image holds no Claude Code (DECISIONS.md D-110).
func TestIndexDescriptionIsTheImages(t *testing.T) {
	dockerfile, err := os.ReadFile(filepath.Join(machineDir, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	label := regexp.MustCompile(`org\.opencontainers\.image\.description="([^"]+)"`).FindSubmatch(dockerfile)
	if label == nil {
		t.Fatal("machine/Dockerfile has no org.opencontainers.image.description label")
	}
	annotation := regexp.MustCompile(`--annotation "index:org\.opencontainers\.image\.description=([^"]+)"`)
	found := annotation.FindAllStringSubmatch(code(workflowLines(t, "image.yml")), -1)
	if len(found) != 1 || found[0][1] != string(label[1]) {
		t.Errorf("image.yml annotates the index description %q, want the Dockerfile's label %q", found, label[1])
	}
}

// The image build's npm ci passes the flags every npm on the machine passes (machine.md §1.2, Go:
// contract.MachineNpmConfigArgs): no npm config file is read and npm makes no request for its own version.
func TestImageNpmCiFlags(t *testing.T) {
	dockerfile, err := os.ReadFile(filepath.Join(machineDir, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	arg := regexp.MustCompile(`(?m)^ARG NPM_CI="([^"]+)"$`).FindSubmatch(dockerfile)
	if arg == nil {
		t.Fatal("machine/Dockerfile has no NPM_CI argument")
	}
	if want := " --no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc "; !strings.Contains(string(arg[1]), want) {
		t.Errorf("machine/Dockerfile's NPM_CI is %q, want it to hold %q", arg[1], want)
	}
}

// The release smoke test of image.yml, run as GitHub runs it (bash -eo pipefail) against local images: `docker pull`
// is skipped and the pushed reference is mapped to a local image. It passes for the test image and fails for an image
// whose binary does not report the version the image is released as.
func TestReleaseSmokeStep(t *testing.T) {
	img := testImage(t)
	script := strings.Join(blockScalar(t, workflowLines(t, "image.yml"), "Smoke-test the release image", "run"), "\n")
	version := strings.TrimSpace(mustDocker(t, "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.version"}}`, img))
	arch := strings.TrimSpace(mustDocker(t, "image", "inspect", "--format", "{{.Architecture}}", img))

	if out, err := runSmokeStep(t, script, img, version, arch); err != nil {
		t.Errorf("smoke test of the test image (version %s): %v\n%s", version, err, out)
	}

	// The same image released as another version: its label says so, its binary does not.
	other := relabeled(t, img, "9.9.9-smoke")
	out, err := runSmokeStep(t, script, other, "9.9.9-smoke", arch)
	if err == nil || !strings.Contains(out, "lunafold version in the "+arch+" image printed 'lunafold "+version+"'") {
		t.Errorf("smoke test of a binary with another version: %v\n%s", err, out)
	}
}

func runSmokeStep(t *testing.T, script, local, version, arch string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	real, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	shim := `#!/bin/bash
set -euo pipefail
[ "$1" = pull ] && exit 0
args=()
for a in "$@"; do
  if [ "$a" = "$SHIM_REF" ]; then args+=("$SHIM_LOCAL"); else args+=("$a"); fi
done
if [ "${args[0]}" = run ]; then args=(run --name "${SHIM_PREFIX}smoke-$$-$RANDOM" "${args[@]:1}"); fi
exec "$SHIM_DOCKER" "${args[@]}"
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "step.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	const repository = "ghcr.io/hazemdawahi/lunafold-machine"
	digest := "sha256:" + strings.Repeat("5e", 32)
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", filepath.Join(dir, "step.sh"))
	cmd.Env = append(os.Environ(),
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"IMAGE="+repository, "VERSION="+version, "DIGEST="+digest, "ARCH="+arch,
		"SHIM_REF="+repository+"@"+digest, "SHIM_LOCAL="+local, "SHIM_DOCKER="+real, "SHIM_PREFIX="+testPrefix(),
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// relabeled is a copy of img whose version label is version (a new image, removed when the test ends).
func relabeled(t *testing.T, img, version string) string {
	t.Helper()
	name := testPrefix() + "relabeled:" + version
	tmp := containerName(t)
	mustDocker(t, "create", "--name", tmp, "--platform", platform(t), img)
	mustDocker(t, "commit", "--change", "LABEL org.opencontainers.image.version="+version, tmp, name)
	t.Cleanup(func() { _, _ = docker("image", "rm", "-f", name) })
	return name
}
