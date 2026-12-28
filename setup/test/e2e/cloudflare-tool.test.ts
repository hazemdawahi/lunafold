// Cloudflare's tool (config.md §7; D-917 to D-921): when a run loads it, what waits for it, and what a person reads when it
// cannot be loaded. The npm of these tests is a fake (helpers/world.ts); test/clean runs the real one.
import { describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { background } from "../../src/run/background.ts";
import { cloudflareTool, loadTool } from "../../src/steps/cloudflare-tool.ts";
import { endLeftSignIns } from "../../src/steps/cloudflare.ts";
import { runAdapter } from "../../src/steps/init.ts";
import { HOME, TMP, TOOL_DIR, TOOL_FILES, TOOL_ROOT, World } from "../helpers/world.ts";

const V = DEFAULTS.wranglerVersion;
const JS = `${TOOL_DIR}/node_modules/wrangler/bin/wrangler.js`;
const STAGING = `${TOOL_ROOT}/.${V}.partial`;
const WAIT = ".. Getting Cloudflare's sign-in ready (17 MB)";
const AGAIN = "run the same command again.";
const leftovers = (w: World) => [...w.fs.files.keys(), ...w.fs.dirs.keys()].filter((p) => p.includes(".partial") || p.startsWith(`${TMP}/lunafold-npm-`));
const inAccount = (w: World) => [w.cf.workers.size, w.cf.buckets.size, w.cf.logins];
const stopOf = (run: Promise<unknown>) =>
  run.then(
    () => "it did not stop",
    (e: { code: string; message: string; why?: string; hint?: string }) => ({ code: e.code, what: e.message, why: e.why, fix: e.hint }),
  );
/** npm goes on when the test says so. */
function held(w: World) {
  let go = (): void => undefined;
  const gate = new Promise<void>((resolve) => (go = resolve));
  w.onTool = () => gate;
  return () => go();
}

describe("Cloudflare's tool", () => {
  it("is installed from the lockfile in the package, with the way to the registry of the owner and no other setting of his", async () => {
    const w = new World();
    w.fs.writeSync(`${HOME}/.npmrc`, "registry=https://npm.example.com/api/npm/\n//npm.example.com/api/npm/:_authToken=${NPM_TOKEN}\nomit=optional\n");
    Object.assign(w.env, { NPM_TOKEN: "secret-of-npm", HTTPS_PROXY: "http://proxy.example:3128", NODE_OPTIONS: "--require /tmp/x.js", CLOUDFLARE_API_KEY: "k" });
    await w.init();

    expect(w.toolRuns).toHaveLength(1);
    const [run] = w.toolRuns;
    const [, tmp = ""] = /^(.*)\/npmrc$/.exec(run?.args[run.args.indexOf("--userconfig") + 1] ?? "") ?? [];
    expect(tmp).toMatch(new RegExp(`^${TMP}/lunafold-npm-`));
    expect(run?.args).toEqual([
      "ci", "--omit=dev", "--no-audit", "--no-fund", "--no-update-notifier", "--userconfig", `${tmp}/npmrc`, "--globalconfig", `${tmp}/empty.npmrc`,
      "--ignore-scripts", "--prefix", STAGING,
    ]);
    expect(run?.env).toEqual({
      PATH: "/opt/homebrew/bin:/usr/bin:/bin",
      HOME,
      npm_config_cache: `${tmp}/cache`,
      UV_THREADPOOL_SIZE: "16",
      HTTPS_PROXY: "http://proxy.example:3128",
      NPM_TOKEN: "secret-of-npm",
    });
    expect(run).toMatchObject({ cwd: STAGING, timeoutMs: DEFAULTS.setupToolTimeoutMs, npmrcMode: 0o600 });
    expect(run?.npmrc).toBe(
      `fetch-retry-mintimeout=${DEFAULTS.reconnectBaseMs}\nfetch-retry-factor=${DEFAULTS.reconnectFactor}\n` +
        "registry=https://npm.example.com/api/npm/\n//npm.example.com/api/npm/:_authToken=${NPM_TOKEN}\n",
    );

    for (const [name, text] of Object.entries(TOOL_FILES)) expect(w.fs.text(`${TOOL_DIR}/${name}`), name).toBe(text);
    expect(w.fs.text(`${TOOL_DIR}/.lunafold-install`)).toMatch(/^files sha256:[0-9a-f]{64}\n$/);
    expect(w.state().tool).toBe(V);
    expect(leftovers(w)).toEqual([]);
    // Nothing of it is news to a person, and its flush would hold up the sign-in.
    expect(w.output()).not.toMatch(/wrangler|Cloudflare's tool|npm/);
    expect(w.fs.ops).not.toContain(`syncTree ${STAGING}`);
  });

  it("loads while the run goes on, the page opens only once it is there, and the line that waits says so", async () => {
    const w = new World();
    const go = held(w);
    let logins: number | undefined;
    w.screen.onWait = (words) => {
      if (`.. ${words}` !== WAIT) return;
      logins = w.cf.logins + w.browserOpened.length;
      go();
    };
    await w.init();
    expect(w.calls.indexOf("npm.run")).toBeLessThan(w.calls.indexOf("look.first"));
    expect(logins).toBe(0);
    // Who reads that the browser opens now looks for it.
    const opens = w.out.findIndex((l) => l.includes("Your browser opens now"));
    expect(w.out.indexOf(WAIT)).toBeGreaterThan(-1);
    expect(w.out.indexOf(WAIT)).toBeLessThan(opens);
    expect(opens).toBeLessThan(w.out.indexOf(".. Waiting for Allow in your browser"));
    expect(w.status).toBe(0);
  });

  it.each([
    ["a first run", async () => new World()],
    [
      "an update of the hub",
      async () => {
        const w = new World();
        await w.init();
        await w.fs.remove(`${HOME}/.lunafold/agents`);
        await w.fs.remove(TOOL_ROOT);
        w.publish("1.2.4");
        return w;
      },
    ],
  ])("%s: Claude's part comes after it, so that it takes nothing of a slow line", async (_, start) => {
    const w = await start();
    const before = w.npmRuns.length;
    const go = held(w);
    let others: number | undefined;
    w.screen.onWait = (words) => {
      if (`.. ${words}` !== WAIT) return;
      others = w.npmRuns.length - before;
      go();
    };
    await w.init();
    expect([others, w.npmRuns.length - before, w.status]).toEqual([0, 1, 0]);
  });

  it("Claude's part comes after Lunafold's program too, however early the tool is there", async () => {
    const w = new World();
    const its = w.downloads.get.bind(w.downloads);
    let others: number | undefined;
    w.downloads.get = ((url: string) =>
      vi.waitFor(() => expect(w.fs.text(JS)).toBe(V)).then(async () => {
        await new Promise((resolve) => setTimeout(resolve, 20));
        others = w.npmRuns.length;
        return its(url);
      })) as never;
    await w.init();
    expect([others, w.npmRuns.length, w.status]).toEqual([0, 1, 0]);
  });

  it("a registry that is silent stands in the line that waits, from its first word on, and no longer once something comes", async () => {
    const w = new World();
    const SILENT = `${WAIT}. registry.npmjs.org does not answer yet`;
    const go = held(w);
    const silent = (is: boolean) => w.toolRuns.at(-1)?.silent?.(is);
    w.screen.onWait = (words) => {
      if (words.startsWith("Looking for your projects")) silent(true);
      if (`.. ${words}` !== SILENT) return;
      silent(false);
      silent(true);
      silent(false);
      go();
    };
    await w.init();
    expect(w.out.filter((l) => l.startsWith(WAIT))).toEqual([SILENT, WAIT, SILENT, WAIT]);
    expect(w.status).toBe(0);
  });

  it("a second run finds it, one that has to go to Cloudflare asks it for its version, and one of another version makes room", async () => {
    const w = new World();
    await w.init();
    expect(w.out).not.toContain(WAIT);
    await w.init(["--recover"]);
    expect(w.toolRuns).toHaveLength(1);
    // A call of it failed for a reason of its own (io/wrangler.ts).
    await w.fs.remove(`${TOOL_DIR}/.lunafold-install`);
    await w.init(["--recover"]);
    expect(w.toolRuns).toHaveLength(2);

    w.fs.writeSync(`${TOOL_ROOT}/4.100.0/node_modules/wrangler/bin/wrangler.js`, "4.100.0");
    w.fs.writeSync(`${TOOL_ROOT}/.4.99.0.partial/half.js`, "a run that was cut");
    // The version that is there is damaged.
    w.fs.writeSync(JS, "damaged");
    w.onTool = () => expect(w.fs.isDir(`${TOOL_ROOT}/4.100.0`)).toBe(true);
    await w.init(["--recover"]);
    expect(w.toolRuns).toHaveLength(3);
    expect(w.fs.text(JS)).toBe(V);
    expect(await w.fs.readdir(TOOL_ROOT)).toEqual([V]);
  });

  it("an update of the hub loads it; a computer that is up to date, `init --adapter`, `uninstall` and `--dry-run` do not", async () => {
    const w = new World();
    await w.init(["--dry-run"]);
    expect(w.output()).toContain(`[dry run] would install Cloudflare's tool (wrangler ${V}) with npm into ~/.lunafold/tools/wrangler/${V}`);
    expect(w.toolRuns).toEqual([]);
    await w.init();
    await w.fs.remove(TOOL_ROOT);
    await w.init();
    const ctx = await w.ctx(["--adapter"]);
    await runAdapter(ctx);
    await ctx.exit?.run();
    expect(w.toolRuns).toHaveLength(1);
    expect(w.fs.isDir(TOOL_ROOT)).toBe(false);

    w.publish("1.2.4");
    await w.init();
    expect(w.toolRuns).toHaveLength(2);
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.toolRuns).toHaveLength(2);
    expect(w.fs.isDir(`${HOME}/.lunafold/tools`)).toBe(false);
    expect(w.state().tool).toBeUndefined();
  });

  it("the first failure is nobody's news: it is tried once more", async () => {
    const w = new World();
    w.toolFails = 1;
    await w.init();
    expect(w.toolRuns).toHaveLength(2);
    expect(w.status).toBe(0);
    expect(w.out.filter((l) => l.startsWith("x "))).toEqual([]);
    expect(leftovers(w)).toEqual([]);
  });

  it("npm ends well without esbuild's program when that did not come: it is tried once more, and then the line names the registry", async () => {
    const w = new World();
    w.toolWhole = false;
    w.onTool = () => void (w.toolWhole = w.toolRuns.length === 2);
    await w.init();
    expect([w.toolRuns.length, w.status]).toEqual([2, 0]);
    const w2 = new World();
    w2.toolWhole = false;
    expect(await stopOf(w2.init())).toMatchObject({ why: "registry.npmjs.org did not send all of it.", fix: `${AGAIN} If it comes back, ask whoever runs that registry.` });
    expect([w2.toolRuns.length, w2.fs.isDir(TOOL_DIR), leftovers(w2)]).toEqual([2, false, []]);
  });

  it.each([
    ["offline", "npm could not reach registry.npmjs.org.", `look at your network, and behind a proxy at npm's settings, then ${AGAIN}`],
    ["silent", "npm could not reach registry.npmjs.org.", `look at your network, and behind a proxy at npm's settings, then ${AGAIN}`],
    ["E429", "registry.npmjs.org cannot answer right now (E429).", `wait a few minutes, then ${AGAIN}`],
    ["EIO", "EIO: i/o error, write", AGAIN],
    ["timeout", "registry.npmjs.org took too long.", `look at your network, then ${AGAIN}`],
    ["ENOSPC", "this computer's disk is full.", `make some room (it takes about 110 MB), then ${AGAIN}`],
    ["EACCES", "setup may not write in ~/.lunafold/tools.", `check that this folder and all in it is yours, then ${AGAIN}`],
    ["E401", "registry.npmjs.org did not let npm in (E401).", `sign in there again with \`npm login\`, then ${AGAIN}`],
    ["EUSAGE", "this npm is too old for it.", `install the newest Node from nodejs.org, npm comes with it, then ${AGAIN}`],
    ["EINTEGRITY", "registry.npmjs.org sent another file than the one that belongs here.", `${AGAIN} If it comes back, ask whoever runs that registry.`],
  ] as const)("npm fails twice with %s: one line with what helps, nothing in the account, and the next run goes on", async (error, why, fix) => {
    const w = new World();
    w.toolFails = 2;
    w.toolError = error;
    expect(await stopOf(w.init())).toEqual({ code: "cloudflare_tool_missing", what: "Cloudflare's sign-in could not be loaded.", why, fix });
    expect(w.toolRuns).toHaveLength(2);
    expect(inAccount(w)).toEqual([0, 0, 0]);
    expect([leftovers(w), w.fs.isDir(TOOL_DIR), w.state().tool]).toEqual([[], false, undefined]);
    // What npm said is there for --verbose.
    expect(w.screen.programs.some(({ text }) => /npm (?:ci|waited) /.test(text))).toBe(true);
    await w.init();
    expect([w.toolRuns.length, w.status]).toEqual([3, 0]);
  });

  it("without npm, without its lockfile, and one that does not start: each says what helps", async () => {
    const w = new World();
    w.npmOnPath = false;
    expect(await stopOf(w.init())).toMatchObject({ why: "npm is not on your PATH.", fix: `install Node from nodejs.org, it comes with npm. Then ${AGAIN}` });
    const w2 = new World();
    w2.toolStarts = false;
    expect(await stopOf(w2.init())).toMatchObject({ why: "it does not start on this computer.", fix: AGAIN });
    const w3 = new World();
    await w3.fs.remove("/src/lunafold/setup/wrangler");
    const dev = stopOf(cloudflareTool(await w3.ctx(["--dev", "/src/lunafold"])));
    expect(await dev).toMatchObject({ why: "/src/lunafold/setup/wrangler/package.json is missing.", fix: "pass the root of a Lunafold checkout to --dev." });
  });

  it("without a network the line about the network comes, whatever the tool says", async () => {
    const w = new World();
    w.toolFails = 2;
    w.cf.online = false;
    await expect(w.init()).rejects.toMatchObject({ service: "cloudflare", status: 0 });
    expect(w.out).not.toContain(WAIT);
  });

  it("CLOUDFLARE_API_TOKEN needs it too, and npm does not get the token", async () => {
    const w = new World();
    w.env.CLOUDFLARE_API_TOKEN = "scoped-cf-token-for-tests";
    await w.init();
    expect(w.status).toBe(0);
    expect(w.toolRuns).toHaveLength(1);
    expect(JSON.stringify(w.toolRuns)).not.toContain("scoped-cf-token-for-tests");
  });

  it("a sign-in that a killed run left: without the tool only its folder goes, with it Cloudflare is told", async () => {
    const w = new World();
    const left = `${HOME}/.lunafold/lunafold-cf-left01`;
    for (const logouts of [0, 1]) {
      w.fs.mkdirSync(left, 0o700);
      await endLeftSignIns(await w.ctx());
      expect([w.fs.isDir(left), w.cf.logouts, w.npmRuns.length]).toEqual([false, logouts, 0]);
      await cloudflareTool(await w.ctx());
    }
  });

  it("a stop while npm loads it: no folder is left under its name, and no settings of npm", async () => {
    const w = new World();
    held(w);
    const ctx = await w.ctx();
    const behind = background(ctx);
    const job = loadTool(behind);
    while (w.toolRuns.length === 0) await new Promise((resolve) => setImmediate(resolve));
    expect(leftovers(w).length).toBeGreaterThan(0);
    await behind.stopAll();
    expect(job.state()).toBe("failed");
    expect([leftovers(w), w.fs.isDir(TOOL_DIR), w.state().tool]).toEqual([[], false, undefined]);
  });
});
