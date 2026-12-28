import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { API_KEY, CLAUDE_TOKEN, HOME, INSTALL_SH, TMP, World, freshFlyAnswers } from "../helpers/world.ts";

const vars = (w: World) => w.worker().config.vars as Record<string, string>;
/** What was asked about Cloudflare. */
const askedCloudflare = (w: World) => w.prompt.asked.filter((q) => /Cloudflare|wrangler|Worker|domain|R2|bucket/i.test(q));

/** A server that is set up with a line to paste there. */
const LINE = ["--machine", "own", "--own-one-liner"];

describe("plans", () => {
  it("Cloudflare Free and Fly Free: no Paid limits, 5 GB volume, FLY_PLAN free, no Cloudflare spend-limit step", async () => {
    const w = freshFlyAnswers(new World());
    w.prompt.on(/Which Fly plan/, "free");
    await w.init();
    expect(askedCloudflare(w)).toEqual([]);
    expect(w.state().cloudflare).toMatchObject({ plan: "free" });
    expect(w.worker().config.limits).toBeUndefined();
    expect(vars(w).LUNAFOLD_PLAN).toBe("free");
    expect(vars(w).FLY_PLAN).toBe("free");
    expect(w.flyApp().app.volumes[0]?.sizeGb).toBe(5);
    expect(w.output()).not.toContain("Workers Paid");
    expect(w.output()).toContain("Fly stops every machine after 5 minutes");
    const cfg = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "");
    expect(cfg.plan).toBe("free");
  });

  it("--plan paid is kept, and one line at the end names the page for a spending limit: nothing is asked", async () => {
    const w = freshFlyAnswers(new World());
    await w.init(["--plan", "paid"]);
    expect(askedCloudflare(w)).toEqual([]);
    expect(w.prompt.asked).toContain("Have you set a Fly spend alert?");
    expect(w.out.at(-1)).toBe("Workers Paid bills by use. Set a limit for it:\nhttps://developers.cloudflare.com/billing/manage/spend-management/");
    expect(w.state().cloudflare).toMatchObject({ plan: "paid" });
    expect(vars(w).LUNAFOLD_PLAN).toBe("paid");
    // The next run keeps it.
    await w.init();
    expect(vars(w).LUNAFOLD_PLAN).toBe("paid");
    expect(w.cf.deployCalls).toHaveLength(1);
  });
});

describe("own Linux machine", () => {
  it("over SSH: enrollment code and API key in the stdin script, never in the one-liner or on disk", async () => {
    const w = new World();
    w.prompt.on(/^Sign in to Claude on /, API_KEY);
    await w.init(["--own-host", "me@box.example.com"]);
    expect(w.sshScripts).toHaveLength(1);
    const { host, script } = w.sshScripts[0] ?? { host: "", script: "" };
    expect(host).toBe("me@box.example.com");
    const code = w.deployment()?.enrollmentCodes[0];
    // machine.md §6: the packaged install.sh verbatim, then the secrets through printf into lunafold_install (D-359). The
    // key has no date: install.sh takes it from the server's clock.
    expect(script).toBe(
      `LUNAFOLD_INSTALL_DEFER=1\n${INSTALL_SH}printf '%s\\n' 'LUNAFOLD_ROUTER_URL=${w.hubUrl}' 'LUNAFOLD_ENROLL_CODE=${code}' ` +
        `'ANTHROPIC_API_KEY=${API_KEY}' | lunafold_install --image '${w.digests.image.reference}' --env-stdin\n`,
    );
    execFileSync("sh", ["-n"], { input: script });
    expect(vars(w).LUNAFOLD_MACHINE_PROVIDER).toBe("own");
    expect(vars(w).LUNAFOLD_MACHINE_IMAGE).toBe(w.digests.image.reference);
    expect(vars(w).FLY_APP_NAME).toBeUndefined();
    expect((w.state().own as Record<string, unknown>).image).toBe(w.digests.image.reference);
    expect(w.worker().config.secrets).toEqual({ required: ["LUNAFOLD_BOOTSTRAP_SHA256"] });
    expect(w.deployment()?.bootstraps[0]?.machine).toEqual({ provider: "own", name: "Own machine" });
    expect(w.output()).toContain("bills every token");
    expect(w.fs.allText()).not.toContain("sk-ant-api03");
    expect(w.output()).not.toContain("sk-ant-api03");
    expect(w.fly.calls).toHaveLength(0);
    // A server with a key signs in to nothing, now or at an update.
    w.publish("1.2.4");
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
    expect(w.agentLogins).toEqual([]);
    expect(w.prompt.asked.filter((q) => /claude/i.test(q))).toEqual([expect.stringMatching(/^Sign in to Claude on box\.example\.com\.\n/)]);
  });

  // D-356: a server that enrolls before the router knows this Mac's home runs its agents in another one until its next
  // start, away from a login made in between.
  it("installs the server after the daemon of this Mac runs", async () => {
    const w = new World();
    let daemonFirst = false;
    w.onSsh = () => {
      daemonFirst = w.loaded.has("com.github.hazemdawahi.lunafold") && w.fs.text(`${HOME}/.lunafold/config.json`) !== null && w.keychain.has("device-token");
    };
    await w.init(["--own-host", "box"]);
    expect(w.sshScripts).toHaveLength(1);
    expect(daemonFirst).toBe(true);
  });

  it("with the one-liner: router URL and enrollment code only; the credential is asked on the host", async () => {
    const w = new World();
    await w.init(LINE);
    const line = w.out.find((l) => l.startsWith("f=$(mktemp)")) ?? "";
    const code = w.deployment()?.enrollmentCodes[0] ?? "none";
    const sha = createHash("sha256").update(INSTALL_SH).digest("hex");
    expect(line).toBe(
      `f=$(mktemp) && curl -fsSL https://raw.githubusercontent.com/hazemdawahi/lunafold/v1.2.3/deploy/install.sh -o "$f" && ` +
        `if [ "$(sha256sum "$f" | cut -d' ' -f1)" = "${sha}" ]; then sh "$f" --router-url ${w.hubUrl} ` +
        `--enroll-code ${code} --image '${w.digests.image.reference}'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`,
    );
    expect(line).not.toContain("sk-ant-");
    execFileSync("sh", ["-n", "-c", line]);
    expect(w.prompt.asked.some((q) => /sign in to Claude/i.test(q))).toBe(false);
    expect(w.agentLogins).toEqual([]);
    expect(w.prompt.asked).toContain("Press Enter after the command has finished on the machine.");
    expect(w.state().done).toMatchObject({ machineSecrets: expect.any(Number) });
  });

  it("stops with a clear error when the SSH install fails, then names the add, and --recover holds a key to finish it too", async () => {
    const w = new World();
    w.sshExit = 4;
    await expect(w.init(["--own-host", "box"])).rejects.toMatchObject({ code: "ssh_failed" });
    w.sshExit = 0;
    // The computer and the phone are there: the next run says what the server needs, and signs nobody out for it.
    await w.init();
    expect(w.sshScripts).toHaveLength(1);
    expect(w.out).toContain("! Your server is not set up yet. To go on with it, run `npx lunafold add box`.");
    // The code of the first run died with it: a recovery mints a new one.
    await w.init(["--recover"]);
    const d = w.deployment();
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts[1]?.script).toContain(`LUNAFOLD_ENROLL_CODE=${d?.enrollmentCodes.at(-1)}`);
    expect(d?.bootstraps.at(-1)?.recover).toBe(true);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
  });

  it("tells an SSH connection that failed (ssh's own exit 255) from an installer that failed", async () => {
    const stopped = async (exit: number): Promise<unknown> => {
      const w = new World();
      w.sshExit = exit;
      return w.init(["--own-host", "me@box"]).then(
        () => null,
        (e: unknown) => e,
      );
    };
    expect(await stopped(255)).toMatchObject({
      code: "ssh_failed",
      message: "Could not connect to me@box over SSH (ssh exit 255).",
      hint: "ssh's own message is above. Check that `ssh me@box true` works from this Mac, then re-run setup.",
    });
    expect(await stopped(1)).toMatchObject({
      code: "ssh_failed",
      message: "Installing on me@box failed (exit 1).",
      hint: "Fix the problem shown above and re-run setup; it continues from here.",
    });
  });

  // D-339: setup says the machine is installed only once the router shows it online.
  const BOX = ["--own-host", "me@box"];

  it("says the machine is installed only once the router shows it online", async () => {
    const w = new World();
    w.router.ownMachineState = "not_configured";
    let reads = 0;
    const view = w.router.machineView.bind(w.router);
    w.router.machineView = () => {
      if (++reads === 4) w.router.ownMachineState = "ready"; // the runner enrolls a few seconds after install.sh
      return view();
    };
    const t0 = w.t;
    await w.init(BOX);
    // One read before the install (no runner to replace), then until the router shows the machine ready, one before Claude's
    // sign-in, which leaves a server that is off alone; the end reads it too.
    expect(reads).toBe(6);
    expect(w.t - t0).toBeLessThan(DEFAULTS.wsCloseGraceMs);
    expect(w.out).toContain("ok Own machine installed and online.");
    expect(w.output()).not.toContain("Own machine installed.\n");
    expect((w.state().own as Record<string, unknown>).onlineAt).toEqual(expect.any(Number));
  });

  it("a machine that does not come online: setup waits setupOwnMachineOnlineMs, says what is wrong and the one thing to do", async () => {
    const w = new World();
    w.router.ownMachineState = "not_configured";
    const t0 = w.t;
    await w.init(BOX);
    const out = w.output();
    expect(out).not.toContain("Own machine installed");
    expect(out).toContain("! The machine on me@box is not online after 2 minutes: the router has not seen it enroll.");
    expect(out).toContain(
      "The one thing to do: on the server, run `docker logs --tail 20 lunafold-machine` (`sudo docker logs ...` when your user may not use Docker) " +
        `and fix what its last lines say. Most often the server cannot reach ${w.hubUrl} over HTTPS (port 443 out).`,
    );
    expect(out).toMatch(/It comes online by itself once it can \(its enrollment code works until .+\); `npx lunafold init` looks again\./);
    expect(w.t - t0).toBeGreaterThanOrEqual(DEFAULTS.setupOwnMachineOnlineMs);
    expect((w.state().own as Record<string, unknown>).onlineAt).toBeUndefined();
    // The next run installs nothing and looks again, through the lunafold CLI (that run has no admin token).
    w.router.ownMachineState = "ready";
    const scripts = w.sshScripts.length;
    await w.init();
    expect(w.sshScripts).toHaveLength(scripts);
    expect(w.out).toContain("ok Own machine online.");
    expect((w.state().own as Record<string, unknown>).onlineAt).toEqual(expect.any(Number));
  });

  // values.md §3.3: .env values are sealed for a key that this computer read itself.
  it("reads the key of a server over SSH once it is online, after an update too, and goes on without it", async () => {
    const w = new World();
    w.router.ownMachineState = "not_configured";
    await w.init(BOX);
    expect(w.valuesTrusted).toEqual([]);
    w.router.ownMachineState = "ready";
    await w.init();
    expect(w.valuesTrusted).toEqual(["me@box"]);
    await w.init(); // up to date
    expect(w.valuesTrusted).toEqual(["me@box"]);
    expect(w.output()).not.toContain("could not read the key");
    w.publish("1.2.4");
    w.valuesTrust = false;
    await w.init();
    expect(w.valuesTrusted).toEqual(["me@box", "me@box"]);
    expect(w.output()).toContain(
      "This computer could not read the key of box, which it seals your .env values for. To try again: `lunafold values trust --ssh me@box`.",
    );
    expect(w.status).toBe(0);
  });

  it("reads no key where the owner ran the line himself", async () => {
    const w = new World();
    await w.init(LINE);
    expect(w.out).toContain("ok Own machine installed and online.");
    expect(w.valuesTrusted).toEqual([]);
    expect(w.dataWays).toEqual([]);
  });

  // data-moves.md §10
  const STAY = "Big files stay on the computer they are on: this server is reached through another one.";
  const server = (w: World) => `me@box ${(w.state().own as { deviceId: string }).deviceId}`;
  it("opens the way for big files once a server is online, after an update too, and asks nothing for it", async () => {
    const w = new World();
    w.router.ownMachineState = "not_configured";
    await w.init(BOX);
    expect(w.dataWays).toEqual([]);
    w.router.ownMachineState = "ready";
    const asked = w.prompt.asked.length;
    await w.init();
    expect(w.dataWays).toEqual([server(w)]);
    await w.init(); // up to date
    expect(w.dataWays).toHaveLength(1);
    w.publish("1.2.4");
    await w.init();
    expect(w.dataWays).toEqual([server(w), server(w)]);
    expect(w.prompt.asked).toHaveLength(asked);
    expect(w.output()).not.toMatch(/big files/i);
  });

  it("gives a server from before its key at the next init", async () => {
    const w = new World();
    w.dataWay = "older";
    await w.init(BOX);
    w.dataWay = "";
    await w.init();
    await w.init();
    expect(w.dataWays).toHaveLength(2);
    expect(w.sshScripts).toHaveLength(1);
  });

  it("says once that a server behind another one has no way, and no other reason stops or says anything", async () => {
    for (const why of ["jump", "older", "unreached", "failed"]) {
      const w = new World();
      w.dataWay = why;
      await w.init(BOX);
      await w.init();
      expect(w.status, why).toBe(0);
      expect(w.output().split(STAY), why).toHaveLength(why === "jump" ? 2 : 1);
      expect(w.output(), why).toContain("ok Own machine installed and online.");
    }
  });

  it("uninstall takes the key off the server, and names the line where nobody reached it", async () => {
    const line = "delete the line that ends with lunafold-data:dev_1 from ~/.ssh/authorized_keys there.";
    for (const [left, says] of [
      [[], ""],
      [[{ host: "me@box", line: "lunafold-data:dev_1" }, { host: "ssh://sam@203.0.113.7:22", line: "lunafold-data:dev_1" }], line],
      [null, "delete the line with lunafold-data: from ~/.ssh/authorized_keys there."],
    ] as const) {
      const w = new World();
      await w.init(BOX);
      w.prompt.on(/^Remove /, true);
      w.dataWaysLeft = left as World["dataWaysLeft"];
      await w.uninstall();
      expect(w.dataWaysClosed).toEqual(["me@box dev_ownmachine"]);
      expect(w.status).toBe(0);
      if (says === "") expect(w.output()).not.toContain("authorized_keys");
      else expect(w.output()).toContain(says);
      if (left?.length === 2) for (const name of ["is still on box,", "is still on 203.0.113.7,"]) expect(w.output()).toContain(name);
      if (left === null) expect(w.fs.isDir(`${HOME}/.lunafold/secrets/data`)).toBe(false);
    }
    // Without a way there is nothing to take away.
    const none = new World();
    await none.init(LINE);
    none.prompt.on(/^Remove /, true);
    await none.uninstall();
    expect(none.dataWaysClosed).toEqual([]);
  });

  it("the pasted line that leaves no machine: the one thing to do is to fix what it said and run it again", async () => {
    const w = new World();
    w.router.ownMachineState = "not_configured";
    await w.init(LINE);
    const out = w.output();
    expect(out).not.toContain("Own machine installed");
    expect(out).toContain("! The machine is not online after 2 minutes: the router has not seen it enroll.");
    expect(out).toContain("The one thing to do: if the line you ran on the server stopped with an error, fix what it said and run the line again;");
  });

  it("after an update only the new runner counts: a ready inside the old runner's wsCloseGraceMs does not", async () => {
    const w = new World();
    await w.init(BOX);
    w.publish("1.2.4");
    const t0 = w.t;
    await w.init();
    expect(w.t - t0).toBeGreaterThanOrEqual(DEFAULTS.wsCloseGraceMs);
    expect(w.out).toContain(`ok Own machine updated to ${w.digests.image.reference} and online.`);
    // An update whose runner never connects: the router shows the machine offline once the old one's grace is over.
    w.publish("1.2.5");
    w.router.ownMachineState = "offline";
    await w.init();
    expect(w.output()).not.toContain("Own machine updated to " + w.digests.image.reference);
    expect(w.output()).toContain("! The machine on me@box is not online after 2 minutes: the router shows it offline.");
    expect((w.state().own as Record<string, unknown>).onlineAt).toBeUndefined();
  });

  it("a new release updates the machine over SSH with only --image, no secrets (S-3)", async () => {
    const w = new World();
    await w.init(["--own-host", "box"]);
    w.publish("1.2.4");
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts[1]).toEqual({ host: "box", script: `LUNAFOLD_INSTALL_DEFER=1\n${INSTALL_SH}lunafold_install --image '${w.digests.image.reference}'\n` });
    expect(w.digests.image.reference).toMatch(/:1\.2\.4@sha256:/);
    expect((w.state().own as Record<string, unknown>).image).toBe(w.digests.image.reference);
    expect(vars(w).LUNAFOLD_MACHINE_IMAGE).toBe(w.digests.image.reference);
    // Up to date: nothing is streamed again.
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
  });

  it("a new release prints the update one-liner with only --image and waits for the owner", async () => {
    const w = new World();
    await w.init(LINE);
    w.publish("1.2.4");
    const lines = w.out.length;
    const pauses = w.prompt.asked.filter((q) => q.startsWith("Press Enter after the command")).length;
    await w.init();
    const line = w.out.slice(lines).find((l) => l.startsWith("f=$(mktemp)")) ?? "";
    expect(line).toContain("/v1.2.4/deploy/install.sh");
    expect(line).toContain(`then sh "$f" --image '${w.digests.image.reference}'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`);
    expect(line).not.toContain("--enroll-code");
    expect(w.prompt.asked.filter((q) => q.startsWith("Press Enter after the command"))).toHaveLength(pauses + 1);
    expect((w.state().own as Record<string, unknown>).image).toBe(w.digests.image.reference);
  });
});

// D-355: Claude signs in on a server through its own flow, with the installed lunafold on this terminal.
describe("Claude's own sign-in on a server over SSH", () => {
  const command = "`lunafold agent login claude --on me@build-box`";
  const OWN = ["--own-host", "me@build-box"];
  const signIn = (w: World) => (w.state().own as Record<string, unknown>).signIn;
  /** The state of a server whose token an earlier setup took: that setup recorded the kind and the time. */
  const pastedToken = async (): Promise<World> => {
    const w = new World();
    w.prompt.on(/^Sign in to Claude on /, API_KEY);
    await w.init(OWN);
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...w.state(), credential: { kind: "oauth", setAt: 1 } }), 0o600);
    w.publish("1.2.4");
    return w;
  };
  const question = "build-box still uses the Claude token you pasted. Sign in to Claude there now, with your plan?";

  it("Enter is the owner's Claude plan: no credential goes to the server, and the sign-in opens once the phone is connected", async () => {
    const w = new World();
    let phone: unknown;
    w.agentLogin = () => {
      phone = (w.state().done as Record<string, unknown>).passkey;
      return true;
    };
    await w.init(OWN);
    // Three short lines, as install.sh asks on the server.
    expect(w.prompt.asked).toContain(
      "Sign in to Claude on build-box.\nPress Enter to use your Claude plan: Claude's own sign-in opens at the end.\nOr paste an Anthropic API key (it stays hidden)",
    );
    expect(w.sshScripts[0]?.script).not.toContain("sk-ant-api03");
    expect(w.sshScripts[0]?.script.split("\n").at(-2)).toMatch(/^printf '%s\\n' 'LUNAFOLD_ROUTER_URL=\S+' 'LUNAFOLD_ENROLL_CODE=\S+' \| lunafold_install /);
    // He chose his plan just now, so a key that the server may still have does not count (no --if-needed).
    expect(w.agentLogins).toEqual(["me@build-box"]);
    expect(phone).toEqual(expect.any(Number));
    expect(signIn(w)).toBe("confirmed");
    expect(w.state().credential).toBeUndefined();
    expect(w.output()).not.toContain("Sign in later");
    // Nothing more until the server gets a new container, whose login is looked at again: then a key he set later stays.
    await w.init();
    expect(w.agentLogins).toHaveLength(1);
    w.publish("1.2.4");
    await w.init();
    expect(w.agentLogins).toEqual(["me@build-box", "me@build-box --if-needed"]);
    expect(signIn(w)).toBe("confirmed");
    expect(w.prompt.asked.filter((q) => /claude/i.test(q))).toHaveLength(1);
  });

  it("a sign-in that does not happen fails nothing: the end names the command, and the next run offers it again", async () => {
    const w = new World();
    w.agentLogin = () => false;
    await w.init(OWN);
    expect(w.status).toBe(0);
    expect(w.out).toContain(`Claude is not signed in on build-box yet. Sign in later: ${command}`);
    expect(w.out.filter((l) => l.includes(command))).toHaveLength(1);
    expect(signIn(w)).toBe("wanted");
    w.agentLogin = () => true;
    const lines = w.out.length;
    await w.init();
    expect(w.sshScripts).toHaveLength(1);
    expect(w.agentLogins).toEqual(["me@build-box", "me@build-box --if-needed"]);
    expect(signIn(w)).toBe("confirmed");
    expect(w.out.slice(lines).join("\n")).not.toContain("Sign in later");
  });

  it("a server that is not online is not waited for again: the end names the command, and the next run signs it in", async () => {
    const w = new World();
    w.router.ownMachineState = "offline";
    await w.init(OWN);
    expect(w.agentLogins).toEqual([]);
    expect(w.out).toContain(`Claude is not signed in on build-box yet. Sign in later: ${command}`);
    w.router.ownMachineState = "ready";
    await w.init();
    expect(w.agentLogins).toEqual(["me@build-box --if-needed"]);
    expect(signIn(w)).toBe("confirmed");
  });

  it("a server that came online while the phone was connected signs in at once", async () => {
    const w = new World();
    w.router.ownMachineState = "offline";
    const register = w.router.onSetupCode;
    w.router.onSetupCode = (d, code) => {
      w.router.ownMachineState = "ready";
      register(d, code);
    };
    await w.init(OWN);
    expect(w.agentLogins).toEqual(["me@build-box"]);
  });

  it("a pasted token: the update keeps it, then one question; yes signs in, and only then the record of the token goes", async () => {
    const w = await pastedToken();
    let before: unknown;
    w.agentLogin = () => {
      before = w.state().credential;
      return true;
    };
    await w.init();
    expect(w.sshScripts[1]?.script.endsWith(`lunafold_install --image '${w.digests.image.reference}'\n`)).toBe(true);
    expect(w.prompt.asked.filter((q) => q === question)).toHaveLength(1);
    expect(before).toEqual({ kind: "oauth", setAt: 1 });
    expect(w.state().credential).toBeUndefined();
    expect(signIn(w)).toBe("confirmed");
    await w.init();
    expect(w.prompt.asked.filter((q) => q === question)).toHaveLength(1);
    expect(w.agentLogins).toHaveLength(1);
  });

  it("a pasted token: after no, or a sign-in that did not happen, the server keeps it and the next run asks again", async () => {
    const w = await pastedToken();
    w.prompt.on(/still uses the Claude token/, false, 1);
    await w.init();
    expect(w.agentLogins).toEqual([]);
    expect(w.out).toContain(`To sign it in later, run ${command}.`);
    expect(w.output()).not.toContain("Sign in later");
    w.agentLogin = () => false;
    await w.init();
    expect(w.agentLogins).toHaveLength(1);
    expect(w.out).toContain(`Claude is not signed in on build-box yet. Sign in later: ${command}`);
    expect(w.state().credential).toEqual({ kind: "oauth", setAt: 1 });
    expect(signIn(w)).toBeUndefined();
    await w.init();
    expect(w.prompt.asked.filter((q) => q === question)).toHaveLength(3);
  });

  it("a pasted token is no question where nobody can answer, nor while the server is not online", async () => {
    const w = await pastedToken();
    w.prompt.interactive = false;
    await w.init();
    w.prompt.interactive = true;
    w.publish("1.2.5");
    w.router.ownMachineState = "offline";
    await w.init();
    expect(w.prompt.asked).not.toContain(question);
    expect(w.agentLogins).toEqual([]);
    expect(w.state().credential).toEqual({ kind: "oauth", setAt: 1 });
  });

  const asks = (w: World) => w.prompt.asked.filter((q) => q.startsWith("Sign in to Claude on ")).length;
  /** The last line of an install without a new credential: install.sh gets the address and a code, and nothing else. */
  const noCredential = /^printf '%s\\n' 'LUNAFOLD_ROUTER_URL=\S+' 'LUNAFOLD_ENROLL_CODE=\S+' \| lunafold_install /;

  it("init --recover does not ask again: the server keeps the plan's login, or its key", async () => {
    const w = new World();
    await w.init(OWN);
    await w.init(["--recover"]);
    expect(asks(w)).toBe(1);
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts[1]?.script.split("\n").at(-2)).toMatch(noCredential);
    // The new container's login is looked at again, and one that is there counts: no second sign-in.
    expect(w.agentLogins).toEqual(["me@build-box", "me@build-box --if-needed"]);
    expect(signIn(w)).toBe("confirmed");

    const key = new World();
    key.prompt.on(/^Sign in to Claude on /, API_KEY);
    await key.init(OWN);
    await key.init(["--recover"]);
    expect(asks(key)).toBe(1);
    // install.sh keeps the key that the server has: none travels again.
    expect(key.sshScripts).toHaveLength(2);
    expect(key.sshScripts[1]?.script.split("\n").at(-2)).toMatch(noCredential);
    expect(key.state().credential).toMatchObject({ kind: "api_key" });
    expect(key.agentLogins).toEqual([]);
  });

  it("another server is asked about: the key of the first one says nothing about it", async () => {
    const w = new World();
    w.prompt.on(/^Sign in to Claude on /, API_KEY, 1);
    await w.init(OWN);
    // The owner removed the first server.
    for (const d of w.deployment()?.devices ?? []) if (d.kind === "machine") d.revoked = true;
    await w.init(["--recover", "--own-host", "me@new-box"]);
    expect(w.prompt.asked.filter((q) => /claude/i.test(q)).map((q) => q.split("\n")[0])).toEqual([
      "Sign in to Claude on build-box.",
      "Sign in to Claude on new-box.",
    ]);
    expect(w.agentLogins).toEqual(["me@new-box"]);
    expect(signIn(w)).toBe("confirmed");
    expect(w.state().credential).toBeUndefined();
  });

  it("Enter is kept: after an install that failed, the recovery that finishes it does not ask again and still signs in", async () => {
    const w = new World();
    w.sshExit = 1;
    await expect(w.init(OWN)).rejects.toThrow("Installing on me@build-box failed (exit 1).");
    expect(signIn(w)).toBe("wanted");
    w.sshExit = 0;
    await w.init(["--recover"]);
    expect(asks(w)).toBe(1);
    expect(w.agentLogins).toEqual(["me@build-box --if-needed"]);
    expect(signIn(w)).toBe("confirmed");
  });

  it("a dry run takes Enter, sends no key and says what it would open", async () => {
    const w = new World();
    await w.init(["--dry-run", "--own-host", "me@build-box"]);
    expect(w.output()).toMatch(/\[dry run\] Sign in to Claude on build-box\.\n.*\n.* → \(Enter\)\n/);
    expect(w.output()).toContain("[dry run] would run `lunafold agent login claude --on me@build-box`");
    expect(w.output()).not.toContain("Sign in later");
    expect(w.sshScripts.length + w.agentLogins.length).toBe(0);
  });

  it("the question takes an API key and nothing else, on an own server and for Fly", async () => {
    for (const bad of [CLAUDE_TOKEN, "sk-ant-admin01-not-a-real-key-000000", "sk-ant-api03-short", "sk-ant-api03-with a space-000000"]) {
      const w = new World();
      w.prompt.on(/^Sign in to Claude on /, bad);
      const reason = bad === CLAUDE_TOKEN ? "Anthropic does not let other programs collect or store one" : "one starts with sk-ant-api";
      await expect(w.init(OWN)).rejects.toThrow(reason);
      expect(w.sshScripts).toHaveLength(0);
      const fly = freshFlyAnswers(new World());
      fly.prompt.on(/^Paste an Anthropic API key/, bad);
      await expect(fly.init()).rejects.toThrow(reason);
      expect(fly.fly.apps.size).toBe(0);
    }
    const fly = freshFlyAnswers(new World());
    fly.prompt.on(/^Paste an Anthropic API key/, "");
    await expect(fly.init()).rejects.toThrow("one starts with sk-ant-api");
  });
});

describe("no cloud machine", () => {
  it("bootstraps with provider none and touches no machine", async () => {
    const w = new World();
    await w.init();
    expect(vars(w).LUNAFOLD_MACHINE_PROVIDER).toBe("none");
    expect(w.deployment()?.bootstraps[0]?.machine?.provider).toBe("none");
    expect(w.fly.calls).toHaveLength(0);
    expect(w.sshScripts).toHaveLength(0);
    expect(w.prompt.asked.some((q) => /sign in to Claude/i.test(q))).toBe(false);
    expect(w.agentLogins).toEqual([]);
  });
});

describe("custom domain (D-47)", () => {
  it("routes the Worker to the host, uses it as origin and RP ID, turns on Always Use HTTPS by API", async () => {
    const w = new World();
    w.cf.zones.set("zone1", { name: "example.com", alwaysHttps: false });
    await w.init(["--domain", "files.example.com"]);
    const c = w.worker().config;
    expect(c.routes).toEqual([{ pattern: "files.example.com", custom_domain: true }]);
    expect(vars(w).LUNAFOLD_ORIGIN).toBe("https://files.example.com");
    expect(vars(w).LUNAFOLD_RP_ID).toBe("files.example.com");
    expect(w.cf.zones.get("zone1")?.alwaysHttps).toBe(true);
    expect((w.state().router as Record<string, unknown>).alwaysUseHttps).toBe("api");
    const cfg = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "");
    expect(cfg.routerUrl).toBe("https://files.example.com");
    expect(w.dashboards).toEqual([expect.stringMatching(/^https:\/\/files\.example\.com\/setup#code=/)]);
    expect(w.output()).toContain("turns off Browser Integrity Check for URI paths starting with /dav/: https://developers.cloudflare.com/waf/tools/browser-integrity-check/");
  });

  it("asks the owner to turn on Always Use HTTPS when the credential may not, and waits for it", async () => {
    const w = new World();
    w.cf.zones.set("zone1", { name: "example.com", alwaysHttps: false });
    w.cf.httpsWriteDenied = true;
    w.cf.httpsReadDenied = true;
    let confirms = 0;
    w.prompt.on(/Is "Always Use HTTPS" on/, () => ++confirms > 1);
    await w.init(["--domain", "files.example.com"]);
    expect(w.output()).toContain("ssl-tls/edge-certificates");
    expect(confirms).toBe(2);
    expect((w.state().router as Record<string, unknown>).alwaysUseHttps).toBe("owner");
  });

  it("refuses a host whose zone is not in the account", async () => {
    const w = new World();
    await expect(w.init(["--domain", "files.example.org"])).rejects.toMatchObject({ code: "zone_not_found" });
    expect(w.cf.workers.size).toBe(0);
  });
});

describe("other options", () => {
  it("s3 storage: scoped R2 token secrets and S3 vars, no R2 binding", async () => {
    const w = new World();
    w.prompt
      .on(/Access Key ID/, "c".repeat(32))
      .on(/Secret Access Key/, "d".repeat(64))
      .on(/limited to object read and write/, true);
    await w.init(["--storage", "s3"]);
    const c = w.worker().config;
    expect(c.r2_buckets).toBeUndefined();
    const bucket = [...w.cf.buckets.keys()][0];
    expect(vars(w)).toMatchObject({
      LUNAFOLD_STORAGE: "s3",
      S3_ENDPOINT: `https://${"a".repeat(32)}.r2.cloudflarestorage.com`,
      S3_BUCKET: bucket,
      S3_REGION: "auto",
    });
    expect(w.worker().secrets.S3_ACCESS_KEY_ID).toBe("c".repeat(32));
    expect(w.worker().secrets.S3_SECRET_ACCESS_KEY).toBe("d".repeat(64));
    expect(w.fs.allText()).not.toContain("d".repeat(64));
  });

  it("dev mode builds the binary from the checkout and uses --image", async () => {
    const w = new World();
    const image = `ghcr.io/hazemdawahi/lunafold-machine:dev@sha256:${"f".repeat(64)}`;
    w.fs.writeSync("/src/lunafold/deploy/install.sh", INSTALL_SH);
    freshFlyAnswers(w);
    await w.init(["--dev", "/src/lunafold", "--image", image]);
    expect(w.goBuilds).toBe(1);
    expect(w.downloaded).toHaveLength(0);
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toBe("dev binary");
    expect(w.flyApp().app.creates[0]?.image).toBe(image);
    expect(vars(w).LUNAFOLD_MACHINE_IMAGE).toBe(image);
  });

  it("dev mode with an own machine prints copy instructions for the checkout's install.sh", async () => {
    const w = new World();
    const image = `ghcr.io/hazemdawahi/lunafold-machine:dev@sha256:${"f".repeat(64)}`;
    w.fs.writeSync("/src/lunafold/deploy/install.sh", INSTALL_SH);
    await w.init([...LINE, "--dev", "/src/lunafold", "--image", image]);
    const out = w.output();
    expect(out).toContain("scp '/src/lunafold/deploy/install.sh' <machine>:lunafold-install.sh");
    expect(out).toContain(`= "${createHash("sha256").update(INSTALL_SH).digest("hex")}" ] && sh lunafold-install.sh --router-url ${w.hubUrl}`);
    expect(out).not.toContain("raw.githubusercontent.com");
  });

  it("mints the Fly org token with flyctl when the owner prefers it", async () => {
    const w = freshFlyAnswers(new World());
    w.flyctlAvailable = true;
    await w.init();
    expect(w.flyctlTokens).toEqual([{ org: "personal", expiryHours: 8760 }]);
    expect(w.prompt.asked.some((q) => q === "Fly organization token")).toBe(false);
  });

  it("uses CLOUDFLARE_API_TOKEN instead of a login", async () => {
    const w = freshFlyAnswers(new World());
    w.env.CLOUDFLARE_API_TOKEN = "scoped-cf-token-for-tests";
    await w.init();
    expect(w.cf.logins).toBe(0);
    expect(w.cf.logouts).toBe(0);
    expect(w.cf.wranglerInits.every((o) => o.apiToken === "scoped-cf-token-for-tests")).toBe(true);
    expect(w.fs.allText()).not.toContain("scoped-cf-token-for-tests");
    expect(w.browserOpened.filter((u) => u.includes("cloudflare"))).toEqual([]);
    expect(leftOfSignIn(w)).toEqual([]);
    expect(askedCloudflare(w)).toEqual([]);
  });

  /** What setup's own sign-in left: credentials that still work at Cloudflare, and temporary folders. */
  const leftOfSignIn = (w: World) => [...w.cf.live, ...[...w.fs.dirs.keys(), ...w.fs.files.keys()].filter((p) => p.startsWith(`${TMP}/lunafold-`))];
  const THEIRS = `${HOME}/Library/Preferences/.wrangler/config/default.toml`;
  /** The person signed in with a wrangler of their own before. */
  const withTheirLogin = (w: World): World => {
    w.fs.writeSync(THEIRS, 'oauth_token = "their-own-login"\n', 0o600);
    w.cf.live.add("their-own-login");
    return w;
  };

  it("never uses, moves or ends the wrangler login that was there before setup", async () => {
    const w = withTheirLogin(freshFlyAnswers(new World()));
    const before = structuredClone(w.fs.files.get(THEIRS));
    await w.init();
    expect(w.cf.logins).toBe(1);
    expect(w.cf.wranglerInits.every((o) => o.home?.startsWith(`${HOME}/.lunafold/lunafold-cf-`))).toBe(true);
    // Its file is as it was, and it still works. Setup's own sign-in is ended, and nothing is left of it.
    expect(w.fs.files.get(THEIRS)).toEqual(before);
    expect(leftOfSignIn(w)).toEqual(["their-own-login"]);
  });

  it("asks nothing about a wrangler login that existed before setup, and does not read it (S-4)", async () => {
    const w = withTheirLogin(freshFlyAnswers(new World()));
    const read: string[] = [];
    for (const method of ["readText", "readBytes"] as const) {
      const real = w.fs[method].bind(w.fs) as (path: string) => Promise<never>;
      w.fs[method] = (path: string) => {
        read.push(path);
        return real(path);
      };
    }
    await w.init();
    expect(askedCloudflare(w)).toEqual([]);
    expect(read.length).toBeGreaterThan(0);
    expect(read.filter((p) => p.includes(".wrangler"))).toEqual([]);
    expect(w.output()).not.toMatch(/wrangler|their-own-login/);
  });

  // A signal and every other way out: cloudflare.test.ts.
  it("a login setup made is ended after a whole run and after one that stopped, and no question offers to keep it", async () => {
    const whole = freshFlyAnswers(new World());
    await whole.init();
    const stopped = freshFlyAnswers(new World());
    stopped.cf.failDeploys = 2;
    await expect(stopped.init()).rejects.toMatchObject({ code: "wrangler_failed" });
    for (const w of [whole, stopped]) {
      expect([w.cf.logins, w.cf.logouts]).toEqual([1, 1]);
      expect(leftOfSignIn(w)).toEqual([]);
      expect(askedCloudflare(w)).toEqual([]);
    }
    // Only a stop says so.
    expect([whole, stopped].map((w) => w.out.includes("Setup ended the Cloudflare sign-in it made."))).toEqual([false, true]);
  });
});

describe("the lunafold command on PATH", () => {
  const line = 'export PATH="$HOME/.lunafold/bin:$PATH" # added by lunafold setup';
  const askedPath = (w: World) => w.prompt.asked.filter((q) => q.includes("PATH"));

  // D-126: no question; one line names the file and how to undo it.
  it("zsh: adds one marked line to ~/.zprofile without asking and names the file and the undo; uninstall removes just that line", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.fs.writeSync(`${HOME}/.zprofile`, 'eval "$(/opt/homebrew/bin/brew shellenv)"\n', 0o600);
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe(`eval "$(/opt/homebrew/bin/brew shellenv)"\n${line}\n`);
    expect(w.fs.files.get(`${HOME}/.zprofile`)?.mode).toBe(0o600);
    expect(w.fs.files.has(`${HOME}/.zshrc`)).toBe(false);
    expect(w.output()).toContain("and one line in ~/.zprofile. `npx lunafold uninstall` removes them.");
    // A re-run in the same terminal (its PATH predates the line) adds nothing and asks nothing.
    const before = w.out.length;
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe(`eval "$(/opt/homebrew/bin/brew shellenv)"\n${line}\n`);
    expect(w.out.slice(before).join("\n")).not.toContain(".zprofile");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe('eval "$(/opt/homebrew/bin/brew shellenv)"\n');
    expect(w.output()).toContain("Removed the PATH line setup added to ~/.zprofile.");
  });

  it("--no-modify-path: the profile stays as it is and setup prints the line to add", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    await w.init(["--no-modify-path"]);
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    expect(w.state()?.pathLine).toBeUndefined();
    expect(w.output()).toContain('To use the `lunafold` command, add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
    // setup-state.json keeps the choice: a later plain init prints the line again and writes nothing.
    expect(w.state()?.noModifyPath).toBe(true);
    const before = w.out.length;
    await w.init();
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    expect(w.out.slice(before).join("\n")).toContain('add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
  });

  it("a marked line the owner commented out is the owner's choice: setup adds nothing", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.fs.writeSync(`${HOME}/.zprofile`, `# ${line}\n`);
    await w.init();
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe(`# ${line}\n`);
    expect(w.output()).not.toContain("zprofile");
  });

  it("init --dry-run says what it would add, not that it added it", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    await w.init(["--dry-run"]);
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    expect(w.output()).not.toContain("Added ~/.lunafold/bin");
    expect(w.output()).toContain(`Would add this line to ~/.zprofile:\n  ${line}`);
  });

  it("refuses a Mac older than macOS 13 (Darwin 22)", async () => {
    const w = freshFlyAnswers(new World());
    w.osRelease = "21.6.0";
    await expect(w.init()).rejects.toMatchObject({ code: "unsupported_platform", message: expect.stringContaining("macOS 13") });
  });

  it("asks nothing when ~/.lunafold/bin is on PATH already", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.env.PATH = `${HOME}/.lunafold/bin:/opt/homebrew/bin:/usr/bin:/bin`;
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
  });

  it("bash: the profile a login bash reads (~/.profile when it is the only one), else a new ~/.bash_profile", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/bash";
    w.fs.writeSync(`${HOME}/.profile`, "export EDITOR=vi\n");
    await w.init();
    expect(w.fs.text(`${HOME}/.profile`)).toBe(`export EDITOR=vi\n${line}\n`);
    expect(w.fs.files.has(`${HOME}/.bash_profile`)).toBe(false);
    const fresh = freshFlyAnswers(new World());
    fresh.env.SHELL = "/bin/bash";
    await fresh.init();
    expect(fresh.fs.text(`${HOME}/.bash_profile`)).toBe(`${line}\n`);
    expect(fresh.fs.files.get(`${HOME}/.bash_profile`)?.mode).toBe(0o644);
    // Uninstall: the owner's profile keeps its lines; the one setup created goes, since an empty ~/.bash_profile
    // would hide a later ~/.profile from a login bash.
    for (const x of [w, fresh]) {
      x.prompt.on(/^Remove /, true);
      await x.uninstall();
    }
    expect(w.fs.text(`${HOME}/.profile`)).toBe("export EDITOR=vi\n");
    expect(fresh.fs.files.has(`${HOME}/.bash_profile`)).toBe(false);
    expect(fresh.output()).toContain("Removed ~/.bash_profile, which setup had created for its PATH line.");
  });

  it("zsh with $ZDOTDIR: the line goes to $ZDOTDIR/.zprofile, the one zsh reads", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.env.ZDOTDIR = `${HOME}/.config/zsh`;
    w.fs.writeSync(`${HOME}/.config/zsh/.zshrc`, "setopt autocd\n");
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.text(`${HOME}/.config/zsh/.zprofile`)).toBe(`${line}\n`);
    expect(w.output()).toContain("one line in ~/.config/zsh/.zprofile");
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    await w.init();
    expect(w.fs.text(`${HOME}/.config/zsh/.zprofile`)).toBe(`${line}\n`);
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.fs.files.has(`${HOME}/.config/zsh/.zprofile`)).toBe(false);
    expect(w.fs.text(`${HOME}/.config/zsh/.zshrc`)).toBe("setopt autocd\n");
  });

  it("a read-only profile stays as it is, and setup prints the line to add", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.fs.writeSync(`${HOME}/.zprofile`, "export A=1\n", 0o444);
    await w.init();
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe("export A=1\n");
    expect(w.fs.files.get(`${HOME}/.zprofile`)?.mode).toBe(0o444);
    // Why it could not be written is only for --verbose.
    expect(w.output()).not.toContain("EACCES");
    expect(w.screen.programs).toContainEqual({ name: "setup", text: expect.stringContaining("EACCES") });
    expect(w.output()).toContain('To use the `lunafold` command, add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
  });

  it("a profile setup cannot read fails neither a finished run nor uninstall's cleanup list", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    // Profiles are read as bytes (lib/shell-path.ts readProfile).
    const readBytes = w.fs.readBytes.bind(w.fs);
    w.fs.readBytes = async (p: string) => {
      if (p === `${HOME}/.zprofile`) throw Object.assign(new Error(`EACCES: permission denied, open '${p}'`), { code: "EACCES" });
      return readBytes(p);
    };
    await w.init();
    await w.init();
    expect(w.status).toBe(0);
    expect(askedPath(w)).toEqual([]);
    expect(w.screen.programs).toContainEqual({ name: "setup", text: expect.stringContaining("EACCES") });
    expect(w.output()).toContain('To use the `lunafold` command, add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).toContain('Remove the line ending in "# added by lunafold setup" from ~/.zprofile by hand.');
    expect(w.output()).toContain("security delete-generic-password");
    expect(w.output()).toContain("fly apps destroy");
  });

  it("another login shell: no profile is touched, setup says what to add", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/opt/homebrew/bin/fish";
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect([...w.fs.files.keys()].filter((k) => k.startsWith(`${HOME}/.`) && !k.startsWith(`${HOME}/.lunafold/`))).toEqual([]);
    expect(w.output()).toContain("To use the `lunafold` command, add ~/.lunafold/bin to the PATH in your shell's startup file");
  });
});

// The status screen's hint for a machine without a device (router/web MachineCard.tsx, `lunafold machine`) names
// `lunafold setup --recover`, which runs `init --recover`: a plain re-run leaves a machine setup set up alone.
describe("a machine the router counts as not set up", () => {
  it("own machine that never enrolled: a re-run prints no command; recovery prints one with a new code", async () => {
    const w = new World();
    await w.init(LINE);
    const d = w.deployment();
    const oneLiners = () => w.out.filter((l) => l.startsWith("f=$(mktemp)"));
    await w.init();
    expect(d?.enrollmentCodes).toHaveLength(1);
    expect(oneLiners()).toHaveLength(1);
    await w.init(["--recover"]);
    expect(d?.enrollmentCodes).toHaveLength(2);
    expect(oneLiners()).toHaveLength(2);
    expect(oneLiners()[1]).toContain(`--enroll-code ${d?.enrollmentCodes[1]}`);
  });

  it("Fly machine whose device was revoked: a re-run leaves it without one; recovery gives it a new device token", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const d = w.deployment();
    const machine = d?.devices.find((x) => x.kind === "machine");
    if (machine === undefined) throw new Error("no machine device");
    machine.revoked = true; // the Devices page's Revoke
    await w.init();
    expect(w.liveToken("machine")).toBeNull();
    await w.init(["--recover"]);
    expect(d?.devices.filter((x) => x.kind === "machine" && !x.revoked)).toHaveLength(1);
    expect(w.liveToken("machine")).not.toBeNull();
    expect(w.flyApp().app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.liveToken("machine"));
  });
});
