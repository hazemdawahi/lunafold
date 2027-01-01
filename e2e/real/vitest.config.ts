import { join } from "node:path";
import { defineConfig } from "vitest/config";
import { harnessEnv } from "../src/paths.ts";

// The tests of the scripts for real machines (docs/integration/real-machines.md). They run the scripts against stand-ins
// on this computer: `wrangler dev`, a pretended Cloudflare, the harness's laptop and server, and a process that stands
// still where a laptop would sleep. `make lane-real` runs them, and so does every night.
export default defineConfig({
  test: {
    include: ["real/test/**/*.test.ts"],
    // A folder of their own: they remove what they find there, and beside it a real run keeps its notes and numbers.
    // What sleeps in this version sleeps here too, as on a person's machines. Only the hub of run 1 wakes it, by itself.
    env: { LUNAFOLD_E2E_STATE_DIR: join(harnessEnv().stateDir, "t"), LUNAFOLD_E2E_AWAKE: "" },
    pool: "forks",
    fileParallelism: false,
    testTimeout: 900_000,
    hookTimeout: 240_000,
    teardownTimeout: 60_000,
    // The scripts say much to a person. Here only the words of a failed test count.
    silent: "passed-only",
  },
});
