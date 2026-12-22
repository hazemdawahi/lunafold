// The router runs from a copy of its sources taken at start, so edits to router/ during a run never reload the
// Worker under a test.
import { existsSync, readFileSync, realpathSync, rmSync } from "node:fs";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { harnessEnv, newRunDir, REPO_ROOT } from "../../src/paths.ts";
import { deriveWranglerConfig, snapshotRouter } from "../../src/router.ts";

const run = newRunDir(harnessEnv().stateDir);
afterAll(() => rmSync(run.dir, { recursive: true, force: true }));

describe("router snapshot", () => {
  it("copies the router sources with what they import by relative path, and points wrangler at the copy", () => {
    const { routerRoot, assetsDir } = snapshotRouter(join(run.dir, "router"));
    const main = "src/index.ts";
    expect(readFileSync(join(routerRoot, main), "utf8")).toBe(readFileSync(join(REPO_ROOT, "router", main), "utf8"));
    for (const p of ["contracts/ts/src/index.ts", "contracts/ts/src/machine-provider.ts", "contracts/agent-profiles/claude.json", "providers/src/index.ts", "providers/tsconfig.json", "contracts/ts/tsconfig.json"]) {
      expect(existsSync(join(routerRoot, "..", p)), p).toBe(true);
    }
    expect(realpathSync(join(routerRoot, "node_modules"))).toBe(realpathSync(join(REPO_ROOT, "router", "node_modules")));
    expect(existsSync(assetsDir)).toBe(true);

    const config = deriveWranglerConfig("https://localhost:18900", "localhost", { LUNAFOLD_MACHINE_PROVIDER: "local" }, routerRoot, assetsDir);
    expect(config.main).toBe(join(routerRoot, main));
    expect(String(config.main).startsWith(join(REPO_ROOT, "router"))).toBe(false);
    expect((config.assets as { directory: string }).directory).toBe(assetsDir);
    expect(config.vars).toMatchObject({ LUNAFOLD_ORIGIN: "https://localhost:18900", LUNAFOLD_RP_ID: "localhost", LUNAFOLD_MACHINE_PROVIDER: "local" });
  });
});
