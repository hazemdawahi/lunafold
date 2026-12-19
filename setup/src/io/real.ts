import { randomBytes } from "node:crypto";
import { createRequire } from "node:module";
import { homedir, hostname, release, tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { userAgent } from "../contract.ts";
import { cloudflareApi } from "./cloudflare-api.ts";
import { nodeExec } from "./exec.ts";
import { flyProvider } from "./fly.ts";
import { nodeFs } from "./fs.ts";
import { consoleOutput } from "./output.ts";
import { ttyPrompter } from "./prompt.ts";
import { routerClient } from "./router-client.ts";
import { browser, claudeCli, downloader, flyctl, gh, goBuilder, icloud, launchd, lunafoldCli, npmCli, ssh } from "./tools.ts";
import type { Io } from "./types.ts";
import { wranglerCli } from "./wrangler.ts";

const goArch = (a: string) => (a === "x64" ? "amd64" : a);

export function realIo(version: string): Io {
  const env = process.env;
  const exec = nodeExec(env);
  const fs = nodeFs();
  const out = consoleOutput(process.stdout, process.stderr);
  const clock = { now: () => Date.now(), sleep: (ms: number) => new Promise<void>((r) => setTimeout(r, ms)) };
  const arch = goArch(process.arch);
  const require = createRequire(import.meta.url);
  const wranglerJs = join(dirname(require.resolve("wrangler/package.json")), "bin", "wrangler.js");
  const fetchFn = (url: string, init: RequestInit) => fetch(url, init);
  const ua = userAgent(version, "darwin", arch === "amd64" ? "amd64" : "arm64", "laptop");
  const userEnv: Record<string, string> = {};
  for (const [k, v] of Object.entries(env)) if (v !== undefined) userEnv[k] = v;
  const uid = process.getuid?.() ?? 0;
  return {
    fs,
    wrangler: ({ apiToken, accountId }) =>
      wranglerCli({ exec, fs, node: process.execPath, wranglerJs, baseEnv: env, tmpdir: tmpdir(), apiToken, accountId }),
    cloudflare: (token) => cloudflareApi(fetchFn, token),
    fly: (config) => flyProvider(config),
    flyctl: flyctl(exec),
    router: (url) => routerClient(fetchFn, url, ua),
    lunafold: lunafoldCli(exec),
    launchd: launchd(exec, uid, clock),
    ssh: ssh(exec),
    gh: gh(exec),
    claude: claudeCli(exec),
    icloud: icloud(exec),
    npm: npmCli(exec),
    go: goBuilder(exec, userEnv),
    downloader: downloader(fetchFn),
    prompt: ttyPrompter({ input: process.stdin, output: process.stdout }),
    browser: browser(exec),
    out,
    clock,
    random: { bytes: (n) => new Uint8Array(randomBytes(n)) },
    sys: {
      home: homedir(),
      tmpdir: tmpdir(),
      uid,
      platform: process.platform,
      osRelease: release(),
      arch,
      hostname: hostname(),
      cwd: process.cwd(),
      env,
      pid: process.pid,
      processAlive(pid) {
        try {
          process.kill(pid, 0);
          return true;
        } catch (e) {
          return (e as NodeJS.ErrnoException).code === "EPERM";
        }
      },
    },
  };
}
