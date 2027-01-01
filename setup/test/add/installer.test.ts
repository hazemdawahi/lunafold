// What this command sends, read by the real install.sh, and what that answers. The server is a stand-in: its PATH has the
// tools that install.sh needs and stand-ins for what asks the system, so nothing reaches the sudo, the Docker or the
// network of this computer.
import { spawnSync } from "node:child_process";
import { accessSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, it } from "vitest";
import { filesScript, type Install, installCommand, installScript, lookReader, lookScript, reportReader } from "../../src/add/facts.ts";
import { CODE, HUB, IMAGE } from "./world.ts";

const INSTALLER = readFileSync(new URL("../../../deploy/install.sh", import.meta.url), "utf8");
const TOOLS = "cat chmod cp cut date env grep head ln ls mkdir mv ps rm rmdir sed sh sleep tr true".split(" ");
/** Ubuntu 24.04 without Docker, whose user may use sudo. */
const STAND_INS = {
  uname: "case $1 in -m) echo x86_64 ;; -n) echo build-box.example.com ;; *) echo Linux ;; esac",
  id: "case $1 in -u) echo 1000 ;; *) echo sam ;; esac",
  sudo: '[ "$*" = "-n true" ]',
  nproc: "echo 4",
  getconf: "echo 64",
  df: "echo 'Filesystem 1024-blocks Used Available Capacity Mounted on'\necho '/dev/sda1 101583780 27000000 74583780 27% /'",
  curl: "for url; do :; done\ncase $url in */v2/) s=401 ;; *) s=200 ;; esac\nprintf 'HTTP/2 %s\\r\\ndate: %s\\r\\n\\r\\nHTTP/ %s\\n' $s \"$(date -u '+%a, %d %b %Y %H:%M:%S GMT')\" $s",
  "apt-get": "exit 1",
  dpkg: "exit 1",
};
let root: string;
const home = (...path: string[]) => join(root, "home", ".lunafold", ...path);

beforeEach(() => {
  root = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-add-")));
  for (const folder of ["bin", "home", "slash/etc", "slash/proc"]) mkdirSync(join(root, folder), { recursive: true });
  for (const [name, body] of Object.entries(STAND_INS)) writeFileSync(join(root, "bin", name), `#!/bin/sh\n${body}\n`, { mode: 0o755 });
  for (const name of TOOLS) {
    const there = ["/bin", "/usr/bin"].map((folder) => join(folder, name)).find((path) => {
      try {
        return accessSync(path) === undefined;
      } catch {
        return false;
      }
    });
    symlinkSync(there ?? name, join(root, "bin", name));
  }
  writeFileSync(join(root, "slash/etc/os-release"), 'NAME="Ubuntu"\nVERSION_ID="24.04"\nID=ubuntu\n');
  writeFileSync(join(root, "slash/proc/meminfo"), "MemTotal:        8127492 kB\n");
});
afterEach(() => rmSync(root, { recursive: true, force: true }));

/** Runs a command as an ssh server does. */
function server(command: string, input = ""): { status: number | null; stdout: string; stderr: string } {
  const env = { PATH: join(root, "bin"), HOME: join(root, "home"), LUNAFOLD_TEST_ROOT: join(root, "slash"), LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_AWAKE: "all" };
  return spawnSync("/bin/sh", ["-c", command], { input, env, cwd: root, encoding: "utf8", timeout: 30_000 });
}
const install: Install = { script: INSTALLER, image: IMAGE, settings: [`LUNAFOLD_ROUTER_URL=${HUB}`, `LUNAFOLD_ENROLL_CODE=${CODE}`], docker: false, atHome: false };
function reported(text: string) {
  const steps: string[] = [];
  const nothing = () => undefined;
  const reader = reportReader({ step: (name) => steps.push(name), program: nothing, password: nothing, signIn: () => false, screen: nothing }, []);
  reader.read(text);
  return { steps, end: reader.said.end };
}

it("looks at a server", () => {
  const { status, stdout, stderr } = server("sh -s", lookScript(INSTALLER, HUB, IMAGE));
  const reader = lookReader();
  expect(reader.read(stdout), stderr).toBe(true);
  expect(reader.look()).toMatchObject({
    ...{ os: "linux", arch: "amd64", system: "Ubuntu 24.04", family: "apt", hostname: "build-box", cpus: "4", memory_mb: "7937" },
    ...{ root: "sudo", docker: "missing", hub: "yes", registry: "yes", files: "no", busy: "no", outcome: "docker_missing" },
  });
  expect(status).toBe(0);
  expect(readdirSync(join(root, "home"))).toEqual([]);
});

it("hands over the settings, and hears why nothing was installed", () => {
  const { status, stdout, stderr } = server("sh -s", installScript(install));
  expect(reported(stdout), stderr).toEqual({ steps: ["look"], end: "docker_missing" });
  expect(status).toBe(1);
  expect(readdirSync(join(root, "home"))).toEqual([]);
});

it("takes the word that this computer is on its network, on both ways", () => {
  const near = { ...install, atHome: true };
  expect(reported(server("sh -s", installScript(near)).stdout)).toEqual({ steps: ["look"], end: "docker_missing" });
  expect(server("sh -s", filesScript(near)).status).toBe(0);
  expect(installCommand(near)).toContain("--report --at-home; }");
  expect(reported(server(installCommand(near)).stdout)).toEqual({ steps: ["look"], end: "docker_missing" });
});

it("does the same with files, for a server whose sudo asks", () => {
  expect(server("sh -s", filesScript(install))).toMatchObject({ status: 0, stdout: "", stderr: "" });
  expect(readdirSync(home()).sort()).toEqual(["install.env", "install.sh"]);
  expect(readFileSync(home("install.sh"), "utf8")).toBe(INSTALLER);
  expect(["install.env", "install.sh"].map((name) => statSync(home(name)).mode & 0o777)).toEqual([0o600, 0o600]);
  const { stdout, stderr } = server(installCommand(install));
  expect(reported(stdout), stderr).toEqual({ steps: ["look"], end: "docker_missing" });
  expect(readdirSync(home())).toEqual(["install.sh"]);
});

it("does nothing at all with a stream that was cut off", () => {
  const whole = installScript(install);
  const last = whole.trimEnd().lastIndexOf("\n");
  for (const size of [100, last, last + 1, last + 20, whole.trimEnd().length - 1]) {
    expect(server("sh -s", whole.slice(0, size)).stdout, `${size} of ${whole.length}`).toBe("");
  }
  expect(readdirSync(join(root, "home"))).toEqual([]);
});
