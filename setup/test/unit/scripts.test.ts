import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, it } from "vitest";
import { parseReleaseDigests } from "../../src/lib/release.ts";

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
const script = (name: string, args: string[]) =>
  spawnSync(process.execPath, [join(setupRoot, "scripts", name), ...args], { encoding: "utf8" });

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
    ]);
    expect(yml).toContain("TAGS: ${{ matrix.tags }}");
    expect(yml).toContain('go build -trimpath -tags "$TAGS" -ldflags "-s -w -X main.version=$VERSION"');
  });

  it("defines the router version in the bundle and checks it (config.md §4)", () => {
    expect(yml).toContain(`./node_modules/.bin/wrangler deploy --dry-run --outdir dist --define "LUNAFOLD_ROUTER_VERSION:\\"$VERSION\\""`);
    expect(yml).toContain(`grep -qF "\\"$VERSION\\"" dist/index.js`);
  });

  it("sets the package version from the tag and checks install.sh is packed (architecture.md §4.2)", () => {
    expect(yml).toMatch(/npm ci --ignore-scripts\n\s+npm pkg set version="\$VERSION"\n\s+npm test/);
    expect(yml).not.toContain("setup/package.json has version");
    expect(yml).toMatch(/package\/assets\/router\/web\/_headers \\\n\s+package\/assets\/deploy\/install\.sh; do/);
  });

  // npm packs npm-shrinkwrap.json only when `files` lists it (npm-packlist 9 and 10 have no rule for it).
  it("npm pack packs every file the pack step checks for, the shrinkwrap included", () => {
    const loop = /for f in ([^;]+); do\n\s+grep -qx "\$f"/.exec(yml)?.[1] ?? "";
    const required = loop.split(/[\s\\]+/).filter((f) => f.startsWith("package/"));
    expect(required).toContain("package/npm-shrinkwrap.json");
    const dir = tempDir();
    const cache = tempDir();
    put(join(dir, "package.json"), readFileSync(join(setupRoot, "package.json"), "utf8"));
    for (const f of required.map((p) => p.slice("package/".length)).filter((f) => f !== "package.json")) {
      put(join(dir, f), f === "npm-shrinkwrap.json" ? readFileSync(join(setupRoot, "package-lock.json"), "utf8") : "x\n");
    }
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
});

describe("package-assets.mjs (placeholder builds)", () => {
  const installSh = readFileSync(resolve(setupRoot, "../deploy/install.sh"), "utf8");
  function builds() {
    const t = tempDir();
    put(join(t, "router/dist/index.js"), "export default {}; // router");
    put(join(t, "router/dist/index.js.map"), "{}");
    put(join(t, "router/dist/README.md"), "This folder contains the built output assets for the worker");
    put(join(t, "web/dist/index.html"), "<!doctype html>");
    put(join(t, "web/dist/_headers"), "/*\n  X-Frame-Options: DENY\n");
    put(join(t, "web/dist/assets/app-1a2b.js"), "console.log(1)");
    put(join(t, "deploy/install.sh"), installSh);
    const args = ["--router-dist", join(t, "router/dist"), "--web-dist", join(t, "web/dist"), "--install-sh", join(t, "deploy/install.sh"), "--out", join(t, "out")];
    return { t, args };
  }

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
  ])("fails on %s", (_name, breakIt, message) => {
    const { t, args } = builds();
    breakIt(t);
    const r = script("package-assets.mjs", args);
    expect(r.status).toBe(1);
    expect(r.stderr).toMatch(message);
    expect(existsSync(join(t, "out"))).toBe(false);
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
