// @vitest-environment happy-dom
import statusYes from "../../../contracts/examples/files-api/DeploymentStatus.owner-yes.json";
import guardExample from "../../../contracts/examples/state/GuardConfirmation.json";
import { flushSync } from "react-dom";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { D, type DeploymentStatus, type Device, type Entry, type GuardConfirmation, type PendingElicitation, type PendingPermission, type SessionDetail, type SessionRequest, type SessionSummary, type TrustCard } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { completeStepUp, stepUpState } from "../src/auth/stepUp.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app, signedOut } from "../src/state/app.ts";
import { openRequests } from "../src/state/details.ts";
import { machinesOf, type Machine } from "../src/state/machines.ts";
import { twoVersions, useNeeds, type Need } from "../src/state/needs.ts";
import { projectsOf } from "../src/state/projects.ts";
import { push } from "../src/state/push.ts";
import { DialogHost } from "../src/ui/dialogs.tsx";
import { FirstDay, HomeScreen } from "../src/ui/home/HomeScreen.tsx";
import { Leaves } from "../src/ui/home/motion.tsx";
import { arrange, NeedsPanel, type Shown } from "../src/ui/home/NeedsPanel.tsx";
import { answersOf, mainAnswer, ownTitle, questionsOf, quickQuestion } from "../src/ui/home/quick.ts";
import { PROJECTS_SHOWN, steady, treeOf } from "../src/ui/home/tree.ts";
import { agentThere, or } from "../src/ui/home/FirstDay.tsx";
import { asksWords, awayWords, doneWords, machineNow, mayWords, nowWords, waitingWords, wakeWords } from "../src/ui/home/words.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { AGENT_PROFILES } from "../../../contracts/ts/src/agent-profiles.ts";
import { byId, device, LAPTOP, NS, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// Home (src/ui/home): what it says and in which order, and the panel that asks. e2e/home*.ts has it in a browser.

// The card that says that this phone does not ring yet; notifications.test.tsx has it.
vi.mock("../src/ui/shell/parts/notifications.ts", () => ({ PhoneCard: () => <p data-slot="phone-card">This phone does not ring yet</p> }));

const NOW = new Date(2026, 11, 21, 18, 46).getTime();
const HOUR = 3_600_000;
const DAY = 24 * HOUR;

let root: HTMLElement | null = null;
// A button that asks for the device unlock loads that code when it shows. It is here before the first test, so that what
// it asks the hub for falls into the test that shows the button and not into a later one. So is the first day's text.
beforeAll(async () => void (await Promise.all([import("../src/auth/passkeys.ts"), FirstDay.preload()])));
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  signedOut();
  app.set({ auth: "unknown", toasts: [], stepUpAt: null });
});
function show(node: React.ReactNode): HTMLElement {
  if (!root) {
    root = document.createElement("div");
    document.body.appendChild(root);
  }
  render(node, root);
  return root;
}
const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};

describe("words", () => {
  it("say when a session was done as one would: the time today, the day yesterday, then how long ago", () => {
    const done = (at: number) => doneWords(at, NOW, "en-US").replace(/\u202f/g, " ");
    expect(done(NOW - 20_000)).toBe("Done just now");
    // Newer than the page's own clock, which ticks every 30 s.
    expect(done(NOW + 20_000)).toBe("Done just now");
    expect(done(new Date(2026, 11, 21, 16, 20).getTime())).toBe("Done at 4:20 PM");
    expect(done(new Date(2026, 11, 20, 23, 59).getTime())).toBe("Done yesterday");
    expect(done(NOW - 5 * DAY)).toBe("Done 5 d ago");
    expect(done(new Date(2026, 10, 3, 9).getTime())).toBe("Done Nov 3");
    expect(done(new Date(2025, 10, 3, 9).getTime())).toBe("Done Nov 3, 2025");
  });

  it("know each agent's command, and put names together", () => {
    for (const p of AGENT_PROFILES) expect(agentThere({ agents: [{ agent: p.kind, ok: true } as never] })).toBe(p.find.commands[0]);
    expect([or(["a"]), or(["a", "b"]), or(["a", "b", "c"])]).toEqual(["a", "a or b", "a, b or c"]);
  });

  it("say what a session does now: it needs you, something is being made there, or what it waits for", () => {
    const machines = machinesOf(status({ devices: [device({ name: "Studio MacBook", presence: "sleeping" }), serverDevice()] }));
    const now = (patch: Partial<SessionDetail> & { continueOn?: string }) => nowWords(session({ lastActivityAt: NOW, ...patch }), machines, NOW);
    expect(now({})).toEqual({ text: "Done just now", needsYou: false, making: false });
    expect(now({ state: "running" })).toEqual({ text: "Working", needsYou: false, making: true });
    // The hub calls it a move from the pick on, and the reply goes on until its end.
    const moves = { state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true } as const;
    expect(now(moves)).toEqual({ text: "Moves to Studio MacBook after this reply", needsYou: false, making: true });
    // To a machine that the page has never heard of.
    expect(now({ ...moves, moveAtTurnEnd: "dev_new" }).text).toBe("Moves after this reply");
    // It asks for something before it goes.
    expect(now({ ...moves, pendingInputs: 1 })).toEqual({ text: "Needs you", needsYou: true, making: false });
    for (const patch of [{ state: "awaiting_permission", pendingInputs: 1 }, { state: "error", errorReason: "agent_crashed" }, { state: "paused", pausedReason: "trust_needed" }, { state: "paused", pausedReason: "budget_exceeded" }] as const) {
      expect(now(patch), JSON.stringify(patch)).toEqual({ text: "Needs you", needsYou: true, making: false });
    }
    const waits = { state: "paused", pausedReason: "laptop_away", where: "none", runnerDeviceId: null, lastHolderDeviceId: LAPTOP } as const;
    expect(now(waits).text).toBe("Waits until it wakes");
    // Its row names the server; what it waits for is the computer.
    expect(now({ ...waits, where: "cloud", lastHolderDeviceId: SERVER, registeredByDeviceId: LAPTOP }).text).toBe("Waits for Studio MacBook");
    expect(now({ state: "paused", pausedReason: "open_in_stale_terminal", where: "laptop" }).text).toBe("Open in a terminal");
    // Its machine is asked to let go of it: it goes to the other one.
    const leaves = { ...waits, state: "handoff", pausedReason: null, where: "laptop", runnerDeviceId: LAPTOP, lease: { holderDeviceId: LAPTOP, status: "revoking" } as never } as const;
    expect(now(leaves)).toEqual({ text: "Moving to build-box", needsYou: false, making: true });
    // Nobody has to let go of it: its own machine starts it, and nothing moves.
    expect(now({ ...waits, state: "handoff", pausedReason: null, where: "cloud", lastHolderDeviceId: SERVER })).toEqual({ text: "Working", needsYou: false, making: true });
    expect(now({ state: "a_new_state" as never }).text).toBe("Waiting");
  });

  it("say of a machine only what is not the ordinary: nothing for one that is there and has nothing to do", () => {
    const m = (patch: Partial<Machine>): Machine => ({ ...machinesOf(status())[0]!, state: "online", sessions: 0, since: null, ...patch });
    const now = (patch: Partial<Machine>) => machineNow(m(patch), NOW, "en-US")?.replace(/\u202f/g, " ") ?? null;
    expect(now({})).toBeNull();
    expect(now({ sessions: 1 })).toBe("1 session");
    expect(now({ sessions: 3 })).toBe("3 sessions");
    expect(now({ state: "asleep", since: new Date(2026, 11, 21, 18, 20).getTime() })).toBe("Asleep since 6:20 PM");
    expect(now({ state: "offline", since: NOW - 2 * DAY })).toBe("Offline since Dec 19");
    expect(now({ state: "offline" })).toBe("Offline");
    expect(now({ state: "off", since: NOW - DAY })).toBe("Off");
    expect(now({ state: "failed" })).toBe("Did not start");
  });

  it("ask in the first person, and name the machine", () => {
    expect(mayWords("execute", "build-box")).toBe("May I run this command on build-box?");
    expect(mayWords("edit", null)).toBe("May I change this file?");
    expect(mayWords("a_new_kind", "build-box")).toBe("May I use this tool on build-box?");
    expect(["write", "plan", "enter_plan"].map((kind) => mayWords(kind, null))).toEqual(["May I write this file?", "May I start with this plan?", "May I make a plan first?"]);
    expect(["execute", "write", "plan", "a_new_kind", null].map((kind) => asksWords("Claude", kind))).toEqual([
      "Claude asks to run a command",
      "Claude asks to write a file",
      "Claude asks to start with its plan",
      "Claude asks to use a tool",
      "Claude asks to use a tool",
    ]);
  });

  it("call the only laptop yours, and a computer by its name where there are more or where it is no laptop", () => {
    const of = (...names: string[]) => machinesOf(status({ devices: names.map((name, i) => device({ deviceId: `dev_${i}`, name, primary: i === 0, presence: "sleeping" })), machine: power({ provider: "none" }) }));
    const [laptop] = of("Studio MacBook");
    expect(awayWords(laptop!, of("Studio MacBook"))).toBe("Your laptop is asleep");
    expect(awayWords(laptop!, of("Studio MacBook", "Mac mini"))).toBe("Studio MacBook is asleep");
    const [mini] = of("Mac mini");
    expect(awayWords({ ...mini!, state: "offline" }, of("Mac mini"))).toBe("Mac mini is offline");
    expect(awayWords(null, [])).toBe("Your computer is asleep");
    // And what helps where no other machine can go on with them.
    expect([waitingWords(1), waitingWords(3)]).toEqual(["This session waits.", "3 sessions wait."]);
    expect(wakeWords(laptop!, of("Studio MacBook"), 1)).toBe("Open your laptop, and it goes on.");
    expect(wakeWords(laptop!, of("Studio MacBook", "Mac mini"), 3)).toBe("Open Studio MacBook, and they go on.");
    expect(wakeWords(mini!, of("Mac mini"), 1)).toBe("Wake Mac mini, and it goes on.");
    expect(wakeWords({ ...laptop!, state: "offline" }, of("Studio MacBook"), 2)).toBe("They go on once your laptop is back.");
    expect(wakeWords(null, [], 1)).toBe("Wake your computer, and it goes on.");
  });
});

describe("the tree of projects", () => {
  let n = 0;
  const at = (cwd: string, ago: number, patch: Partial<SessionDetail> = {}): SessionSummary => session({ sessionId: `${cwd || "root"}-${n++}`, spaceId: NS, cwd, title: null, lastActivityAt: NOW - ago, ...patch });
  const tree = (...list: SessionSummary[]) => {
    const sessions = byId(...list);
    return treeOf(sessions, projectsOf(status({ spaces: [{ ...status().spaces[0]!, spaceId: NS }] }), sessions));
  };
  const shape = (t: ReturnType<typeof tree>) => t.branches.map((b) => [b.project.root, b.sessions.length, b.more]);

  it("stands in the order of last use, with what goes on before what is done, three rows a project", () => {
    const t = tree(
      at("shop", 2 * HOUR, { sessionId: "old" }),
      at("shop", HOUR, { sessionId: "new" }),
      at("shop", 3 * HOUR, { sessionId: "works", state: "running" }),
      at("shop", 4 * HOUR, { sessionId: "older" }),
      at("notes", 0, { sessionId: "note" }),
      at("shop", 0, { sessionId: "gone", archived: true }),
    );
    expect(shape(t)).toEqual([
      ["notes", 1, 0],
      ["shop", 3, 0],
    ]);
    expect(t.branches[1]!.sessions.map((s) => s.sessionId)).toEqual(["works", "new", "old"]);
    expect(t.rest).toBe(0);
  });

  it("keeps the session done last on a busy day, and says how many more go on than it shows", () => {
    const going = (many: number) => Array.from({ length: many }, (_, i) => at("shop", i * HOUR, { sessionId: `s${i}`, state: "running" }));
    const yesterday = () => [at("shop", 9 * HOUR, { sessionId: "yesterday" }), at("shop", 10 * HOUR)];
    const t = tree(...going(5), ...yesterday());
    expect(shape(t)).toEqual([["shop", 3, 3]]);
    expect(t.branches[0]!.sessions.map((s) => s.sessionId)).toEqual(["s0", "s1", "yesterday"]);
    expect(shape(tree(...going(5)))).toEqual([["shop", 3, 2]]);
    // Never "1 more": that one has the line itself.
    expect(shape(tree(...going(4)))).toEqual([["shop", 4, 0]]);
    expect(shape(tree(...going(3), ...yesterday()))).toEqual([["shop", 4, 0]]);
    expect(shape(tree(...going(4), ...yesterday()))).toEqual([["shop", 3, 2]]);
  });

  it("always has the projects where something goes on, however long ago they were used; the others fill the room left", () => {
    const quiet = Array.from({ length: 7 }, (_, i) => at(`p${i}`, i * HOUR));
    const t = tree(...quiet, at("waits", 40 * DAY, { state: "paused", pausedReason: "laptop_away" }));
    expect(t.branches.map((b) => b.project.root)).toEqual(["p0", "p1", "p2", "p3", "waits"]);
    expect(t.branches).toHaveLength(PROJECTS_SHOWN);
    expect(t.rest).toBe(3);
  });

  it("keeps every project and row in its place while the page is looked at, however often the newest one changes", () => {
    const at = (id: string, folder: string, ago: number, patch: Partial<SessionSummary> = {}) => session({ sessionId: id, title: id, cwd: folder, lastActivityAt: NOW - ago, ...patch });
    const on = { state: "running" } as const;
    const look = (list: SessionDetail[], before?: string[]) => {
      const sessions = byId(...list);
      const tree = treeOf(sessions, projectsOf(status(), sessions, {}), before);
      return { said: tree.branches.map((b) => [b.project.root, ...b.sessions.map((s) => s.sessionId), b.more]), order: tree.order };
    };
    const first = look([at("a", "shop", 1, on), at("b", "shop", 2, on), at("c", "shop", 3, on), at("d", "shop", 4, on), at("old", "shop", 9), at("x", "notes", 5, on)]);
    expect(first.said).toEqual([["shop", "a", "b", "old", 2], ["notes", "x", 0]]);
    // The others write now: without a memory they would take the first places.
    const busy = [at("a", "shop", 40, on), at("b", "shop", 30, on), at("c", "shop", 2, on), at("d", "shop", 1, on), at("old", "shop", 90), at("x", "notes", 0, on)];
    expect(look(busy).said).toEqual([["notes", "x", 0], ["shop", "d", "c", "old", 2]]);
    expect(look(busy, first.order).said).toEqual(first.said);
    // What is new has its own place, and what is done goes to the ones that are done.
    const next = [...busy.slice(1), at("a", "shop", 0), at("new", "shop", 0, on)];
    expect(look(next, first.order).said).toEqual([["shop", "new", "b", "a", 2], ["notes", "x", 0]]);
  });

  it("gives what is new its own place: first when it is the newest, last when it is the oldest, else after the one it follows", () => {
    const list = (seen: string, now: string) => steady([...now], (c) => c, new Map([...seen].map((c, i) => [c, i]))).join("");
    expect(list("", "cab")).toBe("cab");
    expect(list("abc", "cab")).toBe("abc");
    expect(list("abc", "xcab")).toBe("xabc");
    expect(list("abc", "xycab")).toBe("xyabc");
    expect(list("abc", "cxab")).toBe("abcx");
    expect(list("abc", "axbc")).toBe("axbc");
    expect(list("abc", "cabx")).toBe("abcx");
    expect(list("abc", "xy")).toBe("xy");
    expect(list("abc", "ca")).toBe("ac");
  });

  it("has the linked folder itself only while a session is right in it", () => {
    expect(tree(at("shop", 0)).branches.map((b) => b.project.root)).toEqual(["shop"]);
    expect(tree(at("shop", HOUR), at("", 0)).branches.map((b) => b.project.root)).toEqual(["", "shop"]);
  });
});

describe("a question that buttons answer whole", () => {
  const ask = (message: string, properties: Record<string, unknown>, required: string[] = []) => quickQuestion({ message, requestedSchema: { type: "object", properties, required } as unknown as PendingElicitation["requestedSchema"] });
  const three = { type: "string", title: "Library", enum: ["a", "b", "c"], enumNames: ["Recharts", "Chart.js", "Plain SVG"] };

  it("is one choice of three at most, or yes and no", () => {
    expect(ask("Which library should draw the chart?", { choice: three }, ["choice"])).toEqual({
      field: "choice",
      notes: [],
      choices: [{ label: "Recharts", value: "a" }, { label: "Chart.js", value: "b" }, { label: "Plain SVG", value: "c" }],
    });
    // What the field says beyond the question is said too: here it is the question.
    expect(ask("Please confirm.", { ok: { type: "boolean", title: "Delete the old tables?", description: "They are empty." } })).toEqual({
      field: "ok",
      notes: ["Delete the old tables?", "They are empty."],
      choices: [{ label: "Yes", value: true }, { label: "No", value: false }],
    });
  });

  it("is not one that would leave something out: another field, a fourth choice, a secret, an address, a long text", () => {
    expect(ask("Which?", { a: three, b: { type: "string" } })).toBeNull();
    expect(ask("Which?", { a: { type: "string", enum: ["1", "2", "3", "4"] } })).toBeNull();
    expect(ask("Which?", { a: { type: "string" } })).toBeNull();
    expect(ask("Which?", { a: { type: "null" } })).toBeNull();
    expect(ask("Which?", {})).toBeNull();
    expect(ask("Which?", { token: { ...three, title: "API key" } })).toBeNull();
    // The session marks the host of an address; a card would not.
    for (let i = 0; i < 2; i++) expect(ask("May I open https://example.com/a ?", { a: three })).toBeNull();
    expect(ask("Why? ".repeat(100), { a: three })).toBeNull();
    expect(ask("Which?", { a: { type: "string", enum: ["x".repeat(61)] } })).toBeNull();
  });

  describe("on a card with a way to the whole form", () => {
    /** Claude's own question, as its adapter sends it. */
    const claudes = (message: string, header: string, options: Array<Record<string, unknown>>, more: Record<string, unknown> = {}) => ({
      message,
      requestedSchema: {
        type: "object",
        properties: {
          question_0: { type: "string", title: header, oneOf: options },
          question_0_custom: { type: "string", title: "Other", description: "Type your own answer, or add a note to the option you chose above (optional)." },
          ...more,
        },
      } as unknown as PendingElicitation["requestedSchema"],
    });
    const choice = (label: string, description?: string) => ({ const: label, title: label, ...(description ? { description } : {}) });
    const four = [choice("By week", "Twelve bars"), choice("By month"), choice("By product"), choice("By country")];

    it("is Claude's own question, with what each choice means and the field for one's own words", () => {
      expect(quickQuestion(claudes("How should the sales be grouped?", "Grouping", four), { linked: true })).toEqual({
        field: "question_0",
        notes: [],
        choices: [{ label: "By week", value: "By week", note: "Twelve bars" }, { label: "By month", value: "By month" }, { label: "By product", value: "By product" }, { label: "By country", value: "By country" }],
        own: true,
      });
      // A card without the link would hide the second field.
      expect(quickQuestion(claudes("How should the sales be grouped?", "Grouping", four.slice(0, 2)))).toBeNull();
    });

    it("says what a form with several questions asks, before the session opens", () => {
      const two = claudes("Please answer the following questions.", "Library", four, { question_1: { type: "string", title: "Axis", description: "Should it start at zero?", oneOf: four }, question_1_custom: { type: "string", title: "Other" } });
      (two.requestedSchema as { properties: Record<string, { description?: string }> }).properties.question_0!.description = "Which library should draw the chart?";
      expect(quickQuestion(two, { linked: true })).toBeNull();
      expect(questionsOf(two)).toEqual(["Which library should draw the chart?", "Should it start at zero?"]);
      // What the message says already is not said again.
      expect(questionsOf({ message: "Your name, please", requestedSchema: { type: "object", properties: { a: { type: "string", title: "Name" }, b: { type: "string", title: "City" } } } as unknown as PendingElicitation["requestedSchema"] })).toEqual(["City"]);
    });

    it("is none with a second question, a field that must be filled, a choice with a picture, or five choices", () => {
      const linked = (q: ReturnType<typeof claudes>) => quickQuestion(q, { linked: true });
      expect(linked(claudes("Two things.", "One", four, { question_1: { type: "string", title: "Two", oneOf: four } }))).toBeNull();
      const must = claudes("Which?", "One", four);
      (must.requestedSchema as { required?: string[] }).required = ["question_0_custom"];
      expect(linked(must)).toBeNull();
      expect(linked({ message: "Which?", requestedSchema: { type: "object", properties: { a: { type: "string", oneOf: four }, name: { type: "string" } } } as unknown as PendingElicitation["requestedSchema"] })).toBeNull();
      expect(linked(claudes("Which?", "One", [choice("A"), { ...choice("B"), _meta: { "_claude/askUserQuestionOption": { preview: "+---+" } } }]))).toBeNull();
      expect(linked(claudes("Which?", "One", [...four, choice("By hour")]))).toBeNull();
      expect(linked(claudes("Which key?", "API key", four))).toBeNull();
    });
  });

  it("has the answer that allows once as the one to press, the no beside it, and what allows more after them", () => {
    const option = (optionId: string, kind: string) => ({ optionId, name: optionId, kind }) as PendingPermission["options"][number];
    const [once, always, no, never] = [option("once", "allow_once"), option("always", "allow_always"), option("no", "reject_once"), option("never", "reject_always")];
    expect(mainAnswer([always, once, no])?.optionId).toBe("once");
    expect(mainAnswer([no, always])?.optionId).toBe("always");
    expect(mainAnswer([no])).toBeUndefined();
    const order = (...list: PendingPermission["options"]) => answersOf(list).map((o) => o.optionId);
    expect(order(once, always, no)).toEqual(["once", "no", "always"]);
    expect(order(always, once, no, never)).toEqual(["once", "no", "never", "always"]);
    // An agent that puts its no first means it: nothing changes its order.
    expect(order(no, once, always)).toEqual(["no", "once", "always"]);
    expect(order(no, never)).toEqual(["no", "never"]);
    expect(order(option("other", "a_new_kind"), once)).toEqual(["once", "other"]);
  });

  it("shows the agent's own title of a call where the box under it does not say the same", () => {
    expect(ownTitle({ title: "npm run bench", rawInput: { command: "npm run bench" } })).toBeNull();
    expect(ownTitle({ title: "Run the migration", rawInput: { command: "make migrate" } })).toBe("Run the migration");
    expect(ownTitle({ title: "a.ts", rawInput: { file_path: "a.ts" } })).toBeNull();
    expect(ownTitle({ title: "", rawInput: {} })).toBeNull();
    // Claude's own names of its tools, over what they are about.
    expect(ownTitle({ title: "for f in *", rawInput: { command: "for f in *\ndo rm $f\ndone" } })).toBeNull();
    expect(ownTitle({ title: "Edit src/a.ts", rawInput: { file_path: "/data/dev/src/a.ts", old_string: "a", new_string: "b" } })).toBeNull();
    expect(ownTitle({ title: "Edit ../a.ts", rawInput: { file_path: "/etc/a.ts", old_string: "a", new_string: "b" } })).toBe("Edit ../a.ts");
    expect(ownTitle({ title: "Delete a.ts", rawInput: { file_path: "a.ts" } })).toBe("Delete a.ts");
    expect(ownTitle({ title: "Fetch https://a.example/x", kind: "fetch", rawInput: { url: "https://a.example/x", prompt: "?" } })).toBeNull();
    expect(ownTitle({ title: 'Search "charts"', kind: "fetch", rawInput: { query: "charts" } })).toBeNull();
    expect(ownTitle({ title: "Approve Plan", kind: "switch_mode", rawInput: { plan: "1. Go" } })).toBeNull();
    expect(ownTitle({ title: "mcp__github__create_issue", rawInput: { title: "Slow" } })).toBe("github: create_issue");
  });
});

const of = (key: string): Need => ({ key, at: 0, kind: "warning" }) as unknown as Need;

describe("which card is open", () => {
  const from = (keys: string[], open: string | null): Shown => ({ list: keys.map(of), open });
  const look = (s: Shown) => [s.list.map((n) => n.key).join(""), s.open];
  const needs = (keys: string) => [...keys].map(of);

  it("is the first, or the one that was tapped, in its place", () => {
    expect(look(arrange(needs("abc"), from([], null), null))).toEqual(["abc", "a"]);
    expect(look(arrange(needs("abc"), from(["a", "b", "c"], "a"), "b"))).toEqual(["abc", "b"]);
    expect(look(arrange([], from(["a"], "a"), null))).toEqual(["", null]);
  });

  it("is the next one when it has gone, and the one before it when it was the last", () => {
    expect(look(arrange(needs("bc"), from(["a", "b", "c"], "a"), null))).toEqual(["bc", "b"]);
    expect(look(arrange(needs("ac"), from(["a", "b", "c"], "b"), "b"))).toEqual(["ac", "c"]);
    expect(look(arrange(needs("ab"), from(["a", "b", "c"], "c"), "c"))).toEqual(["ab", "b"]);
  });

  it("stays where it is when something comes in that would stand over it", () => {
    expect(look(arrange(needs("xabc"), from(["a", "b", "c"], "a"), null))).toEqual(["axbc", "a"]);
    expect(look(arrange(needs("xabc"), from(["a", "b", "c"], "b"), null))).toEqual(["abxc", "b"]);
  });

  it("is the one again whose answer did not get through, in the place it had", () => {
    // Answered in the second place: the one after it has opened there, until the hub has said no.
    expect(look(arrange(needs("ac"), from(["a", "b", "c"], "b"), null))).toEqual(["ac", "c"]);
    expect(look(arrange(needs("abc"), from(["a", "c"], "c"), "b", 1))).toEqual(["abc", "b"]);
    expect(look(arrange(needs("abc"), from(["b", "c"], "b"), "a", 0))).toEqual(["abc", "a"]);
  });
});

describe("the panel that asks", () => {
  const options = [
    { optionId: "yes", name: "Allow", kind: "allow_once" },
    { optionId: "always", name: "Always allow", kind: "allow_always" },
    { optionId: "no", name: "Reject", kind: "reject_once" },
  ] as PendingPermission["options"];
  const permission = (patch: Partial<PendingPermission> = {}): PendingPermission => ({
    requestId: "per_1",
    toolCall: { toolCallId: "t", title: "npm run bench", kind: "execute", rawInput: { command: "npm run bench", description: "Measure it" } },
    options,
    requestedAt: 1,
    seq: 1,
    ...patch,
  });
  const waits = (patch: Partial<SessionDetail> = {}) => session({ sessionId: "s1", title: "Speed up the search", state: "awaiting_permission", pendingInputs: 1, where: "cloud", runnerDeviceId: SERVER, lastHolderDeviceId: SERVER, ...patch });
  const asks = (s: SessionDetail, request = permission()): Need => ({ key: `session:${s.sessionId}`, at: 1, kind: "permission", session: s, request, more: 0 });

  /** The page with these sessions, and every request it makes. */
  function hub(sessions: SessionDetail[], answer: (path: string, body: unknown) => Response = () => json(200, { resolved: true })) {
    const calls: Array<[string, unknown]> = [];
    app.set({ status: status(), sessions: byId(...sessions), sessionsLoaded: true, auth: "signed_in" });
    openRequests.set({ byId: Object.fromEntries(sessions.map((s) => [s.sessionId, s])), without: {} });
    setFetch(async (input, init) => {
      const path = new URL(input, location.href).pathname;
      const body = typeof init.body === "string" ? (JSON.parse(init.body) as unknown) : null;
      calls.push([path, body]);
      return answer(path, body);
    });
    return calls;
  }
  const panel = (needs: Need[], count = needs.length, max?: number) => show(<NeedsPanel needs={needs} count={count} max={max} machines={machinesOf(app.get().status, app.get().sessions)} now={NOW} />);
  const button = (name: string) => [...root!.querySelectorAll("button")].find((b) => b.textContent === name);
  const card = () => root!.querySelector('[data-slot="need-open"]')!;
  const answers = () => [...card().querySelectorAll('[data-slot="answers"] button')].map((b) => b.textContent);

  it("says who asks and where, shows the command and every other field, and has the agent's own answers", () => {
    const s = waits();
    hub([s]);
    panel([asks(s)]);
    expect(card().querySelector("h3")!.textContent).toBe("May I run this command on build-box?");
    expect(card().textContent).toContain("Claude asks in Speed up the search");
    expect(card().querySelector('a[href="#/s/s1"]')!.textContent).toBe("Speed up the search");
    expect(card().querySelector('[data-slot="request-box"]')!.textContent).toBe("npm run bench");
    expect(card().querySelector('[data-slot="request-rest"]')!.textContent).toBe("descriptionMeasure it");
    expect([...card().querySelectorAll('[data-slot="answers"] button')].map((b) => b.textContent)).toEqual(["Allow", "Reject", "Always allow"]);
    expect(card().textContent).not.toContain("Allowing asks for");
  });

  it("takes an answered request off at once, and puts it back with one line when the hub refuses", async () => {
    const s = waits();
    let let_go!: (r: Response) => void;
    const calls = hub([s]);
    setFetch(async (input) => {
      calls.push([new URL(input, location.href).pathname, null]);
      return new Promise<Response>((resolve) => (let_go = resolve));
    });
    panel([asks(s)]);
    button("Allow")!.click();
    await settle();
    expect(calls.map(([path]) => path)).toEqual(["/v1/sessions/s1/permissions/per_1"]);
    expect(app.get().sessions.s1).toMatchObject({ pendingInputs: 0, state: "running" });
    let_go(apiError(400, "invalid_request"));
    await settle();
    expect(app.get().sessions.s1).toMatchObject({ pendingInputs: 1, state: "awaiting_permission" });
    expect(app.get().toasts.map((t) => [t.kind, t.text.split(".")[0]])).toEqual([["error", "Not answered"]]);
  });

  it("asks for the unlock before it allows something on a computer, and says so; a no needs none", async () => {
    const s = waits({ where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP });
    const calls = hub([s]);
    panel([asks(s)]);
    expect(card().querySelector("h3")!.textContent).toMatch(/^May I run this command on /);
    expect(card().textContent).toContain("Allowing asks for ");
    button("Allow")!.click();
    await settle();
    // Without a passkey at hand in this test, the sheet with its own button is the way. The button's own request, for the
    // options of the prompt, comes when its code is there: before the answer or after it.
    const answered = () => calls.filter(([path]) => path.includes("/permissions/"));
    await vi.waitFor(() => expect(stepUpState.get().request?.reason).toBe("Allow this action on your computer"));
    expect(answered()).toEqual([]);
    expect(app.get().sessions.s1!.pendingInputs, "it waits for the hub").toBe(1);
    app.set({ stepUpAt: serverClock.now() });
    completeStepUp(true);
    await vi.waitFor(() => expect(answered()).toEqual([["/v1/sessions/s1/permissions/per_1", { outcome: { outcome: "selected", optionId: "yes" } }]]));
    await vi.waitFor(() => expect(app.get().sessions.s1!.pendingInputs).toBe(0));

    const other = waits({ sessionId: "s2", where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP });
    app.set({ stepUpAt: null });
    hub([other]);
    panel([asks(other, permission({ requestId: "per_2" }))]);
    button("Reject")!.click();
    await settle();
    expect(stepUpState.get().request).toBeNull();
    expect(app.get().sessions.s2!.pendingInputs).toBe(0);
  });

  it("a card that is open hears of the owner's yes, and of its end: with it an answer asks for no unlock (D-378)", () => {
    const s = waits({ where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP });
    hub([s]);
    app.set({ status: status() });
    panel([asks(s)]);
    const says = () => card().textContent!.includes("Allowing asks for ");
    expect(says()).toBe(true);
    flushSync(() => app.set({ status: status({ ownerYes: (statusYes as unknown as DeploymentStatus).ownerYes }) }));
    expect(says()).toBe(false);
    flushSync(() => app.set({ status: status() }));
    expect(says()).toBe(true);
  });

  it("offers nothing that allows while a part of the request is folded away", () => {
    const s = waits();
    hub([s]);
    panel([asks(s, permission({ toolCall: { toolCallId: "t", title: "Clean up", kind: "execute", rawInput: { command: Array.from({ length: 31 }, (_, i) => `rm part-${i}`).join("\n") } } }))]);
    expect([...card().querySelectorAll('[data-slot="answers"] button')].map((b) => b.textContent)).toEqual(["Show all 31 lines", "Reject"]);
    button("Show all 31 lines")!.click();
    return settle().then(() => {
      expect(card().querySelector('[data-slot="request-box"]')!.textContent).toContain("rm part-30");
      expect([...card().querySelectorAll('[data-slot="answers"] button')].map((b) => b.textContent)).toEqual(["Allow", "Reject", "Always allow"]);
    });
  });

  it("folds the next long request of a session again, though the one before it was opened", async () => {
    const s = waits();
    hub([s]);
    const long = (requestId: string) => permission({ requestId, toolCall: { toolCallId: "t", title: "Clean up", kind: "execute", rawInput: { command: Array.from({ length: 31 }, (_, i) => `${requestId} ${i}`).join("\n") } } });
    panel([asks(s, long("per_1"))]);
    button("Show all 31 lines")!.click();
    await settle();
    expect(button("Allow")).toBeDefined();
    panel([asks(s, long("per_2"))]);
    await settle();
    expect([...card().querySelectorAll('[data-slot="answers"] button')].map((b) => b.textContent)).toEqual(["Show all 31 lines", "Reject"]);
  });

  it("answers a question with its choices as buttons, and leaves any other form to the session", async () => {
    const s = waits();
    const question: PendingElicitation = {
      requestId: "elc_1",
      message: "Blue or orange?",
      requestedSchema: { type: "object", properties: { color: { type: "string", enum: ["blue", "orange"], enumNames: ["Blue", "Orange"] } }, required: ["color"] } as unknown as PendingElicitation["requestedSchema"],
      toolCallId: null,
      requestedAt: 1,
      seq: 1,
    };
    const calls = hub([s]);
    panel([{ key: "session:s1", at: 1, kind: "question", session: s, request: question, more: 2 }]);
    expect(card().querySelector("h3")!.textContent).toBe("Blue or orange?");
    expect(card().textContent).toContain("2 more after it");
    button("Orange")!.click();
    await settle();
    expect(calls).toEqual([["/v1/sessions/s1/elicitations/elc_1", { response: { action: "accept", content: { color: "orange" } } }]]);
    panel([{ key: "session:s1", at: 1, kind: "question", session: s, request: { ...question, requestId: "elc_2", requestedSchema: { type: "object", properties: { name: { type: "string" } } } as unknown as PendingElicitation["requestedSchema"] }, more: 0 }]);
    expect(card().querySelectorAll("button")).toHaveLength(0);
    expect(card().querySelector('[data-slot="answers"] a')!.getAttribute("href")).toBe("#/s/s1");
  });

  it("answers a question of Claude's with one tap, says what each choice means, and leads to the session for other words", async () => {
    const s = waits();
    const question = {
      requestId: "elc_3",
      message: "Which library should draw the chart?",
      requestedSchema: {
        type: "object",
        properties: {
          question_0: { type: "string", title: "Library", oneOf: [{ const: "Recharts", title: "Recharts", description: "Made for React" }, { const: "Plain SVG", title: "Plain SVG", description: "Nothing to install" }] },
          question_0_custom: { type: "string", title: "Other", description: "Type your own answer." },
        },
      },
      toolCallId: "t",
      requestedAt: 1,
      seq: 1,
    } as unknown as PendingElicitation;
    const calls = hub([s]);
    panel([{ key: "session:s1", at: 1, kind: "question", session: s, request: question, more: 0 }]);
    expect([...card().querySelectorAll("button")].map((b) => b.textContent)).toEqual(["RechartsMade for React", "Plain SVGNothing to install"]);
    expect([...card().querySelectorAll('a[href="#/s/s1"]')].map((a) => a.textContent)).toEqual(["Speed up the search", "Answer in your own words"]);
    button("Plain SVGNothing to install")!.click();
    await settle();
    expect(calls).toEqual([["/v1/sessions/s1/elicitations/elc_3", { response: { action: "accept", content: { question_0: "Plain SVG" } } }]]);
  });

  it("asks for a plan and a change in words of their own, and marks the answer that allows this once", () => {
    const s = waits();
    hub([s]);
    const look = () => [card().querySelector("h3")!.textContent, ...[...card().querySelectorAll('[data-slot="answers"] button')].map((b) => `${b.textContent}${b.className.includes("bg-primary") ? " *" : ""}`)];
    const plan = [
      { optionId: "exit-plan-accept-edits", name: "Yes, auto-accept edits", kind: "allow_always" },
      { optionId: "exit-plan-default", name: "Yes, manually approve edits", kind: "allow_once" },
      { optionId: "reject", name: "No, keep planning", kind: "reject_once" },
    ] as PendingPermission["options"];
    panel([asks(s, permission({ toolCall: { toolCallId: "t", title: "Approve Plan", kind: "switch_mode", rawInput: { plan: "1. Measure it." } }, options: plan }))]);
    expect(look()).toEqual(["May I start with this plan on build-box?", "Yes, manually approve edits *", "No, keep planning", "Yes, auto-accept edits"]);
    panel([asks(s, permission({ requestId: "per_3", toolCall: { toolCallId: "t", title: "Write a.ts", kind: "edit", rawInput: { file_path: "a.ts", content: "x" } } }))]);
    expect(look()).toEqual(["May I write this file on build-box?", "Allow *", "Reject", "Always allow"]);
  });

  it("says that a computer is asleep, and what helps: the machine that can go on, or waking it", () => {
    const s = waits({ state: "paused", pausedReason: "laptop_away", pendingInputs: 0, where: "laptop", runnerDeviceId: null, lastHolderDeviceId: LAPTOP });
    hub([s]);
    const laptop = machinesOf(app.get().status)[0]!;
    const server = machinesOf(app.get().status)[1]!;
    const asleep = (to: Machine | null, more: number): Need => ({ key: to ? "session:s1" : `away:${LAPTOP}`, at: 1, kind: "asleep", session: to ? ({ ...s, continueOn: SERVER } as SessionDetail) : s, waitsFor: laptop, to, more });
    const look = () => [card().querySelector("h3")!.textContent, ...[...card().querySelectorAll('[data-slot="answers"] :is(a, button)')].map((x) => `${x.textContent} ${x.getAttribute("href") ?? ""}`)];
    panel([asleep(server, 0)]);
    expect(look()).toEqual(["Your laptop is asleep. This session waits.", "Continue on build-box "]);
    panel([asleep(null, 0)]);
    expect(look()).toEqual(["Your laptop is asleep. This session waits.", "Open the session #/s/s1"]);
    expect(card().textContent).toContain("Open your laptop, and it goes on.");
    panel([asleep(null, 2)]);
    expect(look()).toEqual(["Your laptop is asleep. 3 sessions wait.", `Show the sessions #/machines/${LAPTOP}`]);
    expect(card().textContent).toContain("Speed up the search and 2 more");
  });

  it("shows one card and a line for each other one; a tap opens another, and what is not shown is one line", async () => {
    const [a, b, c, d] = ["a", "b", "c", "d"].map((id) => waits({ sessionId: id, title: `Session ${id}` }));
    hub([a!, b!, c!, d!]);
    const needs = [a!, b!, c!, d!].map((s) => asks(s, permission({ requestId: `per_${s.sessionId}` })));
    panel(needs, 6, 3);
    const parts = () => [...root!.querySelectorAll('[data-slot="need-card"]')].map((el) => (el.querySelector('[data-slot="need-open"]') ? "open" : el.textContent));
    expect(parts()).toEqual(["open", "Claude asks to run a commandSession b", "Claude asks to run a commandSession c"]);
    const more = root!.querySelector<HTMLAnchorElement>('a[href="#/needs"]')!;
    expect([more.textContent, more.getAttribute("aria-label")]).toEqual(["3 more", "3 more: see all"]);
    root!.querySelectorAll<HTMLButtonElement>('[data-slot="need-card"] > button')[1]!.click();
    await settle();
    expect(parts()).toEqual(["Claude asks to run a commandSession a", "Claude asks to run a commandSession b", "open"]);
    expect(card().querySelector("h3")!.id).toBe(root!.querySelectorAll('[data-slot="need-card"]')[2]!.getAttribute("aria-labelledby"));
  });

  it("gives the focus to the next card when the one that had it is answered", async () => {
    const [a, b] = ["a", "b"].map((id) => waits({ sessionId: id, title: `Session ${id}` }));
    hub([a!, b!]);
    const needs = [a!, b!].map((s) => asks(s, permission({ requestId: `per_${s.sessionId}` })));
    panel(needs);
    button("Allow")!.focus();
    panel(needs.slice(1));
    await settle();
    expect(document.activeElement).toBe(card().querySelector("h3"));
  });

  it("puts the files of a held delete back at once, and deletes them everywhere only after a question", async () => {
    const guard = { ...(guardExample as unknown as GuardConfirmation), state: "pending" as const };
    const calls = hub([], () => json(200, guard));
    app.set({ status: status({ guards: [guard] }) });
    panel([{ key: "guard", at: 1, kind: "held_delete", guard }]);
    expect(card().querySelector("h3")!.textContent).toBe("412 files were deleted on Studio MacBook.");
    expect(card().textContent).toContain("412 of 1,200 files");
    expect(answers()).toEqual(["Restore the files", "Delete everywhere"]);
    const dialogs = document.body.appendChild(document.createElement("div"));
    render(<DialogHost />, dialogs);
    button("Delete everywhere")!.click();
    await settle();
    const question = document.querySelector('[role="alertdialog"]')!;
    expect(question.textContent).toMatch(/^Delete them everywhere\?412 of 1,200 files are deleted or changed on every machine\./);
    [...question.querySelectorAll("button")].find((b) => b.textContent === "Cancel")!.click();
    await settle();
    render(null, dialogs);
    dialogs.remove();
    expect(calls).toEqual([]);
    button("Restore the files")!.click();
    expect(app.get().status!.guards).toEqual([]);
    await settle();
    expect(calls[0]).toEqual([`/v1/guards/${guard.confirmationId}/reject`, {}]);
  });

  it("says of a held change what it did, and has two equal answers where nothing was deleted", async () => {
    const held = (patch: Partial<GuardConfirmation>) => ({ ...(guardExample as unknown as GuardConfirmation), state: "pending" as const, deleteCount: 0, ...patch });
    const put = (guard: GuardConfirmation) => {
      app.set({ status: status({ guards: [guard] }) });
      panel([{ key: `guard:${guard.reason}`, at: 1, kind: "held_delete", guard }]);
      return card().querySelector("h3")!.textContent;
    };
    const calls = hub([], () => apiError(503, "unavailable"));
    expect(put(held({ reason: "mass_change", changeCount: 640 }))).toBe("640 files changed at once on Studio MacBook.");
    expect(answers()).toEqual(["Keep the changes", "Put the files back"]);
    expect(card().textContent).not.toMatch(/delete/i);
    // The files of an agent have its name.
    for (const [namespace, whose] of [["agt_claude", "Claude's files"], ["agt_goose", "Goose's files"]] as const) {
      put(held({ namespace }));
      expect(card().textContent).toContain(whose);
    }
    expect(put(held({ reason: "recent_other_writer", changeCount: 3 }))).toBe("Files that another machine had just changed were written over on Studio MacBook.");
    expect(put(held({ reason: "a_new_one" as never }))).toBe("A large change on Studio MacBook waits for you.");
    // Not taken: the question is back, with one line.
    button("Put the files back")!.click();
    expect(app.get().status!.guards).toEqual([]);
    await settle();
    expect(calls[0]![0]).toMatch(/\/reject$/);
    expect(app.get().status!.guards).toHaveLength(1);
    expect(app.get().toasts.map((t) => t.text.split(".")[0])).toEqual(["Not put back"]);
  });

  it("names the machine of each version of a file, and says when only one is left", async () => {
    const copy = { path: "docs/plan (conflict).md", version: 44, conflictOf: { path: "docs/plan.md", deviceName: "Mac mini", at: NOW - HOUR }, committedAt: NOW - HOUR } as unknown as Entry;
    const need = (n: number): Need => ({ key: `copy:${n}`, at: NOW - HOUR, kind: "two_versions", ns: NS, copy });
    const put = async (n: number, file: Entry | null) => {
      hub([]);
      twoVersions.set({ byNs: { [NS]: [copy] }, files: { [`${NS}:docs/plan.md`]: file } });
      panel([need(n)]);
      await settle();
      return [card().querySelector("h3")!.textContent, ...answers()];
    };
    expect(await put(1, { path: "docs/plan.md", version: 41, deviceName: "build-box", committedAt: NOW } as unknown as Entry)).toEqual(["Two machines changed plan.md at once", "Keep build-box’s", "Keep Mac mini’s"]);
    // The same machine wrote both: the time tells them apart.
    expect((await put(2, { path: "docs/plan.md", version: 41, deviceName: "Mac mini", committedAt: NOW } as unknown as Entry)).slice(1)).toEqual([expect.stringMatching(/^Keep the one from Dec 21, 2026/), expect.stringMatching(/^Keep the one from Dec 21, 2026/)]);
    // No answer that would delete the last one.
    expect(await put(3, null)).toEqual(["plan.md is gone, and this version of it is left", "Make it plan.md again"]);
  });

  it("opens a card again in its place when its answer did not get through", async () => {
    const [a, b, c] = ["a", "b", "c"].map((id, i) => ({ ...waits({ sessionId: id, title: `Session ${id}`, lastActivityAt: i }), permissions: [permission({ requestId: `per_${id}`, requestedAt: i })] }));
    let refuse!: (r: Response) => void;
    hub([a!, b!, c!]);
    setFetch(() => new Promise<Response>((r) => (refuse = r)));
    const Live = () => {
      const { needs } = useNeeds();
      return <NeedsPanel needs={needs} count={needs.length} machines={machinesOf(app.get().status)} now={NOW} />;
    };
    show(<Live />);
    /** The sessions the cards are about, with a star at the open one. */
    const cards = () => [...root!.querySelectorAll('[data-slot="need-card"]')].map((el) => `${el.querySelector('[data-slot="need-open"]') ? "*" : ""}${el.textContent!.match(/Session (\w)/)?.[1]}`);
    expect(cards()).toEqual(["*a", "b", "c"]);
    root!.querySelectorAll<HTMLElement>('[data-slot="need-card"] > button')[0]!.click();
    await settle();
    expect(cards()).toEqual(["a", "*b", "c"]);
    button("Allow")!.click();
    await settle();
    expect(cards()).toEqual(["a", "*c"]);
    refuse(apiError(503, "unavailable"));
    await settle();
    expect(cards()).toEqual(["a", "*b", "c"]);
  });

  it("asks for a folder's trust with the whole list of what it can run", () => {
    const trust: TrustCard = { spaceId: NS, cwd: "docs", listedAt: 7, groups: [{ group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] }], changes: [] };
    hub([]);
    panel([{ key: "request:r", at: 1, kind: "trust", session: null, request: { requestId: "r" } as never, trust }]);
    expect(card().querySelector("h3")!.textContent).toBe("Trust docs for Claude?");
    expect(card().textContent).toContain("It can run commands: 2 hooks (PreToolUse, PostToolUse).");
    expect([...card().querySelectorAll("button")].map((b) => b.textContent)).toEqual([expect.stringMatching(/^Trust with /), "Open the question"]);
  });

  it("asks about the agent that would start there: that of a new session, and the one that a session changes to", () => {
    const trust: TrustCard = { spaceId: NS, cwd: "docs", listedAt: 7, groups: [{ group: "approvals", count: 1, names: ["Goose: goose acp"] }], changes: [] };
    const changes = waits({ permissions: [], pendingInputs: 0, state: "paused", pausedReason: "trust_needed", agentChange: { agent: "goose", state: "waiting", at: 1 } });
    hub([changes]);
    const start: Need = { key: "request:r", at: 1, kind: "trust", session: null, request: { requestId: "r", agent: "goose" } as never, trust };
    const change: Need = { key: "session:s", at: 2, kind: "trust", session: changes, request: null, trust };
    for (const needs of [[start, change], [change, start]]) {
      panel(needs);
      expect(card().querySelector("h3")!.textContent).toBe("Trust docs for Goose?");
      expect(card().textContent).toContain("Goose can read and change this project.");
      expect(root!.textContent!.match(/Trust docs for \w+\?/g), "the open card, and the line of the other").toEqual(["Trust docs for Goose?", "Trust docs for Goose?"]);
    }
  });

  it("says why a new session did not start, until its owner has closed it or starts the next one", async () => {
    const failed = { requestId: "req_9", state: "failed", updatedAt: 1, error: { code: "create_failed", message: "npm is missing", retryable: false, details: {} } } as unknown as SessionRequest;
    let answer = () => apiError(503, "unavailable");
    const calls = hub([], () => answer());
    const need: Need = { key: "request:req_9", at: 1, kind: "not_started", request: failed };
    app.set({ requests: [failed] });
    panel([need]);
    expect(card().querySelector("h3")!.textContent).toBe("A new session did not start.");
    expect(card().querySelector("h3")!.nextElementSibling!.textContent).toBe("npm is missing");
    expect([...card().querySelectorAll('[data-slot="answers"] button')].map((b) => b.textContent)).toEqual(["New session", "Close"]);
    // Gone at once, and back with one line when the hub does not take it: to close again.
    button("Close")!.click();
    expect(app.get().requests).toEqual([]);
    await settle();
    expect(calls).toEqual([["/v1/session-requests/req_9", null]]);
    expect(app.get().requests).toEqual([failed]);
    expect(app.get().toasts.map((t) => [t.kind, t.text.split(".")[0]])).toEqual([["error", "Not closed"]]);
    answer = () => json(200, { ...failed, state: "cancelled" });
    button("New session")!.click();
    await settle();
    expect([app.get().requests, app.get().newSession]).toEqual([[], { spaceId: null, cwd: null }]);
    app.set({ newSession: null });
  });

  it("names the folder of a new session that waits or did not start: more than one may", () => {
    app.set({ status: status() });
    const place = { requestId: "req_9", updatedAt: 1, spaceId: NS, cwd: "docs" };
    panel([{ key: "request:req_9", at: 1, kind: "not_started", request: { ...place, state: "failed", error: null } as unknown as SessionRequest }]);
    expect(card().querySelector("h3")!.textContent).toBe("A new session in docs did not start.");
    const signIn = { ...place, state: "pending", pausedReason: "agent_auth_missing", error: null } as unknown as SessionRequest;
    panel([{ key: "request:req_9", at: 1, kind: "start_waits", request: signIn, on: null }]);
    expect(card().querySelector("p")!.textContent).toBe("A new session in docs waits for you");
  });

  it("says what a new session waits for, and what helps; it can be taken back", async () => {
    const waits = (pausedReason: string) => ({ requestId: "req_9", state: "pending", pausedReason, updatedAt: 1, error: null }) as unknown as SessionRequest;
    const calls = hub([], () => json(200, { ...waits("agent_auth_missing"), state: "cancelled" }));
    const need = (request: SessionRequest, on: Machine | null = null): Need => ({ key: "request:req_9", at: 1, kind: "start_waits", request, on });
    const answers = () => [...card().querySelectorAll('[data-slot="answers"] :is(a, button)')].map((b) => b.textContent);
    panel([need(waits("budget_exceeded"))]);
    expect(card().textContent).toContain("Today's limit on servers is used up.It starts again at midnight UTC.");
    expect(answers()).toEqual(["Change the limit", "Do not start it"]);
    // To retry is for a session: a start has no such button, and its card does not say so.
    panel([need(waits("machine_start_failed"))]);
    expect(card().querySelector("h3")!.textContent).toBe("The server did not start.");
    expect(card().textContent).not.toContain("Retry");
    const signIn = waits("agent_auth_missing");
    app.set({ requests: [signIn] });
    panel([need(signIn)]);
    expect(card().querySelector("p")!.textContent).toBe("A new session waits for you");
    expect(card().querySelector("h3")!.textContent).toBe("Claude is not signed in on the server.");
    expect(card().querySelector("code")!.textContent).toBe("lunafold agent login claude --on user@server");
    expect(answers()).toEqual(["Do not start it"]);
    const goose = { ...signIn, agent: "goose" };
    panel([need(goose), { ...need({ ...goose, requestId: "req_8" }), key: "request:req_8" }]);
    expect(root!.textContent!.match(/[A-Z]\w+ is not signed in on the server/g), "the open card, and the line of the other").toEqual(["Goose is not signed in on the server", "Goose is not signed in on the server"]);
    expect(card().textContent).toContain("Sign in to Goose there.");
    panel([need(signIn)]);
    button("Do not start it")!.click();
    expect(app.get().requests).toEqual([]);
    await settle();
    expect(calls).toEqual([["/v1/session-requests/req_9", null]]);
    // One that only waits for its machine calls for nobody: the card says which one that is.
    const asleep = machinesOf(status({ devices: [device({ presence: "sleeping" }), serverDevice()] }))[0]!;
    panel([need(waits("laptop_away"), asleep)]);
    expect(card().querySelector("p")!.textContent).toBe("A new session");
    expect(card().querySelector("h3")!.textContent).toBe("Studio MacBook is asleep. This session waits.");
    expect(answers()).toEqual(["Do not start it"]);
  });

  it("takes no answer in the moment a card has come: a second tap was meant for the one before", async () => {
    const s = waits();
    hub([s]);
    panel([asks(s)]);
    const answers = () => card().querySelector('[data-slot="answers"]')!.className.includes("pointer-events-none");
    const taken = () => vi.waitFor(() => expect(answers()).toBe(false), { timeout: 3000 });
    expect(answers()).toBe(true);
    await taken();
    panel([asks(s, permission({ requestId: "per_9" }))]);
    expect(answers()).toBe(true);
    await taken();
    // The same for the answers that come where "Show all" was: they stand under the finger that asked for the words.
    panel([asks(s, permission({ requestId: "per_10", toolCall: { toolCallId: "t", title: "Clean up", kind: "execute", rawInput: { command: Array.from({ length: 9 }, (_, i) => `rm part-${i}`).join("\n") } } }))]);
    await taken();
    button("Show all 9 lines")!.click();
    await settle();
    expect([button("Allow") !== undefined, answers()]).toEqual([true, true]);
    await taken();
  });
});

describe("the screen", () => {
  // What the card needs before it is there: something rang on a phone that does not ring yet.
  const phone = Object.getOwnPropertyDescriptor(navigator, "userAgent");
  beforeAll(() => {
    Object.defineProperty(navigator, "userAgent", { configurable: true, value: "Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/160.0.0.0 Mobile Safari/537.36" });
    push.set({ here: "off", status: { publicKey: "", waits: true, finished: true, addresses: [], removed: [], open: [], last: { at: NOW, path: "/#/s/s1" } } });
  });
  afterAll(() => {
    if (phone) Object.defineProperty(navigator, "userAgent", phone);
    else Reflect.deleteProperty(navigator, "userAgent");
    push.set({ here: null, status: null });
  });
  const home = (sessions: SessionDetail[] | null, needs = 0) => {
    app.set({ status: status(), sessions: byId(...(sessions ?? [])), sessionsLoaded: sessions !== null, lastNeeds: needs, auth: "signed_in" });
    show(<HomeScreen />);
    return parts();
  };
  const parts = () => [...root!.querySelectorAll('[data-slot="home-needs"], [data-slot="phone-card"], [data-slot="home-recent"], [data-slot="home-machines"], [data-slot="home-first"], [data-slot="skeleton-region"]')].map((el) => el.getAttribute("data-slot"));
  const title = () => root!.querySelector("h1")!.textContent;

  it("has the projects and the machines, and one card at a time beside them: none before the first reply", async () => {
    expect(home([session({ sessionId: "s1", state: "running" })])).toEqual(["home-recent", "home-machines"]);
    home([session({ sessionId: "s1" })]);
    // The card is a download of its own.
    await settle();
    expect(parts()).toEqual(["phone-card", "home-recent", "home-machines"]);
    expect(title()).toBe("My workspace");
    // Nothing needs the owner: no panel, and no sentence about it.
    expect(root!.textContent).not.toMatch(/needs? you/i);
  });

  it("keeps the rows in their places while it is looked at, and has the newest on top at the next look", async () => {
    const works = (id: string, ago: number) => session({ sessionId: id, title: id, cwd: "shop", state: "running", lastActivityAt: NOW - ago });
    const rows = () => [...root!.querySelectorAll("[data-session]")].map((el) => el.getAttribute("data-session"));
    home([works("a", 1), works("b", 2)]);
    expect(rows()).toEqual(["a", "b"]);
    await settle();
    app.set({ sessions: byId(works("a", 1), works("b", 0)) });
    await settle();
    expect(rows()).toEqual(["a", "b"]);
    // The tab goes behind another one: nobody looks.
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    expect(rows()).toEqual(["b", "a"]);
    hidden.mockRestore();
    document.dispatchEvent(new Event("visibilitychange"));
    app.set({ sessions: byId(works("a", 0), works("b", 1)) });
    await settle();
    expect(rows()).toEqual(["b", "a"]);
  });

  it("says the one next step before the first session, over the machines that are there", () => {
    expect(home([])).toEqual(["home-first", "home-machines"]);
    expect(title()).toBe("No sessions yet.");
    expect([...root!.querySelectorAll('[data-slot="home-first"] button, [data-slot="home-first"] a')].map((b) => b.textContent)).toEqual(["New session"]);
  });

  it("says what to type on the computer while there is no server: its name, the folder's, and the command of an agent there", () => {
    const has = (agent: string, patch = {}) => ({ ...device().agents[0]!, agent, ok: false, cliVersion: null, ...patch });
    const first = (patch: Partial<Device>, folder: string | null = "dev") => {
      const devices = [device({ name: "MacBook Pro", presence: "online", lastSeenAt: NOW, ...patch })];
      const spaces = folder === null ? [] : [{ ...status().spaces[0]!, name: folder }];
      app.set({ status: status({ devices, spaces, machine: power({ provider: "none", state: "not_configured", deviceId: null }) }), sessions: {}, sessionsLoaded: true, lastNeeds: 0, auth: "signed_in" });
      show(<HomeScreen />);
      return [root!.querySelector('[data-slot="home-first"] p')!.textContent, root!.querySelector('[data-slot="home-first"] button')?.textContent ?? null, parts().includes("home-machines")];
    };
    const typing = (agent: string) => `On MacBook Pro, type ${agent} in dev and ask something. The answer shows here.`;
    expect(first({ agents: [has("codex", { ok: true })] })).toEqual([typing("codex"), "New session", true]);
    // One that is signed in comes first. One that is not asks for that by itself, once it is typed.
    expect(first({ agents: [has("claude", { cliVersion: "2.1.327" }), has("opencode", { ok: true })] })[0]).toBe(typing("opencode"));
    expect(first({ agents: [has("claude", { cliVersion: "2.1.327" }), has("codex")] })[0]).toBe(typing("claude"));
    // None is there: nothing could start.
    expect(first({ agents: [has("claude")] })).toEqual(["On MacBook Pro, install Claude first. Then start it in dev and ask something. The answer shows here.", null, true]);
    expect(first({ agents: [has("claude"), has("codex")] })[0]).toMatch(/install Claude or Codex first/);
    expect(first({ agents: [has("codex", { ok: true })] }, null)[0]).toMatch(/type codex in your projects folder and/);
    // Asleep: typing wakes it, so the step is the same.
    expect(first({ agents: [has("codex", { ok: true })], presence: "sleeping" })[0]).toBe(typing("codex"));
  });

  it("says that the computer connects before its program has said hello, never that it is offline, and after a while where to look", async () => {
    // Only the page's own waits stand still: React draws in turns of the real loop.
    const real = setTimeout;
    const turn = () => new Promise((done) => real(done, 20));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const on = (patch: Partial<Device>) => status({ devices: [device({ name: "MacBook Pro", agents: [], ...patch })], machine: power({ provider: "none", state: "not_configured", deviceId: null }) });
      app.set({ status: on({ presence: "offline", lastSeenAt: null }), sessions: {}, sessionsLoaded: true, lastNeeds: 0, auth: "signed_in" });
      show(<HomeScreen />);
      expect(parts()).toEqual(["home-first"]);
      expect(root!.textContent).toContain("MacBook Pro is connecting. That takes a few seconds.");
      expect(root!.textContent).not.toMatch(/offline/i);
      expect(root!.querySelector('[data-slot="home-first"] button')).toBeNull();
      await turn();
      vi.advanceTimersByTime(D.setupHelloWaitMs);
      await turn();
      expect(root!.querySelector('[data-slot="home-first"] p')!.textContent).toBe("MacBook Pro has not connected yet. The terminal there says what to do.");
      // It is there, and could not say which agents it has.
      app.set({ status: on({ presence: "online", lastSeenAt: NOW }) });
      await turn();
      expect(root!.querySelector('[data-slot="home-first"] p')!.textContent).toMatch(/^On MacBook Pro, start your agent in .+ and ask something\. The answer shows here\.$/);
      expect(parts()).toEqual(["home-first", "home-machines"]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("has its title and its buttons at once, and rows of the same shape while the sessions are on their way", () => {
    expect(home(null)).toEqual(["skeleton-region"]);
    expect(title()).toBe("My workspace");
    expect([...root!.querySelectorAll("a, button")].map((b) => b.getAttribute("aria-label"))).toEqual(["Settings", "New session"]);
  });

  it("keeps the place of what asks until its words are there, with how many there are", async () => {
    app.set({ stale: true });
    expect(home([session({ sessionId: "s1" })], 4)).toEqual(["home-needs", "skeleton-region", "phone-card", "home-recent", "home-machines"]);
    expect(root!.querySelector('[data-slot="home-needs"] h2')!.textContent).toBe("Needs you · 4");
    expect(root!.querySelector('[data-slot="home-needs"]')!.querySelectorAll("a, button")).toHaveLength(0);
    app.set({ stale: false });
    await settle();
  });
});

describe("what goes", () => {
  it("fades in its place as it was, takes no tap and no focus, and is gone after that", async () => {
    let focus = 0;
    const box = (on: boolean, words: string) => (
      <Leaves show={on} onFocus={() => focus++}>
        <button type="button">{words}</button>
      </Leaves>
    );
    show(box(true, "Allow"));
    root!.querySelector("button")!.focus();
    show(box(false, "Something else"));
    const part = root!.querySelector('[data-slot="leaves"]')!;
    expect([part.textContent, part.hasAttribute("inert"), part.getAttribute("aria-hidden"), focus]).toEqual(["Allow", true, "true", 1]);
    await vi.waitFor(() => expect(root!.querySelector('[data-slot="leaves"]')).toBeNull(), { timeout: 3000 });
    show(box(true, "Again"));
    expect(root!.textContent).toBe("Again");
  });
});
