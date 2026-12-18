// Helpers for the files chaos scenarios (docs/chaos/chaos-files.md): the three sides of one stack (laptop folder,
// machine space root, router index), file writes with hashes, content ids as state.md §2.3 defines them, the router
// state a scenario checks (entries, history, conflicts, guards, warnings), web-page commits through the files API,
// and process faults on the laptop daemon and the runner.
import { createCipheriv, createHash } from "node:crypto";
import { closeSync, existsSync, lstatSync, mkdirSync, openSync, readdirSync, readFileSync, readSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import type { Laptop, Runner } from "../../src/instances.ts";
import { idempotencyKey, type JsonResponse } from "../../src/http.ts";
import type { Entry, Phone } from "../../src/phone.ts";
import type { ManagedProcess } from "../../src/proc.ts";
import type { LocalProviderServer } from "../../src/provider-server.ts";
import { localTree, sha256, treeString } from "../../src/scenario.ts";
import type { Stack } from "../../src/stack.ts";
import { waitFor } from "../../src/wait.ts";

export const SYNC_MS = 90_000;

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
}

export function world(s: Stack): World {
  const { laptop, runner, provider } = s;
  if (laptop === null || runner === null || provider === null) throw new Error("the stack has no devices");
  return {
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
export async function routerIds(w: World, prefix = ""): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  for (const [p, e] of await w.phone.tree(w.ns)) if (prefix === "" || p === prefix || p.startsWith(`${prefix}/`)) out.set(p, e.contentId ?? "");
  return out;
}

/**
 * Waits until the laptop, the machine and the router hold the same files (by content id, so big trees are not
 * downloaded on every poll) and `ok` accepts them; returns the router's map.
 */
export async function converged(w: World, what: string, ok: (t: Map<string, string>) => boolean = () => true, timeoutMs = SYNC_MS, prefix = ""): Promise<Map<string, string>> {
  const lt = new IdTree();
  const mt = new IdTree();
  const under = (t: Map<string, string>): Map<string, string> => (prefix === "" ? t : new Map([...t].filter(([p]) => p === prefix || p.startsWith(`${prefix}/`))));
  return waitFor(
    `${what}: the same files on the laptop, the machine and the router`,
    async (seen) => {
      const r = await routerIds(w, prefix);
      const l = under(lt.ids(w.laptopRoot));
      const m = under(mt.ids(w.machineRoot));
      seen.value = { router: short(r), laptop: short(l), machine: short(m) };
      return sameMap(r, l) && sameMap(r, m) && ok(r) ? r : undefined;
    },
    { timeoutMs, intervalMs: 500 },
  );
}

/** sha256 per path on each side, the router's bytes downloaded through the phone (small trees only). */
export async function hashesEverywhere(w: World, prefix: string): Promise<{ laptop: Map<string, string>; machine: Map<string, string>; router: Map<string, string> }> {
  const pick = (t: Map<string, string>): Map<string, string> => new Map([...t].filter(([p]) => p.startsWith(`${prefix}/`)));
  const router = new Map<string, string>();
  for (const p of [...(await w.phone.tree(w.ns)).keys()].filter((p) => p.startsWith(`${prefix}/`)).sort()) router.set(p, sha256(await w.phone.download(w.ns, p)));
  return { laptop: pick(localTree(w.laptopRoot)), machine: pick(localTree(w.machineRoot)), router };
}

export async function entryAt(w: World, path: string): Promise<Entry | null> {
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

export async function historyOf(w: World, path: string): Promise<HistoryVersion[]> {
  return (await w.phone.web<{ versions: HistoryVersion[] }>("GET", `/v1/ns/${w.ns}/history?path=${encodeURIComponent(path)}&limit=100`)).body.versions;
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

export async function guardList(w: World, state: "pending" | "all" = "all"): Promise<Guard[]> {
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

/** POST /v1/blobs/missing with the laptop's device token (web sessions are told every hash is missing). */
export async function missingBlobs(w: World, hashes: string[]): Promise<string[]> {
  const out: string[] = [];
  for (let i = 0; i < hashes.length; i += DEFAULTS.blobMissingQueryMax) {
    const part = hashes.slice(i, i + DEFAULTS.blobMissingQueryMax);
    out.push(...(await w.phone.bearer<{ missing: string[] }>(w.laptop.deviceToken(), "POST", "/v1/blobs/missing", { sha256s: part })).body.missing);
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

export async function webCommit(w: World, changes: unknown[], options: Record<string, unknown> = { autoParents: true }, accept: number[] = []): Promise<JsonResponse<Record<string, unknown>>> {
  return w.phone.web<Record<string, unknown>>("POST", `/v1/ns/${w.ns}/commit`, { idempotencyKey: idempotencyKey(), changes, options, message: "web edit" }, accept);
}

/** Uploads the chunks of `bytes` as the web page does (missing → PUT each blob) and returns the put change. */
export async function webPutChange(w: World, path: string, bytes: Buffer, base: Base, extra: Record<string, unknown> = {}): Promise<Record<string, unknown>> {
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

export async function machineOnline(w: World, timeoutMs = 90_000): Promise<void> {
  const m = await w.phone.machine();
  if (m.state !== "started" && m.state !== "starting") {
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

export function runnerProcess(w: World): ManagedProcess {
  const p = w.provider.current;
  if (p === null || !p.running) throw new Error("the runner is not running");
  return p;
}

export function daemonProcess(w: World): ManagedProcess {
  const d = w.laptop.daemon;
  if (d === null || !d.running) throw new Error("the laptop daemon is not running");
  return d;
}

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
