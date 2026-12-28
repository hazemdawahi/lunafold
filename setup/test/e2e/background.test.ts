// Setup as people get it: Lunafold runs no sessions of its own (config.md §3 and §7, D-1090), so no step, line, wait or
// question is about an agent. All other tests here run with the switch on. The texts are texts/off-*.txt.
import { readdirSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { LinuxPc } from "../helpers/linux-pc.ts";
import { at, CLAUDE_OUT, look, sam } from "../helpers/sam.ts";
import { saved, type Terminal } from "../helpers/saved.ts";
import { ACP_DIR, API_KEY, HOME, World } from "../helpers/world.ts";

const off = <W extends World>(w: W): W => {
  delete w.env.LUNAFOLD_SESSIONS;
  return w;
};
const nobody = (w: World) => void (w.router.onSetupCode = () => undefined);
const scene = (name: string, run: (t: Terminal) => Promise<unknown>) => saved(`off-${name}`, (t) => run(off(t)));

/** The hub got no sessions of our own, no agent was started, asked or installed, here or on a server, and the hooks are there all the same. */
function quiet(w: World): void {
  expect(w.worker().config.vars).not.toHaveProperty("LUNAFOLD_SESSIONS");
  expect(w.exec.ran.filter(({ cmd }) => /claude|codex/.test(cmd))).toEqual([]);
  expect([w.npmRuns, w.agentLogins, [...w.fs.files.keys()].filter((f) => f.startsWith(ACP_DIR))]).toEqual([[], [], []]);
  expect(w.prompt.asked).toEqual([]);
  expect(w.hooksInstalled).toBeGreaterThan(0);
  expect(w.state()).not.toHaveProperty("adapterVersionsInUse");
}

describe("the first run", () => {
  it("in this computer's browser: one Allow, one finger, and no key", () =>
    scene("usual", async (t) => {
      expect(await t.run()).toBe(0);
      quiet(t);
      expect(t.dashboards).toHaveLength(1);
      expect([t.screen.codes, t.screen.open]).toEqual([[], 0]);
    }));

  it.each<[string, (w: World) => void]>([
    ["is not here", (w) => void (w.firstLook = look([]))],
    ["is signed out", (w) => void (w.firstLook = look([CLAUDE_OUT]))],
    ["is too old", (w) => void (w.firstLook = look([{ ...CLAUDE_OUT, state: "too_old", minVersion: "2.1.327" }]))],
    ["could never be installed: npm went after Cloudflare's tool", (w) => void (w.npmOnPath = false)],
  ])("is the same where Claude Code %s", async (_, change) => {
    const [plain, w] = [await off(sam()).haveTool(), await off(sam()).haveTool()];
    change(w);
    await plain.init();
    await w.init();
    const words = (of: World) => of.out.join("\n").replace(/lunafold-[a-z0-9]{6}\b/g, "lunafold-x");
    expect(words(w)).toBe(words(plain));
    quiet(w);
  });

  it("asks for no part of an agent while Cloudflare's tool or npm fails", async () => {
    const w = off(sam());
    w.toolFails = 9;
    await expect(w.init()).rejects.toThrow();
    expect(w.output()).not.toContain("Claude Code's part");
  });

  it("with the phone: Enter", () =>
    scene("with-the-phone", async (t) => {
      let hub: Parameters<typeof t.router.onSetupCode>[0];
      t.router.onSetupCode = (d) => void (hub = d);
      t.screen.onWait = (words) => {
        if (words.startsWith("Waiting for you in the browser")) t.screen.press("enter");
        if (words.startsWith("Waiting for you to confirm")) t.router.register(hub, "iPhone", "Safari");
      };
      expect(await t.run()).toBe(0);
      quiet(t);
    }));

  it("over SSH: the code at once", () =>
    scene("ssh", async (t) => {
      new LinuxPc(t);
      t.fs.writeSync("/etc/os-release", 'PRETTY_NAME="Ubuntu 24.04.3 LTS"\nNAME="Ubuntu"\nVERSION_ID="24.04"\n');
      Object.assign(t.env, { SSH_CONNECTION: "10.0.0.2 50000 10.0.0.9 22" });
      t.browserHere = false;
      expect(await t.run()).toBe(0);
      quiet(t);
      expect([t.browserOpened, t.dashboards]).toEqual([[], []]);
    }));

  it("a browser that does not open", () =>
    scene("browser-does-not-open", async (t) => {
      t.browserWorks = false;
      expect(await t.run()).toBe(0);
      quiet(t);
    }));

  it("the link runs out", () =>
    scene("link-renewed", async (t) => {
      let links = 0;
      t.router.onSetupCode = (d) => void (++links === 2 && t.router.register(d, "iPhone", "Safari"));
      expect(await t.run()).toBe(0);
      quiet(t);
      expect(t.dashboards).toHaveLength(1);
    }));

  it("without a terminal, with an option: the page and the code", () =>
    scene("no-terminal", async (t) => {
      t.prompt.interactive = false;
      expect(await t.run("init", "--folder", "~/dev")).toBe(0);
      quiet(t);
    }));

  it("nobody confirms, and the same command goes on from there", () =>
    scene("nobody", async (t) => {
      const { onSetupCode } = t.router;
      nobody(t);
      expect(await t.run()).toBe(1);
      expect(t.loaded.size).toBe(0);
      const { text } = t;
      t.router.onSetupCode = onSetupCode;
      expect(await t.run()).toBe(0);
      quiet(t);
      expect([t.cf.workers.size, t.cf.buckets.size]).toEqual([1, 1]);
      t.text = text + t.text;
    }));

  it("on Linux with no way to confirm", () =>
    scene("no-way", async (t) => {
      new LinuxPc(t);
      t.fs.writeSync("/etc/os-release", 'PRETTY_NAME="Ubuntu 24.04.3 LTS"\nNAME="Ubuntu"\nVERSION_ID="24.04"\n');
      nobody(t);
      expect(await t.run()).toBe(1);
      expect(t.hooksInstalled).toBe(1);
    }));

  it("Ctrl-C at the dashboard, and the same command goes on", () =>
    scene("cut", async (t) => {
      const { onSetupCode } = t.router;
      nobody(t);
      await t.cut(/^Waiting for you in the browser/);
      const { text } = t;
      t.router.onSetupCode = onSetupCode;
      expect(await t.run()).toBe(0);
      quiet(t);
      t.text = text + t.text;
    }));

  it("the page was used after the cut: the hub has a passkey, so the next run opens nothing", () =>
    scene("confirmed-since", async (t) => {
      nobody(t);
      await t.cut(/^Waiting for you in the browser/);
      const hub = t.deployment();
      if (hub === undefined) throw new Error("no hub");
      t.router.register(hub, "MacBook Pro", "Safari");
      const opened = t.dashboards.length;
      expect(await t.run()).toBe(0);
      expect([t.dashboards.length, t.screen.codes]).toEqual([opened, []]);
      quiet(t);
    }));
});

describe("a computer that is set up", () => {
  it("one line, and the hooks once more", () =>
    scene("set-up", async (t) => {
      await t.run();
      const looks = t.looks.length;
      t.firstLook = look([CLAUDE_OUT]);
      expect(await t.run()).toBe(0);
      expect(t.hooksInstalled).toBe(2);
      // It asks nobody about an agent, not even whether one is there.
      expect(t.looks.slice(looks).filter((asked) => asked.startsWith("--cwd"))).toEqual([]);
      quiet(t);
    }));

  it("a newer version", () =>
    scene("update", async (t) => {
      await t.run();
      t.publish("0.5.0");
      expect(await t.run()).toBe(0);
      expect(t.hooksInstalled).toBe(2);
      quiet(t);
    }));

  it("cut in its last seconds: the next run says the last lines", () =>
    scene("last-lines", async (t) => {
      await t.cut(/^Waiting for your hub to see/);
      expect(await t.run()).toBe(0);
      expect(t.text).toContain("Full moon: setup is done.");
      quiet(t);
    }));

  it("--recover: the dashboard again, and the old passkeys are gone", () =>
    scene("recover", async (t) => {
      await t.run();
      const before = t.deployment()?.passkeys.map((p) => p.passkeyId);
      expect(await t.run("init", "--recover")).toBe(0);
      expect(t.deployment()?.passkeys).toHaveLength(1);
      expect(t.deployment()?.passkeys.map((p) => p.passkeyId)).not.toEqual(before);
      quiet(t);
    }));

  it.each<[string, (t: Terminal) => void]>([
    ["hooks-missing", (t) => void (t.hooksFailures = 9)],
    ["not-seen", (t) => void (t.online = () => false)],
    ["folder-gone", (t) => [...t.fs.dirs.keys()].filter((dir) => `${dir}/`.startsWith(`${HOME}/dev/`)).forEach((dir) => t.fs.dirs.delete(dir))],
  ])("what is still named when it is missing: %s", (name, breaks) =>
    scene(name, async (t) => {
      await t.run();
      breaks(t);
      expect(await t.run()).toBe(0);
    }));
});

describe("an own server that init looks after", () => {
  it("is set up and updated without a question about Claude, and gets no key", async () => {
    const w = off(sam());
    await w.init(["--own-host", "box"]);
    expect(w.status).toBe(0);
    expect(w.sshScripts).toHaveLength(1);
    quiet(w);
    w.publish("1.3.0");
    await w.init();
    expect(w.status).toBe(0);
    expect(w.sshScripts).toHaveLength(2);
    quiet(w);
    expect(JSON.stringify(w.sshScripts)).not.toContain(API_KEY);
    expect(w.state()).not.toHaveProperty("credential");
    expect(w.state().own).not.toHaveProperty("signIn");
    expect(w.output()).not.toMatch(/Claude(?! Code)/);
  });

  it("is taken away with commands that it knows: none is about an agent", async () => {
    const w = off(sam());
    await w.init(["--own-host", "box"]);
    w.out.length = 0;
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).toContain("  on the Linux machine, stop and remove the container:");
    expect(w.output()).not.toMatch(/agent logout|sign out of|a sign-in/);
  });
});

describe("a line for the server, pasted there", () => {
  it("says nothing of Claude", async () => {
    const w = off(sam());
    await w.init(["--own-one-liner"]);
    expect(w.status).toBe(0);
    expect(w.out).toContain("Run this on your Linux machine:");
    expect(w.prompt.asked).toEqual(["Press Enter after the command has finished on the machine."]);
  });
});

describe("the words", () => {
  it("of the dashboard are those with sessions of our own", async () => {
    const [on, without] = [sam(), off(sam())];
    await on.init();
    await without.init();
    const step = (w: World) => {
      const lines = w.out.map((line) => line.replace(/lunafold-[a-z0-9]{6}\b/g, "lunafold-x"));
      return lines.slice(lines.indexOf("== 2 of 2 Your dashboard"), lines.indexOf("(full) setup is done.") + 2).filter((line) => !line.includes("Claude Code's part"));
    };
    expect(step(on).length).toBeGreaterThan(5);
    expect(step(without)).toEqual(step(on));
    expect(on.out.at(-1)).toBe("Next: type `claude` here and ask something. Your dashboard shows the reply.");
    expect(without.out.at(-1)).toBe("Next: work in ~/dev as always. It syncs by itself.");
    expect(at("~/dev")).toBe(`${HOME}/dev`);
  });

  const dir = new URL("texts/", import.meta.url);
  const texts = readdirSync(dir).filter((name) => name.startsWith("off-"));
  it("are saved", () => expect(texts.length).toBeGreaterThanOrEqual(30));
  it.each(texts)("%s: nothing of an agent but its hooks, no session and no reply", (name) => {
    const words = readFileSync(new URL(name, dir), "utf8").replace(/https:\/\/\S+/g, "").replace(/\s+/g, " ");
    expect(words.replaceAll("hooks for Claude Code", "hooks")).not.toMatch(/\bclaude|codex|\bagents?\b|\bsessions?\b|\breply\b|\bnpm\b/i);
    // An account at Cloudflare is the only sign-in. Only a code names the phone, and on Linux the words about what can confirm.
    expect(words.replace(/Your browser opens now: sign in[^.]*\.|Signed in: Sam's Account|the Cloudflare sign-in it made/g, "")).not.toMatch(/\bsign(?:ed)?[ -]in\b/i);
    expect(words.replace(/scan (?:it|this) with your phone|Your phone is connected|every phone, browser|\ba phone, a security key/gi, "")).not.toMatch(/\bphone/i);
  });
});
