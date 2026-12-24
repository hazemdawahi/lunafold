// @vitest-environment happy-dom
import "fake-indexeddb/auto";
import { IDBFactory } from "fake-indexeddb";
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import type { MeResponse } from "../src/contract.ts";
import { setFetch, setSleep } from "../src/api/http.ts";
import { drafts, openInApp } from "../src/files/records.ts";
import { idb } from "../src/lib/idb.ts";
import { app, bootAuth, installGlobalHandlers, LAST_LOOK_KEY, leave, signedIn, signedOut } from "../src/state/app.ts";
import { remember } from "../src/state/remember.ts";
import { hasLeft, hubWaits, LEAVING_KEY, oldSignInEnded } from "../src/state/signOut.ts";
import { confirm, DialogHost } from "../src/ui/dialogs.tsx";
import { draftNames, signOut } from "../src/ui/more/signOut.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, NS, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// A sign-out that the owner asks for (src/state/signOut.ts, src/ui/more/signOut.tsx; contracts/auth.md §5): it holds at
// once and in every tab of the browser, the hub hears of it when it can be reached, and what was never saved is named
// before it goes.

const me: MeResponse = { passkeyId: "psk_1", webSession: { webSessionId: "wss_1", createdAt: 1, lastUsedAt: 1, expiresAt: Date.now() + 86_400_000, passkeyId: "psk_1", userAgent: "UA", current: true } } as never;
let asked: string[] = [];
/** What the hub answers from now on; null while nothing reaches it. */
let hub: ((path: string) => Response) | null = null;

const settle = async () => {
  for (let i = 0; i < 10; i++) await flush();
};
const signIn = () => app.set({ auth: "signed_in", me, stale: false, sessionsLoaded: true, status: status(), sessions: byId(session({ sessionId: "a", title: "Fix the header" })) });
/** What another tab of the browser wrote, as this one hears of it. */
const otherTab = (key: string, newValue: string | null) => window.dispatchEvent(new StorageEvent("storage", { key, newValue }));

beforeAll(() => installGlobalHandlers());
beforeEach(() => {
  localStorage.clear();
  globalThis.indexedDB = new IDBFactory();
  idb._reset();
  asked = [];
  hub = null;
  // One question is asked again when nothing answers: the wait between the two tries is no part of this.
  setSleep(async () => undefined);
  setFetch(async (url, init) => {
    asked.push(`${init.method} ${url}`);
    if (!hub) throw new TypeError("Failed to fetch");
    return hub(url);
  });
});
afterEach(() => {
  setSleep((ms) => new Promise((r) => setTimeout(r, ms)));
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
});

describe("a sign-out", () => {
  it("holds at once while the hub cannot be reached; the next start opens on the sign-in and tells the hub", async () => {
    signIn();
    await leave();
    expect(app.get()).toMatchObject({ auth: "signed_out", sessions: {}, status: null });
    expect(asked).toEqual(["POST /v1/auth/logout"]);
    expect(app.get().toasts.map((t) => t.text)).toEqual(["Signed out here. Your hub could not be reached, so it is told later."]);
    expect(hubWaits()).toBe(true);
    // The browser's cookie may still be good: the page does not go by it.
    asked = [];
    hub = (url) => (url.endsWith("/logout") ? new Response(null, { status: 204 }) : json(200, me));
    app.set({ auth: "unknown" });
    await bootAuth();
    await settle();
    expect(app.get().auth).toBe("signed_out");
    expect(asked).toEqual(["POST /v1/auth/logout"]);
    expect(hubWaits()).toBe(false);
  });

  it("is told to the hub as soon as the browser is online again", async () => {
    signIn();
    await leave();
    asked = [];
    hub = () => new Response(null, { status: 204 });
    window.dispatchEvent(new Event("online"));
    await settle();
    expect(asked).toEqual(["POST /v1/auth/logout"]);
    expect(hubWaits()).toBe(false);
  });

  it("is over at the hub before a new sign-in is asked for, and signing in ends it", async () => {
    signIn();
    await leave();
    asked = [];
    // The hub has ended that sign-in already: nothing is left to tell.
    hub = () => apiError(401, "unauthorized");
    await oldSignInEnded();
    expect([asked, hubWaits()]).toEqual([["POST /v1/auth/logout"], false]);
    await oldSignInEnded();
    expect(asked).toHaveLength(1);
    expect(hasLeft()).toBe(true);
    hub = () => apiError(404, "not_found");
    signedIn(me);
    expect(hasLeft()).toBe(false);
  });

  it("goes to the other tabs, though the hub cannot be asked", async () => {
    signIn();
    otherTab(LEAVING_KEY, "1");
    expect(app.get()).toMatchObject({ auth: "signed_out", sessions: {} });
    expect([hasLeft(), asked]).toEqual([true, []]);
  });

  it("takes the question with it that was open", async () => {
    signIn();
    const answer = confirm("Delete this file?", "It stays in history.");
    signedOut();
    expect(await answer).toBe(false);
  });
});

describe("the copy of the last look", () => {
  it("is not written again by another tab that does not know yet who is signed in", async () => {
    signIn();
    remember();
    expect(localStorage.getItem(LAST_LOOK_KEY)).not.toBeNull();
    // It went in another tab, and the hub does not answer: that may have been a sign-out.
    localStorage.removeItem(LAST_LOOK_KEY);
    otherTab(LAST_LOOK_KEY, null);
    await settle();
    remember();
    expect([app.get().auth, localStorage.getItem(LAST_LOOK_KEY)]).toEqual(["signed_in", null]);
    // It was none: the hub says so, and the page goes on keeping its copy.
    hub = () => json(200, me);
    otherTab(LAST_LOOK_KEY, null);
    await settle();
    remember();
    expect(localStorage.getItem(LAST_LOOK_KEY)).not.toBeNull();
  });
});

describe("the question before a sign-out", () => {
  const dialog = () => document.querySelector('[role="alertdialog"]');
  const press = async (name: string) => {
    [...dialog()!.querySelectorAll("button")].find((b) => b.textContent === name)!.click();
    await settle();
  };
  const draft = (path: string, savedAt: number) => drafts.put({ ns: NS, path, text: "mine", baseEtag: '"c1"', bom: false, eol: "\n", savedAt });

  it("names the changes that were never saved; they go only with a yes", async () => {
    signIn();
    hub = () => new Response(null, { status: 204 });
    const el = document.body.appendChild(document.createElement("div"));
    render(<DialogHost />, el);
    await draft("docs/plan.md", 1);
    await draft("notes.md", 2);
    await openInApp.put({ namespace: NS, path: "a.xlsx", version: 1, contentId: "c1", name: "a.xlsx", openedAt: 1 });
    let done = signOut();
    await settle();
    expect(dialog()!.textContent).toContain("Sign out?notes.md and plan.md have changes that are not saved. They are only on this device, and signing out deletes them.");
    await press("Cancel");
    await done;
    expect([app.get().auth, (await drafts.list()).length, asked]).toEqual(["signed_in", 2, []]);
    done = signOut();
    await settle();
    await press("Sign out");
    await done;
    expect([app.get().auth, await drafts.list(), await openInApp.list()]).toEqual(["signed_out", [], []]);
    expect(asked).toEqual(["POST /v1/auth/logout"]);
    render(null, el);
    el.remove();
  });

  it("is a short one when nothing is lost", async () => {
    signIn();
    const el = document.body.appendChild(document.createElement("div"));
    render(<DialogHost />, el);
    const done = signOut();
    await settle();
    expect(dialog()!.textContent).toBe("Sign out?You sign in again with your passkey.Sign outCancel");
    await press("Cancel");
    await done;
    render(null, el);
    el.remove();
  });

  it("names three files at most", () => {
    expect(["a/one.md"].map((p) => draftNames([p]))).toEqual(["one.md"]);
    expect(draftNames(["one.md", "two.md", "three.md"])).toBe("one.md, two.md and three.md");
    expect(draftNames(["one.md", "two.md", "three.md", "four.md", "five.md"])).toBe("one.md, two.md, three.md and 2 more");
  });
});
