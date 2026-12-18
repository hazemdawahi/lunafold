import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { npmCli } from "../../src/io/tools.ts";
import { ACP_PACKAGE_DIR, ACP_VERSION, adapterProblem, lockfileKey, npmCiArgs } from "../../src/lib/adapter.ts";
import { fakeExec } from "../helpers/fake-exec.ts";
import { FakeFs } from "../helpers/fake-fs.ts";

const repo = (path: string) => readFileSync(new URL(`../../../${path}`, import.meta.url), "utf8");

describe("ACP adapter install (agents.md §2.1)", () => {
  it("runs the runner's npm ci of machine.md §1.7, with --omit=optional", () => {
    const documented = /`(npm ci --omit=dev [^`]+)`/.exec(repo("contracts/machine.md"))?.[1]?.replace(/\s+/g, " ") ?? "";
    expect(documented).toContain("--globalconfig /opt/lunafold/empty.npmrc");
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
});
