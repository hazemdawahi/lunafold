// launch.md and the lists of src/launch.ts say the same, and only the two variables of a test wake something.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { asleep, awakeIn, SLEEPING, SLEEPING_CAPABILITIES, SLEEPING_MESSAGES, SLEEPING_SETTINGS } from "../src/launch.ts";

const text = readFileSync(new URL("../../launch.md", import.meta.url), "utf8");
const json = (path: string): any => JSON.parse(readFileSync(new URL(`../../${path}`, import.meta.url), "utf8"));
/** The rows of a section: the cells of each, without the backticks. */
const rows = (section: string): string[][] =>
  text.split("\n## ").find((s) => s.startsWith(section))!.split("\n").filter((l) => l.startsWith("| `")).map((l) => l.slice(1, -1).split("|").map((c) => c.trim().replaceAll("`", "")));
const pairs = (list: string[][], to: number): Record<string, string> => Object.fromEntries(list.map((r) => [r[0]!, r[to]!]));

describe("what sleeps", () => {
  it("is the same in launch.md, in the schema and here", () => {
    expect(rows("1.").map((r) => r[0])).toEqual([...SLEEPING]);
    expect(json("schema/common.json").$defs.SleepingFeature.enum).toEqual([...SLEEPING]);
    expect(pairs(rows("4."), 2)).toEqual(SLEEPING_MESSAGES);
    expect(pairs(rows("5."), 1)).toEqual(SLEEPING_CAPABILITIES);
    expect(pairs(rows("6.").filter((r) => r.length === 2), 1)).toEqual(SLEEPING_SETTINGS);
  });

  it("wakes by name or with all, and sessions only by their own variable", () => {
    const awake = (env: Parameters<typeof awakeIn>[0]) => SLEEPING.filter(awakeIn(env));
    expect(awake({})).toEqual([]);
    expect(awake({ LUNAFOLD_AWAKE: "" })).toEqual([]);
    expect(awake({ LUNAFOLD_AWAKE: "Power,power stop,sessions" })).toEqual([]);
    expect(awake({ LUNAFOLD_AWAKE: "ports,power" })).toEqual(["power", "ports"]);
    expect(awake({ LUNAFOLD_AWAKE: "all" })).toEqual(SLEEPING.slice(1));
    expect(awake({ LUNAFOLD_SESSIONS: "on" })).toEqual(["sessions"]);
    expect(awake({ LUNAFOLD_SESSIONS: "ON", LUNAFOLD_AWAKE: "" })).toEqual([]);
  });

  it("is refused with the words of the example", () => {
    expect({ error: { ...asleep("power"), retryable: false } }).toEqual(json("examples/common/ErrorResponse.not-in-this-version.json"));
  });
});
