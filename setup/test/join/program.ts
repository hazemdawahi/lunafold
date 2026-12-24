// `npx lunafold join` as a program of its own, for a test that sends it a signal: the real screen, the real files in a
// home of its own, a hub on this computer, and nothing else of the outside.
import { mkdirSync } from "node:fs";
import { mainDeps } from "../../src/open-run.ts";
import { runJoin } from "../../src/join/main.ts";
import { realIo } from "../../src/io/real.ts";
import { routerClient } from "../../src/io/router-client.ts";

const { HUB = "", ROOT = "", HOME = "", LINE = "" } = process.env;
mkdirSync(HOME, { recursive: true });
process.exitCode = await runJoin([LINE], {
  ...mainDeps(),
  root: ROOT,
  makeIo: (version, options) => {
    const io = realIo(version, options);
    const none = () => Promise.reject(new Error("not in this test"));
    return {
      ...io,
      router: () => routerClient((url, init) => fetch(url, init), HUB, "test"),
      downloader: { download: none },
      wrangler: () => {
        throw new Error("a line needs no Cloudflare");
      },
      // A Mac of today, also where the test runs on another system.
      sys: { ...io.sys, platform: "darwin", osRelease: "25.1.0", home: HOME },
    };
  },
});
