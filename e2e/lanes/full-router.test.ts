// Lane "full", second half (docs/integration/nightly.md): the router is full, also for what cannot wait
// (files-api.md §3.3). Its storage budget counts, not the disk it runs on, so this router has a budget of 20 MB. What
// each side makes waits whole on its disk and says why, a session goes on where it is, and once there is room everything
// goes up by itself. test/no-card.test.ts has the step before: first copies wait, and live work still goes on.
import { describe, expect, it } from "vitest";
import { startStack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { bytesOf, converged, entryAt, laptopSpace, readAt, warnings, world, writeAt, type World as Files } from "../chaos/lib/files-world.ts";
import { checkSession, machineUp, makeWorld, newSession, settled, type World } from "../chaos/lib/power-world.ts";
import { ask, laneGate } from "./lib/lane.ts";

const MB = 1_000_000;
const { env, binaries } = await laneGate();
/** 16 MB go up as a first copy, then 5 MB as a change to that project: past the budget and its last part. */
const NUMBERS = { storageBudgetBytes: 20 * MB, doRoomReserveBytes: MB };
const FROM = { laptop: "proj/from-laptop.md", cloud: "proj/from-server.md" };
const ANSWER = "proj/answer.md";

describe("a full router", () => {
  const stack = useStack(() => startStack({ env, binaries, routerNumbers: NUMBERS }));
  let w: World;
  let f: Files;
  let sid: string;
  const prompts: string[] = [];

  /** Whether the status that the phone sees says that the router takes nothing more. */
  const full = async (): Promise<boolean> => ((await w.phone.status()).storage as { full?: boolean }).full === true;

  it("the laptop fills the router, and the status says so", async () => {
    w = await makeWorld(stack());
    f = world(stack());
    await machineUp(w);
    writeAt(f.laptopRoot, "proj/notes.md", "the first text\n");
    writeAt(f.laptopRoot, "proj/big.bin", bytesOf("big", 16 * MB));
    await converged(f, "the project is on every side", (t) => t.size === 2, undefined, "proj");
    sid = await newSession(w, "full-router");
    prompts.push(await ask(w, sid, "laptop", "fake:echo said while there is room"));
    expect(await full()).toBe(false);
    writeAt(f.laptopRoot, "proj/more.bin", bytesOf("more", 5 * MB));
    await converged(f, "the last file that fits is on every side", (t) => t.size === 3, undefined, "proj");
    await waitFor("the phone says that the router is full", async () => ((await full()) ? true : undefined), { timeoutMs: 30_000 });
    expect((await warnings(f)).some((x) => x.code === "storage_over_budget"), "the warning").toBe(true);
  });

  it("what both sides make waits whole on its disk, and the session goes on", async () => {
    for (const [root, path] of [[f.laptopRoot, FROM.laptop], [f.machineRoot, FROM.cloud]] as const) writeAt(root, path, `${path}, made on a full router\n`);
    await waitFor("the laptop says that its upload failed", async (seen) => {
      const s = await laptopSpace(f);
      seen.value = s;
      return s.state === "error" && s.pendingUploads > 0 ? true : undefined;
    }, { timeoutMs: 60_000 });
    expect((await w.s.dav.put("from-phone.md", "x")).status, "a file app is told that there is no room").toBe(507);
    prompts.push(await ask(w, sid, "laptop", `fake:write ${ANSWER} an answer beside a full router\nfake:echo said on a full router`));
    await checkSession(w, sid, prompts);
    expect(readAt(f.laptopRoot, ANSWER)?.toString()).toBe("an answer beside a full router");
    for (const [root, path] of [[f.laptopRoot, FROM.laptop], [f.machineRoot, FROM.cloud]] as const) {
      expect(await entryAt(f, path), `${path} is not in the router`).toBeNull();
      expect(readAt(root, path)?.toString()).toBe(`${path}, made on a full router\n`);
    }
  });

  it("a session does not leave without the part that only the laptop has", async () => {
    const res = await w.phone.runOn(sid, w.machineId, "turn_end", [202, 503, 507]);
    expect(res.status, JSON.stringify(res.body)).toBe(507);
    await settled(w, sid, "laptop");
  });

  it("with room again everything goes up by itself, and the session moves whole", async () => {
    await w.phone.stepUp();
    await w.phone.web("PATCH", "/v1/settings", { storageBudgetBytes: 2 * 1024 ** 3 });
    // The new budget ends every wait, far sooner than uploadHoldRetryMs, after which a device would ask again.
    await converged(f, "every file is on every side", (t) => t.size === 6 && [FROM.laptop, FROM.cloud, ANSWER].every((p) => t.has(p)), undefined, "proj");
    await waitFor("the laptop's status is quiet", async (seen) => {
      const s = await laptopSpace(f);
      seen.value = s;
      return s.state === "idle" ? true : undefined;
    }, { timeoutMs: 60_000 });
    expect(await full()).toBe(false);
    for (const side of ["cloud", "laptop"] as const) prompts.push(await ask(w, sid, side, `fake:echo said on the ${side} with room again`));
    await checkSession(w, sid, prompts);
  });
});
