import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    include: ["test/**/*.test.ts"],
    testTimeout: 20000,
    // The saved screens name times: the same ones on every computer.
    env: { TZ: "UTC" },
  },
});
