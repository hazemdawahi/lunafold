// The owner's yes for a computer that joins (auth.md §4.7): the request, the number on this screen, the answer, and the
// check that it is for this computer and this number. Only then the hub gets the claim, and this computer its key.
import { generateKeyPairSync } from "node:crypto";
import type { Ctx } from "../context.ts";
import {
  DEFAULTS,
  type JoinDeviceRequest,
  type JoinDeviceResponse,
  joinNumberText,
  type JoinOpenResponse,
  type JoinWaitResponse,
  parseJoin,
  TOKEN_PREFIXES,
} from "../contract.ts";
import { ApiError, SetupError } from "../errors.ts";
import { asObject, asString } from "../io/http.ts";
import type { RouterClient, Wait } from "../io/types.ts";
import { validateDeviceName } from "../lib/names.ts";
import { isRetryable, withRetry } from "../lib/retry.ts";
import { sha256Hex } from "../lib/tokens.ts";
import { onWindows } from "../lib/windows.ts";
import { laptopArch } from "../steps/common.ts";
import { platformOf } from "../platform/index.ts";

const AGAIN = "run the same command again.";
const NEW_LINE = "make a new line in Lunafold, under Add a computer.";
const minutes = (ms: number): string => `${ms / 60_000} minutes`;

// ---- the hub --------------------------------------------------------------------------------------------------------

/** The hub at an address, and how far its clock is from this computer's. */
export interface Met {
  /** With its port, where the address has one. */
  host: string;
  hub: RouterClient;
  now(): number;
}

/** Whether a hub is there. Nothing is sent to it yet. */
export async function meet(ctx: Ctx, host: string): Promise<Met> {
  const { io } = ctx;
  const hub = io.router(`https://${host}`);
  const wait = io.out.wait("Looking for your hub");
  try {
    // Twice at most: one that stays silent takes a minute each time.
    const theirs = await withRetry(io.clock, () => hub.clock(), { attempts: 2 });
    const ahead = theirs - io.clock.now();
    return { host, hub, now: () => io.clock.now() + ahead };
  } catch (e) {
    if (!(e instanceof ApiError)) throw e;
    if (isRetryable(e)) throw silent(host, e);
    if (e.retryable) throw e;
    throw notAHub(host);
  } finally {
    wait.clear();
  }
}

const notAHub = (host: string): SetupError => new SetupError("not_a_hub", `${host} is not a Lunafold hub.`, "check the address, then run this again.");

/** Why this computer may ask. */
export type Pass =
  | { door: string }
  /** Makes a new proof that the owner holds the Cloudflare account, and stores its hash there. */
  | { prove: () => Promise<string> };

/** `lfj_<time>_<random>`: the proof, and what the hub's secret gets of it. */
export function newProof(bytes: (n: number) => Uint8Array, now: number): { proof: string; sha256: string } {
  const proof = `${TOKEN_PREFIXES.joinProof}${now}_${Buffer.from(bytes(32)).toString("base64url")}`;
  return { proof, sha256: sha256Hex(proof) };
}

// ---- the number -----------------------------------------------------------------------------------------------------

/** One number with its claim. Both are in memory alone, and the hub gets their hashes. */
interface Drawn {
  claim: string;
  number: string;
  hashes: { claimSha256: string; numberSha256: string };
}

function draw(bytes: (n: number) => Uint8Array): Drawn {
  const claim = Buffer.from(bytes(32)).toString("base64url");
  const all = 10 ** DEFAULTS.joinNumberDigits;
  let n: number;
  // Above the last whole thousand some numbers would come more often than others.
  do n = Buffer.from(bytes(3)).readUIntBE(0, 3);
  while (n >= 2 ** 24 - (2 ** 24 % all));
  const number = String(n % all).padStart(DEFAULTS.joinNumberDigits, "0");
  return { claim, number, hashes: { claimSha256: sha256Hex(claim), numberSha256: sha256Hex(joinNumberText(claim, number)) } };
}

// ---- this computer's seal key -----------------------------------------------------------------------------------------

/** The key that the values of the owner's projects are sealed for (values.md §10.1), new for each request and in memory alone. */
interface SealPair {
  /** For the hub, which puts it into what the owner signs. */
  sealKey: string;
  /** For `lunafold join-check` alone, which keeps it here after a good yes. */
  sealPrivate: string;
}

function newSealPair(): SealPair {
  const { d, x, y } = generateKeyPairSync("ec", { namedCurve: "P-256" }).privateKey.export({ format: "jwk" }) as { d: string; x: string; y: string };
  const point = Buffer.concat([Buffer.of(4), Buffer.from(x, "base64url"), Buffer.from(y, "base64url")]);
  return { sealKey: point.toString("base64url"), sealPrivate: d };
}

// ---- the hub's answers ------------------------------------------------------------------------------------------------
// They are read as a stranger's: whoever stands at the address wrote them.

const badAnswer = (): SetupError => new SetupError("hub_answer_unknown", "Your hub gave an answer that setup cannot read.", AGAIN);

function opened(v: unknown): JoinOpenResponse {
  const o = asObject(v);
  // The id goes into the addresses of the next calls, and the host on the screen.
  if (!/^jrq_[0-9a-z]{26}$/.test(asString(o.requestId) ?? "") || typeof o.expiresAt !== "number") throw badAnswer();
  if (!/^[a-z0-9.-]{1,253}$/.test(asString(o.host) ?? "")) throw badAnswer();
  return o as unknown as JoinOpenResponse;
}

function waited(v: unknown): JoinWaitResponse {
  const o = asObject(v);
  if (!["asks", "approved", "denied", "ended"].includes(String(o.state))) throw badAnswer();
  if (o.state === "approved" && (asString(asObject(o.yes).statement) === null || !Array.isArray(o.passkeys))) throw badAnswer();
  return o as unknown as JoinWaitResponse;
}

function deviceOf(v: unknown): JoinDeviceResponse {
  const o = asObject(v);
  const device = asObject(o.device);
  const space = asObject(o.space);
  const token = asString(o.token) ?? "";
  const ids = [
    ["dep_", o.deploymentId],
    ["dev_", device.deviceId],
    ["spc_", space.spaceId],
  ].every(([prefix, id]) => typeof id === "string" && id.startsWith(String(prefix)) && /^[a-z]{3}_[0-9a-z]{26}$/.test(id));
  const texts = [space.name, o.madeOn].every((text) => typeof text === "string");
  const said = o.place === null || typeof o.place === "string";
  if (!ids || !texts || !said || !/^lfd_[\w-]{20,200}$/.test(token) || validateDeviceName(asString(device.name) ?? "") !== null) throw badAnswer();
  if ((o.plan !== "free" && o.plan !== "paid") || typeof o.madeAt !== "number") throw badAnswer();
  return o as unknown as JoinDeviceResponse;
}

// ---- the run of a request -----------------------------------------------------------------------------------------------

export interface Approval extends Met {
  pass: Pass;
  /** What this computer calls itself. */
  name: string;
  roomBytes: number | undefined;
  /** The computer that made the hub, where Cloudflare said it. */
  madeOn: string | null;
  /** Once the hub has the request: the sign-in at Cloudflare can end. */
  onAsked: () => void;
  /** Puts Lunafold's program in place, which checks the yes. */
  program: () => Promise<void>;
  /** The last look at this computer before the hub makes it a device. */
  ready: () => Promise<void>;
}

export interface Approved {
  got: JoinDeviceResponse;
  /** `keychain set` forgets whom this computer trusts: after it the program is asked once more, and trusts the yes again. */
  trustAgain: () => Promise<unknown>;
}

/** Asks, shows the number, waits for the yes and takes this computer's key. Every other end is a stop. */
export async function approval(ctx: Ctx, at: Approval): Promise<Approved> {
  try {
    return await approved(ctx, at);
  } catch (e) {
    if (e instanceof ApiError && e.service === "router" && isRetryable(e)) throw silent(at.host, e);
    throw e;
  }
}

const silent = (host: string, cause: unknown): SetupError =>
  new SetupError("hub_silent", `${host} does not answer.`, "check the address and your network, then run this again.", { cause });

async function approved(ctx: Ctx, at: Approval): Promise<Approved> {
  const { io } = ctx;
  const { hub } = at;
  const byLine = "door" in at.pass;
  let now = draw(io.random.bytes);
  const { sealKey, sealPrivate } = newSealPair();
  const { requestId, host } = await ask(ctx, at, now, sealKey);
  const route = `/v1/join-requests/${requestId}`;
  // From here on every way out takes the request back, so that no phone asks for a computer that is gone.
  let stands = true;
  ctx.exit?.add(async () => {
    if (!stands) return;
    const told = hub.call("POST", `${route}/withdraw`, null, { claim: now.claim }).catch(() => undefined);
    await Promise.race([told, io.clock.sleep(DEFAULTS.setupProgramStopMs)]);
  });
  // The line works once. The proof is made anew by the same command.
  if (byLine) ctx.session.goOn = "Make a new line in Lunafold, under Add a computer";
  at.onAsked();
  // The owner's passkey signs for the hub's own host. A page at another address could only pass on what a hub says.
  if (host !== new URL(`https://${at.host}`).hostname) {
    throw new SetupError("another_address", `Your hub's address is ${host}, not ${at.host}.`, byLine ? NEW_LINE : AGAIN);
  }

  /**
   * The next number for the same request, because the line or the proof is used up. `same`: by the hub's clock the time of
   * this one is not over, so it still counts. null: the hub takes none any more.
   */
  const again = async (): Promise<"new" | "same" | null> => {
    const next = draw(io.random.bytes);
    try {
      opened(await withRetry(io.clock, () => hub.call("POST", `${route}/again`, null, { claim: now.claim, ...next.hashes })));
    } catch (e) {
      if (!(e instanceof ApiError) || e.retryable) throw e;
      if (e.state === "denied") throw denied();
      return e.state === "asks" ? "same" : null;
    }
    now = next;
    return "new";
  };

  let unanswered = 0;
  let wrong = 0;
  let shown: Drawn | undefined;
  const TYPE_IT = "Type this number in Lunafold on your other computer or your phone:";
  io.out.info(TYPE_IT);
  for (;;) {
    if (shown !== now) io.out.block(`\n      ${[...now.number].join(" ")}\n`);
    if (shown === undefined) io.out.info(`The page is https://${at.host}`);
    shown = now;
    const wait = io.out.wait("Waiting for your yes");
    try {
      const answer = await theYes(ctx, hub, route);
      if (answer === "denied") {
        stands = false;
        throw denied();
      }
      if (answer === "nobody") {
        wait.clear();
        const next = unanswered > 0 ? null : await again();
        if (next === "same") continue;
        if (next === null) {
          stands = false;
          throw new SetupError(
            "nobody_answered",
            "Nobody answered. Nothing was changed on this computer.",
            byLine ? NEW_LINE : "run the same command again when you are at your phone or other computer.",
          );
        }
        unanswered++;
        io.out.info(`Nobody answered in ${minutes(DEFAULTS.joinRequestTtlMs)}. Here is a new number:`);
        continue;
      }

      wait.say("Checking the number");
      await at.program();
      const { yes, passkeys } = answer;
      if (yes === undefined || passkeys === undefined) throw badAnswer();
      const check = { yes, passkeys, host, requestId, claim: now.claim, name: at.name, number: now.number, sealPrivate, now: Math.round(at.now()) };
      const { result, oldTokenSha256 } = await io.lunafold.joinCheck(ctx.paths.bin, check);
      if (result === "false") throw notForUs();
      if (result === "wrong_number") {
        wait.clear();
        wrong++;
        // The hub hears of the last wrong one too: it counts them, and the page says it.
        if ((await again()) !== "new" || wrong + unanswered >= DEFAULTS.joinNumbersMax) {
          stands = false;
          throw new SetupError(
            "wrong_numbers",
            wrong === DEFAULTS.joinNumbersMax ? "Three numbers were wrong, so this computer asks no more." : "That was not the number on this computer, so it asks no more.",
            byLine ? NEW_LINE : AGAIN,
          );
        }
        io.out.warn("That was not the number on this computer. Nothing was let in.");
        io.out.info(TYPE_IT);
        continue;
      }

      await at.ready();
      const got = await letIn(ctx, hub, route, { claim: now.claim, ...(oldTokenSha256 === undefined ? {} : { oldTokenSha256 }) }, wait);
      if (got.deploymentId !== parseJoin(yes.statement)?.deploymentId) throw notForUs();
      stands = false;
      return { got, trustAgain: () => io.lunafold.joinCheck(ctx.paths.bin, { ...check, now: Math.round(at.now()) }) };
    } finally {
      wait.clear();
    }
  }
}

const denied = (): SetupError => new SetupError("join_denied", "You said no in Lunafold. Nothing was changed on this computer.");
const notForUs = (): SetupError =>
  new SetupError(
    "yes_not_ours",
    "The hub's answer was not signed for this computer. Nothing was changed.",
    "run the same command again. If it says this again, open your hub's page and look at its passkeys.",
  );

/** Makes the request. What the hub says no to is a stop of its own, and none of them uses up the line or the proof. */
async function ask(ctx: Ctx, at: Approval, now: Drawn, sealKey: string): Promise<JoinOpenResponse> {
  const { io } = ctx;
  const me = { name: at.name, os: platformOf(io).os, arch: laptopArch(ctx), appVersion: ctx.pkg.version, ...now.hashes, sealKey };
  const room = at.roomBytes === undefined ? {} : { roomBytes: at.roomBytes };
  const unknown = (e: unknown) => e instanceof ApiError && e.code === "code_invalid";
  const send = async (key: { door: string } | { accountProof: string }) => {
    const wait = io.out.wait("Asking your hub");
    try {
      return await withRetry(io.clock, () => at.hub.call("POST", "/v1/join-requests", null, { ...me, ...room, ...key }), {
        // A hub that got its secret a moment ago may not know it yet. Three computers that ask already is an answer.
        retryIf: (e) => (isRetryable(e) && (e as ApiError).status !== 429) || ("accountProof" in key && unknown(e)),
      });
    } finally {
      wait.clear();
    }
  };
  try {
    const { pass } = at;
    if ("door" in pass) return opened(await send(pass));
    const first = await send({ accountProof: await pass.prove() }).catch((e: unknown) => {
      if (unknown(e)) return null;
      throw e;
    });
    // Another computer that asks in the same minute puts its own proof in the place of this one.
    return opened(first ?? (await send({ accountProof: await pass.prove() })));
  } catch (e) {
    if (!(e instanceof ApiError) || e.service !== "router") throw e;
    if (unknown(e)) {
      if ("door" in at.pass) {
        throw new SetupError(
          "line_over",
          `This line does not work any more. It lives ${minutes(DEFAULTS.joinDoorTtlMs)} and works once.`,
          `${NEW_LINE} If a computer asks there that is not yours, tap Not mine.`,
        );
      }
      throw new SetupError("proof_refused", "Your hub did not take the proof from Cloudflare.", "run the same command again in a minute.");
    }
    const maker = at.madeOn || "the computer that made it";
    // Typed at that computer, where no `npx.cmd` may be: this space keeps the word as it is (ui/look.ts).
    const npx = `npx${onWindows() ? "\u00a0" : " "}lunafold`;
    // One from before D-863 knows no computer with Windows.
    const noPc = e.status === 422 && e.details.field === "os";
    if (e.status === 404 || noPc) {
      throw new SetupError(
        "hub_too_old",
        `Your hub is an older version and cannot take a computer${noPc ? " with Windows" : ""} yet.`,
        `update it on ${maker}: \`${npx} init\`\nThen run this again.`,
      );
    }
    if (e.status === 429) throw new SetupError("too_many_ask", "Three computers ask already.", `answer them in Lunafold, or wait ${minutes(DEFAULTS.joinRequestTtlMs)}.`);
    // Its page has nobody to sign in yet: only the setup that made it goes on to the passkey.
    if (e.state === "no_passkey") {
      throw new SetupError("no_passkey", "Nobody has confirmed your hub yet, so nobody can say yes.", `run \`${npx}\` again on ${maker}. It goes on from there.`);
    }
    if (e.state === "disk_too_small") {
      throw new SetupError(
        "disk_too_small",
        "Your workspace does not fit on this disk. Lunafold leaves some of it free for your system.",
        // Not with the line in it: the code still works, and an error is what people show around.
        "free some room, or name a folder on another disk: run the same command with `--folder <path>`",
      );
    }
    throw e;
  }
}

/** Asks how the request stands until somebody answered. A network that is away for a moment ends no wait. */
async function theYes({ io: { clock } }: Ctx, hub: RouterClient, route: string): Promise<JoinWaitResponse | "denied" | "nobody"> {
  // This computer's clock counts, whatever the hub's says.
  const until = clock.now() + DEFAULTS.joinRequestTtlMs;
  for (;;) {
    // Asked once more after its end: the yes may have come in the last second.
    const last = clock.now() >= until;
    await clock.sleep(DEFAULTS.joinPollMs);
    try {
      const answer = waited(await hub.call("GET", route, null));
      if (answer.state === "approved") return answer;
      if (answer.state === "denied") return "denied";
      if (answer.state === "ended") return "nobody";
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) return "nobody";
      if (!isRetryable(e)) throw e;
    }
    if (last) return "nobody";
  }
}

/** Shows the claim. The same one gets the same device, so an answer that was lost is asked for again. */
async function letIn(ctx: Ctx, hub: RouterClient, route: string, shows: JoinDeviceRequest, wait: Wait): Promise<JoinDeviceResponse> {
  try {
    const got = deviceOf(await withRetry(ctx.io.clock, () => hub.call("POST", `${route}/device`, null, shows)));
    wait.done("You said yes on your phone or computer.");
    return got;
  } catch (e) {
    if (!(e instanceof ApiError) || e.retryable) throw e;
    if (e.state === "denied") throw denied();
    throw new SetupError("yes_over", "Your yes ended before this computer was ready.", AGAIN);
  }
}
