import { rmSync } from "node:fs";
import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";
import { onlyAgentWords } from "../scripts/agent-words.ts";
import { HOST, POLICY } from "./policy.mjs";

// The app once more, for the address /demo/app/ and with the browser tests' hub beside it in the page (entry.ts). Its page is
// made from ../index.html, so it follows every change of the app. build.mjs says where it goes.

const at = (path: string) => fileURLToPath(new URL(path, import.meta.url));
const OUT = process.env.DEMO_OUT ?? at("../../../site/demo/app");

const NODE = JSON.stringify(at("node.ts"));
const STAND_INS = new Set(["node:crypto", "node:zlib", "ws", "xlsx"]);
const ofHub = (id = "") => id.includes("/e2e/mock/");

/** What the hub's files take from Node comes from node.ts, for them alone: the app itself uses xlsx too. */
export const standIns = (): Plugin => ({
  name: "stand-ins",
  enforce: "pre",
  resolveId(source, importer) {
    if (STAND_INS.has(source) && ofHub(importer)) return at("node.ts");
    // The app's two databases, so that nothing of them stays in the browser.
    return /\/lib\/(idb|tapsDb)(\.ts)?$/.test(source) ? at("idb.ts") : null;
  },
  transform: (code, id) => (ofHub(id) && /\bBuffer\b/.test(code) ? { code: `import { Buffer } from ${NODE};${code}`, map: null } : null),
});

/** What the page of an installed app has and this one must not: the home screen, and the theme that the website's storage keeps. */
const GONE = [/^\s*<meta name="(apple-)?mobile-web-app-.*\n/gm, /^\s*<link rel="(manifest|apple-touch-icon)".*\n/gm, /^\s*<link rel="icon".*image\/png".*\n/gm, /^\s*<!-- The theme.*\n/gm, /^\s*<script src="\/theme\.js"><\/script>\n/gm];
const FILES = ["_headers", "manifest.webmanifest", "theme.js", "icons/apple-touch-icon.png", "icons/icon-192.png", "icons/icon-512.png", "icons/icon-maskable-512.png"];

const page = (): Plugin => ({
  name: "demo-page",
  transformIndexHtml: {
    order: "pre",
    handler: (html) => {
      const swap = (from: string, to: string, all: string) => {
        if (!all.includes(from)) throw new Error(`index.html no longer has ${from}`);
        return all.replace(from, to);
      };
      const head = `<title>Lunafold simulation</title>\n    <meta name="robots" content="noindex" />\n    <meta http-equiv="Content-Security-Policy" content="${POLICY}" />`;
      const main = '<script type="module" src="/src/main.tsx">';
      return swap(main, `<script type="module" src="/demo/entry.ts"></script>\n    ${main}`, swap("<title>Lunafold</title>", head, GONE.reduce((all, gone) => all.replace(gone, ""), html)));
    },
  },
  closeBundle: () => FILES.forEach((file) => rmSync(`${OUT}/${file}`, { force: true })),
});

export default defineConfig({
  root: at(".."),
  base: "/demo/app/",
  plugins: [onlyAgentWords, standIns(), page(), react(), tailwindcss()],
  resolve: { alias: { "@": at("../src") } },
  // Where a screen shows the hub's address, it is not the website's.
  define: { "location.host": JSON.stringify(HOST), "location.origin": JSON.stringify(`https://${HOST}`) },
  build: { outDir: OUT, emptyOutDir: true, target: "es2022", assetsInlineLimit: 0, modulePreload: { polyfill: false }, sourcemap: false },
  worker: { format: "es" },
});
