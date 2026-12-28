// Claude's ACP adapter on the Mac (agents.md §2.1, D-111): setup installs it from the machine's lockfile with npm ci.
import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { parseOptions } from "../../src/args.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { INSTALL_HINTS } from "../../src/lib/adapter.ts";
import { runAdapter } from "../../src/steps/init.ts";
import { ACP_DIR, ACP_LOCK, ACP_MANIFEST, HOME, INSTALL_SH, PKG, TMP, World } from "../helpers/world.ts";

const V = DEFAULTS.claudeAgentAcpVersion;
const ROOT = `${HOME}/.lunafold/agents/claude-agent-acp`;
const STAGING = `${ROOT}/.${DEFAULTS.claudeAgentAcpVersion}.partial`;
const ENTRY = `${ACP_DIR}/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js`;
const STATE = `${HOME}/.lunafold/setup-state.json`;
const key = (lock: string) => `lockfile sha256:${createHash("sha256").update(lock).digest("hex")}\n`;
const RETRY = "then run `npx lunafold init --adapter`.";
const addTree = (w: World, v: string) => w.fs.writeSync(`${ROOT}/${v}/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js`, `adapter ${v}`);
/** setup-state.json's record of the versions a running daemon may use, for the binary installed now. */
const inUse = (w: World, ...versions: string[]) => ({ binary: (w.state().binary as { sha256: string }).sha256, versions });

/** What the work behind the screen said: `--verbose` shows it, and `init --adapter` says it aloud. */
const behind = (w: World) => w.screen.programs.map(({ text }) => text);
const MISSING = "(almost full) Claude Code's part for sessions from your dashboard is missing.";
const SEE_WHY = "Next: run `npx lunafold init --adapter`. It says what is in the way.";
const leftovers = (w: World) => [...w.fs.files.keys(), ...w.fs.dirs.keys()].filter((k) => k.includes(".partial") || k.startsWith(`${TMP}/lunafold-npm-`));

describe("Claude's ACP adapter", () => {
  it("is installed where the daemon starts it, with the machine's npm ci flags, the owner's proxy and none of the owner's npm settings", async () => {
    const w = new World();
    w.env.npm_config_registry = "https://registry.example.com/";
    w.env.npm_config_https_proxy = "http://npm-setting.example:8080";
    w.env.NODE_OPTIONS = "--require /tmp/x.js";
    w.env.HTTPS_PROXY = "http://proxy.example:3128";
    w.env.no_proxy = "localhost,.internal";
    w.env.NODE_EXTRA_CA_CERTS = `${HOME}/corp-ca.pem`;
    w.env.http_proxy = "";
    await w.init();

    expect(w.npmRuns).toHaveLength(1);
    const run = w.npmRuns[0];
    const globalconfig = run?.args[run.args.indexOf("--globalconfig") + 1] ?? "";
    expect(globalconfig).toMatch(new RegExp(`^${TMP}/lunafold-npm-\\d{6}/empty\\.npmrc$`));
    expect(run?.args).toEqual([
      "ci", "--omit=dev", "--no-audit", "--no-fund", "--no-update-notifier", "--userconfig", "/dev/null", "--globalconfig", globalconfig,
      "--ignore-scripts", "--omit=optional", "--prefix", STAGING,
    ]);
    expect(run?.env).toEqual({
      PATH: "/opt/homebrew/bin:/usr/bin:/bin",
      HOME,
      npm_config_cache: globalconfig.replace(/empty\.npmrc$/, "cache"),
      UV_THREADPOOL_SIZE: "16",
      HTTPS_PROXY: "http://proxy.example:3128",
      no_proxy: "localhost,.internal",
      NODE_EXTRA_CA_CERTS: `${HOME}/corp-ca.pem`,
    });
    expect(run).toMatchObject({ cwd: STAGING, timeoutMs: DEFAULTS.claudeInstallTimeoutMs });

    expect(w.fs.text(`${ACP_DIR}/package.json`)).toBe(ACP_MANIFEST);
    expect(w.fs.text(`${ACP_DIR}/package-lock.json`)).toBe(ACP_LOCK);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(ACP_LOCK));
    expect(w.fs.files.has(ENTRY)).toBe(true);
    expect(leftovers(w)).toEqual([]);

    const out = behind(w).join("\n");
    expect(out).toContain("Claude Code's part\n");
    expect(out).toContain(
      `Installing Claude Code's part ${DEFAULTS.claudeAgentAcpVersion} with npm into ~/.lunafold/agents/claude-agent-acp/${DEFAULTS.claudeAgentAcpVersion} (about 80 MB).`,
    );
    expect(out).toContain(`Installed Claude Code's part ${DEFAULTS.claudeAgentAcpVersion}`);
    // It goes on behind the screen, and the last line waits for it.
    expect(w.output()).not.toContain("adapter");
    expect(w.output()).toContain("(full) setup is done.");
  });

  it("a re-run keeps a tree whose marker matches; another lockfile or a tree without a marker is replaced", async () => {
    const w = new World();
    await w.init();
    const lines = behind(w).length;
    await w.init();
    expect(w.npmRuns).toHaveLength(1);
    expect(behind(w).slice(lines)).toContain(`Claude Code's part ${DEFAULTS.claudeAgentAcpVersion} is installed in ~/.lunafold/agents/claude-agent-acp/${DEFAULTS.claudeAgentAcpVersion}.`);

    const newLock = ACP_LOCK.replace('"lockfileVersion": 3', '"lockfileVersion": 3 ');
    w.fs.writeSync(`${PKG}/assets/acp/package-lock.json`, newLock);
    w.fs.writeSync(`${ACP_DIR}/node_modules/stale.js`, "from the old lockfile");
    await w.init();
    expect(w.npmRuns).toHaveLength(2);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(newLock));
    expect(w.fs.text(`${ACP_DIR}/package-lock.json`)).toBe(newLock);
    expect(w.fs.files.has(`${ACP_DIR}/node_modules/stale.js`)).toBe(false);
    // Every file and folder of the new tree is on disk before the renames, and the swap (the folder's fsync) before the
    // old tree is deleted.
    const old = `${ROOT}/.${DEFAULTS.claudeAgentAcpVersion}.old.partial`;
    expect(w.fs.ops.filter((o) => o.includes(ROOT)).slice(-5)).toEqual([
      `syncTree ${STAGING}`,
      `rename ${ACP_DIR} ${old}`,
      `rename ${STAGING} ${ACP_DIR}`,
      `syncDir ${ROOT}`,
      `remove ${old}`,
    ]);

    // A tree installed by hand (no marker) is replaced too.
    await w.fs.remove(`${ACP_DIR}/.lunafold-install`);
    await w.init();
    expect(w.npmRuns).toHaveLength(3);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(newLock));
    expect(leftovers(w)).toEqual([]);
  });

  it("npm failing offline (npm 10.9.4 prints no error code): the network hint and the request its log says failed, keeps the tree it had, leaves nothing half done; the re-run installs", async () => {
    const w = new World();
    w.fs.writeSync(`${ACP_DIR}/.lunafold-install`, "lockfile sha256:old\n");
    w.fs.writeSync(ENTRY, "old adapter");
    w.fs.writeSync(`${STAGING}/node_modules/half.js`, "an interrupted run's leftover");
    w.npmFails = 2;
    await w.init();
    const out = behind(w).join("\n");
    expect(out).toContain(
      "Claude Code's part was not installed: npm ci failed (exit 1).\nnpm error Exit handler never called!\nnpm error This is an error with npm itself. Please report this error at:\nnpm error   <https://github.com/npm/cli/issues>\nnpm's log: GET https://registry.npmjs.org/content-type/-/content-type-2.1.0.tgz attempt 1 failed with ECONNREFUSED\nWithout it, sessions that you start from your dashboard do not run on this Mac.\n",
    );
    expect(out).toContain(
      `do not run on this Mac.\nCheck that npm can reach registry.npmjs.org (behind a proxy, set HTTPS_PROXY, and NODE_EXTRA_CA_CERTS for its certificate), ${RETRY}`,
    );
    expect(out).not.toContain("A complete log of this run"); // npm's log is in the temp cache setup deletes
    expect(out).not.toContain("npm notice"); // no update check: its notice would end what the failure shows
    expect(w.output()).toContain(MISSING);
    expect(w.output()).toContain(SEE_WHY);
    expect(w.fs.text(ENTRY)).toBe("old adapter");
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe("lockfile sha256:old\n");
    expect(leftovers(w)).toEqual([]);

    await w.init();
    expect(w.npmRuns).toHaveLength(3);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(ACP_LOCK));
    expect(w.fs.text(ENTRY)).not.toBe("old adapter");
  });

  it.each([
    ["ENOTFOUND", "npm ci failed (exit 1).\nnpm error code ENOTFOUND", INSTALL_HINTS.network],
    ["EACCES", "npm ci failed (exit 1).\nnpm error code EACCES", "Check that you own ~/.lunafold/agents and everything in it (a run with sudo leaves files that belong to root)"],
    ["ENOSPC", "npm ci failed (exit 1).\nnpm error code ENOSPC", "Free some disk space (the adapter takes about 80 MB)"],
    ["EINTEGRITY", "npm ci failed (exit 1).\nnpm error code EINTEGRITY", "Fix the error above"],
    ["timeout", `npm ci did not finish within ${DEFAULTS.claudeInstallTimeoutMs / 60_000} minutes.`, INSTALL_HINTS.network],
  ] as const)("npm failing with %s: the hint is for that cause", async (error, why, hint) => {
    const w = new World();
    w.npmFails = 1;
    w.npmError = error;
    await w.init();
    const out = behind(w).join("\n");
    expect(out).toContain(`Claude Code's part was not installed: ${why}`);
    expect(out).toContain(`do not run on this Mac.\n${hint}, ${RETRY}`);
    expect(out.includes("registry.npmjs.org")).toBe(hint === INSTALL_HINTS.network);
    expect(out).not.toContain("npm's log:"); // no request failed
    expect(w.output()).toContain("(full) setup is done."); // the second try installed it
    expect(leftovers(w)).toEqual([]);
  });

  it.each([
    // In setup's package (npx's cache), not in ~/.lunafold/agents.
    ["the lockfile cannot be read", "readBytes", `${PKG}/assets/acp/package-lock.json`, "EACCES", `Check that you can read ${PKG}/assets/acp`],
    ["the installed tree cannot be read", "readText", ACP_DIR, "EACCES", INSTALL_HINTS.permission],
    ["its folder cannot be created", "mkdir", ROOT, "EPERM", INSTALL_HINTS.permission],
    ["the disk is full", "writeFileAtomic", STAGING, "ENOSPC", INSTALL_HINTS.space],
  ] as const)("%s: warns with the hint for it and goes on", async (_, method, path, code, hint) => {
    const w = new World();
    w.fs.fault(method, path, code);
    await w.init();
    const out = behind(w).join("\n");
    expect(out).toContain(`Claude Code's part was not installed: ${code}: ${method} '${path}`);
    expect(out).toContain(`do not run on this Mac.\n${hint}, ${RETRY}`);
    expect(w.output()).toContain(MISSING);
    expect(w.output()).toContain(SEE_WHY);
    expect(w.npmRuns).toHaveLength(0);
    expect(leftovers(w)).toEqual([]);
  });

  it("removes a version once no daemon may run it: at a run after setup restarted the daemon with another", async () => {
    const w = new World();
    const tree = (v: string) => addTree(w, v);
    tree("0.116.0");
    await w.init(); // setup never started the daemon: what it may run is unknown, so nothing goes
    expect(w.fs.isDir(`${ROOT}/0.116.0`)).toBe(true);
    expect(w.state().adapterVersionsInUse).toEqual(inUse(w, V)); // it has now

    // An earlier setup (one that keeps the record) last started the daemon, with 0.117.0, and this run does not restart it.
    tree("0.117.0");
    w.fs.writeSync(STATE, JSON.stringify({ ...w.state(), adapterVersionsInUse: inUse(w, "0.117.0") }));
    const lines = behind(w).length;
    await w.init();
    expect(behind(w).slice(lines)).toContain("Removed Claude Code's part 0.116.0 from ~/.lunafold/agents/claude-agent-acp: nothing here runs it any more.");
    expect(w.fs.ops).toContain(`rename ${ROOT}/0.116.0 ${ROOT}/.0.116.0.partial`); // a kill leaves no tree under its name
    expect(w.fs.isDir(`${ROOT}/0.117.0`)).toBe(true);
    expect(w.state().adapterVersionsInUse).toEqual(inUse(w, "0.117.0", V)); // launchd may start the installed binary too

    tree("0.115.0");
    w.loaded.clear(); // the daemon is not running: this run starts it with this version, after which 0.117.0 is unused
    await w.init();
    expect(w.fs.isDir(`${ROOT}/0.115.0`)).toBe(false);
    expect(w.fs.isDir(`${ROOT}/0.117.0`)).toBe(true);
    expect(w.state().adapterVersionsInUse).toEqual(inUse(w, V));
    await w.init();
    expect(await w.fs.readdir(ROOT)).toEqual([V]);
    expect(leftovers(w)).toEqual([]);
  });

  it("a binary from a setup that keeps no record, which may have restarted the daemon with it: nothing goes until setup restarts the daemon", async () => {
    const w = new World();
    await w.init();
    addTree(w, "0.117.0");
    // That setup installed its binary (whose daemon runs adapter 0.117.0) and restarted the daemon; the record stayed.
    const s = w.state() as { binary: Record<string, unknown>; done: Record<string, unknown> };
    w.fs.writeSync(STATE, JSON.stringify({ ...s, binary: { ...s.binary, sha256: "0".repeat(64) }, done: { ...s.done, launchd: w.t } }));
    const restarts = w.launchdBootstraps;
    await w.init(); // installs this binary, then restarts the daemon with it
    expect(w.launchdBootstraps).toBe(restarts + 1);
    expect(w.fs.isDir(`${ROOT}/0.117.0`)).toBe(true);
    expect(w.state().adapterVersionsInUse).toEqual(inUse(w, V));
    await w.init();
    expect(await w.fs.readdir(ROOT)).toEqual([V]);
  });

  it("a removal that fails leaves a leftover: each run warns about it, and removes it once it can", async () => {
    const w = new World();
    await w.init();
    addTree(w, "0.116.0");
    const gone = `${ROOT}/.0.116.0.partial`;
    w.fs.fault("remove", gone, "EACCES"); // files of root's in it (a run with sudo)
    for (let run = 0; run < 2; run++) {
      const lines = behind(w).length;
      await w.init();
      expect(behind(w).slice(lines)).toContain(
        `An old copy of Claude Code's part in ~/.lunafold/agents/claude-agent-acp was not removed: EACCES: remove '${gone}'\n${INSTALL_HINTS.permission}, ${RETRY}`,
      );
      expect(w.fs.isDir(gone)).toBe(true);
      expect(w.fs.isDir(`${ROOT}/0.116.0`)).toBe(false);
    }
    w.fs.faults.clear(); // the owner took them back
    await w.init();
    expect(await w.fs.readdir(ROOT)).toEqual([V]);
    expect(leftovers(w)).toEqual([]);
  });

  it("the tree npm wrote is fsynced, marker included, before it takes the version's name; a failed fsync keeps the tree that was there", async () => {
    const w = new World();
    await w.init();
    const old = `${ROOT}/.${V}.old.partial`;
    expect(w.fs.ops.filter((o) => o.includes(ROOT)).slice(-4)).toEqual([`syncTree ${STAGING}`, `rename ${STAGING} ${ACP_DIR}`, `syncDir ${ROOT}`, `remove ${old}`]);
    expect(w.fs.synced.get(STAGING)).toEqual(
      expect.arrayContaining([
        `${STAGING}/.lunafold-install`,
        `${STAGING}/package-lock.json`,
        `${STAGING}/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js`,
      ]),
    );

    const w2 = new World();
    w2.fs.writeSync(`${ACP_DIR}/.lunafold-install`, "lockfile sha256:old\n");
    w2.fs.writeSync(ENTRY, "old adapter");
    w2.fs.fault("syncTree", STAGING, "EIO");
    await w2.init();
    expect(behind(w2).join("\n")).toContain(`Claude Code's part was not installed: EIO: syncTree '${STAGING}'\n`);
    expect(w2.fs.ops.filter((o) => o.startsWith("rename") && o.includes(ROOT))).toEqual([]);
    expect(w2.fs.text(ENTRY)).toBe("old adapter");
    expect(w2.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe("lockfile sha256:old\n");
    expect(leftovers(w2)).toEqual([]);
  });

  it("a failure once the new tree is in place: reported as installed, and the tree it replaced goes at the next run", async () => {
    const w = new World();
    w.fs.writeSync(`${ACP_DIR}/.lunafold-install`, "lockfile sha256:old\n");
    w.fs.writeSync(ENTRY, "old adapter");
    w.fs.fault("syncDir", ROOT, "EIO");
    await w.init();
    const out = behind(w).join("\n");
    expect(out).toContain(`Installed Claude Code's part ${V} in ~/.lunafold/agents/claude-agent-acp/${V}.`);
    expect(out).toContain(
      `The old copy of Claude Code's part, ~/.lunafold/agents/claude-agent-acp/.${V}.old.partial, was not removed: EIO: syncDir '${ROOT}'\n${INSTALL_HINTS.other}, ${RETRY}`,
    );
    expect(out).not.toContain("was not installed");
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(ACP_LOCK));
    expect(w.fs.text(`${ROOT}/.${V}.old.partial/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js`)).toBe("old adapter");
    w.fs.faults.clear();
    await w.init();
    expect(w.npmRuns).toHaveLength(1);
    expect(leftovers(w)).toEqual([]);
  });

  it("without npm on PATH: warns how to retry and goes on", async () => {
    // Without npm and without Cloudflare's tool there is no hub (cloudflare-tool.test.ts).
    const w = await new World().haveTool();
    w.npmOnPath = false;
    await w.init();
    expect(w.npmRuns).toHaveLength(0);
    expect(behind(w).join("\n")).toContain("npm is not on your PATH, so Claude Code's part is not installed.");
    expect(behind(w).join("\n")).toContain("Install Node from nodejs.org, it comes with npm, then run `npx lunafold init --adapter`.");
    expect(w.output()).toContain(MISSING);
    expect(w.output()).toContain("Next: install Node from nodejs.org, it comes with npm. Then run `npx lunafold init --adapter`.");
    expect(w.fs.isDir(ROOT)).toBe(false);
  });

  it("a lockfile of another version than setup's pin leaves no tree the daemon would refuse", async () => {
    const w = new World();
    w.fs.writeSync(`${PKG}/assets/acp/package-lock.json`, ACP_LOCK.replaceAll(`"version": "${DEFAULTS.claudeAgentAcpVersion}"`, '"version": "0.117.0"'));
    await w.init();
    expect(w.npmRuns).toHaveLength(2); // tried twice
    expect(w.output()).toContain(MISSING);
    expect(behind(w).join("\n")).toContain(`npm ci finished, but it holds claude-agent-acp 0.117.0, not ${DEFAULTS.claudeAgentAcpVersion}.`);
    expect(w.fs.isDir(ROOT) && (await w.fs.readdir(ROOT)).length > 0).toBe(false);
  });

  it("dev mode installs from the checkout's machine/acp/, and says what to pass when it is missing", async () => {
    const image = `ghcr.io/hazemdawahi/lunafold-machine:dev@sha256:${"f".repeat(64)}`;
    const w = new World();
    w.fs.writeSync("/src/lunafold/deploy/install.sh", INSTALL_SH);
    await w.init(["--dev", "/src/lunafold", "--image", image]);
    expect(w.npmRuns).toHaveLength(0);
    expect(behind(w).join("\n")).toContain("/src/lunafold/machine/acp has no lockfile of Claude Code's part, so setup does not install it.");
    expect(behind(w).join("\n")).toContain("Pass the root of a Lunafold checkout to --dev, then run `npx lunafold init --adapter`.");
    const lock = ACP_LOCK.replace('"lockfileVersion": 3', '"lockfileVersion": 3 ');
    w.fs.writeSync("/src/lunafold/machine/acp/package.json", ACP_MANIFEST);
    w.fs.writeSync("/src/lunafold/machine/acp/package-lock.json", lock);
    await w.init(["--dev", "/src/lunafold", "--image", image]);
    expect(w.npmRuns).toHaveLength(1);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(lock));
  });

  it("--dry-run prints the install and the removals and changes nothing", async () => {
    const w = new World();
    addTree(w, "0.115.0");
    w.fs.writeSync(`${ROOT}/.0.114.0.partial/node_modules/x.js`, "a leftover");
    const binary = { version: "1.2.3", sha256: "b".repeat(64), source: "release", installedAt: 1 };
    w.fs.writeSync(STATE, JSON.stringify({ version: 1, done: {}, binary, adapterVersionsInUse: { binary: binary.sha256, versions: [V] } }));
    const files = new Map(w.fs.files);
    await w.init(["--dry-run"]);
    expect(w.npmRuns).toHaveLength(0);
    expect(w.fs.files).toEqual(files);
    expect(w.output()).toContain(`[dry run] would remove ${ROOT}/.0.114.0.partial`);
    expect(w.output()).toContain("[dry run] would remove Claude Code's part 0.115.0 from ~/.lunafold/agents/claude-agent-acp");
    expect(w.output()).toContain(
      `[dry run] would run \`npm ci --omit=dev --no-audit --no-fund --no-update-notifier --userconfig /dev/null --globalconfig <empty file> --ignore-scripts --omit=optional --prefix ${STAGING}\` with the lockfile in ${PKG}/assets/acp, check the adapter, write .lunafold-install, fsync the tree and rename ${STAGING} to ${ACP_DIR}`,
    );
  });

  it("uninstall removes it with the binary; the rest of ~/.lunafold stays until --purge", async () => {
    const w = new World();
    await w.init();
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.prompt.asked).toContain("Remove Lunafold's program, what starts it and the hooks for Claude Code? Your folder and your hub stay.");
    expect(w.fs.isDir(`${HOME}/.lunafold/agents`)).toBe(false);
    expect(w.fs.files.has(`${HOME}/.lunafold/config.json`)).toBe(true);
    expect(w.fs.files.has(`${HOME}/.lunafold/setup-state.json`)).toBe(true);
    expect(w.output()).toContain(
      "ok Removed Lunafold's program. The rest of ~/.lunafold stays, for a setup that comes later: `npx lunafold uninstall --purge` removes it too.",
    );
    await w.uninstall(["--purge"]);
    expect(w.fs.isDir(`${HOME}/.lunafold`)).toBe(false);
  });

  it("uninstall keeps the files of the agents that the owner added himself (D-467)", async () => {
    const w = new World();
    await w.init();
    const agents = `${HOME}/.lunafold/agents`;
    w.fs.writeSync(`${agents}/acme.json`, "{}");
    w.fs.writeSync(`${agents}/list/goose/1.12.0/goose`, "goose");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect([...w.fs.files.keys()].filter((f) => f.startsWith(agents))).toEqual([`${agents}/acme.json`]);
    await w.uninstall();
    expect(w.output()).toContain("There was nothing of Lunafold to remove on this Mac.");
    await w.uninstall(["--purge"]);
    expect(w.fs.isDir(`${HOME}/.lunafold`)).toBe(false);
  });
});

describe("init --adapter (lunafold setup --adapter, doctor's fix)", () => {
  const adapterOnly = async (w: World, ...args: string[]) => runAdapter(await w.ctx(["--adapter", ...args]));

  it("installs only the adapter: no question, no other step, nothing else written, the lock released; a re-run keeps it", async () => {
    const w = new World();
    await adapterOnly(w);
    expect(w.npmRuns).toHaveLength(1);
    expect(w.fs.text(`${ACP_DIR}/.lunafold-install`)).toBe(key(ACP_LOCK));
    expect(w.fs.files.has(ENTRY)).toBe(true);
    expect(w.out.filter((l) => l.startsWith("== "))).toEqual(["== Claude Code's part"]);
    expect(w.prompt.asked).toEqual([]);
    expect(w.launchdBootstraps).toBe(0);
    expect(w.fs.writes.filter((p) => !p.startsWith(`${ROOT}/`) && !p.startsWith(`${TMP}/`))).toEqual([`${HOME}/.lunafold/setup.lock`]);
    expect(w.fs.files.has(`${HOME}/.lunafold/setup.lock`)).toBe(false);
    expect(w.fs.files.has(STATE)).toBe(false);
    expect(leftovers(w)).toEqual([]);

    const lines = w.out.length;
    await adapterOnly(w);
    expect(w.npmRuns).toHaveLength(1);
    expect(w.out.slice(lines)).toContain(`Claude Code's part ${V} is installed in ~/.lunafold/agents/claude-agent-acp/${V}.`);
  });

  it("after a full setup: repairs a damaged tree and keeps the record of the versions the daemon may run", async () => {
    const w = new World();
    await w.init();
    const record = w.state().adapterVersionsInUse;
    expect(record).toEqual(inUse(w, V));
    await w.fs.remove(ENTRY);
    const bootstraps = w.launchdBootstraps;
    await adapterOnly(w);
    expect(w.npmRuns).toHaveLength(2);
    expect(w.fs.files.has(ENTRY)).toBe(true);
    expect(w.state().adapterVersionsInUse).toEqual(record);
    expect(w.launchdBootstraps).toBe(bootstraps);
  });

  it("an install that fails stops with exit 1 and the fix; the dry run changes nothing", async () => {
    const w = new World();
    w.npmFails = 1;
    await expect(adapterOnly(w)).rejects.toMatchObject({
      code: "adapter_not_installed",
      hint: "do what stands above, then run `npx lunafold init --adapter` again.",
    });
    expect(w.output()).toContain("! Claude Code's part was not installed: npm ci failed (exit 1).");
    expect(w.fs.files.has(`${HOME}/.lunafold/setup.lock`)).toBe(false);
    expect(leftovers(w)).toEqual([]);

    const dry = new World();
    await adapterOnly(dry, "--dry-run");
    expect(dry.fs.writes).toEqual([]);
    expect(dry.npmRuns).toEqual([]);
  });

  it("goes with init alone", () => {
    expect(() => parseOptions(["init", "--adapter", "--recover"])).toThrow("--adapter goes with init alone");
    expect(() => parseOptions(["uninstall", "--adapter"])).toThrow("--adapter goes with init alone");
    expect(parseOptions(["init", "--adapter"])).toMatchObject({ command: "init", adapter: true, recover: false });
  });
});
