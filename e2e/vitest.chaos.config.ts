import { defineConfig } from "vitest/config";
import { files } from "./src/position.ts";

// The chaos suite (docs/PLAN.md "Chaos test"): fault injection on the real binaries. Kept apart from
// vitest.config.ts so `npm test` and `make e2e` stay quick; run it with `npm run test:chaos`.
// Stacks share one port range, so files run one after another, as in the main suite.
export default defineConfig({
  test: {
    include: files("chaos", "stress"),
    setupFiles: ["./src/wakes.ts"],
    pool: "forks",
    fileParallelism: false,
    testTimeout: 300_000,
    hookTimeout: 240_000,
    teardownTimeout: 60_000,
    silent: false,
  },
});
