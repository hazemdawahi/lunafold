import { D, PROTOCOL_VERSION, type DeploymentStatus, type Device, type Hardware, type KeptFolder, type MachinePower, type MachineStatus, type Project, type SessionSummary, type Space } from "../contract.ts";
import { app, LAST_LOOK_KEY, mayRemember, whenSignedOut, type AppState } from "./app.ts";
import { needsNow, twoVersions } from "./needs.ts";
import type { HubKept, HubProjects } from "./projects.ts";
import type { SessionMap } from "./sessions.ts";

// The last look (contracts/DECISIONS.md D-412): a small copy of what the page showed, so that it opens at once the next
// time and asks the hub behind that. It holds the names, states and times of sessions, machines, folders and projects,
// how many things needed the owner, and how many jobs there were. It never holds a message, a prompt, a draft, the words
// of a request, a command, a job's name, a file, a path of a held delete, the details of a warning, an error message, a
// passkey, a browser, an app password or a token: what is copied is named field by field below, and anything new stays
// out until someone names it.
//
// It ends with the web session, after `webLastLookMaxAgeMs` at the latest, at sign-out and at a 401. It is read as text
// from outside: every field is checked, a copy that is not as expected is dropped in silence, and it gives no right to
// anything. Without storage (a private window) the page works as before.

const VERSION = 1;
/** A row shows no more of a title than this. */
const TITLE_MAX = 300;

/** The room over the lists of the first screen without sessions of our own (D-1065), in whole px: at this width of the window, the heights of its sentence and of all that asks him. */
export interface Above {
  width: number;
  line: number;
  asks: number;
}
/** More than that no screen has: the copy goes without it. */
const LINE_MAX = 400;
const ASKS_MAX = 4000;

export interface Remembered {
  savedAt: number;
  needs: number;
  jobs: number;
  above: Above | null;
  status: DeploymentStatus;
  sessions: SessionMap;
  projects: HubProjects;
  kept: HubKept;
  models: Record<string, string>;
}

// What is copied, by name.

const SESSION = ["sessionId", "title", "spaceId", "cwd", "projectId", "agent", "state", "pausedReason", "errorReason", "where", "kind", "runnerDeviceId", "lastHolderDeviceId", "registeredByDeviceId", "createdAt", "updatedAt", "lastActivityAt", "archived", "pinned", "usage"] as const;
const DEVICE = ["deviceId", "kind", "name", "primary", "createdAt", "lastSeenAt", "presence", "asleep", "appVersion", "claudeCodeVersion", "keptHere"] as const;
const MACHINE = ["provider", "state", "deviceId", "claudeCodeVersion", "startedAt", "alwaysOn"] as const;
/** A server's power: its card has its lines from the start, and no button works before the hub has answered. */
const POWER = ["state", "since", "can", "provider", "noPlan"] as const;
const SPACE = ["spaceId", "name", "davName", "caseInsensitive", "createdAt", "headSeq", "trackedFiles", "totalBytes"] as const;
const PROJECT = ["projectId", "spaceId", "root", "kind", "name", "mainProjectId", "parentProjectId", "state", "lastActivityAt", "servers"] as const;
const KEPT = ["id", "spaceId", "path", "name", "deviceId", "deviceName", "since"] as const;

const pick = (from: object, keys: readonly string[]) => Object.fromEntries(keys.flatMap((k) => ((from as Record<string, unknown>)[k] === undefined ? [] : [[k, (from as Record<string, unknown>)[k]]])));

const amount = (v: unknown): number | undefined => (typeof v === "number" && Number.isFinite(v) ? v : undefined);
/**
 * What a machine reports of itself, for the fact beside its name (machineFacts.ts): it stands there from the start, so no
 * name moves for it. The machine's own words, so what is not as expected is left out, both on the way in and out.
 */
function reported(from: object): Pick<Device, "hardware" | "diskFreeBytes"> {
  const { hardware: h, diskFreeBytes } = from as { hardware?: Record<string, unknown> | null; diskFreeBytes?: unknown };
  const gpus = (Array.isArray(h?.gpus) ? h.gpus : []) as Array<Record<string, unknown> | null>;
  const hardware: Hardware = {
    cpus: amount(h?.cpus),
    memoryBytes: amount(h?.memoryBytes),
    diskBytes: amount(h?.diskBytes),
    gpus: gpus.slice(0, 16).flatMap((g) => (typeof g?.model === "string" ? [{ model: g.model.slice(0, 128), vramBytes: amount(g.vramBytes) }] : [])),
    xcode: h?.xcode === true ? true : undefined,
  };
  return { ...(h ? { hardware } : {}), diskFreeBytes: amount(diskFreeBytes) };
}

const keptMachine = (m: MachineStatus) => ({ ...pick(m, MACHINE), power: m.power && pick(m.power, POWER) });

/** The copy as text; null while there is nothing worth keeping (not signed in, or itself only a copy). */
export function lastLook(s: AppState, needs: number, seen: Readonly<Record<string, string>>, now: number = Date.now()): string | null {
  if (s.auth !== "signed_in" || s.stale || !s.me || !s.status || !s.sessionsLoaded) return null;
  const { status } = s;
  const newest = Object.values(s.sessions)
    .sort((a, b) => b.lastActivityAt - a.lastActivityAt)
    .slice(0, D.webLastLookSessionsMax);
  for (let n = newest.length; ; n = Math.floor(n / 2)) {
    const sessions = newest.slice(0, n);
    const text = JSON.stringify({
      v: VERSION,
      deploymentId: status.deploymentId,
      savedAt: now,
      expiresAt: Math.min(s.me.webSession.expiresAt, now + D.webLastLookMaxAgeMs),
      needs,
      jobs: status.jobs?.length ?? 0,
      above: s.lastAbove,
      status: {
        routerVersion: status.routerVersion,
        mode: status.mode,
        list: status.list,
        devices: status.devices.filter((d) => d.revokedAt === null).map((d) => ({ ...pick(d, DEVICE), ...reported(d), lone: d.fileSync && (d.fileSync.problemCount ?? 0) })),
        machine: keptMachine(status.machine),
        machines: status.machines?.map(keptMachine),
        spaces: status.spaces.map((x) => pick(x, SPACE)),
      },
      sessions: sessions.map((x) => ({ ...pick(x, SESSION), title: x.title?.slice(0, TITLE_MAX) ?? null })),
      projects: Object.values(s.projects).flatMap((list) => list.map((p) => pick(p, PROJECT))),
      kept: Object.values(s.kept).flatMap((list) => list.map((k) => pick(k, KEPT))),
      models: Object.fromEntries(sessions.flatMap((x) => (seen[x.sessionId] ? [[x.sessionId, seen[x.sessionId]]] : []))),
    });
    // Its size as the browser counts it, two bytes for each character at most.
    if (text.length * 2 <= D.webLastLookMaxBytes) return text;
    if (n === 0) return null;
  }
}

// Reading it back. Each of these gives the value, or throws: one thing that is not as expected, and the copy is dropped.

class Unexpected extends Error {}
type Raw = Record<string, unknown>;

function bad(): never {
  throw new Unexpected("the kept copy is not as expected");
}
const object = (v: unknown): Raw => (typeof v === "object" && v !== null && !Array.isArray(v) ? (v as Raw) : bad());
const items = (v: unknown): Raw[] => (Array.isArray(v) ? v.map(object) : bad());
const text = (v: unknown, max = 1024): string => (typeof v === "string" && v.length <= max ? v : bad());
const maybe = <T>(v: unknown, read: (v: unknown) => T): T | null => (v === null || v === undefined ? null : read(v));
const number = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) ? v : bad());
const flag = (v: unknown): boolean => (typeof v === "boolean" ? v : bad());
/** A code of the hub's: a state, a reason, a kind. One this page does not know is fine, a sentence is not. */
const code = (v: unknown): string => (typeof v === "string" && /^[a-z][a-z0-9_-]{0,63}$/.test(v) ? v : bad());
const id = (prefix: string) => (v: unknown) => (typeof v === "string" && new RegExp(`^${prefix}_[0-9a-z]{26}$`).test(v) ? v : bad());
const sessionId = (v: unknown) => (typeof v === "string" && /^[\w-]{1,128}$/.test(v) ? v : bad());

function readSession(o: Raw): SessionSummary {
  const usage = maybe(o.usage, object);
  return {
    sessionId: sessionId(o.sessionId),
    agent: code(o.agent),
    spaceId: id("spc")(o.spaceId),
    cwd: text(o.cwd),
    title: maybe(o.title, text),
    state: code(o.state) as SessionSummary["state"],
    pausedReason: maybe(o.pausedReason, code) as SessionSummary["pausedReason"],
    errorReason: maybe(o.errorReason, code) as SessionSummary["errorReason"],
    where: code(o.where) as SessionSummary["where"],
    kind: maybe(o.kind, code) as SessionSummary["kind"],
    runnerDeviceId: maybe(o.runnerDeviceId, id("dev")),
    lastHolderDeviceId: maybe(o.lastHolderDeviceId, id("dev")),
    ...(o.registeredByDeviceId === undefined ? {} : { registeredByDeviceId: id("dev")(o.registeredByDeviceId) }),
    ...(o.projectId === undefined ? {} : { projectId: id("prj")(o.projectId) }),
    createdAt: maybe(o.createdAt, number),
    updatedAt: number(o.updatedAt),
    lastActivityAt: number(o.lastActivityAt),
    archived: flag(o.archived),
    pinned: flag(o.pinned),
    usage: usage ? { used: number(usage.used), size: number(usage.size), costUsd: maybe(usage.costUsd, number) } : null,
    // Not in the copy: what waits, and who holds what, is the hub's to say.
    lease: null,
    epoch: 0,
    attached: null,
    queueLength: 0,
    pendingInputs: 0,
    lastSeq: 0,
    stateSync: "full",
    stateBytes: null,
    createdFrom: null,
    agentModeId: null,
  };
}

function readPower(p: Raw): MachinePower {
  const can = object(p.can);
  return {
    state: code(p.state) as MachinePower["state"],
    since: number(p.since),
    can: { start: flag(can.start), stop: flag(can.stop), restart: false },
    by: [],
    provider: code(p.provider) as MachinePower["provider"],
    ...(p.noPlan === undefined ? {} : { noPlan: code(p.noPlan) as MachinePower["noPlan"] }),
    key: "none",
  };
}

const readMachine = (m: Raw): MachineStatus => ({
  provider: code(m.provider) as MachineStatus["provider"],
  state: code(m.state) as MachineStatus["state"],
  region: null,
  deviceId: maybe(m.deviceId, id("dev")),
  claudeCodeVersion: maybe(m.claudeCodeVersion, (v) => text(v, 64)),
  startedAt: maybe(m.startedAt, number),
  alwaysOn: flag(m.alwaysOn),
  size: null,
  image: null,
  lastError: null,
  retry: null,
  ...(m.power === undefined ? {} : { power: readPower(object(m.power)) }),
});

function readStatus(o: Raw, deploymentId: string, savedAt: number): DeploymentStatus {
  const mode = code(o.mode) as DeploymentStatus["mode"];
  return {
    deploymentId,
    routerVersion: text(o.routerVersion, 64),
    protocol: PROTOCOL_VERSION,
    serverTime: savedAt,
    mode,
    list: amount(o.list),
    devices: items(o.devices).map(
      (d): Device => ({
        ...reported(d),
        // Whether it said how far its files are, and how many were only there: the lines have their place before the hub says them again.
        ...(d.lone === undefined ? {} : { fileSync: { reportedAt: savedAt, state: "unknown", up: 0, down: 0, problemCount: number(d.lone) } }),
        deviceId: id("dev")(d.deviceId),
        kind: code(d.kind) as Device["kind"],
        name: text(d.name, 128),
        primary: flag(d.primary),
        createdAt: number(d.createdAt),
        lastSeenAt: maybe(d.lastSeenAt, number),
        presence: code(d.presence) as Device["presence"],
        ...(d.asleep === true ? { asleep: true } : {}),
        appVersion: maybe(d.appVersion, (v) => text(v, 64)),
        claudeCodeVersion: maybe(d.claudeCodeVersion, (v) => text(v, 64)),
        keptHere: amount(d.keptHere),
        os: null,
        arch: null,
        agents: [],
        revokedAt: null,
      }),
    ),
    machine: readMachine(object(o.machine)),
    ...(o.machines === undefined ? {} : { machines: items(o.machines).map(readMachine) }),
    spaces: items(o.spaces).map(
      (x): Space => ({
        spaceId: id("spc")(x.spaceId),
        name: text(x.name, 256),
        davName: text(x.davName, 256),
        caseInsensitive: flag(x.caseInsensitive),
        createdAt: number(x.createdAt),
        headSeq: number(x.headSeq),
        trackedFiles: number(x.trackedFiles),
        totalBytes: number(x.totalBytes),
      }),
    ),
    // Limits and plans are not in the copy: a screen that shows one waits for the hub (`app.stale`).
    settings: {
      mode,
      pathMode: "mirror",
      sessionRecentDays: 0,
      massDeleteMinFiles: 0,
      massDeletePercent: 0,
      historyRetentionDays: 0,
      webdavLockTimeoutDefaultS: 0,
      storageBudgetBytes: 0,
      awaitingInputMaxS: 0,
      turnMaxDurationS: 0,
      machineDailyRunMaxS: 0,
      apiSpendDailyMaxUsd: 0,
      machineSize: "small",
      machineRegion: null,
    },
    caps: { plan: "free", webdavPutMaxBytes: 0, downloadMaxChunkReads: 0, zipMaxChunkReads: 0, blobBatchMaxCount: 0, blobMissingQueryMax: 0, workerCpuMs: 0 },
    sync: { namespaces: [] },
    guards: [],
    sessions: { total: 0, running: 0, awaitingPermission: 0, paused: 0, error: 0 },
    warnings: [],
  };
}

function readProject(p: Raw): Project {
  return {
    projectId: id("prj")(p.projectId),
    spaceId: id("spc")(p.spaceId),
    root: text(p.root),
    kind: code(p.kind) as Project["kind"],
    name: text(p.name, 256),
    mainProjectId: maybe(p.mainProjectId, id("prj")),
    parentProjectId: maybe(p.parentProjectId, id("prj")),
    state: code(p.state) as Project["state"],
    lastActivityAt: maybe(p.lastActivityAt, number),
    ...(Array.isArray(p.servers) && { servers: p.servers.map(id("dev")) }),
  };
}

/** Sizes, and nothing else: where one is missing or cannot be, the rest of the copy holds without them. */
function readAbove(v: unknown): Above | null {
  const { width, line, asks } = (typeof v === "object" && v !== null ? v : {}) as Raw;
  const fits = (n: unknown, max: number): n is number => Number.isInteger(n) && (n as number) >= 0 && (n as number) <= max;
  return fits(width, Infinity) && fits(line, LINE_MAX) && fits(asks, ASKS_MAX) ? { width, line, asks } : null;
}

function readKept(k: Raw): KeptFolder {
  return { id: id("kep")(k.id), spaceId: id("spc")(k.spaceId), path: text(k.path), name: text(k.name, 256), deviceId: id("dev")(k.deviceId), deviceName: text(k.deviceName, 128), since: number(k.since) };
}

/** Reads a copy; null for one that has ended, is of another version, or is not as expected. */
export function readLastLook(raw: string | null, now: number = Date.now()): Remembered | null {
  if (!raw || raw.length > D.webLastLookMaxBytes) return null;
  try {
    const o = object(JSON.parse(raw));
    const [savedAt, expiresAt] = [number(o.savedAt), number(o.expiresAt)];
    if (o.v !== VERSION || now >= expiresAt || expiresAt > savedAt + D.webLastLookMaxAgeMs || savedAt > now + 60_000) return null;
    const projects: Record<string, Project[]> = {};
    for (const p of items(o.projects).map(readProject)) (projects[p.spaceId] ??= []).push(p);
    const kept: Record<string, KeptFolder[]> = {};
    for (const k of items(o.kept).map(readKept)) (kept[k.spaceId] ??= []).push(k);
    return {
      savedAt,
      needs: Math.max(0, Math.floor(number(o.needs))),
      jobs: Math.max(0, Math.floor(maybe(o.jobs, number) ?? 0)),
      above: readAbove(o.above),
      status: readStatus(object(o.status), id("dep")(o.deploymentId), savedAt),
      sessions: Object.fromEntries(items(o.sessions).map(readSession).map((s) => [s.sessionId, s])),
      projects,
      kept,
      models: Object.fromEntries(Object.entries(object(o.models)).map(([k, v]) => [sessionId(k), text(v, 256)])),
    };
  } catch {
    return null;
  }
}

/** The copy of last time; one that cannot be used is removed. */
export function recall(): Remembered | null {
  try {
    const raw = localStorage.getItem(LAST_LOOK_KEY);
    const last = readLastLook(raw);
    if (raw !== null && !last) forget();
    return last;
  } catch {
    return null; // storage is blocked
  }
}

/** The model last seen for each session, from state/ours.ts: a page without sessions of our own has none. */
let seen: () => Readonly<Record<string, string>> = () => ({});
/** Tells what keeps the copy up to date that a model is new. */
let modelNews = (): void => undefined;
export function copyModels(models: { get(): { seen: Readonly<Record<string, string>> }; subscribe(on: () => void): () => void }): void {
  seen = () => models.get().seen;
  models.subscribe(() => modelNews());
}

/** Writes the copy of what the page shows now, unless another tab has just taken it away: then this one asks who is here. */
export function remember(): void {
  if (!mayRemember()) return;
  const s = app.get();
  const next = lastLook(s, needsNow().length, seen());
  if (next === null) return;
  try {
    localStorage.setItem(LAST_LOOK_KEY, next);
  } catch {
    // Storage is blocked or full: the next start shows the logo first.
  }
}

export function forget(): void {
  try {
    localStorage.removeItem(LAST_LOOK_KEY);
  } catch {
    // storage is blocked
  }
}

/** Keeps the copy up to date from now on (main.tsx). Returns what stops it, for a test. */
export function keepLastLook(): () => void {
  let timer: ReturnType<typeof setTimeout> | null = null;
  const write = () => {
    if (timer !== null) clearTimeout(timer);
    timer = null;
    remember();
  };
  const soon = () => {
    if (timer === null) timer = setTimeout(write, D.webLastLookWriteAfterMs);
  };
  const hidden = () => {
    if (document.visibilityState === "hidden") write();
  };
  let before = app.get();
  const offApp = app.subscribe((s) => {
    if (s.sessions !== before.sessions || s.status !== before.status || s.projects !== before.projects || s.kept !== before.kept || s.lastAbove !== before.lastAbove) soon();
    before = s;
  });
  modelNews = soon;
  const offCopies = twoVersions.subscribe(soon);
  const offOut = whenSignedOut(() => {
    if (timer !== null) clearTimeout(timer);
    timer = null;
    forget();
  });
  document.addEventListener("visibilitychange", hidden);
  window.addEventListener("pagehide", write);
  return () => {
    if (timer !== null) clearTimeout(timer);
    offApp();
    modelNews = () => undefined;
    offCopies();
    offOut();
    document.removeEventListener("visibilitychange", hidden);
    window.removeEventListener("pagehide", write);
  };
}
