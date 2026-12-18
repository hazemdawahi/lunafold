import { describe, expect, it } from "vitest";
import { parseOptions } from "../../src/args.ts";

describe("command line", () => {
  it("commands", () => {
    expect(parseOptions([]).command).toBe("help");
    expect(parseOptions(["--help"]).command).toBe("help");
    expect(parseOptions(["-v"]).command).toBe("version");
    expect(parseOptions(["init"])).toEqual({ command: "init", dryRun: false, recover: false, adapter: false, modifyPath: true, ownOneLiner: false, purge: false });
    expect(parseOptions(["init", "--no-modify-path"])).toMatchObject({ command: "init", modifyPath: false });
    expect(parseOptions(["uninstall", "--purge"])).toMatchObject({ command: "uninstall", purge: true });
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
      adapter: false,
      modifyPath: true,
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
  });

  it.each([
    [["deploy"]],
    [["init", "extra"]],
    [["init", "--bogus"]],
    [["init", "--plan", "pro"]],
    [["init", "--account-id", "XYZ"]],
    [["init", "--worker-name", "-bad"]],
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
