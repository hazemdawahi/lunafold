// Helpers for the files chaos scenarios (docs/chaos/chaos-files.md): the three sides of one stack (laptop folder, the
// folder of the side beside it, router index), file writes with hashes, content ids as state.md §2.3 defines them, the router
// state a scenario checks (entries, history, conflicts, guards, warnings), web-page commits through the files API,
// and process faults on the laptop daemon and the other side.
import { createCipheriv, createHash } from "node:crypto";
import { closeSync, existsSync, lstatSync, mkdirSync, openSync, readdirSync, readFileSync, readSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { runOnce, type Laptop, type Runner } from "../../src/instances.ts";
import { idempotencyKey, type JsonResponse } from "../../src/http.ts";
import type { Entry, Phone } from "../../src/phone.ts";
import { isAwake, sessionsOn } from "../../src/position.ts";
import type { ManagedProcess } from "../../src/proc.ts";
import type { LocalProviderServer } from "../../src/provider-server.ts";
import { localTree, sha256, treeString } from "../../src/scenario.ts";
import { MACHINE_NAME, type Stack } from "../../src/stack.ts";
import { waitFor } from "../../src/wait.ts";

export const SYNC_MS = 90_000;

/** What the second computer calls itself (`sides`), and the third one (`third`). */
const OTHER_NAME = "e2e-laptop-2";
const THIRD_NAME = "e2e-laptop-3";

/** A side beside the laptop. */
export interface Side {
  on: "server" | "computer";
  /** Its device's name, as conflict copies and branches say it. */
  name: string;
  deviceId: string;
  /** Its linked folder. */
  root: string;
  /** Its program, which must run: a fault stops, continues or kills it. */
  process(): ManagedProcess;
  /** Its program was killed: starts it again and returns once it is connected. */
  launch(): Promise<void>;
  /** Starts it if it does not run, and returns once it is connected. */
  online(timeoutMs?: number): Promise<void>;
}

export interface World {
  s: Stack;
  phone: Phone;
  laptop: Laptop;
  runner: Runner;
  provider: LocalProviderServer;
  ns: string;
  laptopRoot: string;
  machineRoot: string;
  laptopId: string;
  machineId: string;
  /**
   * The side beside the laptop that has the whole folder: the server with sessions of our own, else a second computer,
   * since a server without them has only what is used there (docs/integration/harness.md). A stack without a second
   * computer (`sides` adds it) has the server here.
   */
  other: Side;
  /** The server, in both positions. */
  server: Side;
}

export function world(s: Stack): World {
  const { laptop, runner, provider } = s;
  if (laptop === null || runner === null || provider === null) throw new Error("the stack has no devices");
  const second = s.moreLaptops.find((l) => l.o.deviceName !== THIRD_NAME);
  const w: Omit<World, "other" | "server"> = {
    s,
    phone: s.phone,
    laptop,
    runner,
    provider,
    ns: s.spaceNs,
    laptopRoot: laptop.spacePath,
    machineRoot: runner.spaceRoot(s.space.davName),
    laptopId: s.boot.laptop.device.deviceId,
    machineId: s.machine.device.deviceId,
  };
  const server: Side = {
    on: "server",
    name: MACHINE_NAME,
    deviceId: w.machineId,
    root: w.machineRoot,
    process: () => {
      const p = provider.current;
      if (p === null || !p.running) throw new Error("the runner is not running");
      return p;
    },
    launch: async () => {
      await waitFor(
        "the router sees the machine stopped",
        async (seen) => {
          const m = await w.phone.machine();
          seen.value = m.state;
          return m.state === "stopped" || m.state === "failed" ? true : undefined;
        },
        { timeoutMs: 90_000, intervalMs: 250 },
      );
      await server.online();
    },
    online: (timeoutMs) => machineOnline(w, timeoutMs),
  };
  return { ...w, server, other: second === undefined ? server : computer(second) };
}

function computer(l: Laptop): Side {
  return {
    on: "computer",
    name: l.o.deviceName,
    deviceId: l.o.boot.laptop.device.deviceId,
    root: l.spacePath,
    process: () => daemonOf(l),
    launch: async () => {
      await l.daemon?.closeLog();
      await l.start();
    },
    online: async (timeoutMs) => {
      if (l.daemon?.running !== true) l.launch();
      await l.waitConnected(timeoutMs);
    },
  };
}

/** The world of a stack once its other side is there and connected. */
export async function sides(s: Stack): Promise<World> {
  if (!sessionsOn && s.moreLaptops.length === 0) await s.addLaptop(OTHER_NAME, { routerUrl: s.router.url }); // past a proxy of the laptop
  const w = world(s);
  await w.other.online();
  return w;
}

/**
 * One more computer of the owner, which writes while the two sides cannot sync. Only a machine of the signed list changes a
 * file: no page, no phone and no file app (contracts/trust.md §3.6).
 */
export async function third(s: Stack): Promise<Side> {
  const l = s.moreLaptops.find((x) => x.o.deviceName === THIRD_NAME) ?? (await s.addLaptop(THIRD_NAME, { routerUrl: s.router.url }));
  return computer(l);
}

/** `side` saves `data` under `path`, or deletes it (null), on top of the version that the hub has; returns once the hub has it. */
export async function saves(w: AtHub, side: Side, path: string, data: string | Buffer | null): Promise<void> {
  await holdsWhatTheHubHas(w, side, path);
  if (data === null) removeAt(side.root, path);
  else writeAt(side.root, path, data);
  const id = data === null ? undefined : contentIdOfChunks(chunksOfBytes(Buffer.from(data)));
  await waitFor(`${path} of ${side.name} is at the hub`, async (seen) => ((seen.value = (await entryAt(w, path))?.contentId ?? undefined) === id ? true : undefined), { timeoutMs: SYNC_MS });
}

/** Whoever goes on from the hub's version has it first. */
export async function holdsWhatTheHubHas(w: AtHub, side: Side, path: string): Promise<void> {
  const id = (await entryAt(w, path))?.contentId;
  await waitFor(`${side.name} has the hub's ${path}`, () => {
    const here = readAt(side.root, path);
    return id === undefined || (here !== null && contentIdOfChunks(chunksOfBytes(here)) === id) ? true : undefined;
  }, { timeoutMs: SYNC_MS });
}

/** What the hub alone is asked about. */
export type AtHub = Pick<World, "phone" | "ns">;

/**
 * The owner types `command` for the server (`lunafold run`, contracts/jobs.md §14) in `folder` of the laptop's linked
 * folder; returns what it said once the command began there.
 */
export async function runOnServer(w: Pick<World, "laptop" | "laptopRoot">, folder: string, command: string, timeoutMs = 120_000): Promise<string> {
  const r = await runOnce(w.laptop.o.binaries.lunafold, ["run", MACHINE_NAME, "--", command], w.laptop.env(), "", local(w.laptopRoot, folder), timeoutMs);
  if (r.code !== 0) throw new Error(`lunafold run ended with ${r.code}: ${r.stdout}${r.stderr}`);
  return r.stdout;
}

// ---- Local files ----

export function local(root: string, rel: string): string {
  return join(root, ...rel.split("/"));
}

/** Writes `rel` below `root` (parents created) and returns the sha256 of the bytes. */
export function writeAt(root: string, rel: string, data: string | Buffer): string {
  const p = local(root, rel);
  mkdirSync(dirname(p), { recursive: true });
  writeFileSync(p, data);
  return sha256(data);
}

export function removeAt(root: string, rel: string): void {
  rmSync(local(root, rel), { recursive: true, force: true });
}

export function readAt(root: string, rel: string): Buffer | null {
  const p = local(root, rel);
  return existsSync(p) ? readFileSync(p) : null;
}

/**
 * Deterministic pseudo-random bytes (binary content that is not valid UTF-8 text): the AES-256-CTR keystream under the
 * key sha256(seed). Fast on purpose: a step that holds the event loop past the router's 15 s keep-alive idle close
 * sends its next request on a connection the router closed (files-world.test.ts).
 */
export function bytesOf(seed: string, size: number): Buffer {
  const keystream = createCipheriv("aes-256-ctr", createHash("sha256").update(seed).digest(), Buffer.alloc(16));
  const zeros = Buffer.alloc(Math.min(size, 4 * 1024 * 1024));
  const out = Buffer.allocUnsafe(size);
  for (let off = 0; off < size; off += zeros.length) keystream.update(zeros.subarray(0, Math.min(zeros.length, size - off))).copy(out, off);
  return out;
}

// ---- Content ids (state.md §2.3: one chunk up to singleChunkMaxBytes, else fixed workerChunkBytes chunks) ----

export interface Chunk {
  sha256: string;
  size: number;
}

export function chunkSize(size: number): number {
  return size <= DEFAULTS.singleChunkMaxBytes ? Math.max(size, 1) : DEFAULTS.workerChunkBytes;
}

export function chunksOfBytes(b: Buffer): Chunk[] {
  const out: Chunk[] = [];
  const n = chunkSize(b.length);
  for (let off = 0; off < b.length; off += n) {
    const part = b.subarray(off, Math.min(off + n, b.length));
    out.push({ sha256: sha256(part), size: part.length });
  }
  return out;
}

export function contentIdOfChunks(chunks: Chunk[]): string {
  return sha256(`lf1\n${chunks.map((c) => `${c.sha256} ${c.size}\n`).join("")}`);
}

/** Chunk hashes of a local file, read chunk by chunk (big files never sit in memory whole). */
export function chunksOfFile(path: string): Chunk[] {
  const size = lstatSync(path).size;
  const n = chunkSize(size);
  const out: Chunk[] = [];
  const fd = openSync(path, "r");
  try {
    const buf = Buffer.alloc(Math.min(n, Math.max(size, 1)));
    for (let off = 0; off < size; off += n) {
      const want = Math.min(n, size - off);
      const h = createHash("sha256");
      let got = 0;
      while (got < want) {
        const r = readSync(fd, buf, 0, Math.min(buf.length, want - got), off + got);
        if (r === 0) throw new Error(`${path} shrank while it was read`);
        h.update(buf.subarray(0, r));
        got += r;
      }
      out.push({ sha256: h.digest("hex"), size: want });
    }
  } finally {
    closeSync(fd);
  }
  return out;
}

/** sha256 of a whole file, streamed. */
export function sha256OfFile(path: string): string {
  const h = createHash("sha256");
  const fd = openSync(path, "r");
  try {
    const buf = Buffer.alloc(4 * 1024 * 1024);
    for (let off = 0; ; ) {
      const r = readSync(fd, buf, 0, buf.length, off);
      if (r === 0) break;
      h.update(buf.subarray(0, r));
      off += r;
    }
  } finally {
    closeSync(fd);
  }
  return h.digest("hex");
}

/** path → contentId of every regular file below root (ignored names skipped as in scenario.ts), hashed once per stat. */
export class IdTree {
  private readonly cache = new Map<string, { key: string; id: string }>();

  ids(root: string): Map<string, string> {
    const out = new Map<string, string>();
    if (!existsSync(root)) return out;
    const walk = (dir: string): void => {
      for (const name of readdirSync(dir).sort()) {
        if (/^\.DS_Store$|^\._|^\.lunafold-tmp-|~$|\.sw[po]$/.test(name)) continue;
        const full = join(dir, name);
        let st;
        try {
          st = lstatSync(full);
        } catch {
          continue; // removed meanwhile
        }
        if (st.isDirectory()) walk(full);
        else if (st.isFile()) {
          const rel = relative(root, full).split("\\").join("/");
          const key = `${st.ino}:${st.size}:${st.mtimeMs}`;
          const hit = this.cache.get(full);
          if (hit !== undefined && hit.key === key) {
            out.set(rel, hit.id);
            continue;
          }
          try {
            const id = contentIdOfChunks(chunksOfFile(full));
            this.cache.set(full, { key, id });
            out.set(rel, id);
          } catch {
            // changed while read: the next poll looks again
          }
        }
      }
    };
    walk(root);
    return out;
  }
}

export function sameMap(a: Map<string, string>, b: Map<string, string>): boolean {
  return a.size === b.size && [...a].every(([k, v]) => b.get(k) === v);
}

export function short(t: Map<string, string>): string {
  return treeString(t);
}

// ---- The router as the phone sees it ----

/** path → contentId of every live file in the router (the phone's listing). */
export async function routerIds(w: AtHub, prefix = ""): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  for (const [p, e] of await w.phone.tree(w.ns)) if (prefix === "" || p === prefix || p.startsWith(`${prefix}/`)) out.set(p, e.contentId ?? "");
  return out;
}

/**
 * Waits until the laptop, the other side and the router hold the same files (by content id, so big trees are not
 * downloaded on every poll) and `ok` accepts them; returns the router's map.
 */
export async function converged(w: World, what: string, ok: (t: Map<string, string>) => boolean = () => true, timeoutMs = SYNC_MS, prefix = ""): Promise<Map<string, string>> {
  const lt = new IdTree();
  const ot = new IdTree();
  const under = (t: Map<string, string>): Map<string, string> => (prefix === "" ? t : new Map([...t].filter(([p]) => p === prefix || p.startsWith(`${prefix}/`))));
  return waitFor(
    `${what}: the same files on the laptop, the other side (${w.other.on}) and the router`,
    async (seen) => {
      const r = await routerIds(w, prefix);
      const l = under(lt.ids(w.laptopRoot));
      const o = under(ot.ids(w.other.root));
      seen.value = { router: short(r), laptop: short(l), other: short(o) };
      return sameMap(r, l) && sameMap(r, o) && ok(r) ? r : undefined;
    },
    { timeoutMs, intervalMs: 500 },
  );
}

/** sha256 per path on each side, the router's bytes downloaded through the phone (small trees only). */
export async function hashesEverywhere(w: World, prefix: string): Promise<{ laptop: Map<string, string>; other: Map<string, string>; router: Map<string, string> }> {
  const pick = (t: Map<string, string>): Map<string, string> => new Map([...t].filter(([p]) => p.startsWith(`${prefix}/`)));
  const router = new Map<string, string>();
  for (const p of [...(await w.phone.tree(w.ns)).keys()].filter((p) => p.startsWith(`${prefix}/`)).sort()) router.set(p, sha256(await w.phone.download(w.ns, p)));
  return { laptop: pick(localTree(w.laptopRoot)), other: pick(localTree(w.other.root)), router };
}

export async function entryAt(w: AtHub, path: string): Promise<Entry | null> {
  const res = await w.phone.web<{ entry?: Entry } & Entry>("GET", `/v1/ns/${w.ns}/entry?path=${encodeURIComponent(path)}`, undefined, [404]);
  if (res.status === 404) return null;
  const body = res.body as { entry?: Entry } & Entry;
  return body.entry ?? body;
}

export interface HistoryVersion {
  seq: number;
  op: string;
  entry: Entry | null;
  deviceId: string;
  deviceName: string;
  committedAt: number;
  message: string | null;
}

export async function historyOf(w: AtHub, path: string): Promise<HistoryVersion[]> {
  return (await w.phone.web<{ versions: HistoryVersion[] }>("GET", `/v1/ns/${w.ns}/history?path=${encodeURIComponent(path)}&limit=100`)).body.versions;
}

/**
 * What the hub kept of each path is what somebody wrote there: every version is one of `wrote` (path → its texts in the
 * order in which they were written), none comes twice or out of order, and the last one is the newest.
 */
export async function onlyWhatWasWritten(w: World, wrote: Map<string, (string | Buffer)[]>): Promise<void> {
  for (const [path, texts] of wrote) {
    const ids = texts.map((t) => contentIdOfChunks(chunksOfBytes(Buffer.from(t))));
    const kept = (await historyOf(w, path)).map((v) => (v.entry === null ? `${v.op} by ${v.deviceName}` : (v.entry.contentId ?? ""))).reverse();
    const at = kept.map((id) => ids.indexOf(id));
    if (at.some((n, i) => n < 0 || (i > 0 && n <= (at[i - 1] as number))) || at.at(-1) !== ids.length - 1) {
      throw new Error(`the history of ${path} is not what was written there: ${JSON.stringify({ wrote: ids, kept })}`);
    }
  }
}

export interface ConflictEntry extends Entry {
  conflictOf?: { path: string; deviceName: string; at: number } | null;
}

export async function conflictList(w: World): Promise<ConflictEntry[]> {
  const out: ConflictEntry[] = [];
  let cursor: string | null = null;
  do {
    const q: string = cursor === null ? "" : `?cursor=${encodeURIComponent(cursor)}`;
    const page: { items: ConflictEntry[]; nextCursor: string | null } = (await w.phone.web<{ items: ConflictEntry[]; nextCursor: string | null }>("GET", `/v1/ns/${w.ns}/conflicts${q}`)).body;
    out.push(...page.items);
    cursor = page.nextCursor ?? null;
  } while (cursor !== null);
  return out;
}

export interface Guard {
  confirmationId: string;
  namespace: string;
  principal: { kind: string; id: string; name: string };
  reason: string;
  deleteCount: number;
  trackedCount: number;
  threshold: number;
  samplePaths: string[];
  state: string;
  resolvedSeq: number | null;
}

export async function guardList(w: AtHub, state: "pending" | "all" = "all"): Promise<Guard[]> {
  return (await w.phone.web<{ guards: Guard[] }>("GET", `/v1/guards?state=${state}`)).body.guards;
}

export interface Warning {
  code: string;
  message: string;
  details: Record<string, unknown> | null;
  deviceId: string | null;
}

export async function warnings(w: World): Promise<Warning[]> {
  return ((await w.phone.status()) as { warnings?: Warning[] }).warnings ?? [];
}

export async function trackedFiles(w: World): Promise<number> {
  const st = (await w.phone.status()) as { sync?: { namespaces?: { namespace: string; trackedFiles: number }[] } };
  const n = st.sync?.namespaces?.find((x) => x.namespace === w.ns);
  if (n === undefined) throw new Error(`no sync status for ${w.ns}`);
  return n.trackedFiles;
}

/** The router's head seq of the space (status sync.namespaces). */
export async function headSeq(w: World): Promise<number> {
  const st = (await w.phone.status()) as { sync?: { namespaces?: { namespace: string; headSeq: number }[] } };
  return st.sync?.namespaces?.find((x) => x.namespace === w.ns)?.headSeq ?? 0;
}

/** POST /v1/blobs/missing with a device token, the laptop's by default (web sessions are told every hash is missing). */
export async function missingBlobs(w: World | (AtHub & { token: string }), hashes: string[]): Promise<string[]> {
  const token = "token" in w ? w.token : w.laptop.deviceToken();
  const out: string[] = [];
  for (let i = 0; i < hashes.length; i += DEFAULTS.blobMissingQueryMax) {
    const part = hashes.slice(i, i + DEFAULTS.blobMissingQueryMax);
    out.push(...(await w.phone.bearer<{ missing: string[] }>(token, "POST", "/v1/blobs/missing", { sha256s: part })).body.missing);
  }
  return out;
}

/**
 * Blobs among `hashes` whose stored bytes do not hash to their name (state.md §2.2), read back with the laptop's device
 * token (`GET /v1/blobs/{sha}`): a version that would not restore whole. A missing blob is listed too.
 */
export async function corruptBlobs(w: World, hashes: string[]): Promise<string[]> {
  const bad: string[] = [];
  for (const h of new Set(hashes)) {
    const res = await fetch(`${w.phone.url}/v1/blobs/${h}`, { headers: { authorization: `Bearer ${w.laptop.deviceToken()}` }, signal: AbortSignal.timeout(60_000) });
    const body = Buffer.from(await res.arrayBuffer());
    if (res.status !== 200 || sha256(body) !== h) bad.push(`${h}: ${res.status}, ${body.length} bytes`);
  }
  return bad;
}

// ---- The web page's files API writes (files-api.md §8.1, §11.1) ----

export type Base = { version: number } | { absent: true } | { any: true } | { etag: string };

export async function webCommit(w: AtHub, changes: unknown[], options: Record<string, unknown> = { autoParents: true }, accept: number[] = []): Promise<JsonResponse<Record<string, unknown>>> {
  return w.phone.web<Record<string, unknown>>("POST", `/v1/ns/${w.ns}/commit`, { idempotencyKey: idempotencyKey(), changes, options, message: "web edit" }, accept);
}

/** Uploads the chunks of `bytes` as the web page does (missing → PUT each blob) and returns the put change. */
export async function webPutChange(w: AtHub, path: string, bytes: Buffer, base: Base, extra: Record<string, unknown> = {}): Promise<Record<string, unknown>> {
  const chunks = chunksOfBytes(bytes);
  if (chunks.length > 0) {
    const missing = (await w.phone.web<{ missing: string[] }>("POST", "/v1/blobs/missing", { sha256s: chunks.map((c) => c.sha256) })).body.missing;
    let off = 0;
    for (const c of chunks) {
      const part = bytes.subarray(off, off + c.size);
      off += c.size;
      if (!missing.includes(c.sha256)) continue;
      const cookie = w.phone.sessionCookie;
      const res = await fetch(`${w.phone.url}/v1/blobs/${c.sha256}`, {
        method: "PUT",
        headers: {
          origin: w.phone.origin,
          "user-agent": w.phone.userAgent,
          "content-type": "application/octet-stream",
          "lunafold-request": "1",
          ...(cookie === null ? {} : { cookie: `__Host-lf_session=${cookie}` }),
        },
        body: new Uint8Array(part),
        signal: AbortSignal.timeout(60_000),
      });
      if (res.status !== 200 && res.status !== 201) throw new Error(`PUT blob ${c.sha256}: ${res.status} ${await res.text()}`);
      await res.arrayBuffer().catch(() => undefined);
    }
  }
  return {
    op: "put",
    path,
    base,
    kind: "file",
    size: bytes.length,
    chunks,
    crc32: crc32Hex(bytes),
    contentId: contentIdOfChunks(chunks),
    exec: false,
    mtimeMs: Date.now(),
    ...extra,
  };
}

const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

export function crc32Hex(b: Buffer): string {
  let c = 0xffffffff;
  for (const x of b) c = (CRC_TABLE[(c ^ x) & 0xff] as number) ^ (c >>> 8);
  return ((c ^ 0xffffffff) >>> 0).toString(16).padStart(8, "0");
}

// ---- Devices and faults ----

export async function machineOnline(w: Pick<World, "phone" | "machineId" | "provider">, timeoutMs = 90_000): Promise<void> {
  const m = await w.phone.machine();
  if (!isAwake("power")) w.provider.start(); // the hub starts no server in this version
  else if (m.state !== "started" && m.state !== "starting") {
    const res = await w.phone.machineAction("start", {}, [202, 200, 409]);
    if (res.status === 409) throw new Error(`machine start: 409 ${JSON.stringify(res.body)}`);
  }
  await waitFor(
    "the machine device is online",
    async (seen) => {
      const d = (await w.phone.devices()).find((x) => x.deviceId === w.machineId);
      seen.value = d?.presence;
      return d?.presence === "online" ? true : undefined;
    },
    { timeoutMs, intervalMs: 250 },
  );
}

function daemonOf(l: Laptop): ManagedProcess {
  const d = l.daemon;
  if (d === null || !d.running) throw new Error(`the daemon of ${l.o.deviceName} is not running`);
  return d;
}

export const daemonProcess = (w: World): ManagedProcess => daemonOf(w.laptop);

/** Network loss on the laptop (A3 test hook, N7): the socket and every router HTTP call fail until online. */
export async function laptopOffline(w: World): Promise<void> {
  await w.laptop.control.network(false);
  await waitFor(
    "the laptop daemon lost the router",
    async (seen) => {
      const st = await w.laptop.control.status();
      seen.value = st.router;
      return st.router.connected ? undefined : true;
    },
    { timeoutMs: 30_000, intervalMs: 100 },
  );
}

export async function laptopOnline(w: World): Promise<void> {
  await w.laptop.control.network(true);
  await w.laptop.waitConnected();
}

/** The laptop's space sync status from its daemon (config.md §3). */
export async function laptopSpace(w: World): Promise<{ state: string; pendingUploads: number; pendingDownloads: number }> {
  const st = await w.laptop.control.status();
  const sp = st.spaces.find((x) => x.spaceId === w.ns);
  if (sp === undefined) throw new Error("the daemon reports no space");
  return sp;
}

/** Samples a path on a side while something runs and records every content it saw that is not allowed. */
export class Sampler {
  readonly seen = new Map<string, number>();
  readonly bad: string[] = [];
  private timer: NodeJS.Timeout | null = null;
  private last = "";

  constructor(
    readonly file: string,
    readonly allowed: Set<string>,
    readonly intervalMs = 50,
  ) {}

  start(): this {
    const tick = (): void => {
      try {
        if (existsSync(this.file)) {
          const st = lstatSync(this.file);
          const key = `${st.ino}:${st.size}:${st.mtimeMs}`;
          if (key !== this.last) {
            const h = sha256OfFile(this.file);
            const again = lstatSync(this.file);
            if (`${again.ino}:${again.size}:${again.mtimeMs}` === key) {
              this.last = key;
              this.seen.set(h, (this.seen.get(h) ?? 0) + 1);
              if (!this.allowed.has(h)) this.bad.push(`${this.file}: ${st.size} bytes, sha256 ${h}`);
            }
          }
        }
      } catch {
        // replaced while read: the next tick looks again
      }
      this.timer = setTimeout(tick, this.intervalMs);
    };
    tick();
    return this;
  }

  stop(): void {
    if (this.timer !== null) clearTimeout(this.timer);
    this.timer = null;
  }
}

/** Lists the syncer's temp files below a root (a download in flight, or one a crash left behind). */
export function tempFiles(root: string): { path: string; size: number }[] {
  const out: { path: string; size: number }[] = [];
  const walk = (dir: string): void => {
    let names: string[];
    try {
      names = readdirSync(dir);
    } catch {
      return;
    }
    for (const n of names) {
      const full = join(dir, n);
      let st;
      try {
        st = lstatSync(full);
      } catch {
        continue;
      }
      if (st.isDirectory()) walk(full);
      else if (n.startsWith(".lunafold-tmp-")) out.push({ path: full, size: st.size });
    }
  };
  walk(root);
  return out;
}
