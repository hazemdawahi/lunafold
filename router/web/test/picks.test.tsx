// @vitest-environment happy-dom
import { flushSync } from "react-dom";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { DeploymentStatus, Device, SessionDetail } from "../src/contract.ts";
import { ApiError } from "../src/api/errors.ts";
import { setFetch } from "../src/api/http.ts";
import { useAskedAgent } from "../src/state/sessionActions.ts";
import { app, signedOut } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { models } from "../src/state/models.ts";
import { projectsOf } from "../src/state/projects.ts";
import { nextPicksOf } from "../src/state/start.ts";
import { useStore } from "../src/state/store.ts";
import { BarField } from "../src/ui/shared/Bar.tsx";
import { Choices } from "../src/ui/shared/Choices.tsx";
import { AgentList, MachineList, ModelList, preloadPicks, StartMachines, StartModels } from "../src/ui/shared/Pick.tsx";
import { PickRow } from "../src/ui/shared/PickRow.tsx";
import { SessionBar } from "../src/ui/shared/SessionBar.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, NS, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// What the bar of a session and of the next one opens (src/ui/shared/PickLists.tsx, StartLists.tsx): the machines, the
// agents, and the models by agent. The hub of this file can change the model; the page's own call for it comes with the
// hub's route (src/state/models.ts).

const hub = vi.hoisted(() => ({ calls: [] as unknown[][], refuses: null as Error | null }));
vi.mock("../src/state/models.ts", async (original) => {
  const call = async (...args: unknown[]) => {
    hub.calls.push(args);
    if (hub.refuses) throw hub.refuses;
  };
  return {
    ...(await original<typeof import("../src/state/models.ts")>()),
    setModel: (s: { sessionId: string }, id: string) => call("model", s.sessionId, id),
  };
});

const option = { id: "model", name: "Model", type: "select", category: "model", currentValue: "sonnet", options: [{ value: "opus", name: "Opus 5.6", description: "For hard work" }, { value: "sonnet", name: "Sonnet 5.6" }] };
const open = (patch: Partial<SessionDetail> = {}) => session({ sessionId: "a", configOptions: [option] as never, ...patch });
const works = (...kinds: string[]) => kinds.map((agent) => ({ agent, ok: true })) as never;
/** The server, with what it says of itself: the fact beside its name. */
const box = (patch: Partial<Device> = {}) => serverDevice({ presence: "online", hardware: { memoryBytes: 4 * 1024 ** 3 }, ...patch } as Partial<Device>);
const machinesWith = (...kinds: string[]) => machinesOf(status({ devices: [device({ presence: "online", agents: works(...kinds) }), serverDevice({ presence: "online" })] }));

let root: HTMLElement;
beforeAll(async () => {
  // The lists are a download of their own (shell/parts/picks.ts).
  preloadPicks();
  await import("../src/ui/shell/parts/picks.ts");
  await flush();
});
beforeEach(() => {
  root = document.body.appendChild(document.createElement("div"));
  hub.calls = [];
  hub.refuses = null;
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
  models.set({ seen: {} });
  vi.useRealTimers();
});

const settle = async () => {
  for (let i = 0; i < 6; i++) await flush();
};
const all = (selector: string) => [...root.querySelectorAll<HTMLElement>(selector)];
const words =(el: Element) => el.textContent!.replace(/\s+/g, " ").trim();
/** Where the grey note of a row stands: in the line of its name, or under it. */
const noteOf = (row: Element) => {
  const name = row.querySelector(".type-row")!;
  return name.nextElementSibling ? "beside" : name.parentElement!.nextElementSibling ? "under" : null;
};
/** The gold check: this one is in use. */
const chosen = (el: Element) => el.querySelector('[data-slot="chosen"]') !== null;

describe("the agents", () => {
  /** What the session's page asks about next. */
  const Asked = () => <output>{useAskedAgent("a")}</output>;
  const asked = () => root.querySelector("output")!.textContent;

  it("are one tap each, with a gold check at the one in use; a tap on another asks how it goes on and changes nothing yet", async () => {
    app.set({ sessions: byId(open()) });
    render(
      <>
        <AgentList s={open()} machines={[]} agents={["claude", "codex"]} />
        <Asked />
      </>,
      root,
    );
    const rows = all('[data-slot="agent-option"]');
    expect(rows.map((r) => [words(r), r.getAttribute("aria-pressed"), chosen(r)])).toEqual([["Claude", "true", true], ["Codex", "false", false]]);
    // The one in use has nothing to change.
    rows[0]!.click();
    await flush();
    expect(asked()).toBe("");
    rows[1]!.click();
    await flush();
    expect(asked()).toBe("codex");
    expect([app.get().sessions.a!.agent, hub.calls]).toEqual(["claude", []]);
  });

  it("say what one that is not ready needs on the session's machine, and lead to all others", () => {
    const agents = [{ agent: "claude", ok: true, state: "ready" }, { agent: "goose", ok: false, state: "sign_in" }, { agent: "cline", ok: false, state: "installing" }] as never;
    const machines = machinesOf(status({ devices: [device({ presence: "online" }), serverDevice({ presence: "online", agents })] }));
    render(<AgentList s={open()} machines={machines} agents={["claude", "cline", "goose", "kilo"]} />, root);
    expect(all('[data-slot="agent-option"]').map(words)).toEqual(["Claude", "ClineBeing installed on build-box", "GooseSign in on build-box first", "KiloBeing installed on build-box"]);
    expect([words(all('[data-slot="add-agent"]')[0]!), all('[data-slot="add-agent"]')[0]!.getAttribute("href")]).toEqual(["Add an agent", "#/settings/agents"]);
  });

  it("make a list on a hub that knows of others; on an older one the agent is a quiet label", () => {
    const agent = () => root.querySelector('[data-chip="agent"], [data-pick="agent-pick"]')!;
    app.set({ status: status() });
    render(<SessionBar s={open()} detail={open()} machines={machinesWith("claude")} />, root);
    expect([agent().tagName, words(agent())]).toEqual(["DIV", "AgentClaude"]);
    render(<SessionBar s={open()} detail={open()} machines={machinesWith("claude", "codex")} />, root);
    expect([agent().tagName, words(agent())]).toEqual(["DIV", "AgentClaude"]);
    app.set({ status: status({ settings: { ...status().settings, agents: [] } }) });
    render(<SessionBar s={open()} detail={open()} machines={machinesWith("claude")} />, root);
    expect([agent().tagName, agent().getAttribute("aria-label")]).toEqual(["BUTTON", "Agent: Claude"]);
  });
});

describe("the models", () => {
  it("stand by agent: the session's own with a check, and one line to go on with another agent", async () => {
    app.set({ sessions: byId(open()) });
    const Asked = () => <output>{useAskedAgent("a")}</output>;
    render(
      <>
        <ModelList s={open()} detail={open()} agents={["claude", "codex"]} />
        <Asked />
      </>,
      root,
    );
    expect(all('[role="group"]').map((g) => [words(g.querySelector("p")!), [...g.querySelectorAll("button")].map((b) => [words(b), b.getAttribute("aria-pressed")])])).toEqual([
      ["Claude", [["Opus 5.6For hard work", "false"], ["Sonnet 5.6", "true"]]],
      ["Codex", [["Go on with Codex", "false"]]],
    ]);
    all('[data-slot="model-option"]')[0]!.click();
    expect(models.get().seen.a).toBe("Opus 5.6");
    all('[data-slot="agent-option"]')[0]!.click();
    await flush();
    // The other agent is asked about first (ChangeAgentSheet.tsx).
    expect(hub.calls).toEqual([["model", "a", "opus"]]);
    expect(root.querySelector("output")!.textContent).toBe("codex");
  });

  it("have no name of the agent over them while there is one, and their notes in one way: all beside the names, or all under them", () => {
    const notes = (...said: string[]) => {
      const s = open({ configOptions: [{ ...option, options: option.options.map((o, i) => ({ ...o, description: said[i] })) }] as never });
      render(<ModelList s={s} detail={s} />, root);
      return all('[data-slot="model-option"]').map((row) => [words(row), noteOf(row)]);
    };
    expect(notes("For hard, long work", "For everyday work")).toEqual([
      ["Opus 5.6For hard, long work", "beside"],
      ["Sonnet 5.6For everyday work", "beside"],
    ]);
    expect(all('[role="group"]')).toEqual([]);
    expect(notes("For work that is hard, long, or both", "For everyday work")).toEqual([
      ["Opus 5.6For work that is hard, long, or both", "under"],
      ["Sonnet 5.6For everyday work", "under"],
    ]);
  });

  it("show the change at once and take it back when the hub refuses", async () => {
    models.set({ seen: { a: "Sonnet 5.6" } });
    hub.refuses = new ApiError(503, { code: "unavailable" });
    render(<ModelList s={open()} detail={open()} />, root);
    all('[data-slot="model-option"]')[0]!.click();
    expect(models.get().seen.a).toBe("Opus 5.6");
    await flush();
    expect(models.get().seen.a).toBe("Sonnet 5.6");
    expect(app.get().toasts.map((t) => t.text)).toEqual([expect.stringMatching(/^The model did not change\. /)]);
  });

  it("have a field that opens them where the session says what there is, and a label where it does not", () => {
    const one = machinesWith("claude");
    const model = () => root.querySelector('[data-chip="model"], [data-pick="model-pick"]')!;
    render(<SessionBar s={open()} detail={open()} machines={one} />, root);
    expect([model().tagName, model().getAttribute("aria-label")]).toEqual(["BUTTON", "Model: Sonnet 5.6"]);
    const none = open({ sessionId: "b", configOptions: [] });
    render(<SessionBar s={none} detail={none} machines={one} />, root);
    expect([model().tagName, words(model())]).toEqual(["DIV", "ModelDefault"]);
    // One that has said it before keeps the name it was seen with.
    const quiet = open({ configOptions: [] });
    render(<SessionBar s={quiet} detail={quiet} machines={one} />, root);
    expect([model().tagName, words(model())]).toEqual(["DIV", "ModelSonnet 5.6"]);
    // On a phone the agent and its model share a field.
    const view = (window as unknown as { happyDOM: { setViewport(size: { width: number }): void } }).happyDOM;
    const before = window.innerWidth;
    view.setViewport({ width: 390 });
    render(<SessionBar s={open()} detail={open()} machines={one} />, root);
    expect([model().tagName, model().getAttribute("aria-label")]).toEqual(["BUTTON", "Agent: Claude Sonnet 5.6"]);
    view.setViewport({ width: before });
  });
});

describe("the machines", () => {
  const AIR = "dev_01m6b1qk4t7zc2n8r5vw3xhj9a";
  const list = (s: SessionDetail, patch: Partial<DeploymentStatus> = {}) => {
    const st = status({ devices: [device({ presence: "online" }), box(), device({ deviceId: AIR, name: "MacBook Air", primary: false, presence: "sleeping" })], ...patch });
    app.set({ status: st, sessions: byId(s) });
    render(<MachineList s={s} machines={machinesOf(st)} />, root);
    // The whole row is the choice, or it is no button at all.
    return all('[data-slot="machine-option"]').map((r) => ({ words: words(r), here: chosen(r), tap: r.tagName === "BUTTON" }));
  };

  it("say what each is good at beside its name, and its state only when it is not simply there", () => {
    const copy = box({ deviceId: "dev_01m6b1qk4t7zc2n8r5vw3xhj9b", name: "build-box 2", presence: "online" });
    const devices = [device({ presence: "online" }), box(), copy, device({ deviceId: AIR, name: "MacBook Air", primary: false, presence: "sleeping" })];
    expect(list(open(), { devices })).toEqual([
      { words: "Studio MacBook", here: false, tap: true },
      { words: "MacBook AirAsleep", here: false, tap: false },
      { words: "build-box4 GB RAM", here: true, tap: true },
      // A copy of the server is there, and no session runs on it (D-403).
      { words: "build-box 24 GB RAMIt runs no sessions.", here: false, tap: false },
    ]);
  });

  it("move the session with one tap, at once on the page, and ask nothing else", async () => {
    const sent: unknown[] = [];
    setFetch(async (url, init) => {
      sent.push([url, JSON.parse(String(init.body))]);
      return json(200, { session: open({ where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP }) });
    });
    const rows = list(open());
    expect(rows.map((r) => r.tap)).toEqual([true, false, true]);
    // The list says nothing more: the session's own page says what a move does.
    expect(words(root)).toBe("Studio MacBookMacBook AirAsleepbuild-box4 GB RAM");
    all('[data-slot="machine-option"]')[0]!.click();
    expect(app.get().sessions.a!.state).toBe("handoff");
    await flush();
    expect(sent).toEqual([["/v1/sessions/a/run-on", { deviceId: LAPTOP, when: "turn_end" }]]);
    // The one it is on has nothing to do.
    all('[data-slot="machine-option"]')[2]!.click();
    await flush();
    expect(sent).toHaveLength(1);
  });

  it("let a running reply end first, and take the move back with one line when the hub refuses", async () => {
    setFetch(async () => apiError(409, "laptop_not_present"));
    list(open({ state: "running" }));
    all('[data-slot="machine-option"]')[0]!.click();
    expect(app.get().sessions.a).toMatchObject({ state: "running", moveAtTurnEnd: LAPTOP });
    await flush();
    expect(app.get().sessions.a!.moveAtTurnEnd).toBeUndefined();
    expect(app.get().toasts.map((t) => t.text)).toEqual(["Not moved. Studio MacBook cannot take the session now."]);
  });

  it("have the check at the one that was chosen while its reply ends, and a second tap on it cuts nothing", async () => {
    setFetch(async () => Promise.reject(new Error("nothing is sent")));
    expect(list(open({ state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true }))).toEqual([
      { words: "Studio MacBook", here: true, tap: true },
      { words: "MacBook AirAsleep", here: false, tap: false },
      { words: "build-box4 GB RAMHere until this reply ends.", here: false, tap: true },
    ]);
    all('[data-slot="machine-option"]')[0]!.click();
    await flush();
    expect([app.get().sessions.a!.moveAtTurnEnd, app.get().toasts]).toEqual([LAPTOP, []]);
  });

  it("take a move back that still waits, with a tap on the machine it is on", async () => {
    const sent: unknown[] = [];
    setFetch(async (url, init) => {
      sent.push([url, JSON.parse(String(init.body))]);
      return json(202, { session: open({ state: "running" }) });
    });
    list(open({ state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true }));
    all('[data-slot="machine-option"]')[2]!.click();
    // At once, and the reply goes on.
    expect(app.get().sessions.a).toMatchObject({ state: "running", moveAtTurnEnd: undefined, switchAtTurnEnd: undefined });
    await flush();
    expect(sent).toEqual([["/v1/sessions/a/run-on", { deviceId: SERVER, when: "turn_end" }]]);
  });

  it("offer every machine that is there, and the server while it is off: it starts for the session", async () => {
    const sent: unknown[] = [];
    setFetch(async (url, init) => {
      sent.push([url, JSON.parse(String(init.body))]);
      return json(202, { session: open({ where: "cloud", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, state: "idle" }) });
    });
    const s = open({ where: "laptop", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, state: "idle" });
    expect(list(s, { machine: power({ state: "stopped" }) })).toEqual([
      { words: "Studio MacBook", here: true, tap: true },
      { words: "MacBook AirAsleep", here: false, tap: false },
      { words: "build-box4 GB RAMOff", here: false, tap: true },
    ]);
    all('[data-slot="machine-option"]')[2]!.click();
    await flush();
    expect(sent).toEqual([["/v1/sessions/a/run-on", { deviceId: SERVER, when: "turn_end" }]]);
  });
});

describe("what the next session starts with", () => {
  const at = { spaceId: NS, cwd: "lunafold" };
  const signedIn = (agent: string, ...names: string[]) => ({ agent, ok: true, ...(names.length > 0 ? { models: names.map((name) => ({ id: name.toLowerCase(), name })) } : {}) });
  const know = (hub: Partial<DeploymentStatus> = {}, laptop: Partial<Device> = {}, server: Partial<Device> = {}) =>
    app.set({ status: status({ ...hub, devices: [device({ presence: "online", ...laptop }), box(server)] }), sessions: byId(open({ state: "idle", where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP })), sessionsLoaded: true });

  /** The session used last has said nothing of its model: what the page asks for when this browser never saw it. */
  const noModel = async () => json(200, open({ configOptions: undefined }));
  beforeEach(() => setFetch(noModel));

  it("is three quiet labels while there is nothing to choose, and bones while the hub has not said it", async () => {
    render(<Choices at={at} />, root);
    expect([all("button").length, all('[aria-busy="true"]').length, words(root)]).toEqual([0, 3, "AgentMachineModel"]);
    // One machine, and no other one to pick.
    know({ machine: power({ provider: "none", state: "not_configured", deviceId: null }) }, {}, { revokedAt: 1 });
    render(<Choices at={{ ...at }} />, root);
    expect([all("button").length, all('[aria-busy="true"]').length, words(root)]).toEqual([0, 1, "AgentClaudeMachineStudio MacBookModel"]);
    await settle();
    expect([all("button").length, all('[aria-busy="true"]').length, words(root)]).toEqual([0, 0, "AgentClaudeMachineStudio MacBookModelDefault"]);
  });

  it("asks once for the model of the last session where this browser never saw it, and names the exact one", async () => {
    const asked: string[] = [];
    setFetch(async (url) => {
      asked.push(url);
      return json(200, open());
    });
    know();
    const field = () => words(root.querySelector('[data-chip="choose-model"]')!);
    render(<Choices at={at} />, root);
    // A word that is a guess would change under the eye: the place waits for the answer.
    expect(field()).toBe("Model");
    await settle();
    expect(field()).toBe("ModelSonnet 5.6");
    render(null, root);
    render(<Choices at={{ ...at }} />, root);
    expect(field()).toBe("ModelSonnet 5.6");
    await settle();
    // What the page asks beside it, such as where the big files are, has its own time.
    expect(asked.filter((url) => url.startsWith("/v1/sessions"))).toEqual(["/v1/sessions/a"]);
  });

  it("has a list where there is something to pick: a tap picks for the next session, and nothing is sent", async () => {
    setFetch(async (_url, init) => (init.method === "GET" ? noModel() : Promise.reject(new Error("nothing is sent before the session starts"))));
    know({}, { agents: [signedIn("claude", "Opus", "Sonnet")] as never }, { agents: [signedIn("claude", "Opus"), signedIn("codex", "Large")] as never });
    render(
      <>
        <Choices at={at} />
        <StartMachines at={at} />
        <StartModels at={at} />
      </>,
      root,
    );
    await settle();
    expect(all("[data-slot='field-button']").map((b) => b.getAttribute("aria-label"))).toEqual(["Agent: Claude", "Machine: Studio MacBook", "Model: Default"]);
    const rows = () => all("[data-pick-row]").map((r) => [words(r), r.getAttribute("aria-pressed")]);
    expect(rows()).toEqual([
      ["Studio MacBook", "true"],
      ["build-box4 GB RAM", "false"],
      ["DefaultClaude picks", "true"],
      ["Opus", "false"],
      ["Sonnet", "false"],
      ["Large", "false"],
    ]);
    const tap = (name: string) => flushSync(() => all("[data-pick-row]").find((r) => words(r).startsWith(name))!.click());
    tap("build-box");
    // The models are the ones of the machine it starts on.
    expect(rows().map(([name]) => name)).toEqual(["Studio MacBook", "build-box4 GB RAM", "DefaultClaude picks", "Opus", "Large"]);
    tap("Large");
    const { status: known, sessions } = app.get();
    expect(nextPicksOf(at, projectsOf(known, sessions))).toEqual({ deviceId: serverDevice().deviceId, agent: "codex", modelId: "large" });
    expect(all("[data-slot='field-button']").map((b) => b.getAttribute("aria-label"))).toEqual(["Agent: Codex", "Machine: build-box", "Model: Large"]);
    // Back to what the agent takes by itself.
    tap("Default");
    expect(all("[data-slot='field-button']").at(-1)!.getAttribute("aria-label")).toBe("Model: Default");
  });

  it("has the note of the agent's own choice where the models have theirs", () => {
    const list = (...models: Array<{ name: string; description: string }>) => {
      know({}, { agents: [{ agent: "claude", ok: true, models: models.map((m) => ({ id: m.name.toLowerCase(), ...m })) }] as never });
      render(<StartModels at={at} />, root);
      return all('[data-slot="model-option"]').map((row) => [words(row), noteOf(row)]);
    };
    expect(list({ name: "Opus 5.6", description: "For hard, long work" })).toEqual([
      ["DefaultClaude picks", "beside"],
      ["Opus 5.6For hard, long work", "beside"],
    ]);
    expect(list({ name: "Opus 5.6", description: "The strongest one, for the hardest work" })).toEqual([
      ["DefaultClaude picks", "under"],
      ["Opus 5.6The strongest one, for the hardest work", "under"],
    ]);
  });

  it("belongs to one project: where another one takes its place, that one's own picks show", () => {
    know();
    app.set({ sessions: byId(open({ cwd: "lunafold", where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP }), open({ sessionId: "b", cwd: "website", where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP })) });
    const show = (cwd: string) => {
      render(
        <>
          <Choices at={{ spaceId: NS, cwd }} />
          <StartMachines at={{ spaceId: NS, cwd }} />
        </>,
        root,
      );
      return root.querySelector('[data-pick="choose-machine"]')!.getAttribute("aria-label");
    };
    expect(show("lunafold")).toBe("Machine: Studio MacBook");
    flushSync(() => all('[data-slot="machine-option"]')[1]!.click());
    expect(show("lunafold")).toBe("Machine: build-box");
    expect(show("website")).toBe("Machine: Studio MacBook");
    expect(show("lunafold")).toBe("Machine: build-box");
  });

  it("starts with the model of the session that was open before it, by its whole name", async () => {
    know();
    const field = () => words(root.querySelector('[data-chip="choose-model"]')!);
    render(<Choices at={at} />, root);
    await settle();
    expect(field()).toBe("ModelDefault");
    render(<SessionBar s={open()} detail={open()} machines={machinesWith("claude")} />, root);
    render(<Choices at={{ ...at }} />, root);
    expect(field()).toBe("ModelSonnet 5.6");
  });

  it("says why a machine that is there cannot be picked: its agent is not signed in", () => {
    know({}, { agents: [signedIn("claude")] as never }, { agents: [signedIn("codex")] as never });
    render(<StartMachines at={at} />, root);
    expect(all('[data-slot="machine-option"]').map((r) => [words(r), r.tagName])).toEqual([
      ["Studio MacBook", "BUTTON"],
      ["build-box4 GB RAMClaude is not signed in there.", "DIV"],
    ]);
  });
});

describe("the bar", () => {
  it("has a small word over each value: a button with a list, a quiet label without one", () => {
    render(<BarField label="Model" value="Opus 5.6" slot="choose-model" />, root);
    expect([all("button").length, words(root)]).toEqual([0, "ModelOpus 5.6"]);
    render(
      <BarField label="Model" value="Opus 5.6" slot="choose-model">
        <p>the list</p>
      </BarField>,
      root,
    );
    expect(all("button").map((b) => b.getAttribute("aria-label"))).toEqual(["Model: Opus 5.6"]);
    // Where a long name takes a second line, the number stays with its word and what is in brackets together.
    render(<BarField label="Model" value="Opus 5.6 (1M context)" slot="choose-model" />, root);
    expect(root.querySelector('[data-slot="field-value"]')!.textContent).toBe("Opus\u00a05.6 (1M\u00a0context)");
    render(
      <BarField label="Machine" value={null} none="Pick one">
        <p>the list</p>
      </BarField>,
      root,
    );
    expect(all("button").map((b) => b.getAttribute("aria-label"))).toEqual(["Machine: Pick one"]);
  });

  const Field = ({ value }: { value: string }) => <BarField label="Machine" value={value} />;
  /** The page has the hub's own answer: its status and its sessions, and no copy of last time. */
  const heard = { auth: "signed_in", status: status(), sessions: {}, sessionsLoaded: true, stale: false } as const;
  const news = () => [all("[data-new]").map(words), all("[data-gone]").map(words)];

  it("shows a value that has changed in gold for some seconds, and the old one goes", () => {
    vi.useFakeTimers();
    app.set(heard);
    render(<Field value="build-box" />, root);
    expect(all("[data-new]")).toEqual([]);
    render(<Field value="Studio MacBook" />, root);
    expect([all("[data-new]").map(words), all("[data-gone]").map((e) => [words(e), e.getAttribute("aria-hidden")])]).toEqual([["Studio MacBook"], [["build-box", "true"]]]);
    flushSync(() => vi.advanceTimersByTime(300));
    expect([all("[data-new]").length, all("[data-gone]").length]).toEqual([1, 0]);
    flushSync(() => vi.advanceTimersByTime(7000));
    expect([all("[data-new]").length, words(root)]).toEqual([0, "MachineStudio MacBook"]);
  });

  it("takes the first true value quietly: what the page remembered, or a status before its sessions, was no news", () => {
    // The field as a screen draws it: its value comes from the store that the hub's answer comes into, in the same render.
    const NAMES = ["build-box", "Studio MacBook", "MacBook Air"];
    const Shown = () => <Field value={useStore(app, (s) => NAMES[s.heardAt ?? 0]!)} />;

    // The copy of last time names one machine, the hub's answer the next: nobody changed anything.
    app.set({ ...heard, stale: true, heardAt: 0 });
    render(<Shown />, root);
    expect(words(root)).toBe("Machinebuild-box");
    flushSync(() => app.set({ stale: false, heardAt: 1 }));
    expect([news(), words(root)]).toEqual([[[], []], "MachineStudio MacBook"]);
    // From here on a value of the hub's own follows another: that is news.
    flushSync(() => app.set({ heardAt: 2 }));
    expect(news()).toEqual([["MacBook Air"], ["Studio MacBook"]]);
    render(null, root);

    // A page opened by its address: the status names a machine before the sessions say where the last one ran.
    app.set({ ...heard, sessionsLoaded: false, heardAt: 0 });
    render(<Shown />, root);
    flushSync(() => app.set({ sessionsLoaded: true, heardAt: 1 }));
    expect([news(), words(root)]).toEqual([[[], []], "MachineStudio MacBook"]);
  });

  it("of a session has agent, machine and model, one tap each, in this order", () => {
    app.set({ status: status({ settings: { ...status().settings, agents: ["codex"] } }) });
    render(<SessionBar s={open()} detail={open()} machines={machinesWith("claude", "codex")} />, root);
    expect(root.querySelector('[role="group"]')!.getAttribute("aria-label")).toBe("This session runs with");
    expect(all("button").map((b) => b.getAttribute("aria-label"))).toEqual(["Agent: Claude", "Machine: build-box", "Model: Sonnet 5.6"]);
  });
});

describe("a row", () => {
  it("counts from the press on, shows it for a moment although it is the one in use then, and takes no second tap", () => {
    vi.useFakeTimers();
    const picked: string[] = [];
    const Row = ({ current }: { current: boolean }) => <PickRow title="build-box" current={current} onPick={() => picked.push("build-box")} />;
    render(<Row current={false} />, root);
    const [row] = all("button");
    flushSync(() => row!.click());
    flushSync(() => row!.click());
    render(<Row current />, root);
    expect([picked, row!.hasAttribute("data-pressed"), chosen(row!)]).toEqual([["build-box"], true, true]);
  });

  it("that is in use already shows no press", () => {
    render(<PickRow title="build-box" current onPick={() => undefined} />, root);
    const [row] = all("button");
    flushSync(() => row!.click());
    expect(row!.hasAttribute("data-pressed")).toBe(false);
  });

  it("that cannot be chosen is no button", () => {
    render(<PickRow title="MacBook Air" aside="Asleep" />, root);
    expect([all("button").length, words(root)]).toEqual([0, "MacBook AirAsleep"]);
  });
});
