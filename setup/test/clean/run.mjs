#!/usr/bin/env node
// One command on a clean Linux computer, from its first line to a file that is in the hub: the packed npm package with this
// build's program, in containers that have Node and nothing of Lunafold. Cloudflare is a stand-in behind a real HTTPS port,
// and so is npm's registry for this one package. The hub is the real one under `wrangler dev`, and inside.ts plays the
// person, the agent and the phone. Each computer goes the whole way twice, and once with a cut in the middle,
// always as people get it: without sessions of our own.
//
//   node setup/test/clean/run.mjs [--release <dir>] [--only plain|server|plain-cut|...]
//
// --release: the folder with lunafold-<version>.tgz and the programs' archives (proof.yml, job "package"). One that has no
// package yet gets it from this tree, through a copy: the version of a test is written into nothing of yours. It needs
// Docker, npm's registry and, to build, the installed packages of setup, router and router/web (make setup, make web).
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, globSync, mkdirSync, mkdtempSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

const ROOT = resolve(import.meta.dirname, "../../..");
const VERSION = "0.0.0-clean.0";
const PREFIX = process.env.LUNAFOLD_TEST_PREFIX ?? "lunafold-";
const { values } = parseArgs({ options: { release: { type: "string" }, only: { type: "string", default: "" } } });

const scratch = mkdtempSync(join(tmpdir(), "lunafold-clean-"));
process.on("exit", () => rmSync(scratch, { recursive: true, force: true }));

function run(command, args, options = {}) {
  const { status, error, stdout, stderr } = spawnSync(command, args, { cwd: ROOT, encoding: "utf8", maxBuffer: 1 << 26, ...options });
  if (status === 0) return stdout;
  console.error(`${command} ${args.join(" ")}\n${error ?? `${stdout}\n${stderr}`.slice(-4000)}`);
  process.exit(1);
}

/** The package as release.yml makes it. Only the program for Docker's processor is real: the other archives hold this file. */
function build(release) {
  const tree = join(scratch, "tree");
  const files = run("git", ["ls-files", "-z", "--cached", "--others", "--exclude-standard", "app", "contracts", "deploy", "machine", "providers", "router", "setup", "README.md", "LICENSE"]);
  for (const file of files.split("\0")) if (file !== "" && existsSync(join(ROOT, file))) cpSync(join(ROOT, file), join(tree, file));
  for (const at of ["router", "router/web", "setup"]) symlinkSync(join(ROOT, at, "node_modules"), join(tree, at, "node_modules"));

  const arch = run("docker", ["version", "--format", "{{.Server.Arch}}"]).trim();
  const go = { ...process.env, CGO_ENABLED: "0", GOOS: "linux", GOARCH: arch };
  run("go", ["build", "-trimpath", "-ldflags", `-s -w -X main.version=${VERSION}`, "-o", join(scratch, "program/lunafold"), "./cmd/lunafold"], { cwd: join(ROOT, "app"), env: go });
  mkdirSync(release, { recursive: true });
  for (const target of ["darwin-arm64", "darwin-amd64", "linux-arm64", "linux-amd64"]) {
    const from = target === `linux-${arch}` ? ["-C", join(scratch, "program"), "lunafold"] : ["-C", import.meta.dirname, "run.mjs"];
    run("tar", ["--format=ustar", "-czf", join(release, `lunafold-${VERSION}-${target}.tar.gz`), ...from]);
  }

  // No setting of yours: npm and wrangler get a home of their own.
  const env = { PATH: process.env.PATH, HOME: scratch, WRANGLER_SEND_METRICS: "false" };
  const at = (dir) => ({ cwd: join(tree, dir), env });
  run("npm", ["run", "build"], at("router/web"));
  run("node_modules/.bin/wrangler", ["deploy", "--dry-run", "--outdir", "dist", "--define", `LUNAFOLD_ROUTER_VERSION:"${VERSION}"`], at("router"));
  run("npm", ["pkg", "set", `version=${VERSION}`], at("setup"));
  run("npm", ["run", "build"], at("setup"));
  run("npm", ["run", "package-assets"], at("setup"));
  run("node", ["scripts/write-release-digests.mjs", "--version", VERSION, "--dist", release, "--image-digest", `sha256:${"0".repeat(64)}`, "--out", "release-digests.json"], at("setup"));
  for (const file of ["README.md", "LICENSE"]) cpSync(join(tree, file), join(tree, "setup", file));
  run("npm", ["pack", "--pack-destination", release], at("setup"));
}

const release = resolve(values.release ?? join(scratch, "release"));
if (globSync(join(release, "lunafold-*.tgz")).length === 0) build(release);

const scenes = ["plain-whole", "plain-whole", "plain-cut", "server-whole", "server-whole", "server-cut"].filter((scene) => scene.startsWith(values.only));
const image = (computer) => `${PREFIX}clean-${computer}`;
for (const computer of new Set(scenes.map((scene) => scene.split("-")[0]))) {
  if (computer === "server") run("docker", ["build", "-q", "--target", "bare", "-t", image("bare"), "machine/test/serverbox"]);
  const bare = computer === "server" ? ["--build-arg", `BARE=${image("bare")}`] : [];
  run("docker", ["build", "-q", "--target", computer, "--build-context", `setup=${join(ROOT, "setup")}`, ...bare, "-t", image(computer), import.meta.dirname]);
}

let bad = scenes.length === 0;
for (const [i, scene] of scenes.entries()) {
  const [computer, how] = scene.split("-");
  const name = `${image(computer)}-${process.pid}-${i}`;
  // systemd wants a computer of its own; the other one gets a first program that clears up behind the ended ones.
  run("docker", ["run", "-d", "--rm", "--name", name, computer === "server" ? "--privileged" : "--init", "-v", `${ROOT}:/repo:ro`, "-v", `${release}:/release:ro`, image(computer)]);
  try {
    const node = ["node", "--experimental-transform-types", "--no-warnings", "/repo/setup/test/clean/inside.ts", computer, how];
    const { status } = spawnSync("docker", ["exec", name, ...node], { stdio: ["ignore", "inherit", "inherit"], timeout: 8 * 60_000 });
    console.log(`==== ${i + 1} of ${scenes.length}, ${scene}: ${status === 0 ? "good" : "FAILED"}\n`);
    bad ||= status !== 0;
  } finally {
    execFileSync("docker", ["rm", "-f", name], { stdio: "ignore" });
  }
}
process.exit(bad ? 1 : 0);
