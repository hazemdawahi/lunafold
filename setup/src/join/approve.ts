// What setup itself does for a computer that joins (contracts/trust.md §15): it looks whether a hub is there, makes the proof that
// the person holds the Cloudflare account, and reads what the program says of the workspace.
import type { Ctx } from "../context.ts";
import { type Plan, TOKEN_PREFIXES } from "../contract.ts";
import { ApiError, SetupError } from "../errors.ts";
import { asObject, asString } from "../io/http.ts";
import type { RouterClient, TrustAnswer } from "../io/types.ts";
import { validateDeviceName } from "../lib/names.ts";
import { isRetryable, withRetry } from "../lib/retry.ts";
import { sha256Hex } from "../lib/tokens.ts";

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

const silent = (host: string, cause: unknown): SetupError =>
  new SetupError("hub_silent", `${host} does not answer.`, "check the address and your network, then run this again.", { cause });

/** `lfj_<time>_<random>`: the proof, and what the hub's secret gets of it. */
export function newProof(bytes: (n: number) => Uint8Array, now: number): { proof: string; sha256: string } {
  const proof = `${TOKEN_PREFIXES.joinProof}${now}_${Buffer.from(bytes(32)).toString("base64url")}`;
  return { proof, sha256: sha256Hex(proof) };
}

/** What this computer needs to know of the workspace that it is in now. */
export interface Joined {
  deploymentId: string;
  device: { deviceId: string; name: string };
  space: { spaceId: string; name: string; totalBytes: number };
  plan: Plan;
  /** Where the folder lies on the computer that made the workspace, below its home folder. */
  place: string | null;
}

/** The names in it came through the hub, so it is read as a stranger's. */
export function joinedBy(answer: TrustAnswer): Joined {
  const o = asObject(answer);
  const [device, space] = [asObject(o.device), asObject(o.space)];
  const ids = [
    ["dep_", o.deploymentId],
    ["dev_", device.deviceId],
    ["spc_", space.spaceId],
  ].every(([prefix, id]) => typeof id === "string" && id.startsWith(String(prefix)) && /^[a-z]{3}_[0-9a-z]{26}$/.test(id));
  const named = typeof space.name === "string" && validateDeviceName(asString(device.name) ?? "") === null;
  if (!ids || !named) {
    throw new SetupError("hub_answer_unknown", "Your hub gave an answer that setup cannot read.", "run the same command again.");
  }
  return {
    ...(o as unknown as Joined),
    space: { ...(space as Joined["space"]), totalBytes: typeof space.totalBytes === "number" ? space.totalBytes : 0 },
    // After a run that was cut the program knows the list alone. The free plan is the one that asks less of the hub.
    plan: o.plan === "paid" ? "paid" : "free",
    place: asString(o.place),
  };
}
