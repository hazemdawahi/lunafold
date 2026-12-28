import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";
import { onlyAgentWords } from "./scripts/agent-words.ts";
import { importWhenAllIsThere } from "./scripts/files-first.ts";
import { onlyOwnClasses } from "./scripts/own-classes.ts";
import { onlyOwnLexer } from "./scripts/own-lexer.ts";
import { onlyOwnNumbers } from "./scripts/own-numbers.ts";

const at = (path: string) => fileURLToPath(new URL(path, import.meta.url));

// The app build. The service worker is a separate classic-script build (vite.sw.config.ts) so it can live at
// /sw.js with root scope and never import shared chunks.
export default defineConfig({
  plugins: [onlyOwnNumbers(at("./src"), at("../../contracts/ts/src")), onlyAgentWords, onlyOwnClasses(at("./src")), onlyOwnLexer, importWhenAllIsThere, react(), tailwindcss()],
  // `@/…` is src/ (components.json; shadcn/ui's components import each other this way).
  resolve: { alias: { "@": at("./src") } },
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
    setupFiles: ["test/helpers/ours.ts"],
  },
});
