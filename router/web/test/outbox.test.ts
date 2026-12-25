// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { QueuedPrompt } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, signedOut } from "../src/state/app.ts";
import { Attachments } from "../src/state/attach.ts";
import { nextName, putInto } from "../src/state/attachWork.ts";
import { buildChat, type ViewBlock } from "../src/state/chatView.ts";
import { arrange, boxOf, dropOutgoing, editOutgoing, send, setDraft, type Outgoing } from "../src/state/outbox.ts";
import { mention, promptContent, shownPrompt } from "../src/state/prompt.ts";
import { Timeline } from "../src/state/timeline.ts";
import { prepareFile } from "../src/files/upload.ts";
import { agentChunk, ev, turnStarted } from "./helpers/events.ts";
import { apiError, FakeFilesRouter, json } from "./helpers/fakeRouter.ts";
import { NS, session, status } from "./helpers/hub.ts";
import { flush } from "./helpers/timers.ts";

// What leaves the prompt box (src/state/outbox.ts): where each prompt stands until its record is there, and the photos
// and files that go with one (src/state/attach.ts, attachWork.ts).

const SID = "ses_1";
const here = session({ sessionId: SID, cwd: "shop" });
const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};
afterEach(() => {
  signedOut();
  app.set({ auth: "unknown", status: null, toasts: [] });
});

const outgoing = (patch: Partial<Outgoing>): Outgoing => ({ key: "k1", text: "Go on", attachments: new Attachments(), content: [{ type: "text", text: patch.text ?? "Go on" }], state: "sent", problem: null, promptId: "p1", at: 1, waits: false, after: null, ...patch });
const queued = (promptId: string, text: string): QueuedPrompt => ({ promptId, content: [{ type: "text", text }], from: { kind: "web_session", id: "w" }, queuedAt: 1, state: "queued" }) as QueuedPrompt;
const blocksOf = (...list: Parameters<Timeline["add"]>[0]): ViewBlock[] => {
  const t = new Timeline();
  t.add(list);
  return buildChat(t.items(), null);
};
const asked = (seq: number, id: string, text: string) => turnStarted(seq, `t${seq}`, "viewer", [{ type: "text", text }], id);
const place = (out: Outgoing[], blocks: ViewBlock[], queue: QueuedPrompt[], state: "idle" | "running" | "paused", names = new Map<string, string>()) => {
  const { chat, queue: rows, done } = arrange(out, blocks, { queue, state }, names);
  return { chat: chat.map((o) => o.key), queue: rows.map((r) => [r.key, r.item?.promptId ?? null]), done: done.map((o) => o.key), names: Object.fromEntries(names) };
};

describe("arrange", () => {
  it("shows a prompt in the chat while nothing runs, also while the hub still has it in its queue", () => {
    expect(place([outgoing({ state: "sending", promptId: null })], [], [], "idle")).toMatchObject({ chat: ["k1"], queue: [] });
    expect(place([outgoing({})], [], [queued("p1", "Go on")], "idle")).toMatchObject({ chat: ["k1"], queue: [] });
    // The answer to Send is still on its way: the hub's own copy is known by its words.
    expect(place([outgoing({ state: "sending", promptId: null })], [], [queued("p1", "Go on")], "idle")).toMatchObject({ chat: ["k1"], queue: [] });
  });

  it("shows it over the box while a reply runs or a machine is waited for, once, and in the hub's order", () => {
    expect(place([outgoing({ state: "sending", promptId: null, waits: true })], [], [queued("p0", "First")], "running").queue).toEqual([["p0", "p0"], ["k1", null]]);
    expect(place([outgoing({ waits: true })], [], [queued("p0", "First"), queued("p1", "Go on")], "running").queue).toEqual([["p0", "p0"], ["k1", "p1"]]);
    expect(place([outgoing({})], [], [queued("p1", "Go on")], "paused")).toMatchObject({ chat: [], queue: [["k1", "p1"]] });
    // Its machine starts its agent for it: that is no wait, and it stays the next message of the chat. A move is one.
    const again = [outgoing({})];
    const moves = { queue: [queued("p1", "Go on")], state: "handoff" as const };
    expect(arrange(again, [], moves, new Map(), true)).toMatchObject({ chat: again, queue: [] });
    expect(arrange(again, [], moves, new Map())).toMatchObject({ chat: [], queue: [{ key: "k1", item: { promptId: "p1" } }] });
    // One that did not leave is said where it was typed for: as a message that was not sent.
    expect(place([outgoing({ state: "failed", promptId: null, waits: true })], [], [], "running")).toMatchObject({ chat: ["k1"], queue: [] });
  });

  it("has one place for a message whose machine went while it got the project ready: over the box while it waits for a machine", () => {
    const waits = ev(3, "turn:t3:start", "turn.started", { turnId: "t3", promptId: null, waits: "p1", source: "viewer", prompt: [{ type: "text", text: "Go on" }] });
    const waited = blocksOf(asked(1, "p0", "Hello"), agentChunk(2, "m1", 0, "Done."), waits);
    const at = (blocks: ViewBlock[], state: Parameters<typeof place>[3] | "handoff") => {
      const { queue, back } = arrange([], blocks, { queue: [queued("p1", "Go on")], state }, new Map());
      return [queue.map((r) => r.key), back];
    };
    for (const state of ["paused", "handoff", "running"] as const) expect(at(waited, state), state).toEqual([["p1"], ["turn:t3:start"]]);
    expect(at(waited, "idle"), "its agent gets it now").toEqual([[], []]);
    // One that its agent had is said in both places, as after a sign-in that failed.
    expect(at(blocksOf(asked(1, "p1", "Go on")), "paused")).toEqual([["p1"], []]);
  });

  it("lets go of it once its record is there, by its id or by its words, and never takes an older one with the same words", () => {
    const old = blocksOf(asked(1, "p0", "Go on"), agentChunk(2, "m1", 0, "Done."));
    const sending = outgoing({ state: "sending", promptId: null, after: old.at(-1)!.key });
    expect(place([sending], old, [], "idle")).toMatchObject({ chat: ["k1"], done: [] });
    const now = blocksOf(asked(1, "p0", "Go on"), agentChunk(2, "m1", 0, "Done."), asked(3, "p1", "Go on"));
    expect(place([sending], now, [], "running")).toMatchObject({ chat: [], done: ["k1"], names: { p1: "k1" } });
    expect(place([outgoing({ after: old.at(-1)!.key })], now, [], "running")).toMatchObject({ done: ["k1"] });
  });
});

describe("the box", () => {
  it("is empty the moment a prompt leaves, and gets the words back, over what is typed since", async () => {
    setFetch(async () => apiError(409, "queue_full", { details: { limit: 20 } }));
    setDraft(SID, "Now commit");
    void send(here, "Now commit");
    expect(boxOf(SID).store.get().text).toBe("");
    setDraft(SID, "typed since");
    await settle();
    const [o] = boxOf(SID).store.get().out;
    expect(o).toMatchObject({ state: "failed", problem: "The queue is full (20 messages)." });
    editOutgoing(SID, o!);
    expect(boxOf(SID).store.get()).toMatchObject({ text: "Now commit\n\ntyped since", out: [] });
  });

  it("forgets everything at sign-out", () => {
    setDraft(SID, "private words");
    signedOut();
    expect(boxOf(SID).store.get().text).toBe("");
  });
});

describe("a prompt's files in its words", () => {
  it("stand at its end, one line each, and are read back from there", () => {
    const content = promptContent("Look at this. \n", [{ sha256: "a".repeat(64), mimeType: "image/png" }], ["src/a.ts", "notes of May.md"]);
    expect(content).toEqual([
      { type: "image", mimeType: "image/png", data: "", uri: `lunafold-blob:${"a".repeat(64)}` },
      { type: "text", text: 'Look at this.\n\n@src/a.ts\n@"notes of May.md"' },
    ]);
    expect(shownPrompt(content)).toMatchObject({ text: "Look at this.", files: ["src/a.ts", "notes of May.md"], pictures: [content[0]] });
    // Files alone are a prompt too, and a mention in a sentence stays in it.
    expect(shownPrompt(promptContent("", [], ["a.csv"]))).toMatchObject({ text: "", files: ["a.csv"] });
    expect(shownPrompt([{ type: "text", text: "Compare\n@a.ts with @b.ts" }])).toMatchObject({ text: "Compare\n@a.ts with @b.ts", files: [] });
    expect(shownPrompt([{ type: "text", text: "Compare\n@a.ts" }])).toMatchObject({ files: [] });
    expect([mention("a.ts"), mention("a b.ts")]).toEqual(["@a.ts", '@"a b.ts"']);
  });
});

describe("the files of a prompt", () => {
  let hub: FakeFilesRouter;
  beforeEach(() => {
    app.set({ status: status() });
    hub = new FakeFilesRouter().install();
  });
  const file = (name: string, text: string) => new File([text], name, { type: "text/plain" });

  it("go into the session's folder under a free name; the same file twice stays one file", async () => {
    hub.seed("shop/orders.csv", 3);
    const names = await putInto({ spaceId: NS, dir: "shop" }, [await prepareFile(file("orders.csv", "a,b"), "orders.csv"), await prepareFile(file("notes.md", "x"), "notes.md")]);
    expect(names).toEqual(["orders (2).csv", "notes.md"]);
    expect(hub.commits().at(-1)!.changes[0]).toMatchObject({ op: "put", path: "shop/notes.md", base: { absent: true } });
    expect(await putInto({ spaceId: NS, dir: "shop" }, [await prepareFile(file("notes.md", "x"), "notes.md")])).toEqual(["notes.md"]);
    expect([nextName("a.tar.gz", 2), nextName("LICENSE", 3), nextName(".env.local", 2)]).toEqual(["a.tar (2).gz", "LICENSE (3)", ".env (2).local"]);
  });

  it("are on their way from the moment they are chosen, go along with a prompt that leaves, and say what cannot go", async () => {
    const box = boxOf(SID).attachments;
    box.add([file("orders.csv", "a,b"), file(".env", "SECRET=1")]);
    expect(box.list.map((a) => [a.name, a.kind, a.state])).toEqual([["orders.csv", "file", "working"], [".env", "file", "working"]]);
    await settle();
    expect(box.list.map((a) => [a.state, a.problem])).toEqual([["ready", null], ["failed", "It never syncs: secrets stay on their own machine."]]);
    // Nothing is in the folder before the prompt leaves.
    expect(hub.commits()).toEqual([]);
    box.remove(box.list[1]!.id);
    const sent: unknown[] = [];
    hub.intercept = (r) => {
      if (!r.path.endsWith("/prompt")) return null;
      sent.push((r.body as { content: unknown }).content);
      return json(202, { prompt: queued("p1", "x"), position: 0 });
    };
    await send(here, "Sum them up");
    expect(box.list).toEqual([]);
    expect(sent).toEqual([[{ type: "text", text: "Sum them up\n\n@orders.csv" }]]);
    expect(hub.commits()[0]!.changes[0]).toMatchObject({ path: "shop/orders.csv" });
    dropOutgoing(SID, boxOf(SID).store.get().out[0]!.key);
    expect(boxOf(SID).store.get().out).toEqual([]);
  });
});
