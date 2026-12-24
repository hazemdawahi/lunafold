// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { installMotion, motionBetween, type Motion } from "../src/ui/motion.ts";
import { href, parseHash, useRoute } from "../src/ui/router.ts";
import { render } from "./helpers/render.ts";

// The router's one store (src/ui/router.ts) and what moves between two screens (src/ui/motion.ts, D-411).

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
let root: HTMLElement | null = null;

function Where() {
  const r = useRoute();
  return <p>{href(r.parts, Object.fromEntries(r.query))}</p>;
}
function mount(): HTMLElement {
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<Where />, root);
  return root;
}
/** What a link does: the address changes, and the browser tells the page. */
function go(hash: string): void {
  location.hash = hash;
  window.dispatchEvent(new Event("hashchange"));
}

afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  location.hash = "";
  vi.unstubAllGlobals();
  Reflect.deleteProperty(document, "startViewTransition");
  delete document.documentElement.dataset.motion;
});

describe("useRoute", () => {
  it("puts the new address in the place of an old one before the first render, without an entry in the history", () => {
    location.hash = "#/more/passkeys";
    const entries = history.length;
    expect(mount().textContent).toBe("#/settings/passkeys");
    expect(location.hash).toBe("#/settings/passkeys");
    expect(history.length).toBe(entries);
    go("#/status");
    expect(root!.textContent).toBe("#/machines");
    expect(location.hash).toBe("#/machines");
  });

  it("draws the new screen while the browser waits for it", () => {
    mount();
    go(`#/files/${NS}?path=docs`);
    // No waiting for React's own time: a view transition takes its picture when the update returns.
    expect(root!.textContent).toBe(`#/files/${NS}?path=docs`);
  });

  it("reads an address that changed before anything listened", () => {
    location.hash = "#/projects";
    expect(mount().textContent).toBe("#/projects");
    render(null, root!);
    location.hash = "#/machines";
    render(<Where />, root!);
    expect(root!.textContent).toBe("#/machines");
  });
});

describe("motionBetween", () => {
  const cases: Array<[string, string, Motion]> = [
    ["#/", "#/projects", "fade"],
    ["#/projects", "#/p/prj_1", "forward"],
    ["#/p/prj_1", "#/projects", "back"],
    ["#/", "#/s/a", "forward"],
    ["#/s/a", "#/", "back"],
    ["#/s/a", "#/s/b", "fade"],
    ["#/settings", "#/settings/passkeys", "forward"],
    ["#/settings/passkeys", "#/settings", "back"],
    ["#/machines", "#/machines/hub", "forward"],
    [`#/files/${NS}`, `#/files/${NS}?path=docs`, "forward"],
    [`#/files/${NS}?path=docs/deep`, `#/files/${NS}?path=docs`, "back"],
    [`#/files/${NS}?path=docs`, `#/files/${NS}?path=photos`, "fade"],
    [`#/files/${NS}?path=docs`, `#/file/${NS}?path=docs/a.md`, "forward"],
    [`#/file/${NS}?path=a.md`, `#/edit/${NS}?path=a.md`, "forward"],
    // The two tabs of a project.
    ["#/p/prj_1", `#/files/${NS}?path=shop`, "fade"],
    // The same screen with something else open on it.
    ["#/s/a", `#/s/a?doc=${NS}:a.md`, "none"],
    [`#/files/${NS}`, `#/files/${NS}?show=locks`, "none"],
  ];
  it("goes forward to a deeper screen, back to a less deep one, and fades between places", () => {
    expect(cases.map(([a, b]) => [a, b, motionBetween(parseHash(a), parseHash(b))])).toEqual(cases);
  });
});

describe("a view transition", () => {
  let started: Array<{ motion: string | undefined; skip: ReturnType<typeof vi.fn>; finish: () => void }>;
  const query = (coarse: boolean, less = false) => vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("coarse") ? coarse : q.includes("reduced-motion") ? less : false, addEventListener: () => undefined, removeEventListener: () => undefined }));

  beforeEach(() => {
    started = [];
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      value: (update: () => void) => {
        const motion = document.documentElement.dataset.motion;
        update();
        let finish!: () => void;
        const finished = new Promise<void>((resolve) => (finish = resolve));
        const skip = vi.fn(finish);
        started.push({ motion, skip, finish });
        // As the browser does for one that is skipped.
        return { ready: Promise.reject(new DOMException("skipped", "AbortError")), finished, updateCallbackDone: Promise.resolve(), skipTransition: skip };
      },
    });
  });

  it("draws no screen that the owner left before the old one's picture was taken", () => {
    query(true);
    mount();
    let update = (): void => undefined;
    const transition = { ready: Promise.resolve(), finished: new Promise<void>(() => undefined), skipTransition: () => undefined };
    Object.defineProperty(document, "startViewTransition", { configurable: true, value: (draw: () => void) => ((update = draw), transition) });
    const before = root!.textContent;
    go("#/s/a");
    go("#/");
    update();
    expect(root!.textContent).toBe(before);
    go("#/s/a");
    update();
    expect(root!.textContent).toBe("#/s/a");
  });

  it("runs under a finger, named before the old screen's picture is taken, and leaves nothing behind", async () => {
    query(true);
    mount();
    go("#/projects");
    go("#/s/a");
    expect(started.map((t) => t.motion)).toEqual(["fade", "forward"]);
    expect(root!.textContent).toBe("#/s/a");
    // The end of the first one does not take the name of the second.
    started[0]!.finish();
    await Promise.resolve();
    expect(document.documentElement.dataset.motion).toBe("forward");
    started[1]!.finish();
    for (let i = 0; i < 5; i++) await Promise.resolve();
    expect(document.documentElement.dataset.motion).toBeUndefined();
  });

  it("ends at the first touch, so that the same tap lands on the new screen", () => {
    query(true);
    installMotion();
    mount();
    go("#/projects");
    window.dispatchEvent(new Event("pointerdown"));
    expect(started[0]!.skip).toHaveBeenCalledTimes(1);
  });

  it("does not run with a mouse, with reduced motion, for the same screen, or after a swipe that the system showed", () => {
    mount();
    query(false);
    go("#/projects");
    query(true, true);
    go("#/machines");
    query(true);
    go("#/machines?doc=x");
    window.dispatchEvent(Object.assign(new Event("popstate"), { hasUAVisualTransition: true }));
    go("#/");
    expect(started).toEqual([]);
    expect(root!.textContent).toBe("#/");
    // The next one is ours again.
    window.dispatchEvent(Object.assign(new Event("popstate"), { hasUAVisualTransition: false }));
    go("#/projects");
    expect(started).toHaveLength(1);
  });
});
