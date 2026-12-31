// What a device says of itself, as the hub keeps and shows it (files-api.md §12, D-611): its report in `device.status`,
// and its agents in `hello` and `device.status`. Nothing here stores anything: the caller keeps both on the device's record.
import {
  AGENT_PROBLEMS,
  DEFAULTS,
  ERROR_CODES,
  WARNING_CODES,
  type AgentAuthStatus,
  type AgentModeName,
  type AgentSignInMethod,
  type AgentState,
  type AuthKind,
  type Bytes,
  type Device,
  type ErrorCode,
  type GpuReport,
  type GpuState,
  type Hardware,
  type HardwareGpu,
  type JsonObject,
  type ListeningPort,
  type NamespaceSyncStatus,
  type NoRoom,
  type PowerAdopted,
  type PowerReport,
  type RestoreCount,
  type RestoreReport,
  type RestoreState,
  type SyncPauseReason,
  type SyncProblem,
  type SyncState,
  type SyncWaiting,
  type Warning,
  type WarningCode,
} from "../../../contracts/ts/src/index.ts";
import { validatePath } from "../../../contracts/ts/src/files-service.ts";
import { canonicalJson, isRecord, utf8Bytes } from "../lib/json.ts";
import { NS_ID } from "./files/engine.ts";
import { cmpCodePoints } from "./files/tree.ts";
import { addressChars } from "./files/within.ts";
import { takePower, takePowers } from "./power/checks.ts";

export interface Report {
  hardware?: Hardware;
  diskFreeBytes?: Bytes;
  /** Absent for none; without a device's id. */
  warnings?: Warning[];
  /** What waits there for room or for the next day, all namespaces together; absent for nothing (stream.md §7.6). */
  waiting?: SyncWaiting;
  /** Of a server: its plan and what its host allows; of a laptop: the servers that it has adopted (power.md §10.1). */
  power?: PowerReport;
  powers?: PowerAdopted[];
  /** Of a computer that joined: what is back on it, and when it first had everything (state.md §13.8). */
  restore?: RestoreReport;
  restoredAt?: number;
  /** Of a server with a graphics card: how far its setup is (machine.md §7.11). */
  gpu?: GpuReport;
  /** Of a server: what its programs listen on (stream.md §7.8); absent when it does not say. */
  ports?: ListeningPort[];
  /** Of a computer: how many folders it keeps that the hub has no row of (keep-here.md §5); absent for none. */
  keptHere?: number;
}

/** How the files of a device stood in its newest report, and when that came. */
export interface SyncReport {
  at: number;
  namespaces: NsReport[];
}

/** One namespace of it (config.md §3). */
export interface NsReport {
  ns: string;
  applied: number;
  /** The hub's own count of the namespace's changes when the report came (D-682). */
  changes: number;
  up: number;
  down: number;
  /** Absent from a device of before D-680: its report proves nothing. */
  state?: SyncState;
  errorCode?: ErrorCode;
  oldestUpAt?: number;
  lastSyncAt?: number;
  pausedUntil?: number;
  pausedReason?: SyncPauseReason;
  /** First copies wait there for room or for the day. */
  waits?: true;
  problems?: SyncProblem[];
  problemCount?: number;
  /** Of a server: the projects that it has, sorted (server-projects.md §1); absent when it has everything. */
  projects?: string[];
  /** Of a server: the folder does not fit there (whole-folder.md §3). */
  noRoom?: NoRoom;
}

/** For each field its check: the value to keep, or undefined for a wrong one. A new field is one line in its table. */
type Checks<T> = { [K in keyof T]-?: (v: unknown) => T[K] | undefined };

/** The fields of `v` that are right. Only the table's names are read, so no other key of `v` can do anything. */
function take<T>(v: Record<string, unknown>, checks: Checks<T>): Partial<T> {
  const out: Partial<T> = {};
  for (const name of Object.keys(checks) as (keyof T & string)[]) {
    const kept = checks[name](v[name]);
    if (kept !== undefined) out[name] = kept;
  }
  return out;
}

const whole = (min: number, max: number) => (v: unknown) => (Number.isInteger(v) && (v as number) >= min && (v as number) <= max ? (v as number) : undefined);
const bytes = whole(1, DEFAULTS.hardwareBytesMax);

/** `HardwareText` in app/internal/contract: what does not show, or turns the direction of writing, is a blank. */
const HIDDEN = /[\p{White_Space}\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\ufffd]+/gu;
function text(v: unknown): string | undefined {
  if (typeof v !== "string") return undefined;
  return Array.from(v.replace(HIDDEN, " ").trim()).slice(0, DEFAULTS.hardwareTextMaxChars).join("").trim() || undefined;
}

const GPU: Checks<HardwareGpu> = { model: text, vramBytes: bytes };
function gpus(v: unknown): HardwareGpu[] | undefined {
  if (!Array.isArray(v)) return undefined;
  const cards = v.filter(isRecord).map((card) => take(card, GPU)).filter((card): card is HardwareGpu => card.model !== undefined);
  return cards.length > 0 ? cards.slice(0, DEFAULTS.hardwareGpusMax) : undefined;
}

const HARDWARE: Checks<Hardware> = {
  cpus: whole(1, DEFAULTS.hardwareCpusMax),
  cpuModel: text,
  memoryBytes: bytes,
  diskBytes: bytes,
  gpus,
  xcode: (v) => (v === true ? v : undefined),
};
function hardware(v: unknown): Hardware | undefined {
  const kept = isRecord(v) ? take(v, HARDWARE) : {};
  return Object.keys(kept).length > 0 ? kept : undefined;
}

/** A text that the schema's pattern takes as a whole. Each pattern has printable ASCII only, so none can start a line. */
const like = (pattern: RegExp, max: number) => (v: unknown) => (typeof v === "string" && v.length <= max && pattern.test(v) ? v : undefined);
const GPU_STATES: readonly GpuState[] = ["setting_up", "restarting", "ready", "restart", "unavailable", "off"];
/** GpuReport in contracts/schema/stream.json. */
const GPU_REPORT: Checks<GpuReport> = {
  state: (v) => (typeof v === "string" ? (GPU_STATES.find((state) => state === v) ?? "unavailable") : undefined),
  reason: like(/^[a-z][a-z_]{0,39}$/, 40),
  maker: (v) => (v === "nvidia" || v === "amd" ? v : undefined),
  card: like(/^[A-Za-z0-9 ._()/+:-]+$/, DEFAULTS.gpuTextMaxChars),
  count: whole(1, 1024),
  memoryMb: whole(1, 2 ** 30),
  driver: like(/^[0-9][0-9A-Za-z.-]{0,31}$/, 32),
  cuda: whole(1, 1000),
  line: like(/^[ -~]+$/, DEFAULTS.gpuLineMaxChars),
  restart: (v) => (v === "now" || v === "owner" ? v : undefined),
  at: whole(0, Number.MAX_SAFE_INTEGER),
};

/**
 * How far the setup of a server's graphics card is. A wrong field that can be absent is left out; with another one wrong
 * or missing there is no report. `TakeGPU` in app/internal/contract has the same rule.
 */
export function takeGpu(v: unknown): GpuReport | undefined {
  if (!isRecord(v)) return undefined;
  const { restart, ...rest } = take(v, GPU_REPORT);
  const { state, maker, card, count: cards, line, at } = rest;
  if (state === undefined || maker === undefined || card === undefined || cards === undefined || line === undefined || at === undefined) return undefined;
  const report: GpuReport = { ...rest, state, maker, card, count: cards, line, at };
  if (state !== "restart") return report;
  return restart === undefined ? undefined : { ...report, restart };
}

export const PORT_MAX = 65535;
export const takePort = whole(1, PORT_MAX);
const program = like(/^[A-Za-z0-9._+-]+$/, 32);
const spaceId = like(/^spc_[0-7][0-9a-hjkmnp-tv-z]{25}$/, 30);
function folder(v: unknown): string | undefined {
  try {
    validatePath(v as string, true);
    return v as string;
  } catch {
    return undefined;
  }
}
/** Labels decide nothing (D-526): a port with a wrong one is listed without it. */
function ports(v: unknown): ListeningPort[] | undefined {
  if (!Array.isArray(v)) return undefined;
  return v.slice(0, DEFAULTS.portsListMax).filter(isRecord).flatMap((p) => {
    const port = takePort(p["port"]);
    if (port === undefined) return [];
    const [space, cwd] = [spaceId(p["spaceId"]), folder(p["cwd"])];
    return [{ port, program: program(p["program"]) ?? null, ...(space !== undefined && cwd !== undefined ? { spaceId: space, cwd } : { spaceId: null, cwd: null }) }];
  });
}

/** A warning's code, also one that a newer version has. No name that every object has (`constructor`) looks like one. */
const isCode = (v: unknown): v is WarningCode => typeof v === "string" && /^[a-z]+(_[a-z0-9]+)+$/.test(v);

const isPlain = (v: unknown) => typeof v !== "object" || v === null;
/** Texts and numbers, and with `lists` lists and records of those. Deeper ones can be too deep to be written down again. */
const details = (v: unknown, lists: boolean) =>
  isRecord(v) ? (Object.fromEntries(Object.entries(v).filter(([, x]) => isPlain(x) || (lists && Object.values(x as object).every(isPlain)))) as JsonObject) : null;

function warnings(v: unknown): Warning[] | undefined {
  const kept: Warning[] = [];
  let left: number = DEFAULTS.deviceWarningsMaxBytes;
  for (const w of Array.isArray(v) ? v.filter(isRecord) : []) {
    const { code, message } = w;
    if (!isCode(code)) continue;
    for (const lists of [true, false]) {
      const warning = { code, message: typeof message === "string" ? message : "", details: details(w["details"], lists), deviceId: null };
      const size = utf8Bytes(JSON.stringify(warning));
      if (size > left) continue; // a long list of paths goes before the warning does
      left -= size;
      kept.push(warning);
      break;
    }
  }
  return kept.length > 0 ? kept : undefined;
}

const count = whole(0, Number.MAX_SAFE_INTEGER);
const WAITING: Checks<SyncWaiting> = {
  bytes: count,
  files: count,
  for: (v) => (v === "room" || v === "day" ? v : undefined),
  until: count,
  names: (v) => {
    const right = (Array.isArray(v) ? v : []).filter((p): p is string => typeof p === "string" && p.length <= DEFAULTS.pathMaxBytes);
    return right.length > 0 ? right.slice(0, DEFAULTS.syncProblemsMax) : undefined;
  },
  more: count,
};
/** For everybody but the owner's own eyes (`DeviceView.names`): how much waits, and not what. */
export function onlyHowMuch<T extends SyncWaiting>({ names: _names, more: _more, ...rest }: T): Omit<T, "names" | "more"> {
  return rest;
}
const namespacesOf = (sync: unknown) => (isRecord(sync) && Array.isArray(sync["namespaces"]) ? sync["namespaces"].filter(isRecord) : []);
function waitOf(n: Record<string, unknown>): SyncWaiting | undefined {
  const { bytes, files, for: why, until, names, more } = isRecord(n["waiting"]) ? take(n["waiting"], WAITING) : {};
  if (bytes === undefined || files === undefined || why === undefined || files === 0) return undefined;
  return { bytes, files, for: why, ...(until !== undefined && { until }), ...(names !== undefined && { names }), ...(more ? { more } : {}) };
}
/** Room stands before the day: a new day ends only the second (files-api.md §14.1). */
function waiting(sync: unknown): SyncWaiting | undefined {
  let all: SyncWaiting | undefined;
  const named: string[] = [];
  let others = 0;
  for (const { bytes, files, for: why, until, names = [], more = 0 } of namespacesOf(sync).map(waitOf).filter((w) => w !== undefined)) {
    all ??= { bytes: 0, files: 0, for: "day" };
    all.bytes += bytes;
    all.files += files;
    named.push(...names);
    others += more;
    if (why === "room") all.for = why;
    else if (until !== undefined) all.until = Math.max(all.until ?? 0, until);
  }
  if (all === undefined) return undefined;
  if (all.for === "room") delete all.until;
  if (named.length > 0) all.names = named.slice(0, DEFAULTS.syncProblemsMax);
  others += named.length - (all.names?.length ?? 0);
  if (others > 0) all.more = others;
  return all;
}

/** All of it or nothing: `v` with the fields of the table, when each that it names is right and it has those of `needs`. */
function exact<T>(v: unknown, checks: Checks<T>, needs: readonly (keyof T & string)[]): T | undefined {
  if (!isRecord(v)) return undefined;
  const kept = take(v, checks);
  const wrong = Object.keys(checks).some((name) => v[name] !== undefined && kept[name as keyof T] === undefined);
  return wrong || needs.some((name) => kept[name] === undefined) ? undefined : (kept as T);
}

const RESTORE_STATES: readonly RestoreState[] = ["coming", "go_on", "work_here", "everything"];
const SESSION_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const COUNT: Checks<RestoreCount> = { here: count, all: count, bytes: count };
const counted = (v: unknown) => exact(v, COUNT, ["here", "all", "bytes"]);
type Last = NonNullable<RestoreReport["last"]>;
const LAST: Checks<Last> = { sessionId: (v) => (typeof v === "string" && SESSION_ID.test(v) ? v : undefined), here: (v) => (v === true ? v : undefined) };
const RESTORE: Checks<RestoreReport> = {
  state: (v) => RESTORE_STATES.find((s) => s === v),
  projects: counted,
  sessions: counted,
  setup: counted,
  tools: counted,
  ready: counted,
  restBytes: count,
  leftMs: count,
  last: (v) => exact(v, LAST, ["sessionId"]),
  cannot: (v) => (v === true ? v : undefined),
};
const restore = (v: unknown) => exact(v, RESTORE, ["state"]);

const REPORT: Checks<Omit<Report, "waiting" | "restoredAt">> = { hardware, diskFreeBytes: whole(0, DEFAULTS.hardwareBytesMax), warnings, power: takePower, powers: takePowers, gpu: takeGpu, restore, ports, keptHere: whole(1, DEFAULTS.keepHereFoldersMax) };

/** What a device hears of the details of a server's warning: a word for the kind and a number, no name of a file and no text (files-api.md §12). */
export function kindAndCount(details: JsonObject | null): JsonObject | null {
  const word = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9_]{1,40}$/.test(v);
  const { reason, rule, count } = details ?? {};
  const out: JsonObject = {
    ...(word(reason) ? { reason } : {}),
    ...(word(rule) ? { rule } : {}),
    ...(typeof count === "number" && Number.isSafeInteger(count) && count >= 0 ? { count } : {}),
  };
  return Object.keys(out).length === 0 ? null : out;
}

/**
 * What is right in a `device.status`. A wrong field is left out and costs no other one. The hardware and the power of the
 * `last` report stay while this one names none: a device that has just started has not read them yet. A graphics card's
 * setup, the ports and `keptHere` do not: a report without them says that nobody knows them now, or that there are none.
 * A computer says once that everything is back, and it stays for `restoredShownMs`.
 */
export function takeReport(status: Record<string, unknown>, last?: Report | null, at = 0): Report {
  const report: Report = take(status, REPORT);
  const waits = waiting(status["sync"]);
  if (waits !== undefined) report.waiting = waits;
  if (last?.hardware !== undefined) report.hardware ??= last.hardware;
  // A wrong one replaces it all the same: the server says something else now.
  if (status["power"] === undefined && last?.power !== undefined) report.power = last.power;
  if (status["powers"] === undefined && last?.powers !== undefined) report.powers = last.powers;
  if (status["restore"] === undefined && last?.restoredAt !== undefined && at < last.restoredAt + DEFAULTS.restoredShownMs) report.restore = last.restore;
  if (report.restore?.state === "everything") report.restoredAt = last?.restoredAt ?? at;
  return report;
}

const SYNC_STATES: readonly SyncState[] = ["idle", "syncing", "paused", "paused_root_missing", "guard_pending", "error"];
/** One that a newer device knows and this hub does not is an error all the same. */
const errorCode = (v: unknown): ErrorCode | undefined => (typeof v === "string" ? (Object.hasOwn(ERROR_CODES, v) ? (v as ErrorCode) : "internal") : undefined);
const PROBLEM: Checks<SyncProblem> = { path: (v) => (typeof v === "string" && v !== "" && v.length <= 1024 ? v : undefined), code: errorCode, since: count, retryAt: count };
/** A path that is none is left out, and what goes over the length that a server keeps to itself. */
function projects(v: unknown): string[] | undefined {
  if (!Array.isArray(v)) return undefined;
  let left = DEFAULTS.serverProjectsMaxChars - 3; // the brackets, and a comma less than there are paths
  const right = new Set(v.map(folder).filter((p) => p !== undefined));
  return [...right].sort(cmpCodePoints).filter((p) => (left -= addressChars(JSON.stringify(p)) + 3) >= 0);
}
const NO_ROOM: Checks<NoRoom> = { spaceBytes: count, freeBytes: count };
const NAMESPACE: Checks<Omit<NamespaceSyncStatus, "namespace" | "lastError" | "waiting">> = {
  appliedSeq: count,
  pendingUploads: count,
  pendingDownloads: count,
  state: (v) => SYNC_STATES.find((s) => s === v),
  oldestPendingAt: count,
  lastSyncAt: count,
  pausedUntil: count,
  pausedReason: (v) => (v === "user" || v === "space_too_large" ? v : undefined),
  problems: (v) => {
    const right = (Array.isArray(v) ? v : []).filter(isRecord).map((p) => take(p, PROBLEM)).filter((p): p is SyncProblem => p.path !== undefined && p.code !== undefined && p.since !== undefined);
    return right.length > 0 ? right.slice(0, DEFAULTS.syncProblemsMax) : undefined;
  },
  problemCount: whole(1, Number.MAX_SAFE_INTEGER),
  projects,
};

/**
 * How the files stand in a `device.status` (config.md §3). `position` is the hub's own of a namespace, now. A wrong field is
 * left out; a namespace with a wrong count or position has no state either, so nobody takes it for level. Only a server has
 * a list of projects.
 */
export function takeSync(sync: unknown, position: (ns: string) => { head_seq: number; changes: number } | null, at: number, kind: Device["kind"]): SyncReport {
  const namespaces: NsReport[] = [];
  for (const n of namespacesOf(sync)) {
    const ns = n["namespace"];
    if (typeof ns !== "string" || !NS_ID.test(ns) || namespaces.some((x) => x.ns === ns)) continue;
    const { appliedSeq, pendingUploads, pendingDownloads, state, oldestPendingAt, problems, problemCount, pausedUntil, pausedReason, lastSyncAt, projects: list } = take(n, NAMESPACE);
    const hub = position(ns);
    const whole = appliedSeq !== undefined && pendingUploads !== undefined && pendingDownloads !== undefined;
    const error = isRecord(n["lastError"]) ? errorCode(n["lastError"]["code"]) : undefined;
    const room = pausedReason === "space_too_large" && isRecord(n["lastError"]) && isRecord(n["lastError"]["details"]) ? take(n["lastError"]["details"], NO_ROOM) : {};
    const why = pausedReason ?? (pausedUntil !== undefined ? "user" : undefined);
    namespaces.push({
      ns,
      applied: appliedSeq ?? hub?.head_seq ?? 0,
      changes: hub?.changes ?? 0,
      up: pendingUploads ?? 0,
      down: pendingDownloads ?? 0,
      ...(whole && state !== undefined && { state }),
      ...(error !== undefined && { errorCode: error }),
      ...(oldestPendingAt !== undefined && { oldestUpAt: oldestPendingAt }),
      ...(lastSyncAt !== undefined && { lastSyncAt }),
      ...(pausedUntil !== undefined && { pausedUntil }),
      ...(why !== undefined && { pausedReason: why }),
      ...(waitOf(n) !== undefined && { waits: true as const }),
      ...(problems !== undefined && { problems }),
      ...((problems ?? problemCount) !== undefined && { problemCount: Math.max(problemCount ?? 0, problems?.length ?? 0) }),
      ...(kind === "machine" && list !== undefined && { projects: list }),
      ...(kind === "machine" && room.spaceBytes !== undefined && room.freeBytes !== undefined && { noRoom: { spaceBytes: room.spaceBytes, freeBytes: room.freeBytes } }),
    });
  }
  return { at, namespaces };
}

/** For the attachment of its connection. */
export const withoutNames = ({ problems: _problems, projects: _projects, ...n }: NsReport): NsReport => n;

/** The namespaces of which a server's report says another list than the one before, or says it for the first time. */
export function otherLists(before: SyncReport | undefined, now: SyncReport): string[] {
  const [was, is] = [before, now].map((r) => new Map(r?.namespaces.map((n) => [n.ns, canonicalJson(n.projects ?? null)]))) as [Map<string, string>, Map<string, string>];
  return [...new Set([...was.keys(), ...is.keys()])].filter((ns) => was.get(ns) !== is.get(ns));
}

/**
 * Whether a report has news that is stored at once (stream.md §7.6, D-683), only other counts, or nothing. A device at work
 * goes from `idle` to `syncing` and back every few seconds, so that is a count too; when it was last level moves always.
 */
export function newsIn(before: { report?: Report; sync?: SyncReport }, now: { report?: Report; sync?: SyncReport }): "news" | "counts" | "none" {
  const fixed = ({ report, sync }: typeof now) => {
    const { diskFreeBytes: _free, waiting: waits, restore: back, ...rest } = report ?? {};
    const namespaces = sync?.namespaces.map(({ applied: _a, changes: _c, up: _u, down: _d, oldestUpAt: _o, lastSyncAt: _l, state, noRoom, ...n }) => ({ ...n, noRoom: noRoom !== undefined, state: state === "syncing" ? "idle" : state }));
    return canonicalJson({ ...rest, waits: waits?.for, restore: back && { state: back.state, last: back.last, cannot: back.cannot }, namespaces });
  };
  if (fixed(before) !== fixed(now)) return "news";
  const counts = ({ sync }: typeof now) => canonicalJson(sync?.namespaces.map(({ changes: _c, lastSyncAt: _l, ...n }) => n));
  // The caller keeps the report that it shows until another one is news for a page.
  return before.report !== now.report || counts(before) !== counts(now) ? "counts" : "none";
}

/** What pages and other devices see of a report on its device: only what is named here. */
export function showReport(report: Report | null | undefined): Pick<Device, "hardware" | "diskFreeBytes" | "gpu" | "keptHere"> {
  const { hardware, diskFreeBytes, gpu, keptHere } = report ?? {};
  return { ...(hardware !== undefined && { hardware }), ...(diskFreeBytes !== undefined && { diskFreeBytes }), ...(gpu !== undefined && { gpu }), ...(keptHere !== undefined && { keptHere }) };
}

/**
 * Whether `next` is no news for a page: then the caller keeps `shown`. Free disk that moved a little is none, unless the
 * disk is full or was. It is held against the value that is shown, so a disk that fills slowly is told in the end.
 */
export function sameReport(shown: Report | null | undefined, next: Report): boolean {
  const { diskFreeBytes: was, ...before } = shown ?? {};
  const { diskFreeBytes: is, ...now } = next;
  if (canonicalJson(before) !== canonicalJson(now)) return false;
  if (!was || !is) return was === is; // not known, or full
  return Math.abs(is - was) < Math.max(DEFAULTS.diskFreeChangeBytes, (was * DEFAULTS.diskFreeChangePercent) / 100);
}

const AUTH_KINDS: readonly AuthKind[] = ["subscription", "api_key", "cloud_provider", "other", "none"];
const time = (v: unknown) => whole(0, Number.MAX_SAFE_INTEGER)(v) ?? null;
/** Semver in common.json. */
const SEMVER = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/;
const version = (v: unknown) => {
  const said = text(v);
  return said !== undefined && SEMVER.test(said) ? said : null;
};

/** An id of a mode or of a way to sign in: it goes back to the device as it came. */
const id = (v: unknown) => (typeof v === "string" && v.length <= 64 && text(v) === v ? v : undefined);
const WAY: Checks<AgentSignInMethod> = { id, name: text, where: (v) => (v === "here" || v === "terminal" ? v : undefined) };
const MODE: Checks<AgentModeName> = { id, name: text };
/** The right entries of a list, each id once. */
function named<T extends { id: string }>(v: unknown, checks: Checks<T>): T[] | undefined {
  if (!Array.isArray(v)) return undefined;
  const right = v.filter(isRecord).map((x) => take(x, checks)).filter((x): x is T => Object.keys(x).length === Object.keys(checks).length);
  return right.filter((x, i) => right.findIndex((y) => y.id === x.id) === i).slice(0, DEFAULTS.deviceAgentModesMax);
}

const AGENT_STATES: readonly AgentState[] = ["installing", "ready", "sign_in", "failed", "unsupported"];
/** What a device with the capability `agents` says besides (agents.md §3.12); nothing for any other. */
function setUp(a: Record<string, unknown>): Partial<AgentAuthStatus> {
  if (typeof a["state"] !== "string") return {};
  const state = AGENT_STATES.find((s) => s === a["state"]) ?? "failed";
  const wrong = state === "failed" || state === "unsupported" || typeof a["problem"] === "string";
  const modes = named(a["modes"], MODE);
  const phone = Array.isArray(a["phoneModes"]) ? a["phoneModes"] : undefined;
  const signIn = named(a["signIn"], WAY);
  const name = text(a["name"]);
  return {
    state,
    ...(state !== "ready" && { ok: false }), // an agent that cannot start is not "ok" for a page that reads only that
    ...(wrong && { problem: AGENT_PROBLEMS.find((p) => p === a["problem"]) ?? "other" }),
    ...(modes !== undefined && { modes }),
    ...(modes !== undefined && phone !== undefined && { phoneModes: [...new Set(phone)].filter((m): m is string => modes.some((mode) => mode.id === m)) }),
    ...(signIn !== undefined && signIn.length > 0 && { signIn }),
    ...(a["signingIn"] === true && { signingIn: true }),
    ...(name !== undefined && { name }),
  };
}

/** The agents of a `hello` or a `device.status`, each with every field of AgentAuthStatus that the device knows, and no other. */
export function takeAgents(said: unknown): AgentAuthStatus[] {
  const agents = (Array.isArray(said) ? said : []).filter(isRecord).filter((a) => typeof a["agent"] === "string" && /^[a-z][a-z0-9]{1,31}$/.test(a["agent"]));
  return agents.slice(0, DEFAULTS.deviceAgentsMax).map((a) => ({
    agent: a["agent"] as string,
    kind: AUTH_KINDS.find((kind) => kind === a["kind"]) ?? "other",
    method: text(a["method"]) ?? null,
    ok: a["ok"] === true,
    cliVersion: version(a["cliVersion"]),
    adapterVersion: version(a["adapterVersion"]),
    credentialSetAt: time(a["credentialSetAt"]),
    loginExpiresAt: time(a["loginExpiresAt"]),
    warnings: WARNING_CODES.filter((code) => Array.isArray(a["warnings"]) && a["warnings"].includes(code)), // a page has no words for another one
    checkedAt: time(a["checkedAt"]) ?? 0,
    ...setUp(a),
  }));
}

/** Whether the agents are no news for a page. The time of a check is none: every report has another one. */
export function sameAgents(shown: AgentAuthStatus[], next: AgentAuthStatus[]): boolean {
  const said = (agents: AgentAuthStatus[]) => canonicalJson(agents.map((a) => ({ ...a, checkedAt: 0 })));
  return said(shown) === said(next);
}
