import { defineConfig } from "vitest/config";
import { files } from "./src/position.ts";

// Ordinary files, without an agent, Git or a project (ordinary/), with the real binaries. Stacks share one port range, so files
// run one after another. `npx vitest run --config vitest.ordinary.config.ts`
export default defineConfig({
  test: {
    include: files("ordinary"),
    pool: "forks",
    fileParallelism: false,
    testTimeout: 180_000,
    hookTimeout: 240_000,
    teardownTimeout: 60_000,
    // The log names every test, those that wait for a part among them.
    reporters: ["verbose"],
  },
});
