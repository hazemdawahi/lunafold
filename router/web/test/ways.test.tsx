// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { projectsOf } from "../src/state/projects.ts";
import { parseHash, screenKey } from "../src/ui/router.ts";
import { BackLink } from "../src/ui/shared/BackLink.tsx";
import { behindFile, folderRoute } from "../src/ui/shell/folders.ts";
import { NS, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";

// The ways of the page without sessions of our own (contracts/DECISIONS.md D-1060): one root, a back arrow on every other
// screen that leads to where the person came from, and one page for a project, which is its folder.

const project = { projectId: "prj_01", spaceId: NS, root: "apps/shop", kind: "repository", name: "shop", mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: 1 } as Project;
const hub = status({ spaces: [{ ...status().spaces[0]!, spaceId: NS, name: "dev" }] });

let root: HTMLElement;
beforeEach(() => {
  app.set({ ourSessions: false, status: hub, projects: { [NS]: [project] } });
  root = document.createElement("div");
  document.body.append(root);
});
afterEach(() => {
  render(null, root);
  root.remove();
  Reflect.deleteProperty(window, "navigation");
  vi.restoreAllMocks();
  location.hash = "";
  app.set({ ourSessions: true, status: null, projects: {} });
});

describe("the back arrow", () => {
  /** Stands on the last of these addresses, taps the arrow, and says what it did: steps back in the history, or an address. */
  function tap(hashes: string[], { width = 390, href = "#/projects", known = true } = {}): number | string | null {
    (window as unknown as { happyDOM: { setViewport(size: { width: number }): void } }).happyDOM.setViewport({ width });
    location.hash = hashes.at(-1)!;
    const url = (h: string) => new URL(h, location.href).href;
    Reflect.deleteProperty(window, "navigation");
    if (known) Object.defineProperty(window, "navigation", { configurable: true, value: { currentEntry: { index: hashes.length - 1 }, entries: () => hashes.map((h) => ({ url: url(h) })) } });
    const go = vi.spyOn(history, "go").mockImplementation(() => undefined);
    go.mockClear();
    render(<BackLink href={href} />, root);
    const e = new MouseEvent("click", { bubbles: true, cancelable: true });
    root.querySelector("a")!.dispatchEvent(e);
    if (!e.defaultPrevented) return null;
    return go.mock.calls.length > 0 ? go.mock.calls[0]![0]! : location.hash;
  }

  it("leads to the screen the person came from, whichever it is", () => {
    expect(tap(["#/", `#/files/${NS}?path=apps%2Fshop`])).toBe(-1);
    expect(tap(["#/", "#/projects", "#/p/prj_01"])).toBe(-1);
    expect(tap(["#/", "#/machines", "#/machines/hub"], { href: "#/settings" })).toBe(-1);
  });

  it("leads to the first screen from an address that was opened from outside", () => {
    expect(tap(["#/machines/hub"], { href: "#/machines" })).toBe("#/");
    // The page before it was not the app's.
    expect(tap(["/setup", "#/projects"])).toBe("#/");
  });

  it("goes past entries of the same screen: a project by its two addresses, and the files that were open beside it", () => {
    const folder = `#/files/${NS}?path=apps%2Fshop`;
    expect(tap(["#/", "#/p/prj_01", folder])).toBe(-2);
    const file = `#/file/${NS}?path=apps%2Fshop%2Fa.ts`;
    expect(tap(["#/", folder, file, folder], { width: 1440 })).toBe(-3);
    // On a phone the file was a screen of its own.
    expect(tap(["#/", folder, file, folder])).toBe(-1);
  });

  it("is a plain link where the browser does not tell its history", () => {
    expect(tap(["#/", "#/machines/hub"], { href: "#/machines", known: false })).toBeNull();
  });
});

describe("a project's address", () => {
  const projects = projectsOf(hub, {}, { [NS]: [project] });
  const key = (hash: string) => screenKey(folderRoute(parseHash(hash), projects));

  it("shows its folder, and one that nobody knows stays as it is", () => {
    expect(key("#/p/prj_01")).toBe(screenKey(parseHash(`#/files/${NS}?path=apps%2Fshop`)));
    expect(key("#/p/prj_gone")).toBe(screenKey(parseHash("#/p/prj_gone")));
    expect(key("#/machines")).toBe(screenKey(parseHash("#/machines")));
  });

  it("is the screen behind a file of its folder, and none is behind a file as the whole page", () => {
    const at = (hash: string) => screenKey(behindFile(parseHash(hash)));
    expect(at(`#/file/${NS}?path=apps%2Fshop%2Fa.ts`)).toBe(key("#/p/prj_01"));
    expect(at(`#/file/${NS}?path=a.ts`)).toBe(screenKey(parseHash(`#/files/${NS}`)));
    const whole = `#/file/${NS}?path=a.ts&full=1`;
    expect(at(whole)).toBe(screenKey(parseHash(whole)));
  });
});
