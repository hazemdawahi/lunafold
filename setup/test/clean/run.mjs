#!/usr/bin/env node
// One command on a clean Linux computer, from its first line to a file that is in the hub: the packed npm package with this
// build's program, in containers that have Node and nothing of Lunafold. Cloudflare is a stand-in behind a real HTTPS port,
// and so is npm's registry for this one package. The hub is the real one under `wrangler dev`, and inside.ts plays the
// person, the agent and the phone. Each computer goes the whole way twice, and once with a cut in the middle,
// always as people get it: without sessions of our own. A computer also does it over a slow line that is cut once, goes from
// an earlier release to this one, and takes Lunafold off, on again and off: each file of the person stays as it was. And a
// second computer joins with the recovery code after the first is gone, and brings the hub to this release.
//
//   node setup/test/clean/run.mjs [--release <dir>] [--before <dir>] [--only plain|server|plain-cut|...]
//   node setup/test/clean/run.mjs --here [--release <dir>]
//
// --here: the first computer is this Mac itself, once: the whole way, a crash and a stop of the program in the background, a second
// run, off, on again and off (inside.ts says what is played). It changes the whole machine, so it runs on GitHub's alone, and never
// on yours. A Windows PC does the same with tools/windows/tests.ps1 `first`.
// --release: the folder with lunafold-<version>.tgz and the programs' archives (tools/release/build.mjs, or proof.yml, job
// "package"). One that has no package yet gets it from this tree, through a copy: the version of a test is written into
// nothing of yours. --before: the folder of the earlier release; without it, it is this one under an older version. It needs
// Docker, npm's registry and, to build, the installed packages of setup, router and router/web (make setup, make web).
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { globSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { parseArgs } from "node:util";
import { build } from "../../../tools/release/build.mjs";

const ROOT = resolve(import.meta.dirname, "../../..");
const VERSION = "0.0.0-clean.0";
const PREFIX = process.env.LUNAFOLD_TEST_PREFIX ?? "lunafold-";
const { values } = parseArgs({ options: { release: { type: "string" }, before: { type: "string" }, only: { type: "string", default: "" }, here: { type: "boolean", default: false } } });
if (values.here && (process.env.GITHUB_ACTIONS !== "true" || process.platform !== "darwin")) {
  console.error("--here changes the whole computer: it runs on a Mac of GitHub's only.");
  process.exit(1);
}

const scratch = mkdtempSync(join(tmpdir(), "lunafold-clean-"));
process.on("exit", () => rmSync(scratch, { recursive: true, force: true }));

function run(command, args, options = {}) {
  const { status, error, stdout, stderr } = spawnSync(command, args, { cwd: ROOT, encoding: "utf8", maxBuffer: 1 << 26, ...options });
  if (status === 0) return stdout;
  console.error(`${command} ${args.join(" ")}\n${error ?? `${stdout}\n${stderr}`.slice(-4000)}`);
  process.exit(1);
}

const packageOf = (dir) => globSync(join(dir, "lunafold-*.tgz"))[0];

/** The same release under an older version of the same length, in the package, the hub and the program for Docker. */
function older(release, arch, out) {
  const tgz = packageOf(release);
  const version = basename(tgz, ".tgz").replace("lunafold-", "");
  const before = version.includes("-") ? version.replace(/[a-z]/gi, "a") : version.replace(/\d/g, "0");
  const named = (file) => writeFileSync(file, Buffer.from(readFileSync(file, "latin1").replaceAll(version, before), "latin1"));
  const box = join(scratch, "older");
  mkdirSync(box);
  mkdirSync(out);
  run("tar", ["-xzf", tgz, "-C", box]);
  run("tar", ["-xzf", join(release, `lunafold-${version}-linux-${arch}.tar.gz`), "-C", box]);
  for (const file of ["lunafold", "package/package.json", "package/assets/router/worker.js", "package/release-digests.json"]) named(join(box, file));
  const archive = `lunafold-${before}-linux-${arch}.tar.gz`;
  run("tar", ["--format=ustar", "-czf", join(out, archive), "-C", box, "lunafold"]);
  const digests = join(box, "package/release-digests.json");
  const doc = JSON.parse(readFileSync(digests, "utf8"));
  doc.archives[archive] = createHash("sha256").update(readFileSync(join(out, archive))).digest("hex");
  writeFileSync(digests, JSON.stringify(doc));
  run("tar", ["-czf", join(out, `lunafold-${before}.tgz`), "-C", box, "package"]);
  return out;
}

const release = resolve(values.release ?? join(scratch, "release"));
const arch = values.here ? { x64: "amd64" }[process.arch] ?? process.arch : run("docker", ["version", "--format", "{{.Server.Arch}}"]).trim();
if (packageOf(release) === undefined) build({ version: VERSION, out: release, only: `${values.here ? "darwin" : "linux"}-${arch}`, installed: true });
if (values.here) {
  // Root is the world around the person, as in a container. sudo hands no variables on.
  const node = [process.execPath, "--experimental-transform-types", "--no-warnings", join(import.meta.dirname, "inside.ts"), "mac", "first", release];
  const { status } = spawnSync("sudo", ["/usr/bin/env", `PATH=${process.env.PATH}`, "GITHUB_ACTIONS=true", ...node], { stdio: ["ignore", "inherit", "inherit"] });
  process.exit(status ?? 1);
}

const scenes = ["plain-whole", "plain-whole", "plain-cut", "plain-slow", "plain-update", "plain-leave", "plain-second", "server-whole", "server-whole", "server-cut"].filter((scene) => scene.startsWith(values.only));
const image = (computer) => `${PREFIX}clean-${computer}`;
for (const computer of new Set(scenes.map((scene) => scene.split("-")[0]))) {
  if (computer === "server") run("docker", ["build", "-q", "--target", "bare", "-t", image("bare"), "machine/test/serverbox"]);
  const bare = computer === "server" ? ["--build-arg", `BARE=${image("bare")}`] : [];
  run("docker", ["build", "-q", "--target", computer, "--build-context", `setup=${join(ROOT, "setup")}`, ...bare, "-t", image(computer), import.meta.dirname]);
}

const before = scenes.some((scene) => /update|second/.test(scene)) ? resolve(values.before ?? older(release, arch, join(scratch, "before"))) : release;

let bad = scenes.length === 0;
for (const [i, scene] of scenes.entries()) {
  const [computer, how] = scene.split("-");
  const name = `${image(computer)}-${process.pid}-${i}`;
  // systemd wants a computer of its own; the other one gets a first program that clears up behind the ended ones.
  run("docker", ["run", "-d", "--rm", "--name", name, computer === "server" ? "--privileged" : "--init", "-v", `${ROOT}:/repo:ro`, "-v", `${release}:/release:ro`, "-v", `${before}:/before:ro`, image(computer)]);
  try {
    const node = ["node", "--experimental-transform-types", "--no-warnings", "/repo/setup/test/clean/inside.ts", computer, how];
    // docker ends with 0 when it is stopped at the time limit.
    const { status, error } = spawnSync("docker", ["exec", name, ...node], { stdio: ["ignore", "inherit", "inherit"], timeout: (how === "slow" ? 15 : 8) * 60_000 });
    const good = status === 0 && error === undefined;
    console.log(`==== ${i + 1} of ${scenes.length}, ${scene}: ${good ? "good" : "FAILED"}\n`);
    bad ||= !good;
  } finally {
    execFileSync("docker", ["rm", "-f", name], { stdio: "ignore" });
  }
}
process.exit(bad ? 1 : 0);
