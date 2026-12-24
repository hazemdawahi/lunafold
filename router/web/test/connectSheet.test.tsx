// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { AgentAuthStatus, DeploymentStatus, Device, ServerAdd } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, signedOut } from "../src/state/app.ts";
import { MachinesScreen } from "../src/ui/machines/MachinesScreen.tsx";
import { json } from "./helpers/fakeRouter.ts";
import { device, LAPTOP, power, SERVER, serverDevice, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// "Connect a machine" (src/ui/machines/ConnectSheet.tsx) and the row of a new server, over what a hub says: from the
// command to the question to the server that is there. The browser tests (e2e/machines-cases.ts) have the whole way.

const LINE = "LUNAFOLD_ENROLL_CODE=lfe_secret sh -c 'x'";
const add = (patch: Partial<ServerAdd> = {}): ServerAdd => ({ addId: "add_1", via: "line", state: "waiting", name: null, createdAt: 1, expiresAt: Date.now() + 3_600_000, ...patch });
/** A hub without a server. */
const hub = (patch: Partial<DeploymentStatus> = {}) => status({ devices: [device()], machine: power({ provider: "none", state: "not_configured", deviceId: null }), connects: ["server", "line"], ...patch });
/** The server that came in: a device, and not heard yet unless `seen`. */
const withServer = (seen: Partial<Device>, adds: ServerAdd[]) => {
  const own = serverDevice({ name: "fsn1", ...seen });
  return hub({ devices: [device(), own], machine: power({ provider: "own", state: seen.lastSeenAt ? "ready" : "offline", deviceId: own.deviceId, alwaysOn: true }), connects: [], adds });
};

let root: HTMLElement;
let asked: string[] = [];
beforeEach(() => {
  asked = [];
  setFetch(async (url, init) => {
    // The screen asks once what the hub has stored: the same status again.
    if (url === "/v1/status") return json(200, app.get().status);
    asked.push(`${init.method} ${url} ${String(init.body ?? "")}`);
    return url === "/v1/enrollment-codes" ? json(201, { code: "lfe_secret", expiresAt: Date.now() + 3_600_000, addId: "add_1", command: LINE }) : url.startsWith("/v1/adds/") ? new Response(null, { status: 204 }) : json(200, {});
  });
  location.hash = "#/machines?connect=1";
  root = document.body.appendChild(document.createElement("div"));
  // An unlock of this moment: no button asks for another.
  app.set({ auth: "signed_in", sessionsLoaded: true, stepUpAt: Date.now() });
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
  location.hash = "";
});

const says = async (s: DeploymentStatus) => {
  app.set({ status: s });
  await flush();
  await flush();
};
const open = async (s: DeploymentStatus) => {
  app.set({ status: s });
  render(<MachinesScreen />, root);
  await flush();
};
const sheet = () => document.querySelector<HTMLElement>('[data-slot="connect-sheet"]');
const text = () => sheet()?.textContent ?? "";
const button = (name: string) => [...sheet()!.querySelectorAll("button")].find((b) => b.textContent === name || b.textContent?.startsWith(`${name} with `))!;
const press = async (name: string) => {
  button(name).click();
  for (let i = 0; i < 5; i++) await flush();
};
const rows = () => [...root.querySelectorAll<HTMLElement>('[data-slot="machine-row"]')];

describe("Connect a machine", () => {
  it("offers no server where the hub does not, the command where it does, and the line only beside it", async () => {
    await open(hub({ connects: undefined }));
    expect(sheet()).toBeNull();
    await says(hub({ connects: ["server"] }));
    expect(text()).toContain("npx lunafold add user@server");
    expect(text()).not.toContain("No SSH?");
    expect(text()).not.toMatch(/with Docker|uses your SSH keys|graphics|admin rights|enrollment|router|device/i);
    await says(hub());
    expect(text()).toContain("No SSH? One line for the server itself");
  });

  it("shows the line once it is made, until a server has used it, and nowhere after that", async () => {
    await open(hub());
    button("No SSH? One line for the server itself").click();
    await flush();
    expect(text()).toContain("Lunafold sets up Docker on your server if it is missing or stopped. Your provider bills that server.");
    expect(asked).toEqual([]);
    await press("Make the line");
    expect(asked).toEqual(['POST /v1/enrollment-codes {"kind":"machine","for":"new","via":"line"}']);
    expect(text()).toContain(LINE);
    expect(text()).toMatch(/Works until .+\. Paste it on the server\./);
    await says(hub({ adds: [add()] }));
    expect(text()).toContain(LINE);
    // Its hour is over: the button is back.
    await says(hub({ adds: [add({ state: "stopped" })] }));
    expect(text()).not.toContain("lfe_");
    expect(button("Make the line")).toBeDefined();
  });

  it("asks with the server's word, and goes from the answer to the server without the ways between", async () => {
    await open(hub({ adds: [add({ state: "asks", name: "fsn1", word: "K7QM" })] }));
    expect(sheet()!.querySelector("h3")!.textContent).toBe("Does your server's console end with the word K7QM?");
    expect(document.activeElement).toBe(sheet()!.querySelector("h3"));
    expect(text()).toContain("The server calls itself fsn1.");
    expect(text()).toContain("No word there? Tap No.");
    expect(text()).not.toContain("npx lunafold");
    await press("Yes");
    expect(asked).toEqual(['POST /v1/adds/add_1/answer {"yes":true}']);
    // The hub's status still has the question; the page does not ask twice.
    expect(text()).toContain("fsn1 is getting ready.");
    expect(text()).not.toContain("npx lunafold");
    const [row] = rows().slice(-1);
    expect(row!.textContent).toContain("Getting ready");
    await says(withServer({ lastSeenAt: null, presence: "offline" }, [add({ name: "fsn1", deviceId: SERVER })]));
    expect(rows()).toHaveLength(2);
    // The same row, not another one in its place.
    expect(rows()[1]).toBe(row);
    expect(row!.textContent).toContain("Getting ready");
    expect(text()).not.toContain("is connected");
    const out = { agent: "claude", kind: "none", ok: false, warnings: [] } as unknown as AgentAuthStatus;
    const there = { lastSeenAt: Date.now(), presence: "online", addedVia: "line" } as const;
    await says(withServer({ ...there, agents: [out] }, []));
    expect(rows()[1]).toBe(row);
    expect(row!.textContent).toContain("Ready");
    // Where he pasted the line, the sign-in waits for him.
    expect(text()).toContain("fsn1 is connected.Its console now opens the sign-in.");
    await says(withServer({ ...there, agents: [{ ...out, kind: "subscription", ok: true }] }, []));
    expect(text()).toContain("fsn1 is connected.Open");
  });

  it("keeps its title and its words while a server takes the hub's one place", async () => {
    const title = () => sheet()!.querySelector("h2")!.textContent;
    const both = ["computer", "server", "line"];
    await open(hub({ connects: both }));
    expect(title()).toBe("Connect a machine");
    expect(text()).toContain("npx lunafold join");
    // One that a computer adds: the way that is left keeps its heading.
    const other = add({ addId: "add_2", via: "ssh", name: "gpu-box", address: "root@gpu-box" });
    await says(hub({ connects: ["computer"], adds: [other] }));
    expect(title()).toBe("Connect a machine");
    expect([...sheet()!.querySelectorAll("section h3")].map((h) => h.textContent)).toEqual(["Add a computer"]);
    // One that he let in here: nothing else is offered from then on, also once it is there.
    await says(hub({ connects: both, adds: [add({ state: "asks", name: "fsn1", word: "K7QM" })] }));
    await press("Yes");
    await says(hub({ connects: ["computer"], adds: [add({ name: "fsn1" })] }));
    expect(title()).toBe("Connect a machine");
    expect(text()).toContain("fsn1 is getting ready.");
    expect(text()).not.toContain("npx lunafold");
    await says({ ...withServer({ lastSeenAt: Date.now(), presence: "online", addedVia: "line" }, []), connects: ["computer"] });
    expect(text()).toContain("fsn1 is connected.");
    expect(title()).toBe("Connect a machine");
    expect(text()).not.toContain("npx lunafold");
    // It stopped instead: the ways are back, with the line behind Try again.
    await says(hub({ connects: both, adds: [add({ addId: "add_3", state: "stopped", name: "fsn1" })] }));
    expect(text()).toContain("npx lunafold add user@server");
    await press("Try again");
    expect(text()).toContain(LINE);
  });

  it("says that a line from before still works, before another one ends it", async () => {
    await open(hub({ adds: [add({ createdAt: Date.now() - 600_000 })] }));
    button("No SSH? One line for the server itself").click();
    await flush();
    const out = () => sheet()!.querySelector('[data-slot="line-out"]')?.textContent;
    expect(out()).toMatch(/^A line from .+ still works, until .+\. A new one ends it\.$/);
    expect(text()).not.toContain("lfe_");
    expect(button("Make the line")).toBeDefined();
    await says(hub({ adds: [add({ state: "stopped" })] }));
    expect(out()).toBeUndefined();
  });

  it("leads from the row of a server that is there to its own page, whatever another add does", async () => {
    const other = add({ addId: "add_2", via: "ssh", state: "stopped", name: "gpu-box", address: "root@gpu-box" });
    await open(withServer({ lastSeenAt: null, presence: "offline" }, [other, add({ name: "fsn1", deviceId: SERVER })]));
    const [own, stopped] = rows().slice(1);
    expect(own!.textContent).toContain("Getting ready");
    expect(own!.querySelector("a")!.getAttribute("href")).toBe(`#/machines/${SERVER}`);
    expect(stopped!.textContent).toContain("Stopped before it was ready");
    expect(stopped!.querySelector("a")!.getAttribute("href")).toBe("#/machines?connect=1");
  });

  it("says that a server was not let in, and has the button for a new line open", async () => {
    await open(hub({ adds: [add({ state: "asks", name: "fsn1", word: "K7QM" })] }));
    await press("No");
    expect(asked).toEqual(['POST /v1/adds/add_1/answer {"yes":false}']);
    expect(text()).toContain("It was not let in. Make a new line.");
    expect(button("Make the line")).toBeDefined();
  });

  it("a stopped add has its command and its computer, or a new line", async () => {
    const stopped = add({ via: "ssh", state: "stopped", name: "gpu-box", address: "ubuntu@203.0.113.7", by: LAPTOP });
    await open(hub({ adds: [stopped] }));
    const card = () => sheet()!.querySelector('[data-slot="add-card"]')?.textContent;
    expect(card()).toContain("Adding gpu-box stopped.");
    expect(card()).toContain("npx lunafold add ubuntu@203.0.113.7");
    expect(card()).toContain(`On ${device().name}`);
    expect(rows().at(-1)!.textContent).toContain("Stopped before it was ready");
    await press("Close");
    expect(asked).toEqual(["DELETE /v1/adds/add_1 "]);
    expect(card()).toBeUndefined();
    await says(hub({ adds: [add({ addId: "add_9", state: "stopped", name: "fsn1" })] }));
    await press("Try again");
    expect(asked.at(-1)).toContain("POST /v1/enrollment-codes");
    expect(text()).toContain(LINE);
  });
});
