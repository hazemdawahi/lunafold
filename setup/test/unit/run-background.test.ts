import { execFileSync } from "node:child_process";
import { setImmediate as turn } from "node:timers/promises";
import { describe, expect, it } from "vitest";
import type { Ctx } from "../../src/context.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import { nodeExec } from "../../src/io/exec.ts";
import { withTempDir } from "../../src/lib/temp.ts";
import { background } from "../../src/run/background.ts";
import { FLY_TOKEN, HOME, TMP, World } from "../helpers/world.ts";

const PROGRAM = "Lunafold's program";
const PART = "Claude Code's part";
const FAILED = "Lunafold's program did not download.";
const AGAIN = "run the same command again. It goes on from here.";
const NETWORK = `look at your network, then ${AGAIN}`;
const offline = () => new ApiError("download", 0, null, "GET https://github.com/x: fetch failed", true);
const fails = (e: unknown) => () => Promise.reject(e);

/** A piece of work that ends when the test says so. */
function open<T = void>() {
  let end!: (value: T) => void;
  let fail!: (e: unknown) => void;
  const work = new Promise<T>((resolve, reject) => {
    end = resolve;
    fail = reject;
  });
  return { work: () => work, end, fail };
}
/** Whether `p` has come back after everything that can go on has gone on. */
async function comesBack(p: Promise<unknown>): Promise<boolean> {
  let back = false;
  const done = () => void (back = true);
  p.then(done, done);
  for (let i = 0; i < 20; i++) await turn();
  return back;
}

describe("work behind the screen", () => {
  it("runs at once and prints nothing: what a step says goes to --verbose alone", async () => {
    const w = new World();
    w.folderSizes.set("/x", null);
    const ctx = await w.ctx();
    const all = background(ctx);
    const job = all.start(PROGRAM, FAILED, async ({ io, state }) => {
      io.out.step("Program");
      io.out.info("Checking the download");
      io.out.warn("no attestation");
      io.out.wait("Downloading").done("Downloaded");
      io.out.code("https://hub/setup#code=lfs_1", "Waiting").renew("https://hub/setup#code=lfs_2");
      io.out.program("npm", "added 3 packages");
      io.keys.listen(() => undefined);
      state.deviceName = "mac";
      return io.look.size("/bin/lunafold", "/x", 1);
    });
    expect(job.state()).toBe("runs");
    expect(all.left()).toEqual([PROGRAM]);
    expect(await job.result()).toBeNull();
    expect(job.state()).toBe("done");
    expect(all.left()).toEqual([]);
    expect(await all.finish()).toBe(true);
    expect(w.out).toEqual([]);
    expect(w.screen.press("enter")).toBe(false);
    const said = ["Program", "Checking the download", "no attestation", "Downloading", "Downloaded", "Waiting"].map((text) => ({ name: PROGRAM, text }));
    expect(w.screen.programs).toEqual([...said, { name: "npm", text: "added 3 packages" }]);
    expect(w.looks).toEqual(["--size /x --max-bytes 1"]);
    expect(ctx.state.deviceName).toBe("mac");
  });

  it("starts once: the same name again is the job that is there", async () => {
    const all = background(await new World().ctx());
    let runs = 0;
    const work = async () => ++runs;
    const first = all.start(PROGRAM, FAILED, work);
    expect(all.start(PROGRAM, FAILED, work)).toBe(first);
    expect([await first.result(), await first.result(), runs]).toEqual([1, 1, 1]);
  });

  it("tries once more by itself, a moment later", async () => {
    const w = new World();
    const from = w.t;
    let runs = 0;
    const job = background(await w.ctx()).start(PROGRAM, FAILED, async () => {
      if (++runs === 1) throw new SetupError("npm_failed", "npm could not install it.");
      return "there";
    });
    expect(await job.result()).toBe("there");
    expect([runs, w.t - from, w.out]).toEqual([2, 1000, []]);
  });

  it("cannot ask: a question of a step is its error", async () => {
    const w = new World();
    const job = background(await w.ctx()).start(PROGRAM, FAILED, async ({ io }) => {
      expect(io.prompt.interactive).toBe(false);
      return io.prompt.confirm("Go on?", true);
    });
    await expect(job.result()).rejects.toMatchObject({ message: FAILED, why: `"${PROGRAM}" asked a question behind the screen` });
    expect(w.prompt.asked).toEqual([]);
  });
});

describe("an error behind the screen", () => {
  it("that comes early waits, without a word, until its answer is needed: then it says why, and one way on. Its step has asked a silent service several times already", async () => {
    const w = new World();
    const all = background(await w.ctx());
    let runs = 0;
    const job = all.start(PROGRAM, FAILED, async () => {
      runs++;
      throw offline();
    });
    // Whoever asks may await it later: an error that nobody hears would end setup with a stack, and this test run too.
    const asked = job.result();
    for (let i = 0; i < 20; i++) await turn();
    expect([job.state(), runs, w.out]).toEqual(["failed", 1, []]);
    const e = await asked.catch((x: unknown) => x);
    expect(e).toBeInstanceOf(SetupError);
    expect(e).toMatchObject({ message: FAILED, why: "github.com did not answer.", hint: NETWORK });
    // Whoever asked for it tells it, so the end does not.
    expect(await all.finish()).toBe(true);
    expect(w.out).toEqual([]);
    expect(w.screen.programs[0]?.text).toContain("fetch failed");
  });

  it("that comes late is told at the end, and the run is not full", async () => {
    const w = new World();
    const all = background(await w.ctx());
    const late = open();
    all.start(PROGRAM, FAILED, late.work);
    const end = all.finish();
    expect(await comesBack(end)).toBe(false);
    late.fail(offline());
    expect(await end).toBe(false);
    expect(w.out).toEqual([`.. Finishing: ${PROGRAM}`, `x ${FAILED}`, "Why: github.com did not answer.", `Fix: ${NETWORK}`]);
    expect(w.screen.open).toBe(0);
    w.screen.check();
  });

  it.each([
    [new ApiError("download", 503, null, "GET https://github.com/x: HTTP 503", true), "github.com answered with 503.", AGAIN],
    [new ApiError("router", 0, null, "Router GET /v1/status", true), "Your hub did not answer.", NETWORK],
    [new ApiError("cloudflare", 403, "10000", "Authentication error", false), "Cloudflare answered with 403.", AGAIN],
    [Object.assign(new Error("ENOSPC: no space left on device, write"), { code: "ENOSPC" }), "This computer's disk is full.", `make some room, then ${AGAIN}`],
    [new SetupError("npm_failed", "npm could not install it."), "npm could not install it.", AGAIN],
    [new Error("npm ci failed (exit 1).\nnpm error code E404\n    at x.js:1"), "npm ci failed (exit 1).", AGAIN],
    [new Error(`refused: ${FLY_TOKEN}`), "refused: FlyV1 (hidden)", AGAIN],
    ["no error at all", "no error at all", AGAIN],
  ])("says why in the person's words: %s", async (e, why, hint) => {
    const job = background(await new World().ctx()).start(PROGRAM, FAILED, fails(e));
    await expect(job.result()).rejects.toMatchObject({ message: FAILED, why, hint });
  });

  it("of a step that says its own way on stays as it is", async () => {
    const e = new SetupError("disk_full", "This disk is full.", "make room, then run the same command again.");
    await expect(background(await new World().ctx()).start(PROGRAM, FAILED, fails(e)).result()).rejects.toBe(e);
  });

  it("is told once, also when other work waited for it", async () => {
    const w = new World();
    const all = background(await w.ctx());
    const program = all.start(PROGRAM, FAILED, fails(offline()));
    all.start(PART, "Claude Code's part did not install.", () => program.result());
    all.start("the first look", "Lunafold could not look at this computer.", () => program.result());
    expect(await all.finish()).toBe(false);
    expect(w.out.filter((line) => line.startsWith("x"))).toEqual([`x ${FAILED}`]);
  });
});

it("two at once: the end says what is left, and less when one is done", async () => {
  const w = new World();
  const all = background(await w.ctx());
  const [program, part] = [open(), open()];
  all.start(PROGRAM, FAILED, program.work);
  all.start(PART, "Claude Code's part did not install.", part.work);
  expect(all.left()).toEqual([PROGRAM, PART]);
  const end = all.finish();
  program.end();
  expect(await comesBack(end)).toBe(false);
  part.end();
  expect(await end).toBe(true);
  expect(w.out).toEqual([`.. Finishing: ${PROGRAM} and ${PART}`, `.. Finishing: ${PART}`]);
  expect(w.screen.open).toBe(0);
  w.screen.check();
});

describe("a stop", () => {
  it("while work starts: what is answered in the middle of it goes no further, it cleans up, and nothing is told", async () => {
    const w = new World();
    const ctx = await w.ctx();
    const all = background(ctx);
    const [found, gone] = [open<{ code: number }>(), open()];
    w.onExec = found.work;
    w.exec.exec.stopAll = gone.work;
    const job = all.start(PROGRAM, FAILED, ({ io }) =>
      withTempDir(io.fs, TMP, "lunafold-npm-", async () => {
        await io.exec.run("npm", ["--version"]);
        await io.fs.writeFileAtomic(`${HOME}/late`, "x", 0o600);
      }),
    );
    const asked = job.result();
    await turn();
    expect([w.exec.ran.length, (await w.fs.readdir(TMP)).length]).toEqual([1, 1]);
    const stopped = Promise.resolve(ctx.exit?.run());
    // The programs need a moment to end, and an answer can still come in it.
    found.end({ code: 0 });
    expect(await comesBack(stopped)).toBe(false);
    gone.end();
    await stopped;
    expect([w.fs.text(`${HOME}/late`), await w.fs.readdir(TMP), all.left()]).toEqual([null, [], []]);
    expect([await comesBack(asked), await comesBack(all.finish())]).toEqual([false, false]);
    expect([w.out, w.screen.programs]).toEqual([[], []]);
  });

  it("between two calls of a piece of work: the next program does not start", async () => {
    const w = new World();
    const ctx = await w.ctx();
    const all = background(ctx);
    const file = open();
    all.start(PROGRAM, FAILED, async ({ io }) => {
      await file.work();
      await io.exec.run("npm", ["ci"]);
    });
    const stopped = all.stopAll();
    file.end();
    await stopped;
    expect([w.exec.ran, all.left()]).toEqual([[], []]);
  });

  it("ends work that waits for a program that never answers, for the network, for a pause, or for other work", async () => {
    const w = new World();
    const ctx = await w.ctx();
    const all = background(ctx);
    const forever = () => new Promise<never>(() => undefined);
    w.onExec = forever;
    const program = all.start(PROGRAM, FAILED, ({ io }) => io.exec.run("npm", ["ci"]));
    all.start("the hub", "The hub did not answer.", ({ io }) => {
      const client = io.router("https://hub");
      client.health = forever;
      return client.health();
    });
    all.start(PART, "Claude Code's part did not install.", () => program.result());
    let runs = 0;
    ctx.io.clock.sleep = forever;
    all.start("a folder's size", "The folder could not be counted.", async () => {
      runs++;
      throw offline();
    });
    expect(await comesBack(program.result())).toBe(false);
    await all.stopAll();
    expect([all.left(), runs]).toEqual([[], 1]);
    let late = false;
    all.start("too late", "It did not start.", async () => void (late = true));
    await turn();
    expect(late).toBe(false);
  });

  it("does not wait for the flush of a tree, and the tree goes no further", async () => {
    const w = new World();
    const ctx = await w.ctx();
    const all = background(ctx);
    let asked = "";
    w.fs.syncTree = (path) => ((asked = path), new Promise(() => undefined));
    let further = false;
    all.start(PART, "Claude Code's part did not install.", async ({ io }) => {
      await io.fs.syncTree("/tree");
      further = true;
    });
    await turn();
    await all.stopAll();
    expect([asked, further, all.left()]).toEqual(["/tree", false, []]);
  });

  it("ends work before what it uses", async () => {
    const w = new World();
    const ctx = await w.ctx();
    const all = background(ctx);
    const order: string[] = [];
    const uses = (name: string) => ({ io }: Ctx) => io.clock.sleep(1).finally(() => order.push(`${name} ends`));
    ctx.io.clock.sleep = () => new Promise(() => undefined);
    all.start(PROGRAM, FAILED, uses("program"));
    ctx.exit?.add(() => void order.push("signed out"));
    all.start("the hub", "The hub was not made.", uses("hub"));
    await ctx.exit?.run();
    expect(order.at(-1)).toBe("signed out");
    expect(order).toHaveLength(3);
  });
});

describe("a stop with real programs", () => {
  const alive = (pid: number) => {
    try {
      return !execFileSync("ps", ["-o", "stat=", "-p", String(pid)], { encoding: "utf8" }).startsWith("Z");
    } catch {
      return false;
    }
  };
  const DEAF = `process.on("SIGTERM", () => {});`;
  /** A program with a child that does not end on SIGTERM; it prints the child's pid and its own when both can hear. */
  const program = (self: string, childOut: string) => `
    const child = require("node:child_process").spawn(process.execPath, ["-e", ${JSON.stringify(`${DEAF} console.log("up"); setInterval(() => {}, 1000);`)}], { stdio: ["ignore", "pipe", ${JSON.stringify(childOut)}] });
    ${self}
    child.stdout.once("data", () => console.log(child.pid, process.pid));
    setInterval(() => {}, 1000);`;

  it.each([
    ["ignores SIGTERM, and so does its child", DEAF, "inherit"],
    ["ends on SIGTERM, but its child does not and holds setup's pipe", "", "inherit"],
    ["ends on SIGTERM, but its child does not and has let go of setup", "", "ignore"],
  ])("waits until both are gone when the program %s", async (_, self, childOut) => {
    const w = new World();
    const ctx = await w.ctx();
    ctx.io = { ...ctx.io, exec: nodeExec(process.env) };
    const all = background(ctx);
    const up = open<number[]>();
    all.start(PROGRAM, FAILED, ({ io }) =>
      io.exec.run(process.execPath, ["-e", program(self, childOut)], { onOutput: (text) => up.end(text.trim().split(" ").map(Number)) }),
    );
    const pids = await up.work();
    expect(pids.map(alive)).toEqual([true, true]);
    await all.stopAll();
    expect(pids.map(alive)).toEqual([false, false]);
    expect(w.out).toEqual([]);
  }, 20_000);
});
