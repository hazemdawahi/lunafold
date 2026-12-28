import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { readdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { nodeFs, syncBatches } from "../../src/io/fs.ts";
import { npmCli } from "../../src/io/tools.ts";
import {
  ACP_PACKAGE_DIR,
  ACP_VERSION,
  adapterProblem,
  failedRequests,
  installCause,
  isVersionName,
  lockfileKey,
  networkEnv,
  npmCiArgs,
  npmEnv,
  npmFailureCause,
} from "../../src/lib/adapter.ts";
import { fakeExec } from "../helpers/fake-exec.ts";
import { FakeFs } from "../helpers/fake-fs.ts";
import { NPM_ERRORS, NPM_OFFLINE_LOG } from "../helpers/world.ts";

const repo = (path: string) => readFileSync(new URL(`../../../${path}`, import.meta.url), "utf8");

describe("ACP adapter install (agents.md §2.1)", () => {
  it("runs the runner's npm ci of machine.md §1.7, with --omit=optional", () => {
    const documented = /`(npm ci --omit=dev [^`]+)`/.exec(repo("contracts/machine.md"))?.[1]?.replace(/\s+/g, " ") ?? "";
    expect(documented).toContain("--globalconfig /opt/lunafold/empty.npmrc");
    expect(documented).toContain("--no-update-notifier"); // no registry request for npm's version, no notice in a failure
    const expected = documented
      .replace("/opt/lunafold/empty.npmrc", "/tmp/x/empty.npmrc")
      .replace("[--omit=optional]", "--omit=optional")
      .replace("<tree>", "/p/.0.118.1.partial");
    expect(["npm", ...npmCiArgs("/p/.0.118.1.partial", "/tmp/x/empty.npmrc")].join(" ")).toBe(expected);
  });

  it("the lockfile setup ships pins the adapter version the daemon looks for", () => {
    const manifest = JSON.parse(repo("machine/acp/package.json")) as { dependencies: Record<string, string> };
    const lock = JSON.parse(repo("machine/acp/package-lock.json")) as { packages: Record<string, { version?: string }> };
    expect(ACP_VERSION).toBe(DEFAULTS.claudeAgentAcpVersion);
    expect(manifest.dependencies).toEqual({ "@agentclientprotocol/claude-agent-acp": ACP_VERSION });
    expect(lock.packages[ACP_PACKAGE_DIR]?.version).toBe(ACP_VERSION);
  });

  it("keys a tree by its lockfile's SHA-256, as the runner does", () => {
    const lock = new TextEncoder().encode(repo("machine/acp/package-lock.json"));
    expect(lockfileKey(lock)).toBe(`lockfile sha256:${createHash("sha256").update(lock).digest("hex")}`);
  });

  it("a tree is complete with its entry at the pinned version", async () => {
    const fs = new FakeFs();
    expect(await adapterProblem(fs, "/t")).toBe(`${ACP_PACKAGE_DIR}/dist/index.js is missing`);
    fs.writeSync(`/t/${ACP_PACKAGE_DIR}/dist/index.js`, "x");
    expect(await adapterProblem(fs, "/t")).toBe(`it holds claude-agent-acp undefined, not ${ACP_VERSION}`);
    fs.writeSync(`/t/${ACP_PACKAGE_DIR}/package.json`, JSON.stringify({ version: ACP_VERSION }));
    expect(await adapterProblem(fs, "/t")).toBeNull();
  });

  it("npm runs with exactly the environment, folder and timeout given", async () => {
    const { exec, ran } = fakeExec(() => ({ code: 0 }), { npm: "/opt/homebrew/bin/npm" });
    const npm = npmCli(exec, new FakeFs(), "/node/lib/node_modules/npm/bin/npm-cli.js");
    expect(await npm.which()).toBe("/opt/homebrew/bin/npm");
    const opts = { env: { PATH: "/usr/bin", HOME: "/h", npm_config_cache: "/c" }, cwd: "/p", timeoutMs: 5 };
    await npm.run(["ci"], opts);
    expect(ran).toEqual([{ cmd: "/opt/homebrew/bin/npm", args: ["ci"], opts }]);
  });

  it("without an npm on the PATH the one whose npx runs setup is taken, and never pnpm, yarn or bun, which give the same variable", async () => {
    const { exec, ran } = fakeExec();
    const fs = new FakeFs();
    const mine = "/node/lib/node_modules/npm/bin/npm-cli.js";
    expect(await npmCli(exec, fs, mine).which()).toBeNull();
    fs.writeSync(mine, "#!/usr/bin/env node\n", 0o755);
    fs.writeSync("/pnpm/bin/pnpm.cjs", "#!/usr/bin/env node\n", 0o755);
    expect(await npmCli(exec, fs, "/pnpm/bin/pnpm.cjs").which()).toBeNull();
    expect(await npmCli(exec, fs).which()).toBeNull();
    expect(await npmCli(exec, fs, mine).which()).toBe(mine);
    await npmCli(exec, fs, mine).run(["ci"], { env: {}, cwd: "/p", timeoutMs: 5 });
    expect(ran.map(({ cmd }) => cmd)).toEqual([mine]);
  });

  describe("a registry that npm waits for (config.md §7)", () => {
    beforeEach(() => void vi.useFakeTimers());
    afterEach(() => void vi.useRealTimers());
    const LOG = "/c/_logs/2026-12-24T21_00_53_356Z-debug-0.log";
    const TMP = "/c/_cacache/tmp/b21a5f77";
    // Lines of npm 10.9.4, 11.21.3 and 12.2.3.
    const asks = (name: string) => `135 silly tarball no local data for ${name}@https://registry.npmjs.org/${name}/-/${name}-1.0.0.tgz. Extracting by manifest.\n`;
    const answers = (name: string) => `162 http fetch GET 200 https://registry.npmjs.org/${name}/-/${name}-1.0.0.tgz 386ms (cache miss)\n`;
    /** An npm that ends when it is stopped, or when the test says so. */
    const start = () => {
      const fs = new FakeFs();
      let end = (): void => undefined;
      const { exec } = fakeExec(
        (r) =>
          new Promise((resolve) => {
            end = () => resolve({});
            r.opts.signal?.addEventListener("abort", () => resolve({ code: 1, stopped: true }));
          }),
        { npm: "/bin/npm" },
      );
      const told: boolean[] = [];
      const run = npmCli(exec, fs).run(["ci"], { env: { npm_config_cache: "/c" }, cwd: "/p", timeoutMs: 900_000, silent: (is) => told.push(is) });
      let over = false;
      void run.then(() => (over = true));
      /** What it was told in these seconds, each word once. */
      const seconds = async (n: number) => {
        told.length = 0;
        await vi.advanceTimersByTimeAsync(n * 1000);
        return [...new Set(told)];
      };
      return { fs, run, seconds, end: () => end(), over: () => over };
    };

    it("a download that stands still is told after setupHelpAfterMs, one that grows is not, and after setupHttpTimeoutMs npm is stopped", async () => {
      const { fs, run, seconds, over } = start();
      expect(await seconds(20)).toEqual([false]);
      fs.writeSync(LOG, asks("esbuild") + answers("esbuild"));
      for (let n = 1; n <= 20; n++) {
        fs.writeSync(TMP, "x".repeat(n));
        expect(await seconds(1)).toEqual([false]);
      }
      expect(await seconds(DEFAULTS.setupHelpAfterMs / 1000 - 1)).toEqual([false]);
      expect(await seconds(2)).toEqual([true]);
      fs.writeSync(TMP, "x".repeat(21));
      expect(await seconds(1)).toEqual([false]);
      await seconds(DEFAULTS.setupHttpTimeoutMs / 1000 - 1);
      expect(over()).toBe(false);
      await seconds(2);
      expect(await run).toMatchObject({ code: 1, stopped: true });
    });

    it("a file that npm gives up is nothing that came: the registry stays silent, and npm is stopped as early", async () => {
      const { fs, run, seconds, over } = start();
      fs.writeSync(LOG, asks("esbuild") + asks("ws") + answers("esbuild"));
      fs.writeSync(TMP, "x");
      expect(await seconds(1)).toEqual([false]);
      await seconds(DEFAULTS.setupHttpTimeoutMs / 1000 - 2);
      await fs.remove(TMP);
      expect(await seconds(1)).toEqual([true]);
      expect(over()).toBe(false);
      await seconds(2);
      expect(await run).toMatchObject({ stopped: true });
    });

    it("a request without an answer counts too; what comes after the last answer is npm's own work, however long it takes", async () => {
      const { fs, run, seconds, end, over } = start();
      fs.writeSync(LOG, asks("ws") + asks("ms") + answers("ws"));
      await seconds(DEFAULTS.setupHelpAfterMs / 1000 + 1);
      expect(await seconds(1)).toEqual([true]);
      // A try that failed is no answer.
      fs.writeSync(LOG, `${asks("ws") + asks("ms") + answers("ws")}170 http fetch GET https://registry.npmjs.org/ms/-/ms-1.0.0.tgz attempt 1 failed with ETIMEDOUT\n`);
      expect(await seconds(1)).toEqual([true]);
      fs.writeSync(LOG, asks("ws") + asks("ms") + answers("ws") + answers("ms"));
      expect(await seconds(DEFAULTS.setupHttpTimeoutMs / 1000 * 5)).toEqual([false]);
      expect(over()).toBe(false);
      end();
      expect(await run).toMatchObject({ code: 0 });
      expect(await seconds(5)).toEqual([]);
    });
  });

  it("npm's environment: PATH, HOME, its cache and the owner's proxy and CA variables, none of npm's own settings", () => {
    const owner = {
      PATH: "/opt/homebrew/bin:/usr/bin",
      HOME: "/elsewhere",
      HTTPS_PROXY: "http://proxy:3128",
      https_proxy: "http://proxy:3129",
      HTTP_PROXY: "http://proxy:8080",
      http_proxy: "http://proxy:8081",
      NO_PROXY: "localhost",
      no_proxy: ".internal",
      NODE_EXTRA_CA_CERTS: "/Users/o/ca.pem",
      npm_config_proxy: "http://npm-setting:1",
      npm_config_registry: "https://registry.example.com/",
      NODE_OPTIONS: "--require /tmp/x.js",
      ALL_PROXY: "socks5://proxy:1080",
    };
    expect(npmEnv(owner, "/h", "/c")).toEqual({
      PATH: "/opt/homebrew/bin:/usr/bin",
      HOME: "/h",
      npm_config_cache: "/c",
      UV_THREADPOOL_SIZE: "16",
      HTTPS_PROXY: "http://proxy:3128",
      https_proxy: "http://proxy:3129",
      HTTP_PROXY: "http://proxy:8080",
      http_proxy: "http://proxy:8081",
      NO_PROXY: "localhost",
      no_proxy: ".internal",
      NODE_EXTRA_CA_CERTS: "/Users/o/ca.pem",
    });
    expect(npmEnv({ HTTPS_PROXY: "", no_proxy: undefined }, "/h", "/c")).toEqual({ PATH: "/usr/bin:/bin", HOME: "/h", npm_config_cache: "/c", UV_THREADPOOL_SIZE: "16" });
  });

  it("npm takes the certificates of the system when the owner's own Node does, and nothing else from NODE_OPTIONS", () => {
    const system = { NODE_USE_SYSTEM_CA: "1", SSL_CERT_FILE: "/etc/ssl/corp.pem", SSL_CERT_DIR: "/etc/ssl/certs" };
    expect(networkEnv({ ...system, NODE_OPTIONS: "--require /tmp/x.js  --use-openssl-ca --max-old-space-size=100 --use-system-ca" })).toEqual({
      ...system,
      NODE_OPTIONS: "--use-openssl-ca --use-system-ca",
    });
    expect(networkEnv({ NODE_USE_SYSTEM_CA: "", NODE_OPTIONS: "--use-system-ca-of-mine" })).toEqual({});
  });

  it.each([
    ["npm error code ENOTFOUND\nnpm error network request to https://registry.npmjs.org/ failed", "network"],
    ["npm error code ECONNRESET\nnpm error syscall read", "network"],
    ["npm error code SELF_SIGNED_CERT_IN_CHAIN", "network"],
    ["GET https://registry.npmjs.org/zod/-/zod-4.6.7.tgz attempt 1 failed with DEPTH_ZERO_SELF_SIGNED_CERT", "network"],
    ["npm error code E407\nnpm error 407 Proxy Authentication Required", "network"],
    ["npm error code E503", "network"],
    ["npm error network Socket timeout", "network"],
    ["npm error code EACCES\nnpm error syscall mkdir", "permission"],
    ["EPERM: operation not permitted, rename '/a' -> '/b'", "permission"],
    ["npm error code ENOSPC\nnpm error nospc There appears to be insufficient space on your system to finish.", "space"],
    ["EDQUOT: disk quota exceeded, write", "space"],
    ["npm error code EINTEGRITY\nnpm error sha512-AAAA integrity checksum failed", "other"],
    ["npm error code E404\nnpm error 404 Not Found", "other"],
    ["npm ci finished, but it holds claude-agent-acp 0.117.0, not 0.118.1.", "other"],
  ])("a failure %j needs %s", (text, cause) => {
    expect(installCause(text)).toBe(cause);
  });

  it.each([
    [NPM_ERRORS.offline, "network"], // npm 10.9.4 without the registry: no error code
    ["", "network"],
    [NPM_ERRORS.ENOTFOUND, "network"],
    [NPM_ERRORS.EACCES, "permission"],
    [NPM_ERRORS.ENOSPC, "space"],
    [NPM_ERRORS.EINTEGRITY, "other"],
    ["npm ERR! code E404\nnpm ERR! 404 Not Found", "other"],
  ])("npm ci printing %j failed for want of: %s", (output, cause) => {
    expect(npmFailureCause(output)).toBe(cause);
  });

  it("npm's debug log: the requests it says failed, in npm 10.9.4's words; none without a log it can read", async () => {
    const fs = new FakeFs();
    expect(await failedRequests(fs, "/c")).toEqual([]);
    fs.writeSync("/c/_logs/2026-12-18T13_56_54_913Z-debug-0.log", NPM_OFFLINE_LOG);
    fs.writeSync("/c/_logs/notes.txt", "1 http fetch GET https://example.com/ attempt 1 failed with EIO");
    expect(await failedRequests(fs, "/c")).toEqual([
      "GET https://registry.npmjs.org/zod-to-json-schema/-/zod-to-json-schema-3.25.2.tgz attempt 1 failed with ECONNREFUSED",
      "GET https://registry.npmjs.org/zod/-/zod-4.6.7.tgz attempt 1 failed with ECONNREFUSED",
      "GET https://registry.npmjs.org/content-type/-/content-type-2.1.0.tgz attempt 1 failed with ECONNREFUSED",
    ]);
    fs.fault("readText", "/c/_logs", "EACCES");
    expect(await failedRequests(fs, "/c")).toEqual([]);
  });

  it("only version folders are adapter trees", () => {
    for (const n of [ACP_VERSION, "0.117.0", "1.0.0-beta.1"]) expect(isVersionName(n)).toBe(true);
    for (const n of [`.${ACP_VERSION}.partial`, ".DS_Store", ".lock", "notes", "0.118"]) expect(isVersionName(n)).toBe(false);
  });

  it("nodeFs.syncDir fsyncs a folder after renames into it", async () => {
    const dir = mkdtempSync(join(tmpdir(), "lunafold-test-"));
    try {
      const fs = nodeFs();
      await fs.mkdir(join(dir, "a"), 0o755);
      await fs.rename(join(dir, "a"), join(dir, "b"));
      await expect(fs.syncDir(dir)).resolves.toBeUndefined();
      await expect(fs.syncDir(join(dir, "missing"))).rejects.toMatchObject({ code: "ENOENT" });
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it("nodeFs.syncTree fsyncs every file, then each folder after what it holds, the tree's root last; symlinks are left to their folder", async () => {
    const dir = mkdtempSync(join(tmpdir(), "lunafold-test-"));
    try {
      const t = join(dir, "t");
      mkdirSync(join(t, "node_modules", "a", "dist"), { recursive: true });
      mkdirSync(join(t, "node_modules", ".bin"), { recursive: true });
      writeFileSync(join(t, "package.json"), "{}");
      writeFileSync(join(t, "node_modules", "a", "package.json"), "{}");
      writeFileSync(join(t, "node_modules", "a", "dist", "index.js"), "", { mode: 0o444 });
      symlinkSync("../a/dist/index.js", join(t, "node_modules", ".bin", "a"));
      symlinkSync(join(dir, "missing"), join(t, "dangling"));
      const entries = await readdir(t, { recursive: true, withFileTypes: true });
      const sorted = syncBatches(t, entries).map((b) => [...b].sort());
      expect(sorted).toEqual([
        [join(t, "node_modules", "a", "dist", "index.js"), join(t, "node_modules", "a", "package.json"), join(t, "package.json")],
        [join(t, "node_modules", "a", "dist")],
        [join(t, "node_modules", ".bin"), join(t, "node_modules", "a")],
        [join(t, "node_modules")],
        [t],
      ]);
      const fs = nodeFs();
      await expect(fs.syncTree(t)).resolves.toBeUndefined();
      await expect(fs.syncTree(join(dir, "missing"))).rejects.toMatchObject({ code: "ENOENT" });
      expect(syncBatches(join(dir, "empty"), [])).toEqual([[], [join(dir, "empty")]]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});
