// @vitest-environment happy-dom
import { render } from "preact";
import { afterEach, describe, expect, it } from "vitest";
import elicRequested from "../../../contracts/examples/stream/CanonicalEvent.elicitation-requested.json";
import permRequested from "../../../contracts/examples/stream/CanonicalEvent.permission-requested.json";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import type { CanonicalEvent, DeploymentStatus, EventsPage, RouterToViewerMsg, SessionDetail } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, onViewerMessage } from "../src/state/app.ts";
import { DialogHost } from "../src/ui/dialogs.tsx";
import { SessionScreen } from "../src/ui/sessions/SessionScreen.tsx";
import { agentChunk, turnStarted } from "./helpers/events.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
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

/** Lets fetches, Preact's renders and animation frames run. */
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

  const banner = () => root!.querySelector(".banner");
  const dialog = () => root!.querySelector('[role="dialog"]');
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
    await tap(banner(), "Stop and switch now");
    expect(dialog()?.getAttribute("aria-label")).toBe("Stop and switch now?");
    expect(dialog()?.textContent).toContain("The reply stops on the cloud machine and continues on your laptop.");
    await tap(dialog(), "Stop and switch now");
    expect(sent).toEqual([{ when: "now" }]);
  });

  it("a move names where the session goes, also while the side it leaves still holds the lease", async () => {
    await show({ ...idle, state: "handoff", canSwitchToLaptop: undefined, lease: revoking } as unknown as SessionDetail);
    expect(banner()?.textContent).toBe("Moving the session to your laptop…");
    await push({ state: "handoff", where: "laptop", lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "granted" } });
    expect(banner()?.textContent).toBe("Moving the session to your laptop…");
    await push({ state: "handoff", where: "laptop", lease: { ...detail.lease, holderDeviceId: LAPTOP, status: "revoking" } });
    expect(banner()?.textContent).toBe("Moving the session to the cloud machine…");
    await push({ state: "handoff", where: "cloud", lease: { ...detail.lease, status: "granted" } });
    expect(banner()?.textContent).toBe("Moving the session to the cloud machine…");
  });
});
