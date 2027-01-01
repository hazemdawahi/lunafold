import { defineConfig } from "vitest/config";
import { files } from "./src/position.ts";

// The lanes of the nightly run (docs/integration/nightly.md): too slow or too rough for every push. Each `make lane-…`
// target names its files, and files run one after another, since their stacks share one port range.
export default defineConfig({
  test: {
    include: files("lanes"),
    setupFiles: ["./src/wakes.ts"],
    pool: "forks",
    fileParallelism: false,
    testTimeout: 300_000,
    hookTimeout: 240_000,
    teardownTimeout: 60_000,
    // The night's log names every test, the known faults among them.
    reporters: ["verbose"],
  },
});
