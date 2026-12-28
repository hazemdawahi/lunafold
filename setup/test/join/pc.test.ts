// The last lines of a PC that joins, and those of the same command on a PC that is in already (config.md §7, D-1123).
import { expect, it, vi } from "vitest";
import { ApiError } from "../../src/errors.ts";
import { parseJoinArgs } from "../../src/join/args.ts";
import { joinRun } from "../../src/join/run.ts";
import { onPc, onWindowsHere, WindowsPc } from "../helpers/windows-pc.ts";
import { JoinWorld, LINE, TODAY } from "./world.ts";

vi.mock("node:path", () => import("../windows/paths.ts"));
onWindowsHere();

const IN = "ok This computer is in my-workspace already.";
/** A PC whose hub sees it `helloTakes` ms after its program was started. Answers what stands on the screen after a run. */
function newPc(helloTakes: number) {
  const { w } = new WindowsPc(new JoinWorld());
  w.env.LUNAFOLD_SESSIONS = "on";
  w.hub1.helloTakes = helloTakes;
  if (w.firstLook !== null) w.firstLook = { ...w.firstLook, folders: [{ path: onPc("~/dev"), why: "named", projects: 0, lastProject: null }] };
  // The person reads it from the lines of this run.
  w.number = () => w.out.findLast((line) => /^\s*\d \d \d\s*$/.test(line))?.replace(/\s/g, "") ?? "";
  const join = async (...argv: string[]): Promise<string[]> => {
    const args = parseJoinArgs(argv);
    if ("text" in args) throw new Error(args.text);
    const ctx = await w.ctx();
    ctx.opts = args.opts;
    const from = w.out.length;
    try {
      await joinRun(ctx, args);
    } finally {
      await ctx.exit?.run();
    }
    return w.out.slice(from);
  };
  return { w, join };
}

it("a PC that its hub sees has nothing to do", async () => {
  const { join } = newPc(0);
  expect(await join(LINE)).toContain("(full) this computer is in my-workspace.");
  expect((await join()).at(-1)).toBe(`${IN} Nothing to do.`);
});

it("one that it does not see reads so each time, with the way on", async () => {
  const { w, join } = newPc(Number.POSITIVE_INFINITY);
  const last = ["(almost full) your hub does not see this computer yet.", "Next: run `lunafold doctor` in a new window. It says what is wrong."];
  expect((await join(LINE)).slice(-2)).toEqual(last);
  expect((await join()).slice(-3)).toEqual([IN, ...last]);
  w.screen.check();
});

it("on a used-up day it reads the time", async () => {
  const { w, join } = newPc(0);
  await join(LINE);
  const resetAt = TODAY + 4 * 3_600_000;
  w.hub1.before = () => {
    throw new ApiError("router", 503, "platform_quota_exceeded", "Router: used up", true, undefined, { quota: "doRowsWrittenPerDay", resetAt });
  };
  const last = ["(almost full) your hub rests: Cloudflare's limit for today is reached.", "Next: wait until 00:00 tomorrow. It goes on by itself then."];
  expect((await join()).slice(-3)).toEqual([IN, ...last]);
  w.screen.check();
});
