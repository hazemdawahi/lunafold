import { existsSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { nodeFs } from "../../src/io/fs.ts";
import { wranglerCli, wranglerEnv, type WranglerRunnerConfig } from "../../src/io/wrangler.ts";
import { fakeExec, type Ran } from "../helpers/fake-exec.ts";

const temps: string[] = [];
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});

const baseEnv = {
  PATH: "/usr/bin:/bin",
  HOME: "/Users/o",
  CLOUDFLARE_API_KEY: "global-key-not-real",
  CLOUDFLARE_EMAIL: "o@example.com",
  CLOUDFLARE_ACCOUNT_ID: "ffffffffffffffffffffffffffffffff",
  WRANGLER_LOG: "debug",
  FOO: "bar",
};
const WRANGLER_JS = "/pkg/node_modules/wrangler/bin/wrangler.js";

function runner(handler: (r: Ran) => { code?: number; stdout?: string; stderr?: string }, apiToken: string | null = null) {
  const tmp = mkdtempSync(join(tmpdir(), "lunafold-c2-test-"));
  temps.push(tmp);
  const f = fakeExec(handler);
  const cfg: WranglerRunnerConfig = { exec: f.exec, fs: nodeFs(), node: "/usr/local/bin/node", wranglerJs: WRANGLER_JS, baseEnv, tmpdir: tmp, apiToken, accountId: null };
  return { w: wranglerCli(cfg), ran: f.ran, tmp };
}

describe("wrangler environment", () => {
  it("passes only allowlisted variables, turns metrics off and uses the keyring for the OAuth login", () => {
    expect(wranglerEnv({ baseEnv, apiToken: null, accountId: null })).toEqual({
      PATH: "/usr/bin:/bin",
      HOME: "/Users/o",
      WRANGLER_SEND_METRICS: "false",
      CLOUDFLARE_AUTH_USE_KEYRING: "true",
    });
    expect(wranglerEnv({ baseEnv, apiToken: "cf-token-not-real", accountId: "a".repeat(32) })).toEqual({
      PATH: "/usr/bin:/bin",
      HOME: "/Users/o",
      WRANGLER_SEND_METRICS: "false",
      CLOUDFLARE_API_TOKEN: "cf-token-not-real",
      CLOUDFLARE_ACCOUNT_ID: "a".repeat(32),
    });
  });
});

describe("wrangler runner", () => {
  it("whoami parses JSON after a banner and runs in a clean temp folder", async () => {
    const { w, ran, tmp } = runner(() => ({
      stdout: ' ⛅️ wrangler 4.175.0\n{"loggedIn":true,"email":"o@example.com","accounts":[{"id":"a1","name":"Acct"},{"name":"no id"}]}\n',
    }));
    expect(await w.whoami()).toEqual({ loggedIn: true, email: "o@example.com", accounts: [{ id: "a1", name: "Acct" }] });
    await w.whoami();
    expect(ran[0]?.cmd).toBe("/usr/local/bin/node");
    expect(ran[0]?.args).toEqual([WRANGLER_JS, "whoami", "--json"]);
    expect(dirname(ran[0]?.opts.cwd ?? "")).toBe(tmp);
    expect(ran[0]?.opts.cwd).toMatch(/lunafold-wrangler-/);
    expect(ran[1]?.opts.cwd).toBe(ran[0]?.opts.cwd);
    expect(ran[0]?.opts.env).toEqual(wranglerEnv({ baseEnv, apiToken: null, accountId: null }));
  });

  it("whoami reports when wrangler moved a plaintext login into its keyring store", async () => {
    const stdout = '{"loggedIn":true,"email":"o@example.com","accounts":[]}';
    const stderr =
      "▲ [WARNING] Migrated credentials from /Users/o/Library/Preferences/.wrangler/config/default.toml into /Users/o/Library/Preferences/.wrangler/config/default.toml.enc (key in macOS Keychain). The plaintext file has been deleted.\n";
    expect(await runner(() => ({ stdout, stderr })).w.whoami()).toMatchObject({ loggedIn: true, migratedPlaintextLogin: true });
    expect(await runner(() => ({ stdout })).w.whoami()).not.toHaveProperty("migratedPlaintextLogin");
  });

  it("whoami: logged out, and failures", async () => {
    expect(await runner(() => ({ stdout: '{"loggedIn":false}' })).w.whoami()).toEqual({ loggedIn: false, email: null, accounts: [] });
    await expect(runner(() => ({ code: 1, stdout: "boom" })).w.whoami()).rejects.toMatchObject({ code: "wrangler_failed" });
  });

  it("auth token returns the OAuth token and refuses a Global API Key", async () => {
    expect(await runner(() => ({ stdout: '{"type":"oauth","token":"oauth-not-real"}' })).w.authToken()).toBe("oauth-not-real");
    await expect(runner(() => ({ code: 1, stdout: '{"type":"api_key"}' })).w.authToken()).rejects.toMatchObject({
      code: "cloudflare_global_key",
    });
    await expect(runner(() => ({ code: 1, stdout: "" })).w.authToken()).rejects.toMatchObject({ code: "wrangler_failed" });
  });

  it("login is interactive; logout reports failures", async () => {
    const { w, ran } = runner(() => ({}));
    await w.login();
    expect(ran[0]?.opts.inherit).toBe(true);
    await expect(runner(() => ({ code: 1 })).w.logout()).rejects.toMatchObject({ code: "wrangler_failed" });
  });

  it("deploy passes the secrets file and DO update mode, reads the output file, and removes it", async () => {
    let outFile = "";
    const { w, ran } = runner((r) => {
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
    expect(ran[0]?.opts).toMatchObject({ cwd: "/d", inherit: true, env: { CLOUDFLARE_ACCOUNT_ID: "a".repeat(32) } });
    expect(existsSync(dirname(outFile))).toBe(false);
  });

  it("a failed deploy throws and still removes the output folder; no secrets file means no flag", async () => {
    const { w, ran, tmp } = runner(() => ({ code: 1, stdout: "Error: something" }));
    await expect(w.deploy({ dir: "/d", configPath: "/d/wrangler.json", secretsFile: null, upgrade: false, accountId: "a".repeat(32) })).rejects.toMatchObject({
      code: "wrangler_failed",
    });
    expect(ran[0]?.args).toEqual([WRANGLER_JS, "deploy", "--config", "/d/wrangler.json"]);
    expect(readdirSync(tmp)).toEqual([]);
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
});
