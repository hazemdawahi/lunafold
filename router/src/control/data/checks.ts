// What a device or the page sent about big files, field by field (data-moves.md §3, §8). Another device acts on a record and
// makes names of files from it, so a change is held here against the same rules as there: Go contract.DataSet.Check and
// CheckPath (data.md §3, §4.1). An error names no path.
import {
  DEFAULTS,
  type ConflictOf,
  type DataBringRequest,
  type DataChange,
  type DataEntryRef,
  type DataForgetRequest,
  type DataHeldVersion,
  type DataHold,
  type DataKind,
  type DataMoved,
  type DataMoveState,
  type DataReport,
  type ErrorCode,
} from "../../../../contracts/ts/src/index.ts";
import { AGENT_PROFILES } from "../../../../contracts/ts/src/agent-profiles.ts";
import { FilesError, isNeverSyncedIn, isProtectedIn } from "../../../../contracts/ts/src/files-service.ts";
import { isRecord, utf8Bytes } from "../../lib/json.ts";
import { cmpCodePoints } from "../files/tree.ts";
import { invalid } from "../http.ts";

const SHA256 = /^[0-9a-f]{64}$/;
const ID = /^[a-z]{3}_[0-7][0-9a-hjkmnp-tv-z]{25}$/;

const isWhole = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) >= 0;

// -- paths ----------------------------------------------------------------------------------------

/** Go contract.WideKey: joins at least the names that some disk takes for one. */
const wideKey = (path: string): string =>
  path
    .replace(/[\u200c-\u200f\u202a-\u202e\u206a-\u206f\ufeff]/g, "")
    .replace(/[\uf000\uf02a][^/]*/g, "")
    .replace(/[\uf001-\uf01f]/g, (c) => String.fromCharCode(c.charCodeAt(0) - 0xf000))
    .replace(/[\uf020-\uf029]/g, (c) => '"*:<>?\\| .'[c.charCodeAt(0) - 0xf020]!)
    .replaceAll("ı", "i")
    .normalize("NFD")
    .toLowerCase()
    .toUpperCase()
    .toLowerCase()
    .normalize("NFD");

const below = (key: string, dir: string): boolean => `/${key}`.includes(`/${dir}/`);

/** The names that git and Git LFS give in their stores. A big file has no other name there. */
const STORES = [
  { dir: ".git/objects", form: /^pack\/pack-([0-9a-f]{40}|[0-9a-f]{64})\.[a-z]+$/ },
  { dir: ".git/lfs/objects", form: /^[0-9a-f]{2}\/[0-9a-f]{2}\/[0-9a-f]{64}$/ },
];

/** Whether a path has a name of its form in the store of the first `.git` folder on it. */
function stored(path: string, { dir, form }: (typeof STORES)[number]): boolean {
  const names = path.split("/");
  const at = names.findIndex((n) => wideKey(n) === ".git");
  const end = at + dir.split("/").length;
  return at >= 0 && wideKey(names.slice(at, end).join("/")) === dir && form.test(names.slice(end).join("/"));
}

/** The files that steer git, the sync or an agent: of every agent, also of one that is not shown yet. */
const STEERS = new RegExp(
  `(^|/)(\\.git|\\.lunafold|${AGENT_PROFILES.flatMap((p) => [...p.projectFiles.forceInclude, ...p.projectFiles.protect])
    .map((rule) =>
      rule
        .replace(/\/(\*\*)?$/, "")
        .toLowerCase()
        .split("/")
        .map((s) => (s === "**" ? "(?:[^/]+/)*" : `${s.replace(/[.+^${}()|[\]\\?]/g, "\\$&").replaceAll("*", "[^/]*")}/`))
        .join("")
        .replace(/\/$/, ""),
    )
    .join("|")})(/|$)|(^|/)\\.(gitignore|gitattributes|lunafoldignore)$`,
);

/** Refuses a path that no data set may have. */
function checkPath(path: string, kind: DataKind): void {
  const refuse = (code: ErrorCode): never => {
    throw new FilesError(code, "a data set cannot have this path");
  };
  if (!isPath(path)) refuse("invalid_path");
  const store = `${wideKey(path)}/`;
  const file = kind === "file" ? path : `${path}/${store.endsWith("/.git/lfs/objects/") || store === ".git/lfs/objects/" ? `00/00/${"0".repeat(64)}` : "x"}`;
  const key = wideKey(file);
  if (isNeverSyncedIn(key, true)) refuse("never_synced_path");
  if (STORES.some((s) => below(store, s.dir) && stored(file, s))) return;
  if (STEERS.test(key) || isProtectedIn(key, true)) refuse("protected_path");
}

/** A path as a disk has it. It need not be NFC: a data set keeps its name (data.md §3). */
function isPath(v: unknown): v is string {
  if (typeof v !== "string" || v === "" || !v.isWellFormed() || utf8Bytes(v) > DEFAULTS.pathMaxBytes || /[\u0000-\u001f\u007f\\]/.test(v)) return false;
  return v.split("/").every((s) => s !== "" && s !== "." && s !== ".." && utf8Bytes(s) <= DEFAULTS.segmentMaxBytes);
}

// -- bodies ---------------------------------------------------------------------------------------

type Fields = Record<string, unknown>;

function fields(v: unknown, name: string): Fields {
  if (!isRecord(v)) throw invalid(name, "object");
  return v;
}
function list(v: unknown, name: string, max = Infinity): unknown[] {
  if (!Array.isArray(v) || v.length > max) throw invalid(name, "list");
  return v;
}
function id(v: unknown, name: string): string {
  if (typeof v !== "string" || !ID.test(v)) throw invalid(name, "id");
  return v;
}
function whole(v: unknown, name: string, min = 0): number {
  if (!isWhole(v) || v < min) throw invalid(name, "number");
  return v;
}
function yesNo(v: unknown, name: string): boolean {
  if (typeof v !== "boolean") throw invalid(name, "boolean");
  return v;
}

/** The changes of a `data.say`, each still unchecked: one that is wrong stops no other. */
export function takeSay(body: unknown): unknown[] {
  const changes = list(fields(body, "body")["changes"], "changes", DEFAULTS.dataSayMax);
  if (changes.length === 0) throw invalid("changes", "empty");
  return changes;
}

export function takeChange(v: unknown): DataChange {
  const c = fields(v, "change");
  const { op, kind, manifestId, from, conflictOf } = c;
  if (kind !== "file" && kind !== "pack") throw invalid("kind", "value");
  const path = c["path"];
  if (typeof path !== "string") throw invalid("path", "type");
  const base = { spaceId: id(c["spaceId"], "spaceId"), path, kind, base: whole(c["base"], "base") } as const;
  if (op === "delete" || op === "drop") return { ...base, op };
  if (op !== "put" && op !== "move") throw invalid("op", "value");
  if (typeof manifestId !== "string" || !SHA256.test(manifestId)) throw invalid("manifestId", "format");
  const version = { manifestId, size: whole(c["size"], "size"), files: whole(c["files"], "files", 1) };
  if (kind === "file" && version.files !== 1) throw invalid("files", "one file");
  checkPath(path, kind);
  const made = c["changedAt"] !== undefined && { changedAt: whole(c["changedAt"], "changedAt") };
  if (op === "move") {
    if (typeof from !== "string" || from === path) throw invalid("from", "path");
    return { ...base, ...version, ...made, op, from };
  }
  return {
    ...{ ...base, ...version, ...made, op, ...(conflictOf !== undefined && { conflictOf: takeConflict(conflictOf) }) },
    ...(c["entry"] !== undefined && { entry: takeEntry(c["entry"]) }),
    ...(c["ageMs"] !== undefined && { ageMs: whole(c["ageMs"], "ageMs") }),
  };
}

function takeEntry(v: unknown): DataEntryRef {
  const { version, same } = fields(v, "entry");
  if (same !== undefined && same !== true) throw invalid("same", "value");
  return { version: whole(version, "version", 1), ...(same && { same }) };
}

function takeConflict(v: unknown): ConflictOf {
  const { path, deviceName, at } = fields(v, "conflictOf");
  if (!isPath(path) || typeof deviceName !== "string" || utf8Bytes(deviceName) > DEFAULTS.segmentMaxBytes || !isWhole(at)) throw invalid("conflictOf", "form");
  return { path, deviceName, at };
}

export function takeHold(body: unknown): DataHold {
  const b = fields(body, "body");
  const { digest, after, last } = b;
  if (typeof digest !== "string" || !SHA256.test(digest)) throw invalid("digest", "format");
  const hold: DataHold = { spaceId: id(b["spaceId"], "spaceId"), count: whole(b["count"], "count"), digest };
  if (b["held"] === undefined) {
    if (after !== undefined || last !== undefined) throw invalid("held", "required");
    return hold;
  }
  if (after !== undefined && !isPath(after)) throw invalid("after", "path");
  if (last !== undefined && last !== true) throw invalid("last", "value");
  let before = after ?? "";
  const held = list(b["held"], "held", DEFAULTS.dataSayMax).map((h): DataHeldVersion => {
    const { path, version, manifestId } = fields(h, "held");
    if (!isPath(path) || cmpCodePoints(path, before) <= 0) throw invalid("held", "order");
    before = path;
    if (typeof manifestId !== "string" || !SHA256.test(manifestId)) throw invalid("manifestId", "format");
    return { path, version: whole(version, "version", 1), manifestId };
  });
  if (held.length === 0 && last !== true) throw invalid("held", "empty");
  return { ...hold, held, ...(after !== undefined && { after }), ...(last && { last }) };
}

export function takeReport(body: unknown): DataReport {
  const b = fields(body, "body");
  return {
    disks: list(b["disks"], "disks").map((v) => {
      const d = fields(v, "disks");
      const n = (name: string) => whole(d[name], name);
      return { spaceIds: list(d["spaceIds"], "spaceIds").map((s) => id(s, "spaceIds")), free: n("free"), total: n("total"), reserve: n("reserve"), promised: n("promised"), trash: n("trash"), yields: n("yields") };
    }),
    reach: list(b["reach"], "reach").map((v) => {
      const r = fields(v, "reach");
      return { deviceId: id(r["deviceId"], "deviceId"), ownNetwork: yesNo(r["ownNetwork"], "ownNetwork") };
    }),
    busy: list(b["busy"], "busy").map((v) => {
      const p = fields(v, "busy");
      if (p["root"] !== "" && !isPath(p["root"])) throw invalid("root", "path");
      return { spaceId: id(p["spaceId"], "spaceId"), root: p["root"] };
    }),
    costly: yesNo(b["costly"], "costly"),
    ...(b["paused"] !== undefined && { paused: list(b["paused"], "paused").map((s) => id(s, "paused")) }),
    transfers: list(b["transfers"], "transfers").map((t) => id(t, "transfers")),
    ...(b["noReach"] !== undefined && yesNo(b["noReach"], "noReach") && { noReach: true as const }),
  };
}

const STATES: readonly DataMoveState[] = ["moving", "whole", "placed", "failed", "later"];

export function takeMoved(body: unknown): DataMoved {
  const b = fields(body, "body");
  const { code } = b;
  const state = STATES.find((s) => s === b["state"]);
  const moved = { transferId: id(b["transferId"], "transferId"), pieces: whole(b["pieces"], "pieces"), bytes: whole(b["bytes"], "bytes"), left: whole(b["left"], "left") };
  if (state === undefined) throw invalid("state", "value");
  if (state !== "failed" && state !== "later") return { ...moved, state };
  if (typeof code !== "string" || !/^[a-z_]{1,64}$/.test(code)) throw invalid("code", "format");
  return { ...moved, state, code: code as ErrorCode };
}

export function takeForget(body: unknown): DataForgetRequest {
  const { spaceId, path } = fields(body, "body");
  if (!isPath(path)) throw invalid("path", "path");
  return { spaceId: id(spaceId, "spaceId"), path };
}

export function takeBring(body: unknown): DataBringRequest {
  const { spaceId, path, deviceId } = fields(body, "body");
  if (!isPath(path)) throw invalid("path", "path");
  return { spaceId: id(spaceId, "spaceId"), path, deviceId: id(deviceId, "deviceId") };
}
