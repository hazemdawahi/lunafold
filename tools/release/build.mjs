#!/usr/bin/env node
// A whole release on this Mac, from a clean copy of the repository, with the steps of .github/workflows/release.yml. It uploads,
// tags and publishes nothing (docs/RELEASING.md, "A release on your own Mac").
//
//   node tools/release/build.mjs --version <version> --out <new folder> [--windows <folder>] [--image]
//
// The folder gets the archives, SHA256SUMS, release-digests.json and lunafold-<version>.tgz, and check.mjs looks at all of it.
// The programs for Windows come unsigned into unsigned-windows/<arch>/, outside every archive. --windows takes the signed ones
// back, as amd64/ and arm64/ with lunafold.exe and lunafoldw.exe in each: only then is there an archive for Windows (D-864).
// --image also builds the server image for Docker's processor, as lunafold-machine:<version>. Only an image in a registry has a
// digest, so the package names none and `npx lunafold add` does not work from this folder.
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, existsSync, globSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { parseArgs } from "node:util";

const ROOT = resolve(import.meta.dirname, "../..");
const PARTS = ["app", "contracts", "deploy", "machine", "providers", "router", "setup", "README.md", "LICENSE", "Makefile"];
const TARGETS = ["darwin-arm64", "darwin-amd64", "linux-arm64", "linux-amd64"];

function run(command, args, options = {}) {
  const { status, error, stdout, stderr } = spawnSync(command, args, { cwd: ROOT, encoding: "utf8", maxBuffer: 1 << 26, ...options });
  if (status === 0) return stdout;
  console.error(`${command} ${args.join(" ")}\n${error ?? `${stdout}\n${stderr}`.slice(-4000)}`);
  process.exit(1);
}

const tar = (out, from, ...files) =>
  run("tar", ["--format=ustar", ...(process.platform === "darwin" ? ["--no-mac-metadata", "--uid", "0", "--gid", "0", "--uname", "root", "--gname", "root"] : ["--owner=0", "--group=0", "--numeric-owner"]), "-czf", out, "-C", from, ...files], { env: { ...process.env, COPYFILE_DISABLE: "1" } });

/**
 * `only`: the one program that a test needs; the archives of the others hold no program then. `installed`: takes the packages
 * that this folder has, where a release installs them anew from the lockfiles.
 */
export function build({ version, out, windows, image = false, only, installed = false }) {
  const scratch = mkdtempSync(join(tmpdir(), "lunafold-release-"));
  process.on("exit", () => rmSync(scratch, { recursive: true, force: true }));
  const tree = join(scratch, "tree");
  for (const file of run("git", ["ls-files", "-z", "--cached", "--others", "--exclude-standard", ...PARTS]).split("\0")) {
    if (file !== "" && existsSync(join(ROOT, file))) cpSync(join(ROOT, file), join(tree, file), { verbatimSymlinks: true });
  }
  mkdirSync(out, { recursive: true });

  const program = (target, name, flags = "") => {
    const [os, arch] = target.split("-");
    const tray = os === "linux" ? [] : ["-tags", "lunafold_tray"];
    const env = { ...process.env, GOOS: os, GOARCH: arch, CGO_ENABLED: os === "darwin" ? "1" : "0", GOFLAGS: "-mod=readonly", MACOSX_DEPLOYMENT_TARGET: "13.0" };
    const file = os === "windows" ? join(out, "unsigned-windows", arch, `${name}.exe`) : join(scratch, target, name);
    run("go", ["build", "-trimpath", ...tray, "-ldflags", `-s -w ${flags}-X main.version=${version}`, "-o", file, "./cmd/lunafold"], { cwd: join(tree, "app"), env });
  };
  for (const target of TARGETS) {
    const archive = join(out, `lunafold-${version}-${target}.tar.gz`);
    if (only !== undefined && only !== target) {
      tar(archive, import.meta.dirname, basename(import.meta.filename));
      continue;
    }
    program(target, "lunafold");
    tar(archive, join(scratch, target), "lunafold");
  }
  if (only === undefined) {
    for (const arch of ["amd64", "arm64"]) {
      program(`windows-${arch}`, "lunafold");
      // The same program without a console, for the start at sign-in (D-427).
      program(`windows-${arch}`, "lunafoldw", "-H=windowsgui ");
      if (windows !== undefined) tar(join(out, `lunafold-${version}-windows-${arch}.tar.gz`), join(windows, arch), "lunafold.exe", "lunafoldw.exe");
    }
  }
  const sums = globSync("lunafold-*.tar.gz", { cwd: out }).sort().map((name) => `${createHash("sha256").update(readFileSync(join(out, name))).digest("hex")}  ${name}\n`);
  writeFileSync(join(out, "SHA256SUMS"), sums.join(""));

  // No setting of yours: npm and wrangler get a home of their own.
  const at = (dir) => ({ cwd: join(tree, dir), env: { PATH: process.env.PATH, HOME: scratch, WRANGLER_SEND_METRICS: "false" } });
  const packages = (dir, ...flags) => (installed ? symlinkSync(join(ROOT, dir, "node_modules"), join(tree, dir, "node_modules")) : run("npm", ["ci", "--no-audit", "--no-fund", ...flags], at(dir)));
  packages("router/web");
  run("npm", ["run", "build"], at("router/web"));
  packages("router");
  run("node_modules/.bin/wrangler", ["deploy", "--dry-run", "--outdir", "dist", "--define", `LUNAFOLD_ROUTER_VERSION:"${version}"`], at("router"));
  packages("setup", "--ignore-scripts");
  run("npm", ["pkg", "set", `version=${version}`], at("setup"));
  run("npm", ["run", "build"], at("setup"));
  run("npm", ["run", "package-assets"], at("setup"));
  run("node", ["scripts/write-release-digests.mjs", "--version", version, "--dist", out, "--image-digest", `sha256:${"0".repeat(64)}`, "--out", join(out, "release-digests.json")], at("setup"));
  cpSync(join(out, "release-digests.json"), join(tree, "setup/release-digests.json"));
  for (const file of ["README.md", "LICENSE"]) cpSync(join(tree, file), join(tree, "setup", file));
  run("npm", ["pack", "--pack-destination", out], at("setup"));
  if (image) run("make", ["image", `VERSION=${version}`, `IMAGE=lunafold-machine:${version}`], { cwd: tree });
}

if (process.argv[1] !== undefined && resolve(process.argv[1]) === import.meta.filename) {
  const { values } = parseArgs({ options: { version: { type: "string" }, out: { type: "string" }, windows: { type: "string" }, image: { type: "boolean" } } });
  const stop = (why) => {
    console.error(why);
    process.exit(1);
  };
  const { version = "" } = values;
  if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version)) stop("--version is the version to build, such as 1.2.3 or 1.2.3-rc.1");
  if (values.out === undefined || existsSync(values.out)) stop("--out is a folder that is not there yet");
  if (process.platform !== "darwin") stop("The programs for the Mac are built on a Mac. On another system, use the dry run at GitHub (docs/RELEASING.md).");
  // What a person can get is a commit. A test may hold what is not one yet.
  if (!version.startsWith("0.0.0-") && run("git", ["status", "--porcelain"]) !== "") stop("This folder has changes that are in no commit. Commit them, or build a version 0.0.0-<name> to try them.");
  const out = resolve(values.out);
  build({ version, out, windows: values.windows && resolve(values.windows), image: values.image });
  console.log(`${run("git", ["log", "-1", "--format=%h %s"]).trim()}\n${out}`);
  process.exit(spawnSync(process.execPath, [join(dirname(import.meta.filename), "check.mjs"), out], { stdio: "inherit" }).status ?? 1);
}
