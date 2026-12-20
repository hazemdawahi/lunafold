import { describe, expect, it } from "vitest";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import { DEFAULT_REMOTE_SESSION_MODES, type JsonObject, type SessionDetail } from "../src/contract.ts";
import { ApiError } from "../src/api/errors.ts";
import { AGENT_MODES, canSetAgentMode, currentModeId, modeChangeProblem, modeLabel, modeNeedsStepUp, offeredModes, shownModeId } from "../src/state/agentMode.ts";

// The mode picker's rules (files-api.md §10.9, D-143).

const detail = detailExample as unknown as SessionDetail;

describe("agent mode", () => {
  it("offers the change only for a session the router marks with canSetAgentMode: true (absent means false)", () => {
    expect(canSetAgentMode(detail)).toBe(false);
    expect(canSetAgentMode(null)).toBe(false);
    expect(canSetAgentMode({ ...detail, canSetAgentMode: true } as SessionDetail)).toBe(true);
    for (const other of [false, "true", 1, null]) expect(canSetAgentMode({ ...detail, canSetAgentMode: other } as unknown as SessionDetail)).toBe(false);
  });

  it("offers the modes a laptop accepts from a remote session, each with a name and what it does", () => {
    expect(AGENT_MODES.map((m) => m.id)).toEqual([...DEFAULT_REMOTE_SESSION_MODES]);
    expect(offeredModes(detail).map((m) => m.label)).toEqual(["Ask before edits", "Accept edits", "Plan only"]);
    // Never a mode that skips approvals, even when the agent lists one.
    const all = { agentModes: { currentModeId: "default", availableModes: [...detail.agentModes!.availableModes, { id: "bypassPermissions", name: "Bypass" }] } };
    expect(offeredModes(all).map((m) => m.id)).toEqual(["default", "acceptEdits", "plan"]);
  });

  it("leaves out a mode the runner says the agent does not have; with no report it offers all three", () => {
    expect(offeredModes({ agentModes: { currentModeId: "default", availableModes: [{ id: "default", name: "Default" }, { id: "plan", name: "Plan" }] } }).map((m) => m.id)).toEqual(["default", "plan"]);
    expect(offeredModes({ agentModes: null }).map((m) => m.id)).toEqual(["default", "acceptEdits", "plan"]);
    expect(offeredModes(null)).toHaveLength(3);
  });

  it("words Accept edits as the plan asks and promises no silence in any mode", () => {
    const accept = AGENT_MODES.find((m) => m.id === "acceptEdits")!;
    expect(accept.label).toBe("Accept edits");
    expect(accept.hint).toBe("Approves edits and simple file commands. Anything new still asks on your phone.");
    for (const m of AGENT_MODES) expect(`${m.label} ${m.hint}`).not.toMatch(/never|will not|won't|without asking|no questions/i);
  });

  it("reads the current mode from the router's agentModeId, else from the runner's report", () => {
    expect(currentModeId(detail)).toBe("default");
    expect(currentModeId({ ...detail, agentModeId: "plan" })).toBe("plan");
    expect(currentModeId({ ...detail, agentModeId: null, agentModes: { currentModeId: "acceptEdits", availableModes: [] } })).toBe("acceptEdits");
    expect(currentModeId({ ...detail, agentModeId: null, agentModes: null })).toBeNull();
    expect(currentModeId(null)).toBeNull();
  });

  it("shows the owner's pick that no agent runs in yet, else the agent's mode (D-143)", () => {
    expect(shownModeId({ ...detail, agentModeId: "default", wantedAgentModeId: "acceptEdits" })).toBe("acceptEdits");
    expect(shownModeId({ ...detail, agentModeId: "plan" })).toBe("plan");
    expect(shownModeId({ ...detail, agentModeId: null, agentModes: { currentModeId: "plan", availableModes: [] } })).toBe("plan");
    expect(shownModeId(null)).toBeNull();
  });

  it("asks for the passkey first for a mode that approves by itself on the laptop, never for an ask-first mode", () => {
    const laptop = { where: "laptop" as const };
    expect(modeNeedsStepUp("acceptEdits", laptop)).toBe(true);
    expect(modeNeedsStepUp("bypassPermissions", laptop)).toBe(true);
    expect(modeNeedsStepUp("default", laptop)).toBe(false);
    expect(modeNeedsStepUp("plan", laptop)).toBe(false);
    // The cloud machine needs none; the router still answers 403 when the laptop would run it.
    expect(modeNeedsStepUp("acceptEdits", { where: "cloud" })).toBe(false);
    expect(modeNeedsStepUp("acceptEdits", { where: "none" })).toBe(false);
    expect(modeNeedsStepUp("acceptEdits", null)).toBe(false);
  });

  it("says what a refused change means: a mode the agent lacks, and why the session cannot change now", () => {
    const err = (status: number, code: string, details: Record<string, unknown>) => new ApiError(status, { code, message: code, details: details as JsonObject });
    expect(modeChangeProblem(err(422, "invalid_request", { field: "agentModeId", reason: "not_offered" }))).toBe("Claude does not offer this mode in this session.");
    expect(modeChangeProblem(err(422, "invalid_request", { field: "agentModeId", reason: "format" }))).toBe("This mode cannot be picked.");
    expect(modeChangeProblem(err(409, "invalid_state", { state: "handoff" }))).toBe("The session is moving. Pick the mode again once it has arrived.");
    expect(modeChangeProblem(err(409, "invalid_state", { state: "paused" }))).toBe("The session is paused. Its mode can change once it runs again.");
    expect(modeChangeProblem(err(409, "invalid_state", { state: "error" }))).toBe("The session stopped with an error. Retry it, then pick the mode.");
    expect(modeChangeProblem(err(409, "invalid_state", { state: "idle" }))).toMatch(/^No machine can change this session's mode now\./);
    // Anything else is the app's usual error report.
    expect(modeChangeProblem(err(403, "step_up_required", {}))).toBeNull();
    expect(modeChangeProblem(err(422, "invalid_request", { field: "other" }))).toBeNull();
    expect(modeChangeProblem(new Error("boom"))).toBeNull();
  });

  it("names a mode it knows and shows any other by its id", () => {
    expect(modeLabel("acceptEdits")).toBe("Accept edits");
    expect(modeLabel("bypassPermissions")).toBe("bypassPermissions");
    expect(modeLabel(null)).toBeNull();
    expect(modeLabel("")).toBeNull();
  });
});
