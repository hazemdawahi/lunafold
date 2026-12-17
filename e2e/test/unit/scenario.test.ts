// The scenario checks must be able to fail: each helper flags what the demo's checks look for.
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import type { CanonicalEvent } from "../../src/phone.ts";
import { CONFLICT_COPY, detokenize, eventRecords, renderMap, transcriptRecords, unmatchedViewerPrompts } from "../../src/scenario.ts";

const dir = mkdtempSync(join(tmpdir(), "lunafold-e2e-scenario-"));
afterAll(() => rmSync(dir, { recursive: true, force: true }));

let seq = 0;
function ev(type: string, eventKey: string, data: Record<string, unknown>): CanonicalEvent {
  seq += 1;
  return { seq, type, eventKey, data };
}

function copy(eventKey: string, recordUuid: string, text: string, promptId: string | null): CanonicalEvent {
  return ev("acp.update", eventKey, { recordUuid, promptId, update: { sessionUpdate: "user_message_chunk", content: { type: "text", text } } });
}

describe("renderMap (stream.md §8.5)", () => {
  it("keeps one event per key at its first position with the latest content, and drops retracted keys", () => {
    const a1 = copy("msg:a:0", "a", "first", null);
    const b = copy("msg:b:0", "b", "second", null);
    const c = copy("msg:c:0", "c", "third", null);
    const a2 = copy("msg:a:0", "a", "first, edited", null);
    const retract = ev("retract", "retract:1", { eventKeys: ["msg:c:0"] });
    expect(renderMap([a1, b, c, a2, retract])).toEqual([a2, b]);
  });
});

describe("unmatchedViewerPrompts", () => {
  const started = (promptId: string, prompt: string, source = "viewer") => ev("turn.started", `turn:${promptId}`, { source, promptId, prompt });

  it("passes when each viewer prompt has exactly one transcript copy with its promptId", () => {
    expect(unmatchedViewerPrompts([started("prm_1", "hi"), copy("msg:x:0", "x", "hi", "prm_1")])).toEqual([]);
  });

  it("flags a viewer prompt whose copy lost its promptId, and one with two copies", () => {
    const lost = [started("prm_1", "hi"), copy("msg:x:0", "x", "hi", null)];
    expect(unmatchedViewerPrompts(lost)).toEqual(['prm_1: "hi"']);
    const twice = [started("prm_2", "yo"), copy("msg:y:0", "y", "yo", "prm_2"), copy("msg:z:0", "z", "yo", "prm_2")];
    expect(unmatchedViewerPrompts(twice)).toEqual(['prm_2: "yo"']);
  });

  it("ignores prompts that are not the viewer's", () => {
    expect(unmatchedViewerPrompts([started("prm_3", "go on", "continuation")])).toEqual([]);
  });
});

describe("eventRecords", () => {
  it("lists the transcript record behind each acp.update, with the text of message chunks only", () => {
    const tool = ev("acp.update", "tool:t:0", { recordUuid: "t", update: { sessionUpdate: "tool_call", content: { type: "text", text: "x" } } });
    const noRecord = ev("acp.update", "live:1", { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "live" } } });
    const answer = ev("acp.update", "msg:u:0", { recordUuid: "u", update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "done" } } });
    expect(eventRecords([tool, noRecord, ev("turn.ended", "end:1", {}), answer])).toEqual([
      { uuid: "t", update: "tool_call", text: null },
      { uuid: "u", update: "agent_message_chunk", text: "done" },
    ]);
  });
});

describe("detokenize (state.md §15)", () => {
  it("resolves the device's space and home tokens and leaves unknown spaces as they are", () => {
    const paths = { spaces: { sp_1: "/Users/me/proj" }, home: "/Users/me" };
    expect(detokenize("@@LF_SPACE:sp_1@@/a.md @@LF_HOME@@/.x @@LF_SPACE:sp_2@@/b", paths)).toBe("/Users/me/proj/a.md /Users/me/.x @@LF_SPACE:sp_2@@/b");
  });
});

describe("transcriptRecords", () => {
  it("reads uuid, type, text and cwd of each record and skips lines without a uuid", () => {
    const f = join(dir, "t.jsonl");
    const lines = [
      { type: "summary", summary: "s" },
      { uuid: "1", type: "user", cwd: "/w", message: { content: "hi" } },
      { uuid: "2", type: "assistant", cwd: "/w", message: { content: [{ type: "text", text: "a" }, { type: "tool_use" }, { type: "text", text: "b" }] } },
      { uuid: "3", type: "assistant", message: { content: [{ type: "tool_use" }] } },
    ];
    writeFileSync(f, `${lines.map((l) => JSON.stringify(l)).join("\n")}\n`);
    expect(transcriptRecords(f)).toEqual([
      { uuid: "1", type: "user", text: "hi", cwd: "/w" },
      { uuid: "2", type: "assistant", text: "ab", cwd: "/w" },
      { uuid: "3", type: "assistant", text: null, cwd: null },
    ]);
  });
});

describe("CONFLICT_COPY (state.md §8)", () => {
  it("matches the contract's conflict copy name and not the original", () => {
    expect(CONFLICT_COPY.test("report (conflict from MacBook 2026-12-16 143005).xlsx")).toBe(true);
    expect(CONFLICT_COPY.test("notes/a (conflict from lunafold-machine 2026-12-17 090102).md")).toBe(true);
    expect(CONFLICT_COPY.test("report.xlsx")).toBe(false);
    expect(CONFLICT_COPY.test("notes/conflict from me.md")).toBe(false);
  });
});
