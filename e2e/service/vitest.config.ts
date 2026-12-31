import { defineConfig } from "vitest/config";

// One computer whose system runs the background program: `npx vitest run --config service/vitest.config.ts`. The steps build on each other.
export default defineConfig({
  test: {
    include: ["service/**/*.test.ts"],
    pool: "forks",
    fileParallelism: false,
    bail: 1,
    testTimeout: 300_000,
    hookTimeout: 600_000,
    teardownTimeout: 60_000,
    silent: false,
  },
});
