// Lane "full", second half (docs/integration/nightly.md): the router is full, also for what cannot wait
// (files-api.md §3.3). Its storage budget counts, not the disk it runs on, so this router has a budget of 20 MB. What
// each computer makes waits whole on its disk and says why, a conversation that somebody types goes on where it is, and
// once there is room everything goes up by itself. test/no-card.test.ts has the step before: first copies wait, and live
// work still goes on.
import { describe, expect, it } from "vitest";
import { Elsewhere } from "../src/elsewhere.ts";
import type { Laptop } from "../src/instances.ts";
import { startStack } from "../src/stack.ts";
import { comesTo, knownAt, sessionAt, talks, withReplies } from "../src/talk.ts";
import { TypedClaude } from "../src/typed.ts";
import { useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { bytesOf, converged, entryAt, laptopSpace, readAt, sides, warnings, writeAt, type World } from "../chaos/lib/files-world.ts";
import { laneGate } from "./lib/lane.ts";

const MB = 1_000_000;
const { env, binaries } = await laneGate();
/**
 * 16 MB go up as a first copy, then 5 MB come from a third computer: past the budget and its last part. Their names are
 * none of weights: such a file would go the way of big files here (contracts/data.md §2.1).
 */
const NUMBERS = { storageBudgetBytes: 20 * MB, doRoomReserveBytes: MB };
const FROM = { laptop: "proj/from-laptop.md", other: "proj/from-other.md" };

describe("a full router", () => {
  const stack = useStack(() => startStack({ env, binaries, routerNumbers: NUMBERS }));
  let w: World;
  let sid: string;
  let elsewhere: Elsewhere;
  const said: string[] = [];

  /** Somebody goes on in the conversation on `l`. */
  const typed = async (l: Laptop, text: string): Promise<void> => {
    sid = await talks("claude", l, "proj", [text], sid);
    said.push(...withReplies(text));
    expect(knownAt("claude", l, sid), `the conversation on ${l.o.deviceName}`).toEqual(said);
  };

  const second = (): Laptop => w.s.moreLaptops[0]!;
  /** Whether the status that the phone sees says that the router takes nothing more. */
  const full = async (): Promise<boolean> => ((await w.phone.status()).storage as { full?: boolean }).full === true;

  it("the laptop fills the router, and the status says so", async () => {
    w = await sides(stack());
    elsewhere = await Elsewhere.add(w.s, "Study");
    writeAt(w.laptopRoot, "proj/notes.md", "the first text\n");
    writeAt(w.laptopRoot, "proj/big.dat", bytesOf("big", 16 * MB));
    await converged(w, "the project is on every side", (t) => t.size === 2, undefined, "proj");
    await typed(w.laptop, "said while there is room");
    await comesTo(w.phone, "claude", sid, w.laptop, second());
    expect(await full()).toBe(false);
    // A computer keeps a file that does not fit (state.md §2.5), but the router takes what another one sent at the same moment.
    await elsewhere.saves("proj/more.dat", bytesOf("more", 5 * MB));
    await converged(w, "the file that goes past the budget is on every side", (t) => t.size === 3, undefined, "proj");
    await waitFor("the phone says that the router is full", async () => ((await full()) ? true : undefined), { timeoutMs: 30_000 });
    expect((await warnings(w)).some((x) => x.code === "storage_over_budget"), "the warning").toBe(true);
  });

  it("what both sides make waits whole on its disk, and the conversation goes on where it is", async () => {
    for (const [root, path] of [[w.laptopRoot, FROM.laptop], [w.other.root, FROM.other]] as const) writeAt(root, path, `${path}, made on a full router\n`);
    await waitFor("the laptop says that its upload failed", async (seen) => {
      const s = await laptopSpace(w);
      seen.value = s;
      return s.state === "error" && s.pendingUploads > 0 ? true : undefined;
    }, { timeoutMs: 60_000 });
    await expect(elsewhere.saves("from-elsewhere.md", "x"), "another computer is told that there is no room").rejects.toMatchObject({ status: 507 });
    await typed(w.laptop, "said on a full router");
    for (const [root, path] of [[w.laptopRoot, FROM.laptop], [w.other.root, FROM.other]] as const) {
      expect(await entryAt(w, path), `${path} is not in the router`).toBeNull();
      expect(readAt(root, path)?.toString()).toBe(`${path}, made on a full router\n`);
    }
  });

  it("the other computer says where the newest messages are, and takes no message by mistake", async () => {
    const other = second();
    const before = withReplies("said while there is room");
    expect(knownAt("claude", other, sid)).toEqual(before);
    await waitFor("the laptop's reply rests, also without room (modes.md §5.7)", async (seen) => {
      const { lease } = await sessionAt(w.phone, other, sid);
      seen.value = lease;
      return lease === null ? true : undefined;
    }, { timeoutMs: 60_000 });
    const t = await TypedClaude.open(other, "proj", sid);
    try {
      expect(await t.says("said too early")).toContain(`the newest messages of this session are still on ${w.laptop.o.deviceName}`);
      await t.exit();
    } finally {
      t.kill();
    }
    expect(knownAt("claude", other, sid)).toEqual(before);
  });

  it("with room again everything goes up by itself, and the conversation goes on at both", async () => {
    await w.phone.stepUp();
    await w.phone.web("PATCH", "/v1/settings", { storageBudgetBytes: 2 * 1024 ** 3 });
    // The new budget ends every wait, far sooner than uploadHoldRetryMs, after which a device would ask again.
    await converged(w, "every file is on every side", (t) => t.size === 5 && [FROM.laptop, FROM.other].every((p) => t.has(p)), undefined, "proj");
    await waitFor("the laptop's status is quiet", async (seen) => {
      const s = await laptopSpace(w);
      seen.value = s;
      return s.state === "idle" ? true : undefined;
    }, { timeoutMs: 60_000 });
    expect(await full()).toBe(false);
    await comesTo(w.phone, "claude", sid, w.laptop, second());
    await typed(second(), "said on the other computer with room again");
    await comesTo(w.phone, "claude", sid, second(), w.laptop);
    await typed(w.laptop, "said on the laptop with room again");
    await comesTo(w.phone, "claude", sid, w.laptop, second());
  });
});
