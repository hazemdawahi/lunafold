// @vitest-environment happy-dom
import { flushSync } from "react-dom";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setFetch } from "../src/api/http.ts";
import { D, type ViewerWelcomeMsg } from "../src/contract.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app, filesChanged, signedOut } from "../src/state/app.ts";
import { useKept } from "../src/state/kept.ts";
import { machinesOf } from "../src/state/machines.ts";
import { useFolder } from "../src/ui/files/useFolder.ts";
import { SessionLine } from "../src/ui/home/Tree.tsx";
import { useKeptScroll, useOffline, useSlow } from "../src/ui/hooks.ts";
import { ToastLine } from "../src/ui/kit.tsx";
import { fits } from "../src/ui/projects/SearchDialog.tsx";
import { cameFrom, BackLink } from "../src/ui/shared/BackLink.tsx";
import { OfflineLine, Sentence } from "../src/ui/shared/Lines.tsx";
import { Loaded } from "../src/ui/shared/Loaded.tsx";
import { RequestWords, useRequest } from "../src/ui/shared/RequestWords.tsx";
import { Shape } from "../src/ui/shared/Skeletons.tsx";
import { UnlockButton } from "../src/ui/shared/UnlockButton.tsx";
import { goesAway } from "../src/ui/sheetDrag.ts";
import { json } from "./helpers/fakeRouter.ts";
import { byId, device, NS, serverDevice, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The shared parts of the screens (src/ui/shared/) that hold without a browser's layout; e2e/ has the rest.

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  signedOut();
  app.set({ auth: "unknown", toasts: [], stepUpAt: null });
  Reflect.deleteProperty(window, "navigation");
  vi.useRealTimers();
  vi.restoreAllMocks();
});
function show(node: React.ReactNode): HTMLElement {
  if (!root) {
    root = document.createElement("div");
    document.body.appendChild(root);
  }
  render(node, root);
  return root;
}
const settle = async () => {
  for (let i = 0; i < 10; i++) await flush();
};
const later = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));
const buttons = () => [...root!.querySelectorAll("button")];

describe("Sentence", () => {
  it("sets a command between backticks as code, spells hidden characters out, and reads left to right with any name", () => {
    const el = show(<Sentence text={"On ‮box, run `lunafold review`."} />);
    expect(el.textContent).toBe("On U+202Ebox, run lunafold review.");
    expect(el.querySelector("code")!.textContent).toBe("lunafold review");
    expect([...el.querySelectorAll(".remote")].map((n) => n.getAttribute("dir"))).toEqual(["ltr", "ltr"]);
  });

  it("lets a long command break between its words, and nowhere else", () => {
    const el = show(<Sentence text={"On your computer, run `lunafold agent login claude --on user@server`."} />);
    const words = [...el.querySelectorAll("code > span")];
    expect(words.map((w) => w.textContent)).toEqual(["lunafold", "agent", "login", "claude", "--on", "user@server"]);
    expect(words.every((w) => w.classList.contains("whitespace-nowrap"))).toBe(true);
    expect(el.querySelector("code")!.className).not.toContain("nowrap");
  });
});

describe("search", () => {
  it("fits by whole parts of a name, the start of it first, and by the project; never by a row's id", () => {
    const order = (typed: string, ...rows: Array<[string, string[]?]>) => rows.map(([value, words]) => fits(value, typed, words)).map((n) => Math.round(n * 10));
    expect(order("air", ["a1i2r3 Write a README for the CLI"], ["x MacBook Air"], ["x Airport codes"], ["x Repair the pump"])).toEqual([0, 8, 10, 5]);
    expect(order("shop search", ["x Speed up the product search", ["shop"]], ["x Search the shop"], ["x Search", ["lunafold"]])).toEqual([2, 8, 0]);
    expect(order("", ["x Anything"])).toEqual([10]);
  });
});

describe("BackLink", () => {
  const entries = (index: number, ...hashes: string[]) =>
    Object.defineProperty(window, "navigation", { configurable: true, value: { currentEntry: { index }, entries: () => hashes.map((h) => ({ url: new URL(h, location.href).href })) } });

  it("goes back in the history when the entry before is its target, and follows its link otherwise", () => {
    entries(1, "#/projects", "#/s/a");
    expect([cameFrom("#/projects"), cameFrom("#/")]).toEqual([true, false]);
    // The app starts at `/`: that is Home, as `#/` is.
    entries(1, location.pathname, "#/s/a");
    expect([cameFrom("#/"), cameFrom("#/projects")]).toEqual([true, false]);
    entries(0, "#/s/a");
    expect(cameFrom("#/")).toBe(false);
    Reflect.deleteProperty(window, "navigation");
    expect(cameFrom("#/")).toBe(false);
    const back = vi.spyOn(history, "back").mockImplementation(() => undefined);
    entries(1, "#/projects", "#/s/a");
    const link = show(<BackLink href="#/projects" />).querySelector("a")!;
    const click = (init: MouseEventInit = {}) => {
      const e = new MouseEvent("click", { bubbles: true, cancelable: true, ...init });
      link.dispatchEvent(e);
      return e.defaultPrevented;
    };
    expect(click()).toBe(true);
    // A new tab is the browser's.
    expect(click({ metaKey: true })).toBe(false);
    expect(back).toHaveBeenCalledTimes(1);
  });
});

describe("RequestWords", () => {
  function Card({ command }: { command: string }) {
    const request = useRequest({ title: "Run it", rawInput: { command, timeout: 5 } }, 8);
    return (
      <>
        <RequestWords request={request} />
        {request.folded ? <button onClick={request.showAll}>Show all {request.lines} lines</button> : <button>Allow</button>}
      </>
    );
  }
  const long = Array.from({ length: 30 }, (_, i) => `echo ${i}`).join("\n");

  it("offers Allow only once everything is in view", () => {
    show(<Card command="ls" />);
    expect(buttons().map((b) => b.textContent)).toEqual(["Allow"]);
    show(<Card command={long} key="long" />);
    // Nothing is taken out of the page: it is only folded, and says how much there is.
    expect(root!.querySelector('[data-slot="request-box"]')!.textContent).toBe(long);
    expect(buttons().map((b) => b.textContent)).toEqual(["Show all 31 lines"]);
    flushSync(() => buttons()[0]!.click());
    expect(buttons().map((b) => b.textContent)).toEqual(["Allow"]);
    expect(root!.querySelector("[data-folded]")).toBeNull();
    // One line that fills the box counts as many.
    show(<Card command={"x".repeat(3000)} key="wide" />);
    expect(buttons().map((b) => b.textContent)).toEqual(["Show all 2 lines"]);
  });

  it("tells the lines of a change apart without their colour, as the session does", () => {
    function Edit() {
      return <RequestWords request={useRequest({ title: "Edit a.ts", kind: "edit", rawInput: { file_path: "/src/a.ts", old_string: "a\nb", new_string: "a\nB" } }, 8)} />;
    }
    show(<Edit />);
    expect([...root!.querySelectorAll("[data-kind]")].map((row) => [...row.children].map((el) => el.textContent).concat(row.lastElementChild!.tagName))).toEqual([
      ["", "a", "SPAN"],
      ["−", "b", "DEL"],
      ["+", "B", "INS"],
    ]);
  });
});

describe("a list that is kept", () => {
  it("shows its last answer at once when it is opened again, and asks behind it", async () => {
    let n = 0;
    let arrive: Array<(v: string) => void> = [];
    const load = () => new Promise<string>((resolve) => (n++, arrive.push(resolve)));
    function List({ id }: { id: string }) {
      const res = useKept(`test:${id}`, load);
      return <p>{`${res.data ?? "none"} ${res.refreshing ? "asking" : "fresh"}`}</p>;
    }
    show(<List id="a" />);
    expect(root!.textContent).toBe("none asking");
    await settle();
    arrive[0]!("first");
    await settle();
    expect(root!.textContent).toBe("first fresh");
    render(null, root!);
    show(<List id="a" />);
    expect(root!.textContent).toBe("first asking");
    await settle();
    // Another list in the same place: never the old one's answer, whichever comes last.
    show(<List id="b" />);
    expect(root!.textContent).toBe("none asking");
    await settle();
    arrive[2]!("other");
    arrive[1]!("late");
    await settle();
    expect(root!.textContent).toBe("other fresh");
    expect(n).toBe(3);
    // Signed out: nothing of it stays.
    signedOut();
    await settle();
    expect(root!.textContent).toBe("none fresh");
  });

  it("shows an answer although a later question is on its way, and drops only one that is older than what shows", async () => {
    const arrive: Array<(v: string) => void> = [];
    const load = () => new Promise<string>((resolve) => arrive.push(resolve));
    let ask!: () => void;
    function List() {
      const res = useKept("test:later", load);
      ask = res.reload;
      return <p>{`${res.data ?? "none"} ${res.refreshing ? "asking" : "fresh"}`}</p>;
    }
    show(<List />);
    await settle();
    ask();
    await settle();
    expect(arrive).toHaveLength(2);
    // On a slow line the first answer is there seconds before the second one.
    arrive[0]!("first");
    await settle();
    expect(root!.textContent).toBe("first asking");
    ask();
    await settle();
    arrive[2]!("third");
    await settle();
    expect(root!.textContent).toBe("third asking");
    arrive[1]!("second");
    await settle();
    expect(root!.textContent).toBe("third fresh");
  });

  it("asks for an open folder once more only when the hub tells of a change that its list does not have", async () => {
    // Only the page's own waits stand still: an answer is read in turns of the real loop.
    const turn = setTimeout;
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    let asked = 0;
    let answer: Array<(r: Response) => void> = [];
    setFetch(async (url) => {
      if (!url.includes("/entries")) return json(200, {});
      asked++;
      return new Promise<Response>((r) => answer.push(r));
    });
    const list = (asOfSeq: number) => json(200, { dir: {}, entries: [{ path: "docs/a.md", kind: "file", version: 1, size: 1, etag: '"a"' }], locks: [], nextCursor: null, asOfSeq });
    const settled = async (ms = 0) => {
      vi.advanceTimersByTime(ms);
      for (let i = 0; i < 10; i++) await new Promise<void>((r) => void turn(r, 0));
    };
    function Folder() {
      const { page } = useFolder(NS, "docs");
      return <p>{page ? page.entries.map((e) => e.path).join() : "waits"}</p>;
    }
    show(<Folder />);
    await settled();
    expect(asked).toBe(1);
    // The hub's first word after the subscription is the head that the list on its way was read at.
    filesChanged.emit({ namespace: NS, seq: 7 });
    await settled(1000);
    expect(asked).toBe(1);
    answer.pop()!(list(7));
    await settled(1000);
    expect([root!.textContent, asked]).toEqual(["docs/a.md", 1]);
    // A change after it is news, one the list has already is none.
    filesChanged.emit({ namespace: NS, seq: 6 });
    await settled(1000);
    expect(asked).toBe(1);
    filesChanged.emit({ namespace: NS, seq: 8 });
    await settled(1000);
    expect([root!.textContent, asked]).toEqual(["docs/a.md", 2]);
    // News that comes while a list is on its way counts once that list is there without it.
    filesChanged.emit({ namespace: NS, seq: 9 });
    await settled(1000);
    expect(asked).toBe(2);
    answer.pop()!(list(8));
    await settled(1000);
    expect(asked).toBe(3);
    answer = [];
  });
});

describe("waiting", () => {
  it("goes on where the shape before it was, when one shape takes the place of another", async () => {
    const since = () => parseInt(root!.querySelector<HTMLElement>("[aria-hidden]")!.style.getPropertyValue("--lf-since") || "0", 10);
    show(<Shape key="code">screen</Shape>);
    expect(since()).toBe(0);
    await later(150);
    // The screen's code is there, and its own shape stands in the same place: it does not fade in anew.
    show(<Shape key="data">list</Shape>);
    expect(since()).toBeLessThanOrEqual(-140);
    show(<p>there</p>);
    await later(80);
    // Something that waits later begins by itself.
    show(<Shape key="other">other</Shape>);
    expect(since()).toBe(0);
  });

  it("says what it waits for only after its time, and fades in only what replaces a skeleton that was seen", async () => {
    function Wait({ on }: { on: boolean }) {
      return <p>{useSlow(on, 60) ? "slow" : "quiet"}</p>;
    }
    show(<Wait on />);
    await later(10);
    expect(root!.textContent).toBe("quiet");
    await later(90);
    expect(root!.textContent).toBe("slow");
    show(<Wait on={false} />);
    expect(root!.textContent).toBe("quiet");
    const list = (loading: boolean, key: string) => (
      <Loaded key={key} loading={loading} skeleton={<i>…</i>}>
        <b>there</b>
      </Loaded>
    );
    const faded = () => root!.querySelector('[data-slot="loaded"]')!.classList.contains("appear");
    show(list(true, "fast"));
    await later(10);
    show(list(false, "fast"));
    expect([root!.textContent, faded()]).toEqual(["there", false]);
    show(list(true, "slow"));
    await later(180);
    show(list(false, "slow"));
    expect(faded()).toBe(true);
    // A short wait that follows another one in the same place is one with it.
    show(<Shape key="hub">the hub</Shape>);
    await later(150);
    show(list(true, "second"));
    show(list(false, "second"));
    expect(faded()).toBe(true);
  });
});

describe("the hub is away", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    Reflect.deleteProperty(HTMLElement.prototype, "offsetHeight");
  });

  it("says so after 2 s once a request has failed, by one clock: a screen that opens meanwhile has the line from its start, and nothing moves on it", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    const moved: Array<[string, string]> = [];
    Object.defineProperty(HTMLElement.prototype, "offsetHeight", { configurable: true, get: () => 32 });
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    function Screen({ name }: { name: string }) {
      return (
        <>
          <OfflineLine />
          <div data-slot="page-scroll">
            <div
              ref={(el) => {
                if (el) el.animate = ((frames: Array<{ translate: string }>) => moved.push([name, frames[0]!.translate])) as unknown as HTMLElement["animate"];
              }}
            >
              {name}
            </div>
          </div>
        </>
      );
    }
    // The shell stays while the screens in it change, and asks too.
    function Shell({ name }: { name: string }) {
      return <main data-still={useOffline() || undefined}>{<Screen key={name} name={name} />}</main>;
    }
    const line = () => root!.querySelector('[data-slot="offline-line"]');
    const pass = async (ms: number) => {
      vi.advanceTimersByTime(ms);
      for (let i = 0; i < 5; i++) await Promise.resolve();
    };
    const there = { kind: "open", welcome: {} as ViewerWelcomeMsg } as const;
    app.set({ auth: "signed_in", heardAt: Date.now(), conn: there });
    show(<Shell name="machines" />);
    app.set({ conn: { kind: "connecting" }, unreached: true });
    await pass(D.webSlowAfterMs - 1);
    expect(line()).toBeNull();
    // It comes, and what is under it slides down from where it was.
    await pass(1);
    expect(line()!.textContent).toMatch(/^Offline\. This is how it was at .+\.Try again$/);
    expect(moved).toEqual([["machines", "0px -32px"]]);
    // Another screen: the line at once, in its place from the start.
    show(<Shell name="projects" />);
    expect(line()).not.toBeNull();
    expect(moved.filter(([name]) => name === "projects")).toEqual([]);
    // The hub is back a moment later: the line stands for a second, then it goes, and what was under it slides up.
    moved.length = 0;
    await pass(400);
    app.set({ conn: there, unreached: false });
    await pass(599);
    expect(line()).not.toBeNull();
    await pass(1);
    expect(line()).toBeNull();
    expect(moved).toEqual([["projects", "0px 32px"]]);
    // A short cut is none.
    app.set({ conn: { kind: "connecting" }, unreached: true });
    await pass(D.webSlowAfterMs / 2);
    app.set({ conn: there, unreached: false });
    await pass(D.webSlowAfterMs);
    expect(line()).toBeNull();
  });

  it("does not call a slow net offline: the live connection may take 8 s while requests get through, and what is old says so meanwhile", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    const line = () => root!.querySelector('[data-slot="offline-line"]')?.textContent ?? null;
    const pass = async (ms: number) => {
      vi.advanceTimersByTime(ms);
      for (let i = 0; i < 5; i++) await Promise.resolve();
    };
    app.set({ auth: "signed_in", heardAt: Date.now(), conn: { kind: "connecting" }, unreached: false, stale: false });
    show(<OfflineLine />);
    await pass(D.webOfflineAfterMs - 1);
    expect(line()).toBeNull();
    await pass(1);
    expect(line()).toMatch(/^Offline\. This is how it was at/);
    render(null, root!);
    // With the copy of last time on the screen it says after 2 s why nothing changes yet, without a button.
    app.set({ stale: true });
    show(<OfflineLine />);
    await pass(D.webSlowAfterMs - 1);
    expect(line()).toBeNull();
    await pass(1);
    expect(line()).toBe("Your hub is slow to answer.");
    await pass(D.webOfflineAfterMs - D.webSlowAfterMs);
    expect(line()).toMatch(/^Offline\./);
    app.set({ stale: false, unreached: false });
  });
});

describe("the place in a list", () => {
  it("is put back when the list is long enough for it", () => {
    function List({ id, rows }: { id: string; rows: number }) {
      const ref = useKeptScroll(id);
      return (
        <div
          ref={(el) => {
            ref.current = el;
            if (el) Object.defineProperties(el, { scrollHeight: { configurable: true, value: rows * 60 }, clientHeight: { configurable: true, value: 600 } });
          }}
          data-list
        />
      );
    }
    const list = () => root!.querySelector<HTMLElement>("[data-list]")!;
    show(<List id="places" rows={50} />);
    list().scrollTop = 900;
    list().dispatchEvent(new Event("scroll"));
    render(null, root!);
    // Its rows are still on their way: nowhere to go yet.
    show(<List id="places" rows={3} />);
    expect(list().scrollTop).toBe(0);
    show(<List id="places" rows={50} />);
    expect(list().scrollTop).toBe(900);
    show(<List id="another" rows={50} key="another" />);
    expect(list().scrollTop).toBe(0);
  });
});

describe("a sheet that is pulled down", () => {
  it("goes away past a quarter of its height or on a flick, and stays otherwise", () => {
    expect([goesAway(120, 400, 0), goesAway(90, 400, 0.1), goesAway(30, 400, 0.9), goesAway(-40, 400, 2), goesAway(0, 400, 0)]).toEqual([true, false, true, false, false]);
  });
});

describe("a toast with something to undo", () => {
  it("has one button that takes taps, runs once and takes the toast away", () => {
    let undone = 0;
    const t = { id: 7, kind: "success" as const, text: "Archived.", action: { label: "Undo", run: () => undone++ } };
    app.set({ toasts: [t] });
    show(<ToastLine toast={t} />);
    const [undo] = buttons();
    expect([undo!.textContent, undo!.classList.contains("pointer-events-auto")]).toEqual(["Undo", true]);
    undo!.click();
    expect([undone, app.get().toasts]).toEqual([1, []]);
    show(<ToastLine toast={{ id: 8, kind: "info", text: "Saved." }} />);
    expect(buttons()).toEqual([]);
  });
});

describe("UnlockButton", () => {
  // The button downloads the passkey code by itself: it is there before the test counts on it.
  beforeAll(async () => void (await import("../src/auth/passkeys.ts")));

  it("names the device's unlock, asks for it with its own tap, and does its work once the owner is there", async () => {
    vi.spyOn(navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 (iPhone; CPU iPhone OS 27_2 like Mac OS X)");
    const asked: string[] = [];
    Object.defineProperty(window, "PublicKeyCredential", { configurable: true, value: class {} });
    Object.defineProperty(navigator, "credentials", {
      configurable: true,
      value: {
        get: async () => {
          asked.push("prompt");
          return { id: "AA", rawId: new ArrayBuffer(1), type: "public-key", response: { clientDataJSON: new ArrayBuffer(1), authenticatorData: new ArrayBuffer(1), signature: new ArrayBuffer(1) }, getClientExtensionResults: () => ({}) };
        },
      },
    });
    setFetch(async (url) => {
      asked.push(url.replace("/v1/auth/login/", ""));
      return url.endsWith("options") ? json(200, { ceremonyId: "c", optionsJSON: { challenge: "AA", allowCredentials: [] } }) : json(200, { webSession: { stepUpAt: serverClock.now() } });
    });
    let done = 0;
    show(<UnlockButton reason="Trust a folder" verb="Trust" run={async () => void done++} />);
    await settle();
    // The options are there before the tap: Safari runs a passkey only close to one.
    expect([buttons()[0]!.textContent, asked]).toEqual(["Trust with Face ID", ["options"]]);
    buttons()[0]!.click();
    await settle();
    expect([asked, done]).toEqual([["options", "prompt", "verify"], 1]);
    // Unlocked a moment ago: the next tap does the work.
    buttons()[0]!.click();
    await settle();
    expect([asked.length, done]).toEqual([3, 2]);
  });
});

describe("a session's row", () => {
  const away = machinesOf(status({ devices: [device(), serverDevice()] }));
  const there = machinesOf(status({ devices: [device({ presence: "online" }), serverDevice()] }));
  const row = (patch: Parameters<typeof session>[0] = {}, machines = away) => {
    show(
      <ul>
        <SessionLine s={session({ sessionId: "a", title: "Price page", lastActivityAt: 1000, ...patch })} machines={machines} now={1000} />
      </ul>,
    );
    return ["row-now", "row-where"].map((slot) => root!.querySelector(`[data-slot="${slot}"]`)?.textContent ?? null);
  };

  it("says what a session does now and where, and has its machine as a pick while it can move, done or not", () => {
    app.set({ sessions: byId() });
    expect(row()).toEqual(["Done just now", "build-box"]);
    expect([root!.querySelector("a")!.getAttribute("href"), root!.querySelector("a")!.textContent]).toEqual(["#/s/a", "Price page"]);
    const machine = () => buttons().map((b) => [b.getAttribute("aria-label"), b.textContent]);
    // The next message of one that is done can start on another machine.
    expect(row({}, there)).toEqual(["Done just now", null]);
    expect(machine()).toEqual([["Machine: build-box", "build-box"]]);
    expect(row({ state: "running" }, there)).toEqual(["Working", null]);
    expect(machine()).toEqual([["Machine: build-box", "build-box"]]);
    // No other machine is on: this one is a word, never a button that does nothing.
    expect(row({ state: "running" })).toEqual(["Working", "build-box"]);
    expect(buttons()).toEqual([]);
    // No machine has it: none is named.
    expect(row({ where: "none", runnerDeviceId: null, lastHolderDeviceId: null })).toEqual(["Done just now", null]);
  });
});
