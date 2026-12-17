// Integration phase 2 (docs/integration/router.md, wiring job): the router's path rules match
// contracts/examples/state/PathRules.json. One sample path per pattern of the JSON goes through the commit API: never-synced
// samples are refused (devices too), protected samples are refused to a web session without step-up, and samples of
// the exception lists are accepted. A pattern the router does not know fails here.
import { beforeAll, describe, expect, it } from "vitest";
import rules from "../../contracts/examples/state/PathRules.json";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, key, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

const BYTES = new TextEncoder().encode("sample");
let dep: Deployment;
let web: Web;
let laptop: Who;
let file: Json;
let k = 97_000;

/** A root-level path the pattern matches: a directory pattern gets a member, `**` and `*` get letters. */
const sample = (pattern: string) => (pattern.endsWith("/") ? `${pattern}cfg` : pattern).replaceAll("**", "a").replaceAll("*", "x");
const parentOf = (path: string) => path.slice(0, Math.max(0, path.lastIndexOf("/")));

async function commit(who: Who, changes: Json[], autoParents: boolean): Promise<string> {
  const res = await call("POST", `/v1/ns/${dep.space.spaceId}/commit`, who, { idempotencyKey: key(++k), changes, options: { autoParents } });
  if (res.status === 200) return "ok";
  return ((await res.json()) as Json).error.code as string;
}

const put = (path: string) => ({ op: "put", path, base: { absent: true }, kind: "file", mtimeMs: 1_765_000_000_000, exec: false, ...file });

beforeAll(async () => {
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  const sha = await sha256Hex(BYTES);
  expect([200, 201]).toContain((await call("PUT", `/v1/blobs/${sha}`, laptop, BYTES)).status);
  const chunks = [{ sha256: sha, size: BYTES.byteLength }];
  file = { size: BYTES.byteLength, chunks, crc32: crc32Hex(crc32(BYTES)), contentId: await contentIdOf(chunks) };
});

describe("path rules conform to contracts/examples/state/PathRules.json", () => {
  it("refuses a sample of every never-synced pattern and accepts the exceptions (state.md §10.3)", async () => {
    const got = await Promise.all(rules.neverSynced.map(async (p) => [p, await commit(laptop, [put(sample(p))], true)]));
    expect(got).toEqual(rules.neverSynced.map((p) => [p, "never_synced_path"]));
    for (const p of rules.neverSyncedExceptions) expect(await commit(laptop, [put(sample(p))], true), p).toBe("ok");
  });

  it("refuses a sample of every protected pattern to a web session and accepts the exceptions (state.md §10.4)", async () => {
    const cases = [
      ...rules.protected.filter((p) => !rules.neverSynced.includes(p)).map((p) => [p, "protected_path"] as const),
      ...rules.protectedExceptions.map((p) => [p, "ok"] as const),
    ];
    for (const [p] of cases) {
      // The laptop makes the parents: autoParents would make protected directories, which a web session may not.
      const parent = parentOf(sample(p));
      if (parent !== "") expect(await commit(laptop, [{ op: "mkdir", path: parent, base: { any: true }, mtimeMs: 1_765_000_000_000 }], true), parent).toBe("ok");
    }
    const got: [string, string][] = [];
    for (const [p] of cases) got.push([p, await commit({ cookie: web.cookie }, [put(sample(p))], false)]);
    expect(got).toEqual(cases.map(([p, want]) => [p, want]));
  });
});
