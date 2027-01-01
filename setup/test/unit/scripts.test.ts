import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { parseReleaseDigests } from "../../src/lib/release.ts";
import { extractFiles } from "../../src/lib/tar.ts";

const setupRoot = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const temps: string[] = [];
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});
function tempDir(): string {
  const d = mkdtempSync(join(tmpdir(), "lunafold-c2-test-"));
  temps.push(d);
  return d;
}
function put(path: string, data: string): void {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, data);
}
/** What setup installs Cloudflare's tool from. */
const TOOL_FILES = ["package.json", "package-lock.json", "workerd/package.json", "workerd/index.js", "sharp/package.json"];
const read = (path: string): string => readFileSync(join(setupRoot, path), "utf8");
const digestOf = (c: string): string => `sha256:${c.repeat(64)}`;
const script = (name: string, args: string[]) =>
  spawnSync(process.execPath, [join(setupRoot, "scripts", name), ...args], { encoding: "utf8" });

describe("the version of a build from source", () => {
  it("is that of the newest release before the code; without one, or ahead of it, that of package.json", async () => {
    const { sourceVersion } = (await import("../../scripts/source-version.mjs" as string)) as { sourceVersion: (root: string) => string };
    const root = tempDir();
    const version = (v: string) => put(join(root, "setup/package.json"), JSON.stringify({ version: v }));
    version("0.1.0");
    expect(sourceVersion(root)).toBe("0.1.0");
    const git = (...args: string[]) => {
      const { status, stderr } = spawnSync("git", ["-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", ...args], { cwd: root, encoding: "utf8" });
      if (status !== 0) throw new Error(stderr);
    };
    const commit = () => git("commit", "-q", "--allow-empty", "-m", "c");
    git("init", "-q");
    commit();
    expect(sourceVersion(root)).toBe("0.1.0");
    for (const tag of ["v0.1.3", "v0.4.0-rc.1", "v0.4.0-rc.2", "v0.4.0"]) {
      git("tag", tag);
      commit();
      git("tag", `not-a-version-${tag}`);
      expect(sourceVersion(root)).toBe(tag.slice(1));
      commit();
    }
    // A tag of our form that is no version, and a tag that the code is ahead of.
    version("0.4.0");
    expect(sourceVersion(root)).toBe("0.4.0");
    version("0.10.0");
    expect(sourceVersion(root)).toBe("0.10.0");
    git("tag", "v0.10.0-rc.1");
    expect(sourceVersion(root)).toBe("0.10.0");
    git("tag", "-d", "v0.10.0-rc.1");
    version("0.1.0");
    git("tag", "very-new");
    expect(sourceVersion(root)).toBe("0.4.0");
  });
});

describe("release.yml", () => {
  const yml = readFileSync(resolve(setupRoot, "../.github/workflows/release.yml"), "utf8");

  it("pins every action by commit SHA and pins the digest of the image the reusable image.yml pushed", () => {
    const uses = [...yml.matchAll(/^\s*(?:-\s+)?uses:\s*(\S+)/gm)].map((m) => m[1] ?? "");
    expect(uses.length).toBeGreaterThan(10);
    for (const u of uses.filter((x) => !x.startsWith("./"))) expect(u).toMatch(/^[\w.-]+\/[\w./-]+@[0-9a-f]{40}$/);
    expect(yml).toMatch(/uses: \.\/\.github\/workflows\/image\.yml\s+with:\s+version: \$\{\{ needs\.version\.outputs\.version \}\}/);
    expect(yml).toContain("DIGEST: ${{ needs.image.outputs.digest }}");
    expect(yml).toMatch(/npm publish [^\n]*--provenance/);
  });

  it("builds the binaries without lunafold_wire, the darwin ones with the tray (decisions 55, 71)", () => {
    expect(yml).not.toContain("lunafold_wire");
    const rows = [...yml.matchAll(/^\s*- \{ goos: (\w+), [^}]*tags: ([\w"]*) \}$/gm)].map((m) => [m[1], m[2]]);
    expect(rows).toEqual([
      ["darwin", "lunafold_tray"],
      ["darwin", "lunafold_tray"],
      ["linux", '""'],
      ["linux", '""'],
      ["windows", "lunafold_tray"],
      ["windows", "lunafold_tray"],
    ]);
    expect(yml).toContain("TAGS: ${{ matrix.tags }}");
    expect(yml).toContain('go build -trimpath -tags "$TAGS" -ldflags "-s -w -X main.version=$VERSION"');
  });

  it("defines the router version in the bundle and checks it (config.md §4)", () => {
    expect(yml).toContain(`./node_modules/.bin/wrangler deploy --dry-run --outdir dist --define "LUNAFOLD_ROUTER_VERSION:\\"$VERSION\\""`);
    expect(yml).toContain(`grep -qF "\\"$VERSION\\"" dist/index.js`);
  });

  it("sets the package version from the tag and checks install.sh and the ACP adapter's lockfile are packed (architecture.md §4.2)", () => {
    expect(yml).toMatch(/npm ci --ignore-scripts\n\s+npm pkg set version="\$VERSION"\n\s+npm test/);
    expect(yml).not.toContain("setup/package.json has version");
    expect(yml).toMatch(/package\/assets\/router\/web\/_headers \\\n\s+package\/assets\/deploy\/install\.sh; do/);
    expect(yml).toMatch(/ package\/assets\/acp\/package\.json package\/assets\/acp\/package-lock\.json \\\n/);
    for (const f of TOOL_FILES) expect(yml).toContain(` package/assets/wrangler/${f} `);
  });

  // npm sets up trusted publishing only for a package that exists, so the owner publishes the first version by hand
  // from the tarball the release carries (docs/RELEASING.md).
  const job = (name: string) => new RegExp(`^  ${name}:\\n((?: {4}.*\\n|\\n)*)`, "m").exec(yml)?.[1] ?? "";

  const bash = (script: string, cwd: string, env: Record<string, string>) =>
    spawnSync("bash", ["--noprofile", "--norc", "-eo", "pipefail", "-c", script], { cwd, encoding: "utf8", env: { PATH: process.env.PATH, ...env } });
  /** The script of a step, as GitHub gives it to bash. */
  const step = (of: string, name: string): string => {
    const text = job(of);
    const at = text.indexOf(`- name: ${name}`);
    expect(at, name).toBeGreaterThan(0);
    return (/^ {8}run: \|\n((?: {10}.*\n|\n)+)/m.exec(text.slice(at))?.[1] ?? "").replace(/^ {10}/gm, "");
  };

  describe("the programs for Windows (D-864)", () => {
    it("are signed in a job of their own that waits for the owner's OK and holds no key, and no other job sees them before", () => {
      const sign = job("sign-windows");
      expect(sign).toMatch(/^ {4}if: vars\.WINDOWS_SIGNING == 'true'\n/m);
      expect(sign).toMatch(/^ {4}environment: windows-signing\n/m);
      expect(sign).not.toMatch(/secrets\.|client-secret|password/);
      expect(sign.indexOf("Get-AuthenticodeSignature")).toBeGreaterThan(sign.indexOf("artifact-signing-action"));
      expect(sign.indexOf("name: signed-windows")).toBeGreaterThan(sign.indexOf("Get-AuthenticodeSignature"));
      // Whoever takes an artifact by a pattern takes none of these.
      const jobs = [...yml.matchAll(/^ {2}([\w-]+):\n/gm)].map((m) => m[1] as string).filter((name) => job(name).includes("steps:"));
      expect(jobs.filter((name) => job(name).includes("unsigned-windows"))).toEqual(["binaries", "sign-windows"]);
      expect([...yml.matchAll(/^\s+pattern: (\S+)$/gm)].map((m) => m[1])).toEqual(["unsigned-windows-*", "archive-*"]);
      expect(step("binaries", "Archive")).not.toContain("windows");
      expect(job("binaries")).toMatch(/- name: Archive[^\n]*\n {8}if: matrix\.goos != 'windows'\n/);
    });

    it("the release goes on without them, and nothing of a dry run is published", () => {
      expect(job("digests")).toMatch(/needs: \[version, binaries, sign-windows, image\]/);
      for (const name of ["digests", "package", "release", "publish"]) expect(job(name), name).toMatch(/^ {4}if: (?:>-\n {6})?\$\{\{ !cancelled\(\) && needs\.[\w-]+\.result == 'success'/m);
      expect(job("image")).toMatch(/^ {4}if: github\.event_name == 'push'\n/m);
      expect(job("release")).toMatch(/^ {4}if: .*&& github\.event_name == 'push' \}\}\n/m);
      expect(job("digests")).toMatch(/attest-build-provenance@\S+ # \S+\n {8}if: github\.event_name == 'push'\n/);
    });

    /** The steps of the digests job and the last one of the release, over archives that are only names. */
    function release(signed: boolean, { archives = ["darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64"], stray = false } = {}) {
      const cwd = tempDir();
      const env = { VERSION: "1.2.3", SIGNED: String(signed), GITHUB_STEP_SUMMARY: join(cwd, "summary.md"), DIGEST: `sha256:${"0".repeat(64)}`, TAG: "v1.2.3", REPOSITORY: "hazemdawahi/lunafold" };
      for (const target of archives) put(join(cwd, "dist", `lunafold-1.2.3-${target}.tar.gz`), target);
      if (stray) put(join(cwd, "dist", "lunafold-1.2.3-windows-amd64.tar.gz"), "from nowhere");
      if (signed) for (const arch of ["amd64", "arm64"]) for (const name of ["lunafold.exe", "lunafoldw.exe"]) put(join(cwd, "signed", arch, name), `${name} ${arch}`);
      // GNU tar's flags, on a Mac too, and a gh that only says what it got.
      put(join(cwd, "bin", "tar"), `#!/bin/sh\nfor a; do case $a in --format=*|--owner=*|--group=*|--numeric-owner|--mode=*) ;; *) set -- "$@" "$a" ;; esac; shift; done\nCOPYFILE_DISABLE=1 exec /usr/bin/tar --format ustar "$@"\n`);
      put(join(cwd, "bin", "sha256sum"), '#!/bin/sh\nexec shasum -a 256 "$@"\n');
      put(join(cwd, "bin", "gh"), '#!/bin/sh\nprintf "%s\\n" "$@" > gh.txt\n');
      for (const name of ["tar", "sha256sum", "gh"]) chmodSync(join(cwd, "bin", name), 0o755);
      const run = (of: string, name: string, at = cwd) => bash(step(of, name), at, { ...env, PATH: `${join(cwd, "bin")}:${process.env.PATH}` });
      const windows = run("digests", "Windows (ustar");
      const sums = run("digests", "SHA256SUMS", join(cwd, "dist"));
      const text = (name: string) => (existsSync(join(cwd, name)) ? readFileSync(join(cwd, name), "utf8") : "");
      return { cwd, windows, sums, last: () => run("release", "Create the release"), text };
    }

    it("without a signature: four archives, a word that Windows is left out, and a release that says so", () => {
      const r = release(false);
      expect([r.windows.status, r.sums.status, r.last().status]).toEqual([0, 0, 0]);
      expect(r.text("summary.md")).toBe("Windows is left out of 1.2.3: its programs were not signed.\n");
      expect(r.text("dist/SHA256SUMS").trim().split("\n")).toHaveLength(4);
      expect(r.text("gh.txt")).toContain("This version is not there for Windows.");
      expect(r.text("gh.txt")).not.toMatch(/windows-(?:amd64|arm64)/);
    });

    it("an archive for Windows that nobody signed stops the release, twice", () => {
      const r = release(false, { stray: true });
      expect([r.sums.status, r.sums.stdout]).toEqual([1, expect.stringContaining("expected 4 archives, found")]);
      expect([r.last().status, r.text("gh.txt")]).toEqual([1, ""]);
    });

    it("signed: six archives, each of Windows with its two programs, as setup reads them", () => {
      const r = release(true);
      expect([r.windows.status, r.sums.status, r.last().status], r.windows.stderr + r.sums.stdout).toEqual([0, 0, 0]);
      expect(r.text("dist/SHA256SUMS").trim().split("\n")).toHaveLength(6);
      expect(r.text("gh.txt")).not.toContain("not there for Windows");
      const files = extractFiles(new Uint8Array(readFileSync(join(r.cwd, "dist", "lunafold-1.2.3-windows-arm64.tar.gz"))), ["lunafold.exe", "lunafoldw.exe"], 1_000);
      expect(Object.values(files).map((bytes) => new TextDecoder().decode(bytes))).toEqual(["lunafold.exe arm64", "lunafoldw.exe arm64"]);
      const out = join(r.cwd, "digests.json");
      expect(script("write-release-digests.mjs", ["--version", "1.2.3", "--dist", join(r.cwd, "dist"), "--image-digest", digestOf("0"), "--out", out]).status).toBe(0);
      expect(Object.keys(parseReleaseDigests(readFileSync(out, "utf8"), "1.2.3").archives)).toHaveLength(6);
    });
  });

  it("the page of a test version shows the line that works without npm", () => {
    const cwd = tempDir();
    put(join(cwd, "bin", "gh"), '#!/bin/sh\nprintf "%s\\n" "$@" > gh.txt\n');
    chmodSync(join(cwd, "bin", "gh"), 0o755);
    const env = { PATH: `${join(cwd, "bin")}:${process.env.PATH}`, VERSION: "1.2.3-rc.1", TAG: "v1.2.3-rc.1", SIGNED: "true", REPOSITORY: "hazemdawahi/lunafold" };
    const r = bash(step("release", "Create the release"), cwd, env);
    expect(r.status, r.stderr).toBe(0);
    const said = readFileSync(join(cwd, "gh.txt"), "utf8");
    expect(said).toContain("\n--prerelease\n");
    expect(said).toContain("`npm install -g --allow-remote=all https://github.com/hazemdawahi/lunafold/releases/download/v1.2.3-rc.1/lunafold-1.2.3-rc.1.tgz && npx lunafold`");
    expect(said).not.toContain("npx lunafold@");
    expect(said).toContain("`npm config set prefix ~/.npm-global`");
    expect(said).toContain("A newer test version goes in the same way, with the line of its own page.");
  });

  it("attaches the packed npm package to the GitHub Release", () => {
    const release = job("release");
    expect(release).toMatch(/- uses: actions\/download-artifact@[0-9a-f]{40} # \S+\n {8}with:\n {10}name: npm-package\n {10}path: dist\n/);
    expect(release).toMatch(/dist\/lunafold-\*\.tar\.gz dist\/SHA256SUMS dist\/release-digests\.json "dist\/lunafold-\$VERSION\.tgz"\n/);
    expect(job("package")).toContain('tarball="$RUNNER_TEMP/pack/lunafold-$VERSION.tgz"');
  });

  it("publishes to npm only when NPM_TRUSTED_PUBLISHING is true, else the run's summary says how to by hand", () => {
    expect(job("publish")).toMatch(/^ {4}if: \$\{\{ !cancelled\(\) && needs\.release\.result == 'success' && vars\.NPM_TRUSTED_PUBLISHING == 'true' \}\}\n/m);
    // Only once the GitHub Release exists (it carries the archives setup downloads).
    expect(job("publish")).toMatch(/^ {4}needs: \[version, release\]\n/m);
    const byHand = /- name: How to publish to npm by hand\n {8}if: vars\.NPM_TRUSTED_PUBLISHING != 'true'\n {8}run: \|\n((?: {10}.*\n)+)/.exec(job("release"));
    expect(byHand).not.toBeNull();
    const run = (byHand?.[1] ?? "").replace(/^ {10}/gm, "");
    for (const [version, tag] of [["0.1.0", "latest"], ["0.2.0-rc.1", "next"]] as const) {
      const cwd = tempDir();
      const tgz = `lunafold-${version}.tgz`;
      put(join(cwd, "dist", tgz), `package ${version}\n`);
      const summary = join(cwd, "summary.md");
      const r = bash(run, cwd, { VERSION: version, REPOSITORY: "hazemdawahi/lunafold", GITHUB_STEP_SUMMARY: summary });
      expect(r.status, r.stderr).toBe(0);
      const text = readFileSync(summary, "utf8");
      expect(text).toContain("NPM_TRUSTED_PUBLISHING is not `true`");
      // In this order: download, check that it is the file the run built, test it, publish it.
      const sha256 = createHash("sha256").update(`package ${version}\n`).digest("hex");
      const check = `echo '${sha256}  ${tgz}' | shasum -a 256 -c`;
      const at = [
        `gh release download v${version} -R hazemdawahi/lunafold -p ${tgz}`,
        check,
        `npx --yes --package ./${tgz} -- lunafold init`,
        `npm publish ./${tgz} --access public --tag ${tag}`,
      ].map((line) => text.indexOf(`\n${line}\n`));
      expect(at.every((i, n) => i > (at[n - 1] ?? 0)), text).toBe(true);
      // Fly cannot pull a private image: before the test, the summary says to make the machine image public.
      const image = text.indexOf("ghcr.io/hazemdawahi/lunafold-machine");
      expect(image > (at[1] ?? 0) && image < (at[2] ?? 0), text).toBe(true);
      expect(bash(check, join(cwd, "dist"), {}).stdout).toBe(`${tgz}: OK\n`);
    }
  });

  // The files the pack step checks the tarball for.
  const loop = /for f in ([^;]+); do\n\s+grep -qx "\$f"/.exec(yml)?.[1] ?? "";
  const required = loop.split(/[\s\\]+/).filter((f) => f.startsWith("package/"));

  it("npm pack packs every file the pack step checks for", () => {
    for (const f of ["package/README.md", "package/LICENSE", "package/assets/licenses/uqr.txt"]) expect(required).toContain(f);
    const dir = tempDir();
    const cache = tempDir();
    put(join(dir, "package.json"), readFileSync(join(setupRoot, "package.json"), "utf8"));
    for (const f of required.map((p) => p.slice("package/".length)).filter((f) => f !== "package.json")) put(join(dir, f), "x\n");
    put(join(dir, "src", "cli.ts"), "x\n");
    const r = spawnSync("npm", ["pack", "--dry-run", "--json", "--ignore-scripts"], {
      cwd: dir,
      encoding: "utf8",
      env: { ...process.env, npm_config_cache: cache, npm_config_update_notifier: "false", npm_config_loglevel: "error" },
    });
    expect(r.status, r.stderr).toBe(0);
    const packed = (JSON.parse(r.stdout) as { files: { path: string }[] }[])[0]?.files.map((f) => `package/${f.path}`);
    for (const f of required) expect(packed).toContain(f);
    expect(packed).not.toContain("package/src/cli.ts");
  }, 60_000);

  // npm shows the package's README.md on its page. The pack step copies in the repository's README.md and LICENSE, so
  // the package carries them as they are at the tag, and no copy in setup/ can go stale.
  it("the pack step packs the repository's README.md and LICENSE, and npm has nothing else to load before the first line (D-917)", () => {
    const step = /- name: Pack\n {8}working-directory: setup\n {8}run: \|\n((?: {10}.*\n)+)/.exec(job("package"));
    expect(step).not.toBeNull();
    const root = tempDir();
    const dir = join(root, "setup");
    const runnerTemp = join(root, "runner");
    put(join(root, "README.md"), "# Lunafold at the tag\n");
    put(join(root, "LICENSE"), "The license at the tag\n");
    for (const f of ["README.md", "LICENSE"]) put(join(dir, f), "an old copy\n");
    for (const f of ["package.json", "package-lock.json"]) put(join(dir, f), readFileSync(join(setupRoot, f), "utf8"));
    // The rest comes from the steps before it (build, package-assets.mjs) or from the pack step itself.
    const made = ["package.json", "release-digests.json", "README.md", "LICENSE"];
    for (const f of required.map((p) => p.slice("package/".length)).filter((f) => !made.includes(f))) put(join(dir, f), "x\n");
    put(join(runnerTemp, "release", "release-digests.json"), "{}\n");
    // The step's last line is the check of the whole release, which wants real programs: here it only says what it was given.
    put(join(root, "tools", "release", "check.mjs"), 'import { readdirSync } from "node:fs";\nconsole.log(`checked ${readdirSync(process.argv[2]).sort()}`);\n');
    const { version } = JSON.parse(readFileSync(join(setupRoot, "package.json"), "utf8")) as { version: string };
    const r = spawnSync("bash", ["--noprofile", "--norc", "-eo", "pipefail", "-c", (step?.[1] ?? "").replace(/^ {10}/gm, "")], {
      cwd: dir,
      encoding: "utf8",
      env: { ...process.env, VERSION: version, RUNNER_TEMP: runnerTemp, npm_config_cache: tempDir(), npm_config_update_notifier: "false", npm_config_loglevel: "error" },
    });
    expect(r.status, `${r.stdout}${r.stderr}`).toBe(0);
    expect(r.stdout).toContain(`\nchecked lunafold-${version}.tgz,release-digests.json\n`);
    const tarball = join(runnerTemp, "pack", `lunafold-${version}.tgz`);
    const packed = (...args: string[]) => spawnSync("tar", [args[0] ?? "", tarball, ...args.slice(1)], { encoding: "utf8" }).stdout;
    for (const f of ["README.md", "LICENSE"]) expect(packed("-xOzf", `package/${f}`)).toBe(readFileSync(join(root, f), "utf8"));
    // From a registry npm 10 and 11 load everything that a package's shrinkwrap names, its dev packages too.
    expect(packed("-tzf")).not.toContain("shrinkwrap");
    expect(Object.keys(JSON.parse(packed("-xOzf", "package/package.json")) as object).filter((key) => /dependencies$/i.test(key))).toEqual(["devDependencies"]);
  }, 60_000);
});

describe("package-assets.mjs (placeholder builds)", () => {
  const installSh = readFileSync(resolve(setupRoot, "../deploy/install.sh"), "utf8");
  const acp = Object.fromEntries(
    ["package.json", "package-lock.json"].map((f) => [f, readFileSync(resolve(setupRoot, "../machine/acp", f), "utf8")]),
  ) as Record<"package.json" | "package-lock.json", string>;
  function builds() {
    const t = tempDir();
    put(join(t, "router/dist/index.js"), "export default {}; // router");
    put(join(t, "router/dist/index.js.map"), "{}");
    put(join(t, "router/dist/README.md"), "This folder contains the built output assets for the worker");
    put(join(t, "web/dist/index.html"), "<!doctype html>");
    put(join(t, "web/dist/_headers"), "/*\n  X-Frame-Options: DENY\n");
    put(join(t, "web/dist/assets/app-1a2b.js"), "console.log(1)");
    put(join(t, "deploy/install.sh"), installSh);
    for (const [f, text] of Object.entries(acp)) put(join(t, "acp", f), text);
    const args = ["--router-dist", join(t, "router/dist"), "--web-dist", join(t, "web/dist"), "--install-sh", join(t, "deploy/install.sh"), "--acp", join(t, "acp"), "--out", join(t, "out")];
    return { t, args };
  }

  it("copies the ACP adapter's lockfile next to the router assets (agents.md §2.1)", () => {
    const { t, args } = builds();
    const r = script("package-assets.mjs", args);
    expect(r.status, r.stderr).toBe(0);
    expect(readFileSync(join(t, "out/acp/package.json"), "utf8")).toBe(acp["package.json"]);
    expect(readFileSync(join(t, "out/acp/package-lock.json"), "utf8")).toBe(acp["package-lock.json"]);
    const byDefault = script("package-assets.mjs", args.filter((a, i) => a !== "--acp" && args[i - 1] !== "--acp"));
    expect(byDefault.status, byDefault.stderr).toBe(0);
    expect(readFileSync(join(t, "out/acp/package-lock.json"), "utf8")).toBe(acp["package-lock.json"]);
  });

  it("copies the lockfile of Cloudflare's tool with its stand-ins, and nothing that an install left beside them", () => {
    const { t, args } = builds();
    expect(script("package-assets.mjs", args).status).toBe(0);
    const files = readdirSync(join(t, "out/wrangler"), { recursive: true, withFileTypes: true }).filter((f) => f.isFile());
    expect(files.map((f) => relative(join(t, "out/wrangler"), join(f.parentPath, f.name))).sort()).toEqual([...TOOL_FILES].sort());
    for (const f of TOOL_FILES) expect(readFileSync(join(t, "out/wrangler", f), "utf8")).toBe(read(`wrangler/${f}`));
    put(join(t, "other/package-lock.json"), '{"packages":{}}');
    const other = script("package-assets.mjs", [...args, "--wrangler", join(t, "other")]);
    expect([other.status, other.stderr]).toEqual([1, expect.stringContaining("is not the lockfile of Cloudflare's tool")]);
  });

  it("copies the Worker module, the web build and install.sh, replacing an old copy", () => {
    const { t, args } = builds();
    put(join(t, "out/router/web/stale.js"), "old");
    const r = script("package-assets.mjs", args);
    expect(r.status).toBe(0);
    expect(readFileSync(join(t, "out/router/worker.js"), "utf8")).toBe("export default {}; // router");
    expect(readFileSync(join(t, "out/router/web/_headers"), "utf8")).toContain("X-Frame-Options");
    expect(existsSync(join(t, "out/router/web/assets/app-1a2b.js"))).toBe(true);
    expect(existsSync(join(t, "out/router/web/stale.js"))).toBe(false);
    expect(existsSync(join(t, "out/router/index.js.map"))).toBe(false);
    expect(readFileSync(join(t, "out/deploy/install.sh"), "utf8")).toBe(installSh);
    // dist/main.js holds this package, and its license asks for it.
    expect(readFileSync(join(t, "out/licenses/uqr.txt"), "utf8")).toMatch(/^MIT License\n[^]*Anthony Fu/);
    // With it `add` looks for a GPU; without it every server would come without one.
    expect(readFileSync(join(t, "out/deploy/gpu.sh"), "utf8")).toBe(readFileSync(resolve(setupRoot, "../deploy/gpu.sh"), "utf8"));
    // Without it big files would go to no server.
    expect(readFileSync(join(t, "out/deploy/data-key.sh"), "utf8")).toBe(readFileSync(resolve(setupRoot, "../deploy/data-key.sh"), "utf8"));
  });

  it("by default takes deploy/install.sh of the repository", () => {
    const { t, args } = builds();
    const r = script("package-assets.mjs", args.filter((a, i) => a !== "--install-sh" && args[i - 1] !== "--install-sh"));
    expect(r.status).toBe(0);
    expect(readFileSync(join(t, "out/deploy/install.sh"), "utf8")).toBe(installSh);
  });

  it.each([
    ["a missing router build", (t: string) => rmSync(join(t, "router/dist/index.js")), /not found \(build the router first\)/],
    ["a second module next to the entry", (t: string) => put(join(t, "router/dist/chunk.js"), "x"), /unexpected files next to index.js/],
    ["a web build without _headers", (t: string) => rmSync(join(t, "web/dist/_headers")), /_headers not found/],
    ["something else as install.sh", (t: string) => put(join(t, "deploy/install.sh"), "echo hi\n"), /is not install.sh/],
    ["another lockfile as the ACP adapter's", (t: string) => put(join(t, "acp/package-lock.json"), '{"packages":{}}'), /is not the ACP adapter's lockfile/],
    ["no ACP adapter package.json", (t: string) => rmSync(join(t, "acp/package.json")), /is not the ACP adapter's package.json/],
  ])("fails on %s", (_name, breakIt, message) => {
    const { t, args } = builds();
    breakIt(t);
    const r = script("package-assets.mjs", args);
    expect(r.status).toBe(1);
    expect(r.stderr).toMatch(message);
    expect(existsSync(join(t, "out"))).toBe(false);
  });
});

// config.md §7, "Cloudflare's tool"; D-917, D-918 and D-921.
describe("Cloudflare's tool in the package", () => {
  type Lock = { packages: Record<string, { version: string; link?: boolean; hasInstallScript?: boolean; resolved?: string; integrity?: string }> };
  const lock = JSON.parse(read("wrangler/package-lock.json")) as Lock;
  const router = JSON.parse(read("../router/package-lock.json")) as Lock;

  it("has one version everywhere: what the hub is built with, what setup installs, the table and the stand-in", () => {
    const { dependencies } = JSON.parse(read("wrangler/package.json")) as { dependencies: Record<string, string> };
    const { devDependencies } = JSON.parse(read("package.json")) as { devDependencies: Record<string, string> };
    const { version } = router.packages["node_modules/wrangler"] ?? {};
    const all = [dependencies.wrangler, devDependencies.wrangler, lock.packages["node_modules/wrangler"]?.version, DEFAULTS.wranglerVersion];
    expect(all, "run `npm run lock-wrangler`, and change wranglerVersion in config.md §9").toEqual([version, version, version, version]);
    expect(spawnSync(process.execPath, [join(setupRoot, "test/helpers/fake-wrangler.mjs"), "--version"], { encoding: "utf8" }).stdout).toBe(`${version}\n`);
  });

  it("holds no runtime and no pictures: two stand-ins, the one for workerd with its version and date and no program", () => {
    for (const name of ["workerd", "sharp"]) expect(lock.packages[`node_modules/${name}`]).toEqual({ resolved: name, link: true });
    expect(Object.keys(lock.packages).filter((name) => /@cloudflare\/workerd-|@img\//.test(name))).toEqual([]);
    const workerd: unknown = createRequire(import.meta.url)("../../wrangler/workerd/index.js");
    const real = createRequire(join(setupRoot, "package.json"))("workerd") as { version: string; compatibilityDate: string };
    expect(real.version).toBe(router.packages["node_modules/workerd"]?.version);
    expect(workerd).toEqual({ default: "", version: real.version, compatibilityDate: real.compatibilityDate });
  });

  it("everything else comes from npm's registry with a hash", () => {
    const others = Object.entries(lock.packages).filter(([name, it]) => name.startsWith("node_modules/") && it.link !== true);
    expect(others.length).toBeGreaterThan(50);
    for (const [name, { resolved, integrity }] of others) {
      expect(resolved, name).toMatch(/^https:\/\/registry\.npmjs\.org\//);
      expect(integrity, name).toMatch(/^sha512-/);
    }
  });
});

describe("write-release-digests.mjs", () => {
  const digest = `sha256:${"c".repeat(64)}`;
  function dist(version: string) {
    const d = tempDir();
    for (const target of ["darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64"]) {
      writeFileSync(join(d, `lunafold-${version}-${target}.tar.gz`), `archive ${target}`);
    }
    return d;
  }

  it("writes the file setup checks binaries and the image against", () => {
    const d = dist("1.2.3");
    const out = join(d, "release-digests.json");
    const r = script("write-release-digests.mjs", ["--version", "1.2.3", "--dist", d, "--image-digest", digest, "--out", out]);
    expect(r.status).toBe(0);
    const parsed = parseReleaseDigests(readFileSync(out, "utf8"), "1.2.3");
    expect(parsed.archives["lunafold-1.2.3-linux-arm64.tar.gz"]).toBe(createHash("sha256").update("archive linux-arm64").digest("hex"));
    expect(parsed.image.reference).toBe(`ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digest}`);
  });

  it("names both archives of Windows or neither", () => {
    const d = dist("1.2.3");
    const run = () => script("write-release-digests.mjs", ["--version", "1.2.3", "--dist", d, "--image-digest", digest, "--out", join(d, "o.json")]);
    const windows = () => Object.keys(parseReleaseDigests(readFileSync(join(d, "o.json"), "utf8"), "1.2.3").archives).filter((name) => name.includes("windows"));
    expect(run().status).toBe(0);
    expect(windows()).toEqual([]);
    writeFileSync(join(d, "lunafold-1.2.3-windows-arm64.tar.gz"), "archive windows-arm64");
    const half = run();
    expect([half.status, half.stderr]).toEqual([1, expect.stringMatching(/windows-amd64\.tar\.gz not found/)]);
    writeFileSync(join(d, "lunafold-1.2.3-windows-amd64.tar.gz"), "archive windows-amd64");
    expect(run().status).toBe(0);
    expect(windows()).toEqual(["lunafold-1.2.3-windows-amd64.tar.gz", "lunafold-1.2.3-windows-arm64.tar.gz"]);
  });

  it.each([
    ["a missing archive", ["--version", "1.2.4"], /not found/],
    ["a bad image digest", ["--version", "1.2.3", "--image-digest", "sha256:abc"], /bad image digest/],
    ["a bad version", ["--version", "v1.2.3"], /bad version/],
  ])("fails on %s", (_name, extra, message) => {
    const d = dist("1.2.3");
    const args = ["--dist", d, "--image-digest", digest, "--out", join(d, "o.json"), ...extra];
    const r = script("write-release-digests.mjs", args);
    expect(r.status).toBe(1);
    expect(r.stderr).toMatch(message);
    expect(existsSync(join(d, "o.json"))).toBe(false);
  });
});
