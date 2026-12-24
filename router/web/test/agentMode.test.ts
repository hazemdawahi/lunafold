import { describe, expect, it } from "vitest";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import settingsExample from "../../../contracts/examples/config/Settings.new-session-modes.json";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.owner-yes.json";
import { DEFAULT_REMOTE_SESSION_MODES, OWNER_YES_MODES, SESSION_MODE_NAMES, type DeploymentStatus, type JsonObject, type SessionDetail, type Settings } from "../src/contract.ts";
import { ApiError } from "../src/api/errors.ts";
import { AGENT_MODES, canSetAgentMode, currentModeId, modeLabel, modeNeedsStepUp, needsYes, offeredModes, shownModeId, startMode, yesStands } from "../src/state/agentMode.ts";
import { modeChangeProblem } from "../src/state/modeProblem.ts";

// The mode picker's rules (files-api.md §10.9, D-143; modes.md §6.1, D-370).

const detail = detailExample as unknown as SessionDetail;

describe("agent mode", () => {
  it("offers the change only for a session the router marks with canSetAgentMode: true (absent means false)", () => {
    expect(canSetAgentMode(detail)).toBe(false);
    expect(canSetAgentMode(null)).toBe(false);
    expect(canSetAgentMode({ ...detail, canSetAgentMode: true } as SessionDetail)).toBe(true);
    for (const other of [false, "true", 1, null]) expect(canSetAgentMode({ ...detail, canSetAgentMode: other } as unknown as SessionDetail)).toBe(false);
  });

  it("offers the five modes by the names every screen uses, each with what it does", () => {
    expect(AGENT_MODES.map((m) => m.id)).toEqual([...DEFAULT_REMOTE_SESSION_MODES, ...OWNER_YES_MODES]);
    expect(Object.fromEntries(AGENT_MODES.map((m) => [m.id, m.label]))).toEqual(SESSION_MODE_NAMES);
    expect(offeredModes(detail).map((m) => m.label)).toEqual(["Ask me", "Accept edits", "Plan", "Auto mode", "Bypass permissions"]);
    // Never the mode that refuses in silence, even when the agent lists it.
    const all = { agentModes: { currentModeId: "default", availableModes: [...detail.agentModes!.availableModes, { id: "dontAsk", name: "Don't ask" }] } };
    expect(offeredModes(all).map((m) => m.id)).not.toContain("dontAsk");
  });

  it("leaves out a mode the runner says the agent does not have, but for the two an agent lists only once it is opened for them", () => {
    expect(offeredModes({ agentModes: { currentModeId: "default", availableModes: [{ id: "default", name: "Default" }, { id: "plan", name: "Plan" }] } }).map((m) => m.id)).toEqual(["default", "plan", "auto", "bypassPermissions"]);
    expect(offeredModes({ agentModes: null })).toHaveLength(5);
    expect(offeredModes(null)).toHaveLength(5);
  });

  it("counts the owner's yes only while it covers both modes for that agent", () => {
    const status = statusExample as unknown as DeploymentStatus;
    expect(AGENT_MODES.filter((m) => needsYes(m.id)).map((m) => m.label)).toEqual(["Auto mode", "Bypass permissions"]);
    expect(yesStands(status)).toBe(true);
    expect(yesStands(status, "codex")).toBe(false);
    expect(yesStands({ ownerYes: { at: 1, modes: { claude: ["auto"] } } })).toBe(false);
    expect(yesStands({})).toBe(false);
    expect(yesStands(null)).toBe(false);
  });

  it("starts a new session on the owner's default, else on the mode that asks", () => {
    expect(startMode(settingsExample as unknown as Settings)).toBe("bypassPermissions");
    expect(startMode({ newSessionModes: { claude: "plan" } })).toBe("plan");
    // None set, another agent's, or one this page does not know.
    const none: Array<Pick<Settings, "newSessionModes"> | null | undefined> = [null, undefined, {}, { newSessionModes: { codex: "plan" } }, { newSessionModes: { claude: "dontAsk" } }];
    for (const s of none) expect(startMode(s)).toBe("default");
  });

  it("words Accept edits so that other commands still ask, and promises no silence in any mode", () => {
    const accept = AGENT_MODES.find((m) => m.id === "acceptEdits")!;
    expect(accept.label).toBe("Accept edits");
    expect(accept.hint).toBe("Approves edits and simple file commands. Other commands still ask you.");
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
    // Nor with the owner's yes: who allowed that nothing asks has allowed the smaller thing (D-378).
    expect(modeNeedsStepUp("acceptEdits", laptop, true)).toBe(false);
  });

  it("says what a refused change means: a mode the agent lacks, and why the session cannot change now", () => {
    const err = (status: number, code: string, details: Record<string, unknown>) => new ApiError(status, { code, message: code, details: details as JsonObject });
    expect(modeChangeProblem(err(422, "invalid_request", { field: "agentModeId", reason: "not_offered" }))).toBe("This session does not have this mode.");
    expect(modeChangeProblem(err(422, "invalid_request", { field: "agentModeId", reason: "format" }))).toBe("This mode cannot be picked.");
    expect(modeChangeProblem(err(422, "invalid_request", { field: "agentModeId", reason: "device_outdated" }))).toBe("The machine that would run this session is too old for this mode. Update Lunafold there, then try again.");
    expect(modeChangeProblem(err(409, "invalid_state", { state: "handoff" }))).toBe("The session is starting or moving. Pick the mode again in a moment.");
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
    expect(modeLabel("bypassPermissions")).toBe("Bypass permissions");
    expect(modeLabel("dontAsk")).toBe("dontAsk");
    expect(modeLabel("constructor")).toBe("constructor");
    expect(modeLabel(null)).toBeNull();
    expect(modeLabel("")).toBeNull();
  });
});
