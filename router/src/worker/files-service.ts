// FilesService for the WebDAV handler (webdav.md §12): metadata calls go to the DO, bytes go straight to the bucket.
import * as zlib from "node:zlib";
import { DEFAULTS, type Caps, type Chunk, type CommitRequest, type CommitResult, type Entry, type Lock, type Settings } from "../../../contracts/ts/src/index.ts";
import {
  FilesError,
  contentIdOf,
  crc32 as crc32Js,
  crc32Hex,
  sha256Hex,
  type DeadProp,
  type FilesPrincipal,
  type FilesService,
  type IngestOptions,
  type IngestResult,
  type ListOptions,
  type ListResult,
  type LockListOptions,
  type LockRequest,
  type OpenReadOptions,
  type PropPatchOp,
  type PropPatchResult,
  type ReadResult,
  type SpaceInfo,
} from "../../../contracts/ts/src/files-service.ts";
import type { FilesCall } from "../control/files-rpc.ts";
import type { Uploader } from "../control/types.ts";
import type { Env } from "../env.ts";
import type { WebDavContext } from "../webdav/index.ts";
import { capsOf } from "../lib/caps.ts";
import { now } from "../lib/clock.ts";
import { blobStore, type BlobStore } from "../lib/store.ts";
import { reportStored } from "./blobs.ts";
import { chunkParts, streamParts } from "./bytes.ts";
import { control, fromWorker, unwrap } from "./rpc.ts";

/** webdav.md §8: node:zlib's native CRC-32 when the runtime has it, else the contract's table version (IM-22). */
const crc32: (bytes: Uint8Array, previous: number) => number =
  typeof (zlib as { crc32?: unknown }).crc32 === "function" ? (b, p) => zlib.crc32(b, p) : (b, p) => crc32Js(b, p);

export class RouterFilesService implements FilesService {
  private readonly capsValue: Caps;

  constructor(
    private readonly env: Env,
    private readonly waitUntil: (p: Promise<unknown>) => void,
    private readonly store: BlobStore = blobStore(env),
  ) {
    this.capsValue = capsOf(env);
  }

  private call<T>(c: FilesCall): Promise<T> {
    return unwrap(control(this.env).filesCall({ ...c, ...fromWorker(this.env) })) as Promise<T>;
  }

  async caps(): Promise<Caps> {
    return this.capsValue;
  }

  listSpaces(p: FilesPrincipal): Promise<SpaceInfo[]> {
    return this.call({ op: "listSpaces", p });
  }

  resolveSpace(p: FilesPrincipal, davName: string): Promise<SpaceInfo | null> {
    return this.call({ op: "resolveSpace", p, davName });
  }

  stat(p: FilesPrincipal, ns: string, path: string, opts: { atSeq?: number } = {}): Promise<Entry | null> {
    return this.call({ op: "stat", p, ns, path, ...(opts.atSeq !== undefined ? { atSeq: opts.atSeq } : {}) });
  }

  list(p: FilesPrincipal, ns: string, dir: string, opts: ListOptions = {}): Promise<ListResult> {
    return this.call({ op: "list", p, ns, dir, cursor: opts.cursor ?? null, limit: opts.limit ?? null });
  }

  async openRead(p: FilesPrincipal, ns: string, path: string, opts: OpenReadOptions = {}): Promise<ReadResult> {
    const entry = await this.call<Entry>({
      op: "openRead",
      p,
      ns,
      path,
      ...(opts.ifMatch !== undefined ? { ifMatch: opts.ifMatch } : {}),
      ...(opts.atSeq !== undefined ? { atSeq: opts.atSeq } : {}),
    });
    let offset = 0;
    let length = entry.size;
    if (opts.range !== undefined) {
      if ("suffix" in opts.range) {
        length = Math.min(opts.range.suffix, entry.size);
        offset = entry.size - length;
        if (length <= 0) throw new FilesError("range_not_satisfiable", "empty range", { size: entry.size });
      } else {
        offset = opts.range.offset;
        if (offset >= entry.size) throw new FilesError("range_not_satisfiable", "range starts after the end", { size: entry.size });
        length = Math.min(opts.range.length ?? entry.size - offset, entry.size - offset);
      }
    }
    const body = streamParts(chunkParts(entry.chunks ?? [], offset, length), this.store, DEFAULTS.downloadPrefetchChunks, this.waitUntil);
    const ranged = opts.range !== undefined;
    return { entry, status: ranged ? 206 : 200, range: ranged ? { offset, length } : null, size: entry.size, body };
  }

  /** webdav.md §8: one `workerChunkBytes` buffer at a time, hashed, CRC continued, stored create-only. */
  async ingest(p: FilesPrincipal, body: ReadableStream<Uint8Array>, opts: IngestOptions): Promise<IngestResult> {
    const ask = (declaredLength: number | null) => this.call<Uploader>({ op: "ingest", p, declaredLength });
    let up = await ask(opts.declaredLength);
    const tooLarge = (actual: number | null) =>
      new FilesError("too_large", `the body is larger than ${opts.maxBytes} bytes`, {
        limitName: "webdavPutMaxBytes",
        limit: opts.maxBytes,
        ...(actual === null ? {} : { actual }),
      });
    if (opts.declaredLength !== null && opts.declaredLength > opts.maxBytes) throw tooLarge(opts.declaredLength);
    const reader = body.getReader();
    const chunks: Chunk[] = [];
    const buf = new Uint8Array(DEFAULTS.workerChunkBytes);
    let fill = 0;
    let size = 0;
    let crc = 0;
    const flush = async () => {
      if (fill === 0) return;
      // Others upload too, so each further chunk asks again: together they pass the budget by one chunk each at most.
      if (chunks.length > 0) up = await ask(0);
      const bytes = buf.slice(0, fill);
      const sha256 = await sha256Hex(bytes);
      const put = await this.store.putBlob(sha256, bytes, up.keep);
      await reportStored(this.env, up, [{ sha256, size: fill, existed: put.existed }], this.store);
      chunks.push({ sha256, size: fill });
      crc = crc32(bytes, crc);
      fill = 0;
    };
    try {
      for (;;) {
        if (opts.signal?.aborted) throw opts.signal.reason ?? new FilesError("bad_request", "ingest aborted");
        const { done, value } = await reader.read();
        if (done) break;
        size += value.byteLength;
        if (size > opts.maxBytes) throw tooLarge(null);
        for (let off = 0; off < value.byteLength; ) {
          const n = Math.min(buf.byteLength - fill, value.byteLength - off);
          buf.set(value.subarray(off, off + n), fill);
          fill += n;
          off += n;
          if (fill === buf.byteLength) await flush();
        }
      }
      await flush();
    } catch (err) {
      await reader.cancel(err).catch(() => undefined);
      throw err;
    }
    return { size, chunks, crc32: crc32Hex(crc), contentId: await contentIdOf(chunks) };
  }

  commit(p: FilesPrincipal, ns: string, req: CommitRequest): Promise<CommitResult> {
    return this.call({ op: "commit", p, ns, req });
  }

  readonly locks = {
    list: (p: FilesPrincipal, ns: string, opts: LockListOptions): Promise<Lock[]> => this.call({ op: "locks.list", p, ns, opts }),
    acquire: (p: FilesPrincipal, ns: string, req: LockRequest): Promise<Lock> => this.call({ op: "locks.acquire", p, ns, req }),
    refresh: (p: FilesPrincipal, ns: string, token: string, timeoutS: number): Promise<Lock> => this.call({ op: "locks.refresh", p, ns, token, timeoutS }),
    release: async (p: FilesPrincipal, ns: string, token: string, opts: { force?: boolean } = {}): Promise<void> => {
      await this.call({ op: "locks.release", p, ns, token, force: opts.force === true });
    },
    tombstone: (p: FilesPrincipal, ns: string, path: string, token: string): Promise<{ baseEtag: string | null } | null> =>
      this.call({ op: "locks.tombstone", p, ns, path, token }),
  };

  readonly props = {
    get: async (p: FilesPrincipal, ns: string, paths: string[]): Promise<Map<string, DeadProp[]>> =>
      new Map(await this.call<[string, DeadProp[]][]>({ op: "props.get", p, ns, paths })),
    patch: (p: FilesPrincipal, ns: string, path: string, ops: PropPatchOp[], opts: { lockTokens: string[] }): Promise<PropPatchResult> =>
      this.call({ op: "props.patch", p, ns, path, ops, lockTokens: opts.lockTokens }),
  };

  readonly seen = {
    record: async (p: FilesPrincipal, ns: string, path: string, etag: string): Promise<void> => {
      await this.call({ op: "seen.record", p, ns, path, etag });
    },
    get: (p: FilesPrincipal, ns: string, path: string): Promise<string | null> => this.call({ op: "seen.get", p, ns, path }),
  };
}

/** Everything B3's `handleWebDav` gets from the router (webdav.md §12). */
export function davContext(env: Env, waitUntil: (p: Promise<unknown>) => void): WebDavContext {
  return {
    files: new RouterFilesService(env, waitUntil),
    appPasswords: {
      verify: (hash, ip) => unwrap(control(env).verifyAppPassword(hash, ip)),
      revokeExposed: async (id) => {
        await unwrap(control(env).revokeExposedAppPassword(id));
      },
    },
    settings: (): Promise<Settings> => unwrap(control(env).getSettings()),
    origin: env.LUNAFOLD_ORIGIN,
    now: () => now(),
  };
}
