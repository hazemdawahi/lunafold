// A project's environment values on their whole way (contracts/values.md §4.5, §5.6, §6.5, §6.7), through the real hub,
// daemon and runner with the fake agent. Nobody runs a command: the computer finds the `.env` files itself. A first session
// on the server shows one card, one passkey prompt gives the yes and trusts the folder, and the agent reads all six values
// at its first prompt. The same with the computer asleep: at once where it had read the server's key over ssh, and else
// the session starts without them, its chat says so, and they come when the computer is back. "Start without them" sends
// none and is not asked again. A change arrives without a tap, and at once with a session that moves; a yes that is taken
// back empties the file, and so does removing the server. At the end no value stands in the hub's storage or logs, in the
// daemon's or runner's log, in an event, in what a page was sent live, or in a transcript that went up.
//
// ssh and docker are stand-ins (src/stubs.ts), as in values.test.ts.
import { execFile, execFileSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { holding, steady } from "../src/holding.ts";
import { harnessEnv } from "../src/paths.ts";
import type { Entry, SessionRequest } from "../src/phone.ts";
import { agentText, eventsOf, findTranscript, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { SERVER_BIN_ENV, SERVER_DATA_ENV } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const run = promisify(execFile);
const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
/** Two looks of the computer at its disk, and the way to the server. */
const CHANGE_MS = 40_000;

if (gate.binaries === null) {
  it.skip(`environment values at a first start wait for: ${gate.missing.join("; ")}`, () => {});
}

const NAMES = ["ANTHROPIC_API_KEY", "API_KEY", "DATABASE_URL", "MAIL_KEY", "SESSION_SECRET", "TLS_KEY"];

/** The secret parts of a project's six values: as they are, quoted, in an address and over two lines. */
const secrets = (project: string) => ["One-1", "Two-2", "Three 3", "Four-4", "Five-5", "Five-6", "Six-7"].map((part) => `e2e ${project} ${part}`.replaceAll(" ", part.includes(" ") ? " " : "-"));
function dotenv(project: string): string {
  const [one, two, three, four, five, more, six] = secrets(project);
  return [`# ${project}`, `API_KEY=${one}`, `DATABASE_URL=postgres://shop:${two}@127.0.0.1:5432/shop`, `SESSION_SECRET="${three}"`, `export MAIL_KEY='${four}'`, `TLS_KEY="${five}\n${more}"`, `ANTHROPIC_API_KEY=${six}`, "DEBUG=", ""].join("\n");
}

const PROJECTS = ["pinned", "asleep", "awake", "without"];
const CHANGED = "e2e-changed-One-1";
const MOVED = "e2e-moved-One-1";
const ALL = [...PROJECTS.flatMap(secrets), CHANGED, MOVED];
/** Stands in a prompt, so it shows that a search looks where conversations are. */
const MARKER = "e2e-marker-of-a-prompt";

describe.skipIf(gate.binaries === null)("environment values at a first start: one card, one passkey, and the agent has them", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("brings them before the agent, by day and by night, and takes them away again", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const { spaceId } = s.space;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const here = (...p: string[]) => join(laptop.spacePath, ...p);
    const there = (...p: string[]) => join(runner.spaceRoot(s.space.davName), ...p);
    const text = (p: string) => steady(() => (existsSync(p) ? readFileSync(p, "utf8") : null));
    const sessions: string[] = [];

    const project = (name: string) => {
      execFileSync("git", ["init", "-q", "--template=", here(name)]);
      writeFileSync(here(name, "README.md"), `${name}\n`);
      writeFileSync(here(name, ".gitignore"), ".env\n");
      if (name !== "plain") writeFileSync(here(name, ".env"), dotenv(name), { mode: 0o600 });
    };
    /** The hub knows the names of these projects' files, with this many copies. */
    const known = (names: string[], copies: number) =>
      waitFor(`${names.join(", ")} at the hub with ${copies} copies`, async (seen) => {
        const { files } = await phone.values();
        seen.value = files;
        return names.every((n) => files.some((f) => f.root === n && f.name === ".env" && f.names.length === NAMES.length && f.copies.length === copies)) ? files : undefined;
      }, { timeoutMs: SYNC_MS });
    const start = (cwd: string) => phone.createSession(spaceId, `fake:read .env\nfake:quote .env\nfake:echo ${MARKER}`, cwd, undefined, machineId);
    const card = (requestId: string): Promise<SessionRequest> =>
      waitFor(`the card of ${requestId}`, async (seen) => {
        const r = await phone.sessionRequest(requestId);
        seen.value = r;
        if (r.state !== "pending" && r.state !== "starting") throw new Error(`the session was ${r.state} without a card: ${JSON.stringify(r.error)}`);
        return r.pausedReason === "trust_needed" ? r : undefined;
      }, { timeoutMs: 120_000 });
    const replies = (sessionId: string, count: number) =>
      waitFor(`${count} replies`, async () => (eventsOf(await phone.allEvents(sessionId), "turn.ended").length >= count ? true : undefined), { timeoutMs: SYNC_MS });
    /** The session that came of a request, after its first reply; no card on the way unless one was answered. */
    const replied = async (requestId: string): Promise<string> => {
      const sessionId = await waitFor(`the session of ${requestId}`, async (seen) => {
        const r = await phone.sessionRequest(requestId);
        seen.value = r;
        if (r.state === "failed" || r.pausedReason === "trust_needed") throw new Error(`the session did not start: ${JSON.stringify(r)}`);
        return r.state === "created" ? r.sessionId! : undefined;
      }, { timeoutMs: 120_000 });
      sessions.push(sessionId);
      await viewer.subscribeSession(sessionId);
      await replies(sessionId, 1);
      return sessionId;
    };
    const onServer = (sessionId: string): string => {
      const transcript = findTranscript(runner.claudeConfigDir, sessionId);
      if (transcript === null) throw new Error(`no transcript of ${sessionId} on the server`);
      return readFileSync(transcript, "utf8");
    };
    const ran = async (requestId: string): Promise<{ sessionId: string; read: string }> => {
      const sessionId = await replied(requestId);
      return { sessionId, read: onServer(sessionId) };
    };
    /** What the chat says about values that the agent started without. */
    const missing = async (sessionId: string) =>
      eventsOf(await phone.allEvents(sessionId), "acp.update")
        .map((e) => e.data.update as { sessionUpdate: string; title?: string; description?: string })
        .filter((u) => u.sessionUpdate === "notice" && u.title === "This session is missing .env values")
        .map((u) => u.description);
    const hasAll = (read: string, name: string) => expect(secrets(name).filter((v) => !read.includes(v)), `what the agent in ${name} did not read`).toEqual([]);
    const hasNone = (read: string) => expect(ALL.filter((v) => read.includes(v))).toEqual([]);
    const sleeps = async () => {
      await laptop.stop();
      await waitFor("the computer is away", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "offline" ? true : undefined), { timeoutMs: SYNC_MS });
    };

    await step("a server that runs, and projects whose values the computer finds by itself", "the daemon's looks (values.md §4.5)", async () => {
      for (const name of ["plain", "awake", "asleep", "without"]) project(name);
      await phone.machineAction("start", {}, [200, 202]);
      const files = await known(["awake", "asleep", "without"], 0);
      expect(files.map((f) => f.names), "DEBUG has no value").toEqual(files.map(() => NAMES));
    });
    // Not before: in its first second `wrangler dev` can start anew over the files it was just given, and drops every socket.
    const viewer = await s.viewer();

    await step("a project without environment files starts as before", "no `asks`, no card", async () => {
      const { read } = await ran((await start("plain")).requestId);
      expect(read).toContain("File does not exist.");
    });

    const day = await step("one card, one passkey prompt, and the agent reads all six at its first prompt", "asks, the trust list, POST /v1/values/yes and .../trust, handoff.md A4 (values.md §5.6, §6.5)", async () => {
      const { requestId } = await start("awake");
      const { trust } = await card(requestId);
      expect(trust!.groups).toEqual([{ group: "values", count: 1, names: ["6 values in 1 file"] }]);
      expect(trust!.values).toEqual({ deviceId: machineId, root: "awake", files: 1, names: 6, ready: true, signIns: ["ANTHROPIC_API_KEY"] });
      expect(existsSync(there("awake", ".env")), "not before the yes").toBe(false);
      const { yes } = await phone.trustWithValues(requestId, trust!);
      const first = await ran(requestId);
      hasAll(first.read, "awake");
      expect(text(there("awake", ".env"))).toBe(dotenv("awake"));
      expect(await missing(first.sessionId)).toEqual([]);
      return { yes, ...first };
    });

    await step("a second session there asks nothing", "the yes is remembered (values.md §5.3)", async () => {
      hasAll((await ran((await start("awake")).requestId)).read, "awake");
    });

    await step("a value that changes on the computer is on the server without a tap", "valuesLookIntervalMs, values.changed", async () => {
      const next = dotenv("awake").replace(secrets("awake")[0]!, CHANGED);
      writeFileSync(here("awake", ".env"), next);
      const from = Date.now();
      await waitFor("the change on the server", () => (text(there("awake", ".env")) === next ? true : undefined), { timeoutMs: CHANGE_MS });
      console.log(`[e2e]   the change took ${Date.now() - from} ms`);
    });

    await step("a value that changes right before its session moves is there at the next prompt", "the computer looks once more before it lets go (values.md §4.5, handoff.md R4)", async () => {
      const sessionId = await replied((await phone.createSession(spaceId, `fake:echo ${MARKER}`, "awake", undefined, laptopId)).requestId);
      const next = dotenv("awake").replace(secrets("awake")[0]!, MOVED);
      writeFileSync(here("awake", ".env"), next);
      await phone.runOn(sessionId, machineId);
      await phone.prompt(sessionId, "fake:read .env\nfake:quote .env");
      await replies(sessionId, 2);
      expect(onServer(sessionId)).toContain(MOVED);
      expect(await missing(sessionId)).toEqual([]);
    });

    await step("\"Start without them\" sends none and is not asked again", "the trust record alone (values.md §5.6)", async () => {
      const { requestId } = await start("without");
      await phone.trustRequest(requestId, (await card(requestId)).trust!);
      hasNone((await ran(requestId)).read);
      hasNone((await ran((await start("without")).requestId)).read);
      expect(existsSync(there("without", ".env"))).toBe(false);
      expect((await phone.values()).yeses.map((y) => JSON.parse(y.statement).project.root)).toEqual(["awake"]);
    });

    await step("computer asleep, key never read over ssh: the session starts without them, and they come when it is back", "ready: false, waiting (values.md §6.1, §6.5)", async () => {
      await sleeps();
      const { requestId } = await start("asleep");
      const { trust } = await card(requestId);
      expect(trust!.values).toMatchObject({ root: "asleep", names: 6, ready: false });
      await phone.trustWithValues(requestId, trust!);
      const from = Date.now();
      const { sessionId, read } = await ran(requestId);
      hasNone(read);
      expect(Date.now() - from, "nobody waits for a computer that is away").toBeLessThan(DEFAULTS.valuesReadyWaitMs * 2);
      expect(await missing(sessionId), "the chat says it once").toEqual(["The computer that had them last is asleep or away. They come here when a computer that has them is back."]);
      expect(existsSync(there("asleep", ".env"))).toBe(false);
      await laptop.start();
      await waitFor("the values after the computer came back", () => (text(there("asleep", ".env")) === dotenv("asleep") ? true : undefined), { timeoutMs: SYNC_MS });
    });

    await step("computer asleep, key read over ssh before: one card, and the agent has them at once", "values trust --ssh, sealed before any yes (values.md §3.3, §4.5)", async () => {
      const server = { [SERVER_BIN_ENV]: gate.binaries!.lunafold, [SERVER_DATA_ENV]: runner.data };
      await run(gate.binaries!.lunafold, ["values", "trust", "--ssh", "owner@box"], { cwd: here(), env: { ...laptop.env(), ...server }, timeout: 60_000 });
      project("pinned");
      await known(["pinned"], 1);
      await waitFor("its other files on the hub", async () => ((await phone.tree(spaceId)).has("pinned/README.md") ? true : undefined), { timeoutMs: SYNC_MS });
      await sleeps();
      const { requestId } = await start("pinned");
      const { trust } = await card(requestId);
      expect(trust!.values).toMatchObject({ root: "pinned", names: 6, ready: true });
      await phone.trustWithValues(requestId, trust!);
      hasAll((await ran(requestId)).read, "pinned");
    });

    await step("no value at the hub, in a log, in an event or in a transcript that went up", "sealed copies (values.md §1), secretValues (§6.7)", async () => {
      const token = laptop.deviceToken(); // only a device reads them
      const uploaded = await waitFor("the transcripts at the hub", async (seen) => {
        const { entries } = (await phone.bearer<{ entries: Entry[] }>(token, "GET", "/v1/ns/agt_claude/index?limit=1000")).body;
        const paths = entries.map((e) => e.path).filter((p) => p.endsWith(".jsonl"));
        seen.value = paths;
        return sessions.every((id) => paths.some((p) => p.includes(id))) ? paths : undefined;
      }, { timeoutMs: SYNC_MS });
      for (const path of uploaded) {
        const res = await fetch(`${phone.url}/v1/ns/agt_claude/file?path=${encodeURIComponent(path)}`, { headers: { authorization: `Bearer ${token}` } });
        const up = await res.text();
        expect([res.status, up.includes(MARKER)], path).toEqual([200, true]);
        hasNone(up);
      }
      for (const id of sessions) hasNone(JSON.stringify(await phone.allEvents(id)));
      expect(agentText(await phone.allEvents(day.sessionId)), "the reply that repeats the file is there").toContain("DATABASE_URL=postgres://shop:");
      hasNone(JSON.stringify(viewer.frames));
      const hub = join(s.runDir, "router");
      expect(holding(join(hub, "state"), [MARKER]), "the hub's storage is where this looks").not.toEqual([]);
      for (const dir of [join(hub, "state"), join(hub, "wrangler-logs"), s.logsDir, join(laptop.home, ".lunafold")]) expect(holding(dir, ALL)).toEqual([]);
    });

    await step("a yes that is taken back empties the file, and nobody asks again", "DELETE /v1/values/yes/{id} (values.md §5.4)", async () => {
      await phone.takeValuesBack(day.yes.yesId);
      await waitFor("no file with values", () => (existsSync(there("awake", ".env")) ? undefined : true), { timeoutMs: SYNC_MS });
      hasNone((await ran((await start("awake")).requestId)).read);
    });

    await step("a server that is removed has no value left", "401 {reason: revoked} (values.md §6.4)", async () => {
      expect([existsSync(there("asleep", ".env")), existsSync(there("pinned", ".env"))]).toEqual([true, true]);
      await phone.stepUp();
      await phone.web("DELETE", `/v1/devices/${machineId}`);
      await waitFor("no value in a project or a record of the server", () => (holding(runner.data, ALL).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
      await sleep(1_000);
      expect(PROJECTS.filter((name) => existsSync(there(name, ".env")))).toEqual([]);
    });
  }, 900_000);
});
