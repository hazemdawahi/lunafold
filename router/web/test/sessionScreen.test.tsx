// @vitest-environment happy-dom
import { render } from "preact";
import { afterEach, describe, expect, it } from "vitest";
import elicRequested from "../../../contracts/examples/stream/CanonicalEvent.elicitation-requested.json";
import permRequested from "../../../contracts/examples/stream/CanonicalEvent.permission-requested.json";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import type { CanonicalEvent, EventsPage, RouterToViewerMsg, SessionDetail } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { onViewerMessage } from "../src/state/app.ts";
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
async function open(answer: (path: string) => Response | Promise<Response>): Promise<() => number> {
  setFetch(async (input) => answer(new URL(input, "https://router.test").pathname));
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
  render(<SessionScreen sessionId={SID} />, root);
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
