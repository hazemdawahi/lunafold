import { D, joinedDeviceId, joinNumberText, parseJoin } from "../contract.ts";
import { parseValuesYes, type OpenedCopy, type OwnerCopy, type SealKey, type ValuesComputer, type ValuesView } from "../../../../contracts/ts/src/values.ts";
import { valuesApi } from "../api/values.ts";
import type { OpenedKey } from "../auth/keyAsk.ts";
import { serverClock } from "../lib/clock.ts";
import { sha256Hex } from "../lib/format.ts";
import { wipe } from "../lib/ownerkey.ts";
import { open, seal } from "../lib/seal.ts";
import { app, whenSignedOut, type AppState } from "./app.ts";

// The owner's copies of the environment files, for a computer that still lacks them (contracts/values.md §11.4): his passkey
// has opened his key, and this page opens each copy, seals it for that computer and sends it. A value is in the page's
// memory for that moment only, and in no storage, error or log.

/**
 * The key that the owner's yes names for this computer (values.md §10.2): a yes for every project on it, or the statement of
 * its join. That one counts only for the device that came of its request, and with the claim, which says that he typed this
 * computer's number and no other one.
 */
export async function keyNamedBy(c: ValuesComputer): Promise<SealKey | null> {
  if (!c.yes) return null;
  const { statement, claim } = c.yes;
  const says = parseValuesYes(statement);
  if (says) return says.project === null && says.deviceId === c.deviceId ? (says.keys.find((k) => k.deviceId === c.deviceId)?.sealKey ?? null) : null;
  const join = parseJoin(statement);
  if (!join?.sealKey || claim === undefined || c.deviceId !== joinedDeviceId(join.requestId)) return null;
  const typed = (await sha256Hex(claim)) === join.claimSha256 && (await sha256Hex(joinNumberText(claim, join.number))) === join.numberSha256;
  return typed ? join.sealKey : null;
}

/** Its values wait for the hour of a new place (values.md §10.3). */
export const holds = (c: ValuesComputer): boolean => (c.heldUntil ?? 0) > serverClock.now();
/** Whether the owner's key can bring something now. A computer that is on and sends by itself goes first: `waited` says that it had its time. */
export const canOpen = (c: ValuesComputer, waited: boolean): boolean => (c.openable ?? 0) > 0 && !c.apart && !holds(c) && (waited || !c.waits.some((w) => w.why === "coming"));

/**
 * Brings what the owner's copies have, and says how many files that were, and how many did not open; throws where the hub's
 * answers do not fit together.
 */
export async function bring(deviceId: string, { sealKey, keys }: OpenedKey): Promise<{ brought: number; closed: number }> {
  const view = await valuesApi.view();
  const computer = view.computers?.find((c) => c.deviceId === deviceId);
  const named = computer && (await keyNamedBy(computer));
  const passkeyId = view.ownerKeys?.find((k) => k.sealKey === sealKey)?.passkeyId;
  const deploymentId = app.get().status?.deploymentId;
  if (!named || !passkeyId || !deploymentId) throw new Error("The values could not be brought. Try again.");
  const tried = new Set<string>();
  let [brought, closed] = [0, 0];
  for (;;) {
    const answer = await valuesApi.ownerCopies(deviceId, passkeyId);
    if (answer.sealKey !== named) throw new Error("This computer has a new key. Try again.");
    // One that did not go through is asked for again only with another version: this ends in any case.
    const files = answer.files.filter((f) => !tried.has(JSON.stringify([f.spaceId, f.root, f.name, f.version, f.next])));
    if (files.length === 0) return { brought, closed };
    const copies: OpenedCopy[] = [];
    for (const f of files) {
      tried.add(JSON.stringify([f.spaceId, f.root, f.name, f.version, f.next]));
      const copy = await sealedAgain(f).catch(() => null);
      if (copy) copies.push(copy);
      else closed++;
    }
    if (copies.length === 0) continue;
    const { copies: results } = await valuesApi.sendCopies({ deviceId, passkeyId, sealKey: named, copies });
    brought += results.filter((r) => r.status === "stored").length;
  }

  async function sealedAgain({ spaceId, root, name, version, next, replaces, sealed }: OwnerCopy): Promise<OpenedCopy> {
    const place = { kind: "env", deploymentId: deploymentId!, spaceId, root, name } as const;
    const value = await open(keys, { ...place, to: passkeyId!, version }, sealed);
    try {
      return { spaceId, root, name, from: version, version: next, replaces, sealed: await seal(named!, { ...place, to: deviceId, version: next }, value) };
    } finally {
      wipe(value);
    }
  }
}

/**
 * Brings what is missing on a computer as soon as the hub lets it, while the touch that opened the key counts. The owner's
 * computers that are on send first. Where nothing can come this way it ends, and the values wait for a computer.
 */
export async function bringSoon(deviceId: string, opened: OpenedKey): Promise<void> {
  await follow(opened, (view) => view.computers?.find((c) => c.deviceId === deviceId));
}

/** The same for the computer that comes in with this request. The hub lists it from its first hello on. */
export async function bringAfterJoin(requestId: string, opened: OpenedKey): Promise<void> {
  if (await joined(requestId)) await follow(opened, (view) => view.computers?.find((c) => c.deviceId === joinedDeviceId(requestId)), true);
}

let outs = 0;
whenSignedOut(() => void outs++);

async function follow(opened: OpenedKey, find: (view: ValuesView) => ValuesComputer | undefined, comes = false): Promise<void> {
  const at = Date.now();
  const out = outs;
  while (out === outs && Date.now() - at < D.stepUpMaxAgeMs) {
    const view = await valuesApi.view().catch(() => null);
    const c = view && find(view);
    if (view && (c ? !c.openable || !c.yes || c.apart || holds(c) : !comes)) return;
    if (c && canOpen(c, Date.now() - at >= D.ownerKeyAfterMs)) return void (await bring(c.deviceId, opened));
    await new Promise((r) => setTimeout(r, D.webStartReadEveryMs));
  }
}

/** Resolves once the hub says how the request that this page approved went on: true when the computer may be in. */
function joined(requestId: string): Promise<boolean> {
  return new Promise((resolve) => {
    let approved = false;
    const end = (is: boolean) => {
      clearTimeout(timer);
      off();
      resolve(is);
    };
    const look = ({ auth, status }: Pick<AppState, "auth" | "status">) => {
      if (auth === "signed_out") return end(false);
      if (!status) return;
      const join = status.joins?.find((j) => j.requestId === requestId);
      if (!join || join.state === "joined") end(true);
      else if (join.state === "approved") approved = true;
      // Its number was wrong. Before the hub's word on the yes the request still stands there as it was.
      else if (approved) end(false);
    };
    const timer = setTimeout(() => end(false), D.stepUpMaxAgeMs);
    const off = app.subscribe(look);
    look(app.get());
  });
}
