// @vitest-environment happy-dom
import { useEffect, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DeploymentStatus } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import type { DocRef } from "../src/state/docLinks.ts";
import type { Route } from "../src/ui/router.ts";
import { AppShell } from "../src/ui/shell/AppShell.tsx";
import type { AppSidebarProps } from "../src/ui/shell/AppSidebar.tsx";
import { docModeFor, layoutFor } from "../src/ui/shell/layout.ts";
import type { Screens } from "../src/ui/shell/screens.tsx";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The one layout (src/ui/shell/AppShell.tsx): the screen is the same element at every width and under an open
// document; the sidebar, the tabs and the document come and go around it; each part keeps its own errors. The two
// parts the shell downloads on demand are stand-ins here; e2e/shell.layout.spec.ts runs the real ones in browsers.

let sidebarFails = false;
vi.mock("../src/ui/shell/parts/sidebar.ts", () => ({
  AppSidebar: ({ tab, sessionId, collapsed, inert }: AppSidebarProps) => {
    if (sidebarFails) throw new Error("a sidebar that cannot render");
    return (
      <nav aria-label="Main" data-slot="sidebar" data-state={collapsed ? "collapsed" : "expanded"} data-tab={tab ?? ""} data-session={sessionId ?? ""} inert={inert}>
        sidebar
      </nav>
    );
  },
}));
vi.mock("../src/ui/shell/parts/doc.ts", () => ({
  DocView: ({ doc, variant, closeHref }: { doc: DocRef; variant: string; closeHref: string }) => (
    <section data-slot="doc-view" data-variant={variant}>
      {doc.ns}:{doc.path}
      <a href={closeHref}>{variant === "screen" ? "Back" : "Close"}</a>
    </section>
  ),
}));

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
/** A chat with a document open: the document is part of the route. */
const OPEN = `#/s/a?doc=${NS}%3Anotes%2Fplan.md`;

let mounts: string[] = [];
let asked: string[] = [];

/** A screen with something to lose: a field, and a count of how often it was built. */
function Field({ name }: { name: string }) {
  const [text, setText] = useState("");
  useEffect(() => {
    mounts.push(name);
  }, [name]);
  return (
    <div data-slot="screen-header">
      <h1>{name}</h1>
      <input aria-label="note" value={text} onChange={(e) => setText(e.currentTarget.value)} />
    </div>
  );
}

function Broken(): never {
  throw new Error("a screen that cannot render");
}

const screens: Screens = {
  screenFor(r: Route) {
    const [a, b] = r.parts;
    asked.push([a ?? "", b ?? "", r.query.get("path") ?? ""].join(" ").trim());
    if (a === "broken") return { tab: "status", node: <Broken /> };
    if (a === "s") return { tab: null, node: <Field key={b} name={`chat ${b}`} /> };
    if (a === "file") return { tab: null, node: <Field key={r.query.get("path")} name={`file ${r.query.get("path")}`} /> };
    if (a === "files") return { tab: "files", node: <Field key={r.query.get("path")} name={`folder ${r.query.get("path")}`} /> };
    return { tab: "sessions", node: <Field name="list" /> };
  },
  warm: () => undefined,
};

let root: HTMLElement | null = null;

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

/** The test window's width, as the media queries of layout.ts see it. */
function viewport(px: number): void {
  (window as unknown as { happyDOM: { setViewport(v: { width: number; height: number }): void } }).happyDOM.setViewport({ width: px, height: 900 });
}

async function width(px: number): Promise<void> {
  viewport(px);
  window.dispatchEvent(new Event("resize"));
  await settle();
}

async function go(hash: string): Promise<void> {
  location.hash = hash;
  window.dispatchEvent(new Event("hashchange"));
  await settle();
}

async function mount(hash: string, px: number): Promise<HTMLElement> {
  location.hash = hash;
  viewport(px);
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<AppShell screens={screens} />, root);
  await settle();
  return root;
}

const one = (selector: string) => root!.querySelector<HTMLElement>(selector);
const shellLayout = () => one('[data-slot="app-shell"]')!.dataset.layout;
const field = () => one('input[aria-label="note"]') as HTMLInputElement;

beforeEach(() => {
  mounts = [];
  asked = [];
  sidebarFails = false;
});

afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ sessions: {}, sessionsLoaded: false, status: null });
  location.hash = "";
  vi.restoreAllMocks();
});

describe("the widths", () => {
  it("give a phone, a tablet and a laptop layout, and say where an open document sits", () => {
    expect([390, 767, 768, 844, 1023, 1024, 1440].map(layoutFor)).toEqual(["phone", "phone", "tablet", "tablet", "tablet", "laptop", "laptop"]);
    expect([390, 767, 768, 844, 1279, 1280, 1440].map(docModeFor)).toEqual(["cover", "cover", "over", "over", "over", "beside", "beside"]);
  });
});

describe("AppShell", () => {
  it("keeps the screen, with what is typed in it, while the sidebar and the tabs come and go with the width", async () => {
    await mount("#/", 390);
    expect(shellLayout()).toBe("phone");
    expect(one('[data-slot="sidebar"]')).toBeNull();
    expect(one('[data-slot="bottom-tabs"]')).not.toBeNull();
    // The screen is in the page's one main landmark; the tabs are beside it.
    expect(root!.querySelectorAll("main")).toHaveLength(1);
    expect(one("main")!.contains(field())).toBe(true);
    expect(one("main")!.contains(one('[data-slot="bottom-tabs"]'))).toBe(false);
    const first = field();
    typeInto(first, "typed on a phone");
    await settle();
    for (const [px, layout, state] of [
      [844, "tablet", "collapsed"],
      [1440, "laptop", "expanded"],
      [820, "tablet", "collapsed"],
    ] as const) {
      await width(px);
      expect(shellLayout()).toBe(layout);
      expect(one('[data-slot="sidebar"]')!.dataset.state).toBe(state);
      expect(one('[data-slot="sidebar"]')!.dataset.tab).toBe("sessions");
      expect(one('[data-slot="bottom-tabs"]')).toBeNull();
      expect(field(), `${px} px`).toBe(first);
      expect(field().value).toBe("typed on a phone");
    }
    await width(390);
    expect(one('[data-slot="sidebar"]')).toBeNull();
    expect(one('[data-slot="bottom-tabs"]')).not.toBeNull();
    expect(field()).toBe(first);
    expect(field().value).toBe("typed on a phone");
    // Built once, whatever the width did.
    expect(mounts).toEqual(["list"]);
  });

  it("keeps the screen under a document: hidden and out of reach on a phone, dimmed on a tablet, beside it on a laptop", async () => {
    await mount("#/s/a", 390);
    const first = field();
    typeInto(first, "typed before the document");
    await settle();
    await go(OPEN);
    const panel = () => one('[data-slot="doc-panel"]')!;
    const main = () => one("main")!;
    // A phone: the document is the page, with a back arrow; the screen stays, unseen and inert, and has no tabs.
    expect(panel().dataset.mode).toBe("cover");
    expect(panel().getAttribute("role")).toBe("dialog");
    expect(panel().getAttribute("aria-modal")).toBe("true");
    expect(one('[data-slot="doc-view"]')!.dataset.variant).toBe("screen");
    expect(one('[data-slot="doc-view"]')!.textContent).toContain(`${NS}:notes/plan.md`);
    expect(main().hasAttribute("inert")).toBe(true);
    expect(main().classList.contains("invisible")).toBe(true);
    expect(one('[data-slot="doc-backdrop"]')).toBeNull();
    expect(field()).toBe(first);
    // A tablet: a layer over the dimmed page; the sidebar cannot be used either.
    await width(900);
    expect(panel().dataset.mode).toBe("over");
    expect(panel().getAttribute("role")).toBe("dialog");
    expect(one('[data-slot="doc-view"]')!.dataset.variant).toBe("panel");
    expect(one('[data-slot="doc-backdrop"]')).not.toBeNull();
    expect(main().hasAttribute("inert")).toBe(true);
    expect(main().classList.contains("invisible")).toBe(false);
    expect(one('[data-slot="sidebar"]')!.hasAttribute("inert")).toBe(true);
    expect(one('[data-slot="sidebar"]')!.dataset.session).toBe("a");
    // A laptop: a column beside the screen; both can be used.
    await width(1440);
    expect(panel().dataset.mode).toBe("beside");
    expect(panel().getAttribute("role")).toBe("complementary");
    expect(panel().hasAttribute("aria-modal")).toBe(false);
    expect(one('[data-slot="doc-backdrop"]')).toBeNull();
    expect(main().hasAttribute("inert")).toBe(false);
    expect(one('[data-slot="sidebar"]')!.hasAttribute("inert")).toBe(false);
    // Closed, on a phone again: the same screen as before the document.
    await width(390);
    await go("#/s/a");
    expect(one('[data-slot="doc-panel"]')).toBeNull();
    expect(main().hasAttribute("inert")).toBe(false);
    expect(main().classList.contains("invisible")).toBe(false);
    expect(field()).toBe(first);
    expect(field().value).toBe("typed before the document");
    expect(mounts).toEqual(["chat a"]);
  });

  it("closes a document over the page on Escape and on a click outside it", async () => {
    await mount(OPEN, 900);
    expect(one('[data-slot="doc-panel"]')!.dataset.mode).toBe("over");
    // The focus is in the layer, so the key reaches it.
    expect(one('[data-slot="doc-panel"]')!.contains(document.activeElement)).toBe(true);
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
    await settle();
    expect(location.hash).toBe("#/s/a");
    expect(one('[data-slot="doc-panel"]')).toBeNull();
    await go(OPEN);
    one('[data-slot="doc-backdrop"]')!.click();
    await settle();
    expect(location.hash).toBe("#/s/a");
    // Beside the screen, a key pressed in the screen is the screen's: Escape there closes nothing.
    await width(1440);
    await go(OPEN);
    field().focus();
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
    await settle();
    expect(one('[data-slot="doc-panel"]')).not.toBeNull();
  });

  it("settles how a file's own route shows when the route is entered, not again when the width changes", async () => {
    // Entered where the sidebar shows: the file is a document over its folder, and stays one on a phone's width.
    await mount(`#/file/${NS}?path=docs%2Fplan.md`, 1440);
    expect(one("h1")!.textContent).toBe("folder docs");
    expect(one('[data-slot="doc-view"]')!.textContent).toContain(`${NS}:docs/plan.md`);
    expect(one('[data-slot="sidebar"]')!.dataset.tab).toBe("files");
    const folder = field();
    await width(390);
    expect(field()).toBe(folder);
    expect(one('[data-slot="doc-panel"]')!.dataset.mode).toBe("cover");
    expect(one('[data-slot="doc-view"]')!.querySelector("a")!.getAttribute("href")).toBe(`#/files/${NS}?path=docs`);
    // Entered on a phone: the whole file screen, which stays the screen when the phone is turned.
    await go(`#/file/${NS}?path=docs%2Fother.md`);
    expect(one("h1")!.textContent).toBe("file docs/other.md");
    expect(one('[data-slot="doc-panel"]')).toBeNull();
    const file = field();
    await width(844);
    expect(field()).toBe(file);
    expect(one("h1")!.textContent).toBe("file docs/other.md");
    expect(one('[data-slot="doc-panel"]')).toBeNull();
    // `full=1` is the file screen at any width.
    await go(`#/file/${NS}?path=docs%2Fplan.md&full=1`);
    expect(one("h1")!.textContent).toBe("file docs/plan.md");
    expect(one('[data-slot="doc-panel"]')).toBeNull();
    expect(mounts).toEqual(["folder docs", "file docs/other.md", "file docs/plan.md"]);
  });

  it("keeps an error thrown by a screen in the screen: the tabs, the sidebar and the next screen work", async () => {
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    await mount("#/broken", 390);
    expect(one('[data-slot="screen-error"]')!.textContent).toContain("This screen failed to show.");
    // A screen with tabs under it needs no link out; the tabs are there.
    expect(one('[data-slot="screen-error"] a')).toBeNull();
    expect([...one('[data-slot="bottom-tabs"]')!.querySelectorAll("a")].map((a) => a.getAttribute("href"))).toEqual(["#/", "#/files", "#/status", "#/more"]);
    await width(1024);
    expect(one('[data-slot="screen-error"]')).not.toBeNull();
    expect(one('[data-slot="sidebar"]')!.dataset.tab).toBe("status");
    await go("#/");
    expect(one('[data-slot="screen-error"]')).toBeNull();
    expect(one("h1")!.textContent).toBe("list");
  });

  it("puts plain links in the place of tabs or a sidebar that cannot render, and leaves the screen alone", async () => {
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    // A status without its list of guards: the count on the Status tab cannot be worked out, so the tabs throw.
    app.set({ status: { warnings: [] } as unknown as DeploymentStatus });
    await mount("#/", 390);
    const first = field();
    typeInto(first, "still here");
    await settle();
    expect(one('[data-slot="bottom-tabs"]')).toBeNull();
    const links = () => [...one('[data-slot="plain-nav"]')!.querySelectorAll("a")].map((a) => [a.getAttribute("aria-label"), a.getAttribute("href"), a.getAttribute("aria-current")]);
    expect(links()).toEqual([
      ["Sessions", "#/", "page"],
      ["Files", "#/files", null],
      ["Status", "#/status", null],
      ["More", "#/more", null],
    ]);
    expect(field()).toBe(first);
    expect(field().value).toBe("still here");
    app.set({ status: null });
    sidebarFails = true;
    await width(1440);
    expect(one('[data-slot="sidebar"]')).toBeNull();
    expect(links().map((l) => l[0])).toEqual(["Sessions", "Files", "Status", "More"]);
    expect(field()).toBe(first);
    expect(mounts).toEqual(["list"]);
  });
});
