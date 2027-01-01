import { tmpdir } from "node:os";
import { join } from "node:path";
import { defineConfig } from "vitest/config";

// The day of a PC: one long scenario, whose steps build on each other. `npx vitest run --config windows/vitest.config.ts`
export default defineConfig({
  cacheDir: join(tmpdir(), "lunafold-pc-vitest"), // an ordinary user may not write beside the sources
  test: {
    include: ["windows/**/*.test.ts"],
    setupFiles: ["./src/wakes.ts"],
    pool: "forks",
    fileParallelism: false,
    bail: 1,
    testTimeout: 300_000,
    hookTimeout: 600_000,
    teardownTimeout: 60_000,
    silent: false,
  },
});
