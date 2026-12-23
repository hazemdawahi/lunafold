// The bucket over an S3 API (state.md §2, LUNAFOLD_STORAGE=s3): how the cleanup deletes. A fake service takes the place of
// `fetch`, so nothing leaves this machine.
import { env } from "cloudflare:workers";
import { afterEach, beforeEach, expect, it } from "vitest";
import type { Env } from "../src/env.ts";
import { blobKey, blobStore } from "../src/lib/store.ts";

const real = globalThis.fetch;
const s3 = () => blobStore({ ...env, LUNAFOLD_STORAGE: "s3", S3_ENDPOINT: "https://s3.test", S3_BUCKET: "lunafold-files", S3_ACCESS_KEY_ID: "an-id", S3_SECRET_ACCESS_KEY: "a-secret" } as Env);
/** The keys of each request that deletes. */
let asked: string[][] = [];
let answer: () => Response = () => new Response("<DeleteResult/>");

beforeEach(() => {
  asked = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const r = input as Request;
    const body = new Uint8Array(await r.arrayBuffer());
    expect([r.method, r.url, r.headers.get("Content-Type")]).toEqual(["POST", "https://s3.test/lunafold-files?delete", "application/xml"]);
    expect(r.headers.get("Authorization")).toMatch(/^AWS4-HMAC-SHA256 Credential=an-id\/\d{8}\/auto\/s3\/aws4_request, SignedHeaders=content-md5;/);
    expect(r.headers.get("Content-MD5")).toBe(btoa(String.fromCharCode(...new Uint8Array(await crypto.subtle.digest("MD5", body)))));
    asked.push([...new TextDecoder().decode(body).matchAll(/<Object><Key>([^<]*)<\/Key><\/Object>/g)].map((m) => m[1]!));
    return answer();
  }) as typeof fetch;
});
afterEach(() => {
  globalThis.fetch = real;
  answer = () => new Response("<DeleteResult/>");
});

it("a cleanup step deletes 1,000 objects with one request", async () => {
  const keys = Array.from({ length: 2500 }, (_, i) => blobKey(i.toString(16).padStart(64, "0")));
  await s3().delete(keys);
  expect(asked.map((a) => a.length)).toEqual([1000, 1000, 500]);
  expect(asked.flat()).toEqual(keys);
  asked = [];
  await s3().delete(["a&b<c>.txt"]);
  expect(asked).toEqual([["a&amp;b&lt;c&gt;.txt"]]);
  asked = [];
  await s3().delete([]);
  expect(asked).toEqual([]);
});

it("an object that the service kept fails the cleanup, though the answer is 200", async () => {
  answer = () => new Response(`<?xml version="1.0" encoding="UTF-8"?>\n<DeleteResult><Error><Key>blobs/x</Key><Code>InternalError</Code><Message>try again</Message></Error></DeleteResult>`);
  await expect(s3().delete(["blobs/x", "blobs/y"])).rejects.toMatchObject({ code: "unavailable", message: "storage kept an object: InternalError" });
  answer = () => new Response("<Error><Code>AccessDenied</Code></Error>", { status: 403 });
  await expect(s3().delete(["blobs/x"])).rejects.toMatchObject({ code: "unavailable", message: "storage answered 403" });
});
