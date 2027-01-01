// A PC that joins a workspace: its folder, and a hub from before Windows, which refuses it.
import { describe, expect, it, vi } from "vitest";
import { parseJoinArgs } from "../../src/join/args.ts";
import { joinRun } from "../../src/join/run.ts";
import { JoinWorld } from "../join/world.ts";
import { inside, onPc, onWindowsHere, PC_BIN, WindowsPc } from "../helpers/windows-pc.ts";

vi.mock("node:path", () => import("./paths.ts"));
onWindowsHere();

const stop = (work: Promise<unknown>) => work.then(() => expect.fail("it did not stop"), (e: unknown) => e);

function newPc() {
  const pc = new WindowsPc(new JoinWorld());
  const { w } = pc;
  w.hostname = "DESKTOP-7Q2";
  const join = async (...argv: string[]) => {
    const args = parseJoinArgs(argv);
    if ("text" in args) throw new Error(args.text);
    const ctx = await w.ctx();
    ctx.opts = args.opts;
    try {
      return await joinRun(ctx, args);
    } finally {
      await ctx.exit?.run();
    }
  };
  return { pc, w, join };
}

describe("a PC that joins", () => {
  it("tells the program what it is, and a no leaves nothing outside Lunafold's own folder", async () => {
    const { pc, w, join } = newPc();
    const outside = pc.outsideFiles();
    w.hub1.answers = ["no"];
    expect(await stop(join("my-workspace"))).toMatchObject({ code: "no", message: "MacBook-Pro said no. Nothing was changed." });
    expect(w.hub1.asked).toMatchObject([{ name: "DESKTOP-7Q2", os: "windows" }]);
    expect(pc.outsideFiles()).toEqual(outside);
    expect(w.fs.files.has(inside(`${PC_BIN}\\lunafold.exe`))).toBe(false);
  });
});
