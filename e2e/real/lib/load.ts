// What the hub's run does to its test hub (docs/integration/real-machines.md): it fills it, lets it do its two daily jobs,
// makes four pretended sessions work, and uses a free day up. Each part returns its numbers and what was broken.
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { contentIdOf } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { ensureBinaries, missingNeeds } from "../../src/binaries.ts";
import type { DaemonStatus } from "../../src/control.ts";
import { HttpError, idempotencyKey } from "../../src/http.ts";
import { Laptop, Runner } from "../../src/instances.ts";
import { harnessEnv, MAX_SOCKET_PATH } from "../../src/paths.ts";
import type { BootstrapResult, Phone } from "../../src/phone.ts";
import { ManagedProcess } from "../../src/proc.ts";
import { localTree } from "../../src/scenario.ts";
import { writeStubs } from "../../src/stubs.ts";
import { sleep, waitFor } from "../../src/wait.ts";
import { duration, NAME, number, patiently, say, Stopped, times } from "./common.ts";

export interface TestHub {
  /** This run's folder. */
  dir: string;
  origin: string;
  /** A certificate to trust, for a hub on this computer; "" for a real one. */
  caFile: string;
  /** Opens the test hub's extra routes. */
  key: string;
  boot: BootstrapResult;
  serverToken: string;
  phone: Phone;
}

export interface Part {
  lines: string[];
  broken: string[];
}

/** What test-hub.js counted. */
const COUNTS = ["calls", "messages", "alarms", "starts", "rowsRead", "rowsWritten", "ownRows"] as const;
export type Counted = Record<(typeof COUNTS)[number], number> & { errors: Record<string, number> };

interface HubState {
  copied: boolean;
  cleaned: boolean;
  failures: number;
  databaseBytes: number;
  /** Files in each space. */
  files: Record<string, number>;
  /** How often the hub's object was started. */
  starts: number;
}

const minutes = (n: number): number => n * 60_000;

/** An error in a few words: the hub's own code, or Cloudflare's. */
function why(err: unknown): string {
  if (!(err instanceof HttpError)) return String((err as Error).message ?? err);
  return `${err.status} ${err.code ?? /error code: \d+/i.exec(err.text)?.[0] ?? err.text.replace(/<[^>]*>|\s+/g, " ").slice(0, 80)}`.trim();
}

async function ask<T>(hub: TestHub, method: string, route: string): Promise<T> {
  const url = `${hub.origin}/v1/test-hub/${route}`;
  const res = await fetch(url, { method, headers: { ...NAME, authorization: `Bearer ${hub.key}` }, signal: AbortSignal.timeout(60_000) });
  const text = await res.text();
  if (res.status !== 200) throw new HttpError(method, url, res.status, text);
  return JSON.parse(text) as T;
}

const hubState = (hub: TestHub): Promise<HubState> => patiently(() => ask<HubState>(hub, "GET", "state"));

/** The counts over the UTC days from `since` on: of the hub's object, and of those that hold its files, all together. */
export async function countOf(hub: TestHub, since = ""): Promise<Counted> {
  const all: Counted = { calls: 0, messages: 0, alarms: 0, starts: 0, rowsRead: 0, rowsWritten: 0, ownRows: 0, errors: {} };
  const [control, ...blobs] = await patiently(() => ask<Record<string, Counted>[]>(hub, "GET", "counts"));
  for (const days of [control!, ...blobs]) {
    for (const [day, c] of Object.entries(days)) {
      if (day < since) continue;
      // The objects with files sleep between two calls, so only a start of the hub's own object says something.
      for (const k of COUNTS) if (k !== "starts" || days === control) all[k] += c[k];
      for (const [text, n] of Object.entries(c.errors)) all.errors[text] = (all.errors[text] ?? 0) + n;
    }
  }
  return all;
}

// ---- 100,000 entries ----

/** One file as a computer reports it. It lies in a folder that no machine downloads, so its contents never exist. */
async function entry(i: number): Promise<Record<string, unknown>> {
  const chunks = [{ sha256: createHash("sha256").update(`entry ${i}`).digest("hex"), size: 2_000 + (i % 900) }];
  const path = `node_modules/package-${Math.floor(i / 2_000)}/lib/part-${Math.floor(i / 50) % 40}/component-file-${i}.tsx`;
  return { op: "put", path, base: { any: true }, kind: "file", mtimeMs: Date.now(), size: chunks[0]!.size, chunks, crc32: "00000000", exec: false, contentId: await contentIdOf(chunks) };
}

/** Puts `files` entries into the hub, in commits as large as a computer sends them. */
export async function fill(hub: TestHub, files: number): Promise<Part> {
  const space = hub.boot.space.spaceId;
  let size: number = DEFAULTS.commitMaxChanges;
  let slowest = 0;
  let refused = 0;
  let inARow = 0;
  let reason = "";
  const started = Date.now();
  let n = (await hubState(hub)).files[space] ?? 0;
  while (n < files && inARow < 12) {
    const changes = await Promise.all(Array.from({ length: Math.min(size, files - n) }, (_, k) => entry(n + k)));
    const from = Date.now();
    try {
      await hub.phone.bearer(hub.boot.laptop.token, "POST", `/v1/ns/${space}/commit`, { idempotencyKey: idempotencyKey(), changes, options: { autoParents: true } });
      slowest = Math.max(slowest, Date.now() - from);
      n += changes.length;
      inARow = 0;
      if (n % 10_000 < changes.length) say(`  ${number(n)} of ${number(files)} entries`);
    } catch (err) {
      reason = why(err);
      refused += 1;
      inARow += 1;
      // A computer sends the same commit again. After three refusals smaller ones let the rest of the run still measure.
      if (inARow % 3 === 0) size = Math.max(50, Math.floor(size / 2));
      await sleep(3_000);
    }
  }
  const held = (await hubState(hub)).files[space] ?? 0;
  const broken: string[] = [];
  if (held !== files) broken.push(`the hub holds ${number(held)} of ${number(files)} entries${reason === "" ? "" : `: ${reason}`}`);
  if (size < DEFAULTS.commitMaxChanges) broken.push(`the hub did not take ${number(DEFAULTS.commitMaxChanges)} entries in one commit, as a computer sends them: ${reason}`);
  const again = refused === 0 ? "" : `. Refused ${times(refused)} on the way: ${reason}`;
  return { lines: [`| ${number(held)} entries | ${duration(Date.now() - started)} | the slowest commit took ${duration(slowest)}${again} |`], broken };
}

// ---- The two daily jobs ----

/** Lets the hub make its daily copy of the index, or its daily cleanup, now. It runs in the hub's own alarm, as every day. */
export async function daily(hub: TestHub, job: "copy" | "cleanup"): Promise<Part> {
  const name = `daily ${job}`;
  const done = (s: HubState): boolean => (job === "copy" ? s.copied : s.cleaned);
  const before = await hubState(hub);
  const started = Date.now();
  await patiently(() => ask(hub, "POST", job));
  let state = before;
  do {
    await sleep(1_000);
    state = await hubState(hub);
  } while (!done(state) && Date.now() - started < minutes(10));
  // This part asks the hub every second, so it never sleeps: a new start means that Cloudflare ended it.
  const starts = state.starts - before.starts;
  const broken: string[] = [];
  if (!done(state)) broken.push(`the ${name} did not end within 10 minutes`);
  if (starts > 0) broken.push(`Cloudflare ended the hub ${times(starts)} in the ${name}, as it does when a program needs too much memory`);
  if (state.failures > 0) broken.push(`the ${name} failed ${times(state.failures)}`);
  return { lines: [`| The ${name} | ${duration(Date.now() - started)} | the hub's database holds ${number(state.databaseBytes / 1e6)} MB |`], broken };
}

// ---- Sessions at work ----

/** One reply: `steps` steps, each a command, two seconds of text and four of thinking, and then a file. */
function reply(steps: number, file: string): string {
  const step = (i: number): string => `fake:echo working on part ${i}\nfake:tool Bash {"command":"make part-${i}"}\nfake:stream 20 100\nfake:sleep 4400`;
  return `${Array.from({ length: steps }, (_, i) => step(i + 1)).join("\n")}\nfake:write ${file} the end of ${file}`;
}
const STEP_MS = 6_400;

/** The laptop and the server of the test: the real programs, each with a home of its own, and an agent that is pretended. */
async function devices(hub: TestHub): Promise<{ laptop: Laptop; server: Runner }> {
  const binaries = await ensureBinaries(harnessEnv());
  const missing = missingNeeds(binaries);
  if (missing.length > 0) throw new Stopped(`the lunafold program cannot run in a test: ${missing.join("; ")}`);
  const shared = { binaries, stubs: writeStubs(join(hub.dir, "stubs")), routerUrl: hub.origin, caFile: hub.caFile, env: { LUNAFOLD_SESSIONS: "on", LUNAFOLD_AWAKE: "all" } };
  const laptop = new Laptop({ ...shared, dir: join(hub.dir, "l"), logFile: join(hub.dir, "laptop.log"), boot: hub.boot, deviceName: "test-laptop" });
  const server = new Runner({ ...shared, dir: join(hub.dir, "m"), logFile: join(hub.dir, "server.log"), machineToken: hub.serverToken, idleExitS: 86_400 });
  laptop.writeConfig();
  // The laptop changes its token now and then and keeps the new one.
  if (!existsSync(join(laptop.secretsDir, "device-token"))) await laptop.storeToken(hub.boot.laptop.token);
  return { laptop, server };
}

/** Whether the test's laptop can run here, with its things in the run's folder `dir`. Asked before anything is made. */
export async function checkPrograms(dir: string): Promise<void> {
  if (Buffer.byteLength(join(dir, "l", "h", ".lunafold", "run", "daemon.sock")) > MAX_SOCKET_PATH) throw new Stopped("the path of this folder is too long for a test laptop. Get the code into a folder with a shorter path, such as ~/lunafold");
  try {
    await ensureBinaries(harnessEnv());
  } catch (err) {
    throw new Stopped(`the lunafold program could not be built. Is Go installed? ${(err as Error).message.split("\n")[0]}`);
  }
}

/** Sends one message as the web app does: with one key for all tries, so the hub takes it once. */
async function send(hub: TestHub, session: string, text: string): Promise<void> {
  const message = { idempotencyKey: idempotencyKey(), content: [{ type: "text", text }] };
  await patiently(() => hub.phone.web("POST", `/v1/sessions/${encodeURIComponent(session)}/prompt`, message));
}

/** The files in `folder` in the hub, name to content id. */
async function inHub(hub: TestHub, folder: string): Promise<Map<string, string>> {
  interface Page {
    entries?: { path: string; contentId?: string; deleted?: boolean }[];
    nextCursor?: string | null;
  }
  const out = new Map<string, string>();
  for (let cursor = ""; ; ) {
    const page: Page = (await patiently(() => hub.phone.web<Page>("GET", `/v1/ns/${hub.boot.space.spaceId}/entries?path=${folder}${cursor}`, undefined, [404]))).body;
    for (const e of page.entries ?? []) if (e.deleted !== true) out.set(e.path.slice(folder.length + 1), e.contentId ?? "");
    if (page.nextCursor === null || page.nextCursor === undefined) return out;
    cursor = `&cursor=${encodeURIComponent(page.nextCursor)}`;
  }
}

/** The same for a folder on this computer. Its files are small, so each has one piece. */
async function onDisk(dir: string): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  for (const [name, sha256] of localTree(dir)) out.set(name, await contentIdOf([{ sha256, size: statSync(join(dir, name)).size }]));
  return out;
}

/** Lets `sessions` sessions work side by side for so many minutes, with a laptop and a server that follow each other. */
export async function work(hub: TestHub, o: { minutes: number; sessions: number }): Promise<Part & { ms: number; used: Counted }> {
  // A reply of 30 steps takes a bit more than 3 minutes. In a short trial it is half as long as the trial.
  const steps = Math.min(30, Math.max(2, Math.floor(minutes(o.minutes) / STEP_MS / 2)));
  // Named after this attempt: one that was stopped may have left files.
  const folder = `work-${Date.now().toString(36)}`;
  const { laptop, server } = await devices(hub);
  const broken: string[] = [];
  let running: ManagedProcess | null = null;
  try {
    await laptop.start();
    running = new ManagedProcess("the test server", server.spec(1));
    await waitFor("the test laptop and the test server are online", async () => ((await patiently(() => hub.phone.devices())).filter((d) => d.presence === "online").length === 2 ? true : undefined), { timeoutMs: minutes(10), intervalMs: 3_000 });
    const sessions: { id: string; name: string; sent: number }[] = [];
    for (let i = 1; i <= o.sessions; i++) {
      const { requestId } = await hub.phone.createSession(hub.boot.space.spaceId, `fake:echo session ${i} is ready`);
      const id = await waitFor(`session ${i} starts`, async () => (await patiently(() => hub.phone.sessionRequest(requestId))).sessionId ?? undefined, { timeoutMs: minutes(3), intervalMs: 1_000 });
      sessions.push({ id, name: `session ${i}`, sent: 0 });
    }
    const replies = (): number => sessions.reduce((sum, s) => sum + s.sent, 0);

    const before = await countOf(hub);
    const started = Date.now();
    const news = setInterval(() => say(`  ${Math.round((Date.now() - started) / 60_000)} of ${o.minutes} minutes, ${replies()} replies`), minutes(5));
    try {
      await Promise.all(
        sessions.map(async (s, i) => {
          while (Date.now() - started < minutes(o.minutes)) {
            const file = `${folder}/session-${i + 1}-part-${s.sent + 1}.md`;
            await send(hub, s.id, reply(steps, file));
            s.sent += 1;
            // The end of a reply is seen on the laptop's own disk, so that looking costs the hub nothing.
            const sent = Date.now();
            while (!existsSync(join(laptop.spacePath, file))) {
              if (Date.now() - sent > steps * STEP_MS * 3 + minutes(3)) return void broken.push(`a reply of ${s.name} did not end`);
              await sleep(500);
            }
          }
        }),
      );
    } finally {
      clearInterval(news);
    }
    const ms = Date.now() - started;
    const after = await countOf(hub);
    const used = { ...after };
    for (const k of COUNTS) used[k] -= before[k];

    // Every file of every reply is on both machines and in the hub.
    const made = await onDisk(join(laptop.spacePath, folder));
    if (made.size !== replies() && broken.length === 0) broken.push(`${replies()} replies left ${made.size} files`);
    let late: string[] = [];
    for (let i = 0; i < 60; i++) {
      const [there, onServer] = [await inHub(hub, folder), await onDisk(join(server.spaceRoot(hub.boot.space.davName), folder))];
      late = [...made].filter(([name, id]) => there.get(name) !== id || onServer.get(name) !== id).map(([name]) => name);
      if (late.length === 0) break;
      await sleep(5_000);
    }
    if (late.length > 0) broken.push(`${late.length} files did not reach the server within 5 minutes: ${late.slice(0, 3).join(", ")}`);
    // And every message ran once. One more for the first, which only started the session.
    for (const s of sessions) {
      if ((await patiently(() => hub.phone.session(s.id))).state === "error") broken.push(`${s.name} ended with an error`);
      const ran = (await patiently(() => hub.phone.allEvents(s.id))).filter((e) => e.type === "turn.started").length;
      if (ran !== s.sent + 1) broken.push(`${s.name} got ${s.sent + 1} messages and ran ${ran}`);
    }
    const again = used.starts > 0 ? `. Cloudflare started the hub anew ${times(used.starts)}` : "";
    return { ms, used, broken, lines: [`| ${o.sessions} sessions of Lunafold's own at work | ${duration(ms)} | ${number(replies())} replies with ${number(replies() * steps)} steps${again} |`] };
  } finally {
    await laptop.stop().catch(() => undefined);
    await running?.stop({ graceMs: 20_000 });
  }
}

// ---- A free day that is used up ----

/** Whether a laptop's status says that something is not as it should be. */
const saysSo = (s: DaemonStatus): boolean => !s.router.connected || s.router.lastError !== null || s.spaces.some((x) => x.state !== "idle" || x.pendingUploads > 0);

/**
 * Uses up what is left of the free day, writes one more file on the laptop, and watches until the day begins anew at
 * `until`: the file has to arrive then, with nobody doing anything.
 */
export async function pastLimit(hub: TestHub, o: { until: number; everyMs: number }): Promise<Part> {
  const { laptop } = await devices(hub);
  // A folder that the sessions made, so the hub has it: a new one can wait, and waits already on a day that is mostly used.
  const folder = readdirSync(laptop.spacePath).find((name) => name.startsWith("work-")) ?? "limit";
  const [before, after] = ["before", "after"].map((name) => `limit-${Date.now().toString(36)}-${name}.txt`) as [string, string];
  const lines: string[] = [];
  const broken: string[] = [];
  const write = (name: string): void => {
    mkdirSync(join(laptop.spacePath, folder), { recursive: true });
    writeFileSync(join(laptop.spacePath, folder, name), `written at ${new Date().toISOString()}\n`);
  };
  const arrives = (name: string, timeoutMs: number): Promise<boolean> =>
    waitFor(name, async () => ((await inHub(hub, folder).catch(() => new Map())).has(name) ? true : undefined), { timeoutMs, intervalMs: Math.min(o.everyMs, 10_000) }).catch(() => false);
  /** One small request to the hub: "" when it answers, else what it says. */
  const answer = async (): Promise<string> => {
    try {
      const res = await fetch(`${hub.origin}/v1/health`, { headers: NAME, signal: AbortSignal.timeout(20_000) });
      const text = await res.text();
      return res.status === 200 ? "" : why(new HttpError("GET", res.url, res.status, text));
    } catch (err) {
      return why(err);
    }
  };

  await laptop.start();
  try {
    write(before);
    if (!(await arrives(before, minutes(3)))) throw new Stopped("the test laptop did not sync before the limit. Nothing was used up");

    say("Using up what is left of the free day. This can take 20 minutes.");
    const today = new Date().toISOString().slice(0, 10);
    let counted = await countOf(hub, today);
    let asked = 0;
    let refusal = "";
    // Refused for 10 seconds without a break: that is the limit and no hiccup.
    for (let since = 0; since === 0 || Date.now() - since < Math.min(o.everyMs, 10_000); ) {
      if (Date.now() >= o.until) throw new Stopped("the free day ended before it was used up. Start this again earlier in the day: it ends at midnight UTC");
      const answers = await Promise.all(Array.from({ length: 40 }, answer));
      const refusals = answers.filter((a) => a !== "");
      asked += answers.length - refusals.length;
      // 1015 means too many at once, and not too many today.
      if (refusals.some((a) => a.includes("1015"))) {
        since = 0;
        await sleep(10_000);
        continue;
      }
      if (refusals.length === answers.length) {
        since ||= Date.now();
        refusal = refusals[0]!;
        await sleep(1_000);
        continue;
      }
      since = 0;
      if (asked >= 2_000) {
        counted = await countOf(hub, today);
        asked = 0;
      }
    }
    say(`The free day is used up. The next one begins in ${duration(o.until - Date.now())}. Leave this running.`);
    const words = await ask(hub, "GET", "state").then(() => "", (err: unknown) => /"platform":"([^"]*)"/.exec(err instanceof HttpError ? err.text : "")?.[1] ?? why(err));
    const requests = counted.calls + counted.alarms + asked;
    lines.push(
      `- The hub refused after ${number(requests)} calls and ${number(counted.messages)} messages on this day.`,
      `- With each message as one request that is ${number(requests + counted.messages)}. With 20 messages as one it is ${number(requests + counted.messages / 20)}. Free are 100,000: the nearer number is how Cloudflare counts.`,
      `- The hub's answer: ${refusal}. Cloudflare's words: ${words}`,
    );

    write(after);
    const wrote = Date.now();
    let shown = await laptop.control.status();
    // "syncing" is its first try: what it says of a refused one comes a moment later.
    while ((!saysSo(shown) || shown.spaces.some((x) => x.state === "syncing")) && Date.now() < Math.min(o.until, wrote + minutes(5))) {
      await sleep(1_000);
      shown = await laptop.control.status();
    }
    const [folderNow] = shown.spaces;
    const { connected, lastError } = shown.router;
    const took = duration(Date.now() - wrote);
    lines.push(`- The laptop's status ${took} after the file was written: ${connected ? "connected" : "not connected"}${lastError === null ? "" : ` (${lastError.code})`}, its folder "${folderNow?.state}" with ${folderNow?.pendingUploads} to send.`);
    if (!saysSo(shown)) broken.push(`for ${took} the laptop's status did not say that a file waits`);

    while (Date.now() < o.until) await sleep(Math.min(o.everyMs, o.until - Date.now()));
    const back = await waitFor("the hub answers again", async () => ((await answer()) === "" ? Date.now() - o.until : undefined), { timeoutMs: minutes(60), intervalMs: o.everyMs }).catch(() => null);
    if (back === null) broken.push("the hub did not answer within an hour of the new day");
    else if (!(await arrives(after, minutes(60)))) broken.push("the waiting file did not arrive within an hour of the new day");
    else lines.push(`- The hub answered again ${duration(back)} after the new day began, and the waiting file was there ${duration(Date.now() - o.until)} after it.`);
    return { lines, broken };
  } finally {
    await laptop.stop().catch(() => undefined);
  }
}
