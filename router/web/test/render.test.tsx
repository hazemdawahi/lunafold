// @vitest-environment happy-dom
import type { ReactNode } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { safeLink, urlParts } from "../src/render/links.ts";
import { decodeEntities, LinkResolver, Markdown } from "../src/render/Markdown.tsx";
import { escapeRemote, RemoteText, splitRemote } from "../src/render/remoteText.tsx";
import { displayTokens } from "../src/render/tokens.ts";
import { MessageWithUrls } from "../src/ui/sessions/ElicitationCard.tsx";
import { render } from "./helpers/render.ts";

// Rendering rules for remote text (auth.md §9).

let root: HTMLElement;
function mount(node: ReactNode): HTMLElement {
  root = document.createElement("div");
  document.body.appendChild(root);
  render(node, root);
  return root;
}
afterEach(() => {
  if (root) {
    render(null, root);
    root.remove();
  }
});

describe("links", () => {
  it("allows only https, http, mailto and in-app routes", () => {
    expect(safeLink("https://example.com/a")).toEqual({ href: "https://example.com/a", external: true });
    expect(safeLink(" mailto:me@example.com ")).toEqual({ href: "mailto:me@example.com", external: true });
    expect(safeLink("#/files/spc_1")).toEqual({ href: "#/files/spc_1", external: false });
    for (const bad of ["javascript:alert(1)", "JaVaScRiPt:alert(1)", "data:text/html,<b>x</b>", "vbscript:x", "file:///etc/passwd", "blob:https://x/1", "/relative", "../up", "//evil.example"]) {
      expect([bad, safeLink(bad)]).toEqual([bad, null]);
    }
  });

  it("finds the real host behind userinfo tricks", () => {
    expect(urlParts("https://bank.example.com@evil.example/login")).toEqual({ before: "https://bank.example.com@", host: "evil.example", after: "/login" });
    expect(urlParts("not a url")).toBeNull();
  });
});

describe("remote strings", () => {
  it("escapes bidi controls and zero-width characters", () => {
    expect(escapeRemote("abc‮txt.exe")).toBe("abc⟨U+202E⟩txt.exe");
    expect(escapeRemote("pay​pal")).toBe("pay⟨U+200B⟩pal");
    expect(escapeRemote("﻿x⁦y⁩")).toBe("⟨U+FEFF⟩x⟨U+2066⟩y⟨U+2069⟩");
    expect(splitRemote("plain")).toEqual([{ text: "plain", escaped: false }]);
  });

  it("keeps a zero-width joiner inside an emoji sequence", () => {
    const family = "👨‍👩‍👧";
    expect(escapeRemote(family)).toBe(family);
    expect(escapeRemote("a‍b")).toBe("a⟨U+200D⟩b");
  });

  it("renders in an isolated bidi element with escapes as visible labels", () => {
    const el = mount(<RemoteText text={"evil‮gnp.js"} />);
    const bdi = el.querySelector("bdi.remote")!;
    expect(bdi).not.toBeNull();
    expect(bdi.textContent).toBe("evilU+202Egnp.js");
    expect(bdi.querySelector(".esc")!.getAttribute("title")).toBe("Hidden character U+202E");
  });

  it("shows path tokens the way agents.md §3.3 says and leaves unknown ones", () => {
    const spaces = [{ spaceId: "spc_01m4ct3ve8hmpcbsmmqz5y9jyz", name: "Projects" }];
    expect(displayTokens("@@LF_SPACE:spc_01m4ct3ve8hmpcbsmmqz5y9jyz@@/app/main.go", spaces)).toBe("Projects/app/main.go");
    expect(displayTokens("@@LF_HOME@@/x @@LF_CLAUDE_CONFIG@@/y @@LF_TMP@@/z @@LF_ESC@@HOME@@", spaces)).toBe("~/x ~/.claude/y $TMPDIR/z @@LF_HOME@@");
    expect(displayTokens("@@LF_SPACE:spc_0000000000000000000000000z@@", spaces)).toBe("@@LF_SPACE:spc_0000000000000000000000000z@@");
    expect(displayTokens("@@LF_SECRET:abc@@", spaces)).toBe("@@LF_SECRET:abc@@");
  });

  it("shows URLs in elicitation messages as text with the host marked", () => {
    const el = mount(<MessageWithUrls text="Open https://login.example.com@evil.example/x now" />);
    expect(el.querySelector("a")).toBeNull();
    expect(el.querySelector(".host")!.textContent).toBe("evil.example");
    expect(el.textContent).toBe("Open https://login.example.com@evil.example/x now");
  });

  it("lets a URL's path break after each slash, not inside a word", () => {
    const el = mount(<MessageWithUrls text="Notes at https://docs.example.com@phish.example/release/notes" />);
    // A place to break after each "/" of the path; none in the scheme or the host.
    const before = [...el.querySelectorAll("wbr")].map((w) => w.previousSibling?.textContent);
    expect(before).toEqual(["/", "release/"]);
    expect(el.querySelector(".host")!.textContent).toBe("phish.example");
    expect(el.textContent).toBe("Notes at https://docs.example.com@phish.example/release/notes");
  });
});

describe("Markdown", () => {
  it("never creates elements from raw HTML", () => {
    const el = mount(<Markdown source={'Hi <script>alert(1)</script> <img src=x onerror="alert(1)"> <iframe src="https://x"></iframe>\n\n<div onclick="x()">block</div>'} />);
    expect(el.querySelector("script, img, iframe, [onclick], [onerror]")).toBeNull();
    expect(el.textContent).toContain("<script>alert(1)</script>");
    expect(el.textContent).toContain('<div onclick="x()">block</div>');
  });

  it("renders safe links with noopener and drops unsafe ones to text", () => {
    const el = mount(<Markdown source={"[ok](https://example.com) [bad](javascript:alert(1)) [rel](/x) [app](#/status)"} />);
    const links = [...el.querySelectorAll("a")];
    expect(links.map((a) => a.getAttribute("href"))).toEqual(["https://example.com/", "#/status"]);
    expect(links[0]!.getAttribute("rel")).toBe("noopener noreferrer");
    expect(links[0]!.getAttribute("target")).toBe("_blank");
    expect(links[1]!.getAttribute("target")).toBeNull();
    expect([...el.querySelectorAll(".md-badlink")].map((s) => s.textContent)).toEqual(["bad", "rel"]);
  });

  it("turns a file the agent names into an in-app link only through a resolver, and only to an in-app route", () => {
    const source = "[plan](docs/plan.md) [web](https://example.com) [evil](docs/evil.md) [none](docs/none.md) [js](javascript:alert(1))";
    const seen: string[] = [];
    const resolve = (target: string) => {
      seen.push(target);
      if (target === "docs/plan.md") return "#/s/abc?doc=spc_x%3Adocs%2Fplan.md";
      // A resolver cannot widen the scheme allowlist.
      if (target === "docs/evil.md") return "javascript:alert(1)";
      if (target === "javascript:alert(1)") return "https://evil.example/";
      return null;
    };
    const el = mount(
      <LinkResolver.Provider value={resolve}>
        <Markdown source={source} />
      </LinkResolver.Provider>,
    );
    const links = [...el.querySelectorAll("a")];
    expect(links.map((a) => [a.textContent, a.getAttribute("href"), a.getAttribute("target")])).toEqual([
      ["plan", "#/s/abc?doc=spc_x%3Adocs%2Fplan.md", null],
      ["web", "https://example.com/", "_blank"],
    ]);
    expect([...el.querySelectorAll(".md-badlink")].map((s) => s.textContent)).toEqual(["evil", "none", "js"]);
    // A web link never reaches the resolver.
    expect(seen).toEqual(["docs/plan.md", "docs/evil.md", "docs/none.md", "javascript:alert(1)"]);
    // Without a resolver the same target stays text, as before.
    render(null, root);
    root.remove();
    expect(mount(<Markdown source={source} />).querySelectorAll("a")).toHaveLength(1);
  });

  it("does not load images", () => {
    const el = mount(<Markdown source={"![tracker](https://evil.example/pixel.png)"} />);
    expect(el.querySelector("img")).toBeNull();
    expect(el.textContent).toBe("[image: tracker]");
  });

  it("renders code, lists, tables and headings as plain elements with escaped text", () => {
    const el = mount(<Markdown source={"# Title\n\n- [x] done\n- item `a‮b`\n\n| a | b |\n|---|---|\n| 1 | <b>2</b> |\n\n```js\nlet x = '<b>';\n```"} />);
    expect(el.querySelector("h3")!.textContent).toBe("Title");
    expect(el.querySelectorAll("li")).toHaveLength(2);
    expect(el.querySelector("code .esc")!.textContent).toBe("U+202E");
    expect(el.querySelector("td:last-child b")).toBeNull();
    expect(el.querySelector("pre code")!.textContent).toBe("let x = '<b>';");
  });

  it("puts the box of a task in the place of its bullet, once, whether the list is tight or loose", () => {
    for (const source of ["- [x] Read both\n- [ ] Fix `it`\n- a note", "- [x] Read both\n\n- [ ] Fix `it`\n\n- a note"]) {
      const el = mount(<Markdown source={source} />);
      const items = [...el.querySelectorAll("li")].map((li) => [li.getAttribute("data-task"), li.querySelector('[role="img"]')?.getAttribute("aria-label") ?? null, li.textContent]);
      expect(items).toEqual([
        ["done", "Done:", "Read both"],
        ["open", "To do:", "Fix it"],
        [null, null, "a note"],
      ]);
      expect(el.querySelectorAll(".md-tick")).toHaveLength(2);
      render(null, root);
      root.remove();
    }
  });

  it("gives each column of a table the room its longest value needs, without the address of a link", () => {
    const el = mount(<Markdown source={"| File | What it does | Why |\n|---|---|---|\n| [cart.ts](https://example.com/a/very/long/address/of/a/file) | Adds the lines | The sum is made twice, and the two places do not agree about it |\n| b | Takes it off once more | x |"} />);
    expect([...el.querySelectorAll("th")].map((c) => c.getAttribute("data-size"))).toEqual(["short", "words", "long"]);
    expect([...el.querySelectorAll("tr:last-child td")].map((c) => c.getAttribute("data-size"))).toEqual(["short", "words", "long"]);
  });

  it("decodes entities to text only", () => {
    expect(decodeEntities("&lt;b&gt; &amp; &#x1F600; &#0; &bogus;")).toBe("<b> & 😀 &#0; &bogus;");
    const el = mount(<Markdown source={"&lt;img src=x onerror=alert(1)&gt;"} />);
    expect(el.querySelector("img")).toBeNull();
    expect(el.textContent).toBe("<img src=x onerror=alert(1)>");
  });

  it("falls back to plain text for huge input", () => {
    const el = mount(<Markdown source={`# not a heading ${"x".repeat(200_001)}`} />);
    expect(el.querySelector("h3")).toBeNull();
    expect(el.querySelector("pre.md-code")).not.toBeNull();
  });
});
