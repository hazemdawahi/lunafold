import { defineConfig } from "vitest/config";

// The published agents with Lunafold's tools: only the workflow agent-tools.yml has them. `npx vitest run --config agents/vitest.config.ts`
export default defineConfig({
  test: {
    include: ["agents/**/*.test.ts"],
    pool: "forks",
    fileParallelism: false,
    testTimeout: 600_000,
    hookTimeout: 600_000,
    teardownTimeout: 60_000,
    silent: false,
  },
});
