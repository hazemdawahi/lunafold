import { defineConfig } from "vitest/config";
import { files } from "./src/position.ts";

// The hostile hub (hostile/): one test for each thing that a hub in the wrong hands could try, with the real binaries behind
// a hub that lies (src/hostile-hub.ts). `make hostile` runs it. Stacks share one port range, so files run one after another.
export default defineConfig({
  test: {
    include: files("hostile"),
    setupFiles: ["./src/wakes.ts"],
    pool: "forks",
    fileParallelism: false,
    testTimeout: 180_000,
    hookTimeout: 240_000,
    teardownTimeout: 60_000,
    // The log names every test, those that wait for a part among them.
    reporters: ["verbose"],
  },
});
