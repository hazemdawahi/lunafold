// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { endOpening, holdOpening } from "../src/ui/opening.ts";

// When the opening of index.html ends, and how. What it looks like is in e2e/opening.spec.ts.

const opening = () => document.getElementById("opening");

beforeEach(() => {
  vi.useFakeTimers();
  document.documentElement.style.setProperty("--motion-enter", "240ms");
  document.documentElement.style.setProperty("--motion-moon", "700ms");
  document.body.innerHTML = '<div id="opening"><div class="lf-moon" style="opacity: 1"><i class="lf-shade"></i></div></div><div id="app"></div>';
  // happy-dom has no animations.
  Element.prototype.animate = vi.fn(() => ({ finished: new Promise(() => undefined) }) as unknown as Animation);
});
afterEach(() => {
  vi.useRealTimers();
  document.body.innerHTML = "";
  delete document.documentElement.dataset.landing;
});

describe("the opening", () => {
  it("fades over a screen without a moon, and is gone after its time", () => {
    endOpening();
    expect(opening()?.dataset.leaving).toBe("");
    vi.advanceTimersByTime(239);
    expect(opening()).not.toBeNull();
    vi.advanceTimersByTime(1);
    expect(opening()).toBeNull();
    // Once more is nothing.
    endOpening();
  });

  it("stays while a screen only waits, and ends with the last one that does", async () => {
    const [first, second] = [holdOpening(), holdOpening()];
    endOpening();
    first();
    await Promise.resolve();
    expect(opening()?.dataset.leaving).toBeUndefined();
    second();
    await Promise.resolve();
    expect(opening()?.dataset.leaving).toBe("");
  });

  it("is gone at once where its moon has not shown yet: a fast start just shows the screen", () => {
    opening()!.querySelector<HTMLElement>(".lf-moon")!.style.opacity = "0";
    endOpening();
    expect(opening()).toBeNull();
  });

  it("is gone at once with reduced motion", () => {
    vi.spyOn(window, "matchMedia").mockReturnValue({ matches: true } as MediaQueryList);
    endOpening();
    expect(opening()).toBeNull();
    vi.restoreAllMocks();
  });

  it("gives its moon to the first screen that has one in view", () => {
    document.getElementById("app")!.innerHTML = '<div data-slot="screen"><div data-slot="moon" id="hidden"></div><div data-slot="moon" id="place"></div></div>';
    const place = document.getElementById("place")!;
    place.getClientRects = () => [{}] as unknown as DOMRectList;
    place.getBoundingClientRect = () => ({ x: 200, y: 40, width: 92, height: 92 }) as DOMRect;
    document.getElementById("hidden")!.getClientRects = () => [] as unknown as DOMRectList;
    const moon = opening()!.querySelector<HTMLElement>(".lf-moon")!;
    moon.getBoundingClientRect = () => ({ x: 100, y: 300, width: 143, height: 143 }) as DOMRect;
    endOpening();
    expect(opening()).toBeNull();
    expect(document.documentElement.dataset.landing).toBe("");
    // From the middle of the one to the middle of the other, in the size of the first.
    const calls = vi.mocked(Element.prototype.animate).mock;
    const flight = calls.contexts.indexOf(place);
    expect(calls.calls[flight]![0]).toEqual([{ transform: `translate(${100 + 71.5 - 246}px, ${300 + 71.5 - 86}px) scale(${143 / 92})` }, { transform: "none" }]);
    expect((calls.calls[flight]![1] as KeyframeAnimationOptions).duration).toBe(700);
    expect(document.querySelector<HTMLElement>('[data-slot="screen"]')!.style.animation).toBe("none");
  });
});
