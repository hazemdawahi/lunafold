// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import { fitTo, installKeyboard, takesText } from "../src/ui/keyboard.ts";

// The phone's keyboard (src/ui/keyboard.ts, D-411): what the page fits in, from the visual viewport.

const view = (height: number, top = 0, scale = 1) => ({ width: 390, height, top, scale });

describe("fitTo", () => {
  it("fits the page to what is in view while a field has the focus, and says when the keyboard is up", () => {
    expect(fitTo(view(410), 750, true)).toEqual({ height: 410, top: 0, keyboard: true });
    // Safari moved the page up to show the field.
    expect(fitTo(view(410, 120.4), 750, true)).toEqual({ height: 410, top: 120, keyboard: true });
    // A bar over the keys of a real keyboard: the page ends above it, and the tabs stay.
    expect(fitTo(view(695), 750, true)).toEqual({ height: 695, top: 0, keyboard: false });
  });

  it("leaves the page alone without a field, and while it is zoomed", () => {
    expect(fitTo(view(410), 750, false)).toBeNull();
    expect(fitTo(view(300, 0, 2.5), 750, true)).toBeNull();
  });
});

describe("takesText", () => {
  it("knows the fields that raise a keyboard", () => {
    const el = (html: string) => {
      const d = document.createElement("div");
      d.innerHTML = html;
      return d.firstElementChild;
    };
    expect(["<input>", '<input type="search">', "<textarea></textarea>"].map((h) => takesText(el(h)))).toEqual([true, true, true]);
    expect(['<input type="checkbox">', '<input type="file">', "<input readonly>", "<textarea disabled></textarea>", "<button></button>"].map((h) => takesText(el(h)))).toEqual([false, false, false, false, false]);
    expect(takesText(null)).toBe(false);
  });
});

describe("installKeyboard", () => {
  let stop: (() => void) | null = null;
  afterEach(() => {
    stop?.();
    stop = null;
    document.body.innerHTML = "";
    vi.unstubAllGlobals();
  });
  const frame = () => new Promise<void>((r) => requestAnimationFrame(() => r()));
  const root = document.documentElement;
  const now = () => [root.style.getPropertyValue("--app-height"), root.style.getPropertyValue("--app-top"), root.dataset.keyboard];

  it("says it to the style sheet while the keyboard is up, and takes it back", async () => {
    const vv = Object.assign(new EventTarget(), { width: 390, height: 750, offsetTop: 0, scale: 1 });
    vi.stubGlobal("visualViewport", vv);
    vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("coarse") }));
    stop = installKeyboard();
    const field = document.createElement("textarea");
    document.body.appendChild(field);
    field.focus();
    await frame();
    expect(now()).toEqual(["750px", "0px", undefined]);
    Object.assign(vv, { height: 420, offsetTop: 60 });
    vv.dispatchEvent(new Event("resize"));
    await frame();
    expect(now()).toEqual(["420px", "60px", "open"]);
    // Closed by the phone's own key: the field keeps the focus.
    Object.assign(vv, { height: 750, offsetTop: 0 });
    vv.dispatchEvent(new Event("resize"));
    await frame();
    expect(now()).toEqual(["750px", "0px", undefined]);
    field.blur();
    await frame();
    expect(now()).toEqual(["", "", undefined]);
  });
});
