package imagetest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Values from contracts/config.md §9.
const (
	runnerHealthInterval  = 10 * time.Second // runnerHealthIntervalMs
	machineStartTimeout   = 90 * time.Second // machineStartTimeoutMs
	claudeAgentAcpVersion = "0.118.1"        // claudeAgentAcpVersion
)

// machineDir is machine/, read for the pinned versions the image must carry.
var machineDir = filepath.Join("..", "..")

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func pinnedNpm(t *testing.T, dir, pkg string) string {
	t.Helper()
	var p struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	readJSON(t, filepath.Join(machineDir, dir, "package.json"), &p)
	v := p.Dependencies[pkg]
	if v == "" {
		t.Fatalf("%s/package.json does not pin %s", dir, pkg)
	}
	return v
}

// pins reads name==version lines of a requirements file, names normalized as pip does.
func pins(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]string{}
	line := regexp.MustCompile(`^([A-Za-z0-9._-]+)==([^\s;\\]+)`)
	s := bufio.NewScanner(f)
	for s.Scan() {
		if m := line.FindStringSubmatch(strings.TrimSpace(s.Text())); m != nil {
			out[normalize(m[1])] = m[2]
		}
	}
	return out
}

func normalize(name string) string {
	return regexp.MustCompile(`[-_.]+`).ReplaceAllString(strings.ToLower(name), "-")
}

func TestImageConfig(t *testing.T) {
	img := testImage(t)
	var cfg struct {
		User        string
		Entrypoint  []string
		Cmd         []string
		WorkingDir  string
		Env         []string
		Labels      map[string]string
		Healthcheck *struct {
			Test        []string
			Interval    time.Duration
			StartPeriod time.Duration
		}
	}
	if err := json.Unmarshal([]byte(mustDocker(t, "image", "inspect", "--format", "{{json .Config}}", img)), &cfg); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/usr/bin/tini", "-s", "-g", "--", "lunafold", "runner"}; !reflect.DeepEqual(cfg.Entrypoint, want) {
		t.Errorf("entrypoint %q, want %q (machine.md §1.5)", cfg.Entrypoint, want)
	}
	if len(cfg.Cmd) != 0 {
		t.Errorf("CMD %q, want none", cfg.Cmd)
	}
	if cfg.User != "" && cfg.User != "root" && cfg.User != "0" {
		t.Errorf("user %q, want root (the runner starts as root)", cfg.User)
	}
	if cfg.WorkingDir != "/home/luna" {
		t.Errorf("workdir %q, want /home/luna", cfg.WorkingDir)
	}
	var path string
	for _, kv := range cfg.Env {
		if strings.HasPrefix(kv, "PATH=") {
			path = strings.TrimPrefix(kv, "PATH=")
		}
	}
	if !strings.HasPrefix(path, "/opt/lunafold/venv/bin:") {
		t.Errorf("PATH %q must start with the venv (machine.md §1.1)", path)
	}
	labels := map[string]string{
		"org.opencontainers.image.source":   "https://github.com/hazemdawahi/lunafold",
		"dev.lunafold.claude-code-version":  pinnedNpm(t, "claude-code", "@anthropic-ai/claude-code"),
		"dev.lunafold.acp-adapter-version":  pinnedNpm(t, "acp", "@agentclientprotocol/claude-agent-acp"),
		"dev.lunafold.npm-globals":          "docx@" + pinnedNpm(t, "npm-globals", "docx") + " pptxgenjs@" + pinnedNpm(t, "npm-globals", "pptxgenjs"),
		"org.opencontainers.image.version":  cfg.Labels["org.opencontainers.image.version"],
		"org.opencontainers.image.revision": cfg.Labels["org.opencontainers.image.revision"],
	}
	for k, want := range labels {
		if got := cfg.Labels[k]; got == "" || got != want {
			t.Errorf("label %s = %q, want %q", k, got, want)
		}
	}
	if got := cfg.Labels["dev.lunafold.acp-adapter-version"]; got != claudeAgentAcpVersion {
		t.Errorf("ACP adapter %s, config.md §9 claudeAgentAcpVersion is %s", got, claudeAgentAcpVersion)
	}
	hc := cfg.Healthcheck
	if hc == nil || !reflect.DeepEqual(hc.Test, []string{"CMD", "lunafold", "runner", "health"}) {
		t.Fatalf("HEALTHCHECK %+v, want CMD lunafold runner health (machine.md §1.8)", hc)
	}
	if hc.Interval != runnerHealthInterval || hc.StartPeriod != machineStartTimeout {
		t.Errorf("HEALTHCHECK interval %s start period %s, want %s and %s", hc.Interval, hc.StartPeriod, runnerHealthInterval, machineStartTimeout)
	}
}

func TestToolsForAgents(t *testing.T) {
	script := `
cd /tmp
echo "claude: $(command -v claude || echo none)"
echo "python: $(command -v python)"
python - <<'EOF'
import importlib.metadata as md, json
import openpyxl, pandas, markitdown, pypdf, pdfplumber, reportlab, pypdfium2, pptx, PIL, defusedxml, lxml, xlsxwriter, docx
print("freeze: " + json.dumps(dict((d.metadata["Name"], d.version) for d in md.distributions())))
EOF
echo "soffice: $(soffice --version)"
echo "pandoc: $(pandoc --version | head -1)"
echo "pdftotext: $(pdftotext -v 2>&1 | head -1)"
echo "qpdf: $(qpdf --version | head -1)"
echo "rg: $(rg --version | head -1)"
echo "jq: $(jq --version)"
echo "git: $(git --version)"
echo "zip: $(zip -v | sed -n 2p)"
echo "unzip: $(unzip -v | head -1)"
echo "ssh: $(ssh -V 2>&1)"
echo "curl: $(curl --version | head -1)"
echo "ps: $(ps --version)"
echo "less: $(less --version | head -1)"
echo "tini: $(tini --version)"
echo "node: $(node -e '
require("docx"); require("pptxgenjs");
const v = (p) => JSON.parse(require("fs").readFileSync(require("path").join("/usr/local/lib/node", p, "package.json"))).version;
process.stdout.write(v("docx") + " " + v("pptxgenjs"))')"
echo "cards: $(grep -m1 -o 'AMD Radeon RX 7900 XTX' /usr/share/libdrm/amdgpu.ids), $(grep -m1 -o '\[Arc A770\]' /usr/share/misc/pci.ids)"
echo "settings: $(jq -c . /etc/claude-code/managed-settings.json)"
`
	out, err := sh(t, "luna", script)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, ": "); ok {
			got[k] = v
		}
	}
	// Claude Code is not in the image: the runner installs it at the first start (TestFirstStartInstallsAgentSoftware).
	expect := map[string]string{
		"claude": "none",
		"python": "/opt/lunafold/venv/bin/python",
		"node":   pinnedNpm(t, "npm-globals", "docx") + " " + pinnedNpm(t, "npm-globals", "pptxgenjs"),
		"cards":  "AMD Radeon RX 7900 XTX, [Arc A770]", // the names of graphics cards (stream.md §7.6)
	}
	for k, want := range expect {
		if got[k] != want {
			t.Errorf("%s: %q, want %q", k, got[k], want)
		}
	}
	for k, want := range map[string]string{"soffice": "LibreOffice", "pandoc": "pandoc", "pdftotext": "pdftotext", "qpdf": "qpdf",
		"rg": "ripgrep", "jq": "jq-", "git": "git version", "zip": "Zip", "unzip": "UnZip", "ssh": "OpenSSH", "curl": "curl",
		"ps": "procps", "less": "less", "tini": "tini version"} {
		if !strings.Contains(got[k], want) {
			t.Errorf("%s: %q does not mention %q", k, got[k], want)
		}
	}
	// What guards Claude's login on the machine is in here too (D-358): no connectors, no other host than Anthropic's
	// for its requests, and no tool or shell redirect that reads or replaces the login file.
	var settings map[string]any
	wantSettings := map[string]any{"cleanupPeriodDays": float64(3650), "disableClaudeAiConnectors": true, "allowedProviders": []any{"anthropic"},
		"permissions": map[string]any{"deny": []any{"Read(~/.claude/.credentials.json)", "Edit(~/.claude/.credentials.json)", "Read(//proc/**/environ)"}}}
	if err := json.Unmarshal([]byte(got["settings"]), &settings); err != nil || !reflect.DeepEqual(settings, wantSettings) {
		t.Errorf("managed settings %q, want %v (machine.md §1.1)", got["settings"], wantSettings)
	}
	var installed map[string]string
	if err := json.Unmarshal([]byte(got["freeze"]), &installed); err != nil {
		t.Fatalf("freeze: %v", err)
	}
	have := map[string]string{}
	for name, v := range installed {
		have[normalize(name)] = v
	}
	locked := pins(t, filepath.Join(machineDir, "requirements.txt"))
	for name, v := range pins(t, filepath.Join(machineDir, "requirements.in")) {
		if locked[name] != v {
			t.Errorf("requirements.txt pins %s %q, requirements.in %q", name, locked[name], v)
		}
	}
	for name, v := range locked {
		if have[name] != v {
			t.Errorf("venv has %s %q, requirements.txt pins %q", name, have[name], v)
		}
	}
	for name := range have {
		if _, ok := locked[name]; !ok && name != "pip" {
			t.Errorf("venv has %s, which requirements.txt does not lock", name)
		}
	}
}

func TestUsersAndPaths(t *testing.T) {
	out, err := sh(t, "root", `
echo "id: $(id -u)"
echo "luna: $(getent passwd luna)"
echo "group: $(getent group luna)"
getent passwd node >/dev/null && echo "node: present" || echo "node: absent"
echo "keys of Debian: $(find /etc/ssl -name '*snakeoil*' | wc -l)"
stat -c 'stat: %n %U %G %a' /home/luna /work /Users /private/tmp /data /data/state /data/logs /data/cache /data/claude \
  /data/acp /data/npm-global /data/tools /data/services /opt/lunafold /opt/lunafold/venv /opt/lunafold/empty.npmrc /opt/lunafold/claude-code \
  /opt/lunafold/claude-code/package-lock.json /opt/lunafold/acp /opt/lunafold/acp/package-lock.json \
  /opt/lunafold/gemini /opt/lunafold/gemini/package.json /opt/lunafold/gemini/package-lock.json /etc/claude-code \
  /etc/claude-code/managed-settings.json /etc/claude-code/CLAUDE.md /etc/gitconfig /etc/lunafold /etc/lunafold/gitignore /usr/local/bin/lunafold /opt/lunafold/host /opt/lunafold/host/*
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := []string{
		"id: 0",
		"luna: luna:x:1000:1000::/home/luna:/bin/bash",
		"group: luna:x:1000:",
		"node: absent",
		"keys of Debian: 0",
		"stat: /home/luna luna luna 700",
		"stat: /work root root 755",
		"stat: /Users root root 755",
		"stat: /private/tmp root root 1777",
		"stat: /data root root 755",
		"stat: /data/state root root 700",
		"stat: /data/logs root root 700",
		"stat: /data/cache root root 700",
		"stat: /data/claude root root 755",
		"stat: /data/acp root root 755",
		"stat: /data/npm-global luna luna 755",
		"stat: /data/tools luna luna 755",
		"stat: /data/services luna luna 700",
		"stat: /opt/lunafold root root 755",
		"stat: /opt/lunafold/venv root root 755",
		"stat: /opt/lunafold/empty.npmrc root root 444",
		"stat: /opt/lunafold/claude-code root root 755",
		"stat: /opt/lunafold/claude-code/package-lock.json root root 644",
		"stat: /opt/lunafold/acp root root 755",
		"stat: /opt/lunafold/acp/package-lock.json root root 644",
		"stat: /opt/lunafold/gemini root root 755",
		"stat: /opt/lunafold/gemini/package.json root root 644",
		"stat: /opt/lunafold/gemini/package-lock.json root root 644",
		"stat: /etc/claude-code root root 755",
		"stat: /etc/claude-code/managed-settings.json root root 644",
		"stat: /etc/claude-code/CLAUDE.md root root 644",
		"stat: /etc/gitconfig root root 644",
		"stat: /etc/lunafold root root 755",
		"stat: /etc/lunafold/gitignore root root 644",
		"stat: /usr/local/bin/lunafold root root 755",
		// What install.sh runs as root on the server itself (machine.md §6.9).
		"stat: /opt/lunafold/host root root 755",
		"stat: /opt/lunafold/host/10-power.sh root root 644",
		"stat: /opt/lunafold/host/20-gpu.sh root root 644",
		"stat: /opt/lunafold/host/30-admin.sh root root 644",
		"stat: /opt/lunafold/host/40-codex.sh root root 644",
		"stat: /opt/lunafold/host/gpu-check.py root root 644",
		"stat: /opt/lunafold/host/gpu-unit.sh root root 644",
		"stat: /opt/lunafold/host/gpu.sh root root 644",
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// gitScript is a project whose .gitignore forgot the environment files, and what git does with them in the present folder.
const gitScript = `
set -e
git init -q shop
cd shop
git config user.name luna
git config user.email luna@example.com
echo node_modules > .gitignore
mkdir -p api .claude .env.d venv/.env
touch .env .env.local .dev.vars api/.env .lunafold-tmp-1 .claude/settings.local.json
touch .env.example .env.Sample api/.env.template .env.d/readme venv/.env/python .claude/settings.json index.js
echo "status:" $(git status --porcelain -uall | cut -c4- | LC_ALL=C sort)
git add -A
echo "added:" $(git diff --cached --name-only | LC_ALL=C sort)
git commit -qm first
echo change > index.js
git stash -qu
echo "kept:" $(find . -name .git -prune -o -type f -name '.env*' -print -o -name .dev.vars -print | LC_ALL=C sort)
git add -f .env.local
git commit -qm forced
echo A=1 > .env.local
echo "tracked:" $(git status --porcelain)
echo '!.env' >> .gitignore
echo "allowed:" $(git status --porcelain -uall | grep -c '?? .*\.env$')
`

var gitWant = []string{
	"status: .claude/settings.json .env.Sample .env.d/readme .env.example .gitignore api/.env.template index.js venv/.env/python",
	"added: .claude/settings.json .env.Sample .env.d/readme .env.example .gitignore api/.env.template index.js venv/.env/python",
	"kept: ./.dev.vars ./.env ./.env.Sample ./.env.example ./.env.local ./api/.env ./api/.env.template",
	"tracked: M .env.local",
	"allowed: 2",
}

// values.md §6.8: git leaves a project's environment files alone, whatever its .gitignore says, and takes the examples.
// First with this computer's git and the two files of the image, then in the image.
func TestGitLeavesTheEnvironmentFiles(t *testing.T) {
	check := func(t *testing.T, out string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if lines := strings.Split(strings.TrimSpace(out), "\n"); !reflect.DeepEqual(lines, gitWant) {
			t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(gitWant, "\n"))
		}
	}
	t.Run("with the files", func(t *testing.T) {
		dir := t.TempDir()
		conf, err := os.ReadFile("../../gitconfig")
		if err != nil {
			t.Fatal(err)
		}
		list, err := filepath.Abs("../../gitignore")
		if err != nil {
			t.Fatal(err)
		}
		system := filepath.Join(dir, "gitconfig")
		if err := os.WriteFile(system, []byte(strings.Replace(string(conf), "/etc/lunafold/gitignore", list, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", gitScript)
		cmd.Dir, cmd.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_SYSTEM=" + system}
		out, err := cmd.CombinedOutput()
		check(t, string(out), err)
	})
	t.Run("in the image", func(t *testing.T) {
		out, err := sh(t, "luna", "cd /home/luna\n"+gitScript)
		check(t, out, err)
	})
}

// agents.md §5: git on a server commits as the owner, whose name the runner writes into /run/lunafold/gitconfig, and a
// repository's own author wins. Without that file git works as before.
func TestGitAuthor(t *testing.T) {
	out, err := sh(t, "root", `
as_luna() { setpriv --reuid=luna --regid=luna --clear-groups env HOME=/home/luna "$@"; }
cd /home/luna
as_luna git init -q shop
as_luna git -C shop commit -q --allow-empty -m none 2>/dev/null && echo "without the file: a commit" || echo "without the file: no commit"
install -d -m 0755 /run/lunafold
printf '[user]\n\tname = "Ada \\"Countess\\" Lovelace"\n\temail = ada@example.com\n' > /run/lunafold/gitconfig
as_luna git -C shop commit -q --allow-empty -m first
as_luna git -C shop config user.name Somebody
as_luna git -C shop commit -q --allow-empty -m second
as_luna git -C shop log --format='%an <%ae>'
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := "without the file: no commit\nSomebody <ada@example.com>\nAda \"Countess\" Lovelace <ada@example.com>\n"; out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
}

// What a project gets from the image (machine.md §1.1, environment.md §4 to §7): a compiler with the headers of Postgres'
// client, uv, and the programs of Postgres and Redis. No database is there or starts, and the note for Claude is short.
func TestToolsForProjects(t *testing.T) {
	out, err := sh(t, "luna", `
cd "$(mktemp -d)"
printf '#include <libpq-fe.h>\nint main(void) { return PQlibVersion() < 170000; }\n' > a.c
cc $(pkg-config --cflags libpq) a.c $(pkg-config --libs libpq) -o a && ./a && echo "compiler: ok"
printf '#include <string>\nint main() { return std::string("a").size() != 1; }\n' > b.cc
c++ b.cc -o b && ./b && make --version > /dev/null && echo "c++: ok"
echo "uv: $(uv --version | cut -d' ' -f2)"
bin=/usr/lib/postgresql/17/bin
$bin/initdb -D db -A trust > /dev/null
$bin/pg_ctl -D db -w -o "-c listen_addresses= -k $PWD" start > /dev/null
psql -h "$PWD" -Atc "create extension vector; select '[1,2]'::vector <-> '[1,3]'" postgres | tail -1 | sed 's/^/vector: /'
$bin/pg_ctl -D db -m fast stop > /dev/null
echo "redis: $(redis-server --version | grep -o 'v=[0-9]*')"
echo "databases of Debian: $(ls -A /etc/postgresql /var/lib/postgresql /var/lib/redis 2>/dev/null | grep -v '^/\|^$' | wc -l)"
echo "note: $(wc -l < /etc/claude-code/CLAUDE.md)"
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := []string{"compiler: ok", "c++: ok", "uv: " + pins(t, filepath.Join(machineDir, "requirements.in"))["uv"], "vector: 1", "redis: v=8", "databases of Debian: 0"}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	n := len(lines) - 1
	if !reflect.DeepEqual(lines[:n], want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines[:n], "\n"), strings.Join(want, "\n"))
	}
	var note int
	if _, err := fmt.Sscanf(lines[n], "note: %d", &note); err != nil || note == 0 || note > 25 {
		t.Errorf("the note for Claude: %q, want 1 to 25 lines (environment.md §10.6)", lines[n])
	}
}

// The runner makes space roots (rewrite: /work/<davName>; mirror: under /Users) for luna in root-owned parents, so an
// agent can write in a space root but cannot rename it or put a symlink in its place (sec-device F1).
func TestSpaceRootsCannotBeSwapped(t *testing.T) {
	out, err := sh(t, "root", `
install -d -o luna -g luna -m 0755 /work/space /Users/alice
as_luna() { setpriv --reuid=luna --regid=luna --clear-groups -- "$@" 2>/dev/null; }
as_luna touch /work/space/file && echo "write in /work/space: ok" || echo "write in /work/space: denied"
as_luna mv /work/space /work/moved && echo "rename /work/space: ok" || echo "rename /work/space: denied"
as_luna ln -s /data/state /work/link && echo "symlink in /work: ok" || echo "symlink in /work: denied"
as_luna mv /Users/alice /Users/moved && echo "rename /Users/alice: ok" || echo "rename /Users/alice: denied"
as_luna ln -s /data/state /Users/bob && echo "symlink in /Users: ok" || echo "symlink in /Users: denied"
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := []string{
		"write in /work/space: ok",
		"rename /work/space: denied",
		"symlink in /work: denied",
		"rename /Users/alice: denied",
		"symlink in /Users: denied",
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); !reflect.DeepEqual(lines, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// `lunafold version` in the image prints the image's version (machine.md §1.1): the binary is built with
// -X main.version=<version> and the label from the same LUNAFOLD_VERSION.
func TestBinaryVersionIsTheImageVersion(t *testing.T) {
	img := testImage(t)
	label := strings.TrimSpace(mustDocker(t, "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.version"}}`, img))
	out := mustDocker(t, "run", "--rm", "--name", containerName(t), "--platform", platform(t), "--entrypoint", "lunafold", img, "version")
	if got, want := strings.TrimSpace(out), "lunafold "+label; label == "" || got != want {
		t.Errorf("lunafold version printed %q, want %q (the image's version label)", got, want)
	}
}

// The runner's tool setup installs the laptop's npm globals as luna with this environment (less the proxy and CA
// variables: no network here) and these flags (agents.md §5; app/internal/agents/claude/tooling.go): the image's npm puts them into /data/npm-global, whose bin
// directory ends the agents' PATH, and ignores the npm config files luna controls (~/.npmrc, and the prefix's own
// etc/npmrc, npm's default global config). Both hostile files say bin-links=false; the control install without the
// pinned config files shows they would apply. A local tarball, no network.
func TestAgentNpmGlobals(t *testing.T) {
	img := testImage(t)
	script := `
cd /tmp
mkdir -p pkg/bin
printf '{"name":"lf-image-tool","version":"1.0.0","bin":{"lf-image-tool":"bin/tool.js"}}\n' > pkg/package.json
printf '#!/usr/bin/env node\nconsole.log("lf-image-tool ran")\n' > pkg/bin/tool.js
npm pack ./pkg --pack-destination /tmp --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc > /dev/null 2>&1
mkdir -p /data/npm-global/etc
printf 'bin-links=false\n' | tee /home/luna/.npmrc > /data/npm-global/etc/npmrc
agent_path="$PATH:/data/npm-global/bin"
install() {
  env -i PATH="$agent_path" HOME=/home/luna npm_config_prefix="$1" npm_config_cache=/home/luna/.npm \
    npm install -g --ignore-scripts --offline --registry=https://registry.npmjs.org/ --no-update-notifier "${@:2}" /tmp/lf-image-tool-1.0.0.tgz > /dev/null 2>&1
}
install /data/npm-global --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc
echo "bin: $(readlink -f /data/npm-global/bin/lf-image-tool || echo missing)"
echo "run: $(cd /home/luna && env -i PATH="$agent_path" HOME=/home/luna lf-image-tool)"
install /tmp/control
echo "control bin: $(readlink -f /tmp/control/bin/lf-image-tool || echo missing)"
`
	out, err := docker("run", "--rm", "--name", containerName(t), "--platform", platform(t), "--network", "none", "--user", "luna",
		"--entrypoint", "/bin/bash", img, "-o", "pipefail", "-c", script)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := []string{
		"bin: /data/npm-global/lib/node_modules/lf-image-tool/bin/tool.js",
		"run: lf-image-tool ran",
		"control bin: missing",
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); !reflect.DeepEqual(lines, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}
