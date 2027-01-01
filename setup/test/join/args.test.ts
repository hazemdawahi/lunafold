// What may stand after `npx lunafold join`, which hub it means, and which folder.
import { describe, expect, it } from "vitest";
import { type JoinArgs, parseJoinArgs } from "../../src/join/args.ts";
import { folded } from "../../src/join/lookup.ts";
import { safePlace } from "../../src/join/place.ts";

const read = (...argv: string[]) => {
  const { word, text } = parseJoinArgs(argv) as Partial<JoinArgs> & { text?: string };
  return word ?? text;
};
const HOST = "lunafold-k3x9a2.sam.workers.dev";
const NO_LINE = "A line with a code adds no computer any more. Run this alone: npx lunafold\n";

describe("the words of a join", () => {
  it.each([
    "lunafold-k3x9a2.sam.workers.dev/K7QM-4XWP",
    "https://lunafold-k3x9a2.sam.workers.dev/K7QM-4XWP",
    "Lunafold-K3X9A2.sam.workers.dev/k7qm4xwp",
    " lunafold-k3x9a2.sam.workers.dev/K7QM-4XWP\n",
  ])("takes no line of a page, %j, and does not say its code", (line) => {
    expect(parseJoinArgs([line])).toEqual({ status: 2, text: NO_LINE });
  });
  it("reads a whole command that was pasted after the command", () => {
    expect(read("npx", "lunafold", "join", "my-workspace")).toBe("my-workspace");
  });
  it("takes a name with spaces, an address, and nothing", () => {
    expect(read("my-workspace")).toBe("my-workspace");
    expect(read("My", "Workspace")).toBe("My Workspace");
    expect(read(HOST)).toBe(HOST);
    expect(read(`https://${HOST}/`)).toBe(HOST);
    expect(read()).toBeUndefined();
  });
  it("takes what stays here, and the word to send what fits", () => {
    expect((parseJoinArgs(["dev"]) as JoinArgs).opts).toMatchObject({ sendWhatFits: false });
    const { word, opts } = parseJoinArgs(["dev", "--keep-here", "video", "--keep-here", "shop/site", "--send-what-fits"]) as JoinArgs;
    expect([word, opts.keepHere, opts.sendWhatFits]).toEqual(["dev", ["video", "shop/site"], true]);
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
