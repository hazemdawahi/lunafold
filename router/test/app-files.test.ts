// The files of the web app (config.md §4, D-1128): Cloudflare serves those that are there and hands the Worker each path
// without one. Here a stand-in is the store of files: it answers as Cloudflare's does, with either `not_found_handling`.
import { createExecutionContext, env } from "cloudflare:test";
import { describe, expect, it } from "vitest";
import config from "../wrangler.json";
import type { Env } from "../src/env.ts";
import worker from "../src/index.ts";

const YEAR = "public, max-age=31536000, immutable";
const PAGE = "<!doctype html><title>Lunafold</title>";
const html = (cache: string) => new Response(PAGE, { headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": cache } });

/** `spa`: a name without a file gets the page, with the cache header of its folder. Else it gets 404. */
const store = (spa: boolean, asked: string[]) => ({
  fetch: async (request: Request): Promise<Response> => {
    const { pathname } = new URL(request.url);
    asked.push(pathname);
    if (request.method !== "GET" && request.method !== "HEAD") return new Response(null, { status: 405 });
    if (pathname === "/") return html("no-cache");
    if (pathname === "/assets/index-new.js") return new Response("run()", { headers: { "Content-Type": "text/javascript", "Cache-Control": YEAR } });
    return spa ? html(YEAR) : new Response(null, { status: 404 });
  },
});
async function ask(path: string, spa: boolean, method = "GET"): Promise<{ status: number; body: string; cache: string | null; csp: boolean; asked: string[] }> {
  const asked: string[] = [];
  const request = new Request(`https://hub.test${path}`, { method }) as Request<unknown, IncomingRequestCfProperties>;
  const res = await worker.fetch(request, { ...env, ASSETS: store(spa, asked) } as unknown as Env, createExecutionContext());
  return { status: res.status, body: await res.text(), cache: res.headers.get("Cache-Control"), csp: res.headers.has("Content-Security-Policy"), asked };
}

it("is deployed so that a name without a file reaches the Worker, and a file never does", () => {
  expect(config.assets).toMatchObject({ not_found_handling: "none", run_worker_first: ["/v1/*", "/dav", "/dav/*", "/share-target"] });
});

describe.each([["a 404", false], ["the page", true]])("where the store answers a name without a file with %s", (_what, spa) => {
  it("a script, a font or a picture that is gone is a 404 that no browser keeps", async () => {
    for (const path of ["/assets/index-old.js", "/assets/index-old.css?v=1", "/assets/", "/fonts/gone.woff2", "/icons/gone.png", "/theme.js"]) {
      expect(await ask(path, spa), path).toMatchObject({ status: 404, body: "", cache: "no-store", csp: true });
    }
    expect((await ask("/assets/index-old.js", spa, "HEAD")).status).toBe(404);
  });

  it("every other path is the page, as it stands at /", async () => {
    for (const path of ["/", "/setup", "/some/client/route", "/theme.jsx", "/assets", "/iconsets/x", "/x/assets/y"]) {
      expect(await ask(path, spa), path).toMatchObject({ status: 200, body: PAGE, cache: "no-cache", asked: ["/"] });
    }
    expect((await ask("/setup", spa, "HEAD")).status).toBe(200);
    expect((await ask("/setup", spa, "POST")).status).toBe(405);
  });

  it("a file that is there keeps its type and its year", async () => {
    expect(await ask("/assets/index-new.js", spa)).toMatchObject({ status: 200, body: "run()", cache: YEAR });
  });
});
