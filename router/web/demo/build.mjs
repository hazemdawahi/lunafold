// Builds the folder of the demo from nothing: the page around the app as it is, and the app with its hub in app/ (vite.config.ts).
// `node demo/build.mjs` writes site/demo/. With --check it writes router/web/dist-demo/, which the checks read.
import { cpSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { build } from "vite";
import { firstFiles, folder } from "./folder.mjs";

rmSync(folder, { recursive: true, force: true });
process.env.DEMO_OUT = join(folder, "app");
await build({ configFile: join(import.meta.dirname, "vite.config.ts"), logLevel: "warn" });
cpSync(join(import.meta.dirname, "page"), folder, { recursive: true });

// The app asks for the parts of its first screen only when it runs. Named in its page, they come with it: on a slow phone line
// that is one trip less.
const page = join(folder, "app/index.html");
const html = readFileSync(page, "utf8");
const parts = firstFiles(folder).filter((file) => file.endsWith(".js") && file.startsWith("app/") && !html.includes(file));
writeFileSync(page, html.replace("  </head>", `${parts.map((file) => `    <link rel="modulepreload" crossorigin href="/demo/${file}">\n`).join("")}  </head>`));
