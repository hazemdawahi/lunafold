// What the tests of a new computer share (test/new-computer.test.ts, chaos/new-computer.test.ts, stress/): the first
// laptop gets its past, the hub is asked what it has, and the next computer joins with the phone's one yes.
import { mkdirSync, readdirSync, readFileSync, renameSync, utimesSync } from "node:fs";
import { dirname, join } from "node:path";
import { expect, onTestFinished } from "vitest";
import { BackWatch, here, untrue, type HasTools, type Wanted } from "./coming-back.ts";
import { NPM, type Downloads } from "./downloads.ts";
import type { Homebrew } from "./homebrew-stand-in.ts";
import { runOnce, type Laptop } from "./instances.ts";
import type { NewComputer } from "./new-computer.ts";
import { PublicRegistry, type Npm } from "./npm-stand-in.ts";
import { KEPT_DAYS, makeProjects, makeSessions, makeSetup, SETUP_ENTRIES, work, type OldSession } from "./old-laptop.ts";
import { port } from "./paths.ts";
import type { Entry, SessionSummary } from "./phone.ts";
import { sessionsOn } from "./position.ts";
import { agentText } from "./scenario.ts";
import type { Stack } from "./stack.ts";
import { sessionAt, talks } from "./talk.ts";
import { heard } from "./typed.ts";
import { waitFor } from "./wait.ts";

export const SYNC_MS = 120_000;
export const TOOLS: Record<string, string> = { tidynotes: "2.0.1", "@acme/greet": "1.4.0" };
/** A tool that the public registry does not have. */
const OWN_TOOL = "acme-deploy";
export const AGENT_NS = "agt_claude";

type Listed = SessionSummary & { title: string | null; lastActivityAt: number };

/** A live entry of the hub, by its path. */
export type Stored = Map<string, Entry>;

/** What the tests ask of the hub and of the phone. */
export class Hub {
  readonly s: Stack;
  constructor(s: Stack) {
    this.s = s;
  }

  /** Every live file of a namespace, asked with the token of a computer that is not removed. */
  async files(ns: string, by: Laptop): Promise<Stored> {
    const out: Stored = new Map();
    for (let cursor: string | null = null; ; ) {
      const q: string = cursor === null ? "" : `&cursor=${encodeURIComponent(cursor)}`;
      const ask = () => this.s.phone.bearer<{ entries: Entry[]; nextCursor: string | null }>(by.deviceToken(), "GET", `/v1/ns/${ns}/index?limit=1000${q}`);
      // The hub can close a line that was idle just as it is used again: a second try is on a new one.
      const page = (await ask().catch((err: unknown) => (err instanceof TypeError ? ask() : Promise.reject(err)))).body;
      for (const e of page.entries) if (e.kind !== "dir" && e.deleted !== true) out.set(e.path, e);
      cursor = page.nextCursor;
      if (cursor === null) return out;
    }
  }

  /** The list of sessions: as the page has it, or without sessions of our own as that computer does, since a page has none. */
  async sessions(by: Laptop): Promise<Listed[]> {
    const { phone, space: ws } = this.s;
    const path = `/v1/sessions?spaceId=${ws.spaceId}&limit=100`;
    return (await (sessionsOn ? phone.web<{ sessions: Listed[] }>("GET", path) : phone.bearer<{ sessions: Listed[] }>(by.deviceToken(), "GET", path))).body.sessions;
  }

  /** Starts a session there and waits until its first reply has ended. */
  async start(deviceId: string, cwd: string, prompt: string, says: string): Promise<string> {
    const { phone, space: ws } = this.s;
    const { requestId } = await phone.createSession(ws.spaceId, prompt, cwd, undefined, deviceId);
    const id = await waitFor("the session is there", async (seen) => {
      const r = await phone.sessionRequest(requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.sessionId ?? undefined;
    }, { timeoutMs: SYNC_MS });
    await this.said(id, deviceId, says);
    return id;
  }

  async said(id: string, deviceId: string, says: string): Promise<void> {
    await waitFor(`the session said "${says}" and is idle at ${deviceId}`, async (seen) => {
      const ss = await this.s.phone.session(id);
      seen.value = ss;
      return ss.state === "idle" && ss.lastHolderDeviceId === deviceId && agentText(await this.s.phone.allEvents(id)).includes(says) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 300 });
  }

  /** The owner goes on with a session of that project on that computer: from the phone, or he types there. */
  async goOn(id: string, c: NewComputer, project: string, says: string): Promise<void> {
    const deviceId = c.deviceId as string;
    if (!sessionsOn) {
      await talks("claude", c, project, [says], id);
      await waitFor(`the hub has "${says}"`, async (seen) => {
        const text = await hubText(this.s, c, `sessions/${id}/transcript.jsonl`);
        const { state, lastHolderDeviceId, lease } = await sessionAt(this.s.phone, c, id);
        seen.value = { state, lastHolderDeviceId, lease, text: text.slice(-300) };
        return text.includes(heard(says)) && state === "idle" && lease === null && lastHolderDeviceId === deviceId ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      return;
    }
    if ((await this.s.phone.session(id)).lastHolderDeviceId !== deviceId) expect([200, 202]).toContain((await this.s.phone.runOn(id, deviceId)).status);
    await this.s.phone.prompt(id, `fake:echo ${says}`);
    await this.said(id, deviceId, says);
  }

  /** The hub has the old laptop's folder. */
  async hasFiles(old: Laptop): Promise<void> {
    await waitFor("the hub has every file", async (seen) => {
      const files = await this.files(this.s.spaceNs, old);
      const missing = [...work(old.spacePath).keys()].filter((p) => !files.has(p));
      seen.value = `${missing.length} missing: ${missing.slice(0, 8).join(", ")}`;
      return missing.length === 0 ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
  }

  /** The hub has all of the old laptop: its files, every conversation with what is beside it, the setup and the tool list. */
  async hasAll(old: Laptop, sessions: Pick<OldSession, "id" | "more">[], tools: string[], timeoutMs = 240_000): Promise<void> {
    const { spaceNs, boot } = this.s;
    await waitFor("the hub has everything of the old laptop", async (seen) => {
      const [files, state] = [await this.files(spaceNs, old), await this.files(AGENT_NS, old)];
      const list = `config/devices/${boot.laptop.device.deviceId}/manifest.json`;
      const missing = [
        ...[...work(old.spacePath).keys()].filter((p) => !files.has(p)),
        ...sessions.flatMap((s) => [`sessions/${s.id}/transcript.jsonl`, ...s.more.map((p) => `sessions/${s.id}/dir/${p}`)]).filter((p) => !state.has(p)),
        ...SETUP_ENTRIES.map((p) => `config/${p}`).filter((p) => !state.has(p)),
        ...(tools.length === 0 || state.has(list) ? [] : [list]),
      ];
      seen.value = `${missing.length} missing: ${missing.slice(0, 8).join(", ")}`;
      return missing.length === 0 && (await old.control.status()).spaces[0]?.pendingUploads === 0 ? true : undefined;
    }, { timeoutMs, intervalMs: 1_000 });
    await old.control.flush();
  }

  /**
   * `npx lunafold join` on that computer with the phone's one yes, which `letIn` gives. `lunafold back` watches from the first
   * moment.
   */
  async join(c: NewComputer, npm: HasTools | null, want: Wanted, letIn: (requestId: string, number: string) => Promise<unknown> = (id, n) => this.s.phone.letIn(id, n)): Promise<{ screen: Promise<string>; back: BackWatch }> {
    const { phone, logsDir } = this.s;
    const line = await phone.addComputer();
    const run = c.join(line.command.replace("npx lunafold join ", ""));
    const number = await run.number();
    const asks = await waitFor("the card on the phone", async () => (await phone.joins()).find((j) => j.state === "asks"), { timeoutMs: 30_000 });
    await letIn(asks.requestId, number);
    // It ends only when everything is back or somebody leaves its screen.
    const screen = run.end(600_000).then((code) => {
      if (code !== 0) throw new Error(`join ended with ${code}:\n${run.screen}`);
      return run.screen;
    });
    screen.catch(() => {}); // whoever waits for it hears it
    await waitFor("the new computer's daemon answers", async () => c.control.status().then(() => true, () => (run.process.running ? undefined : Promise.reject(new Error(`join ended:\n${run.screen}`)))), { timeoutMs: SYNC_MS });
    const back = new BackWatch(c, npm, want, { program: c.lunafold, logFile: join(logsDir, `back-${c.o.deviceName}.log`) });
    onTestFinished(async () => void (await back.process.stop()));
    return { screen, back };
  }
}

/** Every file below `dir` that holds one of `words`. */
export function holding(dir: string, words: string[]): string[] {
  return readdirSync(dir, { withFileTypes: true, recursive: true })
    .filter((f) => f.isFile())
    .map((f) => join(f.parentPath, f.name))
    .filter((p) => {
      try {
        const bytes = readFileSync(p);
        return words.some((w) => bytes.includes(w));
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code === "ENOENT") return false;
        throw err;
      }
    });
}

/** The first laptop of a stack gets a past: it was used for months before Lunafold came. */
export async function withPast(s: Stack, registry: PublicRegistry): Promise<{ old: Laptop; npm: Npm; sessions: OldSession[] }> {
  const old = s.laptop;
  if (old === null) throw new Error("the stack has no laptop");
  await old.stop();
  const npm = registry.npm(join(old.o.dir, "node"));
  for (const [name, version] of Object.entries(TOOLS)) npm.install(name, version);
  npm.installOwn(OWN_TOOL, "0.3.0", OWN_TOOL);
  makeProjects(old.home, old.spacePath);
  makeSetup(old);
  const sessions = makeSessions(old.claudeConfigDir, old.spacePath);
  old.o.npm = npm;
  await old.start();
  return { old, npm, sessions };
}

export async function openRegistry(s: Stack): Promise<PublicRegistry> {
  const r = new PublicRegistry({ dir: join(s.runDir, "npm"), port: port(s.env.portBase, "npm"), certs: s.certs });
  await r.listen();
  r.publish("tidynotes", "2.0.1", "tidynotes");
  r.publish("@acme/greet", "1.4.0", "greet");
  return r;
}

/** Those that a new computer takes by itself, the newest first: Claude would delete the others there by their age. */
export const comesBack = (sessions: OldSession[]): OldSession[] => newestFirst(sessions).filter((s) => s.days <= KEPT_DAYS);
export const newestFirst = (sessions: OldSession[]): OldSession[] => [...sessions].sort((a, b) => b.at - a.at);

/** The text of a stored file of the agent's namespace. */
export async function hubText(s: Stack, by: Laptop, path: string): Promise<string> {
  const res = await fetch(`${s.router.url}/v1/ns/${AGENT_NS}/file?path=${encodeURIComponent(path)}`, { headers: { authorization: `Bearer ${by.deviceToken()}` } });
  if (res.status !== 200) throw new Error(`${path}: ${res.status} ${await res.text()}`);
  return res.text();
}

// ---- A new computer that gets ready (environment.md §11): new-computer-ready.test.ts, new-computer-databases.test.ts ----

/** The switches of a daemon that gets projects ready in a test. `counts`: how many bytes each byte of its disk counts for. */
export const switches = (downloads: Downloads, brew: Homebrew | null, counts = 1): Record<string, string> => ({
  LUNAFOLD_TEST_PROJECT_URL: downloads.url,
  LUNAFOLD_TEST_PROJECT_DISK: String(counts),
  ...(brew && { LUNAFOLD_TEST_HOMEBREW: brew.prefix }),
});

/** Nobody touched a file or a folder below `dir` since then. The folders are last: packages are younger than their lock file. */
export function lastTouched(dir: string, days: number): void {
  const at = (Date.now() - days * 24 * 60 * 60 * 1000) / 1000;
  const all = readdirSync(dir, { withFileTypes: true, recursive: true });
  for (const e of [...all.filter((x) => x.isFile()), ...all.filter((x) => x.isDirectory())]) utimesSync(join(e.parentPath, e.name), at, at);
}

/** The owner's own `npm ci` in a project, long before the new computer. Its registry answers in this process. */
export async function installs(c: Laptop, project: string): Promise<void> {
  const r = await runOnce(process.execPath, [NPM, "ci", "--no-audit", "--no-fund"], { ...c.env(), PATH: `${dirname(process.execPath)}:/usr/bin:/bin` }, "", join(c.spacePath, project));
  if (r.code !== 0) throw new Error(`npm ci in ${project} ended with ${r.code}: ${r.stderr}`);
}

/**
 * The first computer starts with its projects, and once more when the hub has them: its list is made of the projects that it
 * knows at its start, and then every five minutes.
 */
export async function startsWithProjects(s: Stack, old: Laptop): Promise<void> {
  await old.start();
  await new Hub(s).hasFiles(old);
  await old.stop();
  await old.start();
}

/** The hub has all of these sessions, and the first computer said so: from now on it may be gone. */
export async function toldAll(s: Stack, sessions: Pick<OldSession, "id">[]): Promise<void> {
  await waitFor("the first computer keeps no part of a session for itself", async (seen) => {
    const all = await Promise.all(sessions.map(async (x) => (await sessionAt(s.phone, s.laptop as Laptop, x.id)) as unknown as { stateSync: string }));
    seen.value = all.map((x) => x.stateSync);
    return all.every((x) => x.stateSync !== "metadata") ? true : undefined;
  }, { timeoutMs: 120_000, intervalMs: 500 });
}

/** Ends the first computer for good. The next one belongs to the same person: its folders have the same names. */
export async function gone(s: Stack): Promise<string> {
  const old = s.laptop as Laptop;
  await old.stop();
  renameSync(old.o.dir, `${old.o.dir}-gone`);
  mkdirSync(old.o.dir);
  return old.o.dir;
}

/** What `lunafold back` says now, on one line and without its breaks, which has to be true, and once it says `what`. */
export const saying = (c: NewComputer, tools: HasTools | null, want: Wanted, what: string | RegExp, timeoutMs = 240_000): Promise<string> =>
  waitFor(`lunafold back says ${what}`, async (seen) => {
    const said = await c.cliOk("back");
    seen.value = said;
    expect(untrue(said, here(c, tools, want), want), said).toEqual([]);
    const text = said.replace(/\s+/g, " ");
    return (typeof what === "string" ? text.includes(what) : what.test(text)) ? text : undefined;
  }, { timeoutMs, intervalMs: 1_000 });
