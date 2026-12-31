// What setup does for the stop and the start of a server (contracts/power.md): the secret that seals its start key, the
// word that this computer is on the server's own network, an update of a server that is off, and what stays after all.
import { describe, expect, it } from "vitest";
import { API_KEY, HOME, World } from "../helpers/world.ts";

const NAME = "LUNAFOLD_START_KEY_SECRET";
/** Sets up with a server that this computer reaches over SSH. */
const own = async (w = new World()): Promise<World> => {
  await w.init(["--own-host", "box"]);
  return w;
};
/** Every file on this computer and every line of the screen. */
const everywhere = (w: World): string => [...w.fs.files.values()].map((f) => new TextDecoder().decode(f.data)).join("\n") + w.output();
const sent = (w: World): (string | undefined)[] => w.cf.secretsFiles.map((f) => f.content[NAME]);

describe("the start key's secret", () => {
  it("is made at the first deploy, 32 random bytes, and is nowhere on this computer", async () => {
    const w = new World();
    await w.init();
    const secret = w.worker().secrets[NAME] ?? "";
    expect(secret).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(Buffer.from(secret, "base64url")).toHaveLength(32);
    expect(everywhere(w)).not.toContain(secret);
  });

  it("is never made a second time: not by a second run, an update or a recovery", async () => {
    const w = new World();
    await w.init();
    const secret = w.worker().secrets[NAME];
    await w.init();
    w.publish("1.2.4");
    await w.init();
    await w.init(["--recover"]);
    expect(w.worker().deploys).toBeGreaterThan(1);
    expect(w.worker().secrets[NAME]).toBe(secret);
    expect(sent(w).filter((s) => s !== undefined)).toEqual([secret]);
  });

  it("comes to an older hub with its next update, once", async () => {
    const w = new World();
    await w.init();
    delete w.worker().secrets[NAME];
    const others = { ...w.worker().secrets };
    w.publish("1.2.4");
    await w.init();
    const secret = w.worker().secrets[NAME];
    expect(secret).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(w.worker().secrets).toEqual({ ...others, [NAME]: secret });
    expect(everywhere(w)).not.toContain(secret);
    w.publish("1.2.5");
    await w.init();
    expect(w.worker().deploys).toBe(3);
    expect(w.worker().secrets[NAME]).toBe(secret);
  });

  it("stays when the run fails after the deploy, and when the upload was cut", async () => {
    for (const cut of [false, true]) {
      const w = new World();
      if (cut) w.cf.cutDeploys = 2;
      else w.fs.writeSync(`${HOME}/.lunafold/config.json`, "{", 0o600);
      await expect(w.init()).rejects.toMatchObject({ code: cut ? "wrangler_failed" : "config_invalid" });
      const secret = w.worker().secrets[NAME];
      expect(secret).toMatch(/^[A-Za-z0-9_-]{43}$/);
      if (!cut) w.fs.writeSync(`${HOME}/.lunafold/config.json`, "{}", 0o600);
      await w.init();
      expect(w.worker().secrets[NAME]).toBe(secret);
    }
  });
});

const look = (more: Record<string, string>): string =>
  Object.entries({ check: "1", home_ip: "192.168.1.20/24", home_gateway: "aa:bb:cc:dd:ee:01", at_home: "no", ...more, outcome: "docker_missing", end: "1" })
    .map(([k, v]) => `${k}=${v}\n`)
    .join("");

describe("the server's own network", () => {
  it.each<[string, string, string[], boolean]>([
    ["this computer is on it", look({}), ["192.168.1.20/24 aa:bb:cc:dd:ee:01"], true],
    ["it is another network", look({}), ["192.168.1.20/24 aa:bb:cc:dd:ee:99"], false],
    ["the server was told before", look({ at_home: "yes" }), ["192.168.1.20/24 aa:bb:cc:dd:ee:01"], false],
    ["ssh would have to ask", "", ["192.168.1.20/24 aa:bb:cc:dd:ee:01"], false],
  ])("%s", async (_what, there, networks, told) => {
    const w = new World();
    w.lookThere = there;
    for (const n of networks) w.atHome.add(n);
    await own(w);
    w.publish("1.2.4");
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts.map((s) => /^(printf .*)?lunafold_install --image '.*' --at-home/m.test(s.script))).toEqual([told, told]);
    // Before each of the two, and once it is online for its id.
    expect(w.sshLooks.map((l) => l.host)).toEqual(Array(3).fill("box"));
    for (const l of w.sshLooks) for (const secret of [API_KEY, ...(w.deployment()?.enrollmentCodes ?? [])]) expect(l.script).not.toContain(secret);
  });
});

describe("an update of a server that Lunafold stopped", () => {
  const installed = async (): Promise<World> => {
    const w = await own();
    w.publish("1.2.4");
    w.out.length = 0;
    return w;
  };

  it.each([
    ["off", "box is off."],
    ["not_started", "box is off."],
    ["stopping", "box is stopping."],
  ] as const)("%s: it is left alone, everything else goes on, and the next run brings the version", async (state, words) => {
    const w = await installed();
    w.router.ownPower = [state];
    await w.init();
    expect(w.sshScripts).toHaveLength(1);
    expect(w.worker().deploys).toBe(2);
    expect(w.output()).toContain(`${words} It gets this version the next time setup runs while it is on.`);
    w.router.ownPower = ["on"];
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
    expect(w.state().own).toMatchObject({ image: w.digests.image.reference, onlineAt: expect.any(Number) });
  });

  it("one that starts is waited for", async () => {
    const w = await installed();
    w.router.ownPower = ["starting", "starting", "on"];
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
  });

  it("one that never comes up is left alone after a while", async () => {
    const w = await installed();
    w.router.ownPower = ["starting"];
    await w.init();
    expect(w.sshScripts).toHaveLength(1);
    expect(w.output()).toContain("box is still starting. It gets this version the next time setup runs while it is on.");
  });

  it("says nothing of one that is off when there is nothing new for it", async () => {
    const w = await own();
    w.out.length = 0;
    w.router.ownPower = ["off"];
    await w.init();
    expect(w.sshScripts).toHaveLength(1);
    expect(w.output()).not.toContain("is off");
  });

  // Somebody switched it off by hand: nobody knows its power, and ssh does not reach it.
  it.each(["offline", "ready"] as const)("one that ssh does not reach stops an update only while the hub shows it online: %s", async (state) => {
    const w = await installed();
    const before = w.state().own as { image: string };
    w.router.ownMachineState = state;
    w.sshExit = 255;
    if (state === "ready") return expect(w.init()).rejects.toMatchObject({ code: "ssh_failed", message: "Could not connect to box over SSH (ssh exit 255)." });
    await w.init();
    expect(w.status).toBe(0);
    expect(w.output()).toContain("box does not answer over SSH. It gets this version the next time setup runs while it is on.");
    expect(w.output()).not.toContain("not online after");
    expect(w.state().own).toEqual(before);
    w.router.ownMachineState = "ready";
    w.sshExit = 0;
    await w.init();
    expect(w.state().own).toMatchObject({ image: w.digests.image.reference, onlineAt: expect.any(Number) });
  });
});

describe("a hub that is taken back while its server is off", () => {
  it("ends well without the server, says how it comes back, and the next run asks for no second recovery", async () => {
    const w = new World();
    w.agentLogin = () => false;
    await own(w);
    w.router.ownPower = ["off"];
    w.sshExit = 255;
    w.out.length = 0;
    await w.init(["--recover"]);
    expect(w.out).toContain(
      "! box does not answer over SSH, so it did not get its new key.\nOnce it is on, take it off with `lunafold remove`, then run `npx lunafold add box`.",
    );
    // All the rest is done, to the last lines, and nothing tries that server once more.
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    expect(w.state().lastLines).toBeUndefined();
    expect(w.agentLogins).toEqual(["box"]);

    w.out.length = 0;
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
    expect(w.out).toContain("! Your server is not set up yet. To go on with it, run `npx lunafold add box`.");
    expect(w.output()).not.toContain("--recover");
  });
});

describe("uninstall", () => {
  const A = "dev_01j000000000000000000000aa";
  const B = "dev_01j000000000000000000000bb";
  const C = "dev_01j000000000000000000000cc";

  it.each([[[]], [["--purge"]]])("names what stays on the server and at the providers (%j)", async (args) => {
    const w = await own();
    const book = { [A]: { plan: { provider: "aws" } }, [B]: { plan: { provider: "azure" } }, [C]: { plan: { provider: "home" } }, "x; rm": { plan: { provider: "aws" } } };
    w.fs.writeSync(`${HOME}/.lunafold/state/power.json`, JSON.stringify(book), 0o600);
    w.prompt.on(/^Remove /, true);
    await w.uninstall(args);
    const out = w.output();
    expect(out).toContain(`AWS → IAM → Users → lunafold-${A}`);
    expect(out).toContain(`each app whose name starts with lunafold-${B}-`);
    expect(out).toContain(`Roles → lunafold-${B}`);
    expect(out).not.toContain(C);
    expect(out).not.toContain("x; rm");
    // The host's own pieces go once the container is gone, and before their lines do.
    const back = out.indexOf('sh "$p" remove --name lunafold-machine');
    expect(back).toBeGreaterThan(out.indexOf("compose.yaml down"));
    expect(back).toBeLessThan(out.indexOf("docker volume rm"));
  });

  it.each<["aws" | "azure", string]>([
    ["aws", `AWS → IAM → Users → lunafold-${A}`],
    ["azure", `each app whose name starts with lunafold-${A}-`],
  ])("names a key at %s that another computer made, by the word of the hub", async (provider, line) => {
    const w = await own();
    w.router.ownPower = ["on"];
    const view = w.router.machineView();
    w.router.machineView = () => ({ ...view, deviceId: A, power: { ...view.power!, provider, key: "ready" } });
    w.fs.writeSync(`${HOME}/.lunafold/state/power.json`, "{", 0o600);
    w.prompt.on(/^Remove /, true);
    await w.uninstall(["--purge"]);
    expect(w.output()).toContain(line);
  });

  it.each([["{", "a broken file"], ["null", "an empty one"], [`{"${C}":{"plan":{"provider":"home"}}}`, "a server at home"]])("names no key with %s", async (text) => {
    const w = new World();
    await w.init();
    w.fs.writeSync(`${HOME}/.lunafold/state/power.json`, text, 0o600);
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).not.toContain("start key");
  });
});
