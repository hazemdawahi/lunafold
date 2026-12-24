// @vitest-environment happy-dom
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import addressExample from "../../../contracts/examples/push/AddPushAddressRequest.json";
import type { PushStatus } from "../src/contract.ts";
import { serverClock } from "../src/lib/clock.ts";
import { handheld, installPush, look, push, remove, screenNow, sendTest, setSwitch, signOutPush, turnOff, turnOn } from "../src/state/push.ts";
import { OPEN_PATH } from "../src/sw/notification.ts";
import { browser, OTHER_KEY, PushRouter } from "./helpers/pushBrowser.ts";

// Notifications, the page's side (push.md §4, §6, §8): this browser's address, what rang while the page was in the
// back, and what the page says about its owner.

const IPHONE = "Mozilla/5.0 (iPhone; CPU iPhone OS 27_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Mobile/15E148 Safari/604.1";
const MAC = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Safari/605.1.15";
const LINUX = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/160.0.0.0 Safari/537.36";
const ANDROID = "Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/160.0.0.0 Mobile Safari/537.36";
const SESSION = "/#/s/5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73";

let router: PushRouter;
let visible = true;
const tell = vi.fn();

function agent(userAgent: string, maxTouchPoints = 0, standalone = false): void {
  for (const [name, value] of Object.entries({ userAgent, maxTouchPoints, standalone })) Object.defineProperty(navigator, name, { configurable: true, value });
}

function setVisible(v: boolean): void {
  visible = v;
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeAll(() => {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (visible ? "visible" : "hidden") });
  browser.reset();
  installPush(tell);
});

beforeEach(() => {
  (window as unknown as { happyDOM: { setURL(url: string): void } }).happyDOM.setURL("https://hub.test/");
  localStorage.clear();
  document.body.innerHTML = "";
  agent(LINUX);
  browser.reset();
  router = new PushRouter().install();
  tell.mockReset();
  push.set({ here: null, status: null, error: null, pushId: null, cardClosed: false });
});

afterEach(() => {
  visible = true;
  serverClock.reset();
  vi.restoreAllMocks();
});

const pause = () => new Promise((r) => setTimeout(r, 5));
const here = () => push.get().here;
const mine = () => push.get().pushId;

/** This browser is on: it has a subscription, and the router its address. */
async function on(): Promise<void> {
  await look();
  expect(await turnOn()).toBe(true);
  router.requests.length = browser.calls.length = 0;
}

describe("turning it on", () => {
  it("subscribes in the tap itself with the router's key, and gives the router the address and nothing else", async () => {
    await look();
    expect(here()).toBe("off");
    const tap = turnOn();
    // Nothing was awaited: Safari asks for the permission only in the tap's own handler.
    expect(browser.calls).toEqual(["subscribe key"]);
    expect(await tap).toBe(true);
    expect(router.requests).toEqual([
      { call: "GET /", body: undefined },
      { call: "POST /addresses", body: { ...addressExample, endpoint: "https://web.push.apple.com/1" } },
    ]);
    expect([here(), mine(), push.get().status!.addresses.map((a) => a.pushId)]).toEqual(["on", "psh_mine1", ["psh_mine1"]]);
  });

  it("without a yes it stays off, and a yes that comes later counts by itself", async () => {
    browser.answer = "default";
    await look();
    expect([await turnOn(), here()]).toEqual([false, "off"]);
    await look();
    expect([here(), router.calls()]).toEqual(["off", ["GET /", "GET /"]]);
    browser.permission = "granted";
    await look();
    expect([here(), router.listed()]).toEqual(["on", ["psh_mine1"]]);
  });

  it("a look that began before the tap does not undo it", async () => {
    await look();
    let go!: () => void;
    router.slow = new Promise((r) => (go = r));
    const before = look();
    const tap = turnOn();
    await pause();
    go();
    await Promise.all([before, tap]);
    expect([here(), mine(), router.listed()]).toEqual(["on", "psh_mine1", ["psh_mine1"]]);
    expect(browser.calls).toEqual(["subscribe key"]);
  });

  it("a no shows as blocked", async () => {
    browser.answer = "denied";
    await look();
    expect([await turnOn(), here()]).toEqual([false, "blocked"]);
  });

  it("says so when the browser's push service does not answer, and when the page is not ready", async () => {
    browser.serviceDown = true;
    await look();
    await expect(turnOn()).rejects.toThrow("This browser did not reach its push service. Try again in a moment.");
    expect(here()).toBe("off");
    browser.registration.active = null;
    await expect(turnOn()).rejects.toThrow("Not ready yet. Try again in a moment.");
  });
});

describe("every opening and return to the front", () => {
  it("clears what this browser shows and sends its address again", async () => {
    await on();
    browser.shown = 3;
    await look();
    expect([browser.closed, browser.shown]).toEqual([3, 0]);
    expect([router.calls(), browser.calls]).toEqual([["GET /", "POST /addresses"], []]);
    expect([here(), router.listed()]).toEqual(["on", ["psh_mine1"]]);
  });

  it("a new page knows its own address before the router has taken it again", async () => {
    await on();
    push.set({ here: null, pushId: null });
    const seen: unknown[] = [];
    const stop = push.subscribe((s) => seen.push([s.here, s.pushId]));
    await look();
    stop();
    expect(seen).toEqual([
      [null, "psh_mine1"],
      ["on", "psh_mine1"],
    ]);
  });

  it("sends nothing for a browser that is off, and asks nothing on a page in the back", async () => {
    browser.permission = "granted";
    await look();
    expect([here(), router.calls(), browser.calls]).toEqual(["off", ["GET /"], []]);
    visible = false;
    await look();
    expect(router.calls()).toEqual(["GET /"]);
  });

  it.each([
    ["the router has another key", () => (router.status.publicKey = OTHER_KEY), "subscribe other key", ["DELETE /addresses/psh_mine1"]],
    ["the push service refused the address", () => (router.status.addresses[0]!.refused = true), "subscribe key", ["DELETE /addresses/psh_mine1"]],
    ["the router no longer has the address", () => (router.status.addresses = []), "subscribe key", []],
  ])("makes a new address when %s, and the old one goes", async (_why, change, subscribed, removed) => {
    await on();
    change();
    await look();
    expect([here(), browser.calls]).toEqual(["on", ["unsubscribe", subscribed]]);
    expect(router.calls()).toEqual(["GET /", "POST /addresses", ...removed]);
    expect([mine(), router.listed()]).toEqual(["psh_mine2", ["psh_mine2"]]);
    // The next time there is nothing to repair.
    await look();
    expect(browser.calls).toHaveLength(2);
  });

  it("subscribes anew when the browser lost its subscription", async () => {
    await on();
    browser.subscription = null;
    await look();
    expect([here(), browser.calls, router.listed()]).toEqual(["on", ["subscribe key"], ["psh_mine2"]]);
  });

  it("asks once at a time, and keeps what it knew when the router does not answer", async () => {
    await on();
    await Promise.all([look(), look()]);
    expect(router.calls()).toEqual(["GET /", "POST /addresses"]);
    router.down = true;
    await look();
    expect([here(), push.get().error]).toEqual(["on", expect.objectContaining({ code: "unavailable" })]);
    router.down = false;
    await look();
    expect(push.get().error).toBeNull();
  });

  it("without the router's answer an able browser is neither on nor off; one that cannot ring is known at once", async () => {
    router.down = true;
    await look();
    expect(here()).toBeNull();
    browser.permission = "denied";
    await look();
    expect(here()).toBe("blocked");
  });
});

describe("Settings", () => {
  it("turns off here, and it stays off", async () => {
    await on();
    router.add("psh_other");
    await turnOff();
    expect([here(), browser.subscription, router.listed()]).toEqual(["off", null, ["psh_other"]]);
    await look();
    expect([here(), router.listed(), browser.calls]).toEqual(["off", ["psh_other"], ["unsubscribe"]]);
  });

  it("removes another browser for good; one that is gone already is fine too", async () => {
    router.add("psh_other");
    await look();
    await remove("psh_other", true);
    expect([router.listed(), push.get().status!.addresses]).toEqual([[], []]);
    // The router keeps the id for that browser, which else would come back at its next opening.
    expect([router.calls().at(-1), router.status.removed]).toEqual(["DELETE /addresses/psh_other?off=1", ["psh_other"]]);
    await remove("psh_other", true);
  });

  it("removed in another browser, this one turns itself off at its next opening and stays off", async () => {
    await on();
    router.status.addresses = [];
    router.status.removed = ["psh_mine1"];
    await look();
    expect([here(), mine(), browser.subscription, browser.calls]).toEqual(["off", null, null, ["unsubscribe"]]);
    // Its id has done its work, and nothing asks to turn it on again.
    expect([router.calls(), router.status.removed, push.get().cardClosed]).toEqual([["GET /", "DELETE /addresses/psh_mine1"], [], true]);
    await look();
    expect([here(), router.listed(), browser.calls]).toEqual(["off", [], ["unsubscribe"]]);
    // Its owner can turn it on again.
    expect([await turnOn(), mine(), router.listed()]).toEqual([true, "psh_mine2", ["psh_mine2"]]);
  });

  it("signing out ends the subscription before the router is asked, and without it", async () => {
    await on();
    router.down = true;
    await signOutPush();
    expect([here(), mine(), browser.subscription, browser.calls, router.calls()]).toEqual(["off", null, null, ["unsubscribe"], []]);
    expect(localStorage.getItem("lunafold.push")).toBeNull();
    // A browser that was off, or has no push at all, signs out as before.
    await signOutPush();
    browser.reset(false);
    Object.defineProperty(navigator, "serviceWorker", { configurable: true, value: undefined });
    await signOutPush();
    expect([here(), browser.calls]).toEqual(["unsupported", []]);
  });

  it("changes one switch, and takes it back when the router did not", async () => {
    await look();
    const change = setSwitch("finished", false);
    expect(push.get().status!.finished).toBe(false);
    await change;
    expect(router.requests.at(-1)).toEqual({ call: "PATCH /", body: { finished: false } });
    router.down = true;
    await expect(setSwitch("waits", false)).rejects.toThrow();
    expect(push.get().status).toMatchObject({ waits: true, finished: false });
  });

  it.each(["sent", "unreachable"] as const)("a test that was %s changes nothing", async (result) => {
    router.tests = [result];
    await on();
    expect(await sendTest()).toBe(result);
    expect(router.requests).toEqual([{ call: "POST /test", body: { pushId: "psh_mine1" } }]);
  });

  it.each([
    ["gone", []],
    ["refused", ["DELETE /addresses/psh_mine1"]],
  ] as const)("a test that was %s is sent once more, to a new address", async (result, removed) => {
    router.tests = [result];
    await on();
    expect(await sendTest()).toBe("sent");
    expect([mine(), router.listed()]).toEqual(["psh_mine2", ["psh_mine2"]]);
    expect(router.calls()).toEqual(["POST /test", "GET /", "POST /addresses", ...removed, "POST /test"]);
    expect(router.requests.at(-1)!.body).toEqual({ pushId: "psh_mine2" });
  });

  it("once more only: a test that fails twice says how the second one ended", async () => {
    router.tests = ["gone", "refused", "sent"];
    await on();
    expect(await sendTest()).toBe("refused");
    expect([router.calls().filter((c) => c === "POST /test"), router.tests]).toEqual([["POST /test", "POST /test"], ["sent"]]);
  });

  it("a test for an address that the router lost is sent to a new one too", async () => {
    await on();
    router.status.addresses = [];
    expect(await sendTest()).toBe("sent");
    expect(router.listed()).toEqual(["psh_mine2"]);
  });

  it("a test after another browser removed this one turns it off, and sends no second one", async () => {
    await on();
    router.status.addresses = [];
    router.status.removed = ["psh_mine1"];
    expect(await sendTest()).toBe("gone");
    expect([here(), mine(), router.listed(), router.calls()]).toEqual(["off", null, [], ["POST /test", "GET /", "DELETE /addresses/psh_mine1"]]);
  });
});

describe("what rang while the app on an iPhone's Home Screen was in the back", () => {
  const went = vi.fn();
  beforeEach(async () => {
    went.mockReset();
    vi.spyOn(window.location, "assign").mockImplementation((to) => void went(String(to)));
    // Only there a tap can bring the app to the front on its old page (D-368), and only an app that rings has a tap.
    agent(IPHONE, 5, true);
    await on();
  });
  /** Something rang `ms` after now. */
  const rang = (ms = 1) => ({ at: serverClock.now() + ms, path: SESSION as string | null });
  /** The page goes to the back at `hash`, `ring` comes, and the page is opened again at `openedAt`. */
  async function back(ring: () => PushStatus["last"], hash = "", openedAt = hash): Promise<void> {
    location.hash = hash;
    setVisible(false);
    router.status.last = ring();
    location.hash = openedAt;
    setVisible(true);
    await look();
  }

  it("goes there once", async () => {
    await back(rang);
    expect(went.mock.calls).toEqual([[SESSION]]);
    await look();
    await pause();
    await back(() => router.status.last);
    expect(went).toHaveBeenCalledTimes(1);
  });

  it("goes there from the page it was left on: a tap can bring an iPhone's app to the front as it was", async () => {
    await back(rang, "#/s/old");
    expect(went.mock.calls).toEqual([[SESSION]]);
  });

  it("goes there after a new start at the first page, by the router's clock", async () => {
    // The phone's clock is an hour behind.
    serverClock.sync(Date.now() + 3_600_000);
    await back(() => ({ at: Date.now() + 3_599_000, path: "/#/" }), "#/s/old", "");
    expect(went).not.toHaveBeenCalled();
    await back(() => ({ at: Date.now() + 3_601_000, path: "/#/" }), "#/s/old", "");
    expect(went.mock.calls).toEqual([["/#/"]]);
  });

  it.each([
    ["nothing rang", () => null, "#/files"],
    ["it rang before the page went to the back", () => rang(-1000), "#/files"],
    ["it is over", () => ({ ...rang(), path: null }), "#/files"],
    ["a tap or a link has just led somewhere else", () => rang(), "#/s/tapped"],
  ])("stays when %s", async (_why, ring, openedAt) => {
    await back(ring, "#/files", openedAt);
    expect(went).not.toHaveBeenCalled();
  });

  it("stays on a first visit, and on the page of an approval", async () => {
    router.status.last = rang();
    await look();
    history.replaceState(null, "", "/approve#atr_1");
    await back(rang, "#atr_1");
    expect(went).not.toHaveBeenCalled();
  });

  it.each([
    ["a session that waits for its owner too", "#/s/old", "/#/s/old"],
    ["that session behind one of its documents", "#/s/old?doc=spc_1:a.md", "/#/s/old"],
    ["a session whose id needs escaping", "#/s/a%3Ab", "/#/s/a%3Ab"],
    ["the first page, where a ring without a page of its own leads", "", "/#/"],
    ["the sheet in which a new server asks", "#/machines?connect=1", "/#/machines?connect=1"],
  ])("stays on a page with a ring of its own, which the tap can have meant: %s", async (_what, hash, path) => {
    router.status.open = [SESSION, path];
    await back(rang, hash);
    expect(went).not.toHaveBeenCalled();
    // That ring is over: the next one leads on.
    router.status.open = [SESSION];
    await back(rang, hash);
    expect(went.mock.calls).toEqual([[SESSION]]);
  });

  it("a ring on another page does not hold a page that no ring leads to", async () => {
    router.status.open = [SESSION, "/#/"];
    await back(rang, "#/files");
    expect(went.mock.calls).toEqual([[SESSION]]);
  });

  it.each([
    ["Safari on a Mac", MAC, 0, false],
    ["an installed app on an Android phone", ANDROID, 5, true],
    ["a tab on an iPhone", IPHONE, 5, false],
  ])("everywhere else a tap finds its page, and the page never moves by itself: %s", async (_where, userAgent, touch, standalone) => {
    agent(userAgent, touch, standalone);
    await back(rang, "#/s/old");
    await back(rang);
    expect(went).not.toHaveBeenCalled();
  });

  it("an app that does not ring stays too: nothing was tapped there", async () => {
    await turnOff();
    await back(rang, "#/s/old");
    expect(went).not.toHaveBeenCalled();
    // The first look after it is turned on counts from then.
    await on();
    await look();
    expect(went).not.toHaveBeenCalled();
  });

  it.each([
    ["a message", "<textarea></textarea>", true],
    ["the editor", "<div></div>", true],
    ["a tick, which is no text", '<input type="checkbox">', false],
  ])("while something is typed it stays: %s", async (_what, html, stays) => {
    document.body.innerHTML = html;
    const field = document.body.firstElementChild!;
    if (field.tagName === "DIV") field.textContent = "half";
    else (field as HTMLInputElement).value = "half";
    field.dispatchEvent(new Event("input", { bubbles: true }));
    await back(rang);
    expect(went).toHaveBeenCalledTimes(stays ? 0 : 1);
    // Its screen is gone.
    field.remove();
    went.mockReset();
    await back(rang);
    expect(went).toHaveBeenCalledTimes(1);
  });

  it("counts from the first time the page went to the back until the router has answered", async () => {
    setVisible(false);
    router.status.last = rang();
    router.down = true;
    setVisible(true);
    await look();
    await pause();
    setVisible(false);
    router.down = false;
    setVisible(true);
    await look();
    expect(went.mock.calls).toEqual([[SESSION]]);
  });

  it("a tapped notification decides, not the newest ring", async () => {
    setVisible(false);
    router.status.last = rang();
    setVisible(true);
    for (const data of [{ type: OPEN_PATH, path: "/#/s/tapped" }, { type: "other", path: "/#/" }, null]) browser.serviceWorker.dispatchEvent(new MessageEvent("message", { data }));
    await look();
    expect(went.mock.calls).toEqual([["/#/s/tapped"]]);
  });
});

describe("what kind of browser this is", () => {
  it.each([
    ["a tab on an iPhone", IPHONE, 5, false, false, "home_screen", "iPhone"],
    ["a tab on an iPad, which says it is a Mac", MAC, 5, false, false, "home_screen", "iPad"],
    ["the Home Screen app on an iPhone", IPHONE, 5, true, true, "off", "iPhone"],
    ["the Home Screen app before iOS 16.4", IPHONE, 5, true, false, "unsupported", "iPhone"],
    ["Safari on a Mac", MAC, 0, false, true, "off", null],
    ["an Android phone", ANDROID, 5, false, true, "off", "phone"],
    ["an Android tablet", ANDROID.replace("Mobile ", ""), 5, false, true, "off", "tablet"],
    ["a computer's browser without push", LINUX, 0, false, false, "unsupported", null],
  ])("%s", async (_what, userAgent, touch, standalone, interfaces, expected, device) => {
    agent(userAgent, touch, standalone);
    browser.reset(interfaces);
    await look();
    expect([here(), handheld()]).toEqual([expected, device]);
  });
});

describe("what the page shows and when it was touched", () => {
  it.each([
    ["", null],
    ["#/files", null],
    ["#/s", null],
    ["#/s/abc", "abc"],
    ["#/s/a%3Ab", "a:b"],
  ])("'%s' shows %s", (hash, sessionId) => {
    location.hash = hash;
    expect(screenNow()).toMatchObject({ sessionId, visible: true });
  });

  it("a document covers the chat on a phone and stands beside it on a laptop", () => {
    location.hash = "#/s/abc?doc=spc_1:a.md";
    const at = (innerWidth: number) => {
      Object.defineProperty(window, "innerWidth", { configurable: true, value: innerWidth });
      return screenNow().sessionId;
    };
    expect([at(390), at(1440)]).toEqual([null, "abc"]);
  });

  it("a tap, a key, the wheel and coming to the front are touches; a scroll and leaving are none", () => {
    const now = vi.spyOn(Date, "now");
    let clock = 1_800_000_000_000;
    const touchedBy = (event: () => void) => {
      now.mockReturnValue((clock += 1000));
      event();
      return screenNow().touchedAt === clock;
    };
    const send = (type: string) => touchedBy(() => void document.body.dispatchEvent(new Event(type, { bubbles: true })));
    expect(["pointerdown", "keydown", "wheel", "scroll", "pointermove"].map(send)).toEqual([true, true, true, false, false]);
    expect(tell).toHaveBeenCalledTimes(3);
    expect([touchedBy(() => setVisible(false)), screenNow().visible]).toEqual([false, false]);
    expect([touchedBy(() => setVisible(true)), screenNow().visible]).toEqual([true, true]);
    window.dispatchEvent(new Event("hashchange"));
    expect(tell).toHaveBeenCalledTimes(6);
  });
});
