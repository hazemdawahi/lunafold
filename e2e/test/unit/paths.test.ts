import { mkdirSync, mkdtempSync, readdirSync, rmSync, utimesSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { newRunDir } from "../../src/paths.ts";

const temps: string[] = [];
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});

/** A state directory holding `n` run directories, the last one newest. */
function stateWith(n: number): { state: string; runs: string[] } {
  const state = mkdtempSync(join(tmpdir(), "lunafold-e2e-paths-"));
  temps.push(state);
  const runs = Array.from({ length: n }, (_, i) => `${(1_700_000_000_000 + i).toString(36)}abcd`);
  runs.forEach((r, i) => {
    mkdirSync(join(state, r));
    utimesSync(join(state, r), 1_700_000_000 + i, 1_700_000_000 + i);
  });
  return { state, runs };
}

describe("run directories", () => {
  it("a new run keeps the 5 newest; under CI none goes, so the job uploads every failed run's logs at its end", () => {
    const local = stateWith(7);
    const a = newRunDir(local.state, {});
    expect(readdirSync(local.state).sort()).toEqual([...local.runs.slice(2), a.id].sort());

    const ci = stateWith(7);
    const b = newRunDir(ci.state, { CI: "true" });
    expect(readdirSync(ci.state).sort()).toEqual([...ci.runs, b.id].sort());
  });
});
