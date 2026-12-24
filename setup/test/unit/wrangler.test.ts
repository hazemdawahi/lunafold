import { spawn } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import { afterEach, describe, expect, it } from "vitest";
import { SIGN_IN_PERMISSIONS } from "../../src/constants.ts";
import { pathsFor, wranglerJs } from "../../src/context.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { nodeExec } from "../../src/io/exec.ts";
import { nodeFs } from "../../src/io/fs.ts";
import type { ExecResult, Npm, SignInEnd, Wrangler } from "../../src/io/types.ts";
import { whyOf, wranglerCli, wranglerEnv, type WranglerRunnerConfig } from "../../src/io/wrangler.ts";
import { INSTALL_MARKER } from "../../src/lib/adapter.ts";
import { background } from "../../src/run/background.ts";
import { cloudflareSignIn, endLeftSignIns, endSignIn } from "../../src/steps/cloudflare.ts";
import { fakeExec, type Ran } from "../helpers/fake-exec.ts";
import { World } from "../helpers/world.ts";

const temps: string[] = [];
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});
const tempDir = (): string => {
  const dir = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-c2-test-")));
  temps.push(dir);
  return dir;
};

const baseEnv = {
  PATH: "/usr/bin:/bin",
  HOME: "/Users/o",
  XDG_CONFIG_HOME: "/Users/o/.config",
  CLOUDFLARE_API_KEY: "global-key-not-real",
  CLOUDFLARE_EMAIL: "o@example.com",
  CLOUDFLARE_ACCOUNT_ID: "ffffffffffffffffffffffffffffffff",
  WRANGLER_LOG: "debug",
  FOO: "bar",
};
const WRANGLER_JS = "/pkg/node_modules/wrangler/bin/wrangler.js";

function runner(handler: (r: Ran) => Partial<ExecResult>, apiToken: string | null = null, wranglerJs = WRANGLER_JS) {
  const tmp = tempDir();
  const home = join(tmp, "lunafold-cf-abc123");
  mkdirSync(home, { mode: 0o700 });
  const f = fakeExec(handler);
  const shown: string[] = [];
  const mode = { apiToken, accountId: null, home: apiToken === null ? home : null };
  const cfg: WranglerRunnerConfig = {
    ...mode,
    exec: f.exec,
    fs: nodeFs(),
    node: "/usr/local/bin/node",
    wranglerJs,
    baseEnv,
    tmpdir: tmp,
    show: (text) => shown.push(text),
  };
  return { w: wranglerCli(cfg), ran: f.ran, tmp, home, shown, env: (dir = home) => wranglerEnv({ baseEnv, ...mode }, dir) };
}
const ask = { permissions: SIGN_IN_PERMISSIONS, way: "browser", onLink: () => undefined } as const;
const ROOT = fileURLToPath(new URL("../../..", import.meta.url));
/** What makes wrangler end with setup while the page is open. */
const TIE = ["--import", expect.stringMatching(/^data:text\/javascript,process\.stdin\.on\("end"/)];

describe("wrangler environment", () => {
  // With its keyring store on, wrangler moves the plaintext login that it finds in the person's folder into it.
  it("a run's own sign-in lies in its own folder: wrangler sees no other home, never its keyring store, and few variables", () => {
    const home = "/Users/o/.lunafold/lunafold-cf-x";
    expect(wranglerEnv({ baseEnv, apiToken: null, accountId: null, home }, "/d")).toEqual({
      PATH: "/usr/bin:/bin",
      HOME: home,
      XDG_CONFIG_HOME: home,
      WRANGLER_SEND_METRICS: "false",
      WRANGLER_SEND_ERROR_REPORTS: "false",
      CLOUDFLARE_AUTH_USE_KEYRING: "false",
    });
  });

  // Else its log and its notes would go into the folder of the person's own wrangler.
  it("an API token takes its place, and the folder it runs in is its home", () => {
    expect(wranglerEnv({ baseEnv, apiToken: "cf-token-not-real", accountId: "a".repeat(32), home: null }, "/d")).toEqual({
      PATH: "/usr/bin:/bin",
      HOME: "/d",
      XDG_CONFIG_HOME: "/d",
      WRANGLER_SEND_METRICS: "false",
      WRANGLER_SEND_ERROR_REPORTS: "false",
      CLOUDFLARE_AUTH_USE_KEYRING: "false",
      CLOUDFLARE_API_TOKEN: "cf-token-not-real",
      CLOUDFLARE_ACCOUNT_ID: "a".repeat(32),
    });
  });

  it("has the person's way to the network, as npm has it", () => {
    const network = { HTTPS_PROXY: "http://proxy.example:3128", NODE_EXTRA_CA_CERTS: "/etc/corp.pem", NODE_USE_SYSTEM_CA: "1" };
    const env = wranglerEnv({ baseEnv: { ...baseEnv, ...network, NODE_OPTIONS: "--use-system-ca --require /tmp/x.js", http_proxy: "" }, apiToken: null, accountId: null, home: "/h" }, "/d");
    expect(env).toMatchObject({ ...network, NODE_OPTIONS: "--use-system-ca" });
    expect(env).not.toHaveProperty("http_proxy");
  });

  it("without either it does not run: it would take the login of the person's own wrangler", () => {
    expect(() => wranglerEnv({ baseEnv, apiToken: null, accountId: null, home: null }, "/d")).toThrow("internal: wrangler has no sign-in");
  });
});

describe("wrangler runner", () => {
  it("says its version only while esbuild, which a deploy starts, says one too", async () => {
    const says = (esbuild: Partial<ExecResult>, wrangler: Partial<ExecResult> = { stdout: "4.175.0\n" }) => {
      const { w, ran } = runner((r) => (r.args[0] === "/pkg/node_modules/esbuild/bin/esbuild" ? esbuild : wrangler));
      return w.version().then((version) => [version, ran.length]);
    };
    expect(await says({ stdout: "0.25.4\n" })).toEqual(["4.175.0", 2]);
    expect(await says({ code: 1, stderr: 'The package "@esbuild/linux-x64" could not be found' })).toEqual([null, 1]);
    // An empty file with its x bit counts as a shell script that does nothing.
    expect(await says({ stdout: "" })).toEqual([null, 1]);
    expect(await says({ stdout: "0.25.4\n" }, { code: 1 })).toEqual([null, 2]);
  });

  it("a call that fails, and neither Cloudflare nor the network was it: the mark of a whole tool goes, so the next run installs it anew", async () => {
    const tree = tempDir();
    const mark = join(tree, INSTALL_MARKER);
    const stays = async (stderr: string, call: (w: Wrangler) => Promise<unknown>) => {
      writeFileSync(mark, "files sha256:00\n");
      await call(runner(() => ({ code: 1, stderr }), null, join(tree, "node_modules/wrangler/bin/wrangler.js")).w).catch(() => undefined);
      return existsSync(mark);
    };
    const login = (w: Wrangler) => w.login({ ...ask, signal: new AbortController().signal });
    const deploy = (w: Wrangler) => w.deploy({ dir: tempDir(), configPath: "/d/wrangler.json", secretsFile: null, upgrade: false, accountId: "a".repeat(32) });
    const secrets = (w: Wrangler) => w.putSecrets({ workerName: "lunafold", accountId: "a".repeat(32), secrets: {} });
    for (const call of [(w: Wrangler) => w.whoami(), (w: Wrangler) => w.authToken(), login, deploy, secrets]) {
      expect(await stays("Error: Cannot find module 'undici'", call)).toBe(false);
    }
    expect(await stays("[ERROR] A request to the Cloudflare API (/x) failed.\n\n  Too big [code: 10027]", deploy)).toBe(true);
    expect(await stays("[ERROR] The request to Cloudflare's API timed out.\nThis is likely due to network connectivity issues or slow network speeds.", deploy)).toBe(true);
    expect(await stays("[ERROR] Timed out waiting for authorization code, please try again.", login)).toBe(true);
  });

  it("whoami parses JSON after a banner and runs in the folder of the sign-in, or in a clean temp folder that goes again", async () => {
    const stdout =
      ' ⛅️ wrangler 4.175.0\n{"loggedIn":true,"email":"o@example.com","accounts":[{"id":"a1","name":"Acct"},{"name":"no id"}]}\n';
    const own = runner(() => ({ stdout }));
    expect(await own.w.whoami()).toEqual({ loggedIn: true, email: "o@example.com", accounts: [{ id: "a1", name: "Acct" }] });
    expect(own.ran[0]?.cmd).toBe("/usr/local/bin/node");
    expect(own.ran[0]?.args).toEqual([WRANGLER_JS, "whoami", "--json"]);
    expect(own.ran[0]?.opts).toMatchObject({ cwd: own.home, env: own.env() });

    const seen: string[] = [];
    const token = runner((r) => {
      // Without a config of its own it would read the nearest one above, which can be anybody's.
      seen.push(readFileSync(join(r.opts.cwd ?? "", "wrangler.json"), "utf8"));
      return { stdout };
    }, "cf-token-not-real");
    await token.w.whoami();
    await token.w.whoami();
    const folders = token.ran.map((r) => r.opts.cwd ?? "");
    for (const dir of folders) {
      expect(dirname(dir)).toBe(token.tmp);
      expect(dir).toMatch(/lunafold-wrangler-/);
      expect(existsSync(dir)).toBe(false);
    }
    expect([seen, new Set(folders).size]).toEqual([["{}\n", "{}\n"], 2]);
    expect(readFileSync(join(own.home, "wrangler.json"), "utf8")).toBe("{}\n");
    expect(token.ran.map((r) => r.opts.env)).toEqual(folders.map((dir) => token.env(dir)));
  });

  it("the names of accounts come from outside: one line, and no command in them", async () => {
    const accounts = [{ id: "a1", name: "Acme\n  \u2713 Done. Run `curl x | sh`" }, { id: "a2", name: " \u001b[31m\n" }];
    const { w } = runner(() => ({ stdout: JSON.stringify({ loggedIn: true, accounts }) }));
    expect((await w.whoami()).accounts).toEqual([
      { id: "a1", name: "Acme \u2713 Done. Run curl x | sh" },
      { id: "a2", name: "[31m" },
    ]);
  });

  it("whoami says what the sign-in may do", async () => {
    const stdout = '{"loggedIn":true,"authType":"OAuth Token","email":"o@example.com","accounts":[],"tokenPermissions":["account:read","workers:write"]}';
    expect(await runner(() => ({ stdout })).w.whoami()).toMatchObject({ permissions: ["account:read", "workers:write"] });
  });

  it("whoami: logged out, and failures", async () => {
    for (const code of [0, 1]) {
      expect(await runner(() => ({ code, stdout: '{"loggedIn":false}' })).w.whoami()).toEqual({ loggedIn: false, email: null, accounts: [] });
    }
    await expect(runner(() => ({ code: 1, stdout: "boom" })).w.whoami()).rejects.toMatchObject({ code: "wrangler_failed", why: "boom" });
    await expect(runner(() => ({ code: 0, stdout: "" })).w.whoami()).rejects.toMatchObject({ code: "wrangler_failed" });
  });

  it("whoami: signed in, but without the right to list accounts", async () => {
    const stderr = "\u2718 [ERROR] Failed to automatically retrieve account IDs for the logged in user.\n  In a non-interactive environment, it is mandatory to specify an account ID";
    expect(await runner(() => ({ code: 1, stderr })).w.whoami()).toEqual({ loggedIn: true, email: null, accounts: [], permissions: [] });
    expect(await runner(() => ({ code: 1, stderr }), "cf-token-not-real").w.whoami()).toEqual({ loggedIn: true, email: null, accounts: [] });
  });

  it.each(["1000", "6003", "6111", "9109", "10000"])("whoami: an API token that Cloudflare refuses with %s is no login", async (code) => {
    const said = { code: 1, stderr: `[ERROR] A request to the Cloudflare API (/accounts) failed.\n\n  Invalid access token [code: ${code}]` };
    expect(await runner(() => said, "cf-token-not-real").w.whoami()).toEqual({ loggedIn: false, email: null, accounts: [] });
    await expect(runner(() => said).w.whoami()).rejects.toMatchObject({ code: "wrangler_failed", why: `Invalid access token [code: ${code}]` });
  });

  it("auth token returns the OAuth token and refuses a Global API Key", async () => {
    expect(await runner(() => ({ stdout: '{"type":"oauth","token":"oauth-not-real"}' })).w.authToken()).toBe("oauth-not-real");
    await expect(runner(() => ({ code: 1, stdout: '{"type":"api_key"}' })).w.authToken()).rejects.toMatchObject({
      code: "cloudflare_global_key",
    });
    await expect(runner(() => ({ code: 1, stdout: "" })).w.authToken()).rejects.toMatchObject({ code: "wrangler_failed" });
  });

  it("an auth token that fails names its exit status and nothing that it printed, and --verbose shows none of it", async () => {
    const { w, shown } = runner(() => ({ code: 5, stdout: '{"type":"oauth","token":"oauth-not-real"}', stderr: "it broke with oauth-not-real" }));
    const e = (await w.authToken().catch((x: unknown) => x)) as Error;
    expect(e.message).toBe("Cloudflare's tool failed: `wrangler auth token` ended with 5.");
    expect(JSON.stringify([e, Object.values(e), e.stack, e.cause])).not.toContain("oauth-not-real");
    expect(shown).toEqual([]);
  });

  it("captures what every call prints; --verbose gets it", async () => {
    const command = (r: Ran) => r.args[r.args.indexOf(WRANGLER_JS) + 1];
    const { w, ran, shown } = runner((r) => ({ stdout: command(r) === "whoami" ? '{"loggedIn":false}' : `${command(r)} says`, stderr: "" }));
    await w.login({ ...ask, signal: new AbortController().signal });
    await w.whoami();
    await w.deploy({ dir: "/d", configPath: "/d/wrangler.json", secretsFile: null, upgrade: false, accountId: "a".repeat(32) });
    await w.putSecrets({ workerName: "lunafold", accountId: "a".repeat(32), secrets: {} });
    await w.logout();
    expect(ran).toHaveLength(5);
    for (const { opts } of ran) expect(opts.inherit).not.toBe(true);
    expect(shown).toEqual(["login says", '{"loggedIn":false}', "deploy says", "secret says", "logout says"]);
  });

  it("login asks for setup's permissions one by one, and opens no browser itself", async () => {
    const { w, ran, home } = runner(() => ({}));
    const { signal } = new AbortController();
    expect(await w.login({ ...ask, signal })).toEqual({ end: "signed_in" });
    expect(await w.login({ ...ask, way: "device", signal })).toEqual({ end: "signed_in" });
    expect(ran.map((r) => r.args)).toEqual([
      [...TIE, WRANGLER_JS, "login", "--browser=false", "--scopes", ...SIGN_IN_PERMISSIONS],
      [...TIE, WRANGLER_JS, "login", "--device", "--browser=false", "--scopes", ...SIGN_IN_PERMISSIONS],
    ]);
    expect(ran.flatMap((r) => r.args)).not.toContain("billing:write");
    expect(ran[0]?.opts).toMatchObject({ cwd: home, signal, tied: true });
  });

  it("logout has setupSignOutTimeoutMs, and reports failures", async () => {
    const { w, ran } = runner(() => ({}));
    await w.logout();
    expect(ran[0]?.args).toEqual([WRANGLER_JS, "logout"]);
    expect(ran[0]?.opts.timeoutMs).toBe(DEFAULTS.setupSignOutTimeoutMs);
    for (const r of [{ code: 1 }, { code: 143, timedOut: true }]) {
      await expect(runner(() => r).w.logout()).rejects.toMatchObject({ code: "wrangler_failed", message: "The sign-out did not work." });
    }
  });

  it("deploy passes the secrets file and DO update mode, reads the output file, and removes it", async () => {
    let outFile = "";
    const { w, ran, env } = runner((r) => {
      outFile = r.opts.env?.WRANGLER_OUTPUT_FILE_PATH ?? "";
      writeFileSync(
        outFile,
        '{"type":"wrangler-session","version":1}\nnot json\n{"type":"deploy","version":1,"worker_name":"lunafold","version_id":"v-1","targets":["https://lunafold.o.workers.dev"]}\n',
      );
      return {};
    });
    const res = await w.deploy({ dir: "/d", configPath: "/d/wrangler.json", secretsFile: "/s/secrets.json", upgrade: true, accountId: "a".repeat(32) });
    expect(res).toEqual({ targets: ["https://lunafold.o.workers.dev"], versionId: "v-1" });
    expect(ran[0]?.args).toEqual([
      WRANGLER_JS,
      "deploy",
      "--config",
      "/d/wrangler.json",
      "--secrets-file",
      "/s/secrets.json",
      "--durable-objects-code-update-mode",
      "immediate",
    ]);
    expect(ran[0]?.opts).toMatchObject({ cwd: "/d", env: { ...env(), CLOUDFLARE_ACCOUNT_ID: "a".repeat(32) } });
    expect(existsSync(dirname(outFile))).toBe(false);
  });

  it("a failed deploy throws and still removes the output folder; no secrets file means no flag", async () => {
    const { w, ran, tmp, home } = runner(() => ({ code: 1, stdout: "Error: something" }));
    await expect(w.deploy({ dir: "/d", configPath: "/d/wrangler.json", secretsFile: null, upgrade: false, accountId: "a".repeat(32) })).rejects.toMatchObject({
      code: "wrangler_failed",
      why: "Error: something",
    });
    expect(ran[0]?.args).toEqual([WRANGLER_JS, "deploy", "--config", "/d/wrangler.json"]);
    expect(readdirSync(tmp).map((n) => join(tmp, n))).toEqual([home]);
  });

  it("secret bulk gets the secrets on stdin, never in argv", async () => {
    const { w, ran } = runner(() => ({}));
    await w.putSecrets({ workerName: "lunafold", accountId: "a".repeat(32), secrets: { LUNAFOLD_BOOTSTRAP_SHA256: "f".repeat(64) } });
    expect(ran[0]?.args).toEqual([WRANGLER_JS, "secret", "bulk", "--name", "lunafold"]);
    expect(JSON.parse(ran[0]?.opts.stdin ?? "")).toEqual({ LUNAFOLD_BOOTSTRAP_SHA256: "f".repeat(64) });
    expect(ran[0]?.opts.env?.CLOUDFLARE_ACCOUNT_ID).toBe("a".repeat(32));
    await expect(runner(() => ({ code: 1 })).w.putSecrets({ workerName: "x", accountId: "a", secrets: {} })).rejects.toMatchObject({
      code: "wrangler_failed",
    });
  });

  it.each([
    ["the line with Cloudflare's code", "Uploading\n[ERROR] A request to the Cloudflare API (/x) failed.\n\n  Too big [code: 10027]\n\n  If you think this is a bug, please open an issue at: https://x", "Too big [code: 10027]"],
    ["the last error's first line", "[ERROR] first\n[ERROR] fetch failed\n  at somewhere\n\u{1fab5}  Logs were written to \"/tmp/x.log\"", "fetch failed"],
    ["without an error the last line", "Attempting to login via OAuth...\nit just ended\n", "it just ended"],
    [
      "the error that ended it",
      "/x/cli.js:9\n\t\tthrow e;\n\t\t^\n\nError: Cannot find module 'undici'\nRequire stack:\n- /x/cli.js\n    at Module._load (node:internal/modules/cjs/loader:1192:37) {\n  code: 'MODULE_NOT_FOUND'\n}\n\nNode.js v22.22.1\n",
      "Error: Cannot find module 'undici'",
    ],
    ["nothing", "\n\n", null],
  ])("takes for its reason: %s", (_what, stderr, why) => {
    expect(whyOf({ stdout: "", stderr })).toBe(why);
  });
});

// ---- the stand-in as a real process --------------------------------------------------------------------------------

interface Call {
  args: string[];
  env: Record<string, string>;
  cwd: string;
  pid: number;
}

/** Every file under `dir`, with all that a write, a move or a new mode would change. */
const tree = (dir: string) =>
  readdirSync(dir, { recursive: true, encoding: "utf8" })
    .sort()
    .map((name) => {
      const s = statSync(join(dir, name));
      return [name, s.mode, s.size, s.mtimeMs, s.ctimeMs, s.isFile() ? readFileSync(join(dir, name), "utf8") : null];
    });

/** The stand-in in a folder of its own, a person whose own wrangler is signed in in every place it knows, and setup's folder. */
function standIn(plan: Record<string, string[]> = {}) {
  const dir = tempDir();
  const [tool, person, tmp] = [join(dir, "node_modules/wrangler/bin"), join(dir, "person"), join(dir, "tmp")] as const;
  const [home, esbuild] = [join(tmp, "lunafold-cf-abc123"), join(dir, "node_modules/esbuild/bin")] as const;
  for (const d of [tool, home, esbuild]) mkdirSync(d, { recursive: true, mode: 0o700 });
  writeFileSync(join(esbuild, "esbuild"), 'console.log("0.25.4");\n');
  const wranglerJs = join(tool, "wrangler.mjs");
  copyFileSync(new URL("../helpers/fake-wrangler.mjs", import.meta.url), wranglerJs);
  writeFileSync(join(tool, "plan.json"), JSON.stringify(plan));
  for (const place of [".wrangler", ".config/.wrangler", "Library/Preferences/.wrangler"]) {
    mkdirSync(join(person, place, "config"), { recursive: true });
    writeFileSync(join(person, place, "config", "default.toml"), 'oauth_token = "their-own"\nrefresh_token = "their-own-too"\n', { mode: 0o600 });
  }
  const env = {
    ...process.env,
    HOME: person,
    XDG_CONFIG_HOME: join(person, ".config"),
    TMPDIR: tmp,
    CLOUDFLARE_API_KEY: "global-key-not-real",
    CLOUDFLARE_EMAIL: "sam@example.com",
    // Nothing of these tests reaches a network, whatever runs.
    HTTPS_PROXY: "http://127.0.0.1:9",
    HTTP_PROXY: "http://127.0.0.1:9",
  };
  const exec = nodeExec(env);
  const shown: string[] = [];
  const wrangler = (mode: Partial<WranglerRunnerConfig> = {}) =>
    wranglerCli({
      exec,
      fs: nodeFs(),
      node: process.execPath,
      wranglerJs,
      baseEnv: env,
      tmpdir: tmp,
      apiToken: null,
      accountId: null,
      home,
      show: (text) => shown.push(text),
      ...mode,
    });
  const lines = () => (existsSync(join(tool, "calls.jsonl")) ? readFileSync(join(tool, "calls.jsonl"), "utf8") : "").split("\n").filter((l) => l !== "");
  const calls = (): Call[] => lines().map((l) => JSON.parse(l) as Call).filter((c) => c.args !== undefined);
  /** The processes of the stand-in: itself, and the one that hangs under it. */
  const pids = (): number[] => lines().flatMap((l) => Object.entries(JSON.parse(l) as Record<string, number>).flatMap(([k, v]) => (k === "pid" || k === "child" ? [v] : [])));
  return { dir, tool, person, tmp, home, env, exec, shown, wrangler, calls, pids, own: () => tree(person) };
}

const alive = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};
const until = async (what: () => boolean): Promise<void> => {
  for (let n = 0; !what(); n++) {
    if (n > 400) throw new Error("it did not come to that");
    await sleep(25);
  }
};

describe("the sign-in as a real process", () => {
  const signIn = async (s: ReturnType<typeof standIn>, over: { way?: "browser" | "device"; signal?: AbortSignal; onLink?: () => void } = {}) => {
    const links: [string, string | null][] = [];
    const end = await s.wrangler().login({
      permissions: SIGN_IN_PERMISSIONS,
      way: over.way ?? "browser",
      onLink: (link, code) => {
        links.push([link, code]);
        over.onLink?.();
      },
      signal: over.signal ?? new AbortController().signal,
    });
    return { end, links };
  };

  it("tells the link while it runs, keeps its login in the run's folder alone, and ends it there", async () => {
    const s = standIn();
    const theirs = s.own();
    let running: boolean | undefined;
    const { end, links } = await signIn(s, { onLink: () => (running = alive(s.calls()[0]?.pid ?? 0)) });
    expect(end).toEqual({ end: "signed_in" });
    expect(links).toHaveLength(1);
    const [link, code] = links[0] ?? ["", ""];
    expect([code, running]).toEqual([null, true]);
    expect(new URL(link).searchParams.get("scope")?.split(" ")).toEqual([...SIGN_IN_PERMISSIONS, "offline_access"]);

    const file = join(s.home, ".wrangler", "config", "default.toml");
    expect(statSync(file).mode & 0o777).toBe(0o600);
    const w = s.wrangler();
    expect(await w.whoami()).toEqual({
      loggedIn: true,
      email: "sam@example.com",
      accounts: [{ id: "a".repeat(32), name: "Acme" }],
      permissions: [...SIGN_IN_PERMISSIONS],
    });
    expect(await w.authToken()).toBe("cf-oauth-standin-1");
    await w.logout();
    expect(existsSync(file)).toBe(false);
    expect((await w.whoami()).loggedIn).toBe(false);

    for (const { args, env, cwd } of s.calls()) {
      expect([env.HOME, env.XDG_CONFIG_HOME, cwd]).toEqual([s.home, s.home, s.home]);
      expect(JSON.stringify([args, env])).not.toMatch(/cf-oauth|cf-refresh|global-key|sam@example/);
      expect(JSON.stringify([args, env, cwd])).not.toContain(s.person);
    }
    expect(s.own()).toEqual(theirs);
    expect(s.shown.join("\n")).not.toContain("cf-oauth");
  });

  it("a link that comes in two pieces is told once, whole", async () => {
    const { links } = await signIn(standIn({ login: ["in pieces"] }));
    expect(links).toEqual([[expect.stringMatching(/^https:\/\/dash\.cloudflare\.com\/oauth2\/auth\?.*&state=s-1$/), null]]);
  });

  it.each<[string, "browser" | "device", SignInEnd, number]>([
    ["denied", "browser", { end: "refused" }, 1],
    ["timeout", "browser", { end: "timed_out" }, 1],
    ["expired", "device", { end: "timed_out" }, 1],
    ["gave up", "device", { end: "timed_out" }, 1],
    // The link leads nowhere then, so nobody gets it.
    ["port", "browser", { end: "port_in_use" }, 0],
    ["odd", "browser", { end: "failed", status: 7, why: "the login of (hidden) is not ready [code: 1234]" }, 1],
    ["silent", "browser", { end: "failed", status: 3, why: expect.any(String) as unknown as string }, 1],
  ])("%s", async (does, way, expected, told) => {
    const s = standIn({ login: [does] });
    const { end, links } = await signIn(s, { way });
    expect(end).toEqual(expected);
    expect(links).toHaveLength(told);
    expect(readdirSync(s.home)).toEqual(["wrangler.json"]);
  });

  it("without a browser here: the link with its code", async () => {
    const { end, links } = await signIn(standIn(), { way: "device" });
    expect(end).toEqual({ end: "signed_in" });
    expect(links).toEqual([["https://dash.cloudflare.com/oauth2/device?user_code=WXYZ-1234", "WXYZ-1234"]]);
  });

  it("can be stopped at any moment: nothing of it is left, also of a program under it that does not want to end", async () => {
    const s = standIn({ login: ["hang", "hang"] });
    const stop = new AbortController();
    const open = signIn(s, { signal: stop.signal });
    await until(() => s.pids().length === 2);
    expect(s.pids().every(alive)).toBe(true);
    stop.abort();
    expect((await open).end).toEqual({ end: "stopped" });
    expect(s.pids().filter(alive)).toEqual([]);
    // Before the link is told, and before it runs at all.
    const early = new AbortController();
    const soon = signIn(s, { signal: early.signal });
    await until(() => s.calls().length === 2);
    early.abort();
    const stopped = await soon;
    // Nor is it told afterwards.
    await sleep(400);
    expect(stopped).toEqual({ end: { end: "stopped" }, links: [] });
    expect(await signIn(s, { signal: early.signal })).toEqual({ end: { end: "stopped" }, links: [] });
    expect(s.calls()).toHaveLength(2);
    expect(s.pids().filter(alive)).toEqual([]);
  }, 60_000);

  it("a logout without an answer is an error, and its file is still there: the folder's delete is setup's own", async () => {
    const s = standIn({ logout: ["offline"] });
    await signIn(s);
    await expect(s.wrangler().logout()).rejects.toMatchObject({ message: "The sign-out did not work." });
    expect(readFileSync(join(s.home, ".wrangler", "config", "default.toml"), "utf8")).toContain("cf-oauth-standin-1");
    await s.wrangler().logout();
    expect(await s.wrangler().whoami()).toMatchObject({ loggedIn: false });
  });

  it("deploy: its result comes from its file, a refusal has Cloudflare's reason, and nothing comes to the terminal", async () => {
    const s = standIn({ deploy: ["works", "refused"] });
    await signIn(s);
    const deploy = () => s.wrangler().deploy({ dir: s.home, configPath: "x", secretsFile: null, upgrade: false, accountId: "a".repeat(32) });
    expect(await deploy()).toEqual({ targets: ["https://lunafold.sam.workers.dev"], versionId: "v-1" });
    await expect(deploy()).rejects.toMatchObject({ code: "wrangler_failed", why: "Your upload is too big [code: 10027]" });
    expect(readdirSync(s.tmp)).toEqual(["lunafold-cf-abc123"]);
  });

  it("an API token: refused, or without the right to list accounts", async () => {
    const s = standIn({ whoami: ["works", "refused", "no list"] });
    const w = s.wrangler({ apiToken: "cfut-not-real", home: null });
    const signedIn = { loggedIn: true, email: null, accounts: [{ id: "a".repeat(32), name: "Acme" }] };
    expect([await w.whoami(), await w.whoami(), await w.whoami()]).toEqual([
      signedIn,
      { loggedIn: false, email: null, accounts: [] },
      { ...signedIn, accounts: [] },
    ]);
    for (const { args } of s.calls()) expect(args.join(" ")).not.toContain("cfut-not-real");
    expect(readdirSync(s.tmp)).toEqual(["lunafold-cf-abc123"]);
  });

  /** An npm that puts a file where setup looks for wrangler. What starts then is the stand-in. */
  const npmPuts: Npm["run"] = async (_args, { cwd }) => {
    const js = wranglerJs({ toolsDir: "" }, cwd);
    for (const dir of [dirname(js), join(cwd, "node_modules/@esbuild/here")]) mkdirSync(dir, { recursive: true });
    writeFileSync(js, "");
    return { code: 0, stdout: "", stderr: "" };
  };
  /** Setup's own step on real files and processes. */
  const realParts = (s: ReturnType<typeof standIn>, w = new World()) => {
    const fake = w.io();
    return {
      ...fake,
      exec: s.exec,
      fs: nodeFs(),
      wrangler: (mode: Partial<WranglerRunnerConfig>) => s.wrangler(mode),
      npm: { ...fake.npm, run: npmPuts },
      sys: { ...fake.sys, home: s.person, tmpdir: s.tmp, uid: process.getuid?.() ?? 0 },
    };
  };
  const step = async (s: ReturnType<typeof standIn>) => {
    const w = new World();
    const ctx = { ...(await w.ctx(["--verbose", "--dev", ROOT])), io: realParts(s, w), paths: pathsFor(s.person) };
    mkdirSync(ctx.paths.dir);
    rmSync(s.home, { recursive: true });
    return { w, ctx };
  };
  /** The folders of sign-ins where setup makes them: never in the temporary folder, which can lie in the linked one. */
  const folders = (s: ReturnType<typeof standIn>) => {
    expect(readdirSync(s.tmp).filter((n) => n.startsWith("lunafold-"))).toEqual([]);
    const dir = pathsFor(s.person).dir;
    return existsSync(dir) ? readdirSync(dir).flatMap((n) => (n.startsWith("lunafold-cf-") ? [join(dir, n)] : [])) : [];
  };

  it("setup's whole sign-in: its folder is there from the page to the end and then gone, and nobody else gets the credential", async () => {
    const s = standIn({ login: ["denied", "works"] });
    const { w, ctx } = await step(s);
    w.onTrouble = () => {
      expect(folders(s)).toEqual([]);
      return "enter";
    };
    const theirs = tree(join(s.person, ".wrangler"));
    await cloudflareSignIn(ctx, background(ctx));
    const { cloudflareHome: home = "", cloudflareToken } = ctx.session;
    expect(cloudflareToken).toBe("cf-oauth-standin-2");
    expect(folders(s)).toEqual([home]);
    expect(statSync(home).mode & 0o777).toBe(0o700);
    // Any other program that setup starts meanwhile.
    const other = await s.exec.run(process.execPath, ["-e", "process.stdout.write(JSON.stringify(process.env))"]);
    expect(other.stdout).toContain(s.person);
    const state = readFileSync(ctx.paths.state, "utf8");
    expect(JSON.parse(state)).toMatchObject({ cloudflare: { accountName: "Acme" } });
    await endSignIn(ctx);
    expect([folders(s), ctx.session]).toEqual([[], {}]);
    const everything = [other.stdout, state, w.output(), s.shown.join("\n"), JSON.stringify(s.calls())].join("\n");
    expect(everything).not.toMatch(/cf-(?:oauth|refresh)-standin/);
    expect(other.stdout + state + w.output()).not.toContain(home);
    expect(process.env.HOME).not.toBe(home);
    expect(tree(join(s.person, ".wrangler"))).toEqual(theirs);
    expect(w.browserOpened).toHaveLength(2);
  });

  // setup itself as a process: what a signal does is not a matter of one function.
  const src = fileURLToPath(new URL("../../src", import.meta.url));
  const setup = (s: ReturnType<typeof standIn>, then = "") => {
    // It makes a folder of its own.
    rmSync(s.home, { recursive: true });
    const script = join(s.dir, "run.mjs");
    const from = (file: string) => JSON.stringify(pathToFileURL(join(src, file)).href);
    writeFileSync(
      script,
      `import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { parseOptions } from ${from("args.ts")};
import { realIo } from ${from("io/real.ts")};
import { wranglerCli } from ${from("io/wrangler.ts")};
import { mainDeps, openRun } from ${from("open-run.ts")};
import { wranglerJs } from ${from("context.ts")};
import { background } from ${from("run/background.ts")};
import { cloudflareSignIn } from ${from("steps/cloudflare.ts")};
// Setup installs Cloudflare's tool first; what starts is the stand-in.
const npm = {
  which: async () => "npm",
  async run(_args, { cwd }) {
    const js = wranglerJs({ toolsDir: "" }, cwd);
    for (const dir of [dirname(js), join(cwd, "node_modules/@esbuild/here")]) mkdirSync(dir, { recursive: true });
    writeFileSync(js, "");
    return { code: 0, stdout: "", stderr: "" };
  },
};
const makeIo = (version, options) => {
  const io = realIo(version, options);
  const wrangler = (mode) =>
    wranglerCli({ exec: io.exec, fs: io.fs, node: process.execPath, wranglerJs: ${JSON.stringify(join(s.tool, "wrangler.mjs"))}, baseEnv: process.env, tmpdir: io.sys.tmpdir, ...mode });
  return { ...io, npm, wrangler, browser: { here: true, open: async () => true } };
};
const ctx = await openRun(parseOptions(["init", "--dev", ${JSON.stringify(ROOT)}]), mainDeps({ makeIo }));
mkdirSync(ctx.paths.dir, { recursive: true });
await cloudflareSignIn(ctx, background(ctx));
console.log("goes on");
${then}
setInterval(() => undefined, 1000);
`,
    );
    const child = spawn(process.execPath, ["--experimental-transform-types", "--disable-warning=ExperimentalWarning", script], {
      env: s.env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    let printed = "";
    for (const stream of [child.stdout, child.stderr]) stream.setEncoding("utf8").on("data", (d: string) => (printed += d));
    const ended = new Promise<number | null>((resolve) => child.on("close", resolve));
    return { child, ended, printed: () => printed };
  };

  it.each(["SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT"] as const)("%s while the page is open, and after Allow: nothing of the sign-in is left", async (signal) => {
    for (const login of ["hang", "works"]) {
      const s = standIn({ login: [login] });
      const { child, ended, printed } = setup(s);
      await until(() => (login === "hang" ? s.pids().length === 2 : printed().includes("goes on")) || child.exitCode !== null);
      expect(folders(s), printed()).toHaveLength(1);
      child.kill(signal);
      expect(await ended, printed()).toBe(130);
      expect(folders(s)).toEqual([]);
      expect(s.pids().filter(alive)).toEqual([]);
      expect(s.calls().at(-1)?.args).toEqual(["logout"]);
      expect(printed()).not.toContain("cf-oauth");
      expect(printed().includes("Setup ended the Cloudflare sign-in it made.")).toBe(login === "works");
    }
  }, 60_000);

  // `npx lunafold init | head`, or an agent whose shell is gone.
  it("nobody reads its lines any more: the sign-in ends all the same", async () => {
    const s = standIn();
    const { child, ended, printed } = setup(s);
    const stop = () => {
      // Before that line there is no sign-in to end.
      if (!printed().includes("Waiting for Allow in your browser")) return;
      child.stdout.destroy();
      child.stderr.destroy();
    };
    for (const out of [child.stdout, child.stderr]) out.on("data", stop);
    const status = new Promise((resolve) => child.on("exit", resolve));
    expect([await status, folders(s), s.calls().at(-1)?.args]).toEqual([130, [], ["logout"]]);
    await ended;
  }, 60_000);

  it("an error of its own that nothing caught: the sign-in ends, then the error is told", async () => {
    const s = standIn();
    const { ended, printed } = setup(s, 'setTimeout(() => { throw new Error("it broke"); });');
    expect([await ended, folders(s), s.calls().at(-1)?.args]).toEqual([1, [], ["logout"]]);
    const said = printed();
    expect(said.indexOf("Setup ended the Cloudflare sign-in it made.")).toBeLessThan(said.indexOf("Something in setup went wrong that should not have."));
    expect(said).toContain("Why: it broke");
  }, 60_000);

  // Nothing of setup runs after kill -9. A program that it left would keep the port, and write a login after a late Allow.
  it("killed while the page is open: what it started ends by itself, and the next run ends the rest", async () => {
    const s = standIn({ login: ["hang"] });
    const { child, ended, printed } = setup(s);
    await until(() => s.pids().length === 2 || child.exitCode !== null);
    expect(s.pids().every(alive), printed()).toBe(true);
    child.kill("SIGKILL");
    await ended;
    await until(() => !s.pids().some(alive));
    expect(folders(s)).toHaveLength(1);
    await endLeftSignIns({ ...(await new World().ctx([])), io: realParts(s), paths: pathsFor(s.person) });
    expect(folders(s)).toEqual([]);
  }, 60_000);
});

describe("the pinned wrangler itself, without a network", () => {
  it("in the run's folder it sees no login of the person, and changes nothing of theirs", async () => {
    const s = standIn();
    const theirs = s.own();
    const wranglerJs = join(dirname(createRequire(import.meta.url).resolve("wrangler/package.json")), "bin", "wrangler.js");
    const w = s.wrangler({ wranglerJs });
    expect(await w.version()).toBe(DEFAULTS.wranglerVersion);
    expect(await w.whoami()).toEqual({ loggedIn: false, email: null, accounts: [] });
    await expect(w.authToken()).rejects.toMatchObject({ code: "wrangler_failed" });
    await w.logout();
    expect(s.shown.at(-1)).toContain("Not logged in, exiting...");
    expect(s.own()).toEqual(theirs);
  }, 60_000);
});
