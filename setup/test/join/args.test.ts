// What may stand after `npx lunafold join`, which hub it means, and which folder.
import { describe, expect, it } from "vitest";
import { type JoinArgs, parseJoinArgs } from "../../src/join/args.ts";
import { folded } from "../../src/join/lookup.ts";
import { safePlace } from "../../src/join/place.ts";

const read = (...argv: string[]) => {
  const { word, door, text } = parseJoinArgs(argv) as Partial<JoinArgs> & { text?: string };
  return door ?? word ?? text;
};
const DOOR = { host: "lunafold-k3x9a2.sam.workers.dev", code: "K7QM-4XWP" };

describe("the words of a join", () => {
  it.each([
    "lunafold-k3x9a2.sam.workers.dev/K7QM-4XWP",
    "https://lunafold-k3x9a2.sam.workers.dev/K7QM-4XWP",
    "Lunafold-K3X9A2.sam.workers.dev/k7qm4xwp",
    " lunafold-k3x9a2.sam.workers.dev/K7QM-4XWP\n",
  ])("reads the page's line from %j", (line) => {
    expect(read(line)).toEqual(DOOR);
  });
  it("reads a whole command that was pasted after the command", () => {
    expect(read("npx", "lunafold", "join", `${DOOR.host}/${DOOR.code}`)).toEqual(DOOR);
  });
  it("takes a name with spaces, an address, and nothing", () => {
    expect(read("my-workspace")).toBe("my-workspace");
    expect(read("My", "Workspace")).toBe("My Workspace");
    expect(read(DOOR.host)).toBe(DOOR.host);
    expect(read()).toBeUndefined();
  });
  it("tells an option that it does not have from the others", () => {
    expect(parseJoinArgs(["--force"])).toMatchObject({ status: 2 });
    expect(parseJoinArgs(["--folder"])).toMatchObject({ status: 2 });
    expect(parseJoinArgs(["--help"])).toMatchObject({ status: 0 });
    expect((parseJoinArgs(["dev", "--folder", "~/work", "--no-modify-path"]) as JoinArgs).opts).toMatchObject({ folder: "~/work", modifyPath: false });
  });
});

it("compares names without capitals, spaces and dashes, and never two that differ more", () => {
  for (const name of ["my-workspace", "My Workspace", "MYWORKSPACE", "my_workspace"]) expect(folded(name)).toBe("myworkspace");
  expect(folded("my-workspace2")).not.toBe(folded("my-workspace"));
});

it("takes a place only as a way down from the home folder", () => {
  for (const good of ["dev", "work/all of it", "Übung"]) expect(safePlace(good)).toBe(good);
  for (const bad of [null, "", "/etc", "..", "a/../b", "a//b", "a/", "./a", "a\\b", "a\nb", "a\u001b[2J"]) expect(safePlace(bad)).toBeNull();
});
