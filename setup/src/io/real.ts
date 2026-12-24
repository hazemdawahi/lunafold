import { randomBytes } from "node:crypto";
import { createRequire } from "node:module";
import { homedir, hostname, release, tmpdir, uptime } from "node:os";
import { dirname, join } from "node:path";
import { userAgent } from "../contract.ts";
import { cloudflareApi } from "./cloudflare-api.ts";
import { childEnv, nodeExec } from "./exec.ts";
import { fitCode } from "../lib/qr.ts";
import { platformOf } from "../platform/index.ts";
import { terminalKeys } from "../ui/keys.ts";
import { flyProvider } from "./fly.ts";
import { nodeFs } from "./fs.ts";
import { consoleOutput } from "./output.ts";
import { answered, heldFs } from "./over.ts";
import { ttyPrompter } from "./prompt.ts";
import { routerClient } from "./router-client.ts";
import { browser, downloader, flyctl, gh, goBuilder, icloud, launchd, look, lunafoldCli, npmCli, ssh } from "./tools.ts";
import type { Exec, Io, IoOptions } from "./types.ts";
import { wranglerCli } from "./wrangler.ts";

const goArch = (a: string) => (a === "x64" ? "amd64" : a);

export function realIo(version: string, { verbose = false, linked }: IoOptions = {}): Io {
  const env = process.env;
  const here = platformOf({ sys: process });
  const terminal = { input: process.stdin, output: process.stdout };
  const keys = terminalKeys(terminal);
  const programs = nodeExec(env, linked);
  const exec: Exec = {
    ...programs,
    run: (cmd, args, opts) =>
      opts?.inherit === true ? keys.lend(() => programs.run(cmd, args, opts)) : programs.run(cmd, args, opts),
  };
  const fs = heldFs(nodeFs());
  const out = consoleOutput(process.stdout, process.stderr, { verbose, fitCode });
  const clock = {
    now: () => Date.now(),
    sleep: (ms: number) => answered(() => new Promise<void>((r) => setTimeout(r, ms))),
  };
  const arch = goArch(process.arch);
  const require = createRequire(import.meta.url);
  const wranglerJs = join(dirname(require.resolve("wrangler/package.json")), "bin", "wrangler.js");
  const fetchFn = (url: string, init: RequestInit) => answered(() => fetch(url, init));
  const ua = userAgent(version, here.os, arch === "amd64" ? "amd64" : "arm64", "laptop");
  const uid = process.getuid?.() ?? 0;
  return {
    exec,
    fs,
    wrangler: (mode) =>
      wranglerCli({
        exec,
        fs,
        node: process.execPath,
        wranglerJs,
        baseEnv: env,
        tmpdir: tmpdir(),
        show: (text) => out.program("wrangler", text),
        ...mode,
      }),
    cloudflare: (token) => cloudflareApi(fetchFn, token),
    fly: (config) => flyProvider(config),
    flyctl: flyctl(exec),
    router: (url) => routerClient(fetchFn, url, ua),
    lunafold: lunafoldCli(exec),
    look: look(exec),
    launchd: launchd(exec, uid, clock),
    ssh: ssh(exec),
    gh: gh(exec),
    icloud: icloud(exec),
    npm: npmCli(exec),
    go: goBuilder(exec, childEnv(env), here.os),
    downloader: downloader(fetchFn),
    prompt: ttyPrompter({ ...terminal, keys }),
    keys,
    browser: browser({ exec, fs, home: homedir() }, env, here),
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
      bootedAt: Date.now() - uptime() * 1000,
    },
  };
}
