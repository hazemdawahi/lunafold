import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    // The others are about a Mac and Linux: they start sh and look at the modes of files. The fake PC runs everywhere.
    include: process.platform === "win32" ? ["test/windows/*.test.ts", "test/unit/windows.test.ts", "test/unit/hand-over.test.ts"] : ["test/**/*.test.ts"],
    testTimeout: 20000,
    // The saved screens name times: the same ones on every computer.
    env: { TZ: "UTC" },
  },
});
