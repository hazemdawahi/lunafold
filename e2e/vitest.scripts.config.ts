import { defineConfig } from "vitest/config";
import { files } from "./src/position.ts";

// The project's own scripts for a new database (scripts/), with the real binaries. `make scripts` runs it. Stacks share one
// port range, so files run one after another.
export default defineConfig({
  test: {
    include: files("scripts"),
    pool: "forks",
    fileParallelism: false,
    testTimeout: 180_000,
    hookTimeout: 240_000,
    teardownTimeout: 60_000,
    // The log names every test, those that wait for a part among them.
    reporters: ["verbose"],
  },
});
