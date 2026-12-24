// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { SessionRequest } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, onViewerMessage } from "../src/state/app.ts";
import { NewSessionSheet } from "../src/ui/sessions/NewSessionSheet.tsx";
import { SessionsScreen } from "../src/ui/sessions/SessionsScreen.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { render } from "./helpers/render.ts";

// A new session that could not start (files-api.md §10.3, push.md §1). It rings, and the tap leads to the list: there it
// stays, as what it is, until its owner has closed it.

const FAILED: SessionRequest = {
  requestId: "req_01mb2k7q4r8s9t0v1w2x3y4z5c",
  state: "failed",
  pausedReason: null,
  sessionId: null,
  error: { code: "create_failed", message: "npm is missing", retryable: false, details: {} },
  createdAt: 1_797_431_400_000,
  updatedAt: 1_797_431_405_000,
};
const ASKED: SessionRequest = { ...FAILED, requestId: "req_01mb2k7q4r8s9t0v1w2x3y4z5d", state: "pending", pausedReason: "trust_needed", error: null, spaceId: "spc_1", cwd: "docs", trust: { spaceId: "spc_1", cwd: "docs", listedAt: 7, groups: [], changes: [] } };

let root: HTMLElement;
let calls: string[];
/** What the router answers to the next request. */
let answer: () => Response;

const later = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const button = (within: Element, name: string) => [...within.querySelectorAll("button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent) === name)!;

beforeEach(() => {
  calls = [];
  answer = () => json(200, { ...FAILED, state: "cancelled" });
  setFetch(async (input, init) => {
    calls.push(`${init.method ?? "GET"} ${input}`);
    return answer();
  });
  root = document.body.appendChild(document.createElement("div"));
});
afterEach(async () => {
  render(null, root);
  root.remove();
  app.set({ sessions: {}, sessionsLoaded: false, requests: [], openRequest: null });
  // A closed dialog gives the focus back a moment later.
  await later(20);
});

describe("a new session that could not start", () => {
  it("is in the list as an error, beside one that asks, and its line opens it", () => {
    app.set({ sessionsLoaded: true, requests: [FAILED, ASKED] });
    render(<SessionsScreen />, root);
    const rows = [...root.querySelectorAll<HTMLElement>('[data-slot="sessions-waiting"] [data-slot="request-row"]')];
    const chips = (row: HTMLElement) => [...row.querySelectorAll("[data-tone]")].map((c) => `${c.getAttribute("data-tone")} ${c.textContent}`);
    // Each line has its chip twice: under the title on a phone, and in the table's column.
    expect(rows.map(chips)).toEqual([
      ["red Error", "red Error"],
      ["gold Needs you", "gold Needs you"],
    ]);
    expect(rows.map((r) => r.querySelector("span span span")!.textContent)).toEqual(["New session", "New session in docs"]);
    rows[0]!.click();
    expect(app.get().openRequest).toBe(FAILED);
  });

  it("says what went wrong, and closing it takes it off the owner's list", async () => {
    let closed = 0;
    render(<NewSessionSheet asked={FAILED} onClose={() => closed++} />, root);
    expect(dialog()!.querySelector('[role="alert"]')!.textContent).toBe("The session could not be created. npm is missing");
    button(dialog()!, "Close").click();
    await later(0);
    expect([closed, calls]).toEqual([1, [`DELETE /v1/session-requests/${FAILED.requestId}`]]);
  });

  it("closes also when the router does not take it: the line stays, to close again", async () => {
    answer = () => apiError(503, "unavailable");
    let closed = 0;
    render(<NewSessionSheet asked={FAILED} onClose={() => closed++} />, root);
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", cancelable: true }));
    await later(0);
    expect([closed, calls]).toEqual([1, [`DELETE /v1/session-requests/${FAILED.requestId}`]]);
  });

  it("one that waits for a sign-in says so, and closing it only leaves it in the list", async () => {
    const waits: SessionRequest = { ...FAILED, requestId: "req_01mb2k7q4r8s9t0v1w2x3y4z5e", state: "pending", pausedReason: "agent_auth_missing", error: null };
    answer = () => json(200, waits);
    app.set({ sessionsLoaded: true, requests: [waits] });
    let closed = 0;
    render(<NewSessionSheet asked={waits} onClose={() => closed++} />, root);
    expect(dialog()!.querySelector('[role="status"]')!.textContent).toContain("Claude is not signed in on this session's machine.");
    button(dialog()!, "Close").click();
    render(<SessionsScreen />, root);
    await later(0);
    expect([closed, app.get().openRequest]).toEqual([1, null]);
    expect(root.querySelector('[data-slot="request-row"] [data-tone]')!.textContent).toBe("Needs you");
  });

  it("one whose server is offline waits in the list as paused: closed, it comes back by itself, once, when it needs its owner", async () => {
    const waits: SessionRequest = { ...ASKED, pausedReason: "machine_offline", trust: undefined };
    answer = () => json(200, waits);
    const list = (requests: SessionRequest[]) => onViewerMessage({ v: 1, ts: 1, type: "sessions.changed", sessions: [], removed: [], requests });
    list([waits]);
    render(<NewSessionSheet asked={waits} onClose={() => undefined} />, root);
    button(dialog()!, "Close").click();
    render(<SessionsScreen />, root);
    await later(20);
    expect(app.get().openRequest).toBeNull();
    expect([...root.querySelectorAll('[data-slot="request-row"]')].map((row) => [row.closest("section")?.dataset.slot, row.querySelector("[data-tone]")?.textContent])).toEqual([["sessions-recent", "Paused"]]);
    list([ASKED]);
    expect(app.get().openRequest).toEqual(ASKED);
    app.set({ openRequest: null });
    list([ASKED]);
    expect(app.get().openRequest).toBeNull();
  });

  it("a question that is only closed stays: it still waits for its answer", async () => {
    let closed = 0;
    render(<NewSessionSheet asked={ASKED} onClose={() => closed++} />, root);
    button(dialog()!, "Close").click();
    await later(0);
    // Its button readies the passkey, and nothing is deleted.
    expect([closed, calls.filter((c) => !c.includes("/v1/auth/"))]).toEqual([1, []]);
  });
});
