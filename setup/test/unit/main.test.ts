import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { USAGE } from "../../src/args.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import { main, report } from "../../src/main.ts";
import { ACP_LOCK, ACP_MANIFEST, World } from "../helpers/world.ts";

const temps: string[] = [];
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
  vi.restoreAllMocks();
});

/** A package root on disk (package.json, release-digests.json) whose assets live in the world's filesystem. */
function packageRoot(w: World, digests: string | null): string {
  const root = mkdtempSync(join(tmpdir(), "lunafold-c2-test-"));
  temps.push(root);
  writeFileSync(join(root, "package.json"), JSON.stringify({ name: "lunafold", version: "1.2.3" }));
  if (digests !== null) writeFileSync(join(root, "release-digests.json"), digests);
  w.fs.writeSync(join(root, "assets/router/worker.js"), "export default {};");
  w.fs.writeSync(join(root, "assets/router/web/index.html"), "<!doctype html>");
  w.fs.writeSync(join(root, "assets/router/web/_headers"), "/*\n");
  return root;
}

function run(argv: string[], w: World, root: string, io = () => w.io()) {
  const errors: string[] = [];
  return main(argv, { root, makeIo: io, write: (s) => void errors.push(s), installSignalHandlers: false }).then((code) => ({
    code,
    errors: errors.join(""),
  }));
}

describe("main", () => {
  it("usage errors exit 2", async () => {
    const w = new World();
    const r = await run(["deploy"], w, packageRoot(w, null));
    expect(r).toEqual({ code: 2, errors: "\nSetup stopped: Unknown command: deploy\nRun `npx lunafold --help`.\n" });
  });

  it("help and version print to stdout", async () => {
    const w = new World();
    const root = packageRoot(w, null);
    const out = vi.spyOn(process.stdout, "write").mockImplementation(() => true);
    expect((await run(["--help"], w, root)).code).toBe(0);
    expect((await run(["--version"], w, root)).code).toBe(0);
    expect(out.mock.calls.map((c) => c[0])).toEqual([USAGE, "1.2.3\n"]);
  });

  it("init --adapter runs only the adapter step; exit 1 when it is not installed", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    expect(await run(["init", "--adapter"], w, root)).toEqual({
      code: 1,
      errors: "\nSetup stopped: Claude's ACP adapter is not installed.\nFix what the warning above names, then run `lunafold setup --adapter` again.\n",
    });
    w.fs.writeSync(join(root, "assets/acp/package.json"), ACP_MANIFEST);
    w.fs.writeSync(join(root, "assets/acp/package-lock.json"), ACP_LOCK);
    expect(await run(["init", "--adapter"], w, root)).toEqual({ code: 0, errors: "" });
    expect(w.npmRuns).toHaveLength(1);
    expect(w.out.filter((l) => l.startsWith("== "))).toEqual(["== Claude's ACP adapter", "== Claude's ACP adapter"]);
  });

  it("init --dry-run with the published digests runs the whole flow and writes nothing", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    const r = await run(["init", "--dry-run"], w, root);
    expect(r).toEqual({ code: 0, errors: "" });
    expect(w.fs.writes).toEqual([]);
    expect(w.output()).toContain("lunafold keychain set device-token");
  });

  it("a release-digests.json for another version stops before any step", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify({ ...w.digests, version: "9.9.9" }));
    const r = await run(["init"], w, root);
    expect(r.code).toBe(1);
    expect(r.errors).toContain("release-digests.json is invalid");
    expect(w.out).toEqual([]);
  });

  it("a failing step exits 1 with its message", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    const r = await run(["init"], w, root, () => {
      const io = w.io();
      return { ...io, sys: { ...io.sys, platform: "linux" } };
    });
    expect(r.code).toBe(1);
    expect(r.errors).toMatch(/^\nSetup stopped: /);
  });

  it("reports API errors with the re-run hint and unexpected errors with their stack", () => {
    const lines: string[] = [];
    report(new ApiError("fly", 503, null, "Fly POST /v1/apps: busy", true), (s) => void lines.push(s));
    report(new SetupError("x", "Message.", "Hint."), (s) => void lines.push(s));
    report(new Error("boom"), (s) => void lines.push(s));
    expect(lines[0]).toBe("\nSetup stopped: Fly POST /v1/apps: busy\nRe-run setup to continue; finished steps are skipped.\n");
    expect(lines[1]).toBe("\nSetup stopped: Message.\nHint.\n");
    expect(lines[2]).toMatch(/^\nSetup stopped by an unexpected error: Error: boom\n {4}at /);
  });
});
