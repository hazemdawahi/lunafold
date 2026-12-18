import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { readdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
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
    const npm = npmCli(exec);
    expect(await npm.which()).toBe("/opt/homebrew/bin/npm");
    const opts = { env: { PATH: "/usr/bin", HOME: "/h", npm_config_cache: "/c" }, cwd: "/p", timeoutMs: 5 };
    await npm.run(["ci"], opts);
    expect(ran).toEqual([{ cmd: "npm", args: ["ci"], opts }]);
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
      HTTPS_PROXY: "http://proxy:3128",
      https_proxy: "http://proxy:3129",
      HTTP_PROXY: "http://proxy:8080",
      http_proxy: "http://proxy:8081",
      NO_PROXY: "localhost",
      no_proxy: ".internal",
      NODE_EXTRA_CA_CERTS: "/Users/o/ca.pem",
    });
    expect(npmEnv({ HTTPS_PROXY: "", no_proxy: undefined }, "/h", "/c")).toEqual({ PATH: "/usr/bin:/bin", HOME: "/h", npm_config_cache: "/c" });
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
