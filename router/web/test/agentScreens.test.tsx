// @vitest-environment happy-dom
import type { ReactNode } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { type AgentAuthStatus, D, type DeploymentStatus, type Device } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { agentInfo, goesTo } from "../src/state/agentInfo.ts";
import { noteOwnAgents } from "../src/state/agents.ts";
import { app, signedOut } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { type StartWith, useStartWith } from "../src/state/start.ts";
import { AgentPage } from "../src/ui/agents/AgentPage.tsx";
import { AgentsScreen } from "../src/ui/agents/AgentsScreen.tsx";
import { ChangeAgentSheet } from "../src/ui/agents/ChangeAgentSheet.tsx";
import { ChangeBanner } from "../src/ui/agents/ChangeBanner.tsx";
import { completeStepUp, stepUpState } from "../src/auth/stepUp.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The screens of the agents (src/ui/agents/), over what a hub says: the list, the page of one, its sign-in, and the
// question before another agent goes on with a conversation. The browser tests (e2e/agents-cases.ts) have the whole way.

const HERE = [{ id: "browser", name: "Browser", where: "here" }];
const CODE = [{ id: "code", name: "Code", where: "terminal" }];
const says = (agent: string, state: string, more: object = {}) => ({ agent, ok: state === "ready", state, warnings: [], ...more }) as unknown as AgentAuthStatus;
const hub = (laptop: AgentAuthStatus[], server: AgentAuthStatus[], agents = ["goose"]): DeploymentStatus =>
  status({
    settings: { ...status().settings, agents },
    devices: [device({ name: "MacBook", presence: "online", os: "darwin", arch: "arm64", agents: laptop } as never), serverDevice({ name: "gpu-box", presence: "online", os: "linux", arch: "x64", agents: server } as never)],
    machine: power(),
  });
const CLAUDE = says("claude", "ready");

let root: HTMLElement;
let asked: string[] = [];
let answer: (url: string) => Response = () => json(200, {});
// A button loads the code of the unlock while it shows. Loaded late, its request would come in the middle of the next test.
beforeAll(() => import("../src/auth/passkeys.ts"));
beforeEach(() => {
  asked = [];
  setFetch(async (url, init) => {
    if (url === "/v1/status") return json(200, app.get().status);
    asked.push(`${init.method} ${url} ${String(init.body ?? "")}`);
    return answer(url);
  });
  root = document.body.appendChild(document.createElement("div"));
  // An unlock of this moment: no button asks for another.
  app.set({ auth: "signed_in", sessionsLoaded: true, stepUpAt: Date.now() });
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
  noteOwnAgents([]);
  localStorage.clear();
  app.set({ auth: "unknown", toasts: [] });
});

const settle = async () => {
  for (let i = 0; i < 6; i++) await flush();
};
const all = (selector: string) => [...document.querySelectorAll<HTMLElement>(selector)];
const slot = (name: string) => document.querySelector<HTMLElement>(`[data-slot="${name}"]`);
const button = (name: string) => all("button").find((b) => b.textContent === name || b.getAttribute("aria-label") === name || b.textContent?.startsWith(`${name} with `));
const tap = async (name: string) => {
  button(name)!.click();
  await settle();
};
const show = async (s: DeploymentStatus, node: ReactNode) => {
  app.set({ status: s });
  render(node, root);
  await settle();
};

describe("the list of agents", () => {
  const rows = (name: string) => [...(slot(name)?.querySelectorAll('[data-slot="agent-row"]') ?? [])].map((r) => r.textContent ?? "");

  it("has the owner's first with the step each is at, then every other with its maker, and Add", async () => {
    await show(hub([CLAUDE, says("goose", "installing")], [CLAUDE, says("goose", "ready")]), <AgentsScreen />);
    const [claude, goose] = rows("your-agents");
    expect([claude, goose]).toEqual([expect.stringMatching(/^Claude.*Ready$/), expect.stringMatching(/^Goose.*Installing on MacBook$/)]);
    const more = rows("more-agents");
    expect(more.some((t) => t.startsWith("Goose") || t.startsWith("Claude"))).toBe(false);
    expect(more.find((t) => t.startsWith("Cline"))).toContain(agentInfo("cline").about);
    expect(more.every((t) => t.endsWith("Add"))).toBe(true);
  });

  it("looks through both parts, and says when no agent has these words", async () => {
    await show(hub([CLAUDE], [CLAUDE]), <AgentsScreen />);
    typeInto(document.querySelector("input")!, "goose");
    await settle();
    expect([rows("your-agents").length, rows("more-agents").length]).toEqual([1, 0]);
    typeInto(document.querySelector("input")!, "zebra");
    await settle();
    expect(all('[data-slot="agent-row"]')).toHaveLength(0);
    expect(root.textContent).toContain("No agent has these words.");
  });

  it("does not show one that no machine of his can run", async () => {
    const only = hub([], []);
    // Nothing in the list runs on this system.
    only.devices = only.devices.map((d) => ({ ...d, os: "freebsd" as never }));
    await show(only, <AgentsScreen />);
    expect(rows("more-agents").some((t) => t.startsWith("Cline"))).toBe(false);
  });

  it("says behind an own agent who added it, once", async () => {
    const s = hub([CLAUDE, says("my-a", "ready", { name: "House helper" }), says("my-b", "ready", { name: "Claude" })], [CLAUDE], []);
    noteOwnAgents(s.devices);
    await show(s, <AgentsScreen />);
    const own = rows("your-agents").filter((t) => t.includes("added by you"));
    expect(own).toHaveLength(2);
    for (const t of own) expect(t.match(/added by you/g)).toHaveLength(1);
  });
});

describe("the page of an agent", () => {
  it("says what it is and where it works, and adds it with one tap", async () => {
    answer = () => json(200, { agents: ["cline"] });
    await show(hub([CLAUDE], [CLAUDE], []), <AgentPage kind="cline" />);
    expect(slot("agent-page")!.textContent).toContain(agentInfo("cline").about);
    expect(slot("agent-works")!.textContent).toBe("Works on MacBook and gpu-box.");
    expect(all("a").find((a) => a.getAttribute("target") === "_blank")!.getAttribute("href")).toBe(agentInfo("cline").page);
    await tap("Add");
    expect(asked).toEqual(['POST /v1/agents {"kind":"cline"}']);
    expect(app.get().status!.settings.agents).toEqual(["cline"]);
    expect(slot("agent-machines")!.textContent).toContain("Installing");
  });

  it("offers nothing to an owner who has Windows PCs alone (D-434)", async () => {
    const s = hub([CLAUDE], [CLAUDE], []);
    s.devices = [{ ...s.devices[0]!, name: "My PC", os: "windows", arch: "amd64" }];
    await show(s, <AgentPage kind="cline" />);
    expect(slot("agent-works")!.textContent).toBe("None of your machines can run it.");
    expect(all("button").some((b) => b.textContent!.includes("Add"))).toBe(false);
  });

  it("asks once before it goes, and says that its sign-in stays", async () => {
    answer = () => json(200, { agents: [] });
    await show(hub([CLAUDE, says("goose", "ready")], [CLAUDE, says("goose", "ready")]), <AgentPage kind="goose" />);
    await tap("Remove");
    expect(asked).toEqual([]);
    const sheet = all('[role="dialog"], [role="alertdialog"]').at(-1)!;
    expect(sheet.textContent).toContain("Your sessions stay, and so does its sign-in or key on each machine.");
    [...sheet.querySelectorAll("button")].find((b) => b.textContent!.startsWith("Remove"))!.click();
    await settle();
    expect(asked[0]).toMatch(/^DELETE \/v1\/agents\/goose/);
  });

  it("opens the maker's page on a computer, says where to look, and turns to Ready by itself", async () => {
    answer = (url) => (url.endsWith("/cancel") ? new Response(null, { status: 204 }) : json(202, { opensOn: LAPTOP }));
    const at = (state: string, more: object = {}) => hub([CLAUDE, says("goose", state, { signIn: HERE, ...more })], [CLAUDE, says("goose", "ready")]);
    await show(at("sign_in"), <AgentPage kind="goose" />);
    await tap("Sign in on MacBook");
    expect(asked).toEqual([`POST /v1/devices/${LAPTOP}/agents/goose/sign-in {"methodId":"browser"}`]);
    expect(slot("sign-in")!.textContent).toContain("Look at your MacBook.");
    app.set({ status: at("sign_in", { signingIn: true }) });
    await settle();
    await tap("Cancel");
    expect(asked[1]).toBe(`POST /v1/devices/${LAPTOP}/agents/goose/sign-in/cancel {}`);
    app.set({ status: at("ready") });
    await settle();
    expect(slot("sign-in")).toBeNull();
    expect(all('[data-slot="agent-machine"]').map((r) => r.textContent)).toEqual([expect.stringMatching(/MacBook.*Ready$/), expect.stringMatching(/gpu-box.*Ready$/)]);
  });

  it("ends the wait for a sign-in that was over before the machine could say that it runs", async () => {
    // Only the page's own waits stand still: an answer is read in turns of the real loop.
    const turn = setTimeout;
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      answer = () => json(202, { opensOn: LAPTOP });
      const at = (more: object = {}) => hub([CLAUDE, says("goose", "sign_in", { signIn: HERE, ...more })], [CLAUDE, says("goose", "ready")]);
      const later = async (ms = 0) => {
        vi.advanceTimersByTime(ms);
        for (let i = 0; i < 10; i++) await new Promise<void>((r) => void turn(r, 0));
      };
      app.set({ status: at() });
      render(<AgentPage kind="goose" />, root);
      await later();
      button("Sign in on MacBook")!.click();
      await later();
      expect(slot("sign-in")!.textContent).toContain("Look at your MacBook.");
      // The agent refused the key at once.
      app.set({ status: at({ problem: "sign_in_failed" }) });
      await later();
      expect(slot("sign-in")!.textContent).toContain("Look at your MacBook.");
      await later(3 * D.deviceStatusMinIntervalMs);
      expect(slot("sign-in")!.textContent).toContain("The sign-in did not work. Try it again.");
      expect(button("Sign in on MacBook")).toBeDefined();
    } finally {
      vi.useRealTimers();
    }
  });

  it("signs in for a server on the computer that added it, else says what to type, and where", async () => {
    const at = (laptop: string, server: Partial<Device> = {}) => {
      const s = hub([CLAUDE, says("goose", "ready")], [CLAUDE, says("goose", "sign_in", { signIn: CODE })]);
      return { ...s, devices: [{ ...s.devices[0]!, presence: laptop as never }, { ...s.devices[1]!, ...server }] };
    };
    await show(at("online"), <AgentPage kind="goose" />);
    expect(button("Sign in for gpu-box")).toBeDefined();
    expect(slot("copy-line")!.textContent).toMatch(/^Or type this\. On your computer.*lunafold agent login goose --on user@server$/);
    // The computer says that it can open none.
    answer = () => apiError(409, "invalid_state", { details: { state: "no_window", deviceId: LAPTOP } });
    await tap("Sign in for gpu-box");
    expect(slot("sign-in")!.textContent).toMatch(/^No window opens on MacBook\. Type this instead\.On your computer.*lunafold agent login goose --on user@server$/);
    expect(button("Sign in for gpu-box")).toBeUndefined();
    expect(app.get().toasts).toEqual([]);
    // No computer is on, or not the one that added it, so none can open it.
    for (const s of [at("offline"), at("online", { addedBy: "dev_other" })]) {
      await show(s, <AgentPage kind="goose" />);
      expect(button("Sign in for gpu-box")).toBeUndefined();
      expect(slot("copy-line")!.textContent).toMatch(/^On your computer.*lunafold agent login goose --on user@server$/);
    }
    // Nobody signs in on a server that is off.
    const off = at("online", { presence: "offline" });
    await show({ ...off, machine: power({ state: "stopped" }) }, <AgentPage kind="goose" />);
    expect(slot("sign-in")!.textContent).toBe("gpu-box is off. Sign in once it is on.");
    // One that the owner added with a line on its console: nobody knows an SSH address of it.
    await show(at("online", { addedVia: "line" }), <AgentPage kind="goose" />);
    expect(slot("copy-line")!.textContent).toMatch(/^On gpu-box.*docker exec -it lunafold-machine lunafold agent login goose$/);
    expect(button("Sign in for gpu-box")).toBeUndefined();
  });

  it("goes on from Ready to a new session with the agent, on the one machine that has it", async () => {
    // The last session ran on the server, which does not have it yet.
    app.set({ sessions: byId(session({ sessionId: "s1", spaceId: "spc_1", cwd: "", where: "cloud", runnerDeviceId: SERVER, lastHolderDeviceId: SERVER })) });
    await show(hub([CLAUDE, says("goose", "ready")], [CLAUDE, says("goose", "sign_in", { signIn: CODE })]), <AgentPage kind="goose" />);
    await tap("New session with Goose");
    expect(app.get().newSession).not.toBeNull();
    let start: StartWith | null = null;
    const Form = () => ((start = useStartWith(app.get().newSession)), null);
    render(<Form />, root);
    expect(start).toMatchObject({ agent: "goose", machine: { id: LAPTOP } });
  });

  it("waits for a machine that is off, and tries again where it failed", async () => {
    const s = hub([CLAUDE, says("goose", "failed", { problem: "download_failed" })], [CLAUDE, says("goose", "installing")]);
    s.machine = power({ state: "stopped" });
    s.devices = [s.devices[0]!, { ...s.devices[1]!, presence: "offline" }];
    await show(s, <AgentPage kind="goose" />);
    const [mac, box] = all('[data-slot="agent-machine"]');
    expect(box!.textContent).toContain("Waits until it is on");
    expect(mac!.textContent).toContain("MacBook could not download Goose. It tries again by itself.");
    answer = () => json(200, { agents: ["goose"] });
    await tap("Try again");
    expect(asked).toEqual(['POST /v1/agents {"kind":"goose"}']);
  });

  it("says why it did not start, and what a hub said that did not add it", async () => {
    await show(hub([CLAUDE, says("goose", "failed", { problem: "disk_full" })], [CLAUDE, says("goose", "ready")]), <AgentPage kind="goose" />);
    expect(slot("agent-machines")!.textContent).toContain("The disk of MacBook is full.");
    answer = () => apiError(413, "too_large", { details: { limitName: "addedAgentsMax", limit: 10 } });
    await show(hub([CLAUDE], [CLAUDE], []), <AgentPage kind="cline" />);
    await tap("Add");
    expect(app.get().toasts.at(-1)?.text).toBe("You have 10 agents. Remove one first.");
  });
});

describe("another agent goes on", () => {
  const open = (patch: object = {}) => session({ where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP, agent: "claude", ...patch } as never);
  const running = { state: "running", currentTurn: { turnId: "t1", startedAt: 1, promptId: null } };
  const ready = hub([CLAUDE, says("goose", "ready")], [CLAUDE]);
  const ask = async (s: DeploymentStatus, on = open()) => {
    let closed = 0;
    await show(s, null);
    render(<ChangeAgentSheet s={on} agent="goose" machines={machinesOf(s)} onClose={() => closed++} />, root);
    await settle();
    return () => closed;
  };

  it("says what it gets and, once for each, who gets it", async () => {
    // Goose works with the model that he chose in it. Its maker gets nothing.
    expect(["goose", "codex", "gemini"].map(goesTo)).toEqual(["the model that you chose in Goose", "OpenAI", "Google"]);
    answer = () => json(202, { session: open() });
    const closed = await ask(ready);
    expect(slot("change-agent")!.textContent).toContain("It gets this conversation as text, and your files are the same.");
    expect(slot("goes-to")!.textContent).toBe("The conversation goes to the model that you chose in Goose.");
    await tap("Go on");
    expect(asked[0]).toMatch(new RegExp(`^POST /v1/sessions/${open().sessionId}/agent .*"agent":"goose","when":"now"`));
    expect(closed()).toBe(1);
    render(null, root);
    await ask(ready);
    expect(slot("goes-to")).toBeNull();
  });

  it("asks when, while a reply runs", async () => {
    answer = () => json(202, { session: open(running) });
    await ask(ready, open(running));
    expect(button("Go on")).toBeUndefined();
    expect(button("Now")).toBeDefined();
    await tap("When this reply ends");
    expect(asked[0]).toContain('"when":"turn_end"');
  });

  it("stays open with one sentence when the hub does not take it, and has told nobody's name then", async () => {
    answer = () => apiError(409, "agent_not_available", { details: { deviceId: LAPTOP, reason: "device_outdated" } });
    const closed = await ask(ready);
    await tap("Go on");
    expect(slot("change-agent")!.querySelector('[role="alert"]')!.textContent).toBe("Update Lunafold on MacBook first.");
    expect([closed(), localStorage.getItem("lunafold.toldMakers")]).toEqual([0, null]);
  });

  it("has the sign-in where that is missing, and its buttons once it is there", async () => {
    await ask(hub([CLAUDE, says("goose", "sign_in", { signIn: HERE })], [CLAUDE]));
    expect(slot("agent-lacks")!.textContent).toContain("Goose is not signed in on MacBook.");
    expect([button("Sign in on MacBook") !== undefined, button("Go on")]).toEqual([true, undefined]);
    await ask(ready);
    expect([slot("agent-lacks"), button("Go on") !== undefined]).toEqual([null, true]);
  });

  /** gpu-box is a server of the owner's own, and has never had Goose. */
  const own = (state: string): DeploymentStatus => {
    const s = hub([CLAUDE, says("goose", "ready")], [CLAUDE, says("goose", "installing")]);
    const box = { state, since: 0, can: { start: state === "off", stop: state === "on", restart: false }, by: [], provider: "aws", key: "none" };
    return { ...s, machine: power({ provider: "own", power: box as never }), devices: [s.devices[0]!, { ...s.devices[1]!, presence: state === "on" ? "online" : "offline" }] };
  };
  const there = (patch: object = {}) => open({ where: "cloud", runnerDeviceId: null, lastHolderDeviceId: SERVER, ...patch });

  it("starts a server that is off, which the owner unlocks, and says what happens first", async () => {
    answer = () => json(202, { session: there() });
    const closed = await ask(own("off"), there());
    expect(slot("agent-first")!.textContent).toContain("gpu-box is off. It starts first and installs Goose.");
    expect(button("Go on")).toBeUndefined();
    // An unlock that is too old is asked for before anything goes to the hub.
    app.set({ stepUpAt: null });
    await tap("Start and go on");
    expect([asked, stepUpState.get().request?.reason]).toEqual([[], "Start gpu-box"]);
    app.set({ stepUpAt: Date.now() });
    completeStepUp(true);
    await settle();
    expect(asked[0]).toMatch(/^POST .*\/agent .*"agent":"goose","when":"now"/);
    expect(closed()).toBe(1);
  });

  it("says nothing when the owner takes the unlock back: the question is still there", async () => {
    const closed = await ask(own("off"), there());
    app.set({ stepUpAt: null });
    await tap("Start and go on");
    completeStepUp(false);
    await settle();
    expect([asked, closed(), slot("change-agent")!.querySelector('[role="alert"]')]).toEqual([[], 0, null]);
    expect(button("Start and go on")).toBeDefined();
  });

  it("waits in the box for a server that is off, and can be taken back", async () => {
    const waits = there({ state: "paused", pausedReason: "machine_offline", agentChange: { agent: "goose", state: "waiting", at: 1 } });
    const s = own("off");
    answer = () => json(202, { session: there() });
    await show(s, <ChangeBanner s={waits} machines={machinesOf(s)} look="x" />);
    expect(slot("agent-change")!.textContent).toBe("gpu-box is off. Goose goes on once it is on.Cancel");
    await tap("Cancel");
    expect(asked).toEqual([expect.stringMatching(/^POST .*\/agent\/cancel /)]);
    render(<ChangeBanner s={waits} machines={machinesOf(own("starting"))} look="x" />, root);
    await settle();
    expect(slot("agent-change")!.textContent).toBe("gpu-box is starting. Goose goes on once it is on.Cancel");
  });
});
