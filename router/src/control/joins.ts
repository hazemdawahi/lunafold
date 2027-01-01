// Another computer joins (auth.md §4.7, D-720 to D-727): the door of a line, the proof of the Cloudflare account, the
// request with its number, the owner's yes, and the device that the claim gets. Nothing in here waits, and each step is
// one transaction, so two at the same instant come one after the other. Of a code, a proof, a claim and the number on the
// computer's screen the hub has only the SHA-256; a number that the owner typed stands in the text he signed, and is kept
// for a while (`Typed`), because whoever asked has read it there.
import {
  DEFAULTS,
  joinedDeviceId,
  joinNumberText,
  parseJoin,
  type CreateJoinRequest,
  type JoinAgainRequest,
  type JoinDeviceRequest,
  type JoinDeviceResponse,
  type JoinDoorResponse,
  type JoinOpenResponse,
  type JoinRequest,
  type JoinState,
  type JoinWaitResponse,
  type JoinYes,
  type PathProfile,
} from "../../../contracts/ts/src/index.ts";
import { FilesError, validatePath } from "../../../contracts/ts/src/files-service.ts";
import { newSecret, newUserCode, timingSafeEqualString } from "../lib/crypto.ts";
import { newId } from "../lib/ids.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { App } from "./app.ts";
import type { StoredDevice } from "./devices.ts";
import { JoinSteps, type JoinAsk } from "./join-steps.ts";
import { notFound } from "./http.ts";
import { ownerProof } from "./owner-yes.ts";
import { dropYesCeremonies, passkeys } from "./routes-auth.ts";
import { removeDevice } from "./routes-misc.ts";
import type { AuthInput } from "./types.ts";

/** A request in the table. */
interface StoredJoin extends Pick<CreateJoinRequest, "name" | "os" | "arch" | "appVersion" | "claimSha256" | "numberSha256" | "sealKey"> {
  requestId: string;
  via: JoinRequest["via"];
  /** SHA-256 of the door or the proof that it came with. */
  key: string;
  /** SHA-256 of the claim before this one. */
  before?: string;
  /** The numbers so far, this one too, and how many were typed wrong. */
  numbers: number;
  wrong: number;
  /** The last number was wrong too. */
  over?: true;
  /** Another computer showed the line that this one used. */
  lineUsedTwice?: true;
  no?: true;
  yes?: JoinYes;
  deviceId?: string;
  createdAt: number;
  /** How many numbers the owner had typed (`Typed`) when the computer made the one that it shows. */
  after: number;
  expiresAt: number;
  /** The pages know that its time is over. */
  told?: true;
}

/** `in`: its device said `hello`, or was removed. */
type Stands = JoinState | "denied" | "in";

/** The open door. A newer one takes its place. */
interface Door {
  hash: string;
  until: number;
  wrong: number;
}
const DOOR = "join_door";
/** The proofs that count no more, each until its time is over anyway. */
const USED = "join_proofs_used";
type Used = { hash: string; until: number }[];
/** What the owner typed lately, and how many numbers he had typed then. Whoever asked with that request has read it (`state`). */
const TYPED = "join_numbers_typed";
interface Typed {
  count: number;
  numbers: { number: string; nth: number; at: number }[];
}

const PROOF = /^lfj_([0-9]{13})_[A-Za-z0-9_-]{43}$/;
const TTL = DEFAULTS.joinRequestTtlMs;
/** How long a typed number is kept: well after it can still stand on the screen of the computer that made it. */
const LIFE = 2 * DEFAULTS.joinNumbersMax * TTL;

const refused = (state: string) => new FilesError("invalid_state", "the request does not stand so", { state });
const expired = () => new FilesError("expired", "the request is over");
const ring = (j: StoredJoin) => `join:${j.requestId}`;
const typedIn = (yes: JoinYes) => parseJoin(yes.statement)!.number;

export class Joins {
  /** The way with signatures (trust.md §15). What stands below it is for a workspace without a list of machines. */
  readonly steps: JoinSteps;

  constructor(private readonly app: App) {
    this.steps = new JoinSteps(app, (proof, at) => this.takeProof(proof, at));
  }

  private takeProof(proof: string, at: number): boolean {
    const key = sha256HexSync(proof);
    if (!this.proves(proof, key, at)) return false;
    this.use(key, Number(PROOF.exec(proof)![1]) + DEFAULTS.joinDoorTtlMs, at);
    return true;
  }

  /** `POST /v1/join-requests` of a computer with keys. */
  askWithKeys(b: JoinAsk, ip: string | null, at: number): Record<string, unknown> {
    const made = this.steps.ask(b, at);
    if (made !== null) return made;
    this.app.quota.check(at); // a stranger writes nothing after the hub's day
    return this.fail(ip, at);
  }

  /** With a list a passkey of the hub's page lets nobody in: no machine would believe that computer. */
  private onlyOld(): void {
    if (this.steps.on()) throw refused("update");
  }

  /** What a computer that is in reads of the workspace: hints, to choose its folder and to say who made it. */
  about(): Pick<JoinDeviceResponse, "space" | "place" | "plan" | "madeOn" | "madeAt"> {
    const { app } = this;
    const first = this.firstComputer();
    const space = app.files.firstSpace()!;
    return { space, place: placeOf(first.paths, space.spaceId), plan: app.plan, madeOn: first.name, madeAt: app.deployment()!.createdAt };
  }

  // -- the computer that asks --------------------------------------------------------------------

  /** `POST /v1/join-doors`. The code is in this answer and nowhere else. */
  openDoor(at: number): JoinDoorResponse {
    this.onlyOld();
    if (passkeys(this.app).length === 0) throw refused("no_passkey");
    const code = newUserCode();
    const expiresAt = at + DEFAULTS.joinDoorTtlMs;
    this.app.run(() => {
      this.app.db.setMeta(DOOR, { hash: codeHash(code), until: expiresAt, wrong: 0 } satisfies Door);
      this.app.warnings.security("join_door_created", {}, at);
    });
    return { code, command: `npx lunafold join ${this.app.rpId}/${code}`, expiresAt };
  }

  /** `POST /v1/join-requests`. Whatever is wrong with a door or a proof has one answer. */
  ask(b: CreateJoinRequest, ip: string | null, at: number): JoinOpenResponse {
    this.onlyOld();
    const { door, accountProof, name, os, arch, appVersion, claimSha256, numberSha256, sealKey, roomBytes } = b;
    const key = door === undefined ? sha256HexSync(accountProof!) : codeHash(door);
    const out = this.app.run(() => {
      const rows = this.rows();
      // The answer was lost, and the same computer asks again.
      const same = rows.find((j) => j.key === key && j.claimSha256 === claimSha256 && j.numberSha256 === numberSha256);
      if (same !== undefined && this.stands(same) === "asks" && at < same.expiresAt) return this.opened(same);
      if (!(door === undefined ? this.proves(accountProof!, key, at) : this.fits(key, ip, at))) {
        // The line of a request that stands: its card says so, and whoever asks here learns nothing.
        const first = door === undefined ? undefined : rows.find((j) => j.key === key && at < j.expiresAt && j.lineUsedTwice !== true);
        if (first !== undefined) {
          this.save({ ...first, lineUsedTwice: true });
          this.app.statusChanged();
        }
        return null;
      }
      this.needRoom(rows, at);
      if (passkeys(this.app).length === 0) throw refused("no_passkey");
      if (roomBytes !== undefined && this.app.keep.bytesFor(this.app.files.firstSpace()) > roomBytes) throw refused("disk_too_small");
      if (door !== undefined) this.app.db.deleteMeta(DOOR);
      else this.use(key, Number(PROOF.exec(accountProof!)![1]) + DEFAULTS.joinDoorTtlMs, at);
      const via = door === undefined ? "account" : "line";
      const j: StoredJoin = { requestId: newId("jrq_", at), via, name, os, arch, appVersion, claimSha256, numberSha256, ...(sealKey === undefined ? {} : { sealKey }), key, numbers: 1, wrong: 0, createdAt: at, after: this.typed().count, expiresAt: at + TTL };
      this.save(j);
      this.rings(j, at);
      return this.opened(j);
    });
    return out ?? this.fail(ip, at);
  }

  /** Whether this is the open door. A wrong code counts against it, and the last one closes it. */
  private fits(hash: string, ip: string | null, at: number): boolean {
    const door = this.app.db.getMeta<Door>(DOOR);
    if (door === null || at >= door.until) return false;
    if (door.hash === hash) return true;
    if (this.app.rate.spent("code", ip, at) !== null) return false; // else one address would close every line
    if (door.wrong + 1 >= DEFAULTS.joinDoorMaxTries) this.app.db.deleteMeta(DOOR);
    else this.app.db.setMeta(DOOR, { ...door, wrong: door.wrong + 1 });
    return false;
  }

  /** Whether the proof is the one whose hash is the Worker's secret, from these minutes, and new here. */
  private proves(proof: string, hash: string, at: number): boolean {
    const made = PROOF.exec(proof);
    if (made === null || !timingSafeEqualString(hash, this.app.env.LUNAFOLD_JOIN_SHA256 ?? "")) return false;
    return Math.abs(at - Number(made[1])) < DEFAULTS.joinDoorTtlMs && !this.used(at).some((u) => u.hash === hash);
  }

  private used(at: number): Used {
    return (this.app.db.getMeta<Used>(USED) ?? []).filter((u) => at < u.until);
  }

  private use(hash: string, until: number, at: number): void {
    this.app.db.setMeta(USED, [...this.used(at), { hash, until }]);
  }

  /**
   * Whether the typed number is the one that the computer made, and made before anybody typed it: a number that somebody
   * learned from another request opens nothing (D-722).
   */
  private opens(claim: string, yes: JoinYes, j: StoredJoin): boolean {
    const number = typedIn(yes);
    const first = this.typed().numbers.find((t) => t.number === number);
    return sha256HexSync(joinNumberText(claim, number)) === j.numberSha256 && (first === undefined || first.nth > j.after);
  }

  private typed(): Typed {
    return this.app.db.getMeta<Typed>(TYPED) ?? { count: 0, numbers: [] };
  }

  private needRoom(rows: StoredJoin[], at: number): void {
    const open = rows.filter((j) => at < j.expiresAt && ["asks", "approved"].includes(this.stands(j)));
    if (open.length < DEFAULTS.joinRequestsOpenMax) return;
    const retryAfterMs = Math.max(1000, Math.min(...open.map((j) => j.expiresAt)) - at);
    throw new FilesError("rate_limited", "other computers wait for the owner already", { retryAfterMs });
  }

  private opened(j: StoredJoin): JoinOpenResponse {
    return { requestId: j.requestId, host: this.app.rpId, expiresAt: j.expiresAt };
  }

  /** `GET /v1/join-requests/{id}`. The yes stays there until the device says `hello`: a run that was cut goes on with it. */
  state(id: string, at: number): JoinWaitResponse {
    const j = this.find(id) ?? notFound("no such request");
    const stands = this.stands(j);
    const { expiresAt } = j;
    if (stands === "denied") return { state: "denied", expiresAt };
    if (at >= expiresAt || stands === "wrong_number" || stands === "in") return { state: "ended", expiresAt };
    if (stands === "asks") return { state: "asks", expiresAt };
    return { state: "approved", expiresAt, yes: j.yes!, passkeys: ownerProof(this.app, at).passkeys };
  }

  /** `POST /v1/join-requests/{id}/again`: the number was wrong, or nobody answered. */
  again(id: string, b: JoinAgainRequest, ip: string | null, at: number): JoinOpenResponse {
    const claim = sha256HexSync(b.claim);
    const out = this.app.run(() => {
      const j = this.find(id);
      if (j === null) return null;
      const stands = this.stands(j);
      const late = at >= j.expiresAt;
      // The answer was lost, and the same computer asks again.
      if (claim === j.before && b.claimSha256 === j.claimSha256 && b.numberSha256 === j.numberSha256 && stands === "asks" && !late) return this.opened(j);
      if (claim !== j.claimSha256) return null;
      if (stands === "denied") throw refused(stands);
      if (stands === "joined" || stands === "in") throw refused("joined");
      if (stands === "wrong_number" || at >= j.expiresAt + TTL) throw expired();
      if (stands === "asks" && !late) throw refused(stands); // else a number could be read from another screen first
      if (stands === "approved") {
        if (!this.opens(b.claim, j.yes!, j)) this.wrong(j, j.numbers >= DEFAULTS.joinNumbersMax, at);
        else if (!late) throw refused(stands);
      }
      if (j.numbers >= DEFAULTS.joinNumbersMax) return expired(); // not thrown: a wrong number stays counted
      if (late) this.needRoom(this.rows(), at);
      const { yes: _yes, told: _told, ...rest } = j;
      const next: StoredJoin = { ...rest, before: claim, claimSha256: b.claimSha256, numberSha256: b.numberSha256, numbers: j.numbers + 1, after: this.typed().count, expiresAt: at + TTL };
      this.save(next);
      this.endCeremonies(id);
      if (late) this.rings(next, at);
      this.app.statusChanged();
      return this.opened(next);
    });
    if (out instanceof FilesError) throw out;
    return out ?? this.fail(ip, at);
  }

  /**
   * `POST /v1/join-requests/{id}/device`: the computer checked the yes and shows its claim. The same claim gets the same
   * device, with a new token that ends the one before, until that device says `hello`. `oldTokenSha256` is of the key that
   * the computer had: the device that it was goes in the same step, so its name is free, and the servers that it added are
   * the new one's.
   */
  letIn(id: string, { claim, oldTokenSha256 }: JoinDeviceRequest, { ip, network }: Pick<AuthInput, "ip" | "network">, at: number): JoinDeviceResponse {
    this.onlyOld();
    const out = this.app.run(() => {
      const j = this.find(id);
      if (j === null || sha256HexSync(claim) !== j.claimSha256) return null;
      const stands = this.stands(j);
      if (stands === "denied" || stands === "wrong_number") throw refused(stands);
      if (stands === "in" || at >= j.expiresAt) throw expired();
      if (stands === "asks") throw refused(stands);
      if (!this.opens(claim, j.yes!, j)) {
        this.wrong(j, true, at);
        return refused("wrong_number"); // not thrown: it stays counted
      }
      const { app } = this;
      const was = app.db.one<{ subject: string }>("SELECT subject FROM cred WHERE kind = 'device' AND hash = ?", oldTokenSha256 ?? "");
      const old = app.devices.active().find((d) => d.kind === "laptop" && d.deviceId === was?.subject && d.deviceId !== j.deviceId);
      if (old !== undefined) removeDevice(app, old, at);
      const d = j.deviceId === undefined ? this.newDevice(j, claim, network, at) : app.devices.get(j.deviceId)!;
      if (was !== null) for (const s of app.devices.active()) if (s.addedBy === was.subject) app.devices.save(Object.assign(s, { addedBy: d.deviceId }));
      const token = newSecret("lfd_");
      app.db.run("DELETE FROM cred WHERE kind = 'device' AND subject = ?", d.deviceId);
      app.db.run("INSERT INTO cred (hash, kind, subject, state, created_at, expires_at) VALUES (?, 'device', ?, 'current', ?, NULL)", sha256HexSync(token), d.deviceId, at);
      app.statusChanged();
      return { deploymentId: app.deployment()!.deploymentId, device: app.deviceView(d), token, ...this.about() };
    });
    if (out instanceof FilesError) throw out;
    return out ?? this.fail(ip, at);
  }

  /** `POST /v1/join-requests/{id}/withdraw`: the computer stopped before it was in, so nobody is asked for it any more. */
  withdraw(id: string, claim: string, ip: string | null, at: number): void {
    const done = this.app.run(() => {
      const j = this.find(id);
      if (j === null || sha256HexSync(claim) !== j.claimSha256) return false;
      if (j.deviceId !== undefined) throw refused("joined");
      this.app.db.run("DELETE FROM joins WHERE id = ?", id);
      this.answered(j);
      return true;
    });
    if (!done) this.fail(ip, at);
  }

  /** Its id has the ULID of the request that the owner signed, so his yes is for this device alone (values.md §10.2). */
  private newDevice(j: StoredJoin, claim: string, network: string | undefined, at: number): StoredDevice {
    const { app } = this;
    const { name, os, arch, appVersion } = j;
    // Two that nobody can be any more: one whose run was killed before it kept its token, and one that lost it to a recovery (auth.md §6).
    for (const d of app.devices.active()) {
      if (d.kind !== "laptop" || (d.joinedAs ?? d.name) !== name) continue;
      const token = app.db.one<{ at: number | null }>("SELECT max(created_at) AS at FROM cred WHERE kind = 'device' AND subject = ?", d.deviceId)?.at ?? null;
      if (token === null || (d.joinedAs !== undefined && d.lastSeenAt === null && at >= token + TTL)) removeDevice(app, d, at);
    }
    const d = app.devices.create("laptop", app.devices.freeName(name), at, { deviceId: joinedDeviceId(j.requestId), os, arch, appVersion, joinedAs: name });
    this.save({ ...j, deviceId: d.deviceId });
    app.computers.joined(d, j.sealKey, { ...j.yes!, claim }, network, at);
    app.warnings.security("join_device_created", { deviceId: d.deviceId, name: d.name, via: j.via }, at);
    return d;
  }

  /** The computer that made the deployment, also when it was removed since. */
  private firstComputer(): StoredDevice {
    const made = this.app.devices.list().filter((d) => d.kind === "laptop" && d.primary);
    return made.find((d) => d.revokedAt === null) ?? made.at(-1) ?? this.app.devices.primaryLaptop()!;
  }

  /** The claim showed that the owner typed another number than the computer's. */
  private wrong(j: StoredJoin, last: boolean, at: number): void {
    j.wrong += 1;
    if (last) j.over = true;
    this.save(j);
    this.app.warnings.security("join_wrong_number", { name: j.name }, at);
    this.app.statusChanged();
  }

  // -- the owner -----------------------------------------------------------------------------------

  /** The request, while a yes can be for it. */
  asking(id: string, at: number): StoredJoin {
    const j = this.find(id) ?? notFound("no such request");
    const stands = this.stands(j);
    if (stands !== "denied" && at >= j.expiresAt) throw expired();
    if (stands !== "asks") throw refused(stands === "in" ? "joined" : stands);
    return j;
  }

  /** `POST /v1/join-requests/{id}/yes`, once verifyAssertion checked it. It counts for joinRequestTtlMs from now. */
  yes(id: string, yes: JoinYes, at: number): JoinRequest {
    return this.app.run(() => {
      const j = this.asking(id, at);
      if (parseJoin(yes.statement)!.claimSha256 !== j.claimSha256) throw refused("asks"); // the computer shows a new number since
      const { told: _told, ...rest } = j;
      const next: StoredJoin = { ...rest, yes, expiresAt: at + TTL };
      this.save(next);
      const { count, numbers } = this.typed();
      const lately = numbers.filter((t) => at < t.at + LIFE);
      const number = typedIn(yes);
      if (!lately.some((t) => t.number === number)) this.app.db.setMeta(TYPED, { count: count + 1, numbers: [...lately, { number, nth: count + 1, at }] } satisfies Typed);
      this.answered(next);
      return this.view(next);
    });
  }

  /** `POST /v1/join-requests/{id}/deny`. It also takes back a yes that the computer has not used. */
  deny(id: string): void {
    this.app.run(() => {
      const j = this.find(id) ?? notFound("no such request");
      if (j.deviceId !== undefined) throw new FilesError("already_resolved", "the computer is in already", { resolvedBy: "joined" });
      this.save({ ...j, no: true });
      this.answered(j);
    });
  }

  private answered(j: StoredJoin): void {
    this.app.notify.close(ring(j));
    this.endCeremonies(j.requestId);
    this.app.statusChanged();
  }

  private endCeremonies(id: string): void {
    dropYesCeremonies(this.app, "join", (statement) => parseJoin(statement)?.requestId === id);
  }

  private rings(j: StoredJoin, at: number): void {
    this.app.notify.deviceAsks(ring(j), j.name, "computer", "/#/", j.expiresAt, at);
    this.app.statusChanged();
  }

  // -- what ends them ------------------------------------------------------------------------------

  /** This passkey was deleted: no computer would take its yes any more. */
  passkeyGone(passkeyId: string, at: number): void {
    for (const j of this.rows()) {
      if (this.stands(j) !== "approved" || at >= j.expiresAt || parseJoin(j.yes!.statement)!.passkeyId !== passkeyId) continue;
      this.save({ ...j, expiresAt: at, told: true });
      this.app.statusChanged();
    }
  }

  /** A recovery ends every door and request (auth.md §6), and a proof that was not used yet. */
  wipe(at: number): void {
    this.app.db.run("DELETE FROM joins");
    this.steps.wipe();
    this.app.db.deleteMeta(DOOR);
    const secret = this.app.env.LUNAFOLD_JOIN_SHA256;
    // The time in a proof can be joinDoorTtlMs ahead, and it counts for as long after that.
    if (secret !== undefined) this.use(secret, at + 2 * DEFAULTS.joinDoorTtlMs, at);
  }

  /** The alarm: the pages hear that a time is over, and a request that can not go on goes. */
  tick(at: number): void {
    for (const j of this.rows()) {
      if (at >= j.expiresAt + TTL) this.app.db.run("DELETE FROM joins WHERE id = ?", j.requestId);
      else if (at >= j.expiresAt && j.told !== true) {
        this.save({ ...j, told: true });
        this.app.notify.close(ring(j));
        this.app.statusChanged();
      }
    }
  }

  nextDeadline(): number | null {
    const next = Math.min(...this.rows().map((j) => (j.told === true ? j.expiresAt + TTL : j.expiresAt)));
    return Number.isFinite(next) ? next : null;
  }

  // -- the list ------------------------------------------------------------------------------------

  /** `DeploymentStatus.connects`. */
  connects(): string[] {
    return passkeys(this.app).length === 0 || this.steps.on() ? [] : ["computer"];
  }

  /** `DeploymentStatus.joins`, the newest first. */
  list(at: number): JoinRequest[] {
    return [...this.old(at), ...this.steps.waiting(at)].reverse();
  }

  private old(at: number): JoinRequest[] {
    return this.rows()
      .filter((j) => at < j.expiresAt && !["denied", "in"].includes(this.stands(j)))
      .map((j) => this.view(j));
  }

  private stands(j: StoredJoin): Stands {
    if (j.no === true) return "denied";
    if (j.over === true) return "wrong_number";
    if (j.yes === undefined) return "asks";
    if (j.deviceId === undefined) return "approved";
    const d = this.app.devices.get(j.deviceId);
    return d === null || d.lastSeenAt !== null || d.revokedAt !== null ? "in" : "joined";
  }

  private view(j: StoredJoin): JoinRequest {
    const { requestId, via, name, os, arch, wrong, lineUsedTwice, deviceId, createdAt, expiresAt } = j;
    const said = { ...(wrong === 0 ? {} : { wrongNumbers: wrong }), ...(lineUsedTwice === undefined ? {} : { lineUsedTwice }), ...(j.sealKey !== undefined && this.app.values.any() ? { values: true as const } : {}), ...(deviceId === undefined ? {} : { deviceId }) };
    return { requestId, via, state: this.stands(j) as JoinState, name, os, arch, ...said, createdAt, expiresAt };
  }

  // -- the table -----------------------------------------------------------------------------------

  /** The oldest first: an id starts with its time. */
  private rows(): StoredJoin[] {
    return this.app.db.all<{ data: string }>("SELECT data FROM joins ORDER BY id").map((r) => JSON.parse(r.data) as StoredJoin);
  }

  private find(id: string): StoredJoin | null {
    const row = this.app.db.one<{ data: string }>("SELECT data FROM joins WHERE id = ?", id);
    return row === null ? null : (JSON.parse(row.data) as StoredJoin);
  }

  private save(j: StoredJoin): void {
    this.app.db.run("INSERT INTO joins (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", j.requestId, JSON.stringify(j));
  }

  /** Not in the transaction: a failure is counted (auth.md §10), and this request fails. */
  private fail(ip: string | null, at: number): never {
    throw this.app.rate.fail("code", ip, at, new FilesError("code_invalid", "the code is unknown, used or expired"));
  }
}

/** A code as somebody types it: in any case of letters, with the line in it or not. */
const codeHash = (code: string): string => sha256HexSync(code.toUpperCase().replace(/[^A-Z0-9]/g, ""));

/** Where the space lies on a computer, below its home folder; null when it is not in there, or no `hello` said it. */
export function placeOf(paths: PathProfile | null, spaceId: string): string | null {
  // A PC's path starts with the letter of its disk, and a name in it is the same in any case of letters.
  const onPc = /^[a-z]:\\/i.test(String(paths?.home));
  const parts = (path: unknown) =>
    typeof path === "string" && (onPc || path.startsWith("/")) ? path.normalize("NFC").split(onPc ? /[\\/]/ : "/").filter((s) => s !== "" && s !== ".") : null;
  const same = (a: string, b = "") => a === b || (onPc && a.toLowerCase() === b.toLowerCase());
  const home = parts(paths?.home);
  const folder = parts(paths?.spaces?.[spaceId]);
  if (home === null || folder === null || !home.every((s, i) => same(s, folder[i]))) return null;
  const place = folder.slice(home.length).join("/");
  try {
    validatePath(place);
    return place;
  } catch {
    return null;
  }
}
