package imagetest

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	firstTry  = "0.2.0-rc.1"
	secondTry = "0.2.0-rc.2"
)

// TestReleaseOnAServer is the whole way of a test version onto a server: the package as tools/release/build.mjs packs it, put in with
// the line of docs/RELEASING.md, the release's own image as one index for two processors in a registry that answers as ghcr.io, and a
// server over SSH that has no Docker yet. LUNAFOLD_TEST_RELEASE is the folder of build.mjs.
func TestReleaseOnAServer(t *testing.T) {
	dist := os.Getenv("LUNAFOLD_TEST_RELEASE")
	if dist == "" {
		t.Skip("LUNAFOLD_TEST_RELEASE is not set")
	}
	w := newAddWorld(t)
	shop := filepath.Join(w.dir, "shop")
	web := httptest.NewServer(http.FileServer(http.Dir(shop)))
	t.Cleanup(web.Close)
	one := w.published(t, dist, shop, firstTry)
	two := w.published(t, dist, shop, secondTry)
	w.use(t, one)
	mac := w.owns(t, w.r.ServerURL)
	w.save(t, "notes.txt", "written on the computer")

	global := filepath.Join(mac.home, ".npm-global", "bin")
	// With nvm on a Mac npm's folder stands before the program's own.
	path := strings.Join([]string{w.binDir, global, filepath.Dir(w.node), filepath.Join(mac.home, ".lunafold", "bin"), "/usr/bin", "/bin", "/usr/sbin", "/sbin"}, ":")
	plainEnv := append(sessionsEnv(), "PATH="+path, "HOME="+mac.home, "TMPDIR="+os.TempDir(), "TERM=xterm", "LANG=en_US.UTF-8",
		"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_TEST_SECRETS_DIR="+filepath.Join(mac.home, "secrets"), "LUNAFOLD_TEST_CA_FILE="+w.r.CAFile)
	types := func(t *testing.T, line string, more ...string) *terminal {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", "stty cols 120 rows 40 && "+line)
		cmd.Dir = filepath.Join(mac.home, "Demo")
		cmd.Env = append(append([]string{}, plainEnv...), more...)
		return startAtTerminal(t, line, cmd)
	}
	hub := []string{"HTTPS_PROXY=" + w.proxy}
	// says runs a line to its end and shows what the person saw.
	says := func(t *testing.T, line string, more ...string) (string, int) {
		t.Helper()
		x := types(t, line, more...)
		x.person(t, w.answers())
		out, code := x.wait(3 * time.Minute)
		t.Logf("$ %s\n%s\n[ended with %d after %s]", line, plain(out), code, time.Since(x.began).Round(100*time.Millisecond))
		return plain(out), code
	}
	install := func(t *testing.T, version string) {
		t.Helper()
		if _, code := says(t, "npm install -g --allow-remote=all "+web.URL+"/v"+version+"/lunafold-"+version+".tgz"); code != 0 {
			t.Fatal("npm did not take the package")
		}
	}
	there := func(t *testing.T, script string) string {
		t.Helper()
		out, err := w.console(w.server, "root", script)
		t.Logf("on the server: %s\n%s(%v)", script, out, err)
		return out
	}
	runs := func(t *testing.T) string {
		t.Helper()
		return w.mustConsole(t, w.server, "root", "docker inspect -f '{{.Config.Image}}' lunafold-machine")
	}
	add := func(t *testing.T) string {
		t.Helper()
		out, code := says(t, "npx lunafold add owner@build-box", hub...)
		if code != 0 {
			t.Errorf("the add ended with %d", code)
		}
		return out
	}
	says(t, "npm config set prefix ~/.npm-global")

	if !w.step(t, "the first add, to a server without Docker", func(t *testing.T) {
		install(t, firstTry)
		x := types(t, "npx lunafold add owner@build-box", hub...)
		// The owner types what it shows, in a second window.
		for _, line := range []string{"sudo apt-get update && sudo apt-get install -y docker.io", "sudo systemctl enable --now docker"} {
			x.expect("'"+line+"'", 2*time.Minute)
			if out, err := w.sshRun("owner@build-box", line); err != nil {
				t.Fatalf("%s: %v\n%s", line, err, out)
			}
		}
		x.person(t, w.answers())
		out := w.ended(t, x, 0)
		w.wantSaid(t, out, msgInHub)
		there(t, "docker ps -a; docker image ls --digests; docker image inspect --format '{{.Architecture}} {{.RepoTags}} {{.RepoDigests}}' '"+one.image+"'; docker exec lunafold-machine lunafold version; docker version --format '{{.Server.Version}}'; docker info --format '{{.Driver}}'; df -h /var/lib/docker | tail -1")
		if got := runs(t); got != one.image {
			t.Errorf("the container has %s, want %s", got, one.image)
		}
	}) {
		t.Fatal("the add did not work")
	}

	w.step(t, "the first command and the status", func(t *testing.T) {
		const command = "run build-box -- 'cat notes.txt; echo; uname -m; lunafold version'"
		if out, code := says(t, "~/.lunafold/bin/lunafold "+command, hub...); code != 0 || !strings.Contains(out, "written on the computer") {
			t.Errorf("the command ended with %d", code)
		}
		for _, line := range []string{"status", "machines", "jobs"} {
			if _, code := says(t, "~/.lunafold/bin/lunafold "+line, hub...); code != 0 {
				t.Errorf("lunafold %s ended with %d", line, code)
			}
		}
		w.works(t, w.server, "build-box")
	})

	w.step(t, "the same commands as the guide writes them, with npm's folder first", func(t *testing.T) {
		for _, line := range []string{"lunafold run build-box -- ls", "lunafold status", "lunafold machines", "npx lunafold status"} {
			if _, code := says(t, "which lunafold; "+line, hub...); code != 0 {
				t.Errorf("%s ended with %d", line, code)
			}
		}
	})

	t.Run("the program's own add asks npm", func(t *testing.T) { says(t, "~/.lunafold/bin/lunafold add owner@build-box") })

	w.step(t, "the next test version, and the one before again", func(t *testing.T) {
		w.noCommand(t, w.server)
		w.use(t, two)
		install(t, secondTry)
		w.wantSaid(t, add(t), "Lunafold here is an older version.")
		if got := runs(t); got != two.image {
			t.Errorf("the container has %s, want %s", got, two.image)
		}
		there(t, "docker exec lunafold-machine lunafold version; docker image ls --digests")
		w.works(t, w.server, "build-box")
		w.noCommand(t, w.server)
		w.use(t, one)
		install(t, firstTry)
		add(t)
		t.Logf("after an add with the version before, the server has %s", runs(t))
	})

	w.step(t, "remove, and what is there then", func(t *testing.T) {
		if _, code := says(t, "~/.lunafold/bin/lunafold remove build-box", append(hub, "SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22")...); code != 0 {
			t.Errorf("the remove ended with %d", code)
		}
		time.Sleep(10 * time.Second)
		there(t, "docker ps -a; docker volume ls; docker logs --tail 5 lunafold-machine 2>&1; docker exec lunafold-machine lunafold runner who; ls -la ~owner/.lunafold")
		says(t, "~/.lunafold/bin/lunafold machines", hub...)
		says(t, "~/.lunafold/bin/lunafold run build-box -- ls", hub...)
	})

	w.step(t, "added again, and taken away for good", func(t *testing.T) {
		add(t)
		w.works(t, w.server, "build-box")
		if _, code := says(t, "~/.lunafold/bin/lunafold remove build-box", append(hub, "SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22")...); code != 0 {
			t.Errorf("the remove ended with %d", code)
		}
		// As the steps for the server say it.
		if out, err := w.sshRun("owner@build-box", "sudo docker rm -f lunafold-machine && sudo docker volume rm lunafold-data lunafold-home lunafold-users lunafold-work && sudo docker image ls -q ghcr.io/hazemdawahi/lunafold-machine | sort -u | xargs -r sudo docker image rm -f && rm -rf ~/.lunafold"); err != nil {
			t.Errorf("taking it away: %v\n%s", err, out)
		}
		left := there(t, "docker ps -aq; docker volume ls -q; docker image ls -q; docker network ls --format '{{.Name}}'; ls -A ~owner/.lunafold 2> /dev/null; ls -A /var/lib/lunafold 2> /dev/null")
		t.Logf("what is left:\n%s", left)
	})
}

// published puts a version into the registry as image.yml does and packs its package with that digest as release.yml does. The second
// version is the first under another name of the same length.
func (w *addWorld) published(t *testing.T, dist, shop, version string) release {
	t.Helper()
	dir := filepath.Join(w.dir, "release-"+version)
	archives := filepath.Join(dir, "dist")
	if err := os.MkdirAll(archives, 0o700); err != nil {
		t.Fatal(err)
	}
	tool := func(dir, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	named := func(path string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.ReplaceAll(b, []byte(firstTry), []byte(version)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// The image, with the test hub's authority among the trusted roots: that is the only thing that the release's own does not have.
	ctx := filepath.Join(dir, "image")
	if err := os.Mkdir(ctx, 0o700); err != nil {
		t.Fatal(err)
	}
	copyFile(t, w.r.CAFile, filepath.Join(ctx, "ca.pem"), 0o644)
	dockerfile := "ARG BASE\nFROM ${BASE}\nCOPY --chmod=0644 ca.pem /etc/ssl/certs/lunafold-test-router.pem\n"
	if version != firstTry {
		copyFile(t, w.lunafoldBin, filepath.Join(ctx, "lunafold"), 0o755)
		named(filepath.Join(ctx, "lunafold"))
		dockerfile += "COPY --chmod=0755 lunafold /usr/local/bin/lunafold\nLABEL org.opencontainers.image.version=" + version + "\n"
	}
	if err := os.WriteFile(filepath.Join(ctx, "Dockerfile"), []byte(dockerfile), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(dir, "image.json")
	mustDocker(t, "buildx", "build", "--quiet", "--platform", platform(t), "--provenance=false", "--sbom=false", "--build-arg", "BASE="+testImage(t),
		"--output", "type=image,name="+w.registry+"/"+imageRepository+":one,push=true,store=false,registry.insecure=true,oci-mediatypes=true", "--metadata-file", meta, ctx)
	var m struct {
		Digest string `json:"containerimage.digest"`
	}
	readJSON(t, meta, &m)
	digest := w.index(t, version, m.Digest)
	t.Logf("%s: the image %s in the index %s", version, m.Digest, digest)

	// The package.
	files, err := filepath.Glob(filepath.Join(dist, "lunafold-*.tar.gz"))
	if err != nil || len(files) != 4 {
		t.Fatalf("the archives of the release: %q, %v", files, err)
	}
	for _, f := range files {
		copyFile(t, f, filepath.Join(archives, strings.ReplaceAll(filepath.Base(f), firstTry, version)), 0o600)
	}
	tool(dir, "tar", "-xzf", filepath.Join(dist, "lunafold-"+firstTry+".tgz"))
	for _, name := range []string{"package.json", "assets/router/worker.js"} {
		if version != firstTry {
			named(filepath.Join(dir, "package", name))
		}
	}
	digests := filepath.Join(dir, "package", "release-digests.json")
	tool(w.repo, w.node, "setup/scripts/write-release-digests.mjs", "--version", version, "--dist", archives, "--image-digest", digest, "--out", digests)
	t.Log(tool(w.repo, w.node, "--experimental-transform-types", "--no-warnings", "--input-type=module", "-e",
		`import { readFileSync } from "node:fs"; import { parseReleaseDigests } from "./setup/src/lib/release.ts"; console.log(parseReleaseDigests(readFileSync("`+digests+`", "utf8"), "`+version+`").image.reference)`))
	page := filepath.Join(shop, "v"+version)
	if err := os.MkdirAll(page, 0o700); err != nil {
		t.Fatal(err)
	}
	tool(dir, "tar", "-czf", filepath.Join(page, "lunafold-"+version+".tgz"), "package")
	installer, err := os.ReadFile(filepath.Join(dir, "package", "assets", "deploy", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	w.files.put("/hazemdawahi/lunafold/v"+version+"/deploy/install.sh", installer)
	return release{version: version, image: registryHost + "/" + imageRepository + ":" + version + "@" + digest, pkg: filepath.Join(dir, "package")}
}

// index joins the image and a second one for the other processor under the version, with the annotations of image.yml, and gives the
// digest that the package names.
func (w *addWorld) index(t *testing.T, version, amd64 string) string {
	t.Helper()
	const manifestType, indexType = "application/vnd.oci.image.manifest.v1+json", "application/vnd.oci.image.index.v1+json"
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	base := "https://" + w.registry + "/v2/" + imageRepository
	ask := func(method, address, kind string, body []byte) ([]byte, http.Header) {
		t.Helper()
		req, err := http.NewRequest(method, address, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if kind != "" {
			req.Header.Set("Content-Type", kind)
		}
		req.Header.Set("Accept", manifestType)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		said, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode >= 300 {
			t.Fatalf("%s %s: %s %v\n%s", method, address, res.Status, err, said)
		}
		return said, res.Header
	}
	sum := func(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }
	read := func(b []byte) map[string]any {
		t.Helper()
		v := map[string]any{}
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	write := func(v any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	first, _ := ask("GET", base+"/manifests/"+amd64, "", nil)
	other := read(first)
	config := other["config"].(map[string]any)
	blob, _ := ask("GET", base+"/blobs/"+config["digest"].(string), "", nil)
	settings := read(blob)
	settings["architecture"] = "arm64"
	blob = write(settings)
	_, head := ask("POST", base+"/blobs/uploads/", "", nil)
	up, err := url.Parse(head.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	from, _ := url.Parse(base + "/blobs/uploads/")
	up = from.ResolveReference(up)
	query := up.Query()
	query.Set("digest", sum(blob))
	up.RawQuery = query.Encode()
	ask("PUT", up.String(), "application/octet-stream", blob)
	config["digest"], config["size"] = sum(blob), len(blob)
	second := write(other)
	ask("PUT", base+"/manifests/"+sum(second), manifestType, second)
	entry := func(b []byte, arch string) map[string]any {
		return map[string]any{"mediaType": manifestType, "digest": sum(b), "size": len(b), "platform": map[string]string{"architecture": arch, "os": "linux"}}
	}
	all := write(map[string]any{"schemaVersion": 2, "mediaType": indexType, "manifests": []any{entry(first, "amd64"), entry(second, "arm64")},
		"annotations": map[string]string{"org.opencontainers.image.source": "https://github.com/hazemdawahi/lunafold", "org.opencontainers.image.version": version}})
	ask("PUT", base+"/manifests/"+version, indexType, all)
	return sum(all)
}
