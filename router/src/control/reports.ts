// What a device says of itself, as the hub keeps and shows it (files-api.md §12, D-611): its report in `device.status`,
// and its agents in `hello` and `device.status`. Nothing here stores anything: the caller keeps both on the device's record.
import {
  AGENT_PROBLEMS,
  DEFAULTS,
  WARNING_CODES,
  type AgentAuthStatus,
  type AgentModeName,
  type AgentSignInMethod,
  type AgentState,
  type AuthKind,
  type Bytes,
  type Device,
  type GpuReport,
  type GpuState,
  type Hardware,
  type HardwareGpu,
  type JsonObject,
  type ListeningPort,
  type PowerAdopted,
  type PowerReport,
  type RestoreCount,
  type RestoreReport,
  type RestoreState,
  type SyncWaiting,
  type Warning,
  type WarningCode,
} from "../../../contracts/ts/src/index.ts";
import { validatePath } from "../../../contracts/ts/src/files-service.ts";
import { canonicalJson, isRecord, utf8Bytes } from "../lib/json.ts";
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
const WAITING: Checks<SyncWaiting> = { bytes: count, files: count, for: (v) => (v === "room" || v === "day" ? v : undefined), until: count };
/** Room stands before the day: a new day ends only the second (files-api.md §14.1). */
function waiting(sync: unknown): SyncWaiting | undefined {
  const list = isRecord(sync) && Array.isArray(sync["namespaces"]) ? sync["namespaces"].filter(isRecord).map((n) => n["waiting"]) : [];
  let all: SyncWaiting | undefined;
  for (const { bytes, files, for: why, until } of list.filter(isRecord).map((w) => take(w, WAITING))) {
    if (bytes === undefined || files === undefined || why === undefined || files === 0) continue;
    all ??= { bytes: 0, files: 0, for: "day" };
    all.bytes += bytes;
    all.files += files;
    if (why === "room") all.for = why;
    else if (until !== undefined) all.until = Math.max(all.until ?? 0, until);
  }
  if (all?.for === "room") delete all.until;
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
  restBytes: count,
  leftMs: count,
  last: (v) => exact(v, LAST, ["sessionId"]),
  cannot: (v) => (v === true ? v : undefined),
};
const restore = (v: unknown) => exact(v, RESTORE, ["state"]);

/** Whether a `device.status` says something else of its server's ports than the last one. */
export const portsMoved = (status: unknown, last: Report | null | undefined): boolean =>
  isRecord(status) && canonicalJson(ports(status["ports"]) ?? null) !== canonicalJson(last?.ports ?? null);

const REPORT: Checks<Omit<Report, "waiting" | "restoredAt">> = { hardware, diskFreeBytes: whole(0, DEFAULTS.hardwareBytesMax), warnings, power: takePower, powers: takePowers, gpu: takeGpu, restore, ports };

/**
 * What is right in a `device.status`. A wrong field is left out and costs no other one. The hardware and the power of the
 * `last` report stay while this one names none: a device that has just started has not read them yet. A graphics card's
 * setup and the ports do not: a report without them says that nobody knows them now. A computer says once that everything
 * is back, and it stays for `restoredShownMs`.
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

/** What pages and other devices see of a report on its device: only what is named here. */
export function showReport(report: Report | null | undefined): Pick<Device, "hardware" | "diskFreeBytes" | "gpu"> {
  const { hardware, diskFreeBytes, gpu } = report ?? {};
  return { ...(hardware !== undefined && { hardware }), ...(diskFreeBytes !== undefined && { diskFreeBytes }), ...(gpu !== undefined && { gpu }) };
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
