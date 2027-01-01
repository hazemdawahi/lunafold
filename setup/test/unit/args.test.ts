import { describe, expect, it } from "vitest";
import { parseOptions, usage } from "../../src/args.ts";
import { HAS } from "../../src/commands.ts";

describe("command line", () => {
  it("commands", () => {
    // The one command that sets up a computer needs no word behind it.
    expect(parseOptions([])).toEqual(parseOptions(["init"]));
    expect(parseOptions(["--folder", "/x"])).toEqual(parseOptions(["init", "--folder", "/x"]));
    expect(parseOptions(["--help"]).command).toBe("help");
    expect(parseOptions(["-v"]).command).toBe("version");
    expect(parseOptions(["init"])).toEqual({
      command: "init",
      dryRun: false,
      recover: false,
      newHub: false,
      verbose: false,
      adapter: false,
      modifyPath: true,
      sendWhatFits: false,
      ownOneLiner: false,
      purge: false,
    });
    expect(parseOptions(["init", "--no-modify-path"])).toMatchObject({ command: "init", modifyPath: false });
    expect(parseOptions(["uninstall", "--purge"])).toMatchObject({ command: "uninstall", purge: true });
  });

  it("--send-what-fits: with a run that links a folder", () => {
    expect(parseOptions([]).sendWhatFits).toBe(false);
    expect(parseOptions(["--send-what-fits"])).toEqual({ ...parseOptions([]), sendWhatFits: true });
    for (const wrong of [["init", "--adapter", "--send-what-fits"], ["uninstall", "--send-what-fits"]]) expect(() => parseOptions(wrong), wrong.join(" ")).toThrow();
    expect(usage(false)).toContain("--send-what-fits");
  });
  it("--keep-here: once for each project, with init alone", () => {
    expect(parseOptions(["--keep-here", "personal", "--keep-here", "shop/site"])).toEqual({ ...parseOptions([]), keepHere: ["personal", "shop/site"] });
    for (const wrong of [["--keep-here", " "], ["--keep-here"], ["--recover", "--keep-here", "a"], ["init", "--adapter", "--keep-here", "a"], ["uninstall", "--keep-here", "a"]]) {
      expect(() => parseOptions(wrong), wrong.join(" ")).toThrow();
    }
    expect(usage(false)).toContain("--keep-here <name>");
  });

  it("options", () => {
    expect(
      parseOptions([
        "init",
        "--dry-run",
        "--folder",
        "/Users/o/notes",
        "--plan",
        "free",
        "--account-id",
        "0123456789abcdef0123456789abcdef",
        "--worker-name",
        "lf",
        "--domain",
        "Files.Example.com",
        "--storage",
        "s3",
        "--machine",
        "fly",
        "--fly-plan",
        "paid",
        "--region",
        "fra",
      ]),
    ).toEqual({
      command: "init",
      dryRun: true,
      recover: false,
      newHub: false,
      verbose: false,
      adapter: false,
      modifyPath: true,
      sendWhatFits: false,
      ownOneLiner: false,
      purge: false,
      folder: "/Users/o/notes",
      plan: "free",
      accountId: "0123456789abcdef0123456789abcdef",
      workerName: "lf",
      domain: "files.example.com",
      storage: "s3",
      machine: "fly",
      flyPlan: "paid",
      region: "fra",
    });
    expect(parseOptions(["init", "--own-host", "me@box"])).toMatchObject({ machine: "own", ownHost: "me@box" });
    expect(parseOptions(["init", "--own-one-liner"])).toMatchObject({ machine: "own", ownOneLiner: true });
    const image = `ghcr.io/me/lunafold-machine:dev@sha256:${"0".repeat(64)}`;
    expect(parseOptions(["init", "--dev", "/src/lunafold", "--image", image])).toMatchObject({ dev: "/src/lunafold", image });
    expect(parseOptions(["init", "--new", "--subdomain", "owner-1", "--verbose"])).toMatchObject({ newHub: true, subdomain: "owner-1", verbose: true });
  });

  it("--recover without a command is init --recover", () => {
    expect(parseOptions(["--recover"])).toEqual(parseOptions(["init", "--recover"]));
    expect(parseOptions(["--recover", "--help"]).command).toBe("help");
  });

  it("the help names add and join only when this version has them", () => {
    expect(usage(true).includes("npx lunafold [add] <user@server>")).toBe(HAS.add);
    expect(usage(true).includes("npx lunafold join")).toBe(HAS.join);
    expect(usage(true).split("\n").filter((line) => line.length > 80)).toEqual([]);
  });

  it.each([
    [["deploy"]],
    [["init", "extra"]],
    [["init", "--bogus"]],
    [["init", "--plan", "pro"]],
    [["init", "--account-id", "XYZ"]],
    [["init", "--worker-name", "-bad"]],
    [["init", "--subdomain", "-bad"]],
    [["init", "--new", "--recover"]],
    [["uninstall", "--new"]],
    [["init", "--domain", "localhost"]],
    [["init", "--region", "iad1"]],
    [["init", "--machine", "aws"]],
    [["uninstall", "--no-modify-path"]],
    [["init", "--adapter", "--no-modify-path"]],
    [["init", "--own-host", "a", "--own-one-liner"]],
    [["init", "--own-host", "a", "--machine", "fly"]],
    [["init", "--image", "x"]],
    // install.sh and FlyProvider take only digest-pinned references (MACHINE_IMAGE_REF).
    [["init", "--dev", "/src/lunafold", "--image", "ghcr.io/me/lunafold-machine:dev"]],
    [["init", "--dev", "/src/lunafold", "--image", `ghcr.io/me/lunafold-machine@sha256:${"0".repeat(64)}`]],
  ])("rejects %j", (argv) => {
    expect(() => parseOptions(argv)).toThrow(expect.objectContaining({ code: "usage" }));
  });
});
