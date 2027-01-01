// The lists of machines (trust.md §3, §10.2, §11): the hub keeps every one for good, takes a new one only when a machine
// would, and makes its devices from the newest. It proves nothing to a machine: each one checks for itself. What this file
// refuses keeps a fault in one program from ending the tokens of all machines.
import { createPublicKey, verify, type KeyObject } from "node:crypto";
import { DEFAULTS, SIGNED_FORMAT, signedBytes, type Machine, type MachineList, type Signed, type SignedHead } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { fromBase64url } from "../lib/crypto.ts";
import { isRecord } from "../lib/json.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { App } from "./app.ts";
import { bodyOf, invalid, isAdmin, isDevice, queryInt, reply, route, type Req, type Route } from "./http.ts";
import { endCodesOf, endPasskeysOf } from "./routes-auth.ts";
import { removeDevice } from "./routes-misc.ts";
import { valuesListChanged } from "./values.ts";
import { waitsForYes } from "./whole-folder.ts";

interface Kept {
  list: MachineList;
  hash: string;
  signed: Signed;
}

/** In `meta` since a recovery, with its time, until its first list is here. */
export const LIST_ANEW = "list_anew";
const KEY = /^[A-Za-z0-9_-]{43}$/;
const SEAL = /^B[A-P][A-Za-z0-9_-]{85}$/;
const TEXT = /^[A-Za-z0-9_-]+$/;
const ID = (prefix: string) => new RegExp(`^${prefix}_[0-7][0-9a-hjkmnp-tv-z]{25}$`);
const DEVICE = ID("dev");
const SPACE = ID("spc");
const NAME = /^[A-Za-z0-9_-]+( [A-Za-z0-9_-]+)*$/;
const CHAIN = /^[0-9a-f]{16}$/;
const enc = new TextEncoder();
const whole = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) >= 0;
const str = (v: unknown): v is string => typeof v === "string";

// -- signatures -----------------------------------------------------------------------------

function ed25519(key: string, bytes: Uint8Array, sig: string): boolean {
  try {
    return verify(null, bytes, createPublicKey({ key: { kty: "OKP", crv: "Ed25519", x: key }, format: "jwk" }), fromBase64url(sig));
  } catch {
    return false;
  }
}

const same = (a: Uint8Array, b: Uint8Array): boolean => a.length === b.length && a.every((v, i) => v === b[i]);
const sha256 = (bytes: Uint8Array): Uint8Array => Uint8Array.from(sha256HexSync(bytes).match(/../g)!, (h) => parseInt(h, 16));

/** A passkey for `localhost`, on any port, after it verified the person (trust.md §5.3). */
function passkey(spki: string, bytes: Uint8Array, yes: NonNullable<Signed["yes"]>): boolean {
  try {
    const [clientData, auth, sig] = [yes.clientDataJSON, yes.authenticatorData, yes.signature].map(fromBase64url) as [Uint8Array, Uint8Array, Uint8Array];
    const c = JSON.parse(new TextDecoder().decode(clientData)) as Record<string, unknown>;
    const origin = new URL(c["origin"] as string);
    if (c["type"] !== "webauthn.get" || (c["crossOrigin"] ?? false) !== false || !same(fromBase64url(c["challenge"] as string), sha256(bytes))) return false;
    if (origin.protocol !== "http:" || origin.hostname !== "localhost") return false;
    if (auth.length < 37 || !same(auth.subarray(0, 32), sha256(enc.encode("localhost"))) || (auth[32]! & 5) !== 5) return false;
    const key: KeyObject = createPublicKey({ key: fromBase64url(spki), format: "der", type: "spki" });
    const message = new Uint8Array([...auth, ...sha256(clientData)]);
    if (key.asymmetricKeyType === "ed25519") return verify(null, message, key, sig);
    if (key.asymmetricKeyType === "ec" ? key.asymmetricKeyDetails?.namedCurve !== "prime256v1" : key.asymmetricKeyType !== "rsa") return false;
    return verify("sha256", message, key, sig);
  } catch {
    return false;
  }
}

export const bySigner = (m: Machine, bytes: Uint8Array, s: Signed): boolean => {
  if (s.with === "day") return s.yes === undefined && ed25519(m.day, bytes, s.sig);
  if (s.with !== "yes" || m.kind !== "computer" || m.yes === undefined) return false;
  if (m.yes.kind === "password") return s.yes === undefined && ed25519(m.yes.key, bytes, s.sig);
  // A passkey can travel to another computer: the day key of the one that asked stands beside it (trust.md §2.1).
  return s.yes !== undefined && ed25519(m.day, bytes, s.sig) && passkey(m.yes.key, bytes, s.yes);
};

// -- the form -------------------------------------------------------------------------------

/** A `Signed` as it came; a format or a key number that this hub does not know is for a newer one. */
export function parseSigned(v: unknown): Signed {
  if (!isRecord(v)) throw invalid("body", "type");
  if (!whole(v["format"]) || !whole(v["key"])) throw invalid("format", "integer");
  if (v["format"] !== SIGNED_FORMAT || v["key"] !== 0) throw new FilesError("not_supported", "this hub does not know the format of the signature", { capability: "signed" });
  const { by, list, chain, with: w, text, sig, yes, recoverySig } = v;
  if (!str(by) || by === "") throw invalid("by", "required");
  if (!whole(list)) throw invalid("list", "integer");
  if (chain !== undefined && (!str(chain) || !CHAIN.test(chain))) throw invalid("chain", "form");
  if (w !== "day" && w !== "yes" && w !== "recovery") throw invalid("with", "value");
  if (!str(text)) throw invalid("text", "required");
  if (enc.encode(text).length > DEFAULTS.trustListMaxBytes) throw new FilesError("too_large", "the list of machines is too long", { limitName: "trustListMaxBytes", limit: DEFAULTS.trustListMaxBytes });
  if (!str(sig)) throw invalid("sig", "required");
  if (recoverySig !== undefined && !str(recoverySig)) throw invalid("recoverySig", "type");
  const y = yes === undefined ? undefined : isRecord(yes) && str(yes["clientDataJSON"]) && str(yes["authenticatorData"]) && str(yes["signature"]) ? { clientDataJSON: yes["clientDataJSON"], authenticatorData: yes["authenticatorData"], signature: yes["signature"] } : null;
  if (y === null) throw invalid("yes", "type");
  return { format: SIGNED_FORMAT, key: 0, by, list, ...(chain !== undefined && { chain }), with: w, text, sig, ...(y !== undefined && { yes: y }), ...(recoverySig !== undefined && { recoverySig }) } as Signed;
}

const bytesOf = (purpose: "list" | "token", workspace: string, s: Signed): Uint8Array => {
  try {
    return signedBytes(purpose, workspace, s as SignedHead, s.text);
  } catch {
    throw invalid("text", "form");
  }
};

const FIELDS = new Map("n before at spaces recovery machines lost id name sign seal kind since day yes key folders files values all only spaceId root".split(" ").map((f) => [f.toLowerCase(), f]));

/**
 * Whether the machines, whose reader is Go's, see the same in a text: no key twice, none that differs from a field only by
 * its letters' case, and whole numbers without a point or an exponent. Else
 * one text could be a list for the hub and none, or another one, for the machines.
 */
function sameForAll(text: string, parsed: unknown): boolean {
  const keys: string[] = [];
  const walk = (v: unknown): void => {
    if (typeof v !== "object" || v === null) return;
    if (!Array.isArray(v)) keys.push(...Object.keys(v));
    Object.values(v).forEach(walk);
  };
  walk(parsed);
  const strings = /"(?:[^"\\]|\\.)*"(\s*:)?/g;
  const written = [...text.matchAll(strings)].filter((m) => m[1] !== undefined).length;
  return written === keys.length && keys.every((k) => (FIELDS.get(k.toUpperCase().toLowerCase()) ?? k) === k) && !/\d[.eE]/.test(text.replace(strings, ""));
}

/** The list in a `Signed`, in the form of trust.md §3.1. */
export function readList(workspace: string, s: Signed): Kept {
  const hash = sha256HexSync(bytesOf("list", workspace, s));
  let l: unknown;
  try {
    l = JSON.parse(s.text);
  } catch {
    throw invalid("text", "json");
  }
  const bad = (reason: string) => invalid("text", reason);
  if (!sameForAll(s.text, l)) throw bad("written in two ways");
  if (!isRecord(l) || !whole(l["n"]) || l["n"] < 1 || l["n"] !== s.list || !whole(l["at"])) throw bad("number");
  const before = l["before"];
  if (l["n"] === 1 ? before !== undefined : !str(before) || !/^[0-9a-f]{64}$/.test(before)) throw bad("before");
  const seen = new Set<string>();
  const once = (v: string) => !seen.has(v) && seen.add(v) !== undefined;
  const { spaces, recovery, machines, lost } = l;
  if (!Array.isArray(spaces) || !spaces.every((p) => isRecord(p) && str(p["id"]) && SPACE.test(p["id"]) && str(p["name"]) && p["name"] !== "" && once(p["id"]))) throw bad("spaces");
  if (!isRecord(recovery) || !str(recovery["sign"]) || !KEY.test(recovery["sign"]) || !str(recovery["seal"]) || !SEAL.test(recovery["seal"]) || !once(recovery["sign"]) || !once(recovery["seal"])) throw bad("recovery");
  if (!Array.isArray(machines) || !machines.some((m) => isRecord(m) && m["kind"] === "computer")) throw bad("no computer");
  for (const m of machines as unknown[]) {
    if (!isRecord(m) || !str(m["id"]) || !DEVICE.test(m["id"]) || !once(m["id"])) throw bad("id");
    if (!str(m["name"]) || !NAME.test(m["name"]) || m["name"].length > DEFAULTS.deviceNameMaxChars || !once(`name ${m["name"].toLowerCase()}`)) throw bad("name");
    if (!str(m["day"]) || !KEY.test(m["day"]) || !str(m["seal"]) || !SEAL.test(m["seal"]) || !once(m["day"]) || !once(m["seal"])) throw bad("key");
    const { kind, yes, folders, files, values, since } = m;
    if (since !== undefined && !whole(since)) throw bad("since");
    if (kind !== "computer" && kind !== "server") throw bad("kind");
    if (kind === "computer" ? files !== undefined : yes !== undefined || folders !== undefined || (files !== undefined && files !== "all")) throw bad(kind);
    if (yes !== undefined) {
      if (!isRecord(yes) || !str(yes["key"]) || !TEXT.test(yes["key"]) || !once(yes["key"])) throw bad("yes");
      if (yes["kind"] === "password" ? !KEY.test(yes["key"]) || yes["id"] !== undefined : yes["kind"] !== "passkey" || !str(yes["id"]) || yes["id"] === "") throw bad("yes");
    }
    if (folders !== undefined && (!isRecord(folders) || !Object.values(folders).every(str))) throw bad("folders");
    if (!isRecord(values) || (values["all"] === true) === Array.isArray(values["only"]) || !["boolean", "undefined"].includes(typeof values["all"]) || !["object", "undefined"].includes(typeof values["only"])) throw bad("values");
    if (Array.isArray(values["only"]) && !values["only"].every((p) => isRecord(p) && str(p["spaceId"]) && str(p["root"]))) throw bad("values");
  }
  if (lost !== undefined && (!Array.isArray(lost) || !lost.every((id) => str(id) && DEVICE.test(id) && once(id)))) throw bad("lost");
  return { list: l as unknown as MachineList, hash, signed: s };
}

// -- what follows what ----------------------------------------------------------------------

const by = (l: MachineList, id: string): Machine | undefined => l.machines.find((m) => m.id === id);

const refused = (reason: "signature" | "rights") => new FilesError("forbidden", "this list of machines is not signed by one that may", { reason });

/** Once there is a list, only its machines have a token, and only by their key (trust.md §10.2): no code makes a device. */
export function onlyByList(app: App): void {
  if (app.lists.newest() !== null) throw new FilesError("forbidden", "a machine comes in by a yes on one of the owner's computers", { reason: "list" });
}

export class Lists {
  private cache: { kept: Kept[]; chain: number } | null = null;

  constructor(private readonly app: App) {}

  /** Forgets the cache (after a rolled-back transaction). */
  reset(): void {
    this.cache = null;
  }

  private workspace(): string {
    return this.app.deployment()?.deploymentId ?? "";
  }

  /** The lists of this chain, the oldest first. One that was begun anew (trust.md §16.4) leaves the ones of before aside. */
  private all(): Kept[] {
    if (this.cache === null) {
      const rows = this.app.db.all<{ chain: number; data: string }>("SELECT chain, data FROM trust WHERE chain = (SELECT MAX(chain) FROM trust) ORDER BY n");
      this.cache = { chain: rows[0]?.chain ?? 0, kept: rows.map((r) => readList(this.workspace(), JSON.parse(r.data) as Signed)) };
    }
    return this.cache.kept;
  }

  /** The newest list; null while the workspace has none. */
  newest(): MachineList | null {
    return this.all().at(-1)?.list ?? null;
  }

  /** Since a recovery, until its first list: the lists of before count for nothing (trust.md §16.4). */
  private beginsAnew(): boolean {
    return this.app.db.getMeta(LIST_ANEW) !== null;
  }

  /** The list with this number in this chain. */
  at(n: number): MachineList | undefined {
    return this.all().find((k) => k.list.n === n)?.list;
  }

  /** Those with a number above `n` and up to `last`, as many as one answer holds and always one. */
  after(n: number, last = Infinity): { lists: Signed[]; more?: true } {
    const lists: Signed[] = [];
    let bytes = 0;
    for (const k of this.all()) {
      if (k.list.n <= n) continue;
      if (k.list.n > last) break;
      bytes += enc.encode(JSON.stringify(k.signed)).length;
      if (lists.length > 0 && bytes > DEFAULTS.trustAnswerMaxBytes) return { lists, more: true };
      lists.push(k.signed);
    }
    return { lists };
  }

  /** The number of the list that took the machine off: what came later names machines that it never knew. */
  private tookOff(id: string): number {
    const all = this.all();
    return all[all.findLastIndex((k) => by(k.list, id) !== undefined) + 1]!.list.n;
  }

  /** Takes list `n` when a machine would (trust.md §11.1), and makes the devices from it. */
  async put(n: number, signed: unknown, at: number): Promise<void> {
    const s = parseSigned(signed);
    const next = readList(this.workspace(), s);
    if (next.list.n !== n) throw invalid("n", "another list");
    const all = this.all();
    if (all.some((k) => k.hash === next.hash)) return;
    if (this.beginsAnew()) throw new FilesError("forbidden", "a recovery began, and its first list is not here yet", { reason: "recovery" });
    this.neverAnother(all, next);
    const last = all.at(-1);
    const code = s.with === "recovery" && s.by === "recovery" && s.yes === undefined;
    if (last === undefined ? n !== 1 : (next.list.before !== last.hash || n !== last.list.n + 1) && !(code && n > last.list.n)) {
      throw new FilesError("conflict", "another list of machines is newer", last === undefined ? { n: 0 } : { n: last.list.n, hash: last.hash });
    }
    this.allowed(last, next, s, code);
    if (last !== undefined && all.some((k) => k.list.machines.some((m) => by(next.list, m.id) !== undefined && by(last.list, m.id) === undefined))) throw refused("rights"); // nobody comes back
    const servers = next.list.machines.filter((m) => m.kind === "server").length;
    if (servers > DEFAULTS.machinesMax) throw new FilesError("invalid_state", "too many servers", { state: "too_many", limit: DEFAULTS.machinesMax });
    this.keep(next, this.cache!.chain, at);
  }

  /**
   * The first list of a new chain (trust.md §16.4), once after a recovery: `may` is whether its token asks. The same list
   * again is fine, since the answer can be lost. The lists of before stay aside for good.
   */
  begin(signed: unknown, at: number, may: boolean): void {
    const s = parseSigned(signed);
    const next = readList(this.workspace(), s);
    if (next.list.n !== 1) throw invalid("n", "not a first list");
    const all = this.all();
    if (all.at(-1)?.hash === next.hash) return;
    if (!may || !this.beginsAnew()) throw new FilesError("forbidden", "a recovery begins one new list", { reason: "recovery" });
    this.allowed(undefined, next, s, s.with === "recovery" && s.by === "recovery" && s.yes === undefined);
    this.keep(next, all.length === 0 ? this.cache!.chain : this.cache!.chain + 1, at);
  }

  private allowed(last: Kept | undefined, next: Kept, s: Signed, code: boolean): void {
    const bytes = bytesOf("list", this.workspace(), s);
    if (last === undefined || code) {
      if (!code || !ed25519((last ?? next).list.recovery.sign, bytes, s.sig)) throw refused("signature");
    } else {
      const m = by(last.list, s.by);
      if (m === undefined || !bySigner(m, bytes, s)) throw refused("signature");
      if (m.kind !== "computer" || s.with !== "yes") throw refused("rights");
    }
    const other = last !== undefined && (last.list.recovery.sign !== next.list.recovery.sign || last.list.recovery.seal !== next.list.recovery.seal);
    if (other && !ed25519(next.list.recovery.sign, bytes, s.recoverySig ?? "")) throw refused("signature");
  }

  /** An id keeps its keys and its kind for good. */
  private neverAnother(all: Kept[], next: Kept): void {
    for (const { list } of all) {
      for (const was of list.machines) {
        for (const m of next.list.machines) {
          const one = [m.id === was.id, m.day === was.day, m.seal === was.seal];
          if (one.includes(true) && (one.includes(false) || m.kind !== was.kind)) throw invalid("text", "another key for an id");
        }
      }
    }
  }

  private keep(next: Kept, chain: number, at: number): void {
    const { app } = this;
    app.run(() => {
      app.db.run("INSERT INTO trust (chain, n, data) VALUES (?, ?, ?)", chain, next.list.n, JSON.stringify(next.signed));
      this.cache = this.cache!.chain === chain ? { chain, kept: [...this.cache!.kept, next] } : { chain, kept: [next] };
      this.devices(next.list, at);
      valuesListChanged(app, next.list);
      if (next.list.n === 1) this.recovered(next.list, at);
      app.warnings.security("list_changed", { n: next.list.n, by: next.signed.by }, at);
    });
    app.hub.toDevices({ type: "trust.changed", n: next.list.n });
    app.hub.toViewers("status", { type: "trust.changed", n: next.list.n });
  }

  /**
   * With a first list the right of a recovery's admin token is over: it begins no other one, and ends no passkey. The
   * computer that recovers has the id of the one of before, so all that was opened in that name until now ends here.
   */
  private recovered(list: MachineList, at: number): void {
    const since = this.app.db.getMeta<number | true>(LIST_ANEW);
    for (const { id } of since === null ? [] : list.machines) {
      endCodesOf(this.app, id);
      endPasskeysOf(this.app, id, at);
      if (since !== true) this.app.db.run("DELETE FROM cred WHERE kind = 'device' AND subject = ? AND created_at > ?", id, since);
      this.app.hub.closeDevice(id, 4401, "unauthorized");
    }
    this.app.db.deleteMeta(LIST_ANEW);
    this.app.db.run("UPDATE cred SET state = 'current' WHERE kind = 'admin' AND state = 'recovery'");
  }

  /** The hub's devices are the machines of the list: the missing ones are made, those that are gone lose their token. */
  private devices(list: MachineList, at: number): void {
    for (const d of this.app.devices.active()) if (by(list, d.deviceId) === undefined) removeDevice(this.app, d, at);
    for (const m of list.machines) this.device(m, at);
    this.app.statusChanged();
  }

  /**
   * At the start of the hub: a page of an earlier version could take a machine off by hand, and no list said so. No machine
   * believed it, so what the newest list names is a device again, and the owner sees it (trust.md §10.2).
   */
  heal(at: number): void {
    const gone = (this.newest()?.machines ?? []).filter((m) => this.app.devices.get(m.id)?.revokedAt !== null);
    if (gone.length > 0) this.app.run(() => gone.forEach((m) => this.device(m, at)));
  }

  private device(m: Machine, at: number): void {
    const { devices, hub, joins } = this.app;
    const kind = m.kind === "computer" ? "laptop" : "machine";
    const d = devices.get(m.id);
    // The yes that signed the list is the yes to the whole folder, too (whole-folder.md §1).
    const wholeFolder = m.files === "all" ? (d?.wholeFolder ?? { at, by: this.all().at(-1)!.signed.by }) : undefined;
    if (d === null) devices.create(kind, m.name, at, { deviceId: m.id, sealKey: m.seal, ...(wholeFolder && { wholeFolder }), ...joins.steps.joined(m.id) });
    else {
      if (d.revokedAt !== null) this.app.db.run("DELETE FROM cred WHERE kind = 'device' AND subject = ?", m.id); // it asks for a new one with its key
      const other = kind === "machine" && waitsForYes(d) !== (wholeFolder === undefined);
      devices.save(Object.assign(d, { name: m.name, kind, sealKey: m.seal, revokedAt: null, wholeFolder }));
      if (other) hub.closeDevice(m.id, 1001, "going_away"); // the welcome of its next connection says what it gets
    }
  }

  // -- the token ----------------------------------------------------------------------------

  /** A token for the machine whose day key the newest list has (trust.md §10.2). */
  async token(req: Req): Promise<{ deviceId: string; token: string }> {
    const { app } = this;
    const { at } = req;
    const ip = req.call.auth.ip;
    const no = (reason: string, details = {}) => new FilesError("unauthorized", "no token for this key", { reason, ...details });
    // Whoever is on the list gets its token after the hub's day too. A wrong one is counted, and a stranger writes nothing then.
    const wrong = (reason: string): FilesError => {
      app.quota.check(at);
      return app.rate.fail("code", ip, at, no(reason));
    };
    const s = parseSigned(bodyOf(req));
    const bytes = bytesOf("token", this.workspace(), s);
    const anew = this.beginsAnew();
    const m = this.newest() === null || anew ? undefined : by(this.newest()!, s.by);
    // Only who proves that he was on a list hears of the ones since, up to the one that took him off.
    const day = m?.day ?? this.lastKey(s.by);
    if (day === undefined) throw wrong("not_on_list");
    let said: unknown;
    try {
      said = JSON.parse(s.text);
    } catch {
      said = null;
    }
    if (s.with !== "day" || !ed25519(day, bytes, s.sig) || !isRecord(said) || said["host"] !== new URL(app.origin).host || !whole(said["at"])) throw wrong("signature");
    if (m === undefined) throw no("not_on_list", anew ? { lists: [] } : { ...this.after(s.list, this.tookOff(s.by)) });
    const key = `trust_token_at:${m.id}`;
    const last = app.db.getMeta<number>(key) ?? 0;
    if (Math.abs(said["at"] - at) > DEFAULTS.trustClockSlackMs || said["at"] <= last) throw no("clock", { now: Math.max(at, last + 1) });
    app.db.setMeta(key, said["at"]);
    if (app.devices.get(m.id)?.revokedAt !== null) app.run(() => this.device(m, at)); // the hub alone had taken it off, or lost it
    return { deviceId: m.id, token: await app.auth.rotateDeviceToken(m.id, at) };
  }

  /** The day key that a machine had in the last list, of any chain, that named it. */
  private lastKey(id: string): string | undefined {
    for (const r of this.app.db.each<{ data: string }>("SELECT data FROM trust WHERE instr(data, ?) > 0 ORDER BY chain DESC, n DESC", id)) {
      const m = by(JSON.parse((JSON.parse(r.data) as Signed).text) as MachineList, id);
      if (m !== undefined) return m.day;
    }
    return undefined;
  }
}

export const listRoutes = (): Route[] => [
  route("GET", "/v1/trust", ["laptop", "machine", "web", "admin"], (req) => {
    const newest = req.app.lists.newest();
    // A device that no list names gets none, as from a hub without a list (whole-folder.md §2).
    if (isDevice(req.principal) && newest !== null && by(newest, req.principal.id) === undefined) return reply(200, { lists: [] });
    return reply(200, req.app.lists.after(queryInt(req.query, "after", { min: 0 }) ?? 0));
  }),
  route("PUT", "/v1/trust/{n}", ["laptop"], async (req) => {
    const n = Number(req.params["n"]);
    if (!whole(n)) throw invalid("n", "integer");
    await req.app.lists.put(n, bodyOf(req), req.at);
    return reply(204);
  }),
  {
    ...route("POST", "/v1/trust/token", ["none"], async (req) => {
      const { deviceId, token } = await req.app.lists.token(req);
      return reply(201, { token, device: req.app.deviceView(req.app.devices.get(deviceId)!) });
    }),
    ownDay: true, // token() asks for it
  },
  route("POST", "/v1/trust/new", ["admin"], (req) => {
    req.app.lists.begin(bodyOf(req), req.at, isAdmin(req.principal) && req.principal.recovery === true);
    return reply(204);
  }),
];
