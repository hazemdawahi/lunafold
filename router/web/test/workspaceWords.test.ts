import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { warningSamples } from "../e2e/mock/warnings.ts";
import { ApiError, describeError } from "../src/api/errors.ts";
import { WARNING_CODES, type Warning } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { gpuCard } from "../src/state/gpuWords.ts";
import { machinesOf } from "../src/state/machines.ts";
import { ADVANCED_FIELDS, advancedFields } from "../src/state/settings.ts";
import { placeWarnings } from "../src/state/warnings.ts";
import { warningLine, warningWords } from "../src/state/warningWords.ts";
import { LAPTOP, NS, SERVER, status } from "./helpers/hub.ts";

// The page without sessions of our own (contracts/DECISIONS.md D-1060) says nothing about one: its sentences are about files,
// machines, jobs and an agent's own conversations. With them every sentence is as it was.

const NOW = 1_797_431_405_000;
const SAMPLES = warningSamples({ spaceId: NS, sessionId: "s1", computerId: LAPTOP, serverId: SERVER, now: NOW });

beforeEach(() => app.set({ ourSessions: false }));
afterEach(() => app.set({ ourSessions: true }));

/** What the page says of a warning, with its links. */
function said(code: (typeof WARNING_CODES)[number], details?: Warning["details"]): string {
  const sample = { code, message: "", details: null, deviceId: SERVER, ...(SAMPLES[code] as Warning | undefined) };
  const s = status({ warnings: [{ ...sample, ...(details ? { details } : {}) }], spaces: [{ ...status().spaces[0]!, spaceId: NS }] });
  const placed = placeWarnings(s, { machines: machinesOf(s, {}), sessions: {}, now: NOW })[0]!;
  const words = warningWords(placed);
  return [warningLine(words), ...(words.links ?? []).map((l) => l.label)].join(" ").replace(/\u00a0/g, " ");
}

const refused = (code: string) => describeError(new ApiError(409, { code }));

describe("without sessions of our own", () => {
  it("no warning speaks of a session, a reply or Home", () => {
    for (const code of WARNING_CODES) expect([code, said(code)]).not.toEqual([code, expect.stringMatching(/\bsessions?\b|\brepl(y|ies)\b|\bHome\b/i)]);
  });

  it("a warning that was about a session says what is true of the work itself", () => {
    expect(said("hooks_disabled")).toBe("Claude Code's hooks are off here. Lunafold does not hear from it in the terminal here until they are on again.");
    expect(said("machine_setup_slow")).toBe("The server is still setting up. It can be used all the same.");
    expect(said("lease_lost_edits", { paths: ["a.ts"] })).toContain("1 file changed on build-box while the work went on somewhere else");
    expect(said("lease_lost_edits", { paths: ["a.ts", "b.ts"] })).toContain("2 files changed on build-box");
    app.set({ ourSessions: true });
    expect(said("hooks_disabled")).toMatch(/session/i);
  });

  it("the hub's settings leave out what is about replies, and name the first screen", () => {
    const keys = () => advancedFields().map((f) => f.key);
    const hint = () => advancedFields().find((f) => f.key === "massDeleteMinFiles")!.hint;
    expect(keys()).toEqual(["massDeleteMinFiles", "massDeletePercent", "webdavLockTimeoutDefaultS"]);
    expect(hint()).toMatch(/waits for you on My workspace\.$/);
    app.set({ ourSessions: true });
    expect(keys()).toEqual(ADVANCED_FIELDS.map((f) => f.key));
    expect(hint()).toMatch(/waits for you on Home\.$/);
  });

  it("a server that sets up its GPU says that it works meanwhile", () => {
    const note = () => gpuCard({ name: "gpu-box", state: "online", power: null, device: { gpu: { state: "setting_up" } } } as never)?.note;
    expect(note()).toBe("The server works all the same.");
    app.set({ ourSessions: true });
    expect(note()).toBe("Sessions can start meanwhile.");
  });

  it("a refusal names the first screen, and work that is no session", () => {
    expect(refused("mass_delete_guard")).toBe("Held until you decide on My workspace: this would delete or change many files.");
    expect(refused("machine_busy")).toBe("Something is running on this server.");
    app.set({ ourSessions: true });
    expect(refused("mass_delete_guard")).toMatch(/on Home/);
    expect(refused("machine_busy")).toBe("Sessions are working on this server.");
  });
});
