// The bucket over an S3 API (state.md §2, LUNAFOLD_STORAGE=s3): how the cleanup deletes. A fake service takes the place of
// `fetch`, so nothing leaves this machine.
import { env } from "cloudflare:workers";
import { afterEach, beforeEach, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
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

it("a service that never answers, or stops in the middle of its answer, fails the call: the cleanup's alarm may run 15 minutes", async () => {
  const numbers = DEFAULTS as { s3TimeoutMs: number };
  const limit = numbers.s3TimeoutMs;
  numbers.s3TimeoutMs = 50;
  try {
    const ended = (r: Request) => new Promise<never>((_, fail) => r.signal.addEventListener("abort", () => fail(r.signal.reason)));
    const inTheMiddle = (r: Request) => Promise.resolve({ ok: true, status: 200, text: () => ended(r) } as unknown as Response);
    for (const silent of [ended, inTheMiddle]) {
      globalThis.fetch = silent as unknown as typeof fetch;
      const store = s3();
      for (const call of [() => store.delete(["blobs/x"]), () => store.list("blobs/", null, 1000), () => store.put("checkpoints/x", "bytes"), () => store.head("blobs/x")]) {
        await expect(call()).rejects.toMatchObject({ code: "unavailable", message: "storage does not answer" });
      }
    }
  } finally {
    numbers.s3TimeoutMs = limit;
  }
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

it("a deletion that failed is sent once: it may still land, and the hub must hear of it", async () => {
  const answers = [new Response("<Error><Code>InternalError</Code></Error>", { status: 500 })];
  answer = () => answers.pop() ?? new Response("<DeleteResult/>");
  await expect(s3().delete(["blobs/x"])).rejects.toMatchObject({ code: "unavailable", message: "storage answered 500" });
  expect(asked).toEqual([["blobs/x"]]);
});

it("an object that the service kept fails the cleanup, though the answer is 200", async () => {
  answer = () => new Response(`<?xml version="1.0" encoding="UTF-8"?>\n<DeleteResult><Error><Key>blobs/x</Key><Code>InternalError</Code><Message>try again</Message></Error></DeleteResult>`);
  await expect(s3().delete(["blobs/x", "blobs/y"])).rejects.toMatchObject({ code: "unavailable", message: "storage kept an object: InternalError", keys: ["blobs/x"] });
  // It names all that are still there, also those that it was not asked for any more.
  const keys = Array.from({ length: 1001 }, (_, i) => `blobs/${i}`);
  answer = () => new Response("<DeleteResult><Error><Key>blobs/7</Key><Code>SlowDown</Code></Error><Error><Key>a&amp;b</Key><Code>AccessDenied</Code></Error></DeleteResult>");
  await expect(s3().delete(keys)).rejects.toMatchObject({ message: "storage kept an object: SlowDown", keys: ["blobs/7", "a&b", "blobs/1000"] });
  answer = () => new Response("<Error><Code>InternalError</Code><Message>none of them</Message></Error>");
  await expect(s3().delete(["blobs/x", "blobs/y"])).rejects.toMatchObject({ message: "storage kept an object: InternalError", keys: ["blobs/x", "blobs/y"] });
  answer = () => new Response("<Error><Code>AccessDenied</Code></Error>", { status: 403 });
  await expect(s3().delete(["blobs/x"])).rejects.toMatchObject({ code: "unavailable", message: "storage answered 403" });
});
