// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { JoinRequest } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app } from "../src/state/app.ts";
import { follow, noteMine } from "../src/state/joining.ts";
import { joins, joinShown } from "../src/state/joins.ts";
import { AddComputer, useDoor } from "../src/ui/machines/AddComputer.tsx";
import { JoinCard } from "../src/ui/machines/JoinCard.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { status } from "./helpers/hub.ts";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The card with the number and the line of "Add a computer": what they send, and where nothing of either ever is.

const passkey = vi.hoisted(() => ({ answer: null as null | (() => Promise<unknown>) }));
vi.mock("@simplewebauthn/browser", () => ({ startAuthentication: () => passkey.answer!(), startRegistration: () => Promise.reject(new Error("no")) }));

const now = Date.now();
const ask = (patch: Partial<JoinRequest> = {}): JoinRequest => ({ requestId: "jrq_1", via: "account", state: "asks", name: "MacBook-Air", os: "darwin", arch: "arm64", createdAt: now, expiresAt: now + 600_000, ...patch });

let root: HTMLElement;
let stop: () => void;
let sent: Array<{ path: string; query: string; body: unknown }>;
let answers: Record<string, () => Response>;

beforeEach(() => {
  sent = [];
  answers = {
    "/v1/join-requests/jrq_1/yes/options": () => json(200, { ceremonyId: `cer_${sent.length}`, optionsJSON: { challenge: "x" }, statement: "{}" }),
    "/v1/join-requests/jrq_1/yes": () => json(200, ask({ state: "approved" })),
    "/v1/join-requests/jrq_1/deny": () => new Response(null, { status: 204 }),
    "/v1/join-doors": () => json(201, { code: "K7QM-4XWP", command: "npx lunafold join hub.example/K7QM-4XWP", expiresAt: Date.now() + 600_000 }),
    "/v1/status": () => json(200, app.get().status),
  };
  passkey.answer = async () => ({ id: "cred" });
  setFetch(async (input, init) => {
    const url = new URL(input, "https://hub.example");
    sent.push({ path: url.pathname, query: url.search, body: init?.body ? JSON.parse(String(init.body)) : null });
    return answers[url.pathname]?.() ?? apiError(404, "not_found");
  });
  app.set({ auth: "signed_in", status: status({ joins: [ask()] }), stepUpAt: serverClock.now() });
  stop = follow();
  root = document.createElement("div");
  document.body.appendChild(root);
});
afterEach(() => {
  render(null, root);
  root.remove();
  stop();
  joins.set({ list: [], closed: new Set(), mine: new Set() });
  app.set({ auth: "unknown", status: null, toasts: [], stepUpAt: null });
});

const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};
const show = async (patch: Partial<JoinRequest> = {}) => {
  render(<JoinCard join={ask(patch)} />, root);
  await settle();
};
const card = () => document.querySelector<HTMLElement>('[data-slot="join-card"]')!;
const field = () => card().querySelector("input")!;
const button = (name: string | RegExp) => [...document.querySelectorAll("button")].find((b) => (typeof name === "string" ? b.textContent!.trim() === name : name.test(b.textContent!)))!;
const type = async (text: string) => {
  typeInto(field(), text);
  await settle();
};
/** An answer takes no tap in its first moment (ui/hooks.ts useSettled). */
const calm = () => new Promise((r) => setTimeout(r, 750));
const submit = async () => {
  button(/^Let it in/).click();
  await settle();
};

describe("the card with the number", () => {
  it("asks for what is signed once the number is whole, and sends it after the unlock", async () => {
    await show();
    expect(card().getAttribute("aria-label")).toBe("Add MacBook-Air?");
    expect(card().textContent).toContain("A Mac. Type the number it shows.");
    expect(card().querySelector("label")!.textContent).toBe("The number on MacBook-Air");
    expect([field().inputMode, field().autocomplete, field().name]).toEqual(["numeric", "off", ""]);
    expect(button(/^Let it in/).disabled).toBe(true);
    await calm();
    await type("48");
    expect(sent).toEqual([]);
    await type("482");
    expect(sent).toEqual([{ path: "/v1/join-requests/jrq_1/yes/options", query: "", body: { number: "482" } }]);
    await submit();
    expect(sent.slice(1)).toEqual([{ path: "/v1/join-requests/jrq_1/yes", query: "", body: { ceremonyId: "cer_1", response: { id: "cred" } } }]);
    expect(joinShown(joins.get())?.state).toBe("approved");
    expect(`${location.href} ${JSON.stringify(localStorage)} ${JSON.stringify(sessionStorage)}`).not.toContain("482");
  });

  it("another number is another text to sign", async () => {
    await show();
    await calm();
    await type("482");
    await type("48");
    await type("483");
    await submit();
    expect(sent.map((s) => s.body)).toEqual([{ number: "482" }, { number: "483" }, { ceremonyId: "cer_2", response: { id: "cred" } }]);
  });

  it("a cancelled unlock keeps the number and can be tried again", async () => {
    await show();
    await calm();
    await type("482");
    passkey.answer = () => Promise.reject(Object.assign(new Error("no"), { name: "NotAllowedError" }));
    await submit();
    expect(card().textContent).toContain("Cancelled. Tap again to confirm.");
    expect(field().value).toBe("482");
    expect(joins.get().mine.size).toBe(0);
    passkey.answer = async () => ({ id: "cred" });
    await submit();
    expect(sent.at(-1)!.path).toBe("/v1/join-requests/jrq_1/yes");
  });

  it.each([
    ["invalid_state", 409, "MacBook-Air was answered on another page."],
    ["expired", 410, "MacBook-Air stopped waiting."],
    ["not_found", 404, "MacBook-Air was answered on another page."],
  ])("%s: one line", async (code, http, line) => {
    await show();
    await calm();
    await type("482");
    answers["/v1/join-requests/jrq_1/yes"] = () => apiError(http, code);
    answers["/v1/status"] = () => json(200, status({ joins: [] }));
    await submit();
    expect(app.get().toasts.map((t) => t.text)).toEqual([line]);
    expect(joinShown(joins.get())).toBeNull();
  });

  it("a number that the computer has replaced since: the field is empty again, and nothing has ended", async () => {
    await show();
    await calm();
    await type("482");
    answers["/v1/join-requests/jrq_1/yes"] = () => apiError(409, "invalid_state", { details: { state: "asks" } });
    await submit();
    expect(app.get().toasts).toEqual([]);
    expect(field().value).toBe("");
    expect(card().textContent).toContain("That came too late. Type the number it shows now.");
    expect(app.get().auth).toBe("signed_in");
    expect(joinShown(joins.get())?.requestId).toBe("jrq_1");
  });

  it("a text without a statement is no yes", async () => {
    answers["/v1/join-requests/jrq_1/yes/options"] = () => json(200, { ceremonyId: "cer_x", optionsJSON: { challenge: "x" } });
    await show();
    await calm();
    await type("482");
    await submit();
    expect(card().textContent).toContain("Your hub is older than this page.");
    expect(sent.some((s) => s.path.endsWith("/yes"))).toBe(false);
  });

  it("says that the number was wrong, and starts empty", async () => {
    await show({ wrongNumbers: 1 });
    expect(card().textContent).toContain("That was not the number on MacBook-Air. Type the new one.");
    expect(field().value).toBe("");
    await type("7");
    expect(card().textContent).toContain("A Mac. Type the number it shows.");
  });

  it("Not mine turns it away; one that is gone already is no error", async () => {
    await show();
    await calm();
    answers["/v1/join-requests/jrq_1/deny"] = () => apiError(404, "not_found");
    button("Not mine").click();
    await settle();
    expect(sent.map((s) => s.path)).toEqual(["/v1/join-requests/jrq_1/deny"]);
    expect(app.get().toasts).toEqual([]);
    expect(joinShown(joins.get())).toBeNull();
  });

  it("Not mine takes a yes back while the number is being checked, and says nothing of another page", async () => {
    app.set({ status: status({ joins: [ask({ state: "approved" })] }) });
    noteMine("jrq_1", true);
    await show({ state: "approved" });
    expect(card().textContent).toContain("MacBook-Air is checking the number.");
    await calm();
    // The hub's list says it before the answer comes.
    answers["/v1/join-requests/jrq_1/deny"] = () => {
      app.set({ status: status({ joins: [] }) });
      return new Response(null, { status: 204 });
    };
    button("Not mine").click();
    await settle();
    expect(sent.map((s) => s.path)).toEqual(["/v1/join-requests/jrq_1/deny"]);
    expect(app.get().toasts).toEqual([]);
    expect(joinShown(joins.get())).toBeNull();
  });

  it.each([
    ["already_resolved", 409, "MacBook-Air is in already. You can remove it on its page.", null],
    ["unavailable", 503, "Your hub is busy. Try again in a moment.", "jrq_1"],
  ])("Not mine while the number is being checked, and the hub says %s: it says so", async (code, http, line, after) => {
    app.set({ status: status({ joins: [ask({ state: "approved" })] }) });
    noteMine("jrq_1", true);
    await show({ state: "approved" });
    await calm();
    answers["/v1/join-requests/jrq_1/deny"] = () => apiError(http, code);
    button("Not mine").click();
    await settle();
    expect(app.get().toasts.map((t) => t.text)).toEqual([line]);
    expect(joinShown(joins.get())?.requestId ?? null).toBe(after);
  });

  it("a name with markup is text, and when another one asks too the card says so and when this one asked", async () => {
    app.set({ status: status({ joins: [ask({ name: "work-pc" }), ask({ requestId: "jrq_2", name: "<img src=x>", createdAt: now - 120_000 })] }) });
    await show({ name: "<img src=x>", createdAt: now - 120_000 });
    expect(card().querySelector("img")).toBeNull();
    expect(card().querySelector("h2")!.textContent).toBe("Add <img src=x>?");
    expect(card().textContent).toContain("Two computers ask. A Mac, asked 2 min ago. Type the number it shows.");
  });

  it("a line that another computer used too: the card says so", async () => {
    await show({ via: "line", lineUsedTwice: true });
    expect(card().textContent).toContain("A Mac. Type the number it shows. Another computer used the same line: if yours shows no number, tap Not mine.");
  });
});

describe("Add a computer", () => {
  const status_ = () => root.querySelector('[data-slot="join-door"] > [role="status"]')!.textContent!;
  /** The sheet keeps the line (ConnectSheet.tsx). */
  const Sheet = () => <AddComputer line={useDoor()} />;

  it("shows the line by name at once, and the one with a code after a tap", async () => {
    app.set({ status: status({ joins: [] }) });
    const name = app.get().status!.spaces[0]!.name;
    render(<Sheet />, root);
    expect(root.querySelector('[aria-label="Add a computer: command"]')!.textContent).toBe(`npx lunafold join ${name}`);
    expect(sent).toEqual([]);
    expect(status_()).toBe("No Cloudflare sign-in on that computer?");
    button("Use this line").click();
    await settle();
    expect(sent).toEqual([{ path: "/v1/join-doors", query: "", body: {} }]);
    expect(root.querySelector('[aria-label="Line without Cloudflare"]')!.textContent).toBe("npx lunafold join hub.example/K7QM-4XWP");
    expect(status_()).toMatch(/^Works once, until \d+:\d\d/);
    expect(document.activeElement!.getAttribute("data-slot")).toBe("copy-button");
    expect(`${location.href} ${JSON.stringify(localStorage)} ${JSON.stringify(sessionStorage)}`).not.toContain("K7QM");
    // The first computer that asks with it has used it up, also once that request is gone.
    app.set({ status: status({ joins: [ask({ via: "line", createdAt: Date.now() })] }) });
    await settle();
    expect(status_()).toContain("This line has ended.");
    app.set({ status: status({ joins: [] }) });
    await settle();
    expect(root.textContent).not.toContain("K7QM");
    button("New line").click();
    await settle();
    expect(status_()).toContain("Works once");
  });
});
