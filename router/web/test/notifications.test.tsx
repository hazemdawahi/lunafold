// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import type { DeploymentStatus, PushStatus } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { look, push, turnOff, turnOn } from "../src/state/push.ts";
import { NotificationSettings, PhoneCard } from "../src/ui/notifications/Notifications.tsx";
import { WorkingLine } from "../src/ui/sessions/WorkingLine.tsx";
import { browser, PushRouter } from "./helpers/pushBrowser.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The two parts of ui/notifications/Notifications.tsx (push.md §8), and the chat's line for a question that only the
// terminal takes. e2e/push.spec.ts has them in real browsers.

const UA = {
  iPhone: "Mozilla/5.0 (iPhone; CPU iPhone OS 27_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Mobile/15E148 Safari/604.1",
  android: "Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/160.0.0.0 Mobile Safari/537.36",
  safari: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Safari/605.1.15",
  linux: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/160.0.0.0 Safari/537.36",
};
const LAST: PushStatus["last"] = { at: 1_797_431_411_000, path: "/#/s/abc" };

let router: PushRouter;
let root: HTMLElement;

function agent(userAgent: string, standalone = false): void {
  for (const [name, value] of Object.entries({ userAgent, standalone })) Object.defineProperty(navigator, name, { configurable: true, value });
}

beforeEach(() => {
  localStorage.clear();
  agent(UA.linux);
  browser.reset();
  router = new PushRouter().install();
  push.set({ here: null, status: null, error: null, pushId: null, cardClosed: false });
  app.set({ toasts: [] });
  root = document.body.appendChild(document.createElement("div"));
});
afterEach(() => {
  render(null, root);
  root.remove();
});

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

async function settings(): Promise<void> {
  render(<NotificationSettings />, root);
  await settle();
}

const text = () => root.textContent!;
const buttons = () => [...root.querySelectorAll("button")].map((b) => b.getAttribute("aria-label") ?? b.textContent);
const switches = () => [...root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].map((i) => i.checked);
async function press(name: string): Promise<void> {
  [...root.querySelectorAll("button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent) === name)!.click();
  await settle();
}

describe("NotificationSettings", () => {
  it("off: one button, and nothing about switches while no browser rings", async () => {
    await settings();
    expect([buttons(), switches()]).toEqual([["Turn on notifications"], []]);
    await press("Turn on notifications");
    expect([buttons(), switches()]).toEqual([["Send a test", "Turn off"], [true, true]]);
    expect(text()).toContain("This browser gets notifications.");
    expect(app.get().toasts.map((t) => t.text)).toEqual(["This browser rings now."]);
  });

  it("a computer that does not ring still lists the browsers that do, to remove a lost phone for good", async () => {
    router.add("psh_phone", { userAgent: UA.iPhone });
    router.add("psh_old", { userAgent: "", refused: true });
    await settings();
    expect(buttons()).toEqual(["Turn on notifications", "Remove", "Remove"]);
    const [phone, old] = [...root.querySelectorAll("li")].map((r) => r.textContent);
    expect(phone).toMatch(/^Safari on iPhoneopened .+Remove$/);
    expect(old).toBe("Unknown browserIts last notification was refused. Open Lunafold there once.Remove");
    await press("Remove");
    expect([router.listed(), buttons()]).toEqual([["psh_old"], ["Turn on notifications", "Remove"]]);
    // That phone turns itself off at its next opening: nothing here says that it comes back.
    expect([router.calls().at(-1), router.status.removed]).toEqual(["DELETE /addresses/psh_phone?off=1", ["psh_phone"]]);
    expect(text()).not.toContain("rings again");
  });

  it("a switch holds for every device, says so, and goes to the router at once", async () => {
    router.add("psh_phone");
    await settings();
    const group = root.querySelector('[role="group"]')!;
    expect(document.getElementById(group.getAttribute("aria-labelledby")!)!.textContent).toBe("On every device");
    root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')[1]!.click();
    await settle();
    expect([switches(), router.status.finished]).toEqual([[true, false], false]);
  });

  it("with both switches off it is not on: nothing rings, and it says so", async () => {
    await look();
    await turnOn();
    await settings();
    const chip = () => root.querySelector('[data-slot="notifications"] h2')!.parentElement!.textContent;
    expect([chip(), text().includes("This browser gets notifications.")]).toEqual(["NotificationsOn", true]);
    for (const box of root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')) box.click();
    await settle();
    expect([chip(), switches(), router.status.waits, router.status.finished]).toEqual(["Notifications", [false, false], false, false]);
    expect(text()).toContain("Nothing rings while both switches are off.");
    expect(text()).not.toContain("gets notifications");
    // The switches stay, to turn one on again.
    root.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
    await settle();
    expect([chip(), switches()]).toEqual(["NotificationsOn", [true, false]]);
  });

  it.each([
    [["sent"], "Sent. Nothing there? Check Focus or Do Not Disturb, then the notification settings of this browser."],
    // Sent once more by itself, to a new address: the owner has nothing to repair, and reads nothing about addresses.
    [["gone"], "Sent. Nothing there? Check Focus or Do Not Disturb, then the notification settings of this browser."],
    [["refused", "refused"], "The test did not get through. Try again in a minute."],
    [["gone", "gone"], "The test did not get through. Try again in a minute."],
    [["unreachable"], "The push service did not answer. Try again in a minute."],
  ] as const)("says how a test ended: %s", async (results, says) => {
    await look();
    await turnOn();
    router.tests = [...results];
    await settings();
    await press("Send a test");
    expect(root.querySelector('[role="status"]')!.textContent).toBe(says);
    expect(router.tests).toEqual([]);
  });

  it.each([
    ["an iPhone", UA.iPhone, true, "On this iPhone, open Settings, then Notifications, then Lunafold."],
    ["Android's browser", UA.android, false, "In the browser's menu, open Site controls, then Permissions, then Notifications."],
    ["an installed app on Android", UA.android, true, "In the settings of your device, open Apps, then Lunafold, then Notifications."],
    ["Safari on a Mac", UA.safari, false, "In Safari's menu, open Settings, then Websites, then Notifications."],
    ["another browser", UA.linux, false, "Click the icon beside the address and allow notifications there."],
  ])("blocked: says where to allow it on %s", async (_what, userAgent, standalone, where) => {
    agent(userAgent, standalone);
    browser.permission = "denied";
    await settings();
    expect(text()).toContain(`Notifications are blocked here. ${where}`);
    expect(buttons()).toEqual([]);
  });

  it("a tab on an iPhone shows the Home Screen step and no button; another browser without push says so", async () => {
    agent(UA.iPhone);
    browser.reset(false);
    await settings();
    expect([root.querySelectorAll("ol li").length, buttons()]).toEqual([2, []]);
    expect(text()).toContain("Add to Home Screen");
    agent(UA.linux);
    await look();
    await settle();
    expect(text()).toContain("This browser cannot show notifications.");
    expect(text()).not.toContain("Home Screen");
  });

  it("draws itself while the router does not answer, and tries again", async () => {
    router.down = true;
    await settings();
    expect(root.querySelector('[role="alert"]')).not.toBeNull();
    router.down = false;
    await press("Try again");
    expect(buttons()).toEqual(["Turn on notifications"]);
  });
});

describe("PhoneCard", () => {
  const card = () => root.querySelector("h2")?.textContent ?? null;
  async function open(last: PushStatus["last"] = LAST): Promise<void> {
    router.status.last = last;
    await look();
    render(<PhoneCard />, root);
    await settle();
  }

  it("says once that this iPhone does not ring yet, with the step for its Home Screen", async () => {
    agent(UA.iPhone);
    browser.reset(false);
    await open();
    expect([card(), buttons()]).toEqual(["This iPhone does not ring yet", ["Close"]]);
    // The reason comes before the steps: without it they read as a chore.
    expect(text()).toMatch(/An iPhone rings only from the Home Screen\.Tap Share.+Add to Home Screen/);
    await press("Close");
    expect(card()).toBeNull();
    expect(localStorage.getItem("lunafold.push.card")).toBe("closed");
  });

  it("turns it on with one tap where that is the step, and goes", async () => {
    agent(UA.android);
    await open();
    expect([card(), buttons()]).toEqual(["This phone does not ring yet", ["Close", "Turn on notifications"]]);
    await press("Turn on notifications");
    expect([card(), push.get().here]).toEqual([null, "on"]);
  });

  it("stays away after Turn off, and in a tab of an iPhone whose Home Screen app rings", async () => {
    agent(UA.android);
    await look();
    await turnOn();
    await turnOff();
    await open();
    expect([card(), push.get().here]).toEqual([null, "off"]);
    push.set({ cardClosed: false });
    agent(UA.iPhone);
    browser.reset(false);
    router.add("psh_app", { userAgent: UA.iPhone.replace(/Version\S+ | Safari\S+/g, "") });
    await open();
    expect([card(), push.get().here]).toEqual([null, "home_screen"]);
    router.status.addresses = [];
    await open();
    expect(card()).toBe("This iPhone does not ring yet");
  });

  it("stays away while both switches are off: the owner asked for silence", async () => {
    agent(UA.android);
    Object.assign(router.status, { waits: false, finished: false });
    await open();
    expect(card()).toBeNull();
    router.status.finished = true;
    await open();
    expect(card()).toBe("This phone does not ring yet");
  });

  it("stays away after Remove in another browser, as after Turn off here", async () => {
    agent(UA.android);
    await look();
    await turnOn();
    router.status.removed = [push.get().pushId!];
    router.status.addresses = [];
    await open();
    expect([card(), push.get().here, router.status.removed]).toEqual([null, "off", []]);
  });

  it("stays away while nothing rang, on a computer, and where nothing can be done", async () => {
    agent(UA.android);
    await open(null);
    expect(card()).toBeNull();
    agent(UA.linux);
    await open();
    expect(card()).toBeNull();
    agent(UA.android);
    browser.reset(false);
    await open();
    expect(card()).toBeNull();
  });
});

describe("the chat's line for a question in the terminal", () => {
  it("names the computer, also when its name comes later", async () => {
    const status = statusExample as unknown as DeploymentStatus;
    const laptop = status.devices.find((d) => d.kind === "laptop")!;
    app.set({ status: null });
    render(<WorkingLine working={{ kind: "waiting_in_terminal" }} runner={laptop.deviceId} />, root);
    expect(text()).toBe("Claude is waiting for you. Answer in the terminal on your computer.");
    app.set({ status });
    await settle();
    expect(text()).toBe(`Claude is waiting for you. Answer in the terminal on ${laptop.name}.`);
    app.set({ status: null });
  });
});
