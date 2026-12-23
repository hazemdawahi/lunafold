// The owner's yes to Auto mode and Bypass permissions (auth.md §4.5, D-370 to D-379): one passkey assertion over a text
// that says what it allows. The router checks it as it checks a sign-in and hands it, with the passkeys' public keys, to
// every device, which checks it itself. It ends when the owner takes it back or recovers.
import { cose, decodeCredentialPublicKey, isoBase64URL } from "@simplewebauthn/server/helpers";
import {
  ASK_FIRST_AGENT_MODES,
  DEFAULT_SESSION_MODE,
  DEFAULTS,
  NEVER_REMOTE_SESSION_MODES,
  OWNER_YES_MODES,
  type OwnerPasskey,
  type OwnerProof,
  type OwnerYes,
  type OwnerYesStatement,
  type OwnerYesStatus,
} from "../../../contracts/ts/src/index.ts";
import type { App } from "./app.ts";
import type { Db } from "./db.ts";
import type { StoredPasskey } from "./routes-auth.ts";

/** The yes that stands. Devices need the key of the passkey that gave it also once that passkey is deleted. */
interface StandingYes extends Omit<OwnerYesStatus, "refusedBy"> {
  yes: OwnerYes;
  passkey: OwnerPasskey;
}
const META = "owner_yes";
/** The `at` of the newest yes that ended (D-373). */
const ENDED = "owner_yes_ended_at";
/** The devices that refused a mode of the yes that stands and took none after (files-api.md §14.1). */
const REFUSED = "owner_yes_refused_by";
/** What reading the yes needs: the App, or the host of the sessions. */
type Host = { readonly db: Db };

export function standingYes(app: Host): StandingYes | null {
  return app.db.getMeta<StandingYes>(META);
}

/** Whether a session gets into `mode` only by the owner's pick, once he said yes (modes.md §6.1). */
export function needsYes(mode: string | null): boolean {
  return (OWNER_YES_MODES as readonly (string | null)[]).includes(mode);
}

/** Whether the agent asks before every change in `mode`, so that the mode grants nothing (auth.md §4.4). */
export function asksFirst(mode: string | null): boolean {
  return (ASK_FIRST_AGENT_MODES as readonly (string | null)[]).includes(mode);
}

/** Whether the yes stands for `agent`: one yes covers all of OWNER_YES_MODES, whichever was picked first. */
export function yesCovers(app: Host, agent: string): boolean {
  const modes: unknown = standingYes(app)?.modes[agent];
  return Array.isArray(modes) && OWNER_YES_MODES.every((m) => modes.includes(m));
}

/**
 * D-379: whether a device checks the yes itself (capability `owner_yes`). An older one would take a mode of
 * OWNER_YES_MODES on the router's word alone, so the router gives it none and asks for its update.
 */
export function checksYes(d: { capabilities: readonly string[] }): boolean {
  return d.capabilities.includes("owner_yes");
}

/**
 * D-342, D-370: the web picks a mode in which a model or nothing answers a permission question only with the owner's
 * yes, and `dontAsk` never. A device checks its own list, and the yes, itself.
 */
export function modeAllowed(app: Host, agent: string, mode: string): boolean {
  return !(NEVER_REMOTE_SESSION_MODES as readonly string[]).includes(mode) || (needsYes(mode) && yesCovers(app, agent));
}

/**
 * What every `welcome` and `settings.changed` tells a device about the owner. While no yes stands it also says up to
 * when none counts (D-373): the newest one that ended, and every time before a ceremony that can still be open. So a
 * device that was away while a yes was given and taken back takes no copy of it later.
 */
export function ownerProof(app: App, at: number): OwnerProof {
  const standing = standingYes(app);
  const passkeys = app.db.all<{ data: string }>("SELECT data FROM passkey").map((r) => ownerPasskey(JSON.parse(r.data) as StoredPasskey));
  // A ceremony is open for webauthnChallengeTtlMs, its last millisecond included, and its yes is dated at its start.
  if (standing === null) return { passkeys, yes: null, endedAt: Math.max(app.db.getMeta<number>(ENDED) ?? 0, at - DEFAULTS.webauthnChallengeTtlMs - 1) };
  if (!passkeys.some((p) => p.passkeyId === standing.passkey.passkeyId)) passkeys.push(standing.passkey);
  return { passkeys, yes: standing.yes };
}

/** The yes that stands, as the status shows it (files-api.md §14.1); `present`: whether a device is still one of the deployment's. */
export function yesStatus(app: Host, present: (deviceId: string) => boolean): OwnerYesStatus | null {
  const standing = standingYes(app);
  if (standing === null) return null;
  const refusedBy = (app.db.getMeta<string[]>(REFUSED) ?? []).filter(present);
  return { at: standing.at, modes: standing.modes, ...(refusedBy.length > 0 ? { refusedBy } : {}) };
}

/** A device refused a mode of the yes that stands (it does not know the passkey that gave it, auth.md §4.5), or took one. */
export function noteYesAnswer(host: Host & { statusChanged(): void }, deviceId: string, refused: boolean): void {
  const before = host.db.getMeta<string[]>(REFUSED) ?? [];
  if (standingYes(host) === null || before.includes(deviceId) === refused) return;
  host.db.setMeta(REFUSED, refused ? [...before, deviceId] : before.filter((d) => d !== deviceId));
  host.statusChanged();
}

/** Keeps the yes that `passkey` gave and tells every device. The caller verified `assertion` over the hash of `statement`. */
export function giveYes(app: App, statement: string, passkey: StoredPasskey, assertion: Record<string, unknown>): void {
  // The bytes that were verified, in the one form the contract has for them: base64url with no padding.
  const part = (name: string) => isoBase64URL.fromBuffer(isoBase64URL.toBuffer(assertion[name] as string));
  const yes: OwnerYes = { statement, clientDataJSON: part("clientDataJSON"), authenticatorData: part("authenticatorData"), signature: part("signature") };
  const { at, modes } = JSON.parse(statement) as OwnerYesStatement;
  app.db.setMeta(META, { yes, passkey: ownerPasskey(passkey), at, modes } satisfies StandingYes);
  app.db.deleteMeta(REFUSED);
  app.settingsChanged();
  app.statusChanged();
}

/**
 * The owner took his yes back, or recovered (D-373). Every pick and default that needed it goes too, and so does a
 * ceremony that is still open for one: a device never takes a yes that is older than one that ended. What the yes let
 * through for a laptop goes with it (D-378): a request or a wish that still waits, and the mode a session may come back
 * to a laptop in, count there again only when the agent asks first in that mode.
 */
export function endYes(app: App, at: number): void {
  const standing = standingYes(app);
  if (standing === null) return;
  app.db.deleteMeta(META);
  app.db.setMeta(ENDED, Math.max(app.db.getMeta<number>(ENDED) ?? 0, standing.at));
  app.db.run("DELETE FROM ceremony WHERE json_extract(data, '$.yes') IS NOT NULL");
  for (const s of app.sessions.store.list()) {
    const w = s.agentModeWish ?? null;
    const before = JSON.stringify([s.request, w, s.pickedModeId, s.laptopModeId]);
    if (s.request !== null) {
      if (needsYes(s.request.agentModeId)) s.request.agentModeId = DEFAULT_SESSION_MODE;
      s.request.laptopOk &&= asksFirst(s.request.agentModeId ?? DEFAULT_SESSION_MODE);
    } else if (s.pickedModeId) {
      s.pickedModeId = null;
      // A device that runs the session changes it at once, when it reads `owner`. The wish is for the next one, or for a
      // device that is still starting the agent.
      const runs = s.holderReported;
      s.agentModeWish = { agentModeId: DEFAULT_SESSION_MODE, at, epoch: runs ? s.epoch : null, state: runs ? "skipped" : "waiting", laptopOk: true };
    } else if (w !== null) w.laptopOk &&= asksFirst(w.agentModeId);
    s.laptopModeId = null;
    if (JSON.stringify([s.request, s.agentModeWish ?? null, s.pickedModeId, s.laptopModeId]) !== before) app.sessions.touch(s, at);
  }
  const named = Object.entries(app.settings().newSessionModes ?? {}).filter(([, mode]) => needsYes(mode));
  app.updateSettings({ newSessionModes: Object.fromEntries(named.map(([agent]) => [agent, DEFAULT_SESSION_MODE])) }, at);
}

// -- public keys ----------------------------------------------------------------------------------

/** A passkey as devices get it: its key as a SubjectPublicKeyInfo, which every crypto library reads. */
function ownerPasskey(p: StoredPasskey): OwnerPasskey {
  return { passkeyId: p.passkeyId, publicKey: spki(p.publicKey) };
}

const hex = (s: string) => s.match(/../g)!.map((b) => parseInt(b, 16));
/** What comes before the bytes of the key: P-256 (RFC 5480 §2, uncompressed) and Ed25519 (RFC 8410 §4). */
const P256 = hex("3059301306072a8648ce3d020106082a8648ce3d03010703420004");
const ED25519 = hex("302a300506032b6570032100");
const RSA_ENCRYPTION = hex("300d06092a864886f70d0101010500");

/** One DER value: tag, length and content. */
function der(tag: number, ...content: Iterable<number>[]): number[] {
  const c = content.flatMap((part) => [...part]);
  const n = c.length;
  return [tag, ...(n < 128 ? [n] : n < 256 ? [0x81, n] : [0x82, n >> 8, n & 255]), ...c];
}

/** A DER INTEGER of unsigned big-endian bytes: no leading zeros, but one before a high bit. */
function derUint(bytes: Uint8Array): number[] {
  const v = bytes.subarray(bytes.findIndex((b) => b !== 0));
  return der(0x02, v[0]! > 127 ? [0] : [], v);
}

/** The SubjectPublicKeyInfo of a COSE key (WebAuthn's form) of the algorithms a passkey may have here, both base64url. */
function spki(key: string): string {
  const k = decodeCredentialPublicKey(isoBase64URL.toBuffer(key));
  const { x, y, n, e } = cose.COSEKEYS;
  let out: number[];
  if (cose.isCOSEPublicKeyEC2(k)) out = [...P256, ...k.get(x)!, ...k.get(y)!];
  else if (cose.isCOSEPublicKeyOKP(k)) out = [...ED25519, ...k.get(x)!];
  else if (cose.isCOSEPublicKeyRSA(k)) out = der(0x30, RSA_ENCRYPTION, der(0x03, [0], der(0x30, derUint(k.get(n)!), derUint(k.get(e)!))));
  else throw new Error("a passkey with a key of an unknown type");
  return isoBase64URL.fromBuffer(Uint8Array.from(out));
}
