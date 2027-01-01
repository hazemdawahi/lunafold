import { defineConfig } from "vitest/config";
import { files } from "./src/position.ts";

// Stacks share one port range, so test files run one after another. Scenario hooks start a router, two Go
// processes and the provider, hence the long hook timeout.
export default defineConfig({
  test: {
    include: files("test"),
    setupFiles: ["./src/wakes.ts"],
    pool: "forks",
    fileParallelism: false,
    testTimeout: 180_000,
    hookTimeout: 240_000,
    teardownTimeout: 60_000,
    // Show the scenarios' step lines and timings of passing runs too.
    silent: false,
  },
});
