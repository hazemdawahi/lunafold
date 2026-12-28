import { describe, expect, it } from "vitest";
import type { Ctx, Made } from "../../src/context.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import type { Io } from "../../src/io/types.ts";
import { PATH_MARKER } from "../../src/lib/shell-path.ts";
import { whatExists } from "../../src/run/exists.ts";
import { runInit } from "../../src/steps/init.ts";
import { HOME, World } from "../helpers/world.ts";

const NOTHING = "Nothing was created or changed.";
const GO_ON = "Run the same command again to go on";
const AWAY = `${GO_ON}, or \`npx lunafold uninstall\` to take it off this computer.`;
const RELEASE = { version: "1.2.3", sha256: "00", source: "release", installedAt: 1 } as const;
const ACCOUNT = { plan: "free", accountId: "acc", accountName: "Sam", storage: "r2" } as const;
const HUB = { workerName: "lunafold-k3x9a2", host: "lunafold-k3x9a2.lunafold-q7m2.workers.dev", customDomain: false } as const;

/** The last line of a run that has `state` in its record and has marked `made`. */
async function line(state: Partial<Ctx["state"]>, made: Made[] = [], more: (ctx: Ctx) => void = () => undefined): Promise<string> {
  const w = new World();
  const ctx = await w.ctx();
  Object.assign(ctx.state, state);
  for (const what of made) ctx.made?.add(what);
  more(ctx);
  const said = whatExists(ctx, "cut");
  const out = w.screen.output();
  out.finish(false, "stopped.");
  out.info(said);
  w.screen.check();
  return said;
}

describe("the last line of a stop", () => {
  it("says that nothing was made only when that is so", async () => {
    expect(await line({})).toBe(NOTHING);
    // What a run writes down before it makes anything: the folder, the account, the names that it is going to use.
    const names = { folder: { path: `${HOME}/dev`, name: "dev", caseInsensitive: true }, cloudflare: ACCOUNT, bucket: { name: "lunafold-x4t9b2" }, router: HUB };
    expect(await line(names)).toBe(NOTHING);
    for (const what of ["folder", "program", "part", "address", "storage", "hub", "token", "config", "hooks", "background", "profile_line"] as const) {
      expect(await line(names, [what])).toMatch(/^What exists now: .+\. Run the same command again to go on/);
    }
  });

  it("names the agent's part alone when the program did not come", async () => {
    expect(await line({}, ["part"])).toBe(`What exists now: Claude Code's part in ~/.lunafold. ${AWAY}`);
    expect(await line({}, ["part", "program"])).toBe(`What exists now: Lunafold's program in ~/.lunafold. ${AWAY}`);
  });

  it("names the program and the storage", async () => {
    expect(await line({ bucket: { name: "lunafold-x4t9b2", privateCheckedAt: 1 }, binary: RELEASE })).toBe(
      `What exists now: Lunafold's program in ~/.lunafold and the storage lunafold-x4t9b2 in your Cloudflare account. ${AWAY}`,
    );
  });

  it("says after a stop how to take it off, and not how to go on: that stands above as the way out", async () => {
    const w = new World();
    const ctx = await w.ctx();
    expect(whatExists(ctx, "stop")).toBe(NOTHING);
    ctx.made?.add("storage");
    ctx.state.bucket = { name: "lunafold-x4t9b2" };
    expect(whatExists(ctx, "stop")).toBe("What exists now: in your Cloudflare account the storage lunafold-x4t9b2.");
    ctx.state.binary = RELEASE;
    expect(whatExists(ctx, "stop")).toBe(
      "What exists now: Lunafold's program in ~/.lunafold and the storage lunafold-x4t9b2 in your Cloudflare account. To take it off this computer: `npx lunafold uninstall`",
    );
  });

  it("names all of it, the same by the record of an earlier run and by what this one made", async () => {
    const folder = { path: `${HOME}/my-workspace`, name: "my-workspace", caseInsensitive: true };
    const all =
      "What exists now: the new folder ~/my-workspace, Lunafold's program and settings in ~/.lunafold, this computer's key in the Keychain, " +
      "hooks for Claude Code, the program in the background, a line in ~/.zshrc, and in your Cloudflare account the address name lunafold-q7m2, " +
      `the storage lunafold-x4t9b2 and your hub. ${AWAY}`;
    const names = { cloudflare: { ...ACCOUNT, addressName: "lunafold-q7m2" }, pathLine: { profile: `${HOME}/.zshrc`, created: false } };
    const recorded = await line({
      ...names,
      folder: { ...folder, made: true },
      bucket: { name: "lunafold-x4t9b2", privateCheckedAt: 1 },
      router: { ...HUB, deployedAt: 1 },
      binary: RELEASE,
      done: { keychain: 1, config: 1, hooks: 1, launchd: 1 },
    });
    expect(recorded).toBe(all);
    const made: Made[] = ["folder", "program", "storage", "hub", "token", "config", "hooks", "background"];
    const run = { ...names, folder, bucket: { name: "lunafold-x4t9b2" } };
    expect(await line({ ...run, router: { ...HUB, deployedAt: 1 } }, made)).toBe(all);
    // Its upload has not ended: Cloudflare has the name by then, and maybe nothing in it.
    expect(await line({ ...run, router: HUB }, made)).toBe(all.replace("your hub.", "a name for your hub."));
  });

  it("calls the name of an upload that was cut no hub, and a later run says nothing of it: the record alone does not prove that it is there", async () => {
    const begun = [{ name: HUB.workerName, accountId: ACCOUNT.accountId }];
    expect(await line({ cloudflare: ACCOUNT, router: HUB, begun }, ["hub"])).toBe(`What exists now: in your Cloudflare account a name for your hub. ${GO_ON}.`);
    expect(await line({ cloudflare: ACCOUNT, router: HUB, begun })).toBe(NOTHING);
  });

  it("offers no uninstall for what uninstall leaves: the folder, the settings, the key, and all in the account", async () => {
    const storage = { bucket: { name: "lunafold-x4t9b2", privateCheckedAt: 1 } };
    expect(await line(storage)).toBe(`What exists now: in your Cloudflare account the storage lunafold-x4t9b2. ${GO_ON}.`);
    expect(await line({ ...storage, router: { ...HUB, deployedAt: 1 } })).toBe(
      `What exists now: in your Cloudflare account the storage lunafold-x4t9b2 and your hub. ${GO_ON}.`,
    );
    expect(await line({}, ["folder"])).toBe(`What exists now: the new folder ~/my-workspace. ${GO_ON}.`);
    // An uninstall that could not take them out has removed the program, and without it another one cannot either.
    expect(await line({ done: { hooks: 1 } })).toBe(`What exists now: hooks for Claude Code. ${GO_ON}.`);
    expect(await line({ ...storage, done: { keychain: 1, config: 1 } })).toBe(
      `What exists now: Lunafold's settings in ~/.lunafold, this computer's key in the Keychain, and in your Cloudflare account the storage lunafold-x4t9b2. ${GO_ON}.`,
    );
  });

  it("names the agent's part or Cloudflare's tool only where the program is not there", async () => {
    expect(await line({ tool: "4.175.0" })).toBe(`What exists now: Cloudflare's tool in ~/.lunafold. ${AWAY}`);
    expect(await line({}, ["tool", "part"])).toBe(`What exists now: Claude Code's part in ~/.lunafold. ${AWAY}`);
    expect(await line({ binary: RELEASE, tool: "4.175.0" })).toBe(`What exists now: Lunafold's program in ~/.lunafold. ${AWAY}`);
  });

  it("speaks of the place and the file that are there on this computer", async () => {
    const linux = (ctx: Ctx) => void (ctx.io.sys = { ...ctx.io.sys, platform: "linux" });
    expect(await line({ startLine: { profile: `${HOME}/.bashrc`, created: false } }, ["program", "token"], linux)).toBe(
      `What exists now: Lunafold's program in ~/.lunafold, this computer's key in ~/.lunafold and a line in ~/.bashrc. ${AWAY}`,
    );
    const two = { pathLine: { profile: `${HOME}/.zprofile`, created: true }, startLine: { profile: `${HOME}/.zshrc`, created: false } };
    expect(await line(two)).toBe(`What exists now: a line in ~/.zprofile and ~/.zshrc. ${AWAY}`);
    // Cut before its file was written down.
    expect(await line({}, ["profile_line"])).toBe(`What exists now: a line in your shell's profile. ${AWAY}`);
    expect(await line({}, ["address"])).toBe(`What exists now: in your Cloudflare account an address name. ${GO_ON}.`);
  });

  it("knows the key and the background program after a recovery forgot their marks", async () => {
    const said = await line({ binary: RELEASE, adapterVersionsInUse: { binary: "00", versions: ["1.0.0"] }, done: { config: 1, hooks: 1 } });
    expect(said).toContain("this computer's key in the Keychain, hooks for Claude Code and the program in the background");
  });

  it("leaves out the account of a hub that this computer only joined", async () => {
    const joined = { joined: { plan: "free", place: "dev" }, router: { ...HUB, deployedAt: 1 }, bucket: { name: "lunafold-x4t9b2", privateCheckedAt: 1 }, binary: RELEASE } as const;
    expect(await line(joined)).toBe(`What exists now: Lunafold's program in ~/.lunafold. ${AWAY}`);
  });

  it("of a dry run is always the same", async () => {
    const dry = (ctx: Ctx) => void (ctx.dryRun = true);
    expect(await line({ binary: RELEASE }, ["program", "storage"], dry)).toBe(NOTHING);
  });
});

// ---- a whole run, cut at each of its calls ----------------------------------------------------------------------------

/** What each word of the line stands for. The agent's part and Cloudflare's tool are named only where the program is not there. */
const SAYS: Record<Exclude<Made, "folder" | "part" | "tool">, RegExp> = {
  program: /Lunafold's program|Claude Code's part|Cloudflare's tool/,
  config: /settings in ~\/\.lunafold/,
  token: /this computer's key/,
  hooks: /hooks for Claude Code/,
  background: /the program in the background/,
  profile_line: /a line in /,
  address: /\b(?:the|an) address name\b/,
  storage: /the storage lunafold-/,
  hub: /your hub/,
};
const KINDS = Object.keys(SAYS) as (keyof typeof SAYS)[];
const saidBy = (sentence: string) => KINDS.filter((what) => SAYS[what].test(sentence));

/** What the fake world really holds. */
function heldBy(w: World): (keyof typeof SAYS)[] {
  const files = [...w.fs.files.keys()];
  const there: Record<keyof typeof SAYS, boolean> = {
    program: files.some((path) => ["bin", "agents", "tools"].some((dir) => path.startsWith(`${HOME}/.lunafold/${dir}/`))),
    config: files.includes(`${HOME}/.lunafold/config.json`),
    token: w.keychain.size > 0,
    hooks: w.hooksInstalled > w.hooksUninstalled,
    background: w.loaded.size > 0 || files.some((path) => path.includes("/LaunchAgents/")),
    profile_line: files.some((path) => w.fs.text(path)?.includes(PATH_MARKER)),
    address: w.cf.subdomain !== null,
    storage: w.cf.buckets.size > 0,
    hub: w.cf.workers.size > 0,
  };
  return KINDS.filter((what) => there[what]);
}

/**
 * How a call ends the run. `before`: a signal comes, and nothing was done yet; `after`: it was done, and its answer is not
 * heard. `refused`: nothing was done, and setup hears so. `unheard`: Cloudflare did it, and no answer comes, then or later.
 */
type Cut = "before" | "after" | "refused" | "unheard";
const NO_CALL = ["out", "prompt", "keys", "sys", "random", "clock", "browser"];
const READS = ["readText", "readBytes", "stat", "lstat", "readdir", "mkdtemp", "syncDir", "syncTree"];

/** The error of a call as its part of `Io` has it. */
function errorOf(id: string, how: Cut): Error {
  if (id.startsWith("wrangler.")) return new SetupError("wrangler_failed", `${id} failed.`);
  if (/^(?:cloudflare|router)\./.test(id)) return new ApiError("cloudflare", how === "refused" ? 403 : 0, null, `${id} failed.`, how !== "refused");
  return Object.assign(new Error(`ENOSPC: ${id}`), { code: "ENOSPC" });
}

/** Runs setup in an empty account and cuts it at its n-th call. `call`: which one that was, or null when it had none left. */
async function cutAt(n: number, how: Cut) {
  const w = new World();
  w.cf.subdomain = null;
  w.env.SHELL = "/bin/zsh";
  const ctx = await w.ctx();
  let calls = 0;
  let call: string | null = null;
  let cut = (): void => undefined;
  const signal = new Promise<void>((resolve) => (cut = resolve));
  const watched = (name: string, part: object): object =>
    new Proxy(part, {
      get(target, key) {
        const member: unknown = Reflect.get(target, key);
        if (typeof member !== "function") return member;
        const id = `${name}.${String(key)}`;
        const does = (...args: unknown[]) => member.apply(target, args) as Promise<unknown>;
        if ((name === "fs" && READS.includes(String(key))) || (how === "unheard" && !/^(?:cloudflare|wrangler)\./.test(id))) return does;
        return async (...args: unknown[]) => {
          // Work behind the screen stands still with the rest (io/over.ts).
          if ((how === "before" || how === "after") && call !== null) return new Promise(() => undefined);
          if (how === "unheard" && id === call) throw errorOf(id, how);
          if (calls++ !== n) return does(...args);
          call = id;
          if (how === "refused") throw errorOf(id, how);
          if (how !== "before") await does(...args).catch(() => undefined);
          if (how === "unheard") throw errorOf(id, how);
          cut();
          return new Promise(() => undefined);
        };
      },
    });
  ctx.io = Object.fromEntries(
    Object.entries(ctx.io).map(([name, part]) => [
      name,
      NO_CALL.includes(name) ? part : typeof part === "function" ? (...args: unknown[]) => watched(name, part(...args)) : watched(name, part),
    ]),
  ) as unknown as Io;
  await Promise.race([runInit(ctx).catch(() => undefined), signal]);
  return { w, ctx, call: call as string | null };
}

describe("the last line after a cut at each call of a whole run", () => {
  it.each<Cut>(["before", "after", "refused", "unheard"])("%s: it names what is there, and nothing else", async (how) => {
    const wrong: string[] = [];
    for (let n = 0; ; n++) {
      const { w, ctx, call } = await cutAt(n, how);
      const sentence = whatExists(ctx, "cut");
      const said = saidBy(sentence);
      const held = heldBy(w);
      const hidden = held.filter((what) => !said.includes(what));
      const more = said.filter((what) => !held.includes(what));
      // Only what was being made in that moment may be named without being there.
      if (hidden.length > 0 || more.length > (how === "refused" ? 0 : 1)) wrong.push(`${n} ${call}: hides ${hidden.join()}, adds ${more.join()}`);
      if ((sentence === NOTHING) !== (said.length === 0)) wrong.push(`${n} ${call}: ${sentence}`);
      if (call === null) {
        expect(held).toEqual(KINDS);
        break;
      }
    }
    expect(wrong).toEqual([]);
  }, 60_000);

  it("is true of uninstall: what it takes away is gone, and it is offered only for that", async () => {
    const wrong: string[] = [];
    for (let n = 0; ; n++) {
      const { w, ctx, call } = await cutAt(n, "after");
      const offered = whatExists(ctx, "cut").includes("npx lunafold uninstall");
      const takes = heldBy(w).filter((what) => ["program", "hooks", "background", "profile_line"].includes(what));
      if (takes.length > 0 && !offered) wrong.push(`${n} ${call}: ${takes.join()} is there, and uninstall is not offered`);
      w.prompt.on(/^Remove /, true);
      await w.uninstall();
      const left = heldBy(w);
      const next = whatExists(await w.ctx(), "cut");
      if (left.some((what) => takes.includes(what))) wrong.push(`${n} ${call}: uninstall leaves ${left.join()}`);
      if (next.includes("npx lunafold uninstall")) wrong.push(`${n} ${call}: after it ${next}`);
      if (call === null) break;
    }
    expect(wrong).toEqual([]);
  }, 60_000);

  it("is true in the next run too, before that one has made anything", async () => {
    const wrong: string[] = [];
    for (let n = 0; ; n++) {
      const { w, call } = await cutAt(n, "after");
      const said = saidBy(whatExists(await w.ctx(), "cut"));
      const held = heldBy(w);
      const hidden = held.filter((what) => !said.includes(what));
      const more = said.filter((what) => !held.includes(what));
      // What was being made in the moment of the cut is written down by nobody.
      if (hidden.length > 1 || more.length > 0) wrong.push(`${n} ${call}: hides ${hidden.join()}, adds ${more.join()}`);
      if (call === null) {
        expect(said).toEqual(KINDS);
        break;
      }
    }
    expect(wrong).toEqual([]);
  }, 60_000);
});
