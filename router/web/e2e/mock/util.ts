import { createHash, randomBytes } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";
import { ERROR_CODES } from "../../src/contract.ts";

// Helpers for the mock router (test infrastructure only).

export { NS, NS2 } from "./ids.ts";
export const MiB = 1024 * 1024;

export interface ApiReq {
  method: string;
  path: string;
  query: URLSearchParams;
  headers: IncomingMessage["headers"];
  body: unknown;
  raw: Buffer;
  cookie: string | null;
}

export class HttpError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: Record<string, unknown>;
  readonly retryAfterMs: number | undefined;
  constructor(status: number, code: string, message = code, details: Record<string, unknown> = {}, retryAfterMs?: number) {
    super(message);
    this.status = status;
    this.code = code;
    this.details = details;
    this.retryAfterMs = retryAfterMs;
  }
}

export const fail = (status: number, code: string, details: Record<string, unknown> = {}, message = code): never => {
  throw new HttpError(status, code, message, details);
};

/** A response the route handlers return; the server writes it. */
export interface Out {
  status: number;
  headers?: Record<string, string | string[]>;
  body?: unknown;
  bytes?: Buffer;
}

export const ok = (body: unknown, status = 200, headers: Record<string, string | string[]> = {}): Out => ({ status, body, headers });
export const noContent = (headers: Record<string, string | string[]> = {}): Out => ({ status: 204, headers });

export function errorBody(e: HttpError) {
  return {
    error: {
      code: e.code,
      message: e.message,
      retryable: (ERROR_CODES as Record<string, { retryable: boolean } | undefined>)[e.code]?.retryable ?? false,
      ...(e.retryAfterMs !== undefined ? { retryAfterMs: e.retryAfterMs } : {}),
      details: e.details,
    },
  };
}

export function sha256Hex(data: Buffer | string): string {
  return createHash("sha256").update(data).digest("hex");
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

export function crc32(buf: Buffer): number {
  let c = 0xffffffff;
  for (const b of buf) c = CRC_TABLE[(c ^ b) & 0xff]! ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

/** Chunking profile and content id of state.md §2.3. */
export function hashContent(buf: Buffer): { chunks: Array<{ sha256: string; size: number }>; crc32: string; contentId: string } {
  const single = 1 * MiB;
  const step = 4 * MiB;
  const chunks: Array<{ sha256: string; size: number }> = [];
  if (buf.length > 0 && buf.length <= single) chunks.push({ sha256: sha256Hex(buf), size: buf.length });
  else for (let i = 0; i < buf.length; i += step) chunks.push({ sha256: sha256Hex(buf.subarray(i, i + step)), size: Math.min(step, buf.length - i) });
  const contentId = sha256Hex(`lf1\n${chunks.map((c) => `${c.sha256} ${c.size}\n`).join("")}`);
  return { chunks, crc32: crc32(buf).toString(16).padStart(8, "0"), contentId };
}

const B32 = "0123456789abcdefghjkmnpqrstvwxyz";
let lastUlidMs = 0;
let ulidSeq = 0;
/** Lowercase ULID-shaped ids (time + counter + random), enough for a mock. */
export function ulid(now = Date.now()): string {
  if (now === lastUlidMs) ulidSeq++;
  else {
    lastUlidMs = now;
    ulidSeq = 0;
  }
  let t = now;
  let time = "";
  for (let i = 0; i < 10; i++) {
    time = B32[t % 32] + time;
    t = Math.floor(t / 32);
  }
  const rnd = randomBytes(16);
  let tail = ulidSeq.toString(32).padStart(4, "0").replace(/[ilou]/g, "0");
  for (let i = 0; tail.length < 16; i++) tail += B32[rnd[i]! % 32];
  return time + tail;
}

export const b64url = (buf: Buffer) => buf.toString("base64url");

export function parseCookies(header: string | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const part of (header ?? "").split(";")) {
    const i = part.indexOf("=");
    if (i > 0) out[part.slice(0, i).trim()] = part.slice(i + 1).trim();
  }
  return out;
}

export async function readBody(req: IncomingMessage, max = 64 * MiB): Promise<Buffer> {
  const parts: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    size += (chunk as Buffer).length;
    if (size > max) throw new HttpError(413, "too_large");
    parts.push(chunk as Buffer);
  }
  return Buffer.concat(parts);
}

export function send(res: ServerResponse, out: Out, base: Record<string, string>): void {
  const headers: Record<string, string | string[]> = { ...base, ...out.headers };
  // An empty value removes a base header (the framable PDF response drops X-Frame-Options).
  for (const [k, v] of Object.entries(headers)) if (v === "") delete headers[k];
  if (out.bytes) {
    res.writeHead(out.status, { ...headers, "Content-Length": String(out.bytes.length) });
    res.end(out.bytes);
    return;
  }
  if (out.body === undefined || out.status === 204) {
    res.writeHead(out.status, headers);
    res.end();
    return;
  }
  const text = JSON.stringify(out.body);
  res.writeHead(out.status, { "Content-Type": "application/json; charset=utf-8", ...headers });
  res.end(text);
}

export const clone = <T>(v: T): T => structuredClone(v);
