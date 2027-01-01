// Shapes shared by the Worker and the DO `Control` (RPC arguments and results are structured-clone data).
import type { Chunk, Entry, ErrorBody } from "../../../contracts/ts/src/index.ts";

/** The calling principal as the DO resolved it (structurally a FilesPrincipal, plus bookkeeping). */
export type Principal =
  | { kind: "device"; id: string; name: string; deviceKind: "laptop" | "machine" }
  | { kind: "admin"; id: "admin"; name: string; issuer: string; credHash: string; expiresAt: number; recovery?: true }
  | { kind: "web_session"; id: string; name: string; stepUpAt?: number; passkeyId: string; sessionHash: string }
  | { kind: "app_password"; id: string; name: string; spaces: string[] | null; readOnly: boolean };

/** Credential-bearing request facts the Worker forwards (auth.md §1, §8, §10). */
export interface AuthInput {
  method: string;
  authorization: string | null;
  cookie: string | null;
  origin: string | null;
  /** `Lunafold-Request` header. */
  csrf: string | null;
  /** `Lunafold-Claim`: the secret of a computer that asks to join (trust.md §15.2). */
  joinClaim?: string;
  /** `CF-Connecting-IP`. */
  ip: string | null;
  /** The network's operator and the country (`networkOf`); absent where the platform names none. */
  network?: string;
  userAgent: string | null;
}

/** What a Worker says of itself with a call after which it may read or write contents. */
export interface FromWorker {
  /** Where its deploy keeps the files (state.md §2.4). */
  storage?: string;
  /** Calls to the objects of the own storage that it made since it last said so (files-api.md §3.3). */
  calls?: number;
}

export interface ApiCall extends FromWorker {
  method: string;
  path: string;
  query: Record<string, string>;
  auth: AuthInput;
  /** Parsed JSON body; undefined when the route carries bytes or no body was sent. */
  body?: unknown;
  /** Set when the JSON body was malformed or too large; reported after auth. */
  bodyError?: ErrorBody;
  /** `Content-Length` of byte routes. */
  contentLength?: number | null;
  /** The request says that its upload can wait (UPLOAD_HEADER, files-api.md §5). */
  canWait?: true;
  /** Request headers that a route needs: If-None-Match (the list of jobs, jobs.md §12). */
  headers?: Record<string, string>;
}

/** Who stored or touched blobs, for budgets (files-api.md §3.3). */
export interface Uploader {
  kind: Principal["kind"];
  id: string;
  /** Beside a bucket: the free day has room to store these in the own storage too (state.md §2.4). */
  keep?: true;
  /** A device's upload that cannot wait (files-api.md §5). */
  now?: true;
  /** With the report: the sizes of what the own storage took, which are rows of the free day (files-api.md §3.3). */
  took?: number[];
}

export type BytesPlan =
  | { kind: "blob_put"; sha256: string; uploader: Uploader }
  | { kind: "blob_batch"; uploader: Uploader }
  | { kind: "blob_missing"; sha256s: string[]; probe: boolean; room?: number; roomNow?: number; roomBig?: number }
  | { kind: "blob_get"; sha256: string }
  | { kind: "blob_batch_get"; sha256s: string[] }
  | { kind: "file"; entry: Entry; disposition: "attachment" | "inline" }
  | { kind: "zip"; name: string; root: string; items: ZipItem[]; symlinksListed: { path: string; target: string }[] };

export interface ZipItem {
  /** Path relative to the zipped folder; directories end with "/". */
  name: string;
  kind: "file" | "dir" | "symlink";
  size: number;
  mtimeMs: number;
  exec: boolean;
  crc32: string;
  chunks: Chunk[];
  target?: string;
}

export interface ApiReply {
  status: number;
  body?: unknown;
  headers?: [string, string][];
  plan?: BytesPlan;
}

/** Result of a blob write the Worker reports back (files-api.md §5 touch and budget rules). */
export interface BlobWrite {
  sha256: string;
  size: number;
  existed: boolean;
}

/** RPC results never throw across the boundary: custom error fields would not survive. */
export type Result<T> = { ok: true; value: T } | { ok: false; error: ErrorBody };
