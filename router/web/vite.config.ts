import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// The app build. The service worker is a separate classic-script build (vite.sw.config.ts) so it can live at
// /sw.js with root scope and never import shared chunks.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  // `@/…` is src/ (components.json; shadcn/ui's components import each other this way).
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2022",
    assetsInlineLimit: 0,
    modulePreload: { polyfill: false },
    sourcemap: false,
    reportCompressedSize: true,
  },
  worker: { format: "es" },
  server: { fs: { allow: ["../.."] } },
  test: {
    include: ["test/**/*.test.ts", "test/**/*.test.tsx"],
    environment: "node",
  },
});
