import { defineConfig } from "vite";

// Service worker: one self-contained classic script at dist/sw.js (scope "/", covers /share-target).
export default defineConfig({
  publicDir: false,
  build: {
    outDir: "dist",
    emptyOutDir: false,
    target: "es2022",
    sourcemap: false,
    lib: {
      entry: "src/sw/sw.ts",
      formats: ["iife"],
      name: "lunafoldSw",
      fileName: () => "sw.js",
    },
  },
});
