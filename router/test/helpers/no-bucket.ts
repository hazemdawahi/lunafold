// Setup of the project `own` (vitest.config.ts): on the router's own storage nothing may reach a bucket. The suites
// own-*.test.ts look for themselves, because some of them move the files to one.
import { env } from "cloudflare:workers";
import { afterAll, expect } from "vitest";

afterAll(async () => {
  if (expect.getState().testPath?.includes("/own-")) return;
  expect((await env.BUCKET!.list({ limit: 1 })).objects).toEqual([]);
});
