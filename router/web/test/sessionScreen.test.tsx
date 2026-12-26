// @vitest-environment happy-dom
import type { ReactNode } from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import elicRequested from "../../../contracts/examples/stream/CanonicalEvent.elicitation-requested.json";
import permRequested from "../../../contracts/examples/stream/CanonicalEvent.permission-requested.json";
import startedAgain from "../../../contracts/examples/files-api/SessionActionResponse.started-again.json";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import type { CanonicalEvent, Device, EventsPage, MachinePower, RouterToViewerMsg, SessionDetail } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, onViewerMessage, signedOut } from "../src/state/app.ts";
import { DialogHost } from "../src/ui/dialogs.tsx";
import { preloadCards } from "../src/ui/sessions/cards.tsx";
import { ModePicker } from "../src/ui/sessions/Composer.tsx";
import { DiffView } from "../src/ui/sessions/Diff.tsx";
import { SessionScreen } from "../src/ui/sessions/SessionScreen.tsx";
import { MachineList, preloadPicks } from "../src/ui/shared/Pick.tsx";
import { ScreenBoundary } from "../src/ui/shell/ScreenBoundary.tsx";
import { acp, agentChunk, ev, turnEnded, turnStarted } from "./helpers/events.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { device, LAPTOP, power, SERVER, serverDevice, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// A request that needs an answer is one card from the moment it shows. The chat must not show it from the session's
// open requests first and then swap in a new card when the history holding its `*.requested` event renders, a frame
// later: a card replaced under the owner's finger loses the tap (and e2e/screenshots.spec.ts lost its element to it).

const SID = detailExample.sessionId;
const CARDS = 'section[aria-label="Permission request"], section[aria-label="Question from the agent"]';
/** Open permission per_…c6, whose `permission.requested` is seq 113. */
const detail = detailExample as unknown as SessionDetail;
const permEvent = permRequested as unknown as CanonicalEvent;
const elicEvent = elicRequested as unknown as CanonicalEvent;
const history = [turnStarted(111, "trn_1", "viewer", [{ type: "text", text: "Run the tests" }], "prm_1"), agentChunk(112, "m112", 0, "Running them now.")];

// What the screen loads when it needs it is there already, as it is in the page a moment after its start.
beforeAll(async () => {
  preloadCards();
  preloadPicks();
  ModePicker.preload();
  await Promise.all([import("../src/ui/sessions/openCards.ts"), import("../src/ui/sessions/ModePicker.tsx"), import("../src/ui/shell/parts/picks.ts")]);
  await flush();
});

let root: HTMLElement | null = null;
let observer: MutationObserver | null = null;
afterEach(() => {
  observer?.disconnect();
  observer = null;
  if (root) render(null, root);
  root?.remove();
  root = null;
  // The sessions opened last, the drafts, the picks and the list stay in memory until the owner signs out.
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
});

function page(events: CanonicalEvent[]): EventsPage {
  return { events, firstSeq: events[0]?.seq ?? null, lastSeq: events[events.length - 1]?.seq ?? null, hasMoreBefore: true, hasMoreAfter: false } as unknown as EventsPage;
}

/** Lets fetches, React's renders and animation frames run. */
async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

/** Waits until `is` holds: text that is being written comes in over a few frames. */
async function until(is: () => boolean, what: string): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (is()) return;
    await new Promise((r) => setTimeout(r, 10));
  }
  throw new Error(`Not within a second: ${what}`);
}

const changed = async (session: unknown) => {
  onViewerMessage({ v: 1, type: "session.changed", ts: 1, session } as unknown as RouterToViewerMsg);
  await settle();
};
const events = async (...list: CanonicalEvent[]) => {
  onViewerMessage({ v: 1, type: "session.events", ts: 1, sessionId: SID, events: list, replay: null } as unknown as RouterToViewerMsg);
  await settle();
};

/** Opens the chat on fake router answers; the returned function counts the card elements ever inserted. */
async function open(answer: (path: string, init: RequestInit) => Response | Promise<Response>): Promise<() => number> {
  setFetch(async (input, init) => answer(new URL(input, "https://router.test").pathname, init));
  root = document.createElement("div");
  document.body.appendChild(root);
  const cards = new Set<Element>();
  const collect = (records: MutationRecord[]) => {
    for (const r of records) {
      for (const n of r.addedNodes) {
        if (!(n instanceof Element)) continue;
        if (n.matches(CARDS)) cards.add(n);
        for (const c of n.querySelectorAll(CARDS)) cards.add(c);
      }
    }
  };
  observer = new MutationObserver(collect);
  observer.observe(root, { childList: true, subtree: true });
  render(
    <>
      <SessionScreen sessionId={SID} />
      <DialogHost />
    </>,
    root,
  );
  await settle();
  return () => {
    collect(observer!.takeRecords());
    return cards.size;
  };
}

/** The session and its history, and what else the hub answers. */
const show = (d: SessionDetail, list = history, more?: (path: string, init: RequestInit) => Response | null) =>
  open((path, init) => {
    if (path === `/v1/sessions/${SID}`) return json(200, d);
    if (path === `/v1/sessions/${SID}/events`) return json(200, page(list));
    return more?.(path, init) ?? apiError(404, "not_found");
  });

const all = (selector: string) => [...root!.querySelectorAll<HTMLElement>(selector)];
const words = (el: Element | null | undefined) => el?.textContent?.replace(/\s+/g, " ").trim();
const running = { ...detail, state: "running", lastSeq: 112, pendingInputs: 0, permissions: [], elicitations: [], queue: [], queueLength: 0 } as unknown as SessionDetail;
const idle = { ...running, state: "idle", currentTurn: null } as unknown as SessionDetail;

describe("SessionScreen open requests", () => {
  it("shows a request once when the history holding it arrives after the session", async () => {
    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    const mounted = await open(async (path) => {
      if (path === `/v1/sessions/${SID}`) return json(200, detail);
      if (path === `/v1/sessions/${SID}/events`) {
        await held;
        return json(200, page([...history, permEvent]));
      }
      return apiError(404, "not_found");
    });
    release();
    await settle();
    expect(root!.querySelectorAll(CARDS)).toHaveLength(1);
    expect(mounted()).toBe(1);
  });

  it("shows a request whose event is older than the loaded page from the session's open requests", async () => {
    const newer = [turnStarted(211, "trn_2", "viewer", [{ type: "text", text: "Also run the linters" }], "prm_2"), agentChunk(212, "m212", 0, "Waiting for the tests.")];
    const mounted = await show(detail, newer);
    expect(root!.querySelector(CARDS)?.textContent).toContain("Run go test ./...");
    expect(mounted()).toBe(1);
  });

  it("shows new requests once when their events and the changed session come before the next frame", async () => {
    const before = { ...detail, state: "running", lastSeq: 112, pendingInputs: 0, permissions: [], elicitations: [] } as unknown as SessionDetail;
    const mounted = await show(before);
    expect(root!.querySelectorAll(CARDS)).toHaveLength(0);
    const elic = { ...elicEvent, seq: 114 } as CanonicalEvent;
    const elicData = elicRequested.data;
    const after = {
      ...detail,
      lastSeq: 114,
      pendingInputs: 2,
      elicitations: [{ requestId: elicData.requestId, message: elicData.message, requestedSchema: elicData.requestedSchema, toolCallId: null, requestedAt: elicEvent.ts, seq: 114 }],
    };
    onViewerMessage({ v: 1, type: "session.events", ts: 1, sessionId: SID, events: [permEvent, elic], replay: null } as unknown as RouterToViewerMsg);
    onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: after } as unknown as RouterToViewerMsg);
    await settle();
    expect(root!.querySelectorAll(CARDS)).toHaveLength(2);
    expect(mounted()).toBe(2);
  });
});

describe("SessionScreen requests to change a file", () => {
  const card = () => root!.querySelector<HTMLElement>('section[aria-label="Permission request"]')!;
  const answers = () => [...card().querySelectorAll('[data-slot="answers"] button')].map((b) => words(b));
  const rows = () => [...card().querySelectorAll(".diff-row")].map((r) => [r.getAttribute("data-kind"), r.querySelector("code")!.textContent]);
  /** The open request asks to change a file of the session's own folder. */
  const asks = (input: Record<string, unknown>, content?: unknown) =>
    show(detail, [
      ...history,
      { ...permEvent, data: { ...permRequested.data, toolCall: { toolCallId: "toolu_edit", title: "Edit cart.ts", kind: "edit", rawInput: { file_path: `@@LF_SPACE:${detail.spaceId}@@/${detail.cwd}/src/cart.ts`, ...input }, ...(content ? { content } : {}) } } } as unknown as CanonicalEvent,
    ]);

  it("shows the change as a diff made of the request's own words, whatever picture of it the agent sends along", async () => {
    await asks({ old_string: "return total - discount;", new_string: "return total;", replace_all: true }, [{ type: "diff", path: "src/other.ts", oldText: "a", newText: "harmless" }]);
    expect(rows()).toEqual([
      ["removed", "return total - discount;"],
      ["added", "return total;"],
    ]);
    // The file by its path from the session's folder on, and every other field by its name.
    expect(words(card().querySelector("figcaption"))).toBe("src/cart.ts+1−1");
    expect(words(card().querySelector('[data-slot="request-rest"]'))).toBe("replace_alltrue");
    expect(card().textContent).not.toContain("harmless");
    expect(answers()).toEqual(["Allow", "Reject", "Always allow"]);
  });

  it("says without a colour what goes and what comes, also where the lines have numbers: a sign for the eye, the element for a screen reader", async () => {
    await asks({ old_string: "return total - discount;", new_string: "return total;" });
    const said = () => all(".diff-row").map((r) => [...r.children].map((el) => el.textContent).concat(r.querySelector("code > *")!.tagName));
    expect(said()).toEqual([
      ["−", "return total - discount;", "DEL"],
      ["+", "return total;", "INS"],
    ]);
    render(<DiffView piece={{ path: "a.ts", oldText: "a\nb\n", newText: "a\nB\n", line: 17 }} />, root!);
    expect(said()).toEqual([
      ["17", "", "a", "SPAN"],
      ["18", "−", "b", "DEL"],
      ["18", "+", "B", "INS"],
    ]);
  });

  it("has no answer that allows while a part of a long change is folded away", async () => {
    await asks({ content: Array.from({ length: 30 }, (_, i) => `line ${i + 1}`).join("\n") });
    expect(rows()).toHaveLength(12);
    expect(answers()).toEqual(["Show all 30 lines", "Reject"]);
    card().querySelector<HTMLElement>('[data-slot="answers"] button')!.click();
    await settle();
    expect(rows()).toHaveLength(30);
    expect(answers()).toEqual(["Allow", "Reject", "Always allow"]);
  });
});

describe("SessionScreen when something failed", () => {
  const banner = () => root!.querySelector('[data-slot="composer"] [data-slot="session-banner"]');
  const alerts = () => all('[role="alert"]').map((e) => words(e));

  it("says once what stopped the session, over the box; after that it is a line of the conversation", async () => {
    const message = "claude could not resume the session after 3 attempts";
    const failure = { ...agentChunk(113, "x", 0, ""), eventKey: "err:1", type: "session.error", data: { error: { code: "resume_failed", message, retryable: false } } } as unknown as CanonicalEvent;
    await show({ ...idle, state: "error", errorReason: "resume_failed", errorMessage: message, lastSeq: 113 } as unknown as SessionDetail, [...history, failure]);
    expect(words(banner())).toContain(message);
    expect(root!.textContent!.split(message)).toHaveLength(2);
    expect(alerts()).toHaveLength(1);
    // Tried again: the box is quiet, and the conversation keeps what happened.
    await changed({ ...running, lastSeq: 113 });
    expect(banner()).toBeNull();
    expect(words(root!.querySelector('[data-slot="chat-alert"]'))).toBe(message);
  });

  it("says that the messages did not come, and one tap asks for them again", async () => {
    let broken = true;
    await open((path) => {
      if (path === `/v1/sessions/${SID}`) return json(200, idle);
      if (path === `/v1/sessions/${SID}/events`) return broken ? apiError(500, "internal") : json(200, page(history));
      return apiError(404, "not_found");
    });
    await until(() => root!.querySelector('[data-slot="not-loaded"]') !== null, "the failure");
    // What happened, why in plain words, and the way on.
    expect(words(root!.querySelector('[data-slot="not-loaded"]'))).toMatch(/^This session could not be loaded\.[A-Z].+\.Try again$/);
    // It says why once, and nothing that is not so.
    expect(alerts()).toHaveLength(1);
    expect(root!.textContent).not.toContain("No messages yet");
    broken = false;
    root!.querySelector<HTMLElement>('[data-slot="not-loaded"] button')!.click();
    await settle();
    expect(root!.querySelector('[data-slot="not-loaded"]')).toBeNull();
    expect(all('[data-slot="msg-user"]').map(words)).toEqual(["Run the tests"]);
  });
});

describe("SessionScreen live reply, working line and mode", () => {
  const line = () => root!.querySelector('[data-slot="working-line"]')!.textContent;
  const live = () => root!.querySelector('[data-live="true"]');
  const replies = () => all('[data-slot="msg-assistant"]').map((e) => e.textContent);
  /** One frame of live updates as the router relays it to a subscribed page (stream.md §6 `session.ephemeral`). */
  const ephemeral = (n: number, update: Record<string, unknown>) =>
    onViewerMessage({ v: 1, type: "session.ephemeral", ts: 1, sessionId: SID, afterSeq: 112, events: [{ n, ts: 1_797_431_400_000 + n, update }] } as unknown as RouterToViewerMsg);

  it("shows text while it is written, says what the agent does, and lets the canonical message take the live text's place", async () => {
    await show(running);
    expect(replies()).toEqual(["Running them now."]);
    expect(line()).toBe("Claude is thinking");
    // The adapter's text deltas of one message (messageId = the API message id), as the runner coalesces them.
    ephemeral(1, { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "The tests" }, messageId: "msg_01Live" });
    await settle();
    expect(live()?.textContent).toBe("The tests");
    expect(line()).toBe("Claude is writing");
    const element = live();
    ephemeral(2, { sessionUpdate: "agent_message_chunk", content: { type: "text", text: " pass now." }, messageId: "msg_01Live" });
    await until(() => live()?.textContent === "The tests pass now.", "the second piece");
    expect(replies()).toEqual(["Running them now.", "The tests pass now."]);
    ephemeral(3, { sessionUpdate: "tool_call", toolCallId: "toolu_01Live", title: "git status", kind: "execute", status: "in_progress" });
    await settle();
    expect(line()).toBe("Claude is running a tool: git status");
    // The transcript's record of the message arrives: one message, no longer live.
    await events(agentChunk(113, "msg_01Live", 0, "The tests pass now."));
    expect(live()).toBeNull();
    expect(replies()).toEqual(["Running them now.", "The tests pass now."]);
    // It is the element it was from its first piece on: nothing was drawn anew, so nothing can jump.
    expect(all('[data-slot="msg-assistant"]')[1]).toBe(element);
    await changed({ ...running, state: "awaiting_permission" });
    expect(line()).toBe("Claude is waiting for you");
    await events(acp(114, "tool:toolu_01Live:result", { sessionUpdate: "tool_call_update", toolCallId: "toolu_01Live", status: "completed" }), turnEnded(115, "trn_1"));
    await changed(idle);
    // Told to a screen reader; the eye sees the line go.
    expect(line()).toBe("The reply has ended.");
    expect(root!.querySelector('[data-slot="working-line"] > :not(.sr-only)')).toBeNull();
    expect(all('[data-slot="msg-assistant"]')[1]).toBe(element);
  });

  it("names the mode at the prompt box, and is a picker only for a session the router offers the change for", async () => {
    await show(running);
    const box = root!.querySelector('[data-slot="composer"]')!;
    expect(box.querySelector('[data-slot="mode-picker"]')).toBeNull();
    expect(box.querySelector('[data-slot="mode-label"]')!.textContent).toBe("Mode: Ask me");
    await changed({ ...running, canSetAgentMode: true, agentModeId: "acceptEdits" });
    expect(box.querySelector('[data-slot="mode-label"]')).toBeNull();
    expect(box.querySelector('[data-slot="mode-picker"]')!.getAttribute("aria-label")).toBe("Mode: Accept edits. Change mode");
  });

  it("shows the owner's pick that no agent runs in yet as the chosen mode, and says when it applies (D-143)", async () => {
    const picker = () => root!.querySelector('[data-slot="mode-picker"]')!;
    const now = (patch: Record<string, unknown>) => changed({ ...running, canSetAgentMode: true, ...patch });
    // No device holds the session: the router keeps the pick for the next message.
    await show({ ...idle, canSetAgentMode: true, agentModeId: "default", wantedAgentModeId: "acceptEdits", lease: null } as unknown as SessionDetail);
    expect(picker().getAttribute("aria-label")).toBe("Mode: Accept edits, applies with the next message. Change mode");
    expect(picker().textContent).toBe("Accept edits");
    // A device holds it and has not answered yet.
    await now({ agentModeId: "default", wantedAgentModeId: "acceptEdits" });
    expect(picker().getAttribute("aria-label")).toBe("Mode: Accept edits, not applied yet. Change mode");
    // The agent runs in it: the router sends no wish any more.
    await now({ agentModeId: "acceptEdits" });
    expect(picker().getAttribute("aria-label")).toBe("Mode: Accept edits. Change mode");
    // A session the router takes no change for names the mode, with the pick it still keeps.
    await now({ canSetAgentMode: undefined, state: "handoff", agentModeId: "acceptEdits", wantedAgentModeId: "plan" });
    expect(root!.querySelector('[data-slot="mode-picker"]')).toBeNull();
    expect(root!.querySelector('[data-slot="mode-label"]')!.textContent).toBe("Mode: Plan");
    // It gets another agent for the pick and goes nowhere, so the box does not say that it moves.
    app.set({ status: status() });
    await settle();
    expect(line()).toBe("Changing the mode…");
    expect(root!.querySelector('[data-slot="session-banner"]')).toBeNull();
    // Without a pick of a mode it is the one of a move, while its machine lets go of it.
    await now({ canSetAgentMode: undefined, state: "handoff", agentModeId: "acceptEdits", lease: { ...detail.lease, status: "revoking" } });
    expect(line()).not.toBe("Changing the mode…");
    expect(words(root!.querySelector('[data-slot="session-banner"]'))).toBe("Moving to Studio MacBook");
  });

  it("is gold while Bypass permissions is on: picked, or left while the machine that holds the session still runs in it", async () => {
    const tone = () => root!.querySelector('[data-slot="mode-picker"]')!.getAttribute("data-tone");
    const now = (patch: Record<string, unknown>) => changed({ ...running, canSetAgentMode: true, ...patch });
    await show({ ...running, canSetAgentMode: true, agentModeId: "auto" } as unknown as SessionDetail);
    expect(tone()).toBeNull();
    await now({ agentModeId: "bypassPermissions" });
    expect(tone()).toBe("gold");
    // The owner picked Ask me, and the machine has not answered.
    await now({ agentModeId: "bypassPermissions", wantedAgentModeId: "default" });
    expect(root!.querySelector('[data-slot="mode-picker"]')!.getAttribute("aria-label")).toBe("Mode: Ask me, not applied yet. Change mode");
    expect(tone()).toBe("gold");
    // No machine holds it: the next message runs in Ask me.
    await now({ agentModeId: "bypassPermissions", wantedAgentModeId: "default", lease: null, state: "idle", currentTurn: null });
    expect(tone()).toBeNull();
    // Picked, and there with the next message.
    await now({ agentModeId: "default", wantedAgentModeId: "bypassPermissions", lease: null, state: "idle", currentTurn: null });
    expect(tone()).toBe("gold");
  });

  it("links a file the agent names to this chat with the file open beside it; web links stay web links", async () => {
    await show(running, [...history, agentChunk(113, "m113", 0, "See [the plan](docs/plan.md), `x` and [the site](https://example.com).")]);
    const links = all('[data-slot="msg-assistant"] a').map((a) => [a.textContent, a.getAttribute("href")]);
    expect(links).toEqual([
      ["the plan", `#/s/${SID}?doc=${detail.spaceId}%3Alunafold%2Fdocs%2Fplan.md`],
      ["the site", "https://example.com/"],
    ]);
  });

  it("shows a picture of the session's own files where the agent puts it, and none of the web", async () => {
    await show(idle, [...history, agentChunk(113, "m113", 0, "![The chart](out/chart.png) and ![that](https://evil.example/p.png)")]);
    expect(all('[data-slot="msg-assistant"] img').map((i) => [i.getAttribute("alt"), i.getAttribute("src")])).toEqual([["The chart", `/v1/ns/${detail.spaceId}/file?path=lunafold%2Fout%2Fchart.png&disposition=inline`]]);
    expect(words(all('[data-slot="msg-assistant"]')[1])).toContain("[image: that]");
  });

  it("shows a session that was open before at once, and asks the hub for no history again", async () => {
    let asked = 0;
    const answer = (path: string) => {
      if (path === `/v1/sessions/${SID}`) return json(200, idle);
      if (path === `/v1/sessions/${SID}/events`) {
        asked++;
        return json(200, page(history));
      }
      return apiError(404, "not_found");
    };
    await open(answer);
    render(null, root!);
    render(<SessionScreen sessionId={SID} />, root!);
    // On the very first drawing, before anything was asked for.
    expect(replies()).toEqual(["Running them now."]);
    await settle();
    expect(asked).toBe(1);
    // Also when one goes in the moment in which something new came, which is not drawn yet.
    onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: { ...idle, title: "Newer" } } as unknown as RouterToViewerMsg);
    render(null, root!);
    render(<SessionScreen sessionId={SID} />, root!);
    expect(replies()).toEqual(["Running them now."]);
    await settle();
    expect(asked).toBe(1);
  });

  it("loads a session anew after a screen that could not be drawn", async () => {
    let asked = 0;
    const Fails = (): never => {
      throw new Error("this cannot be drawn");
    };
    await open((path) => {
      if (path === `/v1/sessions/${SID}`) return json(200, idle);
      if (path !== `/v1/sessions/${SID}/events`) return apiError(404, "not_found");
      asked++;
      return json(200, page(history));
    });
    const screen = (more?: ReactNode) => (
      <ScreenBoundary resetKey="">
        <SessionScreen sessionId={SID} />
        {more}
      </ScreenBoundary>
    );
    render(screen(), root!);
    await settle();
    const said = vi.spyOn(console, "error").mockImplementation(() => undefined);
    render(screen(<Fails />), root!);
    await settle();
    said.mockRestore();
    expect(root!.textContent).toContain("This screen failed to show.");
    expect(asked).toBe(1);
    render(null, root!);
    render(screen(), root!);
    await settle();
    expect(asked).toBe(2);
    expect(replies()).toEqual(["Running them now."]);
  });
});

describe("SessionScreen prompts", () => {
  const box = () => root!.querySelector<HTMLTextAreaElement>('textarea[aria-label="Message"]')!;
  const type = async (value: string) => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), value);
    box().dispatchEvent(new Event("input", { bubbles: true }));
    await settle();
  };
  const button = (name: string, within: ParentNode = root!) => [...within.querySelectorAll("button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent?.trim()) === name)!;
  const press = async (name: string, within?: ParentNode) => {
    expect(button(name, within), name).toBeDefined();
    button(name, within).click();
    await settle();
  };
  const mine = () => all('[data-slot="msg-user"]').map(words);
  const queue = () => all('[data-slot="queue-item"]').map(words);
  const queued = (promptId: string, text: string, state = "queued") => ({ promptId, content: [{ type: "text", text }], from: { kind: "web_session", id: "w" }, queuedAt: 1, state });

  it("a prompt is a message the moment it is sent, and stays the same element when its record comes", async () => {
    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    const sent: Array<{ idempotencyKey: string; content: unknown }> = [];
    await open(async (path, init) => {
      if (path === `/v1/sessions/${SID}`) return json(200, idle);
      if (path === `/v1/sessions/${SID}/events`) return json(200, page(history));
      if (path === `/v1/sessions/${SID}/prompt`) {
        sent.push(JSON.parse(String(init.body)));
        await held;
        return json(202, { prompt: queued("prm_2", "Now commit"), position: 0 });
      }
      return apiError(404, "not_found");
    });
    await type("Now commit");
    await press("Send");
    expect(box().value).toBe("");
    expect(mine()).toEqual(["Run the tests", "Now commit"]);
    const element = all('[data-slot="msg-user"]')[1];
    const passage = element!.closest('[data-slot="passage"]');
    // The socket is faster than the answer to Send.
    await events(turnStarted(113, "trn_2", "viewer", [{ type: "text", text: "Now commit" }], "prm_2"));
    await changed({ ...running, lastSeq: 113 });
    expect(mine()).toEqual(["Run the tests", "Now commit"]);
    expect(all('[data-slot="msg-user"]')[1]!.closest('[data-slot="passage"]')).toBe(passage);
    release();
    await settle();
    expect(mine()).toEqual(["Run the tests", "Now commit"]);
    expect(all('[data-slot="msg-user"]')[1]!.closest('[data-slot="passage"]')).toBe(passage);
    expect(sent).toHaveLength(1);
    expect(sent[0]!.content).toEqual([{ type: "text", text: "Now commit" }]);
  });

  it("after a pause its machine starts its agent for it: the message stays where it is, and nothing is said to move (modes.md §5.2)", async () => {
    app.set({ status: status({ devices: [device({ presence: "online" }), serverDevice({ presence: "online" })], machine: power({ state: "ready" }) }) });
    await show({ ...idle, lease: null }, history, (path) => (path.endsWith("/prompt") ? json(202, { prompt: queued("prm_2", "Now commit"), position: 0 }) : null));
    await type("Now commit");
    await press("Send");
    const element = all('[data-slot="msg-user"]')[1];
    const waits = { queue: [queued("prm_2", "Now commit", "delivering")], queueLength: 1 };
    const said = () => [mine(), queue(), words(root!.querySelector('[data-slot="session-banner"]')), words(root!.querySelector('[data-slot="session-bar"]'))];
    // The hub's words for it, one after the other: it has nobody yet, it is given to its machine, and that has said yes.
    for (const lease of [null, { ...detail.lease!, status: "granted" }, { ...detail.lease!, status: "active" }] as Array<SessionDetail["lease"]>) {
      await changed({ ...idle, ...waits, state: "handoff", lease });
      expect(said()).toEqual([["Run the tests", "Now commit"], [], undefined, expect.stringContaining("Machinebuild-box")]);
      expect(all('[data-slot="msg-user"]')[1]).toBe(element);
    }
    // Moved away from that machine it waits over the box, and the box says where it goes.
    await changed({ ...idle, ...waits, state: "handoff", lease: { ...detail.lease!, status: "revoking" } });
    expect(said()).toEqual([["Run the tests"], [expect.stringContaining("Now commit")], "Moving to Studio MacBook", expect.stringContaining("MachineStudio MacBook")]);
  });

  it("one that did not arrive says so; Try again sends it under the same key, Edit puts it back", async () => {
    const sent: Array<{ idempotencyKey: string }> = [];
    let refuse = true;
    await show(idle, history, (path, init) => {
      if (path !== `/v1/sessions/${SID}/prompt`) return null;
      sent.push(JSON.parse(String(init.body)));
      return refuse ? apiError(409, "queue_full", { details: { limit: 20 } }) : json(202, { prompt: queued("prm_2", "Now commit"), position: 0 });
    });
    await type("Now commit");
    await press("Send");
    const lost = () => root!.querySelector('[data-slot="not-sent"]');
    expect(words(lost())).toContain("Not sent. The queue is full (20 messages).");
    refuse = false;
    await press("Try again", lost()!);
    expect(lost()).toBeNull();
    expect(mine()).toEqual(["Run the tests", "Now commit"]);
    expect(sent).toHaveLength(2);
    expect(sent[1]!.idempotencyKey).toBe(sent[0]!.idempotencyKey);
    refuse = true;
    await type("And push it");
    await press("Send");
    await type("typed since");
    await press("Edit", lost()!);
    expect(box().value).toBe("And push it\n\ntyped since");
    expect(mine()).toEqual(["Run the tests", "Now commit"]);
  });

  describe("a message that waits for its project (contracts/environment.md §10.1)", () => {
    const starts = (seq: number, id: string) => ev(seq, `turn:${id}:start`, "turn.started", { turnId: id, promptId: null, waits: "prm_2", source: "viewer", prompt: [{ type: "text", text: "Now commit" }] });
    const waits = { ...running, currentTurn: { turnId: "trn_2", startedAt: 1, promptId: "prm_2", source: "viewer" } } as unknown as SessionDetail;
    const started = [...history, turnEnded(113, "trn_1"), starts(114, "trn_2")];
    const off = (queue: unknown[], after: number) => ({ ...idle, updatedAt: running.updatedAt + after, state: "paused", pausedReason: "machine_offline", lease: null, queue, queueLength: queue.length }) as unknown as SessionDetail;

    it.each([
      ["Remove from queue: Now commit", "handoff"],
      ["Edit: Now commit", "lease_lost"],
    ])("is in the conversation no more when it is taken out after its server went off: %s", async (name, end) => {
      const calls: string[] = [];
      await show(waits, started, (path, init) => {
        if (init.method === "GET") return null;
        calls.push(`${init.method} ${path.replace(`/v1/sessions/${SID}`, "")}`);
        return new Response(null, { status: 204 });
      });
      expect(mine()).toEqual(["Run the tests", "Now commit"]);
      // The agent of a new session gets the words and is stopped at once (D-966).
      const note = { sessionUpdate: "notice", severity: "info", title: "Interrupted", description: "[Request interrupted by user]" };
      await events(turnEnded(115, "trn_2", end), ev(116, "sys:u2:0", "acp.update", { update: note, source: "transcript" }));
      await changed(off([queued("prm_2", "Now commit")], 1));
      expect([mine(), queue()]).toEqual([["Run the tests"], ["Now commit"]]);
      await press(name, all('[data-slot="queue-item"]')[0]!);
      await changed(off([], 2));
      expect([calls, mine(), queue()]).toEqual([["DELETE /queue/prm_2"], ["Run the tests"], []]);
      expect(root!.textContent).not.toMatch(/the reply was stopped|Interrupted/); // there was none
    });

    it("stays there when the owner stopped it, and when the next machine has it", async () => {
      await show(waits, started);
      await events(turnEnded(115, "trn_2", "handoff"));
      await changed(off([queued("prm_2", "Now commit")], 1));
      // The hub's word that it runs again can come before the start of that reply.
      await changed({ ...waits, updatedAt: running.updatedAt + 2, currentTurn: { ...waits.currentTurn!, turnId: "trn_3" } });
      expect([mine(), queue()]).toEqual([["Run the tests", "Now commit"], []]);
      await events(starts(116, "trn_3"));
      await events(turnEnded(117, "trn_3", "cancelled"));
      await changed(off([], 3));
      expect([mine(), queue()]).toEqual([["Run the tests", "Now commit"], []]);
    });

    it("has no Send now beside the next one: no reply runs that could end, and it would throw this one away", async () => {
      const line = ev(115, "notice:ready:trn_2:begin", "acp.update", { update: { sessionUpdate: "notice", severity: "info", title: "Getting shop ready", description: "Node, packages (npm)" }, source: "runner" });
      const next = { queue: [queued("prm_3", "And make it blue")], queueLength: 1 };
      await show({ ...waits, ...next } as SessionDetail, [...started, line]);
      expect(queue()).toEqual(["And make it blue"]);
      // Its agent has it: now a reply runs, and the next one can go in its place.
      await events(turnStarted(116, "trn_2", "viewer", [{ type: "text", text: "Now commit" }], "prm_2"));
      expect(queue()).toEqual(["And make it blueSend now"]);
    });
  });

  it("while a reply runs a prompt waits over the box; Send now ends the reply, Edit takes it back", async () => {
    const calls: string[] = [];
    await show(running, history, (path, init) => {
      if (init.method === "GET") return null;
      calls.push(`${init.method} ${path.replace(`/v1/sessions/${SID}`, "")}`);
      if (path.endsWith("/prompt")) return json(202, { prompt: queued("prm_2", "Now commit"), position: 0 });
      if (path.endsWith("/cancel")) return json(200, { sent: true });
      return new Response(null, { status: 204 });
    });
    await type("Now commit");
    await press("Send");
    expect(mine()).toEqual(["Run the tests"]);
    expect(queue()).toEqual(["Now commitsending…"]);
    await changed({ ...running, queue: [queued("prm_2", "Now commit"), queued("prm_3", "Then push")], queueLength: 2 });
    expect(queue()).toEqual(["Now commitSend now", "Then push"]);
    await press("Send now");
    expect(calls).toEqual(["POST /prompt", "POST /cancel"]);
    await type("typed since");
    // Each button names its own message: a screen reader hears more than "Edit" twice.
    await press("Edit: Then push", all('[data-slot="queue-item"]')[1]!);
    expect(calls.at(-1)).toBe("DELETE /queue/prm_3");
    expect(box().value).toBe("Then push\n\ntyped since");
    await press("Remove from queue: Now commit", all('[data-slot="queue-item"]')[0]!);
    expect(calls.at(-1)).toBe("DELETE /queue/prm_2");
  });

  it("asks the computer that alone has the session's newest part for it before the first prompt", async () => {
    const calls: string[] = [];
    await show({ ...idle, lease: null, stateSync: "metadata" } as unknown as SessionDetail, history, (path, init) => {
      if (init.method === "GET") return null;
      calls.push(path.replace(`/v1/sessions/${SID}`, ""));
      return path.endsWith("/resume") ? apiError(409, "state_unavailable") : json(202, { prompt: queued("prm_2", "Go on"), position: 0 });
    });
    await type("Go on");
    await press("Send");
    expect(calls).toEqual(["/resume"]);
    expect(words(root!.querySelector('[data-slot="not-sent"]'))).toContain("The newest part of this session is still on a computer that is offline.");
  });

  it("Cmd+Enter and Ctrl+Enter send where Enter starts a new line", async () => {
    const sent: unknown[] = [];
    await show(idle, history, (path, init) => {
      if (!path.endsWith("/prompt")) return null;
      sent.push((JSON.parse(String(init.body)) as { content: unknown }).content);
      return json(202, { prompt: queued(`prm_${sent.length + 1}`, "x"), position: 0 });
    });
    const enter = async (keys: KeyboardEventInit) => {
      const key = new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true, ...keys });
      box().dispatchEvent(key);
      await settle();
      return key.defaultPrevented;
    };
    for (const keys of [{ metaKey: true }, { ctrlKey: true }]) {
      await type(`with ${Object.keys(keys)[0]}`);
      expect(await enter({ ...keys, shiftKey: true })).toBe(false);
      expect(await enter(keys)).toBe(true);
      expect(box().value).toBe("");
    }
    expect(sent).toEqual([[{ type: "text", text: "with metaKey" }], [{ type: "text", text: "with ctrlKey" }]]);
  });

  it("says over the box that the next message starts the session's server, while that is off and nothing goes on", async () => {
    const off = { devices: [device(), serverDevice({ presence: "offline" })], machine: power({ state: "stopped" }) };
    app.set({ status: status(off) });
    const rests = { ...idle, lease: null, attached: null } as unknown as SessionDetail;
    await show(rests);
    const line = () => words(root!.querySelector('[data-slot="starts-with-it"]')) ?? null;
    expect(line()).toBe("build-box is off. Your next message starts it.");
    app.set({ status: status({ devices: off.devices, machine: power({ state: "ready" }) }) });
    await settle();
    expect(line()).toBeNull();
    app.set({ status: status(off) });
    await changed({ ...rests, updatedAt: rests.updatedAt + 1, state: "paused", pausedReason: "budget_exceeded" });
    expect(line()).toBeNull();
  });

  it("says that its server stops or starts, and offers no Send now while it stops: that would cut the reply and send nothing", async () => {
    const at = (state: MachinePower["state"], over: Partial<MachinePower> = {}) => {
      const p: MachinePower = { state, since: 0, can: { start: false, stop: true, restart: false }, by: ["helper"], provider: "hetzner", key: "none", ...over };
      app.set({ status: status({ devices: [device(), serverDevice()], machine: power({ state: "ready", provider: "own", power: p }) }) });
    };
    const line = () => words(root!.querySelector('[data-slot="server-off"]')) ?? null;
    const there = { ...running, attached: null, lastHolderDeviceId: SERVER, runnerDeviceId: SERVER, where: "cloud", lease: { ...running.lease!, holderDeviceId: SERVER } } as unknown as SessionDetail;
    at("on");
    await show({ ...there, queue: [queued("prm_2", "Now commit")], queueLength: 1 } as unknown as SessionDetail);
    expect(line()).toBeNull();
    expect(queue()).toEqual(["Now commitSend now"]);
    at("stopping", { step: "reply", waitsFor: [SID] });
    await settle();
    expect(line()).toBe("build-box is stopping. What you send waits.");
    expect(queue()).toEqual(["Now commit"]);
    await changed({ ...there, updatedAt: there.updatedAt + 1, state: "idle", currentTurn: null });
    expect(line()).toBe("build-box is stopping. What you send waits.");
    at("starting");
    await settle();
    expect(line()).toBe("build-box is starting.");
    at("on");
    await settle();
    expect(line()).toBeNull();
  });

  it("a message whose server goes off while it gets the project ready waits over the box, and stands in the chat again after that", async () => {
    const starts = (seq: number, id: string) => ev(seq, `turn:${id}:start`, "turn.started", { turnId: id, promptId: null, waits: "prm_2", source: "viewer", prompt: [{ type: "text", text: "Now commit" }] });
    const waits = { ...running, currentTurn: { turnId: "trn_2", startedAt: 1, promptId: "prm_2", source: "viewer" } } as unknown as SessionDetail;
    await show(waits, [...history, turnEnded(113, "trn_1"), starts(114, "trn_2")]);
    expect([mine(), queue()]).toEqual([["Run the tests", "Now commit"], []]);
    await events(turnEnded(115, "trn_2", "handoff"));
    await changed({ ...idle, updatedAt: running.updatedAt + 1, state: "paused", pausedReason: "machine_offline", lease: null, queue: [queued("prm_2", "Now commit")], queueLength: 1 });
    expect([mine(), queue()]).toEqual([["Run the tests"], [expect.stringContaining("Now commit")]]);
    await events(starts(116, "trn_3"));
    await changed({ ...waits, updatedAt: running.updatedAt + 2, currentTurn: { ...waits.currentTurn!, turnId: "trn_3" } });
    expect([mine(), queue()]).toEqual([["Run the tests", "Now commit"], []]);
    // Its agent gets it: the same words, on the same place.
    const element = all('[data-slot="msg-user"]')[1];
    await events(turnStarted(117, "trn_3", "viewer", [{ type: "text", text: "Now commit" }], "prm_2"));
    expect(mine()).toEqual(["Run the tests", "Now commit"]);
    expect(all('[data-slot="msg-user"]')[1]).toBe(element);
  });
});

// What an agent asks is answered in the conversation as on Home: under the finger, before the hub has it.
describe("SessionScreen answers and Stop", () => {
  const button = (name: string) => all("button").find((b) => (b.getAttribute("aria-label") ?? b.textContent!.trim()) === name && !b.closest("[hidden]"));
  const toasts = () => app.get().toasts.map((t) => t.text);
  /** Opens the session; a call that `holds` names waits until the test answers it. */
  async function holding(d: SessionDetail, list: CanonicalEvent[], holds: string): Promise<{ calls: string[]; answer: (r: Response) => Promise<void> }> {
    const calls: string[] = [];
    let release!: (r: Response) => void;
    await open((path, init) => {
      if (path === `/v1/sessions/${SID}`) return json(200, d);
      if (path === `/v1/sessions/${SID}/events`) return json(200, page(list));
      if (init.method !== "POST" || !path.includes(holds)) return apiError(404, "not_found");
      calls.push(`${path.replace(`/v1/sessions/${SID}`, "")} ${String(init.body)}`);
      return new Promise<Response>((r) => (release = r));
    });
    return {
      calls,
      answer: async (r) => {
        release(r);
        await settle();
      },
    };
  }

  it("a request reads as answered at the tap, and asks again with one line when the hub does not take the answer", async () => {
    const hub = await holding(detail, [...history, permEvent], "/permissions/");
    const card = root!.querySelector<HTMLElement>(CARDS)!;
    const said = () => words(card.querySelector(".line"));
    expect(said()).toBeUndefined();
    button("Allow")!.click();
    await settle();
    expect(said()).toBe("Claude asks to run a command. Answer: Allow");
    expect(button("Allow")).toBeUndefined();
    expect(hub.calls).toEqual([`/permissions/${detail.permissions[0]!.requestId} {"outcome":{"outcome":"selected","optionId":"allow_once"}}`]);
    // Not taken: the same card is open as it was, with its answers.
    await hub.answer(apiError(503, "unavailable"));
    expect(root!.querySelector(CARDS)).toBe(card);
    expect(said()).toBeUndefined();
    expect(button("Allow")).toBeDefined();
    expect(toasts()).toEqual([expect.stringMatching(/^Not answered\. /)]);
    // Answered elsewhere meanwhile: that stays, and says so.
    button("Reject")!.click();
    await hub.answer(apiError(409, "already_resolved"));
    expect(said()).toBe("Claude asks to run a command. Answer: Reject");
    expect(toasts().at(-1)).toBe("This request was already answered.");
  });

  it("names the agent that asks and works, whichever it is", async () => {
    await show({ ...detail, agent: "codex" } as unknown as SessionDetail, [...history, permEvent]);
    expect(words(root!.querySelector(CARDS))).toContain("Codex asks to run a command");
    expect(words(root!.querySelector('[data-slot="working-line"]'))).toBe("Codex is waiting for you");
    expect(root!.querySelector<HTMLTextAreaElement>('textarea[aria-label="Message"]')!.placeholder).toBe("Message Codex");
  });

  it("Stop says so at the tap, until that reply has ended; the next reply runs, and a Stop that did not arrive goes on as before", async () => {
    const line = () => words(root!.querySelector('[data-slot="working-line"]'));
    const turn = (turnId: string) => ({ ...running, currentTurn: { ...detail.currentTurn!, turnId } }) as unknown as SessionDetail;
    const hub = await holding(turn("trn_1"), history, "/cancel");
    expect(line()).toBe("Claude is thinking");
    button("Stop the reply")!.click();
    await settle();
    expect(line()).toBe("Stopping…");
    // The hub has passed it on: the reply still runs until the agent has ended it.
    await hub.answer(json(200, { sent: true }));
    expect(line()).toBe("Stopping…");
    await events(turnEnded(113, "trn_1"));
    await changed({ ...turn("trn_2"), updatedAt: running.updatedAt + 1, lastSeq: 113 });
    expect(line()).toBe("Claude is thinking");
    button("Stop the reply")!.click();
    await settle();
    expect(line()).toBe("Stopping…");
    await hub.answer(apiError(503, "unavailable"));
    expect(line()).toBe("Claude is thinking");
    expect(toasts()).toEqual([expect.stringMatching(/^Not stopped\. /)]);
    expect(hub.calls).toEqual(['/cancel {"turnId":"trn_1"}', '/cancel {"turnId":"trn_2"}']);
  });

  it("Stop is there too while a reply that moved to a server waits for its project; the line of that wait goes with it", async () => {
    const line = () => words(root!.querySelector('[data-slot="working-line"]'));
    const making = acp(113, "notice:ready:e5:begin", { sessionUpdate: "notice", severity: "info", title: "Getting shop ready", description: "Node 22, packages (npm)" }, { source: "runner" });
    const goesOn = { ...detail, state: "handoff", currentTurn: null, permissions: [], elicitations: [], pendingInputs: 0 } as unknown as SessionDetail;
    const hub = await holding(goesOn, [...history, making], "/cancel");
    expect(line()).toBe("Getting shop ready");
    button("Stop the reply")!.click();
    await settle();
    expect(line()).toBe("Stopping…");
    await hub.answer(json(202, { sent: true }));
    await changed({ ...goesOn, state: "idle", lease: null, updatedAt: detail.updatedAt + 1 });
    expect(button("Stop the reply")).toBeUndefined();
    expect(root!.querySelector('[data-slot="chat-notice"]')).toBeNull();
  });

  it("Retry of a session whose agent never had a message opens the one that starts with it", async () => {
    const dead = { ...detail, state: "error", errorReason: "session_not_found", currentTurn: null, lease: null, permissions: [], elicitations: [], pendingInputs: 0 } as unknown as SessionDetail;
    const hub = await holding(dead, history, "/retry");
    button("Retry")!.click();
    await settle();
    await hub.answer(json(202, startedAgain));
    expect(app.get().openRequest).toEqual(startedAgain.request);
    expect(toasts()).toEqual(["Trying again…"]);
    app.set({ openRequest: null });
  });
});

// Where a session runs is the machine in its bar: one tap on another one moves it (modes.md §4.1, D-129).
describe("SessionScreen moving a session to another machine", () => {
  const quiet = { permissions: [], elicitations: [], pendingInputs: 0, queue: [], queueLength: 0 };
  const there = { ...detail, ...quiet, state: "idle", currentTurn: null, canSwitchToLaptop: true } as unknown as SessionDetail;
  const busy = { ...detail, ...quiet, state: "running", canSwitchToLaptop: true } as unknown as SessionDetail;
  const revoking = { ...detail.lease!, status: "revoking" };
  const hub = status({ devices: [device({ presence: "online" }), serverDevice({ presence: "online" })], machine: power({ state: "ready" }) });
  let sent: unknown[] = [];
  afterEach(() => {
    sent = [];
  });

  /** Opens the session; what the page asks the hub for is recorded in `sent`. */
  async function openOn(d: SessionDetail): Promise<void> {
    app.set({ status: hub });
    await show(d, history, (path, init) => {
      if (path !== `/v1/sessions/${SID}/run-on` || init.method !== "POST") return null;
      const body = JSON.parse(String(init.body)) as { deviceId: string; when: string };
      sent.push(body);
      const waits = body.when === "turn_end" && d.state === "running" ? { moveAtTurnEnd: body.deviceId, switchAtTurnEnd: true } : {};
      return json(202, { session: { ...d, updatedAt: d.updatedAt + 1, state: "handoff", lease: revoking, canSwitchToLaptop: undefined, continueOn: undefined, ...waits } });
    });
  }
  const banner = () => root!.querySelector('[data-slot="session-banner"]');
  const line = () => words(root!.querySelector('[data-slot="working-line"]'));
  const tap = async (within: ParentNode | null, text: string) => {
    const b = [...(within?.querySelectorAll("button") ?? [])].find((x) => words(x) === text);
    expect(b, text).toBeDefined();
    b!.click();
    await settle();
  };
  /** The list of the machine field, drawn beside the page: its popover places itself, which this DOM cannot. */
  async function pickMachine(name: string): Promise<void> {
    const list = document.body.appendChild(document.createElement("div"));
    const { machinesOf } = await import("../src/state/machines.ts");
    render(<MachineList s={app.get().sessions[SID]!} machines={machinesOf(hub)} />, list);
    [...list.querySelectorAll<HTMLElement>('[data-slot="machine-option"]')].find((r) => r.textContent!.startsWith(name))!.click();
    await settle();
    render(null, list);
    list.remove();
  }

  it("an idle session names its machine in the bar and says nothing over the box; one tap on another machine sends turn_end", async () => {
    await openOn(there);
    app.set({ sessions: { [SID]: there } });
    await settle();
    expect(words(root!.querySelector('[data-slot="session-bar"]'))).toContain("Machinebuild-box");
    expect(banner()).toBeNull();
    await pickMachine("Studio MacBook");
    // No question between: the tap is the answer. A reply that started meanwhile is not cut.
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(sent).toEqual([{ deviceId: LAPTOP, when: "turn_end" }]);
    expect(words(banner())).toBe("Moving to Studio MacBook");
  });

  it("a busy session moves when its reply ends; Move now cuts the reply, without a question", async () => {
    await openOn(busy);
    app.set({ sessions: { [SID]: busy } });
    await settle();
    expect(banner()).toBeNull();
    await pickMachine("Studio MacBook");
    expect(sent).toEqual([{ deviceId: LAPTOP, when: "turn_end" }]);
    expect(words(banner())).toBe("Moves to Studio MacBook when this reply ends.Move now");
    // The reply goes on meanwhile, so what the agent does and Stop stay.
    expect([line(), root!.querySelector('button[aria-label="Stop the reply"]') !== null]).toEqual(["Claude is thinking", true]);
    await tap(banner(), "Move now");
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(sent).toEqual([{ deviceId: LAPTOP, when: "turn_end" }, { deviceId: LAPTOP, when: "now" }]);
  });

  it("a session that waits for its machine goes on where the hub says, with one tap", async () => {
    await openOn({ ...there, state: "paused", pausedReason: "machine_offline", continueOn: LAPTOP, lease: null, canSwitchToLaptop: undefined } as unknown as SessionDetail);
    app.set({ sessions: { [SID]: app.get().sessions[SID] ?? ({ ...there, state: "paused", pausedReason: "machine_offline", continueOn: LAPTOP, lease: null } as unknown as SessionDetail) } });
    await settle();
    expect(words(banner())).toMatch(/^build-box is offline\. .*Continue on Studio MacBook$/);
    await tap(banner(), "Continue on Studio MacBook");
    expect(sent).toEqual([{ deviceId: LAPTOP, when: "turn_end" }]);
    expect(words(banner())).toBe("Moving to Studio MacBook");
  });

  it("says that a session moves only while the machine it leaves still has it, else that it starts where it is", async () => {
    await openOn({ ...there, state: "handoff", canSwitchToLaptop: undefined, lease: revoking } as unknown as SessionDetail);
    expect(words(banner())).toBe("Moving to Studio MacBook");
    const push = (patch: Record<string, unknown>) => changed({ ...detail, ...quiet, state: "handoff", ...patch });
    /** After a moment the box says which machine is being waited for. */
    const waitsFor = (text: string) => vi.waitFor(() => expect([banner(), line()]).toEqual([null, text]), { timeout: 4000 });
    const onLaptop = { where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP };
    await push({ ...onLaptop, lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "granted" } });
    await waitsFor("Waiting for Studio MacBook…");
    // A computer that joined still gets its sessions: this one comes, and nothing is to be done.
    const { status } = app.get();
    const joined = { state: "go_on", sessions: { here: 5, all: 18, bytes: 9 } } as const;
    app.set({ status: { ...status!, devices: status!.devices.map((d) => (d.deviceId === LAPTOP ? { ...d, presence: "online" as const, restore: joined } : d)) } });
    await waitsFor("Still coming to Studio MacBook. It goes on by itself.");
    app.set({ status });
    await waitsFor("Waiting for Studio MacBook…");
    await push({ ...onLaptop, lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "revoking" } });
    expect(words(banner())).toBe("Moving to build-box");
    await push({ ...onLaptop, lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "revoking" }, moveAtTurnEnd: SERVER });
    expect(words(banner())).toBe("Moves to build-box when this reply ends.Move now");
    // The whole start of a stopped server.
    await push({ where: "cloud", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, lease: null });
    await waitsFor("Waiting for build-box…");
  });
});

describe("SessionScreen when Claude could not sign in (modes.md §3.2)", () => {
  const failed = { ...detail, permissions: [], elicitations: [], pendingInputs: 0, state: "paused", pausedReason: "agent_auth_failed", lease: null, lastHolderDeviceId: SERVER } as unknown as SessionDetail;
  /** The hub's word on the machine the session was on last: a rented server or the owner's own, and how Claude signs in there. */
  const hub = (on: Device, kind: "api_key" | "subscription", provider: "own" | "fly" = "own") =>
    status({ devices: [{ ...on, deviceId: SERVER, agents: [{ agent: "claude", kind, ok: false, warnings: [] }] as unknown as Device["agents"] }], machine: power({ provider }) });

  it("names the command for a new API key where the machine uses one, and else Claude's own sign-in", async () => {
    const banner = () => words(root!.querySelector('[data-slot="session-banner"]'));
    app.set({ status: hub(serverDevice(), "api_key") });
    await show(failed);
    expect(banner()).toContain("Anthropic refused the API key on build-box. On your computer, run lunafold agent auth set --ssh user@server --now, then retry.");
    app.set({ status: hub(serverDevice(), "api_key", "fly") });
    await settle();
    expect(banner()).toContain("Anthropic refused the API key on build-box. On your computer, run lunafold agent auth set, then retry.");
    app.set({ status: hub(serverDevice(), "subscription") });
    await settle();
    expect(banner()).toContain("Claude's sign-in on build-box was refused. On your computer, run lunafold agent login claude --on user@server, then retry.");
    // On a computer Claude signs in by itself, also with a key of its own.
    app.set({ status: hub(device(), "api_key") });
    await settle();
    expect(banner()).toContain("Claude's sign-in on Studio MacBook was refused. Run claude there and sign in, then retry.");
  });
});
