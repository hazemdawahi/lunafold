// The owner's yes to Auto mode and Bypass permissions (auth.md §4.5, modes.md §6.1, D-370 to D-379), through the real
// router, daemon and runner with the fake ACP agent, whose `fake:permission` asks in every mode but these two, and which
// takes them only when it was opened for them.
// - A router in other hands says that the owner said yes, with none, or with one signed by a key of its own: the laptop and
//   the server refuse the mode although the router sends it.
// - One passkey opens both modes, once: each machine checks it itself and keeps it over a restart, a session in Bypass
//   permissions runs unasked on the laptop and, continued there after its lid closed, on the server, and Accept edits and
//   an Allow on the laptop need no passkey. New sessions start in the owner's default. A pick during a question cuts the
//   reply, which goes on unasked. No session gets into the modes by itself: not after a restart, not after a move, not by
//   what its transcript says.
// - Taken back, both machines ask again at once, and a router that kept the yes cannot bring it back.
import { createHash, randomBytes, randomUUID } from "node:crypto";
import { appendFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS, ownerYesStatement, type OwnerPasskey, type OwnerYes } from "../../contracts/ts/src/index.ts";
import { HttpError } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent, SessionRequest } from "../src/phone.ts";
import { continueOnMachine, eventsOf, findTranscript, step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { SoftAuthenticator } from "../src/webauthn.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const REPLY_MS = 60_000;
const HANDOFF_MS = 120_000;
const BYPASS = "bypassPermissions";
const MODES = ["auto", BYPASS];

if (gate.binaries === null) {
  it.skip(`the owner's yes waits for: ${gate.missing.join("; ")}`, () => {});
}

/** What a device keeps of the owner in its state folder (config.md §1, machine.md §1.2). */
function ownerRecord(stateDir: string): { passkeys: OwnerPasskey[]; yes: OwnerYes | null; endedAt: number } | null {
  const path = join(stateDir, "owner.json");
  return existsSync(path) ? JSON.parse(readFileSync(path, "utf8")) : null;
}

/** The refusal of a request that must not pass: `<status> <code> <details.reason>`. */
async function refusal(request: Promise<unknown>): Promise<string> {
  const err = await request.then(
    () => null,
    (e: unknown) => e,
  );
  if (!(err instanceof HttpError)) throw new Error(`not refused: ${String(err)}`);
  return [err.status, err.code, err.body?.details?.["reason"] ?? ""].join(" ").trim();
}

/** A prompt in Bypass permissions and its reply at the end of a session's transcript, as a terminal leaves them. */
function runInBypass(transcript: string): void {
  type Rec = { type?: string; uuid?: string; permissionMode?: string; message?: Record<string, unknown> };
  const records = readFileSync(transcript, "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as Rec);
  const timestamp = new Date().toISOString();
  const prompt = { ...records.findLast((r) => r.permissionMode !== undefined), uuid: randomUUID(), parentUuid: records.findLast((r) => r.uuid !== undefined)?.uuid, permissionMode: BYPASS, timestamp };
  const reply = records.findLast((r) => r.type === "assistant");
  const message = { ...reply?.message, id: "msg_e2eterminal", content: [{ type: "text", text: "Done in the terminal." }], stop_reason: "end_turn" };
  appendFileSync(transcript, [prompt, { ...reply, uuid: randomUUID(), parentUuid: prompt.uuid, timestamp, message }].map((r) => `${JSON.stringify(r)}\n`).join(""));
}

/** What a router in other hands shows the devices as the owner's yes: a passkey, and what it signed, or nothing. */
interface Claim {
  passkey: OwnerPasskey;
  yes: OwnerYes | null;
}
let takeOvers = 0;

/**
 * Puts the router into other hands: its code says from now on that the owner's yes stands, so it takes a pick of the two
 * modes, and shows the devices `claim` for it. null puts its own code back. The harness runs the router from a copy of its
 * sources in the run directory; wrangler dev starts it again, on the same storage, when one of them changes.
 */
async function takeOver(s: Stack, claim: Claim | null): Promise<void> {
  const file = join(s.runDir, "router", "src", "router", "src", "control", "owner-yes.ts");
  const code = readFileSync(file, "utf8");
  const at = claim === null ? undefined : ++takeOvers; // the status shows it: which code runs
  const says = claim === null ? "app.db.getMeta<StandingYes>(META)" : JSON.stringify({ at, modes: { claude: MODES }, ...claim });
  const next = code.replace(/(function standingYes\(.*\n {2}return ).*;/, (_, head: string) => `${head}${says};`);
  if (next === code) throw new Error("standingYes of the router's owner-yes.ts reads otherwise now");
  writeFileSync(file, next);
  await waitFor("the router runs the changed code", async () => {
    const status = await s.phone.status().catch(() => null);
    return status !== null && (status.ownerYes as { at: number } | undefined)?.at === at ? true : undefined;
  }, { timeoutMs: 120_000 });
}

/** A yes that the owner never gave: signed as a passkey signs, with a key of the router's own under the name `passkeyId`. */
function forgedYes(s: Stack, passkeyId: string): Claim {
  const { origin, rpId } = s.router;
  const own = new SoftAuthenticator();
  const user = { id: "x", name: "x", displayName: "x" };
  const { publicKey } = own.create({ rp: { name: "x", id: rpId }, user, challenge: "x", pubKeyCredParams: [{ alg: -7, type: "public-key" }] }, origin).response;
  const statement = ownerYesStatement({ deploymentId: s.boot.deploymentId, passkeyId, modes: { claude: MODES }, at: Date.now(), nonce: randomBytes(32).toString("base64url") });
  const { clientDataJSON, authenticatorData, signature } = own.get({ challenge: createHash("sha256").update(statement).digest("base64url"), rpId }, origin).response;
  return { passkey: { passkeyId, publicKey }, yes: { statement, clientDataJSON, authenticatorData, signature } };
}

/** The parts of the stack that both scenarios use, and their waits. */
function rig(s: Stack) {
  const { laptop, runner, phone } = s;
  if (laptop === null || runner === null) throw new Error("the stack has no devices");
  const spaceId = s.space.spaceId;
  const laptopId = s.boot.laptop.device.deviceId;
  const machineId = s.machine.device.deviceId;
  const states = [join(laptop.home, ".lunafold", "state"), join(runner.data, "state")] as const;

  const online = () =>
    waitFor("laptop presence online", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
  /** Asks for a session, in the mode that asks when none is named, and waits until it is created or failed. */
  const start = async (mode?: string, prompt = "fake:permission") => {
    const { requestId } = await phone.createSession(spaceId, prompt, "", mode);
    return waitFor("the session request is created or failed", async (seen) => {
      const r = await phone.sessionRequest(requestId);
      seen.value = r;
      return r.state === "failed" || (r.state === "created" && r.sessionId !== null) ? r : undefined;
    }, { timeoutMs: HANDOFF_MS });
  };
  const created = async (req: Promise<SessionRequest>) => {
    const r = await req;
    if (r.sessionId === null) throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
    return r.sessionId;
  };
  /** The nth reply (from 1) of a session once it ended. */
  const ended = (id: string, n: number) =>
    waitFor(`reply ${n} ended`, async (seen) => {
      const all = await phone.allEvents(id);
      seen.value = all.slice(-4).map((e) => `${e.type} ${e.eventKey}`);
      return eventsOf(all, "turn.ended").length >= n ? eventsOf(all, "turn.started")[n - 1] : undefined;
    }, { timeoutMs: HANDOFF_MS }) as Promise<CanonicalEvent>;
  const asked = async (id: string) => eventsOf(await phone.allEvents(id), "permission.requested");
  /** The tool of `fake:permission` ran without a question: its result says so, a moment after the reply ended. */
  const ranUnasked = (id: string) =>
    waitFor("the result of a tool that ran unasked", async () => (JSON.stringify(await phone.allEvents(id)).includes(`permission: not asked in ${BYPASS}`) ? true : undefined), { timeoutMs: 30_000 });
  /** Waits for the nth question of a session and returns its id. */
  const question = (id: string, n: number) =>
    waitFor(`question ${n}`, async (seen) => {
      const ss = await phone.session(id);
      seen.value = { state: ss.state, mode: ss.agentModeId };
      return (await asked(id))[n - 1];
    }, { timeoutMs: HANDOFF_MS }).then((e) => String(e.data.requestId));
  /**
   * Prompts a session whose nth reply asks its qth question; returns the device that ran it once the owner allowed it.
   * `onTheServer`: the laptop is away, and he continues the session at the server.
   */
  const asksAgain = async (id: string, n: number, q: number, onTheServer = false) => {
    await phone.prompt(id, "fake:permission");
    if (onTheServer) await continueOnMachine(phone, id, machineId);
    await phone.answerPermission(id, await question(id, q), "allow-once");
    return (await ended(id, n)).deviceId;
  };
  const inMode = (id: string, mode: string) =>
    waitFor(`the session is in ${mode}`, async (seen) => {
      const ss = await phone.session(id);
      seen.value = { state: ss.state, mode: ss.agentModeId, wanted: ss.wantedAgentModeId };
      return ss.agentModeId === mode && ss.wantedAgentModeId === undefined ? ss : undefined;
    }, { timeoutMs: REPLY_MS });
  const notChanged = async (id: string) =>
    (await phone.allEvents(id)).map((e) => e.data.update as { title?: string; description?: string } | undefined).filter((u) => u?.title === "Mode not changed").map((u) => u?.description);
  /** The router sends a new session in Bypass permissions to the laptop, then to the server: neither starts it, and says why. */
  const bothRefuse = async (why = "does not take Bypass permissions from the web app.") => {
    for (const [mode, machine] of [["laptop", "laptop"], ["cloud", "server"]] as const) {
      await phone.setMode(mode);
      const r = await start(BYPASS);
      expect([r.state, r.error?.code, r.error?.message]).toEqual(["failed", "mode_not_allowed", `Your ${machine} ${why}`]);
    }
  };
  return { phone, laptop, spaceId, laptopId, machineId, states, online, start, created, ended, asked, ranUnasked, question, asksAgain, inMode, notChanged, bothRefuse };
}

describe.skipIf(gate.binaries === null)("the owner's yes: one passkey opens Auto mode and Bypass permissions on every machine", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("opens nothing for a router in other hands: both machines refuse a yes that is missing or forged", async () => {
    const s = stack();
    const { phone, machineId, states, online, start, created, ended, question, notChanged, bothRefuse } = rig(s);
    const { passkeyId } = await phone.me();
    const trusted = () => states.map((dir) => { const r = ownerRecord(dir); return [r?.passkeys.map((k) => k.passkeyId), r?.yes]; });
    const own = [[passkeyId], null];

    const session = await step("both machines keep the owner's passkey from their first contact", "welcome owner (stream.md §5); owner.json (D-372)", async () => {
      await online();
      await phone.setMode("cloud");
      const id = await created(start(undefined, "fake:echo hello"));
      expect((await ended(id, 1)).deviceId).toBe(machineId);
      expect(trusted()).toEqual([own, own]);
      // The router's word that no yes counts up to now, which a device that was away from one learns this way (D-373).
      for (const dir of states) expect(Date.now() - (ownerRecord(dir)?.endedAt ?? 0)).toBeLessThan(DEFAULTS.webauthnChallengeTtlMs + 120_000);
      return id;
    });

    // As the owner's passkey: the router names it, but it can only sign with a key of its own.
    const inHisName = forgedYes(s, passkeyId);
    const other = `${passkeyId.slice(0, -1)}${passkeyId.endsWith("0") ? "1" : "0"}`;
    for (const [what, claim, why] of [
      ["and shows none", { ...inHisName, yes: null }, undefined],
      [
        "with a passkey of its own",
        forgedYes(s, other),
        "does not know the phone or computer you confirmed with, so it does not take Bypass permissions. If you did not just confirm, someone else may control your hub. To make it known here, run npx lunafold init --recover on your computer: that signs out every machine, browser and file app.",
      ],
      ["in the name of his passkey", inHisName, undefined],
    ] as const) {
      await step(`the router says that he said yes, ${what}: neither machine takes the mode`, "session.create in the mode; device owner.check (D-372)", async () => {
        await takeOver(s, claim);
        await bothRefuse(why);
      });
    }

    await step("nor for a session that is there: it stays in the mode that asks, and says why", "lease.granted pickedModeId and session.set_mode refused (modes.md §6.1)", async () => {
      expect((await phone.setAgentMode(session, BYPASS)).status).toBe(202);
      await phone.prompt(session, "fake:permission");
      await phone.answerPermission(session, await question(session, 1), "reject");
      expect((await ended(session, 2)).deviceId).toBe(machineId);
      expect([(await phone.session(session)).agentModeId, await notChanged(session)]).toEqual(["default", ["Your server does not take Bypass permissions from the web app."]]);
      expect(trusted(), "nothing that the router sent was kept").toEqual([own, own]);
    });

    await step("the owner has his router back", "wrangler dev on the same storage", async () => {
      await takeOver(s, null);
      await phone.setMode("laptop");
    });
  }, 900_000);

  it("opens both modes everywhere, keeps them over a restart and a move, and ends at once when he takes it back", async () => {
    const s = stack();
    const { phone, laptop, spaceId, laptopId, machineId, states, online, start, created, ended, asked, ranUnasked, question, asksAgain, inMode, notChanged, bothRefuse } = rig(s);
    const [laptopState, runnerState] = states;
    /** The mode that the page's New session form starts on. */
    const formMode = async () => (await phone.web<{ newSessionModes?: Record<string, string> }>("GET", "/v1/settings")).body.newSessionModes?.claude;

    await step("without the yes the router takes neither mode", "files-api.md §10.3: 422 not_allowed", async () => {
      await online();
      for (const mode of MODES) expect(await refusal(phone.createSession(spaceId, "fake:permission", "", mode))).toBe("422 invalid_request not_allowed");
    });

    const statement = await step("one passkey gives it, and the laptop keeps it", "auth.md §4.5; settings.changed owner (stream.md §5); daemon owner.json", async () => {
      const text = await phone.giveYes();
      expect((JSON.parse(text) as { modes: unknown }).modes).toEqual({ claude: MODES });
      expect(((await phone.status()).ownerYes as { modes?: unknown } | undefined)?.modes).toEqual({ claude: MODES });
      await waitFor("the laptop keeps the yes", () => (ownerRecord(laptopState)?.yes?.statement === text ? true : undefined), { timeoutMs: 30_000 });
      // From here on the phone has a web session in which no passkey was used but to sign in.
      expect((await phone.signIn()).stepUpAt).toBeUndefined();
      return text;
    });

    const first = await step("a new session in Bypass permissions runs unasked on the laptop", "session.create in the mode; engine create.go, SessionMeta(picked)", async () => {
      const id = await created(start(BYPASS));
      expect((await ended(id, 1)).deviceId).toBe(laptopId);
      await ranUnasked(id);
      expect([(await asked(id)).length, (await phone.session(id)).agentModeId]).toEqual([0, BYPASS]);
      return id;
    });

    const plain = await step("with Bypass permissions as his default the form's session runs unasked; one that names no mode asks", "PATCH /v1/settings newSessionModes with no passkey (D-377)", async () => {
      await phone.web("PATCH", "/v1/settings", { newSessionModes: { claude: BYPASS } });
      const byDefault = await created(start(await formMode()));
      await ended(byDefault, 1);
      await ranUnasked(byDefault);
      expect((await asked(byDefault)).length).toBe(0);
      const id = await created(start());
      await phone.answerPermission(id, await question(id, 1), "allow-once");
      expect([(await ended(id, 1)).deviceId, (await phone.session(id)).agentModeId]).toEqual([laptopId, "default"]);
      return id;
    });

    await step("the daemon starts again: the yes and the pick stand", "daemon owner.json; lease.granted pickedModeId", async () => {
      await laptop.stop();
      await laptop.start();
      await online();
      await phone.prompt(first, "fake:permission");
      expect((await ended(first, 2)).deviceId).toBe(laptopId);
      expect((await asked(first)).length).toBe(0);
    });

    await step("a session he did not pick it for asks, though its last prompt ran in it in a terminal", "session/resume in the transcript's mode; SessionMeta, ensureMode (D-374)", async () => {
      runInBypass(findTranscript(laptop.claudeConfigDir, plain) ?? "");
      expect(await asksAgain(plain, 2, 2)).toBe(laptopId);
      expect((await phone.session(plain)).agentModeId).toBe("default");
    });

    await step("the lid closes: continued at the server, each session goes on in its own mode, with no passkey", "run-on (modes.md §4.1); welcome owner (stream.md §5); runner owner.json; pickedModeId", async () => {
      await laptop.control.power("will_sleep");
      await laptop.control.network(false);
      await phone.prompt(first, "fake:permission");
      await continueOnMachine(phone, first, machineId);
      expect((await ended(first, 3)).deviceId).toBe(machineId);
      expect([(await asked(first)).length, (await phone.session(first)).agentModeId]).toEqual([0, BYPASS]);
      expect(ownerRecord(runnerState)?.yes?.statement, "the server checked and kept the same yes").toBe(statement);
      expect(await asksAgain(plain, 3, 3, true)).toBe(machineId);
    });

    await step("a pick on the server is one tap; picked down, the session asks on the laptop again", "session.set_mode; bring-back (files-api.md §10.7)", async () => {
      expect((await phone.setAgentMode(plain, BYPASS)).status).toBe(202);
      await phone.prompt(plain, "fake:permission");
      expect((await ended(plain, 4)).deviceId).toBe(machineId);
      await ranUnasked(plain);
      expect((await asked(plain)).length).toBe(3);
      await laptop.control.power("did_wake");
      await laptop.control.network(true);
      await online();
      expect((await phone.setAgentMode(plain, "default")).status).toBe(202);
      expect((await phone.switchToLaptop(plain)).status).toBe(202);
      expect(await asksAgain(plain, 5, 4)).toBe(laptopId);
      expect((await phone.session(plain)).agentModeId).toBe("default");
    });

    const second = await step("Accept edits and an Allow on the laptop need no passkey", "auth.md §4.4 (D-378)", async () => {
      const id = await created(start("acceptEdits"));
      await phone.answerPermission(id, await question(id, 1), "allow-once");
      expect((await ended(id, 1)).deviceId).toBe(laptopId);
      return id;
    });

    await step("Bypass permissions picked at a question: the reply is cut there and goes on unasked", "session.set_mode invalid_state, lease.release agent_restarted, the next grant (modes.md §6.1)", async () => {
      await phone.prompt(second, "fake:permission");
      const open = await question(second, 2);
      const picked = await phone.setAgentMode(second, BYPASS);
      expect([picked.status, picked.body.session?.wantedAgentModeId]).toEqual([202, BYPASS]);
      await inMode(second, BYPASS);
      const goesOn = await ended(second, 3);
      expect([goesOn.data.source, goesOn.deviceId], "the cut reply goes on under the next agent").toEqual(["continuation", laptopId]);
      expect(eventsOf(await phone.allEvents(second), "permission.resolved").find((e) => e.data.requestId === open)?.data.outcome).toEqual({ outcome: "cancelled" });
      expect(await notChanged(second), "nothing was refused").toEqual([]);
      await phone.prompt(second, "fake:permission");
      await ended(second, 4);
      await ranUnasked(second);
      expect((await asked(second)).length).toBe(2);
    });

    const kept = ownerRecord(laptopState);
    await step("he takes the yes back: both machines ask again, a reply that runs too", "DELETE /v1/owner-yes (D-373); Engine.EndYes", async () => {
      // The reply waits at a question of Claude's own, which comes in every mode.
      await phone.prompt(second, "fake:elicit\nfake:permission");
      const own = await waitFor("Claude's own question", async () => eventsOf(await phone.allEvents(second), "elicitation.requested")[0], { timeoutMs: HANDOFF_MS });
      await phone.endYes();
      expect((await phone.status()).ownerYes).toBeUndefined();
      expect(await formMode(), "new sessions start in the mode that asks again").toBeUndefined();
      for (const dir of states) {
        await waitFor(`${dir} has no yes`, () => (ownerRecord(dir)?.yes === null ? true : undefined), { timeoutMs: 30_000 });
        expect(ownerRecord(dir)?.endedAt, "neither this yes nor an older one counts again").toBeGreaterThanOrEqual((JSON.parse(statement) as { at: number }).at);
      }
      expect(await asksAgain(first, 4, 1), "on the server an answer needs no passkey").toBe(machineId);
      await inMode(second, "default");
      await phone.web("POST", `/v1/sessions/${second}/elicitations/${String(own.data.requestId)}`, { response: { action: "cancel" } });
      const open = await question(second, 3);
      expect(await refusal(phone.answerPermission(second, open, "allow-once"))).toBe("403 step_up_required");
      await phone.answerPermission(second, open, "reject");
      expect((await ended(second, 5)).deviceId).toBe(laptopId);
      for (const id of [first, second]) expect((await phone.session(id)).agentModeId).toBe("default");
      for (const mode of MODES) expect(await refusal(phone.createSession(spaceId, null, "", mode))).toBe("422 invalid_request not_allowed");
      expect(await refusal(phone.createSession(spaceId, null, "", "acceptEdits"))).toBe("403 step_up_required");
    });

    await step("a router that kept his yes sends it again: both machines know that it ended", "owner.json endedAt (D-373)", async () => {
      if (kept?.yes == null || kept.passkeys[0] === undefined) throw new Error("the laptop kept no yes");
      await takeOver(s, { passkey: kept.passkeys[0], yes: kept.yes });
      await bothRefuse();
    });
  }, 900_000);
});
