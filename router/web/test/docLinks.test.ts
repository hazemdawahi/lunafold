import { describe, expect, it } from "vitest";
import { docParam, docRefOf, isMarkdownPath, parseDocParam } from "../src/state/docLinks.ts";
import { layoutFor } from "../src/ui/shell/layout.ts";
import { hrefWith, parseHash } from "../src/ui/router.ts";

// A file the agent names opens beside the chat (docs/LAUNCH.md item 14): which link targets name a file of a space,
// and how the open file is kept in the route.

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const NOTES = "spc_01m5aksdy83s8z8vrksxg7ecky";
const spaces = [
  { spaceId: NS, name: "Projects" },
  { spaceId: NOTES, name: "Notes" },
];
const base = { spaceId: NS, dir: "shop" };

describe("docRefOf", () => {
  it("takes a path relative to the session's folder", () => {
    expect(docRefOf("docs/plan.md", base, spaces)).toEqual({ ns: NS, path: "shop/docs/plan.md" });
    expect(docRefOf("./README.md", base, spaces)).toEqual({ ns: NS, path: "shop/README.md" });
    expect(docRefOf("../README.md", base, spaces)).toEqual({ ns: NS, path: "README.md" });
    expect(docRefOf("docs/plan.md", { spaceId: NS, dir: "" }, spaces)).toEqual({ ns: NS, path: "docs/plan.md" });
  });

  it("takes a path token of a space, raw or as the chat shows it", () => {
    expect(docRefOf(`@@LF_SPACE:${NS}@@/shop/gateway/auth.go`, null, [])).toEqual({ ns: NS, path: "shop/gateway/auth.go" });
    expect(docRefOf("Notes/journal/2026-12.md", base, spaces)).toEqual({ ns: NOTES, path: "journal/2026-12.md" });
    // An unknown space name is a folder of the session.
    expect(docRefOf("Other/x.md", base, spaces)).toEqual({ ns: NS, path: "shop/Other/x.md" });
  });

  it("drops a position in the file and decodes percent escapes", () => {
    expect(docRefOf("gateway/auth.go:42", base, spaces)).toEqual({ ns: NS, path: "shop/gateway/auth.go" });
    expect(docRefOf("gateway/auth.go:42:7", base, spaces)).toEqual({ ns: NS, path: "shop/gateway/auth.go" });
    expect(docRefOf("main.go:7", base, spaces)).toEqual({ ns: NS, path: "shop/main.go" });
    expect(docRefOf(`@@LF_SPACE:${NS}@@/shop/main.go:7`, null, [])).toEqual({ ns: NS, path: "shop/main.go" });
    expect(docRefOf("docs/plan.md#next-steps", base, spaces)).toEqual({ ns: NS, path: "shop/docs/plan.md" });
    expect(docRefOf("docs/my%20plan.md", base, spaces)).toEqual({ ns: NS, path: "shop/docs/my plan.md" });
  });

  it("names no file for web links, anchors, paths outside the spaces and paths that leave the space", () => {
    for (const target of ["https://example.com/a.md", "mailto:me@example.com", "javascript:alert(1)", "#top", "//evil.example/x.md", "/etc/hosts", "~/notes.md", "$TMPDIR/x", "@@LF_HOME@@/x.md", "", "   ", "../../outside.md"]) {
      expect([target, docRefOf(target, base, spaces)]).toEqual([target, null]);
    }
    // Without a session folder only a token or a space name can name a file.
    expect(docRefOf("docs/plan.md", null, spaces)).toBeNull();
    expect(docRefOf(`@@LF_SPACE:${NS}@@/../x`, null, spaces)).toBeNull();
  });
});

describe("the open file in the route", () => {
  it("round-trips through the doc parameter, also for a path with colons and spaces", () => {
    for (const path of ["docs/plan.md", "notes/10:30 meeting.md", "a/b/c.txt"]) {
      expect(parseDocParam(docParam({ ns: NS, path }))).toEqual({ ns: NS, path });
    }
  });

  it("refuses anything that is not a space and a valid path", () => {
    for (const bad of [null, "", "docs/plan.md", `${NS}:`, `${NS}:/abs`, `${NS}:a/../b`, "agt_claude:sessions/x", `:${NS}`]) expect([bad, parseDocParam(bad)]).toEqual([bad, null]);
  });

  it("hrefWith adds and takes out a parameter and keeps the rest of the route", () => {
    const chat = parseHash("#/s/5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73");
    const withDoc = hrefWith(chat, { doc: docParam({ ns: NS, path: "docs/plan.md" }) });
    expect(withDoc).toBe(`#/s/5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73?doc=${NS}%3Adocs%2Fplan.md`);
    expect(parseDocParam(parseHash(withDoc).query.get("doc"))).toEqual({ ns: NS, path: "docs/plan.md" });
    expect(hrefWith(parseHash(withDoc), { doc: null })).toBe("#/s/5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73");
    expect(hrefWith(parseHash(`#/files/${NS}?path=docs`), { doc: `${NS}:docs/a.md` })).toBe(`#/files/${NS}?path=docs&doc=${NS}%3Adocs%2Fa.md`);
  });

  it("knows Markdown by the file's extension", () => {
    expect(["README.md", "docs/Plan.MD", "a/notes.markdown"].map(isMarkdownPath)).toEqual([true, true, true]);
    expect(["a.md/b.txt", "md", "notes.mdx", ".md"].map(isMarkdownPath)).toEqual([false, false, false, false]);
  });
});

describe("layoutFor", () => {
  it("is the phone under 768 px, the laptop from 1024 px and the tablet between", () => {
    expect([320, 390, 767].map(layoutFor)).toEqual(["phone", "phone", "phone"]);
    expect([768, 900, 1023].map(layoutFor)).toEqual(["tablet", "tablet", "tablet"]);
    expect([1024, 1440, 2560].map(layoutFor)).toEqual(["laptop", "laptop", "laptop"]);
  });
});
