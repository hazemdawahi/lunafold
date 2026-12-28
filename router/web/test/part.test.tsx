// @vitest-environment happy-dom
import type { ComponentType } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { app } from "../src/state/app.ts";
import { part } from "../src/ui/shell/part.tsx";
import { ScreenBoundary } from "../src/ui/shell/ScreenBoundary.tsx";
import { render } from "./helpers/render.ts";

// A part of the page that is downloaded when it first shows (src/ui/shell/part.tsx): what stands in its place, a download
// that gets lost, and a hub that is away. That a browser asks again for a lost file is in e2e/ways.spec.ts.

const Waiting = () => <i>waiting</i>;
/** The part that comes. */
const There = { There: () => <b>there</b> };
const LOST = () => Promise.reject(new TypeError("Failed to fetch dynamically imported module"));
/** What the answer to each download is, the last one for all that follow; `asked` counts them. */
function downloads(...answers: Array<() => Promise<typeof There>>) {
  const seen = { asked: 0, load: () => answers[Math.min(seen.asked++, answers.length - 1)]!() };
  return seen;
}
const came = () => Promise.resolve(There);

let root: HTMLElement;
/** Each value of `route` is another showing of the part, as in the page (AppShell.tsx). */
const show = (Part: ComponentType<object>, route = "#/files") =>
  render(
    <>
      <nav>tabs</nav>
      <ScreenBoundary resetKey={route}>
        <Part />
      </ScreenBoundary>
    </>,
    root,
  );
const shown = () => root.querySelector("i, b, [role=alert] .type-title")?.textContent;
const after = (ms: number) => vi.advanceTimersByTimeAsync(ms);

beforeEach(() => {
  vi.useFakeTimers();
  // React reports what a boundary caught on the console.
  vi.spyOn(console, "error").mockImplementation(() => undefined);
  root = document.createElement("div");
  document.body.append(root);
});
afterEach(() => {
  render(null, root);
  root.remove();
  app.set({ auth: "unknown" });
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("part", () => {
  it("shows its stand-in until its code is there, and nothing in between once it was loaded ahead", async () => {
    let arrive!: (m: { Hello: (p: { name: string }) => React.ReactNode }) => void;
    let loads = 0;
    const Hello = part(
      () => {
        loads++;
        return new Promise<{ Hello: (p: { name: string }) => React.ReactNode }>((resolve) => (arrive = resolve));
      },
      (m) => m.Hello,
      Waiting,
    );
    render(<Hello name="a" />, root);
    expect(root.textContent).toBe("waiting");
    arrive({ Hello: ({ name }) => <b>hello {name}</b> });
    await after(0);
    expect(root.textContent).toBe("hello a");
    // Shown again elsewhere: no second download and no stand-in.
    render(null, root);
    render(<Hello name="b" />, root);
    expect(root.textContent).toBe("hello b");
    expect(loads).toBe(1);
    // Loaded before it is shown (the route at start-up): there from the first render.
    const Early = part(came, (m) => m.There, Waiting);
    void Early.preload();
    await after(0);
    render(null, root);
    show(Early);
    expect(shown()).toBe("there");
  });

  it("tries a download that got lost once more, and nobody hears of it", async () => {
    const d = downloads(LOST, came);
    const Late = part(d.load, (m) => m.There, Waiting);
    show(Late);
    await after(1999);
    expect([shown(), d.asked]).toEqual(["waiting", 1]);
    await after(1);
    expect([shown(), d.asked]).toEqual(["there", 2]);
  });

  it("does so for one that is loaded ahead too, and says that it is there only when it is", async () => {
    const d = downloads(LOST, came);
    const Ahead = part(d.load, (m) => m.There, Waiting);
    let ended = false;
    void Ahead.preload().then(() => (ended = true));
    await after(1999);
    expect([ended, d.asked]).toEqual([false, 1]);
    await after(1);
    expect([ended, d.asked]).toEqual([true, 2]);
    show(Ahead);
    expect(shown()).toBe("there");
  });

  it("gives one that got lost twice to the boundary around it, and tries again when the part is shown anew", async () => {
    const d = downloads(LOST, LOST, came);
    const Flaky = part(d.load, (m) => m.There, Waiting);
    show(Flaky);
    await after(2000);
    expect(shown()).toBe("This screen failed to show.");
    expect(root.querySelector("nav")!.textContent).toBe("tabs");
    // The same showing does not ask again on its own.
    show(Flaky);
    await after(10_000);
    expect([shown(), d.asked]).toEqual(["This screen failed to show.", 2]);
    // Another route and the part is shown anew: the download is tried again.
    show(Flaky, "#/files/again");
    expect(shown()).toBe("waiting");
    await after(0);
    expect([shown(), d.asked]).toEqual(["there", 3]);
  });

  it("keeps the stand-in while the hub is away, and goes on by itself when it is back", async () => {
    const d = downloads(LOST, LOST, LOST, came);
    const Late = part(d.load, (m) => m.There, Waiting);
    app.set({ auth: "offline" });
    show(Late);
    await after(5000);
    expect([shown(), d.asked]).toEqual(["waiting", 3]);
    app.set({ auth: "signed_in" });
    await after(1000);
    expect([shown(), d.asked]).toEqual(["there", 4]);
  });

  it("is no fault when the page hears only after the first loss that its hub is away", async () => {
    const d = downloads(LOST, LOST, came);
    const Late = part(d.load, (m) => m.There, Waiting);
    show(Late);
    await after(500);
    app.set({ auth: "offline" });
    await after(3000);
    expect([shown(), d.asked]).toEqual(["waiting", 2]);
    app.set({ auth: "signed_in" });
    await after(500);
    expect([shown(), d.asked]).toEqual(["there", 3]);
  });

  it("is no fault either when the hub seems to be back a moment too early", async () => {
    const d = downloads(LOST, LOST, LOST, came);
    const Late = part(d.load, (m) => m.There, Waiting);
    show(Late);
    app.set({ auth: "offline" });
    await after(2000);
    expect([shown(), d.asked]).toEqual(["waiting", 2]);
    app.set({ auth: "signed_in" });
    await after(2000);
    expect([shown(), d.asked]).toEqual(["waiting", 3]);
    await after(2000);
    expect([shown(), d.asked]).toEqual(["there", 4]);
  });
});
