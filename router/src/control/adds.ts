// Adding a server (auth.md §3.1, D-627, D-629): the code that only ever makes a new server, the server that uses it, the
// word that the owner compares, and the list of servers that are not there yet. The routes are in routes-misc.ts.
// Nothing in here waits, and each step is one transaction, so two at the same instant come one after the other.
import {
  DEFAULTS,
  type CreateEnrollmentCodeRequest,
  type EnrollmentCodeResponse,
  type EnrollRequest,
  type EnrollResponse,
  type EnrollWaitingResponse,
  type JsonObject,
  type ServerAdd,
  type ServerAddState,
} from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { SERVER_ADDRESS } from "../../../contracts/ts/src/server-add.ts";
import { newSecret, newUserCode } from "../lib/crypto.ts";
import { newId } from "../lib/ids.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { Db } from "./db.ts";
import type { Devices, StoredDevice } from "./devices.ts";
import { forbid, invalid, notFound, optStr, str } from "./http.ts";
import type { RateLimiter } from "./ratelimit.ts";

/** What an add asks of the rest of the hub and tells it, inside its own transaction. */
export interface AddsHost {
  /** False for a hub whose variables name a machine that a provider starts and stops: a server of the owner's has no place. */
  takes(): boolean;
  /** The line to paste with this code in it (machine.md §6.6), or null while the hub cannot offer one. */
  line(code: string): string | null;
  /** A `security_event`. `message` names the computer and the server. */
  security(event: string, details: JsonObject, at: number, message: string): void;
  /** The status is another one now. */
  changed(): void;
  /** A server shows its word and waits: the owner's phone rings, until `answered`. */
  asks(add: ServerAdd, at: number): void;
  answered(addId: string, at: number): void;
  /** `server` never said hello and loses its place: all that `DELETE /v1/devices/{id}` does, `endCodesOf` too. */
  gone(server: StoredDevice, at: number): void;
}

/** The body of `POST /v1/enrollment-codes` for a new server. */
export type NewServer = Extract<CreateEnrollmentCodeRequest, { for: "new" }>;

/** An add in the table. Of the code and the claim it has nothing but the SHA-256. */
interface StoredAdd {
  addId: string;
  via: ServerAdd["via"];
  name: string | null;
  address?: string;
  /** The computer that adds it. */
  by?: string;
  code: string;
  /** The first claim that used the code: it belongs to that one. Null: a runner without a claim used it, once. */
  claim?: string | null;
  /** Of a line that was used: drawn for its first claim, which is told it at every request. */
  word?: string;
  answer?: "yes" | "no";
  /** The passkey that said yes. */
  passkeyId?: string;
  /** The code let the server in (ssh), or the owner did (line). */
  letInAt?: number;
  /** The server's device, made when it came for its token. */
  deviceId?: string;
  createdAt: number;
  expiresAt: number;
  /** The last sign of the server or of its add, as far as it was stored (`heard`). */
  signAt: number;
  /** When the computer that adds it said that its add ended. A later sign of the server counts more. */
  stoppedAt?: number;
}

/** As ssh takes it, and never an option for ssh: pages show it in a command (files-api.json `ServerAddress`). */
const ADDRESS = { max: 255, pattern: SERVER_ADDRESS };
/** It stands on other computers' terminals too, so nothing in it steers one (common.json `DeviceName`). */
const NAME = { max: DEFAULTS.deviceNameMaxChars, pattern: /^[A-Za-z0-9 _-]+$/ };

export function newServerRequest(b: Record<string, unknown>): NewServer {
  if (b["kind"] !== "machine") throw invalid("kind", "enum");
  if (b["for"] !== "new") throw invalid("for", "enum");
  if (b["via"] === "ssh") return { kind: "machine", for: "new", via: "ssh", name: str(b, "name", NAME), address: str(b, "address", ADDRESS) };
  if (b["via"] !== "line") throw invalid("via", "enum");
  if (b["address"] !== undefined) throw invalid("address", "not_allowed");
  const name = optStr(b, "name", NAME);
  return { kind: "machine", for: "new", via: "line", ...(name === undefined ? {} : { name }) };
}

/** What a server calls itself, as a device name (`hostname` in machine.md §6.2). Nobody knows that server yet: no sentence. */
const deviceName = (hostname: string): string =>
  hostname
    .split(".", 1)[0]!
    .slice(0, DEFAULTS.deviceNameMaxChars)
    .replace(/[^A-Za-z0-9_-]/gu, "-")
    .replace(/^-+|-+$/g, "") || "server";

const codeInvalid = () => new FilesError("code_invalid", "the code is unknown, used or expired");

/** How exactly the hub knows after a restart when a waiting server asked last. */
const ROUGH_MS = DEFAULTS.addQuietMs / 10;

/** When the code is over. A server that was let in may come for its token for addQuietMs more, also past the hour. */
const endsAt = (a: StoredAdd): number => Math.max(a.expiresAt, (a.letInAt ?? 0) + DEFAULTS.addQuietMs);

export class Adds {
  /** When a waiting server asked last, to the millisecond. */
  private readonly asked = new Map<string, number>();
  /** The pages know what `changes` brought until then. */
  private toldAt = 0;

  constructor(
    private readonly db: Db,
    private readonly devices: Devices,
    private readonly rate: RateLimiter,
    private readonly host: AddsHost,
  ) {}

  // -- the code --------------------------------------------------------------------------------

  /**
   * `POST /v1/enrollment-codes`: a computer adds a server over SSH, the web app, after a step-up, by a line. The code is in
   * this answer and nowhere else.
   */
  makeCode(by: { deviceId: string } | { web: true }, req: NewServer, at: number): EnrollmentCodeResponse {
    return this.tx(() => {
      const computer = "web" in by ? null : this.devices.get(by.deviceId);
      if (!("web" in by) && (computer?.kind !== "laptop" || computer.revokedAt !== null)) forbid("only a computer of this hub adds a server");
      if ((computer === null) !== (req.via === "line")) forbid("a computer adds a server over SSH, and the web app by a line");
      const address = req.via === "ssh" ? { address: req.address } : {};
      this.needPlace(at, req);
      const code = newSecret("lfe_");
      const command = req.via === "line" ? this.host.line(code) : undefined;
      if (command === null) throw new FilesError("invalid_state", "this hub cannot offer a line", { state: "no_line" });
      const add: StoredAdd = {
        addId: newId("add_", at),
        via: req.via,
        name: req.name ?? null,
        ...address,
        ...(computer === null ? {} : { by: computer.deviceId }),
        code: sha256HexSync(code),
        createdAt: at,
        expiresAt: at + DEFAULTS.enrollmentCodeTtlMs,
        signAt: at,
      };
      // It takes the place of the older line, or of this computer's older one for this address: two computers that add one
      // server do not end each other's code, and no computer ends the owner's line. When its maker has too many, the oldest
      // goes.
      const rows = this.rows().filter((a) => a.by === add.by);
      const out = rows.filter((a) => a.address === add.address);
      const rest = rows.filter((a) => !out.includes(a));
      if (rest.length >= DEFAULTS.enrollmentCodesOpenMax) out.push(rest[0]!);
      for (const a of out) this.drop(a, at);
      this.save(add);
      this.host.changed();
      this.host.security(
        "enrollment_code_created",
        { via: add.via, ...(add.by === undefined ? {} : { by: add.by }), ...(add.name === null ? {} : { name: add.name }) },
        at,
        computer === null ? "The web app made a line for a new server" : `${computer.name} adds the new server ${add.name}`,
      );
      return { code, expiresAt: add.expiresAt, addId: add.addId, ...(command === undefined ? {} : { command }) };
    });
  }

  // -- the server that uses it -----------------------------------------------------------------

  /** `POST /v1/enroll` with a code that is no admin's: `201` with a device and its token, or `202` for a line that waits. */
  enroll(req: EnrollRequest, ip: string | null, at: number): EnrollResponse | EnrollWaitingResponse {
    const out = this.tx(() => this.use(req, at));
    if (out !== null) return out;
    // A server that the hub knows by its claim hears the owner's no, however many others guess codes from its address.
    const claim = req.claim === undefined ? undefined : sha256HexSync(req.claim);
    if (claim !== undefined && this.withCode(req.code)?.claim === claim) throw codeInvalid();
    // Not in the transaction: a failure is counted, and this request fails.
    throw this.rate.fail("code", ip, at, codeInvalid());
  }

  /** `POST /v1/enroll/check`: whether a server that came with this code now would get in, or its word. It changes nothing. */
  check(code: string, ip: string | null, at: number): void {
    const a = this.withCode(code);
    // A claim is another server's: the one that used a line has its code in its settings and does not ask.
    if (a === undefined || a.claim !== undefined || a.answer === "no" || at >= endsAt(a)) throw this.rate.fail("code", ip, at, codeInvalid());
    this.needPlace(at, a);
  }

  /** Null when there is nothing for this server. The answer never says why, so nobody learns that another was first. */
  private use(req: EnrollRequest, at: number): EnrollResponse | EnrollWaitingResponse | null {
    const a = this.withCode(req.code);
    if (a === undefined || a.answer === "no" || at >= endsAt(a)) return null;
    const claim = req.claim === undefined ? null : sha256HexSync(req.claim);
    if (claim === null ? a.via === "line" || a.claim !== undefined : a.claim !== undefined && a.claim !== claim) return null;
    const server = a.deviceId === undefined ? null : this.devices.get(a.deviceId);
    if (a.deviceId === undefined) this.needPlace(at, a);
    // It said hello, which spends the code, or the owner removed it.
    else if (server === null || server.lastSeenAt !== null || server.revokedAt !== null) return null;
    if (a.via === "line" && a.answer === undefined) return this.wait(a, claim!, req, at);
    a.claim = claim;
    return this.letIn(a, server, req, at);
  }

  private wait(a: StoredAdd, claim: string, req: EnrollRequest, at: number): EnrollWaitingResponse {
    if (a.claim === undefined) {
      a.claim = claim;
      a.word = newUserCode().slice(0, 4);
      a.name ??= deviceName(req.hostname ?? "");
      a.signAt = at;
      this.save(a);
      this.host.asks(this.view(a, at), at);
      this.host.changed();
    } else this.heard(a, at);
    return { waiting: true, word: a.word!, retryAfterMs: DEFAULTS.enrollAskIntervalMs, expiresAt: a.expiresAt };
  }

  /** A waiting server asked again. That is stored ten times in addQuietMs, not at each of 600 questions. */
  private heard(a: StoredAdd, at: number): void {
    const back = this.state(a, at) === "stopped";
    this.asked.set(a.addId, at);
    if (at - a.signAt >= ROUGH_MS) {
      a.signAt = at;
      this.save(a);
    }
    if (back) this.host.changed();
  }

  /** The server's token: a new one each time it asks, which ends the one before, for one and the same device. */
  private letIn(a: StoredAdd, known: StoredDevice | null, req: EnrollRequest, at: number): EnrollResponse {
    const before = this.devices.machine();
    if (known === null && before !== null) this.host.gone(before, at); // `holder` gave its place away
    const added: Partial<StoredDevice> = {
      appVersion: req.appVersion,
      os: req.os,
      arch: req.arch,
      addedVia: a.via,
      ...(a.by === undefined ? {} : { addedBy: a.by }),
      ...(a.address === undefined ? {} : { address: a.address }),
    };
    const server = known ?? this.devices.create("machine", this.devices.freeName(a.name!), at, added);
    const token = this.newToken(server.deviceId, at);
    a.deviceId = server.deviceId;
    a.name = server.name;
    a.letInAt ??= at;
    a.signAt = at;
    this.save(a);
    this.host.changed();
    const by = a.by === undefined ? {} : { by: a.by };
    if (known === null) {
      const how = a.by === undefined ? "with a line from the web app" : `added by ${this.devices.get(a.by)?.name}`;
      this.host.security("machine_enrolled", { deviceId: server.deviceId, ...by }, at, `The new server ${server.name} came in, ${how}`);
    }
    return {
      deploymentId: this.db.getMeta<{ deploymentId: string }>("deployment")?.deploymentId ?? "",
      device: this.devices.view(server, "offline"),
      token,
    };
  }

  /** A server's token, which ends those before it, in the same turn: of two that enroll at once, one has a good one. */
  newToken(deviceId: string, at: number): string {
    const token = newSecret("lfd_");
    this.db.run("DELETE FROM cred WHERE kind = 'device' AND subject = ?", deviceId);
    this.db.run(
      "INSERT INTO cred (hash, kind, subject, state, created_at, expires_at) VALUES (?, 'device', ?, 'current', ?, NULL)",
      sha256HexSync(token),
      deviceId,
      at,
    );
    return token;
  }

  // -- the hub's one place ---------------------------------------------------------------------

  /**
   * The server that has the hub's one place, or null. One that came with a code and never said `hello` keeps it for
   * addQuietMs after its last token, and not at all against an add of its own address. A machine that setup made without
   * a code has no version before its first `hello`, and keeps its place.
   */
  private holder(at: number, address?: string): StoredDevice | null {
    const d = this.devices.machine();
    const until = this.keepsPlaceUntil(d);
    return until !== null && (at >= until || (address !== undefined && d?.address === address)) ? null : d;
  }

  /** Null: for as long as it is there. */
  private keepsPlaceUntil(d: StoredDevice | null): number | null {
    if (d === null || d.lastSeenAt !== null || d.appVersion === null) return null;
    const last = this.db.one<{ at: number | null }>("SELECT max(created_at) AS at FROM cred WHERE kind = 'device' AND subject = ?", d.deviceId)?.at;
    return (last ?? d.createdAt) + DEFAULTS.addQuietMs;
  }

  /**
   * For this add. The owner's yes keeps the place too, until the server that he meant comes for its token: nobody gets in
   * before it. There is one line at most, so that yes is this line's own, or one of a line that this one ends.
   */
  private needPlace(at: number, add: Pick<StoredAdd, "via" | "address">): void {
    const meant = (a: StoredAdd) => a.answer === "yes" && a.deviceId === undefined && at < a.letInAt! + DEFAULTS.addQuietMs;
    const there = this.holder(at, add.address) ?? (add.via === "line" ? undefined : this.rows().find(meant));
    if (there !== undefined) throw new FilesError("already_exists", "the hub has a server already", { name: there.name! });
    if (!this.host.takes()) throw new FilesError("invalid_state", "a provider runs the machine of this hub", { state: "other_provider" });
  }

  // -- the owner -------------------------------------------------------------------------------

  /** `POST /v1/adds/{id}/answer`: the owner compared the word. The first answer counts. A yes needs a step-up before. */
  answer(addId: string, yes: boolean, at: number, passkeyId?: string): void {
    this.tx(() => {
      const a = this.find(addId);
      if (a.answer !== undefined) throw new FilesError("already_resolved", "this was already answered", { resolvedBy: a.answer });
      if (at >= a.expiresAt) throw new FilesError("expired", "the code of this server has ended");
      const state = this.state(a, at);
      if (state !== "asks") throw new FilesError("invalid_state", "no server asks here", { state });
      if (yes) {
        this.needPlace(at, a);
        a.letInAt = a.signAt = at;
        if (passkeyId !== undefined) a.passkeyId = passkeyId;
      }
      a.answer = yes ? "yes" : "no";
      this.save(a);
      this.host.answered(addId, at);
      this.host.changed();
      const did = yes ? `let the new server ${a.name} in` : `turned the new server ${a.name} away`;
      this.host.security("add_answered", { yes, name: a.name }, at, `The web app ${did}`);
    });
  }

  /** `DELETE /v1/adds/{id}`: it leaves the list and its code ends. A server that was let in stays among the devices. */
  dismiss(addId: string, at: number): void {
    this.tx(() => {
      const a = this.find(addId);
      if (a.answer === "no") notFound("no such add");
      this.drop(a, at);
      this.host.changed();
    });
  }

  /** `POST /v1/adds/{id}/stopped`: its computer says that the command ended and that nothing is at work on the server. */
  stopped(addId: string, by: string, at: number): void {
    this.tx(() => {
      const a = this.find(addId);
      if (a.by !== by) notFound("no such add");
      a.stoppedAt = at;
      this.save(a);
      this.host.changed();
    });
  }

  // -- devices that come and go ----------------------------------------------------------------

  /** A server said `hello`: it has the hub's one place. Its code is spent, and no other add can end well any more. */
  hello(at: number): void {
    this.end(this.rows(), at);
  }

  /** A device was removed: the codes that this computer made end, and so does the one that this server came with. */
  endCodesOf(deviceId: string, at: number): void {
    this.end(this.rows().filter((a) => a.by === deviceId || a.deviceId === deviceId), at);
  }

  /** A passkey was deleted: a server that it said yes to and that has no device yet stays out (auth.md §3.1). */
  passkeyGone(passkeyId: string, at: number): void {
    this.end(this.rows().filter((a) => a.passkeyId === passkeyId && a.deviceId === undefined), at);
  }

  /** A recovery ends every code (auth.md §6). */
  endAll(at: number): void {
    this.end(this.rows(), at);
  }

  private end(adds: StoredAdd[], at: number): void {
    if (adds.length === 0) return;
    this.tx(() => {
      for (const a of adds) this.drop(a, at);
      this.host.changed();
    });
  }

  // -- the list --------------------------------------------------------------------------------

  /** `DeploymentStatus.connects`. */
  connects(at: number): string[] {
    if (this.holder(at) !== null || !this.host.takes()) return [];
    return this.host.line(newSecret("lfe_")) === null ? ["server"] : ["server", "line"];
  }

  /** `DeploymentStatus.adds`, the newest first. */
  list(at: number): ServerAdd[] {
    return this.rows()
      .filter((a) => a.answer !== "no" && !this.past(a, at))
      .map((a) => this.view(a, at))
      .reverse();
  }

  /** The alarm: the pages hear once of a change that came with the time, and an add that was listed long enough goes. */
  tick(at: number): void {
    const rows = this.rows();
    if (this.changes(rows).some((t) => t > this.toldAt && t <= at)) this.host.changed();
    this.toldAt = at;
    this.loseSilent(rows, at);
    this.end(rows.filter((a) => this.past(a, at)), at);
  }

  /**
   * A server that came with an add and never said hello loses its place with its token, which reads the files all the same.
   * Its add stays, or went before it: with its computer, or because the owner took it away.
   */
  private loseSilent(rows: StoredAdd[], at: number): void {
    const server = this.devices.machine();
    if (server?.addedVia === undefined || at < (this.keepsPlaceUntil(server) ?? Infinity)) return;
    const a = rows.find((r) => r.deviceId === server.deviceId);
    this.tx(() => {
      if (a !== undefined) {
        delete a.deviceId;
        this.save(a);
      }
      this.host.gone(server, at);
    });
  }

  /**
   * The next change that comes with the time, for the alarm. One that is due counts until `tick` told it, because a request
   * in the same moment sets the alarm anew. But not for long: a restart forgets `toldAt`, and must bring no alarm of its own.
   */
  nextChangeAt(at: number): number | null {
    const from = Math.max(this.toldAt, at - ROUGH_MS);
    const next = Math.min(...this.changes(this.rows()).filter((t) => t > from));
    return Number.isFinite(next) ? next : null;
  }

  /** An add stops, or a server that never said hello loses its place, which `connects` says. What a computer said is told. */
  private changes(rows: StoredAdd[]): number[] {
    const until = this.keepsPlaceUntil(this.devices.machine());
    const stops = rows.map((a) => (a.answer === "no" ? undefined : this.stopsAt(a))).filter((t, i) => t !== undefined && t !== rows[i]!.stoppedAt);
    return [...(stops as number[]), ...(until === null ? [] : [until])];
  }

  /** What was refused is kept, unseen, until its hour is over: a second page that answers hears that it was answered. */
  private past(a: StoredAdd, at: number): boolean {
    return at >= (a.answer === "no" ? a.expiresAt : a.createdAt + DEFAULTS.addListedMs);
  }

  /**
   * Nothing came for addQuietMs, or the code is over, or its computer said so. A code that no server has used waits for its
   * hour: the download of the image can take longer than addQuietMs.
   */
  private stopsAt(a: StoredAdd): number {
    const sign = Math.max(a.signAt, this.asked.get(a.addId) ?? 0);
    if (a.stoppedAt !== undefined && a.stoppedAt >= sign) return a.stoppedAt;
    return a.claim === undefined ? a.expiresAt : Math.min(endsAt(a), sign + DEFAULTS.addQuietMs);
  }

  private state(a: StoredAdd, at: number): ServerAddState {
    if (at >= this.stopsAt(a)) return "stopped";
    return a.word !== undefined && a.answer === undefined ? "asks" : "waiting";
  }

  private view(a: StoredAdd, at: number): ServerAdd {
    const state = this.state(a, at);
    return {
      addId: a.addId,
      via: a.via,
      state,
      name: a.name,
      ...(a.address === undefined ? {} : { address: a.address }),
      ...(a.by === undefined ? {} : { by: a.by }),
      ...(a.deviceId === undefined ? {} : { deviceId: a.deviceId }),
      ...(state === "asks" ? { word: a.word! } : {}),
      createdAt: a.createdAt,
      expiresAt: a.expiresAt,
    };
  }

  // -- the table -------------------------------------------------------------------------------

  /** The oldest first: an id starts with its time. */
  private rows(): StoredAdd[] {
    return this.db.all<{ data: string }>("SELECT data FROM adds ORDER BY id").map((r) => JSON.parse(r.data) as StoredAdd);
  }

  private withCode(code: string): StoredAdd | undefined {
    const hash = sha256HexSync(code);
    return this.rows().find((a) => a.code === hash);
  }

  private find(addId: string): StoredAdd {
    return this.rows().find((a) => a.addId === addId) ?? notFound("no such add");
  }

  private save(a: StoredAdd): void {
    this.db.run("INSERT INTO adds (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", a.addId, JSON.stringify(a));
  }

  private drop(a: StoredAdd, at: number): void {
    this.db.run("DELETE FROM adds WHERE id = ?", a.addId);
    this.asked.delete(a.addId);
    if (a.word !== undefined && a.answer === undefined) this.host.answered(a.addId, at);
  }

  /** One transaction; the devices' copy in memory goes when it fails. */
  private tx<T>(fn: () => T): T {
    try {
      return this.db.tx(fn);
    } catch (err) {
      this.devices.reset();
      throw err;
    }
  }
}
