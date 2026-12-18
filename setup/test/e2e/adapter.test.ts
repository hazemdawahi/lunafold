// Claude's ACP adapter on the Mac (agents.md §2.1, D-111): setup installs it from the machine's lockfile with npm ci.
import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { ACP_DIR, ACP_LOCK, ACP_MANIFEST, HOME, PKG, TMP, World } from "../helpers/world.ts";

const ROOT = `${HOME}/.lunafold/agents/claude-agent-acp`;
const STAGING = `${ROOT}/.${DEFAULTS.claudeAgentAcpVersion}.partial`;
const ENTRY = `${ACP_DIR}/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js`;
const key = (lock: string) => `lockfile sha256:${createHash("sha256").update(lock).digest("hex")}\n`;

const none = (w: World) => {
  w.prompt.on(/Where should sessions continue/, "none");
  return w;
};
const leftovers = (w: World) => [...w.fs.files.keys(), ...w.fs.dirs.keys()].filter((k) => k.includes(".partial") || k.startsWith(`${TMP}/lunafold-npm-`));

describe("Claude's ACP adapter", () => {
  it("is installed where the daemon starts it, with the machine's npm ci flags and none of the owner's npm settings", async () => {
    const w = none(new World());
    w.env.npm_config_registry = "https://registry.example.com/";
    w.env.NODE_OPTIONS = "--require /tmp/x.js";
    await w.init();

    expect(w.npmRuns).toHaveLength(1);
    const run = w.npmRuns[0];
    const globalconfig = run?.args[run.args.indexOf("--globalconfig") + 1] ?? "";
    expect(globalconfig).toMatch(new RegExp(`^${TMP}/lunafold-npm-\\d{6}/empty\\.npmrc$`));
    expect(run?.args).toEqual([
      "ci", "--omit=dev", "--no-audit", "--no-fund", "--userconfig", "/dev/null", "--globalconfig", globalconfig,
      "--ignore-scripts", "--omit=optional", "--prefix", STAGING,
    ]);
    expect(run?.env).toEqual({ PATH: "/opt/homebrew/bin:/usr/bin:/bin", HOME, npm_config_cache: globalconfig.replace(/empty\.npmrc$/, "cache") });
    expect(run).toMatchObject({ cwd: STAGING, timeoutMs: DEFAULTS.claudeInstallTimeoutMs });

    expect(w.fs.text(`${ACP_DIR}/package.json`)).toBe(ACP_MANIFEST);
    expect(w.fs.text(`${ACP_DIR}/package-lock.json`)).toBe(ACP_LOCK);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(ACP_LOCK));
    expect(w.fs.files.has(ENTRY)).toBe(true);
    expect(leftovers(w)).toEqual([]);

    const out = w.output();
    expect(out).toContain("== Claude's ACP adapter");
    expect(out).toContain(
      `Installing Claude's ACP adapter ${DEFAULTS.claudeAgentAcpVersion} with npm into ~/.lunafold/agents/claude-agent-acp/${DEFAULTS.claudeAgentAcpVersion} (about 80 MB).`,
    );
    expect(out).toContain(`ok Installed Claude's ACP adapter ${DEFAULTS.claudeAgentAcpVersion}`);
    // Before the router and the daemon: a laptop that runs the daemon has it.
    expect(w.out.indexOf("== Claude's ACP adapter")).toBeLessThan(w.out.indexOf("== Router"));
  });

  it("a re-run keeps a tree whose marker matches; another lockfile or a tree without a marker is replaced", async () => {
    const w = none(new World());
    await w.init();
    const lines = w.out.length;
    await w.init();
    expect(w.npmRuns).toHaveLength(1);
    expect(w.out.slice(lines)).toContain(`Claude's ACP adapter ${DEFAULTS.claudeAgentAcpVersion} is installed in ~/.lunafold/agents/claude-agent-acp/${DEFAULTS.claudeAgentAcpVersion}.`);

    const newLock = ACP_LOCK.replace('"lockfileVersion": 3', '"lockfileVersion": 3 ');
    w.fs.writeSync(`${PKG}/assets/acp/package-lock.json`, newLock);
    w.fs.writeSync(`${ACP_DIR}/node_modules/stale.js`, "from the old lockfile");
    await w.init();
    expect(w.npmRuns).toHaveLength(2);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(newLock));
    expect(w.fs.text(`${ACP_DIR}/package-lock.json`)).toBe(newLock);
    expect(w.fs.files.has(`${ACP_DIR}/node_modules/stale.js`)).toBe(false);

    // A tree installed by hand (no marker) is replaced too.
    await w.fs.remove(`${ACP_DIR}/.lunafold-install`);
    await w.init();
    expect(w.npmRuns).toHaveLength(3);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(newLock));
    expect(leftovers(w)).toEqual([]);
  });

  it("npm failing (offline): warns how to retry, keeps the tree it had, leaves nothing half done; the re-run installs", async () => {
    const w = none(new World());
    w.fs.writeSync(`${ACP_DIR}/.lunafold-install`, "lockfile sha256:old\n");
    w.fs.writeSync(ENTRY, "old adapter");
    w.fs.writeSync(`${STAGING}/node_modules/half.js`, "an interrupted run's leftover");
    w.npmFails = 1;
    await w.init();
    const out = w.output();
    expect(out).toContain("! Claude's ACP adapter was not installed: npm ci failed (exit 1).\nnpm error code ENOTFOUND");
    expect(out).toContain("Check that npm can reach registry.npmjs.org, then re-run setup: finished steps are skipped.");
    expect(out).not.toContain("A complete log of this run"); // npm's log is in the temp cache setup deletes
    expect(out).toContain("== Done");
    expect(w.fs.text(ENTRY)).toBe("old adapter");
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe("lockfile sha256:old\n");
    expect(leftovers(w)).toEqual([]);

    await w.init();
    expect(w.npmRuns).toHaveLength(2);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(ACP_LOCK));
    expect(w.fs.text(ENTRY)).not.toBe("old adapter");
  });

  it("without npm on PATH: warns how to retry and goes on", async () => {
    const w = none(new World());
    w.npmOnPath = false;
    await w.init();
    expect(w.npmRuns).toHaveLength(0);
    expect(w.output()).toContain("! npm is not on your PATH, so Claude's ACP adapter is not installed.");
    expect(w.output()).toContain("Install Node.js 22.19 or later (it comes with npm), then re-run setup.");
    expect(w.output()).toContain("== Done");
    expect(w.fs.isDir(ROOT)).toBe(false);
  });

  it("a lockfile of another version than setup's pin leaves no tree the daemon would refuse", async () => {
    const w = none(new World());
    w.fs.writeSync(`${PKG}/assets/acp/package-lock.json`, ACP_LOCK.replaceAll(`"version": "${DEFAULTS.claudeAgentAcpVersion}"`, '"version": "0.117.0"'));
    await w.init();
    expect(w.npmRuns).toHaveLength(1);
    expect(w.output()).toContain(`npm ci finished, but it holds claude-agent-acp 0.117.0, not ${DEFAULTS.claudeAgentAcpVersion}.`);
    expect(w.fs.isDir(ROOT) && (await w.fs.readdir(ROOT)).length > 0).toBe(false);
  });

  it("dev mode installs from the checkout's machine/acp/, and says what to pass when it is missing", async () => {
    const image = `ghcr.io/hazemdawahi/lunafold-machine:dev@sha256:${"f".repeat(64)}`;
    const w = none(new World());
    await w.init(["--dev", "/src/lunafold", "--image", image]);
    expect(w.npmRuns).toHaveLength(0);
    expect(w.output()).toContain("! /src/lunafold/machine/acp has no lockfile of Claude's ACP adapter, so setup does not install it.");
    expect(w.output()).toContain("Pass the root of a Lunafold checkout to --dev, then re-run setup.");
    const lock = ACP_LOCK.replace('"lockfileVersion": 3', '"lockfileVersion": 3 ');
    w.fs.writeSync("/src/lunafold/machine/acp/package.json", ACP_MANIFEST);
    w.fs.writeSync("/src/lunafold/machine/acp/package-lock.json", lock);
    await w.init(["--dev", "/src/lunafold", "--image", image]);
    expect(w.npmRuns).toHaveLength(1);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(lock));
  });

  it("--dry-run prints the install and changes nothing", async () => {
    const w = none(new World());
    const files = new Map(w.fs.files);
    await w.init(["--dry-run"]);
    expect(w.npmRuns).toHaveLength(0);
    expect(w.fs.files).toEqual(files);
    expect(w.output()).toContain(
      `[dry run] would run \`npm ci --omit=dev --no-audit --no-fund --userconfig /dev/null --globalconfig <empty file> --ignore-scripts --omit=optional --prefix ${STAGING}\` with the lockfile in ${PKG}/assets/acp, check the adapter, write .lunafold-install and rename ${STAGING} to ${ACP_DIR}`,
    );
  });

  it("uninstall removes it with the binary; the rest of ~/.lunafold stays until --purge", async () => {
    const w = none(new World());
    await w.init();
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.prompt.asked).toContain("Remove the daemon, the hooks, the binary and Claude's ACP adapter? Your folder and the cloud copy stay.");
    expect(w.fs.isDir(`${HOME}/.lunafold/agents`)).toBe(false);
    expect(w.fs.files.has(`${HOME}/.lunafold/config.json`)).toBe(true);
    expect(w.fs.files.has(`${HOME}/.lunafold/setup-state.json`)).toBe(true);
    expect(w.output()).toContain(
      "ok Removed ~/.lunafold/bin and ~/.lunafold/agents (Claude's ACP adapter). The rest of ~/.lunafold stays: config.json, setup-state.json, the daemon's state and logs; --purge removes them.",
    );
    await w.uninstall(["--purge"]);
    expect(w.fs.isDir(`${HOME}/.lunafold`)).toBe(false);
  });
});
