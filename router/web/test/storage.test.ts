import "fake-indexeddb/auto";
import { IDBFactory } from "fake-indexeddb";
import { beforeEach, describe, expect, it } from "vitest";
import { D } from "../src/contract.ts";
import { idb } from "../src/lib/idb.ts";
import { drafts, matchByName, openInApp, type OpenInAppRecord } from "../src/files/records.ts";
import { checkShare, discardShare, handleShareRequest, loadShare } from "../src/files/share.ts";

// IndexedDB records (drafts, open-in-app) and the Web Share Target (files-api.md §11.2–§11.4).

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";

beforeEach(() => {
  // A fresh, empty IndexedDB per test.
  globalThis.indexedDB = new IDBFactory();
  idb._reset();
});

const rec = (path: string, name: string, openedAt: number): OpenInAppRecord => ({
  namespace: NS,
  path,
  version: 7,
  contentId: "c7",
  name,
  openedAt,
});

describe("records", () => {
  it("stores drafts per namespace and path", async () => {
    await drafts.put({ ns: NS, path: "a.md", text: "draft", baseEtag: '"c1"', bom: false, eol: "\n", savedAt: 1 });
    expect((await drafts.get(NS, "a.md"))?.text).toBe("draft");
    expect(await drafts.get("spc_other", "a.md")).toBeUndefined();
    await drafts.remove(NS, "a.md");
    expect(await drafts.get(NS, "a.md")).toBeUndefined();
  });

  it("lists open-in-app records newest first", async () => {
    await openInApp.put(rec("a.xlsx", "a.xlsx", 1));
    await openInApp.put(rec("docs/b.docx", "b.docx", 3));
    await openInApp.put(rec("c.pdf", "c.pdf", 2));
    expect((await openInApp.list()).map((r) => r.path)).toEqual(["docs/b.docx", "c.pdf", "a.xlsx"]);
  });

  it("matches a returned file by name: one exact match, else case-folded, else ask", () => {
    const list = [rec("a/Report.xlsx", "Report.xlsx", 1), rec("b/notes.docx", "notes.docx", 2), rec("c/notes.docx", "notes.docx", 3)];
    expect(matchByName("Report.xlsx", list).match?.path).toBe("a/Report.xlsx");
    expect(matchByName("report.XLSX", list).match?.path).toBe("a/Report.xlsx");
    const two = matchByName("notes.docx", list);
    expect(two.match).toBeNull();
    expect(two.candidates).toHaveLength(2);
    const none = matchByName("other.pdf", list);
    expect(none.match).toBeNull();
    expect(none.candidates).toHaveLength(3);
  });
});

describe("share target", () => {
  const post = (form: FormData) => new Request("https://router.test/share-target", { method: "POST", body: form });

  it("checks the file count and total size caps", () => {
    expect(checkShare([])).toBe("no_files");
    expect(checkShare(Array.from({ length: D.shareMaxFiles + 1 }, () => ({ size: 1 })))).toBe("too_many_files");
    expect(checkShare([{ size: D.shareMaxBytes }, { size: 1 }])).toBe("too_large");
    expect(checkShare([{ size: D.shareMaxBytes }])).toBeNull();
  });

  it("holds the files and redirects to the page with 303", async () => {
    const form = new FormData();
    form.append("title", "Report");
    form.append("file", new File(["café"], "Café.txt", { type: "text/plain" }));
    const res = await handleShareRequest(post(form), "https://router.test", 1000);
    expect(res.status).toBe(303);
    const loc = res.headers.get("Location")!;
    expect(loc).toMatch(/^https:\/\/router\.test\/#\/share\?id=[0-9a-f]{32}$/);
    const id = loc.split("id=")[1]!;
    const drop = await loadShare(id, 2000);
    expect(drop?.title).toBe("Report");
    expect(drop?.files.map((f) => [f.name, f.size, f.type])).toEqual([["Café.txt", 6, "text/plain"]]);
  });

  it("refuses over-cap shares with an error redirect and stores nothing", async () => {
    const form = new FormData();
    for (let i = 0; i < D.shareMaxFiles + 1; i++) form.append("file", new File(["x"], `f${i}.txt`));
    const res = await handleShareRequest(post(form), "https://router.test");
    expect(res.headers.get("Location")).toBe("https://router.test/#/share?error=too_many_files");
    expect(await idb.entries("shares")).toEqual([]);

    const huge = { headers: new Headers({ "Content-Length": String(D.shareMaxBytes * 2) }), formData: async () => new FormData() } as unknown as Request;
    expect((await handleShareRequest(huge, "https://router.test")).headers.get("Location")).toBe("https://router.test/#/share?error=too_large");

    const broken = { headers: new Headers(), formData: async () => Promise.reject(new TypeError("bad body")) } as unknown as Request;
    expect((await handleShareRequest(broken, "https://router.test")).headers.get("Location")).toBe("https://router.test/#/share?error=bad_request");

    const empty = new FormData();
    empty.append("text", "no files");
    expect((await handleShareRequest(post(empty), "https://router.test")).headers.get("Location")).toBe("https://router.test/#/share?error=no_files");
  });

  it("forgets shares after shareHoldMs", async () => {
    const form = new FormData();
    form.append("file", new File(["x"], "x.txt"));
    const res = await handleShareRequest(post(form), "https://router.test", 1000);
    const id = res.headers.get("Location")!.split("id=")[1]!;
    expect(await loadShare(id, 1000 + D.shareHoldMs + 1)).toBeNull();
    expect(await loadShare(id, 1000)).toBeNull();
  });

  it("drops expired shares when a new one arrives and discards on request", async () => {
    const a = new FormData();
    a.append("file", new File(["a"], "a.txt"));
    const first = (await handleShareRequest(post(a), "https://router.test", 1000)).headers.get("Location")!.split("id=")[1]!;
    const b = new FormData();
    b.append("file", new File(["b"], "b.txt"));
    const second = (await handleShareRequest(post(b), "https://router.test", 1000 + D.shareHoldMs + 5)).headers.get("Location")!.split("id=")[1]!;
    expect((await idb.entries("shares")).map(([k]) => k)).toEqual([second]);
    expect(first).not.toBe(second);
    await discardShare(second);
    expect(await idb.entries("shares")).toEqual([]);
  });
});
