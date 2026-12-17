// /v1/* (files-api.md): the Worker turns the request into an ApiCall for the DO, which authenticates, authorizes and
// answers; routes that carry bytes come back with a plan the Worker executes against the bucket.
import { DEFAULTS, type ErrorBody } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { ApiCall, ApiReply, AuthInput, BlobWrite, BytesPlan, Uploader } from "../control/types.ts";
import type { Env } from "../env.ts";
import { applySecurityHeaders, errorResponse, toFilesError } from "../lib/http.ts";
import { blobStore } from "../lib/store.ts";
import { blobBatch, blobBatchGet, blobPut, blobsMissing, type Report } from "./blobs.ts";
import { readLimited } from "./bytes.ts";
import { blobResponse, fileResponse } from "./download.ts";
import { control, unreachable, unwrap } from "./rpc.ts";
import { zipResponse } from "./zip.ts";

const isBlobPut = (method: string, path: string) => method === "PUT" && /^\/v1\/blobs\/[^/]+$/.test(path);
const isBlobBatch = (method: string, path: string) => method === "POST" && path === "/v1/blobs/batch";
const isCommit = (path: string) => /^\/v1\/ns\/[^/]+\/commit$/.test(path);

function contentLengthOf(h: Headers): number | null {
  const raw = h.get("Content-Length");
  if (raw === null || !/^\d{1,15}$/.test(raw.trim())) return null;
  return Number(raw.trim());
}

async function jsonBody(request: Request, path: string, length: number | null): Promise<{ body?: unknown; bodyError?: ErrorBody }> {
  if (request.body === null || length === 0) return {};
  // files-api.md §1: JSON request bodies ≤ jsonBodyMaxBytes, commits ≤ commitBodyMaxBytes.
  const max = isCommit(path) ? DEFAULTS.commitBodyMaxBytes : DEFAULTS.jsonBodyMaxBytes;
  const limitName = isCommit(path) ? "commitBodyMaxBytes" : "jsonBodyMaxBytes";
  let bytes: Uint8Array;
  try {
    if (length !== null && length > max) throw new FilesError("too_large", "the request body is too large", { limitName, limit: max, actual: length });
    bytes = await readLimited(request.body, max, limitName);
  } catch (err) {
    return { bodyError: toFilesError(err).toBody() };
  }
  if (bytes.byteLength === 0) return {};
  const type = (request.headers.get("Content-Type") ?? "").split(";")[0]!.trim().toLowerCase();
  if (type !== "application/json") return { bodyError: new FilesError("unsupported_media_type", "JSON bodies need Content-Type: application/json").toBody() };
  try {
    return { body: JSON.parse(new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(bytes)) as unknown };
  } catch {
    return { bodyError: new FilesError("bad_request", "the body is not valid JSON", { field: "body" }).toBody() };
  }
}

export function authInput(request: Request): AuthInput {
  const h = request.headers;
  return {
    method: request.method.toUpperCase(),
    authorization: h.get("Authorization"),
    cookie: h.get("Cookie"),
    origin: h.get("Origin"),
    csrf: h.get("Lunafold-Request"),
    ip: h.get("CF-Connecting-IP"),
    userAgent: h.get("User-Agent"),
  };
}

export async function handleApi(request: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
  const url = new URL(request.url);
  const method = request.method.toUpperCase();
  // auth.md §8: no CORS; preflights are refused.
  if (method === "OPTIONS") return errorResponse(new FilesError("forbidden", "cross-origin requests are not allowed"));
  const query: Record<string, string> = {};
  for (const [k, v] of url.searchParams) if (!(k in query)) query[k] = v;
  const length = contentLengthOf(request.headers);
  const call: ApiCall = { method, path: url.pathname, query, auth: authInput(request), contentLength: length };
  const bytesRoute = isBlobPut(method, url.pathname) || isBlobBatch(method, url.pathname);
  if (!bytesRoute && method !== "GET" && method !== "HEAD") Object.assign(call, await jsonBody(request, url.pathname, length));
  let reply: ApiReply;
  try {
    reply = await control(env).api(call);
  } catch (err) {
    return errorResponse(unreachable(err));
  }
  if (reply.plan !== undefined && reply.status < 300) {
    try {
      return await executePlan(request, env, ctx, reply.plan);
    } catch (err) {
      return errorResponse(err);
    }
  }
  return replyResponse(reply, method);
}

export function replyResponse(reply: ApiReply, method: string): Response {
  const headers = new Headers();
  for (const [k, v] of reply.headers ?? []) headers.append(k, v);
  const empty = reply.body === undefined || reply.status === 204 || reply.status === 304 || method === "HEAD";
  if (!empty || (method === "HEAD" && reply.body !== undefined)) headers.set("Content-Type", "application/json");
  applySecurityHeaders(headers);
  return new Response(empty ? null : JSON.stringify(reply.body), { status: reply.status, headers });
}

async function executePlan(request: Request, env: Env, ctx: ExecutionContext, plan: BytesPlan): Promise<Response> {
  const store = blobStore(env);
  const waitUntil = (p: Promise<unknown>) => ctx.waitUntil(p);
  const report: Report = async (up: Uploader | null, writes: BlobWrite[]) => {
    if (writes.length === 0) return;
    try {
      await unwrap(control(env).blobsReported(up, writes));
    } catch (err) {
      // The bytes are stored; only the estimate lags until the next GC pass recounts.
      console.error(JSON.stringify({ level: "error", msg: "blob report failed", error: String((err as Error)?.message ?? err) }));
    }
  };
  const length = contentLengthOf(request.headers) ?? 0;
  switch (plan.kind) {
    case "blob_put":
      return blobPut(request, plan.sha256, length, plan.uploader, store, report);
    case "blob_batch":
      return blobBatch(request, length, plan.uploader, store, report);
    case "blob_missing":
      return blobsMissing(plan.sha256s, plan.probe, store, report);
    case "blob_get":
      return blobResponse(request, plan.sha256, store);
    case "blob_batch_get":
      return blobBatchGet(plan.sha256s, store);
    case "file":
      return fileResponse(request, plan, store, waitUntil);
    case "zip":
      return zipResponse(request, plan, store, waitUntil);
  }
}
