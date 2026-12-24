// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import elicRequested from "../../../contracts/examples/stream/CanonicalEvent.elicitation-requested.json";
import permRequested from "../../../contracts/examples/stream/CanonicalEvent.permission-requested.json";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import deviceExample from "../../../contracts/examples/files-api/Device.json";
import type { CanonicalEvent, DeploymentStatus, EventsPage, RouterToViewerMsg, SessionDetail } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, onViewerMessage } from "../src/state/app.ts";
import { DialogHost } from "../src/ui/dialogs.tsx";
import { SessionScreen } from "../src/ui/sessions/SessionScreen.tsx";
import { agentChunk, turnStarted } from "./helpers/events.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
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

let root: HTMLElement | null = null;
let observer: MutationObserver | null = null;
afterEach(() => {
  observer?.disconnect();
  observer = null;
  if (root) render(null, root);
  root?.remove();
  root = null;
});

function page(events: CanonicalEvent[]): EventsPage {
  return { events, firstSeq: events[0]?.seq ?? null, lastSeq: events[events.length - 1]?.seq ?? null, hasMoreBefore: true, hasMoreAfter: false } as unknown as EventsPage;
}

/** Lets fetches, React's renders and animation frames run. */
async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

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
    const mounted = await open((path) => {
      if (path === `/v1/sessions/${SID}`) return json(200, detail);
      if (path === `/v1/sessions/${SID}/events`) return json(200, page(newer));
      return apiError(404, "not_found");
    });
    expect(root!.querySelector(CARDS)?.textContent).toContain("Run go test ./...");
    expect(mounted()).toBe(1);
  });

  it("shows new requests once when their events and the changed session come before the next frame", async () => {
    const before = { ...detail, state: "running", lastSeq: 112, pendingInputs: 0, permissions: [], elicitations: [] } as unknown as SessionDetail;
    const mounted = await open((path) => {
      if (path === `/v1/sessions/${SID}`) return json(200, before);
      if (path === `/v1/sessions/${SID}/events`) return json(200, page(history));
      return apiError(404, "not_found");
    });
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

describe("SessionScreen live reply, working line and mode (docs/LAUNCH.md items 10 and 11)", () => {
  const running = { ...detail, state: "running", lastSeq: 112, pendingInputs: 0, permissions: [], elicitations: [], queue: [], queueLength: 0 } as unknown as SessionDetail;
  const line = () => root!.querySelector('[data-slot="working-line"]')!.textContent;
  const live = () => root!.querySelector('[data-live="true"]');
  const replies = () => [...root!.querySelectorAll('[data-slot="msg-assistant"]')].map((e) => e.textContent);
  /** One frame of live updates as the router relays it to a subscribed page (stream.md §6 `session.ephemeral`). */
  const ephemeral = (n: number, update: Record<string, unknown>) =>
    onViewerMessage({ v: 1, type: "session.ephemeral", ts: 1, sessionId: SID, afterSeq: 112, events: [{ n, ts: 1_797_431_400_000 + n, update }] } as unknown as RouterToViewerMsg);
  const show = (d: SessionDetail, events = history) =>
    open((path) => {
      if (path === `/v1/sessions/${SID}`) return json(200, d);
      if (path === `/v1/sessions/${SID}/events`) return json(200, page(events));
      return apiError(404, "not_found");
    });

  it("shows text while it is written, says what the agent does, and lets the canonical message take the live text's place", async () => {
    await show(running);
    expect(replies()).toEqual(["Running them now."]);
    expect(line()).toBe("Claude is thinking");
    // The adapter's text deltas of one message (messageId = the API message id), as the runner coalesces them.
    ephemeral(1, { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "The tests" }, messageId: "msg_01Live" });
    await settle();
    expect(live()?.textContent).toBe("The tests");
    expect(line()).toBe("Claude is writing");
    ephemeral(2, { sessionUpdate: "agent_message_chunk", content: { type: "text", text: " pass now." }, messageId: "msg_01Live" });
    await settle();
    expect(live()?.textContent).toBe("The tests pass now.");
    expect(replies()).toEqual(["Running them now.", "The tests pass now."]);
    ephemeral(3, { sessionUpdate: "tool_call", toolCallId: "toolu_01Live", title: "git status", kind: "execute", status: "in_progress" });
    await settle();
    expect(line()).toBe("Claude is running a tool: git status");
    // The transcript's record of the message arrives: one message, no longer live.
    onViewerMessage({ v: 1, type: "session.events", ts: 1, sessionId: SID, events: [agentChunk(113, "msg_01Live", 0, "The tests pass now.")], replay: null } as unknown as RouterToViewerMsg);
    await settle();
    expect(live()).toBeNull();
    expect(replies()).toEqual(["Running them now.", "The tests pass now."]);
    onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: { ...running, state: "awaiting_permission" } } as unknown as RouterToViewerMsg);
    await settle();
    expect(line()).toBe("Claude is waiting for you");
    onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: { ...running, state: "idle", currentTurn: null } } as unknown as RouterToViewerMsg);
    await settle();
    expect(line()).toBe("");
  });

  it("names the mode in the header, and is a picker only for a session the router offers the change for", async () => {
    await show(running);
    expect(root!.querySelector('[data-slot="mode-picker"]')).toBeNull();
    expect(root!.querySelector('[data-slot="mode-label"]')!.textContent).toBe("Mode: Ask me");
    onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: { ...running, canSetAgentMode: true, agentModeId: "acceptEdits" } } as unknown as RouterToViewerMsg);
    await settle();
    expect(root!.querySelector('[data-slot="mode-label"]')).toBeNull();
    expect(root!.querySelector('[data-slot="mode-picker"]')!.getAttribute("aria-label")).toBe("Mode: Accept edits. Change mode");
  });

  it("shows the owner's pick that no agent runs in yet as the chosen mode, and says when it applies (D-143)", async () => {
    const picker = () => root!.querySelector('[data-slot="mode-picker"]')!;
    const changed = async (patch: Record<string, unknown>) => {
      onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: { ...running, canSetAgentMode: true, ...patch } } as unknown as RouterToViewerMsg);
      await settle();
    };
    // No device holds the session: the router keeps the pick for the next message.
    await show({ ...running, state: "idle", currentTurn: null, canSetAgentMode: true, agentModeId: "default", wantedAgentModeId: "acceptEdits", lease: null } as unknown as SessionDetail);
    expect(picker().getAttribute("aria-label")).toBe("Mode: Accept edits, applies with the next message. Change mode");
    expect(picker().textContent).toBe("Accept edits");
    // A device holds it and has not answered yet.
    await changed({ agentModeId: "default", wantedAgentModeId: "acceptEdits" });
    expect(picker().getAttribute("aria-label")).toBe("Mode: Accept edits, not applied yet. Change mode");
    // The agent runs in it: the router sends no wish any more.
    await changed({ agentModeId: "acceptEdits" });
    expect(picker().getAttribute("aria-label")).toBe("Mode: Accept edits. Change mode");
    // A session the router takes no change for names the mode, with the pick it still keeps.
    await changed({ canSetAgentMode: undefined, state: "handoff", agentModeId: "acceptEdits", wantedAgentModeId: "plan" });
    expect(root!.querySelector('[data-slot="mode-picker"]')).toBeNull();
    expect(root!.querySelector('[data-slot="mode-label"]')!.textContent).toBe("Mode: Plan");
    // It gets another agent for the pick and goes nowhere, so its state does not say that it moves.
    expect(root!.querySelector("header")!.textContent).toContain("Changing mode");
    await changed({ canSetAgentMode: undefined, state: "handoff", agentModeId: "acceptEdits", lease: { ...running.lease, status: "revoking" } });
    expect(root!.querySelector("header")!.textContent).toContain("Moving");
  });

  it("is gold while Bypass permissions is on: picked, or left while the machine that holds the session still runs in it", async () => {
    const tone = () => root!.querySelector('[data-slot="mode-picker"]')!.getAttribute("data-tone");
    const changed = async (patch: Record<string, unknown>) => {
      onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: { ...running, canSetAgentMode: true, ...patch } } as unknown as RouterToViewerMsg);
      await settle();
    };
    await show({ ...running, canSetAgentMode: true, agentModeId: "auto" } as unknown as SessionDetail);
    expect(tone()).toBeNull();
    await changed({ agentModeId: "bypassPermissions" });
    expect(tone()).toBe("gold");
    // The owner picked Ask me, and the machine has not answered.
    await changed({ agentModeId: "bypassPermissions", wantedAgentModeId: "default" });
    expect(root!.querySelector('[data-slot="mode-picker"]')!.getAttribute("aria-label")).toBe("Mode: Ask me, not applied yet. Change mode");
    expect(tone()).toBe("gold");
    // No machine holds it: the next message runs in Ask me.
    await changed({ agentModeId: "bypassPermissions", wantedAgentModeId: "default", lease: null, state: "idle", currentTurn: null });
    expect(tone()).toBeNull();
    // Picked, and there with the next message.
    await changed({ agentModeId: "default", wantedAgentModeId: "bypassPermissions", lease: null, state: "idle", currentTurn: null });
    expect(tone()).toBe("gold");
  });

  it("links a file the agent names to this chat with the file open beside it; web links stay web links", async () => {
    await show(running, [...history, agentChunk(113, "m113", 0, "See [the plan](docs/plan.md), `x` and [the site](https://example.com).")]);
    const links = [...root!.querySelectorAll('[data-slot="msg-assistant"] a')].map((a) => [a.textContent, a.getAttribute("href")]);
    expect(links).toEqual([
      ["the plan", `#/s/${SID}?doc=${detail.spaceId}%3Alunafold%2Fdocs%2Fplan.md`],
      ["the site", "https://example.com/"],
    ]);
  });
});

describe("SessionScreen Switch to laptop (modes.md §4.1, D-129)", () => {
  const LAPTOP = "dev_01m2h6rpe8nq3q1hhw4qwhkr9d";
  const quiet = { permissions: [], elicitations: [], pendingInputs: 0 };
  const idle = { ...detail, ...quiet, state: "idle", currentTurn: null, canSwitchToLaptop: true } as unknown as SessionDetail;
  const busy = { ...detail, ...quiet, state: "running", canSwitchToLaptop: true } as unknown as SessionDetail;
  const revoking = { ...detail.lease!, status: "revoking" };
  let sent: unknown[] = [];

  afterEach(() => {
    app.set({ status: null });
    sent = [];
  });

  /** Opens the session; bring-back requests are recorded in `sent`. */
  async function show(d: SessionDetail): Promise<void> {
    await open((path, init) => {
      if (path === `/v1/sessions/${SID}`) return json(200, d);
      if (path === `/v1/sessions/${SID}/events`) return json(200, page(history));
      if (path === `/v1/sessions/${SID}/bring-back` && init.method === "POST") {
        const body = JSON.parse(String(init.body)) as { when: string };
        sent.push(body);
        return json(202, { session: { ...d, state: "handoff", lease: revoking, canSwitchToLaptop: undefined, switchAtTurnEnd: body.when === "turn_end" && d.state !== "idle" ? true : undefined } });
      }
      return apiError(404, "not_found");
    });
  }

  const banner = () => root!.querySelector('[data-slot="session-banner"]');
  const dialog = () => document.querySelector('[role="alertdialog"]');
  const buttons = (within: Element | null) => [...(within?.querySelectorAll("button") ?? [])];
  const button = (within: Element | null, text: string) => buttons(within).find((b) => b.textContent?.trim() === text);
  async function tap(within: Element | null, text: string): Promise<void> {
    const b = button(within, text);
    expect(b, text).toBeDefined();
    b!.click();
    await settle();
  }
  const push = async (patch: Record<string, unknown>) => {
    onViewerMessage({ v: 1, type: "session.changed", ts: 1, session: { ...detail, ...quiet, ...patch } } as unknown as RouterToViewerMsg);
    await settle();
  };

  it("an idle session that stays on the cloud machine says so; Switch to laptop asks once and sends turn_end", async () => {
    await show(idle);
    expect(banner()?.textContent).toContain("On the cloud machine. It stays there until you switch it to your laptop.");
    expect(banner()?.textContent).not.toContain("your next prompt starts it");
    await tap(banner(), "Switch to laptop");
    expect(dialog()?.getAttribute("aria-label")).toBe("Switch to your laptop?");
    expect(dialog()?.textContent).toContain("The session moves from the cloud machine to your laptop.");
    expect(buttons(dialog()).map((b) => b.textContent)).toEqual(["Switch", "Cancel"]);
    await tap(dialog(), "Switch");
    expect(sent).toEqual([{ when: "turn_end" }]);
    expect(dialog()).toBeNull();
  });

  it("adds that the stopped cloud machine starts with the next prompt", async () => {
    app.set({ status: statusExample as unknown as DeploymentStatus });
    await show(idle);
    expect(banner()?.textContent).toContain("It stays there until you switch it to your laptop. The cloud machine is stopped; your next prompt starts it.");
    app.set({ status: { ...statusExample, machine: { ...statusExample.machine, state: "ready" } } as unknown as DeploymentStatus });
    await settle();
    expect(banner()?.textContent).toContain("On the cloud machine.");
    expect(banner()?.textContent).not.toContain("your next prompt starts it");
  });

  it("shows no switch for a cloud session that does not stay there", async () => {
    await show({ ...idle, canSwitchToLaptop: undefined } as unknown as SessionDetail);
    expect(banner()).toBeNull();
    expect(button(root, "Switch to laptop")).toBeUndefined();
  });

  it("a busy session offers Switch when this reply ends (first) and Stop and switch now", async () => {
    await show(busy);
    expect(banner()?.textContent).toContain("Working on the cloud machine. It stays there until you switch it to your laptop.");
    await tap(banner(), "Switch to laptop");
    expect(dialog()?.textContent).toContain("It can move when this reply ends, or the reply stops on the cloud machine now and continues on your laptop.");
    expect(buttons(dialog()).map((b) => b.textContent)).toEqual(["Switch when this reply ends", "Stop and switch now", "Cancel"]);
    expect(button(dialog(), "Switch when this reply ends")!.className).toContain("primary");
    await tap(dialog(), "Switch when this reply ends");
    expect(sent).toEqual([{ when: "turn_end" }]);
    await tap(banner(), "Switch to laptop");
    await tap(dialog(), "Stop and switch now");
    expect(sent).toEqual([{ when: "turn_end" }, { when: "now" }]);
    await tap(banner(), "Switch to laptop");
    await tap(dialog(), "Cancel");
    expect(sent).toHaveLength(2);
  });

  it("while a switch waits for the reply, the banner says so and offers Stop and switch now after a confirm", async () => {
    await show({ ...busy, state: "handoff", lease: revoking, canSwitchToLaptop: undefined, switchAtTurnEnd: true } as unknown as SessionDetail);
    expect(banner()?.textContent).toContain("Moving to your laptop when this reply ends.");
    expect(banner()?.textContent).not.toContain("Moving the session");
    // The reply goes on meanwhile, so what Claude does and Stop stay.
    expect(root!.querySelector('[data-slot="working-line"]')?.getAttribute("data-kind")).toBe("thinking");
    expect(root!.querySelector('button[aria-label="Stop the reply"]')).not.toBeNull();
    await tap(banner(), "Stop and switch now");
    expect(dialog()?.getAttribute("aria-label")).toBe("Stop and switch now?");
    expect(dialog()?.textContent).toContain("The reply stops on the cloud machine and continues on your laptop.");
    await tap(dialog(), "Stop and switch now");
    expect(sent).toEqual([{ when: "now" }]);
  });

  it("a paused session on the cloud machine offers the laptop where a retry does not help", async () => {
    await show({ ...idle, state: "paused", pausedReason: "machine_offline" } as unknown as SessionDetail);
    expect(banner()?.textContent).toContain("Paused. The cloud machine is off or not connected. This session waits for it.");
    await tap(banner(), "Switch to laptop");
    await tap(dialog(), "Switch");
    expect(sent).toEqual([{ when: "turn_end" }]);
    await push({ state: "paused", pausedReason: "machine_start_failed", canSwitchToLaptop: true });
    expect(buttons(banner()).map((b) => b.textContent)).toEqual(["Retry"]);
    await push({ state: "paused", pausedReason: "laptop_away", where: "laptop" });
    expect(banner()?.textContent).toBe("Paused. Your laptop is asleep or offline. Open it, and this session goes on.");
  });

  it("says that a session moves only while the side it leaves still has it, else that it starts there", async () => {
    const chip = () => root!.querySelector('[data-slot="screen-header"] [data-slot="badge"]')?.textContent;
    await show({ ...idle, state: "handoff", canSwitchToLaptop: undefined, lease: revoking } as unknown as SessionDetail);
    expect([banner()?.textContent, chip()]).toEqual(["Moving the session to your laptop…", "Moving"]);
    await push({ state: "handoff", where: "laptop", lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "granted" } });
    expect([banner()?.textContent, chip()]).toEqual(["Starting on your laptop…", "Starting"]);
    await push({ state: "handoff", where: "laptop", lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "revoking" } });
    expect(banner()?.textContent).toBe("Moving the session to the cloud machine…");
    await push({ state: "handoff", where: "laptop", lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "revoking" }, moveAtTurnEnd: detail.lease!.holderDeviceId });
    expect(banner()?.textContent).toBe("Moving to the cloud machine when this reply ends.");
    // The whole start of a stopped cloud machine.
    await push({ state: "handoff", where: "cloud", lease: null });
    expect([banner()?.textContent, chip()]).toEqual(["Starting on the cloud machine…", "Starting"]);
  });
});

describe("SessionScreen when Claude could not sign in (modes.md §3.2)", () => {
  const MACHINE = statusExample.machine.deviceId;
  const failed = { ...detail, permissions: [], elicitations: [], pendingInputs: 0, state: "paused", pausedReason: "agent_auth_failed", lease: null, lastHolderDeviceId: MACHINE };
  const status = (provider: string, kind: string, auth: string) => {
    const device = { ...deviceExample, deviceId: MACHINE, kind, agents: [{ ...deviceExample.agents[0], kind: auth, ok: false }] };
    return { ...statusExample, machine: { ...statusExample.machine, provider }, devices: [device] } as unknown as DeploymentStatus;
  };
  afterEach(() => app.set({ status: null }));

  it("names the command for a new API key where the machine uses one, and else Claude's own sign-in", async () => {
    app.set({ status: status("own", "machine", "api_key") });
    await open((path) => (path === `/v1/sessions/${SID}` ? json(200, failed) : path === `/v1/sessions/${SID}/events` ? json(200, page(history)) : apiError(404, "not_found")));
    const banner = () => root!.querySelector('[data-slot="session-banner"]')?.textContent;
    expect(banner()).toContain("Anthropic refused the API key on this session's machine. On your computer, run `lunafold agent auth set --ssh user@server --now`, then retry.");
    app.set({ status: status("fly", "machine", "api_key") });
    await settle();
    expect(banner()).toContain("On your computer, run `lunafold agent auth set`, then retry.");
    for (const other of [status("own", "machine", "subscription"), status("own", "laptop", "api_key")]) {
      app.set({ status: other });
      await settle();
      expect(banner()).toContain("For a server, run `lunafold agent login claude --on user@server` on your computer. On a computer, run `claude` there. Then retry.");
    }
  });
});
