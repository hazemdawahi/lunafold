import { describe, expect, it } from "vitest";
import type { SessionSummary } from "../src/contract.ts";
import { whereText } from "../src/ui/sessions/where.ts";

// Where a session runs, in the words of the Sessions screen's table (stream.md §7.1 `where`, `attached`).

type Place = Pick<SessionSummary, "where" | "attached">;
const terminal = { deviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", kind: "tui", wrapped: false, since: 1 } as Place["attached"];

describe("whereText", () => {
  it("names the machine that holds the session now, else the one it was put on", () => {
    expect(whereText({ where: "cloud", attached: null })).toBe("Cloud machine");
    expect(whereText({ where: "laptop", attached: null })).toBe("Your laptop");
  });

  it("says so when a terminal on the laptop has the session open", () => {
    expect(whereText({ where: "laptop", attached: terminal })).toBe("Your laptop, in a terminal");
    // The terminal is the laptop's: a session the cloud machine holds is on the cloud machine.
    expect(whereText({ where: "cloud", attached: terminal })).toBe("Cloud machine");
  });

  it("claims no machine for a session that none has held", () => {
    expect(whereText({ where: "none", attached: null })).toBe("Not on a machine");
    expect(whereText({ where: "somewhere new", attached: null } as unknown as Place)).toBe("Not on a machine");
  });
});
