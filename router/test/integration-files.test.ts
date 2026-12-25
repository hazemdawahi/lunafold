// Integration phase 2 (docs/integration/router.md): path rules on every entry a subtree change removes or creates (R5,
// sec-router F3), folded in case-insensitive spaces (R6, F2), never-synced paths in agent namespaces (R7), protected
// directories autoParents would create (F1, router part), download types (F4), the zip Content-Disposition fallback
// (R13) and the JSON body limit name (R12).
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS, type Change, type CommitRequest } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, FilesError, sha256Hex, type FilesPrincipal } from "../../contracts/ts/src/files-service.ts";
import { normalizeAppPassword, sha256Hex as sha256Text } from "../src/lib/crypto.ts";
import { RouterFilesService } from "../src/worker/files-service.ts";
import { bootstrap, call, fails, key, ok, stepUp, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

const enc = new TextEncoder();
const svc = new RouterFilesService(env, () => undefined);
let dep: Deployment;
let web: Web;
let laptop: Who;
let app: FilesPrincipal;
/** The bootstrap space: case-insensitive (the default). */
let ci: string;
/** A case-sensitive space. */
let cs: string;
let n = 50_000;
const nextKey = () => key(++n);

async function fileChange(who: Who, path: string, text: string, extra: Json = {}): Promise<Json> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  const res = await call("PUT", `/v1/blobs/${sha}`, who, bytes, { "Content-Type": "application/octet-stream" });
  expect([200, 201]).toContain(res.status);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  return { op: "put", path, base: { absent: true }, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks), ...extra };
}

const commit = (who: Who, ns: string, changes: Json[], options: Json = { autoParents: true }) => call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: nextKey(), changes, options });

/** An app-password commit through the router's FilesService (what /dav does); the error code, or "ok". */
async function appCommit(ns: string, change: Change, options: CommitRequest["options"] = { autoParents: true }): Promise<string> {
  try {
    await svc.commit(app, ns, { idempotencyKey: nextKey(), changes: [change], options });
    return "ok";
  } catch (err) {
    if (err instanceof FilesError) return `${err.code} ${String(err.details?.["path"] ?? "")}`.trim();
    throw err;
  }
}

async function appPut(ns: string, path: string, text: string): Promise<string> {
  const ing = await svc.ingest(
    app,
    new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(enc.encode(text));
        c.close();
      },
    }),
    { declaredLength: null, maxBytes: 1 << 20 },
  );
  return appCommit(ns, { op: "put", path, base: { absent: true }, kind: "file", size: ing.size, chunks: ing.chunks, crc32: ing.crc32, contentId: ing.contentId, mtimeMs: 1_765_000_000_000 });
}

beforeAll(async () => {
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  ci = dep.space.spaceId;
  cs = (await ok(call("POST", "/v1/spaces", { token: dep.admin.token }, { name: "Linux", caseInsensitive: false }), 201)).spaceId;
  const pw = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
  const v = await env.CONTROL.getByName("control").verifyAppPassword(await sha256Text(normalizeAppPassword(pw.password)!), "192.0.2.60");
  if (!v.ok || v.value === null) throw new Error("app password verification failed");
  app = v.value;
  await ok(commit(laptop, ci, [await fileChange(laptop, "proj/.mcp.json", "{}"), await fileChange(laptop, "proj/src/a.txt", "a"), await fileChange(laptop, "other/b.txt", "b")]));
});

describe("protected members of subtree changes (R5, sec-router F3, state.md §10.4)", () => {
  it("refuses an app password every recursive change that removes or creates a protected entry", async () => {
    expect(await appCommit(ci, { op: "delete", path: "proj", base: { any: true }, recursive: true })).toBe("protected_path proj/.mcp.json");
    expect(await appCommit(ci, { op: "move", from: "proj", to: "moved", base: { any: true } })).toBe("protected_path proj/.mcp.json");
    expect(await appCommit(ci, { op: "copy", from: "proj", to: "copied" })).toBe("protected_path copied/.mcp.json");
    expect(await appCommit(ci, { op: "move", from: "other", to: "proj", base: { any: true }, toBase: { any: true } })).toBe("protected_path proj/.mcp.json");
    expect(await appCommit(ci, { op: "move", from: "proj/src", to: "src2", base: { any: true } })).toBe("ok");
    expect(await appCommit(ci, { op: "move", from: "src2", to: "proj/src", base: { any: true } })).toBe("ok");
  });

  it("needs allowProtected and a fresh step-up from a web session", async () => {
    const del = { op: "delete", path: "proj", base: { any: true }, recursive: true };
    const e = await fails(commit({ cookie: web.cookie }, ci, [del], {}), 403, "protected_path");
    expect(e.details).toEqual({ path: "proj/.mcp.json" });
    await stepUp(web);
    await ok(commit({ cookie: web.cookie }, ci, [{ op: "copy", from: "proj", to: "proj-copy" }], { allowProtected: true }));
    await ok(commit({ cookie: web.cookie }, ci, [del], { allowProtected: true }));
    await ok(commit(laptop, ci, [await fileChange(laptop, "proj/.mcp.json", "{}")]));
  });
});

describe("folded path rules in case-insensitive spaces (R6, sec-router F2, state.md §10.3-§10.4)", () => {
  it("applies the rules to case variants in a case-insensitive space", async () => {
    expect(await appPut(ci, ".VSCODE/tasks.json", "{}")).toBe("protected_path .VSCODE/tasks.json");
    expect(await appPut(ci, "app/.ENV", "SECRET=1")).toBe("never_synced_path app/.ENV");
    expect(await appPut(ci, "app/.Lunafold/setup.sh", "true")).toBe("protected_path app/.Lunafold/setup.sh"); // a server runs it by itself
    // A case variant of an exception (.git/objects/**) is not protected; the repository's .git itself is, so it
    // exists already (an app password may not create it, even through autoParents).
    expect(await appPut(ci, ".git/Objects/aa", "blob")).toBe("protected_path .git");
    await ok(commit(laptop, ci, [await fileChange(laptop, ".git/HEAD", "ref: refs/heads/main\n")]));
    expect(await appPut(ci, ".git/Objects/ab", "blob")).toBe("ok");
    const e = await fails(commit(laptop, ci, [await fileChange(laptop, ".ENV", "SECRET=1")]), 422, "never_synced_path");
    expect(e.details.path).toBe(".ENV");
  });

  it("refuses a web session without step-up the case variants of protected files", async () => {
    for (const path of [".Claude/settings.json", ".MCP.json"]) {
      const e = await fails(commit({ cookie: web.cookie }, ci, [await fileChange(laptop, path, "{}")]), 403, "protected_path");
      expect(e.details.path).toBe(path);
    }
  });

  it("compares as spelled in a case-sensitive space", async () => {
    expect(await appPut(cs, ".VSCODE/tasks.json", "{}")).toBe("ok");
    expect(await appPut(cs, "app/.ENV", "SECRET=1")).toBe("ok");
    expect(await appPut(cs, ".vscode/tasks.json", "{}")).toBe("protected_path .vscode/tasks.json");
  });
});

describe("protected directories autoParents would create (sec-router F1, router part)", () => {
  it("refuses a web session without step-up the protected parents of an unprotected path", async () => {
    const e = await fails(commit({ cookie: web.cookie }, ci, [await fileChange(laptop, "proj2/.claude/agent-memory/reviewer/MEMORY.md", "x\n")]), 403, "protected_path");
    expect(e.details).toEqual({ path: "proj2/.claude" });
    expect(await appPut(ci, "proj3/.claude/agent-memory/reviewer/MEMORY.md", "x\n")).toBe("protected_path proj3/.claude");
  });
});

describe("never-synced paths in agent namespaces (R7, state.md §10.3)", () => {
  it("refuses them for devices, with neverSyncOverride too", async () => {
    const put = await fileChange(laptop, "config/skills/deploy/id_rsa", "KEY");
    const e = await fails(commit(laptop, "agt_claude", [put]), 422, "never_synced_path");
    expect(e.details.path).toBe("config/skills/deploy/id_rsa");
    await fails(commit(laptop, "agt_claude", [{ ...put, neverSyncOverride: true }]), 422, "never_synced_path");
    // The list applies before the layout (state.md §4.2 step 2).
    await fails(commit(laptop, "agt_claude", [await fileChange(laptop, "skills/deploy/id_rsa", "KEY")]), 422, "never_synced_path");
    // worklist-device router 8.
    expect((await fails(commit(laptop, "agt_claude", [await fileChange(laptop, "config/.env", "A=1")]), 422, "never_synced_path")).details.path).toBe("config/.env");
    await ok(commit(laptop, "agt_claude", [await fileChange(laptop, "config/skills/deploy/SKILL.md", "---\n")]));
  });
});

describe("downloads (sec-router F4, auth.md §9 SEC-18) and zips (R13)", () => {
  beforeAll(async () => {
    const files = ["a.js", "a.mjs", "a.html", "a.svg", "a.xml", "a.php", "a.json"];
    await ok(commit(laptop, ci, await Promise.all(files.map((f) => fileChange(laptop, `dl/${f}`, "x")))));
    await ok(commit(laptop, ci, [await fileChange(laptop, "Fotos – 2026/a.txt", "a")]));
  });

  it("serves every text type as text/plain in both dispositions; markup and script stay attachments", async () => {
    for (const f of ["a.js", "a.mjs", "a.html", "a.svg", "a.xml", "a.php", "a.json"]) {
      for (const disposition of ["attachment", "inline"]) {
        const res = await call("GET", `/v1/ns/${ci}/file?path=dl/${f}&disposition=${disposition}`, { cookie: web.cookie });
        expect(res.status).toBe(200);
        expect(res.headers.get("Content-Type"), `${f} ${disposition}`).toBe("text/plain; charset=utf-8");
        const inline = disposition === "inline" && (f === "a.php" || f === "a.json");
        expect(res.headers.get("Content-Disposition")!.split(";")[0], `${f} ${disposition}`).toBe(inline ? "inline" : "attachment");
        await res.arrayBuffer();
      }
    }
  });

  it("lets the page frame an inline PDF only: no X-Frame-Options, frame-ancestors 'self' (wiring job, IM-26)", async () => {
    await ok(commit(laptop, ci, [await fileChange(laptop, "dl/doc.pdf", "%PDF-1.7")]));
    const inline = await call("GET", `/v1/ns/${ci}/file?path=dl/doc.pdf&disposition=inline`, { cookie: web.cookie });
    expect([inline.status, inline.headers.get("Content-Type"), inline.headers.get("X-Frame-Options")]).toEqual([200, "application/pdf", null]);
    expect(inline.headers.get("Content-Security-Policy")).toBe("sandbox; frame-ancestors 'self'");
    await inline.arrayBuffer();
    const attachment = await call("GET", `/v1/ns/${ci}/file?path=dl/doc.pdf&disposition=attachment`, { cookie: web.cookie });
    expect(attachment.headers.get("X-Frame-Options")).toBe("DENY");
    expect(attachment.headers.get("Content-Security-Policy")).toBe("sandbox");
    await attachment.arrayBuffer();
  });

  it("names a zip with an ASCII fallback and the UTF-8 form", async () => {
    const res = await call("GET", `/v1/ns/${ci}/zip?path=${encodeURIComponent("Fotos – 2026")}&name=${encodeURIComponent("Fotos – 2026")}`, laptop);
    expect(res.status).toBe(200);
    expect(res.headers.get("Content-Disposition")).toBe(`attachment; filename="Fotos _ 2026.zip"; filename*=UTF-8''Fotos%20%E2%80%93%202026.zip`);
    await res.arrayBuffer();
  });
});

describe("JSON body limit (R12, files-api.md §1)", () => {
  const sized = (bytes: number) => {
    const head = '{"sha256s":["' + "a".repeat(64) + '"],"pad":"';
    return head + "x".repeat(bytes - head.length - 2) + '"}';
  };

  it("refuses jsonBodyMaxBytes + 1 bytes with too_large and the limit's name", async () => {
    const send = (text: string) => call("POST", "/v1/blobs/missing", laptop, enc.encode(text), { "Content-Type": "application/json" });
    const e = await fails(send(sized(DEFAULTS.jsonBodyMaxBytes + 1)), 413, "too_large");
    expect(e.details).toEqual({ limitName: "jsonBodyMaxBytes", limit: DEFAULTS.jsonBodyMaxBytes, actual: DEFAULTS.jsonBodyMaxBytes + 1 });
    expect((await ok(send(sized(DEFAULTS.jsonBodyMaxBytes)))).missing).toEqual(["a".repeat(64)]);
  });
});
