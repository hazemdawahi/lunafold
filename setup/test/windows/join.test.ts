// A PC that joins a workspace: its folder, and a hub from before Windows, which refuses it.
import { describe, expect, it, vi } from "vitest";
import { parseJoinArgs } from "../../src/join/args.ts";
import { joinRun } from "../../src/join/run.ts";
import { ApiError } from "../../src/errors.ts";
import { JoinWorld, LINE } from "../join/world.ts";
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
  it("says to update the computer that made the hub, when the hub knows no Windows", async () => {
    const { pc, w, join } = newPc();
    const outside = pc.outsideFiles();
    w.hub1.before = (call) => {
      if (call.startsWith("POST /v1/join-requests")) throw new ApiError("router", 422, "invalid_request", "Router: os", false, undefined, { field: "os" });
    };
    expect(await stop(join(LINE))).toMatchObject({
      code: "hub_too_old",
      message: "Your hub is an older version and cannot take a computer with Windows yet.",
      hint: expect.stringMatching(/^update it on .+: `npx\u00a0lunafold init`\nThen run this again\.$/),
    });
    expect(pc.outsideFiles()).toEqual(outside);
    expect(w.fs.files.has(inside(`${PC_BIN}\\lunafold.exe`))).toBe(false);
  });

  it("names the command of the other computer, and not its own, when nobody has confirmed the hub", async () => {
    const { w, join } = newPc();
    w.hub1.passkeys = false;
    expect(await stop(join(LINE))).toMatchObject({ code: "no_passkey", hint: "run `npx\u00a0lunafold` again on the computer that made it. It goes on from there." });
  });
});
