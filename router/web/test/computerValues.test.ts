import { describe, expect, it } from "vitest";
import type { ValuesComputer } from "../../../contracts/ts/src/values.ts";
import { allowCommand, cannotOpenWords, countLines, elsewhereWords, hereWords, openWords, toCome } from "../src/ui/values/words.ts";

// The words of contracts/values.md §10.6, each with its singular form.

const nameOf = (id: string) => (id === "dev_pro" ? "MacBook-Pro" : null);
const c = (projects: number, here: number, waits: ValuesComputer["waits"] = []): ValuesComputer => ({ deviceId: "dev_air", sealKey: "K", projects, here, waits });
const wait = (why: ValuesComputer["waits"][number]["why"], projects: number, by = "dev_pro") => ({ why, by, projects });

describe("what a computer's page says", () => {
  it.each([
    [c(12, 12), ["12 of 12 projects have their values"]],
    [c(1, 1), ["1 of 1 project has its values"]],
    [c(12, 9, [wait("coming", 2), wait("coming", 1, "dev_x")]), ["9 of 12 projects have their values. 3 are on the way."]],
    [c(1, 0, [wait("coming", 1)]), ["0 of 1 project has its values. 1 is on the way."]],
    [c(12, 9, [wait("off", 3)]), ["9 of 12 projects have their values", "3 wait for MacBook-Pro to be on"]],
    [c(12, 11, [wait("off", 1)]), ["11 of 12 projects have their values", "1 waits for MacBook-Pro to be on"]],
    [c(12, 9, [wait("old", 3)]), ["9 of 12 projects have their values", "3 wait for MacBook-Pro to update"]],
    [c(12, 11, [wait("gone", 1)]), ["11 of 12 projects have their values", "Only MacBook-Pro had the values of 1 project."]],
    [c(12, 10, [wait("gone", 2, "dev_x")]), ["10 of 12 projects have their values", "Only a computer that is gone had the values of 2 projects."]],
    [c(12, 11, [wait("later", 1)]), ["11 of 12 projects have their values", "1 has a newer value on MacBook-Pro"]],
    [c(12, 7, [wait("later", 3), wait("left", 2)]), ["7 of 12 projects have their values", "3 have newer values on MacBook-Pro", "2 have files that stay on MacBook-Pro"]],
    [c(12, 11, [wait("left", 1, "dev_x")]), ["11 of 12 projects have their values", "1 has a file that stays on another computer"]],
  ])("%j", (computer, said) => expect(countLines(computer, nameOf)).toEqual(said));

  it("names a removed computer where the hub still does", () => {
    expect(countLines(c(2, 1, [{ ...wait("gone", 1, "dev_x"), name: "Old-Mac" }]), nameOf)[1]).toBe("Only Old-Mac had the values of 1 project.");
  });

  it("asks for a yes only for what one can bring", () => {
    const waits = [wait("coming", 1), wait("off", 2), wait("old", 3), wait("gone", 4), wait("later", 5), wait("left", 6)];
    expect(toCome(c(30, 9, waits))).toBe(6);
    expect(toCome({ ...c(30, 9, waits), openable: 8 })).toBe(8);
    expect(toCome(c(30, 15, waits.slice(3)))).toBe(0);
  });

  it("counts in the same words elsewhere", () => {
    expect(hereWords(c(1200, 1000))).toBe(`${(1000).toLocaleString()} of ${(1200).toLocaleString()} projects have their values`);
    expect([elsewhereWords(3), elsewhereWords(1)]).toEqual(["3 projects have values on your other computers.", "1 project has values on your other computers."]);
    expect(openWords(3, "Face ID")).toBe("3 can come with Face ID");
    expect(cannotOpenWords(c(3, 0, [wait("off", 3)]), nameOf)).toBe("This passkey can't open them here. They come when MacBook-Pro is on.");
    expect(cannotOpenWords(c(3, 0, [wait("gone", 3)]), nameOf)).toBe("This passkey can't open them here.");
  });

  it("puts only a plain name into a command to paste", () => {
    expect(allowCommand("MacBook-Air", "dev_1")).toBe("lunafold values allow MacBook-Air");
    for (const name of ["MacBook Air", "a;rm -rf ~", "$(id)", "`id`", "-x", "é", "a\nb", ""]) expect(allowCommand(name, "dev_1")).toBe("lunafold values allow dev_1");
  });
});
