import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { transformSync } from "esbuild";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

const setupRoot = resolve(import.meta.dirname, "../..");
const pkg = JSON.parse(readFileSync(join(setupRoot, "package.json"), "utf8")) as { version: string; engines: { node: string }; scripts: { build: string } };

let root = "";
let cli = "";

/** The package as `npm run build` makes it, in a folder of its own, with no other package near it. */
beforeAll(() => {
  root = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-c2-test-")));
  cli = join(root, "dist", "cli.js");
  writeFileSync(join(root, "package.json"), JSON.stringify(pkg));
  const build = pkg.scripts.build.replaceAll("--outfile=dist/", `--outfile=${root}/dist/`);
  expect(build).not.toBe(pkg.scripts.build);
  const r = spawnSync("sh", ["-c", build], {
    cwd: setupRoot,
    encoding: "utf8",
    env: { ...process.env, PATH: `${join(setupRoot, "node_modules", ".bin")}:${process.env.PATH ?? ""}` },
  });
  expect(r.status, r.stderr).toBe(0);
});
afterAll(() => rmSync(root, { recursive: true, force: true }));

/** Runs a file with this Node, which says that it is `version`. */
function runAs(version: string | null, file: string, ...args: string[]) {
  const preload = join(root, `as-${version}.mjs`);
  writeFileSync(preload, `Object.defineProperty(process, "versions", { value: { ...process.versions, node: ${JSON.stringify(version)} } });\n`);
  const { status, stdout, stderr } = spawnSync(process.execPath, [...(version === null ? [] : ["--import", preload]), file, ...args], { encoding: "utf8" });
  return { status, stdout, stderr };
}

const tooOld = (version: string): string => `  x Node ${version} is too old for Lunafold.
    Why: setup needs Node 22.19 or later.
    Fix: on a Mac, run brew install node. Elsewhere, get it from
    nodejs.org. Then run the same command again.
  Nothing was created or changed.
`;

describe("dist/cli.js", () => {
  it.each([
    ["14.21.3", "14.21"],
    ["18.20.8", "18.20"],
    ["20.11.0", "20.11"],
    ["22.18.0", "22.18"],
  ])("Node %s: says that it is too old and what to do, and loads nothing", (version, shown) => {
    expect(runAs(version, cli, "init")).toEqual({ status: 1, stdout: "", stderr: tooOld(shown) });
  });

  it("stands alone: with an old Node it does not even look for the rest", () => {
    const alone = join(root, "alone.js");
    writeFileSync(alone, readFileSync(cli));
    expect(runAs("14.21.3", alone)).toEqual({ status: 1, stdout: "", stderr: tooOld("14.21") });
    const now = runAs(null, alone);
    expect(now.status).toBe(1);
    expect(now.stderr).toContain("main.js");
  });

  it("is plain enough for an old Node: nothing in it is newer than ES2018, and its words are ASCII", () => {
    const code = readFileSync(cli, "utf8");
    // What esbuild has to rewrite for ES2018 differs from what it leaves for the newest.
    const at = (target: string, text = code) => transformSync(text, { target, format: "esm" }).code;
    expect(at("es2018")).toBe(at("esnext"));
    expect(at("es2018", "a?.b")).not.toBe(at("esnext", "a?.b"));
    // `import()` came later, and every Node from 14 on has it; a static import would load before the check.
    expect(code).not.toMatch(/^\s*(?:import|export)\b(?!\()/m);
    expect(code).toMatch(/^[\t\n -~]*$/);
  });

  it.each(["22.19.0", "23.0.0", "24.1.0"])("Node %s: runs setup", (version) => {
    expect(runAs(version, cli, "--version")).toEqual({ status: 0, stdout: `${pkg.version}\n`, stderr: "" });
  });

  it("asks for the version that package.json names, and ends with setup's own status", () => {
    expect(pkg.engines.node).toBe(">=22.19.0");
    expect(runAs(null, cli, "--version")).toEqual({ status: 0, stdout: `${pkg.version}\n`, stderr: "" });
    // No word: that would go to the program of whoever runs the tests (src/hand-over.ts).
    const wrong = runAs(null, cli, "--deploy");
    expect(wrong.status).toBe(2);
    expect(wrong.stderr).toContain("Unknown option '--deploy'");
  });
});
