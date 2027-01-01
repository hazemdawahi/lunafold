// Chaos: files (docs/chaos/chaos-files.md, docs/PLAN.md "Chaos test", agent 3 first half). Two sides with the whole
// folder: the laptop, and beside it the server or, without sessions of our own, a second computer. A third computer writes
// while they cannot sync, since only a machine of the signed list changes a file (contracts/trust.md §3.6). Conflicts then, mass deletes around the guard threshold, and big files around the size caps, on the real binaries.
// Every scenario waits for a proven point, injects the fault, checks from the router's state that it landed there, and
// after recovery checks that no version was lost, no partial file appeared, and all sides converged.
import { existsSync, readdirSync, renameSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it, onTestFinished } from "vitest";
import { conflictCopyPath } from "../../contracts/ts/src/files-service.ts";
import { DEFAULTS, FREE_PLAN_DEFAULTS } from "../../contracts/ts/src/index.ts";
import { DataWay, GIB, SaidDisk, wrongWith, writeBig } from "../src/big-files.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { bigFilesOn, sessionsOn } from "../src/position.ts";
import { CONFLICT_COPY, sha256, step } from "../src/scenario.ts";
import { serverHolds } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack, type Stack } from "../src/stack.ts";
import { TypedClaude } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { DavClient } from "../src/webdav.ts";
import {
  bytesOf,
  chunksOfBytes,
  conflictList,
  contentIdOfChunks,
  converged,
  corruptBlobs,
  entryAt,
  guardList,
  hashesEverywhere,
  historyOf,
  holdsWhatTheHubHas,
  laptopOffline,
  laptopOnline,
  local,
  readAt,
  removeAt,
  routerIds,
  runOnServer,
  sameMap,
  Sampler,
  saves,
  sides,
  SYNC_MS,
  daemonProcess,
  missingBlobs,
  sha256OfFile,
  tempFiles,
  third,
  trackedFiles,
  warnings,
  webCommit,
  webPutChange,
  world,
  writeAt,
  type AtHub,
  type Side,
  type World,
} from "./lib/files-world.ts";
import { editorOpen, editorSave } from "./lib/sessions-checks.ts";
import { MiB, downloadInFlight, stalledBody, uploadInFlight } from "./lib/files-big.ts";
import {
  allGuardIds,
  bringsBack,
  confirmGuard,
  deletesThem,
  deletesWait,
  deleteThreshold,
  deletedRows,
  deletedUnder,
  holdsExactly,
  newPendingGuard,
  rejectGuard,
  restoreBefore,
  restoreDeletedRow,
  restores,
  writePool,
  type Pool,
} from "./lib/files-guard.ts";
import { recoverAfterFailure } from "./lib/recover.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`files chaos waits for: ${gate.missing.join("; ")}`, () => {});
}

const idOf = (b: string | Buffer): string => contentIdOfChunks(chunksOfBytes(Buffer.isBuffer(b) ? b : Buffer.from(b)));

/** After a failed test, once its faults are undone (lib/recover.ts): the other side runs and all hold the same files. */
async function settledAfterFailure(s: Stack): Promise<void> {
  const w = await sides(s);
  await converged(w, "after the failed test");
}

/** Paths below `dir` whose name is a conflict copy of `name` (state.md §8). */
function copiesOf(t: Map<string, string>, dir: string, stem: string): string[] {
  return [...t.keys()].filter((p) => p.startsWith(`${dir}/${stem} (conflict from `) && CONFLICT_COPY.test(p));
}

/**
 * Both devices cut off at once: the laptop loses the network (test hook) and the other side is frozen (SIGSTOP). `edit`
 * runs while neither can sync; that side is thawed and the laptop reconnected afterwards, also on failure.
 */
async function whileCutOff(w: World, edit: () => Promise<void>): Promise<void> {
  await laptopOffline(w);
  const other = w.other.process();
  other.killGroup("SIGSTOP");
  try {
    await edit();
  } finally {
    other.killGroup("SIGCONT");
    await laptopOnline(w);
  }
}

/**
 * The proven point of an offline edit: the edit is on the laptop's disk, a scan had time to see it (the watcher's
 * debounce), and the laptop is still cut off. The syncer's status does not show it (its Storage client retries inside
 * the call while the network is off), so the router's entry is what the caller checks next.
 */
async function laptopHoldsEdits(w: World): Promise<void> {
  await sleep(DEFAULTS.fileSyncDebounceMs + 500); // hold the fault while a scan sees the edit
  const st = await w.laptop.control.status();
  expect(st.router.connected, "the laptop is still cut off").toBe(false);
}

describe.skipIf(gate.binaries === null)("conflicts while the sides cannot sync (state.md §8)", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  recoverAfterFailure(stack, { then: settledAfterFailure });
  let w: World;
  let more: Side;

  it("the other side runs and follows the laptop", async () => {
    w = await step("the other side is online", "local provider, runner; a second daemon", () => sides(stack()));
    writeAt(w.laptopRoot, "seed.txt", "seed\n");
    await step("a laptop file reaches the router and the other side", "A1 on both devices", () => converged(w, "seed", (t) => t.has("seed.txt")));
    more = await step("a third computer is there", "a third daemon", () => third(stack()));
  });

  it("C1 text and binary: laptop offline, other side frozen, a third computer saves; every version is kept, and nobody without a key writes", async () => {
    const v0 = { text: "v0 written on the laptop\n", bin: bytesOf("c1-bin-v0", 300_000) };
    writeAt(w.laptopRoot, "c1/notes.txt", v0.text);
    writeAt(w.laptopRoot, "c1/image.bin", v0.bin);
    await converged(w, "c1 seeded", (t) => t.get("c1/notes.txt") === idOf(v0.text) && t.get("c1/image.bin") === idOf(v0.bin));
    const notes0 = await entryAt(w, "c1/notes.txt");
    if (notes0 === null || notes0.version === undefined) throw new Error("the seed entry is missing");

    const v = {
      third: "v1 saved on the third computer\n",
      page: "v1 saved in the web page editor\n",
      laptop: "v1 edited on the laptop while offline\n",
      other: "v1 edited on the other side while it was frozen\n",
      thirdBin: bytesOf("c1-bin-third", 280_000),
      laptopBin: bytesOf("c1-bin-laptop", 310_000),
      otherBin: bytesOf("c1-bin-other", 290_000),
    };
    await whileCutOff(w, async () => {
      await step("the third computer saves both", "A1 upload", async () => {
        await saves(w, more, "c1/notes.txt", v.third);
        await saves(w, more, "c1/image.bin", v.thirdBin);
      });
      await step("the page and a file app change nothing", "state.md §18.2 step 1; webdav.md §13", async () => {
        for (const version of [notes0.version as number, (await entryAt(w, "c1/notes.txt"))?.version as number]) {
          const res = await webCommit(w, [await webPutChange(w, "c1/notes.txt", Buffer.from(v.page), { version })], { autoParents: true }, [403]);
          expect([res.status, (res.body as { error?: { details?: unknown } }).error?.details]).toEqual([403, { reason: "unsigned" }]);
        }
        expect((await w.s.dav.request("PUT", "c1/notes.txt", { body: v.page, headers: { "content-type": "text/plain" } })).status).toBe(404);
      });
      writeAt(w.laptopRoot, "c1/notes.txt", v.laptop);
      writeAt(w.laptopRoot, "c1/image.bin", v.laptopBin);
      writeAt(w.other.root, "c1/notes.txt", v.other);
      writeAt(w.other.root, "c1/image.bin", v.otherBin);
      await step("proven point: the laptop holds edits it cannot upload, the router still has the third computer's versions", "A1 pending uploads; laptop network hook (N7)", async () => {
        await laptopHoldsEdits(w);
        expect((await entryAt(w, "c1/notes.txt"))?.contentId).toBe(idOf(v.third));
        expect((await entryAt(w, "c1/image.bin"))?.contentId).toBe(idOf(v.thirdBin));
      });
    });

    const want = {
      notes: [v.third, v.laptop, v.other].map(idOf),
      image: [v.thirdBin, v.laptopBin, v.otherBin].map(idOf),
    };
    const tree = await step("after reconnecting every side converges and every version is kept", "A1 conflict copies (state.md §8, §8.1)", () =>
      converged(w, "c1 after reconnect", (t) => copiesOf(t, "c1", "notes").length === 2 && copiesOf(t, "c1", "image").length === 2),
    );
    expect(tree.get("c1/notes.txt")).toBe(idOf(v.third));
    expect(tree.get("c1/image.bin")).toBe(idOf(v.thirdBin));
    expect([...copiesOf(tree, "c1", "notes").map((p) => tree.get(p)), tree.get("c1/notes.txt")].sort()).toEqual([...want.notes].sort());
    expect([...copiesOf(tree, "c1", "image").map((p) => tree.get(p)), tree.get("c1/image.bin")].sort()).toEqual([...want.image].sort());
    const names = [...copiesOf(tree, "c1", "notes"), ...copiesOf(tree, "c1", "image")].map((p) => p.replace(/ \d{4}-\d{2}-\d{2} \d{6}/, ""));
    expect(names.sort()).toEqual(
      [
        "c1/image (conflict from e2e-laptop).bin",
        `c1/image (conflict from ${w.other.name}).bin`,
        "c1/notes (conflict from e2e-laptop).txt",
        `c1/notes (conflict from ${w.other.name}).txt`,
      ].sort(),
    );
    const listed = (await conflictList(w)).filter((e) => e.path.startsWith("c1/"));
    expect(listed.map((e) => [e.path, e.conflictOf?.path]).sort()).toEqual([...copiesOf(tree, "c1", "notes"), ...copiesOf(tree, "c1", "image")].map((p) => [p, p.includes("/notes ") ? "c1/notes.txt" : "c1/image.bin"]).sort());
    const h = await hashesEverywhere(w, "c1");
    expect(h.laptop).toEqual(h.router);
    expect(h.other).toEqual(h.router);
  });

  it("C2 edit against delete, both ways: the edit survives, the delete stays in history", async () => {
    const v0 = "edit-delete v0\n";
    for (const n of ["a", "b", "c"]) writeAt(w.laptopRoot, `c2/${n}.txt`, `${n} ${v0}`);
    await converged(w, "c2 seeded", (t) => ["a", "b", "c"].every((n) => t.get(`c2/${n}.txt`) === idOf(`${n} ${v0}`)));
    const v = { thirdA: "a edited on the third computer\n", laptopB: "b edited on the offline laptop\n", otherC: "c edited on the frozen other side\n" };
    await whileCutOff(w, async () => {
      removeAt(w.laptopRoot, "c2/a.txt"); // the laptop deletes a, the third computer edits it
      await saves(w, more, "c2/a.txt", v.thirdA);
      await saves(w, more, "c2/b.txt", null); // the third computer deletes b, the laptop edits it
      writeAt(w.laptopRoot, "c2/b.txt", v.laptopB);
      writeAt(w.other.root, "c2/c.txt", v.otherC); // the frozen side edits c, the laptop deletes it once back
      await step("proven point: the laptop holds its delete and edit, the router has the third computer's", "A1 pending uploads; N7", async () => {
        await laptopHoldsEdits(w);
        expect(await entryAt(w, "c2/b.txt")).toBeNull();
        expect((await entryAt(w, "c2/a.txt"))?.contentId).toBe(idOf(v.thirdA));
      });
      await laptopOnline(w);
      removeAt(w.laptopRoot, "c2/c.txt");
      await step("proven point: the laptop's delete of c is committed while the frozen side holds an edit of c", "A1 delete; router", () =>
        waitFor("c2/c.txt deleted in the router", async () => ((await entryAt(w, "c2/c.txt")) === null ? true : undefined), { timeoutMs: 30_000 }),
      );
    });
    const tree = await converged(w, "c2 after reconnect", (t) => t.get("c2/a.txt") === idOf(v.thirdA) && t.get("c2/b.txt") === idOf(v.laptopB) && t.get("c2/c.txt") === idOf(v.otherC));
    expect([...tree.keys()].filter((p) => p.startsWith("c2/")).sort()).toEqual(["c2/a.txt", "c2/b.txt", "c2/c.txt"]);
    const hb = await historyOf(w, "c2/b.txt");
    expect(hb.map((x) => x.op)).toContain("delete");
    expect(hb[0]?.entry?.contentId).toBe(idOf(v.laptopB));
    const hc = await historyOf(w, "c2/c.txt");
    expect(hc.some((x) => x.entry?.contentId === idOf(v.otherC)), "the other side's edit of c is in c's history").toBe(true);
  });

  it("C3 rename against edit: the moved bytes and the edit both survive", async () => {
    const v0 = { a: "a v0\n", b: "b v0\n" };
    writeAt(w.laptopRoot, "c3/a.txt", v0.a);
    writeAt(w.laptopRoot, "c3/b.txt", v0.b);
    await converged(w, "c3 seeded", (t) => t.get("c3/a.txt") === idOf(v0.a) && t.get("c3/b.txt") === idOf(v0.b));
    const v = { laptopA: "a edited on the offline laptop\n", thirdB: "b edited on the third computer\n" };
    await whileCutOff(w, async () => {
      await holdsWhatTheHubHas(w, more, "c3/a.txt");
      renameSync(local(more.root, "c3/a.txt"), local(more.root, "c3/a-moved.txt")); // the third computer renames a
      await waitFor("the hub has the rename", async () => ((await entryAt(w, "c3/a.txt")) === null && (await entryAt(w, "c3/a-moved.txt")) !== null ? true : undefined), { timeoutMs: SYNC_MS });
      writeAt(w.laptopRoot, "c3/a.txt", v.laptopA); // while the laptop edits it
      renameSync(local(w.laptopRoot, "c3/b.txt"), local(w.laptopRoot, "c3/b-moved.txt")); // the laptop renames b
      await saves(w, more, "c3/b.txt", v.thirdB); // while the third computer edits it
      await laptopHoldsEdits(w);
      expect(await entryAt(w, "c3/a.txt")).toBeNull();
      expect(await entryAt(w, "c3/b-moved.txt")).toBeNull();
    });
    const tree = await converged(
      w,
      "c3 after reconnect",
      (t) => t.get("c3/a.txt") === idOf(v.laptopA) && t.get("c3/a-moved.txt") === idOf(v0.a) && t.get("c3/b.txt") === idOf(v.thirdB) && t.get("c3/b-moved.txt") === idOf(v0.b),
    );
    expect([...tree.keys()].filter((p) => p.startsWith("c3/")).sort()).toEqual(["c3/a-moved.txt", "c3/a.txt", "c3/b-moved.txt", "c3/b.txt"]);
  });

  // The space folds case only on a macOS laptop (e2e/src/stack.ts); on a case-sensitive laptop a case-only rename is
  // an ordinary rename, which C3 covers.
  it.skipIf(process.platform !== "darwin")("C4 case-only renames in a case-insensitive space: one entry per fold, nothing lost", async () => {
    expect(w.s.space.caseInsensitive, "the space folds case (macOS laptop)").toBe(true);
    const v0 = { readme: "readme v0\n", notes: "notes v0\n" };
    writeAt(w.laptopRoot, "c4/Readme.md", v0.readme);
    writeAt(w.laptopRoot, "c4/Notes.md", v0.notes);
    await converged(w, "c4 seeded", (t) => t.get("c4/Readme.md") === idOf(v0.readme) && t.get("c4/Notes.md") === idOf(v0.notes));
    const listing = (root: string): string[] => readdirSync(local(root, "c4")).filter((n) => !n.startsWith(".")).sort();

    await step("the laptop renames Readme.md to README.md; the other side and the router follow", "A1 case-only rename (state.md §5.3)", async () => {
      renameSync(local(w.laptopRoot, "c4/Readme.md"), local(w.laptopRoot, "c4/README.md"));
      await converged(w, "c4 rename", (t) => t.get("c4/README.md") === idOf(v0.readme) && !t.has("c4/Readme.md"));
      expect(listing(w.other.root)).toEqual(["Notes.md", "README.md"]);
      expect(readAt(w.other.root, "c4/README.md")?.toString()).toBe(v0.readme);
    });

    const v = { third: "notes edited on the third computer\n", laptop: "NOTES renamed and edited on the offline laptop\n" };
    await step("the offline laptop renames Notes.md to NOTES.md and edits it while the third computer edits Notes.md", "A1 conflicts with case folding", async () => {
      await whileCutOff(w, async () => {
        await saves(w, more, "c4/Notes.md", v.third);
        renameSync(local(w.laptopRoot, "c4/Notes.md"), local(w.laptopRoot, "c4/NOTES.md"));
        writeAt(w.laptopRoot, "c4/NOTES.md", v.laptop);
        await laptopHoldsEdits(w);
        expect((await entryAt(w, "c4/Notes.md"))?.contentId).toBe(idOf(v.third));
      });
      const tree = await converged(w, "c4 conflict", (t) => {
        const ids = [...t].filter(([p]) => p.startsWith("c4/")).map(([, id]) => id);
        return ids.includes(idOf(v.third)) && ids.includes(idOf(v.laptop));
      });
      const paths = [...tree.keys()].filter((p) => p.startsWith("c4/"));
      expect(new Set(paths.map((p) => p.toLowerCase())).size, `one entry per fold: ${paths.join(", ")}`).toBe(paths.length);
      expect(listing(w.laptopRoot)).toEqual(listing(w.other.root));
    });
  });

  it("C5 a folder against a file at the same path, both ways", async () => {
    writeAt(w.laptopRoot, "c5/keep.txt", "keep\n");
    await converged(w, "c5 seeded", (t) => t.has("c5/keep.txt"));
    const v = { thirdX: "file x from the third computer\n", inner: "inner from the laptop\n", thirdZ: "z from the third computer\n", laptopY: "file y from the laptop\n" };
    await whileCutOff(w, async () => {
      writeAt(w.laptopRoot, "c5/x/inner.txt", v.inner); // the laptop makes folder x
      await saves(w, more, "c5/x", v.thirdX); // the third computer makes file x
      await saves(w, more, "c5/y/z.txt", v.thirdZ); // the third computer makes folder y
      writeAt(w.laptopRoot, "c5/y", v.laptopY); // the laptop makes file y
      await laptopHoldsEdits(w);
    });
    const tree = await converged(w, "c5 after reconnect", (t) => {
      const ids = [...t].filter(([p]) => p.startsWith("c5/"));
      return t.get("c5/x") === idOf(v.thirdX) && t.get("c5/y/z.txt") === idOf(v.thirdZ) && ids.some(([, id]) => id === idOf(v.inner)) && ids.some(([, id]) => id === idOf(v.laptopY));
    });
    const paths = [...tree.keys()].filter((p) => p.startsWith("c5/")).map((p) => p.replace(/ \d{4}-\d{2}-\d{2} \d{6}/, "")).sort();
    expect(paths).toEqual(["c5/keep.txt", "c5/x", "c5/x (conflict from e2e-laptop)/inner.txt", "c5/y (conflict from e2e-laptop)", "c5/y/z.txt"]);
  });
});

/** Starts a session on `deviceId` from the phone and waits until its first turn ended there. */
async function sessionTurn(w: World, prompt: string, deviceId: string): Promise<string> {
  const req = await w.phone.createSession(w.s.space.spaceId, prompt, "", undefined, deviceId);
  const id = await waitFor(
    "the session request is created",
    async (seen) => {
      const r = await w.phone.sessionRequest(req.requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
    },
    { timeoutMs: 90_000 },
  );
  await turnEnded(w, id, deviceId, 1);
  return id;
}

/** Waits until the session is idle with `turns` turns ended, the last one on `deviceId`, each run once. */
async function turnEnded(w: World, sessionId: string, deviceId: string, turns: number): Promise<void> {
  await waitFor(
    `turn ${turns} of ${sessionId} ended on ${deviceId}`,
    async (seen) => {
      const ss = await w.phone.session(sessionId);
      const events = await w.phone.allEvents(sessionId);
      const started = events.filter((e) => e.type === "turn.started");
      const ended = events.filter((e) => e.type === "turn.ended");
      seen.value = { state: ss.state, last: ss.lastHolderDeviceId, started: started.length, ended: ended.length };
      if (started.length > turns) throw new Error(`more turns started than prompted: ${started.length}`);
      return ss.state === "idle" && ended.length === turns && ss.lastHolderDeviceId === deviceId && ended.at(-1)?.deviceId === deviceId ? true : undefined;
    },
    { timeoutMs: 90_000, intervalMs: 300 },
  );
}

/**
 * An agent on this computer removes `dir` in a reply: in a session of ours from the phone, or in a typed one. The answer's
 * `goesOn` proves that the conversation did not stop with it.
 */
async function agentRemoves(w: World, on: Laptop, dir: string): Promise<{ goesOn(): Promise<void> }> {
  if (sessionsOn) {
    const id = await sessionTurn(w, `fake:rm ${dir}\nfake:echo removed ${dir}`, on.o.boot.laptop.device.deviceId);
    return { goesOn: async () => expect((await w.phone.session(id)).state).toBe("idle") };
  }
  const typed = await TypedClaude.open(on, "");
  onTestFinished(() => typed.kill());
  expect(await typed.begins(`remove ${dir}`)).toBeNull();
  await typed.calls(`rm -rf ${dir}`);
  removeAt(on.spacePath, dir);
  await typed.ends(`removed ${dir}`);
  return {
    goesOn: async () => {
      expect(await typed.says("and what now?"), "the conversation goes on").toBeNull();
      await typed.exit();
    },
  };
}

describe.skipIf(gate.binaries === null)("mass deletes around the guard threshold (state.md §9, §18.7)", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  recoverAfterFailure(stack, { then: settledAfterFailure });
  let w: World;
  let pool: Pool;
  const poolEverywhere = (what: string): Promise<Map<string, string>> => converged(w, what, (t) => holdsExactly(t, "m", pool.files));
  /** The pool is `want` on every side, and on `side` too when it is a third one. */
  const poolOn = async (side: Side, what: string, want: Map<string, string>): Promise<void> => {
    await converged(w, what, (t) => holdsExactly(t, "m", want));
    if (side.root !== w.other.root) await converged({ ...w, other: side }, what, (t) => holdsExactly(t, "m", want));
  };
  let there = "";
  /** The session of ours on the server removes `dir` in its next reply. */
  const agentRemovesThere = async (dir: string): Promise<void> => {
    const prompt = `fake:rm ${dir}\nfake:echo removed ${dir} on the machine`;
    if (there === "") there = await sessionTurn(w, prompt, w.machineId);
    else {
      await w.phone.prompt(there, prompt);
      await turnEnded(w, there, w.machineId, 2);
    }
  };
  const without = (prefix: string): Map<string, string> => new Map([...pool.files].filter(([p]) => !p.startsWith(`${prefix}/`)));

  it("a pool of 120 files is on every side; the threshold is massDeleteMinFiles (50)", async () => {
    w = await sides(stack());
    pool = writePool(w, { a: 51, b: 50, c: 19 });
    await poolEverywhere("pool seeded");
    const tracked = await trackedFiles(w);
    expect(tracked).toBe(120);
    expect(deleteThreshold(tracked)).toBe(DEFAULTS.massDeleteMinFiles);
  });

  it("D0 the laptop renames m/a (51 files) to m/z and back: moves, not deletes (CR-35); no guard, every side follows", async () => {
    const moved = new Map([...pool.files].map(([p, id]) => [p.startsWith("m/a/") ? `m/z/${p.slice(4)}` : p, id]));
    renameSync(local(w.laptopRoot, "m/a"), local(w.laptopRoot, "m/z"));
    await converged(w, "D0 m/a moved to m/z", (t) => holdsExactly(t, "m", moved));
    renameSync(local(w.laptopRoot, "m/z"), local(w.laptopRoot, "m/a"));
    await poolEverywhere("D0 moved back");
    expect((await w.laptop.control.deletes()).deletes, "a move is not a mass delete").toEqual([]);
    // The 102 deletes of these moves are paired with puts of the same content, so they count neither now nor in the
    // laptop's massDeleteWindowMs: D2 below deletes 50 files inside that window and must still go through unheld.
  });

  it("D1 the agent on the laptop deletes 51 files: they wait there for the owner, the turn ends, and his no brings them back", async () => {
    const reply = await step("the agent removes m/a (51 files) in a turn on the laptop", "daemon ACP with the fake agent (fake:rm); a typed Claude", () => agentRemoves(w, w.laptop, "m/a"));
    await step("proven point: the laptop holds its 51 deletes, and nothing of them went out", "state.md §18.7", async () => {
      expect(await deletesWait(w.laptop)).toBe(51);
      expect(existsSync(local(w.laptopRoot, "m/a")), "the agent's delete stays on the laptop while it waits").toBe(false);
      expect(holdsExactly(await routerIds(w, "m"), "m", pool.files), "the router still has every file").toBe(true);
      expect(readAt(w.other.root, "m/a/a000.txt"), "and so has the other side").not.toBeNull();
      expect(await guardList(w), "the router was not asked").toEqual([]);
    });
    await reply.goesOn();
    await step("the owner says no: the laptop has the 51 files again", "lunafold sync reject", async () => {
      expect(await bringsBack(w.laptop)).toContain("51 files come back here from your hub.");
      await poolEverywhere("D1 brought back");
      expect((await w.laptop.control.deletes()).deletes).toEqual([]);
    });
  });

  it("D2 the laptop deletes 50 files (at the threshold): they go without a question, and lunafold restore brings them back", async () => {
    removeAt(w.laptopRoot, "m/b");
    await converged(w, "D2 m/b deleted", (t) => holdsExactly(t, "m", without("m/b")));
    expect((await w.laptop.control.deletes()).deletes).toEqual([]);
    expect((await deletedUnder(w, "m/b")).length).toBe(50);
    await restores(w.laptop, "m/b");
    await poolEverywhere("D2 restored");
  });

  it("D3 one more laptop delete inside massDeleteWindowMs (51 in the window): it waits, and the owner's yes deletes it", async () => {
    removeAt(w.laptopRoot, "m/c/c000.txt");
    await step("proven point: the single delete waits (window sum 51)", "delete marks over massDeleteWindowMs", async () => {
      expect(await deletesWait(w.laptop)).toBe(1);
      expect(await entryAt(w, "m/c/c000.txt")).not.toBeNull();
      expect(readAt(w.other.root, "m/c/c000.txt")).not.toBeNull();
    });
    await deletesThem(w.laptop, "1 file");
    await converged(w, "D3 confirmed", (t) => holdsExactly(t, "m", new Map([...pool.files].filter(([p]) => p !== "m/c/c000.txt"))));
    expect((await w.laptop.control.deletes()).deletes).toEqual([]);
    await restores(w.laptop, "m/c/c000.txt");
    await poolEverywhere("D3 restored");
  });

  it("D4 the page and a file app delete nothing, whatever the count", async () => {
    for (const path of ["m/a", "m/c/c001.txt"]) {
      const res = await webCommit(w, [{ op: "delete", path, base: { version: (await entryAt(w, path))?.version }, recursive: true }], {}, [403]);
      expect([res.status, (res.body as { error?: { details?: unknown } }).error?.details], path).toEqual([403, { reason: "unsigned" }]);
      expect((await w.s.dav.request("DELETE", path, { collection: path === "m/a" })).status, path).toBe(404);
    }
    await poolEverywhere("D4 refused");
    expect(await guardList(w)).toEqual([]);
  });

  // Without sessions of our own the reply is typed on the second computer. A job deletes on the server.
  it.each(sessionsOn ? ["server"] as const : ["computer", "server"] as const)("D6 an agent or a job on the other side (%s) deletes 51 files (they wait, and come back), then 50 (they go, and are restored)", async (on) => {
    const side = on === "server" ? w.server : w.other;
    if (!sessionsOn && on === "server") await serverHolds(w.s, "m/a/a050.txt");
    const removes = async (dir: string): Promise<void> => {
      if (sessionsOn) await agentRemovesThere(dir);
      // In one step: a slow server can look in the middle of an `rm`. What it misses then goes, and only the rest is held.
      else if (on === "server") await runOnServer(w, "m", `mv ${dir.slice("m/".length)} "$HOME/gone" && rm -rf "$HOME/gone"`);
      else await agentRemoves(w, w.s.moreLaptops[0] as Laptop, dir);
    };
    const there = w.s.moreLaptops[0] as Laptop;
    await step(`m/a (51 files) is removed on the ${on}`, "a new session's deviceId (files-api.md §10.3); a typed Claude; jobs.md §14", () => removes("m/a"));
    // A server has no yes (state.md §18.7): the owner hears of its deletes on a computer, and brings the files back with a command there.
    if (on === "server") {
      await waitFor("the owner hears of the server's deletes", async (seen) => /A big delete waits on e2e-machine: it deleted 51 files/.test((seen.value = await w.laptop.cliOk("status")) as string) || undefined, { timeoutMs: SYNC_MS });
    } else expect(await deletesWait(there)).toBe(51);
    expect(holdsExactly(await routerIds(w, "m"), "m", pool.files)).toBe(true);
    expect(existsSync(local(w.laptopRoot, "m/a/a000.txt"))).toBe(true);
    if (on === "server") {
      // While they wait, no command starts there without a word, and the refusal names the line that brings them back (D-1708).
      await expect(runOnServer(w, "m", "true")).rejects.toThrow(`To bring them back there: lunafold run --older-files ${MACHINE_NAME} -- lunafold sync reject`);
      await runOnServer(w, "m", `LUNAFOLD_DATA="${w.s.runner?.data}" "${w.laptop.o.binaries.lunafold}" sync reject`, ["--older-files"]); // on a real one it is /data
    } else expect(await bringsBack(there)).toContain("51 files come back here from your hub.");
    await poolOn(side, "D6 brought back: m/a is there again", pool.files);
    await removes("m/b");
    await poolOn(side, "D6 m/b deleted", without("m/b"));
    if (on === "computer") expect((await there.control.deletes()).deletes).toEqual([]);
    await restores(w.laptop, "m/b");
    await poolOn(side, "D6 m/b restored", pool.files);
    expect(await trackedFiles(w)).toBe(120);
    expect(await guardList(w, "pending")).toEqual([]);
  });
});

describe.skipIf(gate.binaries === null)("restore from Recently deleted (state.md §7.3)", () => {
  // A stack of its own: the deletes of this case must not count into the guard windows of D1 to D6 (massDeleteWindowMs).
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  recoverAfterFailure(stack, { then: settledAfterFailure });

  it("D7 a deleted folder that lunafold restore brings back holds every file as it was before the delete", async () => {
    const w = await sides(stack());
    const holds = (want: Record<string, string>) => (t: Map<string, string>) =>
      sameMap(new Map([...t].filter(([p]) => p.startsWith("d7/"))), new Map(Object.entries(want).map(([p, text]) => [p, idOf(text)])));
    // A file beside the folder: a space root that is suddenly empty pauses the laptop's sync (state.md §9).
    writeAt(w.laptopRoot, "seed.txt", "seed\n");
    // Three commits: the folder is made with its first file, a second file is added, the first one is changed.
    writeAt(w.laptopRoot, "d7/a.txt", "a v1\n");
    await converged(w, "D7 a.txt written", holds({ "d7/a.txt": "a v1\n" }));
    writeAt(w.laptopRoot, "d7/b.txt", "b v1\n");
    await converged(w, "D7 b.txt added", holds({ "d7/a.txt": "a v1\n", "d7/b.txt": "b v1\n" }));
    writeAt(w.laptopRoot, "d7/a.txt", "a v2\n");
    const before = { "d7/a.txt": "a v2\n", "d7/b.txt": "b v1\n" };
    await converged(w, "D7 a.txt changed", holds(before));
    removeAt(w.laptopRoot, "d7");
    await converged(w, "D7 the folder is gone", holds({}));
    await step("proven point: the folder and both files are listed as deleted", "files-api.md §8.5", async () => {
      const rows = await deletedRows(w, "d7");
      expect(rows.map((r) => r.path).sort()).toEqual(["d7", "d7/a.txt", "d7/b.txt"]);
      const folder = rows.find((r) => r.path === "d7");
      if (folder === undefined) throw new Error("the folder has no row");
      // The folder's own entry was written by the commit that made it: before b.txt came and a.txt changed.
      expect(folder.lastEntry.kind).toBe("dir");
      expect(folder.lastEntry.version).toBeLessThan(folder.deletedSeq - 2);
    });
    await step("the owner restores the folder on the laptop", "lunafold restore (state.md §18.9)", () => restores(w.laptop, "d7"));
    await converged(w, "D7 restored", holds(before));
    expect(await deletedRows(w, "d7")).toEqual([]);
  });
});

describe.skipIf(gate.binaries === null)("big files around the size caps (config.md §9)", () => {
  // The big files of this test have holes and take little room, so each device believes in a large disk. A file that nobody
  // changed for 3 seconds is said at once.
  const quick = { LUNAFOLD_TEST_DATA_QUIET_MS: "3000" };
  const disks = { laptop: new SaidDisk(join(env.stateDir, `disk-files-l-${process.pid}`)), machine: new SaidDisk(join(env.stateDir, `disk-files-m-${process.pid}`)) };
  const stack = useStack(() => {
    for (const d of Object.values(disks)) d.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, laptopEnv: { ...quick, ...disks.laptop.env }, runnerEnv: { ...quick, ...disks.machine.env } });
  });
  recoverAfterFailure(stack, { then: settledAfterFailure });
  let w: World;
  const idsOf = (files: Map<string, Buffer>): Map<string, string> => new Map([...files].map(([p, b]) => [p, idOf(b)]));
  const sameEverywhere = async (files: Map<string, Buffer>): Promise<void> => {
    for (const [p, b] of files) {
      const e = await entryAt(w, p);
      expect({ size: e?.size, contentId: e?.contentId }, p).toEqual({ size: b.length, contentId: idOf(b) });
      expect(sha256OfFile(local(w.laptopRoot, p)), `${p} on the laptop`).toBe(sha256(b));
      expect(sha256OfFile(local(w.other.root, p)), `${p} on the other side`).toBe(sha256(b));
    }
  };

  it("setup: the other side is online", async () => {
    w = await sides(stack());
    writeAt(w.laptopRoot, "seed-b.txt", "seed\n");
  });

  it("B1 sizes at the chunk caps from the laptop and from the other side: the same bytes and contentId on every side", async () => {
    const S = DEFAULTS.singleChunkMaxBytes;
    const C = DEFAULTS.workerChunkBytes;
    const sizes = [0, 1, S - 1, S, S + 1, C - 1, C, C + 1, 2 * C + 1];
    const files = new Map<string, Buffer>();
    for (const n of sizes) files.set(`b1l/${n}.bin`, bytesOf(`b1 laptop ${n}`, n));
    for (const [p, b] of files) writeAt(w.laptopRoot, p, b);
    for (const n of sizes) {
      const b = bytesOf(`b1 other ${n}`, n);
      files.set(`b1o/${n}.bin`, b);
      writeAt(w.other.root, `b1o/${n}.bin`, b);
    }
    const want = idsOf(files);
    await converged(w, "B1", (t) => holdsExactly(t, "b1l", new Map([...want].filter(([p]) => p.startsWith("b1l/")))) && holdsExactly(t, "b1o", new Map([...want].filter(([p]) => p.startsWith("b1o/")))));
    await sameEverywhere(files);
  });

  it.runIf(!bigFilesOn)("B3 a file of maxFileBytes + 1 stays where it is, with its name and the reason; what is written after it goes on", async () => {
    const f = { size: DEFAULTS.maxFileBytes + 1, seed: "b3" };
    try {
      writeBig(local(w.laptopRoot, "b3/huge.bin"), f);
      writeAt(w.laptopRoot, "b3/after.txt", "written after the huge file");
      await waitFor("b3/after.txt is on the other computer", async () => (readAt(w.other.root, "b3/after.txt")?.toString() === "written after the huge file" ? true : undefined), { timeoutMs: SYNC_MS });
      await waitFor("the file has its warning", async (seen) => {
        const all = (await warnings(w)).filter((x) => x.details?.["path"] === "b3/huge.bin");
        seen.value = all;
        return all.some((x) => x.details?.["rule"] === "maxFileBytes" && x.details["limit"] === DEFAULTS.maxFileBytes) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      expect(await entryAt(w, "b3/huge.bin"), "no entry of the index").toBeNull();
      expect(existsSync(local(w.other.root, "b3/huge.bin")), "and it is nowhere else").toBe(false);
      expect(wrongWith(local(w.laptopRoot, "b3/huge.bin"), f), "it is untouched").toBeNull();
    } finally {
      removeAt(w.laptopRoot, "b3/huge.bin"); // the other checks hash every file; 5 GiB of holes is not one of them
    }
    await waitFor("nobody warns any more", async () => ((await warnings(w)).some((x) => x.details?.["path"] === "b3/huge.bin") ? undefined : true), { timeoutMs: SYNC_MS });
    await converged(w, "B3", (t) => t.has("b3/after.txt") && !t.has("b3/huge.bin"));
  }, 15 * 60_000);

  it.runIf(bigFilesOn)("B3 a file of maxFileBytes + 1 in a project that is used on the server reaches it whole, past the router; nobody is warned", async () => {
    const f = { size: DEFAULTS.maxFileBytes + 1, seed: "b3" };
    const there = local(w.machineRoot, "b3/huge.bin");
    const { laptop, runner, phone, space } = stack();
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    new DataWay(laptop, w.machineId, runner);
    writeAt(w.laptopRoot, "b3/before.txt", "the project");
    if (!sessionsOn) await serverHolds(stack(), "b3/before.txt");
    await waitFor("the project reaches the machine", async () => (existsSync(local(w.machineRoot, "b3/before.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
    // A server wants the big files of the projects that the owner picked it for (D-1161).
    if (sessionsOn) await phone.createSession(space.spaceId, "fake:echo ready", "b3", undefined, w.machineId);
    else await runOnServer(w, "b3", "true");
    try {
      writeBig(local(w.laptopRoot, "b3/huge.bin"), f);
      writeAt(w.laptopRoot, "b3/after.txt", "written after the huge file");
      await waitFor("b3/after.txt reaches the machine", async () => (readAt(w.machineRoot, "b3/after.txt")?.toString() === "written after the huge file" ? true : undefined), { timeoutMs: SYNC_MS });
      await waitFor("b3/huge.bin reaches the machine", async () => (existsSync(there) ? true : undefined), { timeoutMs: 10 * SYNC_MS, intervalMs: 500 });
      expect(wrongWith(there, f), "it appears whole").toBeNull();
      expect(await entryAt(w, "b3/huge.bin"), "no entry of the index").toBeNull();
      expect((await warnings(w)).filter((x) => x.details?.["path"] === "b3/huge.bin")).toEqual([]);
    } finally {
      removeAt(w.laptopRoot, "b3/huge.bin"); // the other checks hash every file; 5 GiB of holes is not one of them
    }
    await waitFor("the delete reaches the machine", async () => (existsSync(there) ? undefined : true), { timeoutMs: 10 * SYNC_MS, intervalMs: 1000 });
    await converged(w, "B3", (t) => t.has("b3/after.txt") && !t.has("b3/huge.bin"));
  }, 15 * 60_000);

  it("B4 a big file rewritten in place while it uploads (daemon frozen mid-upload): never a mix, the new bytes everywhere", async () => {
    const v1 = bytesOf("b4 v1", 160 * MiB + 3);
    const v2 = bytesOf("b4 v2", 160 * MiB + 3);
    const c1 = chunksOfBytes(v1);
    const c2 = chunksOfBytes(v2);
    const id1 = contentIdOfChunks(c1);
    const id2 = contentIdOfChunks(c2);
    writeAt(w.laptopRoot, "b4/moving.bin", v1);
    const d = daemonProcess(w);
    const missingAtFreeze = await step("proven point: v1 is partly stored, nothing committed; the daemon is frozen there", "A1 upload: PutBlobs before the commit", async () => {
      await uploadInFlight(w, "b4/moving.bin", c1);
      d.signal("SIGSTOP");
      const missing = await missingBlobs(w, c1.map((c) => c.sha256));
      expect(missing.length).toBeGreaterThan(0);
      expect(missing.length).toBeLessThan(c1.length);
      expect(await entryAt(w, "b4/moving.bin")).toBeNull();
      return missing.length;
    });
    const sampler = new Sampler(local(w.other.root, "b4/moving.bin"), new Set([sha256(v1), sha256(v2)]), 25).start();
    try {
      writeAt(w.laptopRoot, "b4/moving.bin", v2); // same inode: truncated and rewritten under the frozen upload
      d.signal("SIGCONT");
      // The test hub took 92 s for the 160 MiB on a busy Mac.
      await converged(w, "B4", (t) => t.get("b4/moving.bin") === idOf(v2), 180_000);
    } finally {
      d.signal("SIGCONT");
      sampler.stop();
    }
    expect(sampler.bad, "the other side only ever held v1 or v2").toEqual([]);
    const history = await historyOf(w, "b4/moving.bin");
    for (const v of history) {
      expect([id1, id2]).toContain(v.entry?.contentId);
      // Every kept version restores whole: its chunks on the router hash to their names (no v2 bytes under a v1 name).
      const chunks = v.entry?.contentId === id1 ? c1 : c2;
      expect(await corruptBlobs(w, chunks.map((c) => c.sha256)), `the router's chunks of version ${v.seq}`).toEqual([]);
    }
    // More v1 chunks were missing at the freeze than uploads run at once (uploadConcurrency), so at least one could only
    // be read after the rewrite: v1 can never be committed whole, and nothing but v2 may be.
    if (missingAtFreeze > DEFAULTS.uploadConcurrency) expect(history.map((v) => v.entry?.contentId), "only v2 is committed").toEqual([id2]);
    await sameEverywhere(new Map([["b4/moving.bin", v2]]));
  });

  it("B5 the daemon is killed mid-upload (chunks stored, nothing committed) and started again: the file lands once, whole", async () => {
    const big = bytesOf("b5 upload", 160 * MiB + 5);
    const chunks = chunksOfBytes(big);
    writeAt(w.laptopRoot, "b5/upload.bin", big);
    const d = daemonProcess(w);
    await step("proven point: some chunks stored, nothing committed; the daemon is frozen there", "A1 upload: PutBlobs before the commit", async () => {
      await uploadInFlight(w, "b5/upload.bin", chunks);
      d.signal("SIGSTOP");
      const missing = await missingBlobs(w, chunks.map((c) => c.sha256));
      expect(missing.length).toBeGreaterThan(0);
      expect(missing.length).toBeLessThan(chunks.length);
      expect(await entryAt(w, "b5/upload.bin")).toBeNull();
    });
    await step("SIGKILL the frozen daemon; start it again on the same HOME", "power loss on the laptop", async () => {
      d.signal("SIGKILL");
      await d.wait();
      await d.closeLog();
      await w.laptop.start();
    });
    await converged(w, "B5", (t) => t.get("b5/upload.bin") === idOf(big), 180_000);
    expect((await historyOf(w, "b5/upload.bin")).length, "committed once").toBe(1);
    await sameEverywhere(new Map([["b5/upload.bin", big]]));
    expect(tempFiles(w.laptopRoot)).toEqual([]);
  });

  it.each(sessionsOn ? ["server"] as const : ["computer", "server"] as const)("B6 the other side (%s) is killed mid-download (temp file growing) and starts again: no partial file anywhere", async (on) => {
    const side = on === "server" ? w.server : w.other;
    if (!sessionsOn && on === "server") await serverHolds(stack(), "seed-b.txt");
    // Nothing else is on its way there: the server has the whole folder, and the files of the cases before this one are big.
    await converged({ ...w, other: side }, "B6 all that was there before", undefined, 180_000);
    const path = `b6/download-${on}.bin`;
    const big = bytesOf(`b6 download ${on}`, 160 * MiB + 7);
    writeAt(w.laptopRoot, path, big);
    const r = side.process();
    const temp = await step(`proven point: the ${on} writes ${path} into a temp file; its program is frozen there`, "A1 download: temp file, then rename (state.md §5.4)", async () => {
      await downloadInFlight(side, path);
      r.killGroup("SIGSTOP");
      const t = tempFiles(side.root);
      expect(t.length).toBe(1);
      expect(t[0]?.size).toBeLessThan(big.length);
      expect(existsSync(local(side.root, path))).toBe(false);
      return t[0];
    });
    await step("SIGKILL the frozen program; start it again", "machine crash (machine.md); power loss on a computer", async () => {
      r.killGroup("SIGKILL");
      await r.wait();
      await side.launch();
    });
    for (const other of new Set([side, w.other])) await converged({ ...w, other }, "B6", (t) => t.get(path) === idOf(big), 180_000);
    await sameEverywhere(new Map([[path, big]]));
    expect(sha256OfFile(local(side.root, path)), `${path} on the ${on}`).toBe(sha256(big));
    expect(tempFiles(side.root), `the cut download's temp file ${temp?.path ?? ""} is gone`).toEqual([]);
  });

  it("B8 1,100 small files and 10 × 1 MiB at once (over blobBatchMaxCount, blobBatchMaxBytes, commitMaxChanges): all land", async () => {
    expect(1100 + 10).toBeGreaterThan(DEFAULTS.commitMaxChanges);
    expect(1100).toBeGreaterThan(DEFAULTS.blobBatchMaxCount);
    expect(10 * DEFAULTS.singleChunkMaxBytes).toBeGreaterThan(DEFAULTS.blobBatchMaxBytes);
    const files = new Map<string, Buffer>();
    for (let i = 0; i < 1100; i++) files.set(`b8/s/${String(i).padStart(4, "0")}.txt`, Buffer.from(`small file ${i} ${"x".repeat(i % 97)}`));
    for (let i = 0; i < 10; i++) files.set(`b8/m/${i}.bin`, bytesOf(`b8 mib ${i}`, DEFAULTS.singleChunkMaxBytes));
    for (const [p, b] of files) writeAt(w.laptopRoot, p, b);
    const want = idsOf(files);
    await converged(w, "B8", (t) => holdsExactly(t, "b8", want), 180_000);
    expect(await missingBlobs(w, [...files.values()].map((b) => sha256(b)))).toEqual([]);
  });
});

// The page and file apps are asleep in this version, and with a signed list a hub takes no change of them (above). Their code
// stays (contracts/launch.md), so this is their side of the same faults: a hub alone, before its first computer made a list.
describe("a hub without a list: the page and file apps (files-api.md, webdav.md)", () => {
  // The Free plan's webdavPutMaxBytes through the documented LUNAFOLD_WEBDAV_PUT_MAX_BYTES override (config.md §4), so
  // crossing the WebDAV cap costs 8 MiB, not 100 MB.
  const PUT_MAX = FREE_PLAN_DEFAULTS.webdavPutMaxBytes;
  const stack = useStack(() => startStack({ env, routerVars: { LUNAFOLD_WEBDAV_PUT_MAX_BYTES: String(PUT_MAX) } }));
  const hub = (): AtHub & { token: string } => ({ phone: stack().phone, ns: stack().spaceNs, token: stack().boot.laptop.token });
  const pool: Pool = { files: new Map(), dirs: {} };
  const without = (prefix: string): Map<string, string> => new Map([...pool.files].filter(([p]) => !p.startsWith(`${prefix}/`)));
  const has = async (prefix: string, want: Map<string, string>, what: string): Promise<void> => expect(holdsExactly(await routerIds(hub(), prefix), prefix, want), what).toBe(true);

  it("C1 the page's old base is a conflict, and it keeps both; a second file app that saves blind gets a conflict copy", async () => {
    const s = stack();
    const v = { first: "v0\n", dav: "v1 saved on the phone over WebDAV\n", page: "v1 saved in the web page editor (stale base)\n", blind: "v1 saved blind by a second WebDAV app\n" };
    expect((await webCommit(hub(), [await webPutChange(hub(), "c1/notes.txt", Buffer.from(v.first), { absent: true })])).status).toBe(200);
    const old = (await entryAt(hub(), "c1/notes.txt"))?.version;
    const got = await s.dav.get("c1/notes.txt");
    expect(got.body.toString()).toBe(v.first);
    expect((await s.dav.put("c1/notes.txt", v.dav, { ifMatch: got.etag ?? "" })).status).toBe(204);
    const change = await webPutChange(hub(), "c1/notes.txt", Buffer.from(v.page), { version: old as number });
    const res = await webCommit(hub(), [change], { autoParents: true }, [409]);
    expect(res.status).toBe(409);
    const err = res.body as { error?: { code?: string; details?: { conflicts?: { path: string; current: { contentId?: string } | null }[] } } };
    expect(err.error?.code).toBe("conflict");
    expect(err.error?.details?.conflicts?.[0]).toMatchObject({ path: "c1/notes.txt", current: { contentId: idOf(v.dav) } });
    const tree = await s.phone.tree(s.spaceNs);
    const at = Date.now();
    const copy = conflictCopyPath("c1/notes.txt", "iPhone", at, (p) => tree.has(p));
    expect((await webCommit(hub(), [{ ...change, path: copy, base: { absent: true }, conflictOf: { path: "c1/notes.txt", deviceName: "iPhone", at } }])).status).toBe(200);
    const second = new DavClient(s.router.url, s.space.davName, (await s.phone.createAppPassword("Owlfiles iPad")).password);
    const blind = await second.request("PUT", "c1/notes.txt", { body: v.blind, headers: { "content-type": "text/plain" } });
    expect(blind.status).toBe(201);
    expect(decodeURIComponent(blind.headers.get("location") ?? "")).toMatch(/c1\/notes \(conflict from Owlfiles iPad \d{4}-\d{2}-\d{2} \d{6}\)\.txt$/);
    expect([...(await routerIds(hub(), "c1")).values()].sort(), "every version is kept").toEqual([v.dav, v.page, v.blind].map(idOf).sort());
  });

  it("S3 a file app and the page's editor on one file: a stale save never goes over the other's, and a lock holds it back", async () => {
    const { dav, phone, spaceNs: ns, space, router } = stack();
    const doc = "s3/doc.md";
    const now = async (): Promise<string> => (await phone.download(ns, doc)).toString();
    const inFolder = async (): Promise<string[]> => [...(await routerIds(hub(), "s3")).keys()].sort();
    expect((await webCommit(hub(), [await webPutChange(hub(), doc, Buffer.from("original text"), { absent: true })])).status).toBe(200);

    // The app read the first text, then the page saved: the app's save without a condition becomes a copy (webdav.md §6 base 7).
    expect((await dav.get(doc)).status).toBe(200);
    expect((await editorSave(phone, ns, doc, "page edit B", { etag: (await editorOpen(phone, ns, doc)).etag })).status).toBe(200);
    const blind = await dav.request("PUT", doc, { headers: { "content-type": "application/octet-stream" }, body: "app edit B" });
    expect(blind.status, "PUT with a stale implied base").toBe(201);
    const [copy, ...more] = (await inFolder()).filter((f) => f !== doc);
    expect(more, "one copy").toEqual([]);
    expect(decodeURIComponent(new URL(blind.headers.get("location") ?? "", router.url).pathname), "Location names it").toBe(`/dav/${space.davName}/${copy}`);
    expect([await now(), (await phone.download(ns, copy!)).toString()]).toEqual(["page edit B", "app edit B"]);

    // A lock of the app holds the page back; the app saves with the lock's token, and the page's old base is a conflict then.
    const lock = await dav.lock(doc, 600);
    expect([lock.status, lock.token === null]).toEqual([200, false]);
    const opened = await editorOpen(phone, ns, doc);
    await expect(editorSave(phone, ns, doc, "page edit C", { etag: opened.etag }), "the lock").rejects.toMatchObject({ status: 423 });
    expect((await dav.put(doc, "app edit C", { if: `(<${lock.token as string}>)` })).status, "PUT with the lock token").toBe(204);
    expect(await dav.unlock(doc, lock.token as string)).toBe(204);
    const stale = await editorSave(phone, ns, doc, "page edit C", { etag: opened.etag });
    expect([stale.status, stale.body.error?.details?.conflicts?.map((c) => c.current?.contentId)]).toEqual([409, [idOf("app edit C")]]);
    expect(await now(), "nothing overwritten").toBe("app edit C");

    // If-Match with the etag from before the page's save: 412, no copy; after a new read it goes through.
    const got = await dav.get(doc);
    expect((await editorSave(phone, ns, doc, "page edit D", { etag: (await editorOpen(phone, ns, doc)).etag })).status).toBe(200);
    const before = await inFolder();
    expect((await dav.put(doc, "app edit D", { ifMatch: got.etag ?? "" })).status).toBe(412);
    expect([await now(), await inFolder()]).toEqual(["page edit D", before]);
    expect((await dav.put(doc, "app edit D after a new read", { ifMatch: (await dav.get(doc)).etag ?? "" })).status).toBe(204);
    expect(await now()).toBe("app edit D after a new read");
  });

  it("D4 the page deletes 51 files (held, confirmed), then 50 (applied); history restores both", async () => {
    const at = hub();
    // Another app wrote them: what one writer put and deletes within the window counts as moved (state.md §9).
    const writer = new DavClient(stack().router.url, stack().space.davName, (await stack().phone.createAppPassword("Owlfiles iPad")).password);
    expect((await writer.request("MKCOL", "m", { collection: true })).status).toBe(201);
    for (const [dir, n] of [["a", 51], ["b", 50], ["c", 19]] as const) {
      const files = Array.from({ length: n }, (_, i) => `m/${dir}/${dir}${String(i).padStart(3, "0")}.txt`);
      pool.dirs[dir] = files;
      expect((await writer.request("MKCOL", `m/${dir}`, { collection: true })).status).toBe(201);
      for (const path of files) {
        expect((await writer.put(path, `${path}\n`)).status).toBe(201);
        pool.files.set(path, idOf(`${path}\n`));
      }
    }
    await has("m", pool.files, "the pool");
    const known = await allGuardIds(at);
    const res = await webCommit(at, [{ op: "delete", path: "m/a", base: { version: (await entryAt(at, "m/a"))?.version }, recursive: true }], {}, [409]);
    expect(res.status).toBe(409);
    expect((res.body as { error?: { code?: string } }).error?.code).toBe("mass_delete_guard");
    const g = await newPendingGuard(at, known);
    expect(g).toMatchObject({ reason: "server_threshold", deleteCount: 51, threshold: 50, principal: { kind: "web_session" } });
    await has("m", pool.files, "nothing deleted while held");
    const ok = await confirmGuard(at, g.confirmationId);
    await has("m", without("m/a"), "confirmed");
    await restoreBefore(at, "m/a", ok.result.seq, true);
    await has("m", pool.files, "m/a restored");
    const res2 = await webCommit(at, [{ op: "delete", path: "m/b", base: { version: (await entryAt(at, "m/b"))?.version }, recursive: true }]);
    expect(res2.status).toBe(200);
    await has("m", without("m/b"), "m/b deleted");
    expect([...(await allGuardIds(at))].filter((id) => !known.has(id) && id !== g.confirmationId)).toEqual([]);
    const row = (await deletedRows(at, "m/b")).find((r) => r.path === "m/b");
    if (row === undefined) throw new Error("the folder has no row in Recently deleted");
    expect((await restoreDeletedRow(at, row)).results.length, "the folder and its files").toBe(51);
    await has("m", pool.files, "m/b restored");
  });

  it("D5 WebDAV deletes a folder of 51 files (403, held, rejected: nothing lost), then 50 files one by one (204)", async () => {
    const at = hub();
    const dav = stack().dav;
    for (const p of [...(pool.dirs.a ?? []), ...(pool.dirs.b ?? [])]) expect((await dav.get(p)).status).toBe(200); // the app has seen them
    const known = await allGuardIds(at);
    const res = await dav.request("DELETE", "m/a", { collection: true });
    expect(res.status).toBe(403);
    expect(res.body.toString()).toContain("held this delete of 51 files");
    const g = await newPendingGuard(at, known);
    expect(g).toMatchObject({ reason: "server_threshold", deleteCount: 51, principal: { kind: "app_password" } });
    expect((await rejectGuard(at, g.confirmationId)).state).toBe("rejected");
    await has("m", pool.files, "rejected");
    // A recursive DELETE of 50 files is under the threshold, but the folder m/b was written by another writer (D4's
    // restore) within webdavSeenTtlMs and a folder has no seen record: held whatever the count (CR-34).
    const before = await allGuardIds(at);
    expect((await dav.request("DELETE", "m/b", { collection: true })).status).toBe(403);
    const g2 = await newPendingGuard(at, before);
    expect(g2).toMatchObject({ reason: "recent_other_writer", deleteCount: 50, principal: { kind: "app_password" } });
    expect((await rejectGuard(at, g2.confirmationId)).state).toBe("rejected");
    await has("m", pool.files, "recent other writer rejected");
    // 50 single-file DELETEs (as rclone and Owlfiles send them): at the threshold, so none is held.
    for (const p of pool.dirs.b ?? []) expect(await dav.delete(p), p).toBe(204);
    await has("m", without("m/b"), "m/b emptied");
    expect([...(await allGuardIds(at))].filter((id) => !known.has(id) && id !== g.confirmationId && id !== g2.confirmationId)).toEqual([]);
    const del = await deletedUnder(at, "m/b");
    expect(del.length).toBe(50);
    await restoreBefore(at, "m/b", Math.min(...del.map((d) => d.deletedSeq)), true);
    await has("m", pool.files, "m/b restored");
  });

  it("B1, B2 sizes at the chunk caps over WebDAV; one byte over webdavPutMaxBytes (declared or chunked) is refused with 413, and nothing is stored", async () => {
    const dav = stack().dav;
    const [S, C] = [DEFAULTS.singleChunkMaxBytes, DEFAULTS.workerChunkBytes];
    const want = new Map<string, string>();
    expect(await dav.mkcol("b2")).toBe(201);
    for (const n of [0, 1, S - 1, S, S + 1, C - 1, C, C + 1, 2 * C + 1, PUT_MAX].filter((x) => x <= PUT_MAX)) {
      const b = bytesOf(`b1 dav ${n}`, n);
      expect((await dav.put(`b2/${n}.bin`, b)).status, `PUT ${n}`).toBe(201);
      want.set(`b2/${n}.bin`, idOf(b));
      expect(sha256(await stack().phone.download(stack().spaceNs, `b2/${n}.bin`)), `${n}`).toBe(sha256(b));
    }
    const over = bytesOf("b2 over the cap", PUT_MAX + 1);
    expect(await dav.request("PUT", "b2/over-declared.bin", { body: over }).then((r) => r.status, (e: unknown) => String(e))).toBe(413);
    const chunked = new ReadableStream<Uint8Array>({
      start(c) {
        for (let off = 0; off < over.length; off += 1024 * 1024) c.enqueue(new Uint8Array(over.subarray(off, Math.min(off + 1024 * 1024, over.length))));
        c.close();
      },
    });
    expect(await dav.request("PUT", "b2/over-chunked.bin", { body: chunked }).then((r) => r.status, (e: unknown) => String(e))).toBe(413);
    await has("b2", want, "only what fits is there");
  });

  it("B7 a WebDAV PUT cut mid-body (first chunk stored), then sent again: nothing from the cut PUT, the retry whole", async () => {
    const at = hub();
    const dav = stack().dav;
    expect(await dav.mkcol("b7")).toBe(201);
    const b = bytesOf("b7 cut put", 6 * MiB + 11);
    const first = chunksOfBytes(b.subarray(0, DEFAULTS.workerChunkBytes))[0]?.sha256 ?? "";
    const cut = stalledBody(b.subarray(0, 5 * MiB));
    const put = dav.request("PUT", "b7/cut.bin", { body: cut.body }).then((r) => r.status, (e: unknown) => String(e));
    await step("proven point: the router stored the PUT's first chunk; the rest of the body never comes", "B3 WebDAV PUT ingest (chunks stored as they fill)", async () => {
      await waitFor("the first chunk of the cut PUT is stored", async () => ((await missingBlobs(at, [first])).length === 0 ? true : undefined), { timeoutMs: 30_000, intervalMs: 20 });
      expect(await entryAt(at, "b7/cut.bin")).toBeNull();
    });
    cut.cut();
    expect(String(await put), "the cut PUT never succeeds").not.toMatch(/^2\d\d$/);
    expect(await entryAt(at, "b7/cut.bin")).toBeNull();
    expect((await dav.put("b7/cut.bin", b)).status).toBe(201);
    await has("b7", new Map([["b7/cut.bin", idOf(b)]]), "the retry");
    expect((await historyOf(at, "b7/cut.bin")).length).toBe(1);
  });
});
