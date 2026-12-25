// @vitest-environment happy-dom
import { flushSync } from "react-dom";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { D, type DeploymentStatus, type SessionRequest, type SessionSummary } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { modeLabel } from "../src/state/agentMode.ts";
import { app, signedOut, type NewSessionAt } from "../src/state/app.ts";
import { Attachments } from "../src/state/attach.ts";
import { firstWordsOf, noteFirstWords } from "../src/state/firstWords.ts";
import { machinesOf, type Machine } from "../src/state/machines.ts";
import { draftAgain, forgetDraft, keepDraft, keepFor, lastDraft } from "../src/state/startDraft.ts";
import type { Starting } from "../src/state/starting.ts";
import { ProjectList } from "../src/ui/sessions/FolderPicker.tsx";
import { NewSession } from "../src/ui/sessions/NewSession.tsx";
import { NewSessionSheet } from "../src/ui/sessions/NewSessionSheet.tsx";
import { NewSessionWaiting } from "../src/ui/sessions/NewSessionWaiting.tsx";
import { StartingView } from "../src/ui/sessions/StartingView.tsx";
import { part } from "../src/ui/shell/part.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, NS, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// New session in parts (src/ui/sessions): what the form says before a start, the folders one can work in, what a start
// says while it waits, the words that are kept, the mode it starts in, a folder's question that opened by itself, and its
// stand-in before its code is there. e2e/new-session*.ts has the whole of it in a browser.

let root: HTMLElement;
beforeAll(async () => {
  await import("../src/ui/shell/parts/popover.ts");
});
beforeEach(() => {
  root = document.body.appendChild(document.createElement("div"));
  setFetch(async (url) => {
    throw new Error(`nothing is asked of the hub before the start: ${url}`);
  });
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
});

const all = (selector: string, from: ParentNode = root) => [...from.querySelectorAll<HTMLElement>(selector)];
const one = (selector: string) => all(selector)[0]!;
const words = (el: Element | undefined) => el?.textContent!.replace(/\s+/g, " ").trim() ?? null;
const button = (name: RegExp | string) => all("button").find((b) => (typeof name === "string" ? (b.getAttribute("aria-label") ?? words(b)) === name : name.test(b.getAttribute("aria-label") ?? words(b)!)))!;
const settle = async () => {
  for (let i = 0; i < 8; i++) await flush();
};

const at = (sessionId: string, cwd: string, lastActivityAt: number, patch: Partial<SessionSummary> = {}) => session({ sessionId, cwd, lastActivityAt, spaceId: NS, where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP, ...patch } as never);
const know = (patch: Partial<DeploymentStatus> = {}, ...sessions: SessionSummary[]) =>
  app.set({ auth: "signed_in", status: status({ mode: "laptop", devices: [device({ presence: "online" }), serverDevice({ presence: "online" })], ...patch }), sessions: byId(...sessions), sessionsLoaded: true });

const onServer = { where: "cloud", runnerDeviceId: SERVER, lastHolderDeviceId: SERVER } as const;

const NOWHERE: NewSessionAt = { spaceId: null, cwd: null };
const open = (where: NewSessionAt = NOWHERE, onClose: () => void = () => undefined) => render(<NewSession at={where} onClose={onClose} />, root);

describe("the form", () => {
  const note = () => words(one('[data-slot="machine-note"]'));

  it("waits for the hub in its own shape: four fields without a value, and nothing to start", () => {
    open();
    expect(all('[data-slot="bar"] [aria-busy="true"]')).toHaveLength(4);
    expect((button("Start") as HTMLButtonElement).disabled).toBe(true);
    expect(words(one('[data-slot="start-mode"], [data-pick="start-mode"]'))).toBe("PermissionsAsk me");
  });

  it("says the one next step where no folder is linked, and starts nothing", () => {
    know({ spaces: [] });
    open();
    expect(words(one('[data-slot="no-folder"]'))).toBe("No folder is linked yet. Setting Lunafold up on your computer links the one with your projects.");
    expect(words(one('[data-chip="choose-project"]'))).toBe("ProjectNo folder yet");
    expect((button("Start") as HTMLButtonElement).disabled).toBe(true);
  });

  it("starts in the linked folder on the first day", () => {
    know();
    open();
    expect(button(/^Project: /).getAttribute("aria-label")).toBe("Project: All of Projects");
    expect((button("Start") as HTMLButtonElement).disabled).toBe(false);
  });

  it("says in one line what the machine's state means for this session, and nothing while it is there", () => {
    const say = (patch: Partial<DeploymentStatus>, last: Partial<SessionSummary> = {}) => {
      know(patch, at("a", "shop", 5, last));
      open({ spaceId: NS, cwd: "shop" });
      const said = note();
      render(null, root);
      return said;
    };
    const only = (laptop: Parameters<typeof device>[0]) => ({ devices: [device(laptop)], machine: power({ provider: "none", state: "not_configured", deviceId: null }) }) as Partial<DeploymentStatus>;
    expect(say({})).toBeNull();
    expect(say(only({ presence: "sleeping" }))).toBe("Studio MacBook is asleep. The session waits for it.");
    expect(say(only({ presence: "offline" }))).toBe("Studio MacBook is offline. The session waits for it.");
    const server = (state: ReturnType<typeof power>["state"], more: Partial<DeploymentStatus> = {}) => say({ machine: power({ state }), ...more }, onServer);
    expect(server("stopped")).toBe("build-box is off. It starts first, which takes a minute.");
    expect(server("starting")).toBe("build-box is starting. The session begins when it is ready.");
    expect(server("failed")).toBe("build-box did not start. Pick where this one runs.Studio MacBook");
    // Nothing else is on, and new sessions start there: this one can only wait for it.
    expect(server("failed", { mode: "cloud", devices: [device({ presence: "sleeping" }), serverDevice()] })).toBe("build-box did not start. The session waits for it.");
  });

  it("picks nothing in place of a machine that is away", () => {
    know({ devices: [device({ presence: "sleeping" }), serverDevice({ presence: "online" })] }, at("a", "shop", 5));
    open({ spaceId: NS, cwd: "shop" });
    expect(note()).toBe("Studio MacBook is asleep. Pick where this one runs.build-box");
    expect(button(/^Machine: /).getAttribute("aria-label")).toBe("Machine: Pick one");
    expect((button("Start") as HTMLButtonElement).disabled).toBe(true);
    flushSync(() => button("build-box").click());
    expect([note(), button(/^Machine: /).getAttribute("aria-label"), (button("Start") as HTMLButtonElement).disabled]).toEqual([null, "Machine: build-box", false]);
  });

  it("does not start with a text past the hub's limit, and says why under it, as the prompt box of a session does", () => {
    know();
    open();
    const field = one("textarea") as HTMLTextAreaElement;
    const typed = (text: string) => {
      flushSync(() => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(field, text);
        field.dispatchEvent(new Event("input", { bubbles: true }));
      });
      return [(button("Start") as HTMLButtonElement).disabled, words(one('[data-slot="prompt-size"]'))];
    };
    expect(typed("Fix the login")).toEqual([false, null]);
    expect(typed("a".repeat(70_000))).toEqual([true, "This is too long to send: 69 KB of 64 KB"]);
    expect(typed("Fix the login")).toEqual([false, null]);
  });

  it("says so when no machine at all is on", () => {
    know({ devices: [device({ presence: "sleeping" }), serverDevice()], machine: power({ state: "failed" }) }, at("a", "shop", 5, onServer));
    open({ spaceId: NS, cwd: "shop" });
    expect(note()).toBe("build-box did not start. No other machine is on. Wake one, and the session can start.");
    expect((button("Start") as HTMLButtonElement).disabled).toBe(true);
  });

  it("asks the hub for the machine it shows, and for none where the session can only wait for the one that is away", async () => {
    const asked: unknown[] = [];
    setFetch(async (url, init) => {
      if (init.method !== "POST" || !url.endsWith("/v1/sessions")) return apiError(404, "not_found");
      asked.push((JSON.parse(String(init.body)) as { deviceId?: string }).deviceId ?? null);
      return apiError(409, "machine_unavailable");
    });
    const starts = async (patch: Partial<DeploymentStatus>, last: Partial<SessionSummary> = {}) => {
      know(patch, at("a", "shop", 5, last));
      open({ spaceId: NS, cwd: "shop" });
      await settle();
      button("Start").click();
      await settle();
      render(null, root);
    };
    await starts({});
    await starts({}, onServer);
    await starts({ devices: [device({ presence: "sleeping" })], machine: power({ provider: "none", state: "not_configured", deviceId: null }) });
    expect(asked).toEqual([LAPTOP, SERVER, null]);
  });
});

describe("the projects of the list", () => {
  const list = (picked: unknown[] = []) => render(<ProjectList place={{ spaceId: NS, cwd: "p1" }} onPick={(p) => picked.push(p)} />, root);
  const rows = () => all("[data-pick-row]").map(words);
  const many = (n: number) => Array.from({ length: n }, (_, i) => at(`s${i}`, `p${i + 1}`, 100 - i));

  it("are the last used first, with a gold check at the one in use, and one tap picks", () => {
    know({}, ...many(3));
    const picked: unknown[] = [];
    list(picked);
    expect(rows()).toEqual(["p1", "p2", "p3", "All of Projects", "Another folder"]);
    expect(all('[data-slot="project-option"]').map((r) => r.querySelector('[data-slot="chosen"]') !== null)).toEqual([true, false, false, false]);
    expect(all("input")).toEqual([]);
    all("[data-pick-row]")[1]!.click();
    expect(picked).toEqual([{ spaceId: NS, cwd: "p2" }]);
  });

  it("have a field to find one once there are many", () => {
    know({}, ...many(9));
    list();
    const field = one("input") as HTMLInputElement;
    const type = (value: string) =>
      flushSync(() => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, value);
        field.dispatchEvent(new Event("input", { bubbles: true }));
      });
    type("P9");
    expect(rows()).toEqual(["p9", "Another folder"]);
    type("nothing");
    expect([rows(), words(root)]).toEqual([["Another folder"], "No project has that name.Another folder"]);
  });

  it("stand under their linked folder where there are two", () => {
    const second = { ...status().spaces[0]!, spaceId: "spc_01m5aksdy83s8z8vrksxg7ecky", name: "Notes" };
    know({ spaces: [status().spaces[0]!, second] }, at("a", "p1", 5), at("b", "journal", 4, { spaceId: second.spaceId }));
    list();
    expect(all('[role="group"]').map((g) => [words(g.querySelector("p")!), all("[data-pick-row]", g).map(words)])).toEqual([
      ["Projects", ["p1", "All of Projects"]],
      ["Notes", ["journal", "All of Notes"]],
    ]);
  });
});

describe("the folders", () => {
  const entry = (path: string, kind = "dir") => ({ path, kind, version: 1 });
  let asked: string[] = [];
  let answer: (prefix: string) => Response | Promise<Response> = () => json(200, { entries: [], nextCursor: null });
  const browse = async (cwd = "p1") => {
    asked = [];
    know({}, at("a", "p1", 5));
    setFetch(async (url) => {
      const u = new URL(url, "https://hub.test");
      // The form of a test before this one may ask once more for its last session (its model): that is no folder.
      if (!u.pathname.endsWith("/entries")) return apiError(404, "not_found");
      const prefix = u.searchParams.get("prefix") ?? u.searchParams.get("path") ?? "";
      asked.push(prefix);
      return answer(prefix);
    });
    const picked: unknown[] = [];
    render(<ProjectList place={{ spaceId: NS, cwd }} onPick={(p) => picked.push(p)} />, root);
    flushSync(() => all('[data-slot="other-folder"]')[0]!.click());
    await settle();
    return picked;
  };

  it("are asked for one level at a time, without what a machine keeps for itself", async () => {
    answer = (prefix) => json(200, { entries: prefix === "p1" ? [entry("p1/.git"), entry("p1/.github"), entry("p1/node_modules"), entry("p1/src"), entry("p1/README.md", "file")] : [entry("p1/src/ui")], nextCursor: null });
    const picked = await browse();
    // One can work in a folder with a dot too: it stands after the others.
    expect(all('[data-slot="folder-row"]').map(words)).toEqual(["src", ".github"]);
    expect(words(one('[data-slot="folder-here"]'))).toBe("Work in p1");
    flushSync(() => one('[data-slot="folder-row"]').click());
    await settle();
    expect(all('[data-slot="folder-row"]').map(words)).toEqual(["ui"]);
    expect(asked).toEqual(["p1", "p1/src"]);
    // Up again, and to the list of projects from the linked folder itself.
    expect(words(one('[data-slot="folder-up"]'))).toBe("p1");
    flushSync(() => one('[data-slot="folder-here"]').click());
    expect(picked).toEqual([{ spaceId: NS, cwd: "p1/src" }]);
  });

  it("say so when there are none, and offer to ask again when the hub did not answer", async () => {
    answer = () => json(200, { entries: [], nextCursor: null });
    await browse();
    expect(words(root)).toContain("No folders in here.");
    render(null, root);
    signedOut();
    answer = () => apiError(500, "internal", { retryable: false });
    await browse();
    expect(all('[role="alert"]')).toHaveLength(1);
    answer = () => json(200, { entries: [entry("p1/src")], nextCursor: null });
    flushSync(() => button("Try again").click());
    await settle();
    expect(all('[data-slot="folder-row"]').map(words)).toEqual(["src"]);
    // One can work in the folder itself while its own are not known.
    expect(words(one('[data-slot="folder-here"]'))).toBe("Work in p1");
  });
});

describe("a start that waits", () => {
  const machines = (): Machine[] => machinesOf(app.get().status);
  const request = (patch: Partial<SessionRequest> = {}) => ({ requestId: "req_1", state: "pending", pausedReason: null, sessionId: null, error: null, updatedAt: 1, ...patch }) as unknown as SessionRequest;
  const show = (now: Exclude<Starting, { step: "form" }>, on = "build-box", agent = "claude") => {
    const m = machines().find((x) => x.name === on) ?? null;
    const nothing = async () => undefined;
    render(<StartingView now={now} place={{ spaceId: NS, cwd: "shop" }} text="Fix it" along={[]} mode="default" modeName={modeLabel("default")} start={{ agent, model: null, machine: m }} from={null} onLeave={() => undefined} onCancel={nothing} onStartOn={nothing} onTrust={nothing} onRead={nothing} />, root);
    return [words(one('[data-slot="start-wait"]')), all("button").map((b) => b.getAttribute("aria-label") ?? words(b)).filter((b) => b !== "Close" && b !== "")];
  };

  it("says where it starts, with the owner's words over it, and can be taken back until the session is there", () => {
    know({}, at("a", "shop", 5));
    expect(show({ step: "waiting", request: null, problem: null })).toEqual(["Starting on build-box…", ["Cancel"]]);
    expect(words(one('[data-slot="start-message"]'))).toBe("Fix it");
    expect(show({ step: "waiting", request: request({ state: "starting" as never }), problem: null })).toEqual(["Starting on build-box…", ["Cancel"]]);
    expect(show({ step: "created", sessionId: "a" })).toEqual(["Starting on build-box…", []]);
    know({ machine: power({ state: "stopped" }) }, at("a", "shop", 5));
    expect(show({ step: "waiting", request: request(), problem: null })[0]).toBe("Starting build-box…");
  });

  it("says after a while that the agent has not started yet, and stays there to be taken back", async () => {
    know({}, at("a", "shop", 5));
    vi.useFakeTimers();
    try {
      const starting = { step: "waiting", request: request({ state: "starting" as never }), problem: null } as const;
      expect(show(starting, "build-box", "goose")[0]).toBe("Starting on build-box…");
      await vi.advanceTimersByTimeAsync(D.agentSlowMs + 100);
      expect(show(starting, "build-box", "goose")).toEqual(["Goose has not started yet.", ["Cancel"]]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("says why it is held up, in the words of a session, with the machines that could take it", () => {
    know({}, at("a", "shop", 5));
    const held = (pausedReason: string, on?: string) => {
      show({ step: "waiting", request: request({ pausedReason: pausedReason as never }), problem: null }, on);
      return [words(one('[data-slot="start-wait"] > :first-child')), all('[data-slot="start-wait"] button').map(words)];
    };
    expect(held("machine_start_failed")).toEqual(["build-box did not start.", ["Start on Studio MacBook", "Cancel"]]);
    expect(held("laptop_away", "Studio MacBook")).toEqual([expect.stringMatching(/^Studio MacBook is asleep\./), ["Start on build-box", "Cancel"]]);
    expect(held("budget_exceeded")[0]).toMatch(/^Today's limit on servers is used up\. \S/);
    // One other machine is the button to press. Of two none is before the other.
    const looks = () => all('[data-slot="start-wait"] button').map((b) => b.className.includes("bg-primary"));
    held("machine_start_failed");
    expect(looks()).toEqual([true, false]);
    know({ devices: [device({ presence: "online" }), device({ presence: "online", deviceId: "dev_air", name: "MacBook Air", primary: false }), serverDevice({ presence: "online" })] }, at("a", "shop", 5));
    expect(held("machine_start_failed")[1]).toEqual(["Start on Studio MacBook", "Start on MacBook Air", "Cancel"]);
    expect(looks()).toEqual([false, false, false]);
    // The other one is away too: it can only wait, or be taken back.
    know({ devices: [device({ presence: "sleeping" }), serverDevice({ presence: "online" })] }, at("a", "shop", 5));
    expect(held("machine_start_failed")).toEqual(["build-box did not start.", ["Cancel"]]);
  });
});

describe("the mode it starts in (config.md §6, D-377)", () => {
  const mode = () => button(/^Permissions: /).getAttribute("aria-label");
  const startsIn = (claude?: string) => ({ settings: { ...status().settings, ...(claude ? { newSessionModes: { claude } } : {}) } }) as Partial<DeploymentStatus>;

  it("is the owner's default, and an open form keeps it when the default changes", async () => {
    know(startsIn("plan"));
    open();
    await settle();
    expect(mode()).toBe("Permissions: Plan");
    know(startsIn("bypassPermissions"));
    await settle();
    expect(mode()).toBe("Permissions: Plan");
  });

  it("is the mode that asks until the hub has said the default: this page's copy of last time does not know it", async () => {
    open();
    await settle();
    expect(mode()).toBe("Permissions: Ask me");
    know();
    app.set({ stale: true });
    await settle();
    expect(mode()).toBe("Permissions: Ask me");
    know(startsIn("acceptEdits"));
    app.set({ stale: false });
    await settle();
    expect(mode()).toBe("Permissions: Accept edits");
  });

  it("says what the hub refused about the mode, not about the folder", async () => {
    setFetch(async () => apiError(422, "invalid_request", { details: { field: "agentModeId", reason: "format" } }));
    know(startsIn("plan"));
    open();
    await settle();
    button("Start").click();
    await settle();
    expect(words(one('[role="alert"]'))).toBe("This mode cannot be picked.");
  });
});

describe("a folder's question that opened by itself", () => {
  it("stays when it is only closed: it still waits for its answer", async () => {
    const calls: string[] = [];
    setFetch(async (url, init) => {
      calls.push(`${init.method ?? "GET"} ${url}`);
      return json(200, {});
    });
    know();
    const asked = { requestId: "req_1", state: "pending", pausedReason: "trust_needed", sessionId: null, error: null, updatedAt: 1, trust: { spaceId: NS, cwd: "docs", listedAt: 7, groups: [], changes: [] } } as unknown as SessionRequest;
    app.set({ requests: [asked] });
    let closed = 0;
    render(<NewSessionSheet asked={asked} onClose={() => closed++} />, root);
    await settle();
    [...document.querySelectorAll<HTMLElement>('[role="dialog"] button')].find((b) => b.getAttribute("aria-label") === "Close")!.click();
    await settle();
    expect([closed, calls.filter((c) => c.includes("/session-requests")), app.get().requests]).toEqual([1, [], [asked]]);
  });
});

describe("what is typed and not started", () => {
  const files = new Attachments();
  const draft = (text: string) => ({ place: { spaceId: NS, cwd: "shop" }, text, mode: "plan", files });
  const typed = () => [(one("textarea") as HTMLTextAreaElement).value, words(one('[data-pick="start-mode"]')), button(/^Project: /).getAttribute("aria-label")];

  it("is in the next form, with its folder and its mode", () => {
    know({}, at("a", "shop", 5), at("b", "lunafold", 9));
    keepDraft(draft("Write the notes"));
    open();
    expect(typed()).toEqual(["Write the notes", "PermissionsPlan", "Project: shop"]);
    render(null, root);
    expect(lastDraft()).toMatchObject({ text: "Write the notes", place: { cwd: "shop" } });
    // The folder that a page asks for wins over the one of before.
    open({ spaceId: NS, cwd: "lunafold" });
    expect(typed()).toEqual(["Write the notes", "PermissionsPlan", "Project: lunafold"]);
  });

  it("comes back for a start that was taken back, and goes with its session or the web session", () => {
    keepFor("req_1", draft("Tidy up"));
    expect(draftAgain("req_other")).toBe(false);
    expect(draftAgain("req_1")).toBe(true);
    expect(lastDraft()?.text).toBe("Tidy up");
    expect(draftAgain("req_1")).toBe(false);
    keepFor("req_2", draft("Tidy up"));
    forgetDraft(files);
    expect([lastDraft(), draftAgain("req_2")]).toEqual([null, false]);
    keepDraft(draft("Secret"));
    keepFor("req_3", draft("Secret"));
    signedOut();
    expect([lastDraft(), draftAgain("req_3")]).toEqual([null, false]);
  });
});

describe("before its code is there", () => {
  type Code = typeof import("../src/ui/sessions/NewSessionSheet.tsx");
  /** New session as the shell shows it (shell/screens.tsx): a part with its stand-in, whose download ends when the test says so. */
  const sheet = () => {
    let arrive!: () => Promise<void>;
    const download = new Promise<Code>((done) => {
      arrive = async () => {
        done(await import("../src/ui/sessions/NewSessionSheet.tsx"));
        await settle();
      };
    });
    return { Sheet: part(() => download, (m) => m.NewSessionSheet, NewSessionWaiting), arrive: () => arrive() };
  };
  const room = () => one('[data-slot="new-session-room"]');
  /** The parts whose shape the two share, the stand-in's first. */
  const shapes = () => ({
    room: room(),
    column: one('[data-slot="page-scroll"] > div > div'),
    line: one('[data-slot="moon-line"]'),
    panel: one('[data-slot="new-session-waiting"], [data-slot="new-session-form"]'),
    words: one("textarea"),
    foot: button("Start").parentElement!,
    mode: all('[data-slot="label-chip"], [data-pick]').find((el) => words(el)!.startsWith("Permissions"))!,
    close: button("Close"),
  });

  it("answers the tap with the room in its shape: the question, four fields on their way, and nothing to start", () => {
    const opener = document.body.appendChild(document.createElement("button"));
    opener.focus();
    const { Sheet } = sheet();
    render(<Sheet onClose={() => undefined} at={NOWHERE} />, root);
    expect(room().getAttribute("aria-busy")).toBe("true");
    // Only the room itself is a dialog: this one is its picture, and takes no focus from the button that opened it.
    expect(all('[role="dialog"]')).toEqual([]);
    expect(document.activeElement).toBe(opener);
    expect(words(one("h1"))).toBe("What would you like to build?");
    expect(all('[data-slot="bar"] [aria-busy="true"]').map((f) => words(f))).toEqual(["Project", "Agent", "Machine", "Model"]);
    expect((one("textarea") as HTMLTextAreaElement).placeholder).toBe("Fix the failing checkout test");
    expect((button("Start") as HTMLButtonElement).disabled).toBe(true);
    // Its own light and its own moon, as the room has them, from the first frame on.
    expect(all('[data-slot="new-session-room"] [data-slot="light"]')).toHaveLength(1);
    expect(all('[data-slot="new-session-room"] [data-slot="moon"]')).toHaveLength(1);
    // What cannot be used yet cannot be reached either.
    expect(one("textarea").closest("[inert]")).not.toBeNull();
    expect(button("Close").closest("[inert]")).toBeNull();
    opener.remove();
  });

  it("can be left with its button and with Escape, and draws nothing for a question that opened by itself", () => {
    let closed = 0;
    render(<NewSessionWaiting onClose={() => closed++} />, root);
    button("Close").click();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", cancelable: true }));
    expect(closed).toBe(2);
    render(<NewSessionWaiting onClose={() => closed++} asked={{ requestId: "req_1" } as SessionRequest} />, root);
    expect(root.innerHTML).toBe("");
    expect(closed).toBe(2);
  });

  it("gives its place to the room, which has its shapes and goes on where it was", async () => {
    const { Sheet, arrive } = sheet();
    render(<Sheet onClose={() => undefined} at={NOWHERE} />, root);
    const before = Object.entries(shapes()).map(([name, el]) => [name, [...el.classList].sort()] as const);
    expect(room().style.getPropertyValue("--lf-since")).toBe("");
    await new Promise((later) => setTimeout(later, 30));
    await arrive();
    expect(room().getAttribute("role")).toBe("dialog");
    expect(room().hasAttribute("data-waiting")).toBe(false);
    // Every class of the stand-in's part is on the room's: the same box, at the same place.
    const after = shapes();
    for (const [name, list] of before) expect([...after[name as keyof typeof after].classList].sort(), name).toEqual(expect.arrayContaining(list));
    // The way in began that long ago: the room fades and rises on from there, never from the start again.
    expect(Number(/^-(\d+)ms$/.exec(room().style.getPropertyValue("--lf-since"))?.[1])).toBeGreaterThanOrEqual(25);
  });

  it("comes in from the beginning where no stand-in has shown", () => {
    open();
    expect(room().style.getPropertyValue("--lf-since")).toBe("");
  });
});

describe("the first words of a session", () => {
  it("are its title until the agent gives one: the first line, cut where it is very long, and gone with the web session", () => {
    noteFirstWords("s1", "\n  Sort the results\nby price");
    noteFirstWords("s2", "a".repeat(300));
    noteFirstWords("s3", " \n ");
    expect(["s1", "s2", "s3"].map(firstWordsOf)).toEqual(["Sort the results", `${"a".repeat(120)}…`, null]);
    signedOut();
    expect(firstWordsOf("s1")).toBeNull();
  });
});
