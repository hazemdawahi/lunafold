// The first run on a Linux computer (architecture.md §3.5): the same one, with systemd's user manager or a line in the
// shell's profile, and with the key in a file.
import { beforeEach, describe, expect, it } from "vitest";
import { START_LINE } from "../../src/lib/shell-path.ts";
import { BASHRC, BIN, LinuxPc, PROBE, UNIT } from "../helpers/linux-pc.ts";
import { sam } from "../helpers/sam.ts";
import { saved } from "../helpers/saved.ts";
import { World } from "../helpers/world.ts";

const SSH = { SSH_CONNECTION: "10.0.0.2 50000 10.0.0.9 22" };
/** Sam's computer runs Ubuntu now, and has no Lunafold yet. */
function ubuntu(w = new World()): LinuxPc {
  const pc = new LinuxPc(sam(w));
  w.fs.files.delete(BIN);
  w.fs.writeSync("/etc/os-release", 'PRETTY_NAME="Ubuntu 24.04.3 LTS"\nNAME="Ubuntu"\nVERSION_ID="24.04"\n');
  return pc;
}
let pc: LinuxPc;
beforeEach(() => {
  pc = ubuntu();
});

describe("a Linux computer", () => {
  it.each([
    ["with a user manager, at its own screen", "linux", true, {}, true],
    ["with a user manager, over SSH", "linux-ssh", true, SSH, false],
    ["without one, over SSH", "linux-no-manager", false, SSH, false],
  ])("%s", (_, name, manager, env, browser) =>
    saved(name, async (w) => {
      const its = ubuntu(w);
      its.manager = () => manager;
      Object.assign(w.env, env);
      w.browserHere = browser;
      let before: boolean | undefined;
      const register = w.router.onSetupCode;
      w.router.onSetupCode = (d, code) => {
        before = its.runs || w.fs.text(UNIT) !== null || (w.fs.text(BASHRC) ?? "").includes(START_LINE);
        register(d, code);
      };
      expect(await w.run()).toBe(0);
      const first = w.text;
      expect(w.prompt.asked).toEqual([]);
      // Nothing starts it before somebody has a passkey.
      expect([before, its.runs]).toEqual([false, true]);
      expect(w.downloaded.some((url) => url.endsWith("linux-amd64.tar.gz"))).toBe(true);
      expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
      // One way to start it, never both.
      expect([w.fs.files.has(UNIT), w.state().startLine !== undefined]).toEqual([manager, !manager]);
      expect(w.launchdBootstraps).toBe(0);
      // The next run finds it as it is.
      const { length } = w.out;
      expect(await w.run()).toBe(0);
      expect(w.out.slice(length).filter((line) => !line.startsWith(".. "))).toEqual(["Lunafold 0.4.0", `ok Lunafold is set up here: ~/dev, ${w.hubUrl}`]);
      expect(its.runs).toBe(true);
      w.text = first;
    }));

  it("says nothing of a logout where the person has seen to it", async () => {
    pc.linger = "Linger=yes";
    Object.assign(pc.w.env, SSH);
    await pc.w.init();
    expect(pc.w.output()).not.toContain("enable-linger");
  });

  it("its key was deleted: no word of a Keychain", async () => {
    await pc.w.init();
    pc.w.keychain.clear();
    await expect(pc.w.init()).rejects.toMatchObject({
      code: "key_gone",
      why: "it was deleted.",
      hint: "`npx lunafold --recover` takes the hub back. Every other device then has to be connected again.",
    });
  });

  it.each([
    ["Windows", { platform: "win32", osRelease: "10.0.26100" }],
    ["Linux inside Windows", { platform: "linux", osRelease: "6.6.87.2-microsoft-standard-WSL2" }],
  ])("%s: one line, before anything is made or asked", async (what, sys) => {
    pc.sys = { ...pc.sys, ...sys };
    pc.w.fs.writes = [];
    await expect(pc.w.init()).rejects.toMatchObject({
      code: "unsupported_platform",
      message: `Lunafold does not set up ${what}. Use a Mac or a Linux computer.`,
    });
    expect([pc.w.out, pc.w.fs.writes, pc.w.calls, pc.w.exec.ran]).toEqual([[], [], [], []]);
  });

  it("a dry run starts nothing and writes nothing", async () => {
    pc.w.fs.writes = [];
    await pc.w.init(["--dry-run"]);
    expect(pc.w.status).toBe(0);
    expect(pc.w.fs.writes).toEqual([]);
    expect(pc.ran().filter((c) => c !== PROBE && !/is-active|^loginctl show-user|--json$/.test(c))).toEqual([]);
  });
});
