// A hub without a bucket, as setup makes it in an account where R2 is off, and a folder that is larger than its room
// (contracts/state.md §2.4, §2.5; D-802 to D-811), with the real programs. The newest projects reach a second computer
// while the older ones wait, work goes on, and a session moves to the server and back (or a typed one to the other computer
// and back, while Lunafold runs no sessions of its own). Then the owner adds storage: the hub is killed in the middle of the
// move, and what waited goes up by itself. Then the bucket refuses, and work goes on. Last, a hub that had a bucket all
// along, with the computer of an earlier release: as ever.
import { randomBytes, randomUUID } from "node:crypto";
import { chmodSync, existsSync, readdirSync, readFileSync, realpathSync } from "node:fs";
import { mkdir, readFile, utimes, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { releaseBinaries } from "../src/binaries.ts";
import type { SyncWaiting } from "../src/control.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import { startRouter } from "../src/router.ts";
import { eventsOf, findTranscript, localTree, sameTree, sha256, step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { runs } from "../src/job.ts";
import { brings, serverIsUp } from "../src/server-holds.ts";
import { comesTo, knownAt, sessionAt, talks, withReplies } from "../src/talk.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 300_000;
const MOVE_MS = 300_000;
const TEST_MS = 1_200_000;
/** An earlier release: its computers send no header `Lunafold-Upload` and know no `room`. */
const OLDER = "v0.1.3";
const older = gate.binaries === null ? null : await releaseBinaries(env, OLDER);

/** What can wait goes up to 30 MB, what cannot to 40 MB; the move takes a few seconds, so that a kill meets it. */
const SMALL = { storageBudgetBytes: 40_000_000, doRoomReserveBytes: 10_000_000 };
const SLOW_MOVE = { doMoveStepMaxBytes: 2_000_000 };

const DAY_S = 86_400;
/** Name → days since somebody worked on it, and its size. 24.5 MB fit in 30, and no project of 8 MB beside them. */
const PROJECTS: Record<string, { days: number; files: number; bytes: number }> = {
  "new-1": { days: 1, files: 8, bytes: 1_000_000 },
  "new-2": { days: 2, files: 8, bytes: 1_000_000 },
  "new-3": { days: 3, files: 8, bytes: 1_000_000 },
  "old-1": { days: 30, files: 8, bytes: 1_000_000 },
  small: { days: 35, files: 5, bytes: 100_000 },
  "old-2": { days: 40, files: 8, bytes: 1_000_000 },
};
const OLD = ["old-1", "old-2"];
const waits = (path: string, ...projects: string[]) => projects.some((p) => path.startsWith(`${p}/`));

interface Storage {
  kind: string;
  usedBytes: number;
  own?: boolean;
  move?: { copiedBytes: number; totalBytes: number };
  waiting?: SyncWaiting & { deviceId: string };
}
const storageOf = async (s: Stack) => (await s.phone.status()).storage as Storage;
const waitingOn = async (l: Laptop) => (await l.control.status()).spaces[0]?.waiting;

/** Nothing here blocks: a client that is busy for seconds sends its next request on a connection that the hub closed. */
async function write(root: string, path: string, bytes: Buffer | string, daysAgo = 0): Promise<void> {
  const p = join(root, path);
  await mkdir(dirname(p), { recursive: true });
  await writeFile(p, bytes);
  const at = Date.now() / 1000 - daysAgo * DAY_S;
  if (daysAgo > 0) await utimes(p, at, at);
}

async function writeProjects(root: string): Promise<void> {
  for (const [name, p] of Object.entries(PROJECTS)) {
    await write(root, `${name}/.git/HEAD`, "ref: refs/heads/main\n", p.days);
    for (let i = 0; i < p.files; i++) await write(root, `${name}/src/${i}.bin`, randomBytes(p.bytes), p.days);
  }
}

/** The files of `from`, less those of `without`, are the files of `to`, byte for byte. */
const arrives = (what: string, from: string, to: string, ...without: string[]) =>
  waitFor(
    what,
    (seen) => {
      const want = new Map([...localTree(from)].filter(([path]) => !waits(path, ...without)));
      const got = localTree(to);
      seen.value = { missing: [...want.keys()].filter((p) => !got.has(p)).slice(0, 8), others: [...got.keys()].filter((p) => want.get(p) !== got.get(p)).slice(0, 8) };
      return sameTree(want, got) ? true : undefined;
    },
    { timeoutMs: SYNC_MS, intervalMs: 500 },
  );

const has = (what: string, root: string, path: string, bytes: Buffer | string) =>
  waitFor(what, () => (existsSync(join(root, path)) && sha256(readFileSync(join(root, path))) === sha256(bytes) ? true : undefined), { timeoutMs: SYNC_MS });

/** Kills the hub where it is, and starts it again on the same state with its own storage and a bucket. */
async function restartWithBucket(s: Stack): Promise<void> {
  const { process, options } = s.router;
  process.killGroup("SIGKILL");
  await process.stop();
  s.router = await startRouter({ ...options, vars: { ...options.vars, LUNAFOLD_STORAGE: "r2" }, hadOwnStorage: true, numbers: SLOW_MOVE });
}

async function startSession(s: Stack, cwd: string, prompt: string, deviceId: string): Promise<string> {
  const { requestId } = await s.phone.createSession(s.spaceNs, prompt, cwd, undefined, deviceId);
  const id = await waitFor(
    `a session in ${cwd}`,
    async (seen) => {
      const r = await s.phone.sessionRequest(requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
    },
    { timeoutMs: MOVE_MS },
  );
  await waitFor("its first reply ended", async () => (eventsOf(await s.phone.allEvents(id), "turn.ended").length > 0 ? true : undefined), { timeoutMs: MOVE_MS });
  return id;
}

/** A session that ran in a terminal of this computer: Claude's transcript in the computer's own folder (agents.md §3.1). */
async function terminalSession(l: Laptop, project: string, daysAgo: number): Promise<string> {
  const id = randomUUID();
  const cwd = join(realpathSync(l.spacePath), project);
  const record = (type: string, parentUuid: string | null, message: unknown) => ({ parentUuid, isSidechain: false, userType: "external", entrypoint: "cli", cwd, sessionId: id, version: "2.1.0", type, message, uuid: randomUUID(), timestamp: new Date().toISOString() });
  const first = record("user", null, { role: "user", content: [{ type: "text", text: "look at the old project" }] });
  const last = record("assistant", first.uuid, { role: "assistant", content: [{ type: "text", text: "done" }] });
  await write(l.claudeConfigDir, `projects/${cwd.replace(/[^A-Za-z0-9]/g, "-")}/${id}.jsonl`, `${JSON.stringify(first)}\n${JSON.stringify(last)}\n`, daysAgo);
  return id;
}

/** Sends a prompt and waits for the end of its reply, which has to run on `deviceId`. */
async function reply(s: Stack, id: string, text: string, deviceId: string): Promise<void> {
  const { prompt } = await s.phone.prompt(id, text);
  const started = await waitFor(
    `the reply to "${text.slice(0, 40)}"`,
    async (seen) => {
      const events = await s.phone.allEvents(id);
      seen.value = { session: await s.phone.session(id), last: events.slice(-4) };
      const turn = events.find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId);
      return turn !== undefined && events.some((e) => e.type === "turn.ended" && e.data.turnId === turn.data.turnId) ? turn : undefined;
    },
    { timeoutMs: MOVE_MS },
  );
  expect(started.deviceId).toBe(deviceId);
}

if (gate.binaries === null) {
  it.skip(`a hub without a card waits for: ${gate.missing.join("; ")}`, () => {});
} else if (older === null) {
  it.skip(`a hub with a bucket and the computer of ${OLDER} waits for: the tag ${OLDER} in this clone`, () => {});
}

describe.skipIf(gate.binaries === null)("a hub without a card and a folder larger than its room", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, routerVars: { LUNAFOLD_STORAGE: "do" }, routerNumbers: SMALL }));
  let sessionId = "";

  it("takes the newest projects, and work goes on while the rest waits", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);

    const second = await step("the newest projects reach a second computer, byte for byte", "first copies project by project (state.md §2.5)", async () => {
      await laptop.stop();
      await writeProjects(laptop.spacePath);
      await laptop.start();
      const l2 = await s.addLaptop("e2e-laptop-2");
      await arrives("all but the two old projects on the second computer", laptop.spacePath, l2.spacePath, "old-1", "old-2");
      return l2;
    });

    await step("the computer and the hub say what waits, and why", "waiting in device.status and in GET /v1/status", async () => {
      const waiting = await waitFor(
        "the hub knows what waits",
        async (seen) => {
          const storage = await storageOf(s);
          seen.value = { storage, laptop: await waitingOn(laptop) };
          return storage.waiting?.files === 18 ? storage.waiting : undefined;
        },
        { timeoutMs: SYNC_MS },
      );
      expect(waiting).toEqual({ bytes: expect.any(Number), files: 18, for: "room", deviceId: laptopId, names: OLD });
      expect(Math.round(waiting.bytes / 1e6)).toBe(16);
      expect((await laptop.control.status()).spaces[0]).toMatchObject({ state: "idle", waiting: { files: 18, for: "room" } });
      const said = await laptop.cliOk("status");
      expect(said).toMatch(/^Your hub is full\. 16 MB wait on this (Mac|computer)\.$/m);
      for (const name of OLD) expect(said).toMatch(new RegExp(`^${name} is only here: your hub has no room for \\d+ MB\\. `, "m"));
      expect(said).toMatch(/^Your hub holds 2[45] MB of 40 MB\.$/m);
      expect(await storageOf(s)).toMatchObject({ kind: "do" });
    });

    await step("live edits go through, both ways", "what the hub has goes without Lunafold-Upload: wait", async () => {
      const edit = randomBytes(300_000);
      await write(laptop.spacePath, "new-1/src/0.bin", edit);
      await write(laptop.spacePath, "new-3/src/added.txt", "a new file\n");
      await has("the edit on the second computer", second.spacePath, "new-1/src/0.bin", edit);
      await write(second.spacePath, "new-2/src/back.txt", "from the second computer\n");
      await has("its answer on the first", laptop.spacePath, "new-2/src/back.txt", "from the second computer\n");
      await arrives("the same files on both", laptop.spacePath, second.spacePath, "old-1", "old-2");
    });

    if (!sessionsOn)
      await step("a typed conversation goes on on the second computer, and comes back", "the conversation cannot wait", async () => {
        await write(laptop.spacePath, "new-1/laptop.txt", "written on the laptop\n");
        sessionId = await talks("claude", laptop, "new-1", ["one"]);
        await comesTo(phone, "claude", sessionId, laptop, second, SYNC_MS);
        await has("the laptop's file on the second computer", second.spacePath, "new-1/laptop.txt", "written on the laptop\n");
        await write(second.spacePath, "new-1/second.txt", "written on the second computer\n");
        await talks("claude", second, "new-1", ["two"], sessionId);
        await comesTo(phone, "claude", sessionId, second, laptop, SYNC_MS);
        await has("its file on the laptop", laptop.spacePath, "new-1/second.txt", "written on the second computer\n");
        await talks("claude", laptop, "new-1", ["three"], sessionId);
        expect(knownAt("claude", laptop, sessionId), "the whole conversation").toEqual(withReplies("one", "two", "three"));
      });
    else await step("a session moves to the server and back", "Flush of the session's project; the conversation cannot wait", async () => {
      sessionId = await startSession(s, "new-1", "fake:write laptop.txt written on the laptop\nfake:echo one", laptopId);
      expect((await phone.runOn(sessionId, machineId)).status).toBe(202);
      await reply(s, sessionId, "fake:write server.txt written on the server\nfake:echo two", machineId);
      await has("the laptop's file on the server", machineRoot, "new-1/laptop.txt", await readFile(join(laptop.spacePath, "new-1/laptop.txt")));
      expect((await phone.runOn(sessionId, laptopId)).status).toBe(202);
      await reply(s, sessionId, "fake:echo three", laptopId);
      await has("the server's file on the laptop", laptop.spacePath, "new-1/server.txt", await readFile(join(machineRoot, "new-1/server.txt")));
      const said = readFileSync(findTranscript(laptop.claudeConfigDir, sessionId)!, "utf8");
      for (const word of ["one", "two", "three"]) expect(said, "the whole conversation").toContain(`fake:echo ${word}`);
    });

    if (!sessionsOn)
      await step("a command in a project that waits takes it along, and only it", "whole-folder.md §1, the flush before a start, WithFlushFolder (state.md §2.5; jobs.md §14.3)", async () => {
        const oldId = await terminalSession(laptop, "old-1", PROJECTS["old-1"]!.days);
        await waitFor("the hub knows the session", () => sessionAt(phone, laptop, oldId).then(() => true, () => undefined), { timeoutMs: SYNC_MS });
        await talks("claude", laptop, "old-1", ["back at it"], oldId);
        await serverIsUp(s);
        expect(existsSync(join(second.spacePath, "old-1", "src")), "words alone take no project along").toBe(false);
        expect(await waitingOn(laptop)).toMatchObject({ files: 18, for: "room" });
        await runs(laptop, "old-1", "echo written on the server > server.txt");
        for (const l of [laptop, second]) await has(`what the command wrote, on ${l.o.deviceName}`, l.spacePath, "old-1/server.txt", "written on the server\n");
        await arrives("the old project on the second computer, and not the other one", laptop.spacePath, second.spacePath, "old-2");
        await arrives("all but the other old project on the server", laptop.spacePath, machineRoot, "old-2");
        expect(await waitingOn(laptop)).toMatchObject({ files: 9, for: "room" });
        await comesTo(phone, "claude", oldId, laptop, second, SYNC_MS);
        await talks("claude", second, "old-1", ["and on the second computer"], oldId);
        await comesTo(phone, "claude", oldId, second, laptop, SYNC_MS);
        expect(knownAt("claude", laptop, oldId)).toEqual(["look at the old project", "done", ...withReplies("back at it", "and on the second computer")]);
      });
    else await step("an old conversation in a project that waits takes it along, and only it", "session.upload_request (modes.md §4), WithFlushFolder (state.md §2.5)", async () => {
      // Begun on the computer: the hub has no folder yet in which a phone could start one.
      const id = await terminalSession(laptop, "old-1", PROJECTS["old-1"]!.days);
      await waitFor("the hub knows the session", () => phone.session(id).then(() => true, () => undefined), { timeoutMs: SYNC_MS });
      expect((await phone.runOn(id, machineId)).status).toBe(202);
      await reply(s, id, "fake:write server.txt written on the server", machineId);
      await arrives("the old project on the server, and not the other one", laptop.spacePath, machineRoot, "old-2");
      expect(await waitingOn(laptop)).toMatchObject({ files: 9, for: "room" });
    });

    await step("Keep it on my machines: the computers delete no old conversation", "olderWork (config.md §6), agents.md §4.7", async () => {
      await phone.web("PATCH", "/v1/settings", { olderWork: "machines" });
      for (const l of [laptop, second]) {
        await waitFor("3650 days in Claude's settings", (seen) => {
          const p = join(l.claudeConfigDir, "settings.json");
          seen.value = existsSync(p) ? readFileSync(p, "utf8") : null;
          return seen.value !== null && (JSON.parse(String(seen.value)) as { cleanupPeriodDays?: number }).cleanupPeriodDays === 3650 ? true : undefined;
        }, { timeoutMs: 30_000 });
      }
    });
  }, TEST_MS);

  it("gets a bucket: what waited goes up by itself, also over a kill in the middle of the move", async () => {
    const s = stack();
    const { laptop } = s;
    if (laptop === null) throw new Error("the stack has no devices");

    await step("the hub starts with the bucket, and is killed in the middle of the move", "Move.step", async () => {
      await restartWithBucket(s);
      const { move } = await waitFor(
        "a part of the files is copied",
        async (seen) => {
          const storage = await storageOf(s);
          seen.value = storage;
          return (storage.move?.copiedBytes ?? 0) > 0 ? storage : undefined;
        },
        { timeoutMs: SYNC_MS, intervalMs: 50 },
      );
      expect(move!.copiedBytes).toBeLessThan(move!.totalBytes);
      await restartWithBucket(s);
    });

    await step("a new computer gets everything, byte for byte", "the hold ends with the hub's new storage (state.md §2.5)", async () => {
      const third = await s.addLaptop("e2e-laptop-3");
      await arrives("every file on the third computer", laptop.spacePath, third.spacePath);
      await waitFor("nothing waits and the move is over", async (seen) => {
        const storage = await storageOf(s);
        seen.value = storage;
        return storage.waiting === undefined && storage.move === undefined && storage.kind === "r2" && storage.own === true ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 500 });
      expect(await laptop.cliOk("status")).not.toContain("wait on this");
    });

    if (!sessionsOn)
      await step("a command runs in the project that waited last", "jobs.md §13.1", async () => {
        await serverIsUp(s);
        await runs(laptop, "old-2", "echo written on the server > server.txt");
        for (const l of [laptop, ...s.moreLaptops]) await has(`what the command wrote, on ${l.o.deviceName}`, l.spacePath, "old-2/server.txt", "written on the server\n");
      });
  }, TEST_MS);

  it("goes on when the bucket refuses", async () => {
    const s = stack();
    const [second] = s.moreLaptops;
    const { laptop, phone } = s;
    if (laptop === null || second === undefined) throw new Error("the stack has no devices");
    // The bucket of `wrangler dev` keeps each object as a file: without its folder every read and write of one fails.
    const r2 = join(s.router.options.dir, "state", "v3", "r2");
    const objects = readdirSync(r2).map((name) => join(r2, name, "blobs")).filter((p) => existsSync(p));
    expect(objects).toHaveLength(1);
    chmodSync(objects[0]!, 0o000);
    try {
      await step("edits and the conversation go on", "MovingStore takes them in the hub's own storage", async () => {
        const edit = randomBytes(200_000);
        await write(laptop.spacePath, "new-2/src/1.bin", edit);
        await has("the edit on the second computer", second.spacePath, "new-2/src/1.bin", edit);
        expect(sha256(await phone.download(s.spaceNs, "new-2/src/1.bin"))).toBe(sha256(edit));
        if (sessionsOn) await reply(s, sessionId, "fake:write refused.txt written while the bucket refuses", s.boot.laptop.device.deviceId);
        else {
          await write(laptop.spacePath, "new-1/refused.txt", "written while the bucket refuses\n");
          await talks("claude", laptop, "new-1", ["while the bucket refuses"], sessionId);
          await comesTo(phone, "claude", sessionId, laptop, second, SYNC_MS);
        }
        await has("the reply's file on the second computer", second.spacePath, "new-1/refused.txt", await readFile(join(laptop.spacePath, "new-1/refused.txt")));
      });
    } finally {
      chmodSync(objects[0]!, 0o700);
    }
    await arrives("the same files on both", laptop.spacePath, second.spacePath);
  }, TEST_MS);
});

describe.skipIf(older === null)(`a hub that had a bucket all along, with the computer of ${OLDER}`, () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopBinaries: older }));

  it("takes everything, and answers as ever", async () => {
    const s = stack();
    const { laptop, runner } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    await writeProjects(laptop.spacePath);
    if (sessionsOn) expect((await s.phone.machineAction("start")).status).toBe(202);
    else {
      // That release starts no command on a server: a computer of today does, beside it.
      const second = await s.addLaptop("e2e-laptop-2", { binaries: gate.binaries! });
      await arrives("every file on a computer of today", laptop.spacePath, second.spacePath);
      await serverIsUp(s);
      for (const name of Object.keys(PROJECTS)) await brings(second, name);
    }
    await arrives("every file on the server", laptop.spacePath, runner.spaceRoot(s.space.davName));
    expect(await storageOf(s)).toEqual({ kind: "r2", usedBytes: expect.any(Number) });
  }, TEST_MS);
});
