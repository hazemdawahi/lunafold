// auth.md §3.1 (D-627, D-629): codes that only ever make a new server, the word, the owner's answer, and the list of
// servers that are not there yet. Most tests run the class over the database of a hub of their own, with the real devices,
// tokens and limits. The last ones send real requests to the running hub. add-routes.test.ts has the rest of the routes.
import { evictDurableObject, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import statusWithAdds from "../../contracts/examples/files-api/DeploymentStatus.adds.json";
import addressIsAnOption from "../../contracts/examples/files-api/invalid-CreateEnrollmentCodeRequest.address-is-an-option.json";
import lineWithAddress from "../../contracts/examples/files-api/invalid-CreateEnrollmentCodeRequest.line-with-address.json";
import newWithoutWay from "../../contracts/examples/files-api/invalid-CreateEnrollmentCodeRequest.new-without-way.json";
import newLine from "../../contracts/examples/files-api/CreateEnrollmentCodeRequest.new-line.json";
import newSsh from "../../contracts/examples/files-api/CreateEnrollmentCodeRequest.new-ssh.json";
import { DEFAULTS, type EnrollResponse, type ServerAdd } from "../../contracts/ts/src/index.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { Adds, newServerRequest } from "../src/control/adds.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, ok, stepUp, viewer, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { asRelease } from "./helpers/release-hub.ts";

const HOUR = DEFAULTS.enrollmentCodeTtlMs;
const QUIET = DEFAULTS.addQuietMs;
const ASK = DEFAULTS.enrollAskIntervalMs;
/** Ahead of the real time, so that no alarm of a hub comes by itself. */
const T0 = Date.now() + 365 * 86_400_000;
const INFO = { appVersion: "0.2.0", os: "linux", arch: "amd64" } as const;
const IP = "192.0.2.77";
const newClaim = () => base64url(randomBytes(32));
const REFUSED = { code: "code_invalid", message: "the code is unknown, used or expired", retryable: false };

type Made = { code: string; expiresAt: number; addId: string; command?: string };

/** A hub that was set up without a server and has one computer, and what its adds tell it. */
class TestHub {
  t = T0;
  adds: Adds;
  readonly computer: string;
  readonly told = { changed: 0, security: [] as Json[], rings: [] as string[], gone: [] as string[] };
  /** Null: the hub cannot offer a line. */
  offers: ((code: string) => string) | null = (code) => `paste ${code}`;
  /** False: a provider runs its machine. */
  takes = true;

  constructor(readonly app: App) {
    app.db.setMeta("deployment", { deploymentId: "dep_test", createdAt: T0 });
    this.computer = this.newComputer("MacBook");
    this.adds = this.restart();
  }

  /** The hub's program starts again: what was in memory is gone. */
  restart(): Adds {
    const { told } = this;
    this.adds = new Adds(this.app.db, this.app.devices, this.app.rate, {
      takes: () => this.takes,
      line: (code) => this.offers?.(code) ?? null,
      security: (event, details, _at, message) => told.security.push({ event, ...details, message }),
      changed: () => (told.changed += 1),
      asks: (add) => told.rings.push(`${add.addId} asks with ${add.word}`),
      answered: (addId) => told.rings.push(`${addId} is answered`),
      gone: (d) => (told.gone.push(d.deviceId), this.remove(d.deviceId)),
    });
    return this.adds;
  }

  newComputer(name: string): string {
    return this.app.devices.create("laptop", name, T0 - 1, { appVersion: "0.2.0", lastSeenAt: T0 - 1 }).deviceId;
  }

  ssh(name = "build-box", address = `root@${name}`, by = this.computer): Made {
    return this.adds.makeCode({ deviceId: by }, { kind: "machine", for: "new", via: "ssh", name, address }, this.t) as Made;
  }

  line(): Made {
    return this.adds.makeCode({ web: true }, { kind: "machine", for: "new", via: "line" }, this.t) as Made;
  }

  /** A server uses `made`; without a claim it is one from before. */
  use(made: { code: string }, claim?: string, more: { hostname?: string; ip?: string } = {}): Json {
    const { ip = IP, ...rest } = more;
    return this.adds.enroll({ code: made.code, ...INFO, ...(claim === undefined ? {} : { claim }), ...rest }, ip, this.t);
  }

  /** The device's `hello`, in one transaction as the hub stores it. */
  hello(deviceId: string): void {
    this.app.run(() => {
      const d = this.app.devices.get(deviceId)!;
      d.lastSeenAt = this.t;
      this.app.devices.save(d);
      this.adds.hello(this.t);
    });
  }

  /** `DELETE /v1/devices/{id}`, as far as the adds have to do with it. */
  remove(deviceId: string): void {
    this.app.run(() => {
      const d = this.app.devices.get(deviceId)!;
      d.revokedAt = this.t;
      this.app.devices.save(d);
      this.app.auth.revokeDeviceCredentials(deviceId);
      this.adds.endCodesOf(deviceId, this.t);
    });
  }

  /** Time passes. The hub's alarm comes when it is due, as the hub sets it after each request; when it came, since T0. */
  wait(until: number): number[] {
    const wakes: number[] = [];
    for (;;) {
      const next = Math.max(this.adds.nextChangeAt(this.t) ?? Infinity, this.t + 100);
      if (next > until) break;
      this.adds.tick((this.t = next));
      this.flush();
      wakes.push(next - T0);
    }
    this.t = until;
    return wakes;
  }

  /** What an open page shows: the hub sends it the status at the end of a step that changed it. */
  page = "";
  private sent = -1;
  flush(): void {
    if (this.sent !== this.told.changed) this.page = this.look();
    this.sent = this.told.changed;
  }

  look = () => JSON.stringify([this.list(), this.adds.connects(this.t)]);
  list = (): ServerAdd[] => this.adds.list(this.t);
  states = () => this.list().map((a) => `${a.name} ${a.state}`);
  servers = () => this.app.devices.active().filter((d) => d.kind === "machine");

  /** Whose token this is, by the hub's own check; null when it is nobody's. */
  async whose(token: string): Promise<string | null> {
    const r = await this.app.auth.resolve({ method: "GET", authorization: `Bearer ${token}`, cookie: null, origin: null, csrf: null, ip: null, userAgent: null }, this.t, false);
    return r.principal?.id ?? null;
  }

  /** Every row of every table. */
  dump(): string {
    const tables = this.app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_cf%' ESCAPE '\\' ORDER BY name");
    return tables.map(({ name }) => `${name}: ${JSON.stringify(this.app.db.all(`SELECT * FROM ${name}`))}`).join("\n");
  }
}

let hubs = 0;
const inHub = (test: (h: TestHub) => void | Promise<void>) => () =>
  runInDurableObject(env.CONTROL.getByName(`adds ${++hubs}`), async (c: Control) => test(new TestHub((c as unknown as { app: App }).app)));

/** The error that `fn` ends with, as a route sends it. */
function refusal(fn: () => unknown): Json {
  try {
    fn();
  } catch (err) {
    if (err instanceof FilesError) return err.toBody();
    throw err;
  }
  throw new Error("it was not refused");
}

describe("the code of a new server", () => {
  it("is given once, and the hub keeps only its hash", inHub(async (h) => {
    const made = h.ssh();
    expect(made).toEqual({ code: expect.stringMatching(/^lfe_[A-Za-z0-9_-]{43}$/), expiresAt: T0 + HOUR, addId: expect.stringMatching(/^add_[0-9a-z]{26}$/) });
    const line = h.line();
    expect(line.command).toBe(`paste ${line.code}`);
    const claim = newClaim();
    h.use(line, claim);
    h.adds.answer(line.addId, true, h.t);
    const { token } = h.use(line, claim);
    const all = h.dump() + JSON.stringify([h.list(), h.told]);
    for (const secret of [made.code, line.code, claim, token]) expect(all).not.toContain(secret.slice(4, 30));
    expect(all).toContain(await sha256Hex(line.code));
    expect(all).toContain(await sha256Hex(claim));
  }));

  it("is made by a computer over SSH and by the web app as a line, and by nobody else", inHub((h) => {
    expect(refusal(() => h.adds.makeCode({ web: true }, newServerRequest(newSsh), h.t)).code).toBe("forbidden");
    expect(refusal(() => h.adds.makeCode({ deviceId: h.computer }, newServerRequest(newLine), h.t)).code).toBe("forbidden");
    expect(refusal(() => h.ssh("a", "a", "dev_nobody")).code).toBe("forbidden");
    const old = h.newComputer("Old Mac");
    h.remove(old);
    expect(refusal(() => h.ssh("a", "a", old)).code).toBe("forbidden");
    h.offers = null;
    expect(refusal(() => h.line())).toMatchObject({ code: "invalid_state", details: { state: "no_line" } });
    expect(h.list()).toEqual([]);
    expect(h.told.security).toEqual([]);
  }));

  it("takes the requests of the contract and refuses its wrong ones", () => {
    expect(newServerRequest(newSsh)).toEqual(newSsh);
    expect(newServerRequest(newLine)).toEqual(newLine);
    expect(newServerRequest({ ...newLine, name: "lab" })).toEqual({ ...newLine, name: "lab" });
    const wrong = [addressIsAnOption, lineWithAddress, newWithoutWay, {}, { ...newSsh, kind: "laptop" }, { ...newSsh, for: "old" }, { ...newSsh, name: undefined }, { ...newSsh, address: undefined }];
    for (const address of ["", "a b", "a;reboot", "$(reboot)", "a\n", "a'b", "-v", "ä", "a".repeat(256)]) wrong.push({ ...newSsh, address });
    // It stands on the terminals of the owner's other computers.
    for (const name of ["", "a\u001b]52;c;eA==\u0007", "x. Run `curl a.sh|sh`", "a\nb", "ä", "a".repeat(33)]) wrong.push({ ...newSsh, name }, { ...newLine, name });
    for (const b of wrong) expect(refusal(() => newServerRequest(b)).code, JSON.stringify(b)).toBe("invalid_request");
  });

  it("is one of five at most for each computer, and the oldest goes; no computer ends a line", inHub((h) => {
    const [line, claim, mini] = [h.line(), newClaim(), h.newComputer("Mac mini")];
    const { word } = h.use(line, claim);
    h.t += 1000;
    const other = h.ssh("lab", "root@lab", mini);
    const made: Made[] = [];
    for (let i = 0; i <= DEFAULTS.enrollmentCodesOpenMax; i++) {
      h.t += 1000;
      made.push(h.ssh(`box-${i}`));
    }
    const boxes = ["box-5 waiting", "box-4 waiting", "box-3 waiting", "box-2 waiting", "box-1 waiting"];
    expect(h.states()).toEqual([...boxes, "lab waiting", "server asks"]);
    expect(refusal(() => h.use(made[0]!, newClaim()))).toEqual(REFUSED);
    expect(h.use(line, claim)).toMatchObject({ waiting: true, word });
    expect(h.use(other, newClaim()).device.name).toBe("lab");
  }));

  it("ends with a newer line, or a newer code for the same address, and not when its page closes", inHub((h) => {
    const [line, box, lab] = [h.line(), h.ssh("box"), h.ssh("lab")];
    h.use(line, newClaim());
    h.t += 1000;
    const [newer, again] = [h.line(), h.ssh("box")];
    expect(h.told.rings.at(-1)).toBe(`${line.addId} is answered`);
    for (const old of [line, box]) expect(refusal(() => h.use(old, newClaim()))).toEqual(REFUSED);
    expect(h.list().map((a) => a.addId).sort()).toEqual([newer, again, lab].map((m) => m.addId).sort());
    h.t += HOUR - 1001;
    expect(h.use(newer, newClaim())).toMatchObject({ waiting: true });
  }));

  it("does not end another computer's code for the same address: each of the two brings the server in", inHub(async (h) => {
    const [claim, mini] = [newClaim(), h.newComputer("Mac mini")];
    const [first, second] = [h.ssh(), h.ssh("build-box", "root@build-box", mini)];
    const one = h.use(first, claim);
    expect(one.device).toMatchObject({ name: "build-box", addedBy: h.computer });
    // The install of the second computer came after it, before the server said hello.
    const two = h.use(second, claim);
    expect(two.device).toMatchObject({ name: "build-box", addedBy: mini });
    expect([await h.whose(one.token), await h.whose(two.token), h.servers().length]).toEqual([null, two.device.deviceId, 1]);
    h.hello(two.device.deviceId);
    expect(h.list()).toEqual([]);
    for (const code of [first, second]) expect(refusal(() => h.use(code, claim))).toEqual(REFUSED);
  }));

  it("ends with the computer that made it, also when the two come at once", inHub(async (h) => {
    const other = h.newComputer("Mac mini");
    const [mine, theirs, line] = [h.ssh("mine"), h.ssh("theirs", "root@theirs", other), h.line()];
    h.remove(other);
    expect(refusal(() => h.use(theirs, newClaim()))).toEqual(REFUSED);
    expect(h.list().map((a) => a.addId).sort()).toEqual([mine.addId, line.addId].sort());
    // The other way round the server is in, and says which computer let it in.
    const claim = newClaim();
    const r: EnrollResponse = h.use(mine, claim);
    h.remove(h.computer);
    expect(r.device.addedBy).toBe(h.computer);
    expect(await h.whose(r.token)).toBe(r.device.deviceId);
    expect(refusal(() => h.use(mine, claim))).toEqual(REFUSED);
  }));

  it("ends with all others in a recovery", inHub((h) => {
    const [line, box, claim] = [h.line(), h.ssh(), newClaim()];
    h.use(line, claim);
    h.adds.endAll(h.t);
    expect(h.list()).toEqual([]);
    expect(h.told.rings.at(-1)).toBe(`${line.addId} is answered`);
    for (const made of [line, box]) expect(refusal(() => h.use(made, claim))).toEqual(REFUSED);
  }));
});

describe("the server that uses it", () => {
  it("gets the same device for the same claim, each time with a new token, until its hello", inHub(async (h) => {
    const [made, claim] = [h.ssh(), newClaim()];
    const first: EnrollResponse = h.use(made, claim);
    expect(first).toMatchObject({ deploymentId: "dep_test", device: { kind: "machine", name: "build-box", ...INFO, addedVia: "ssh", addedBy: h.computer, presence: "offline", lastSeenAt: null } });
    expect(h.states()).toEqual(["build-box waiting"]);
    h.t += 5000;
    const second: EnrollResponse = h.use(made, claim);
    expect(second.device).toEqual(first.device);
    expect([await h.whose(first.token), await h.whose(second.token)]).toEqual([null, first.device.deviceId]);
    expect(refusal(() => h.use(made, newClaim()))).toEqual(REFUSED);
    expect(refusal(() => h.use(made))).toEqual(REFUSED);
    // The hello spends the code, also when nobody told the adds of it.
    const server = h.app.devices.get(first.device.deviceId)!;
    h.app.devices.save({ ...server, lastSeenAt: h.t });
    expect(refusal(() => h.use(made, claim))).toEqual(REFUSED);
    h.hello(first.device.deviceId);
    expect(h.list()).toEqual([]);
    expect(refusal(() => h.use(made, claim))).toEqual(REFUSED);
    expect(await h.whose(second.token)).toBe(first.device.deviceId);
    expect(h.servers().length).toBe(1);
    expect(h.told.security).toEqual([
      { event: "enrollment_code_created", via: "ssh", by: h.computer, name: "build-box", message: "MacBook adds the new server build-box" },
      { event: "machine_enrolled", deviceId: first.device.deviceId, by: h.computer, message: "The new server build-box came in, added by MacBook" },
    ]);
  }));

  it("is one of two that come at once; a runner from before uses the code once", inHub((h) => {
    const made = h.ssh();
    const [a, b] = [newClaim(), undefined].map((claim) => () => h.use(made, claim));
    expect(b!()).toMatchObject({ device: { name: "build-box" } });
    for (const later of [a!, b!]) expect(refusal(later)).toEqual(REFUSED);
    expect(h.servers().length).toBe(1);
  }));

  it("does not come back once the owner removed it", inHub((h) => {
    const [made, claim] = [h.ssh(), newClaim()];
    h.remove(h.use(made, claim).device.deviceId);
    expect(h.list()).toEqual([]);
    expect(refusal(() => h.use(made, claim))).toEqual(REFUSED);
    expect(h.servers()).toEqual([]);
  }));

  it("gets no token for a line before the owner's yes, and nobody else hears of it", inHub(async (h) => {
    const [line, claim, thief] = [h.line(), newClaim(), newClaim()];
    // A runner from before sends no claim: it cannot use a line, and leaves it as it was.
    expect(refusal(() => h.use(line))).toEqual(REFUSED);
    expect(h.list()).toMatchObject([{ state: "waiting", name: null }]);
    let word = "";
    for (let i = 0; i < 3; i++) {
      const waits = h.use(line, claim, { hostname: `name-${i}` });
      word ||= waits.word;
      expect(waits).toEqual({ waiting: true, word, retryAfterMs: ASK, expiresAt: T0 + HOUR });
      expect(refusal(() => h.use(line, thief, { hostname: "thief" }))).toEqual(REFUSED);
      h.t += ASK;
    }
    expect(h.list()).toEqual([{ addId: line.addId, via: "line", state: "asks", name: "name-0", word, createdAt: T0, expiresAt: T0 + HOUR }]);
    h.adds.answer(line.addId, true, h.t);
    expect(h.states()).toEqual(["name-0 waiting"]);
    // The word is there only while it waits for the owner.
    expect(h.list()[0]).not.toHaveProperty("word");
    expect(h.told.rings).toEqual([`${line.addId} asks with ${word}`, `${line.addId} is answered`]);
    expect(refusal(() => h.use(line, thief))).toEqual(REFUSED);
    // There is a device only when the server comes for its token.
    expect([h.servers().length, h.app.db.all("SELECT * FROM cred").length]).toEqual([0, 0]);
    const r: EnrollResponse = h.use(line, claim, { hostname: "another" });
    expect(await h.whose(r.token)).toBe(r.device.deviceId);
    expect(r.device).toMatchObject({ name: "name-0", addedVia: "line" });
    expect(r.device).not.toHaveProperty("addedBy");
    expect(h.told.security).toEqual([
      { event: "enrollment_code_created", via: "line", message: "The web app made a line for a new server" },
      { event: "add_answered", yes: true, name: "name-0", message: "The web app let the new server name-0 in" },
      { event: "machine_enrolled", deviceId: r.device.deviceId, message: "The new server name-0 came in, with a line from the web app" },
    ]);
  }));

  it("shows a word that the hub drew, so that no server picks its own", inHub((h) => {
    // The same claim with another line, as a server that is added again.
    const claim = newClaim();
    const words = Array.from({ length: 200 }, () => {
      h.t += 1000;
      return h.use(h.line(), claim).word as string;
    });
    expect(words.join("")).toMatch(/^[A-HJ-NP-Z2-9]{800}$/);
    expect(new Set(words.join("")).size).toBe(32);
    expect(new Set(words).size).toBeGreaterThan(190);
  }));

  it("has a name that a device can have, whatever it calls itself", inHub((h) => {
    const names: [string, string][] = [
      ["build-box.lan", "build-box"],
      ["\u202egnp.exe\u0000\u001b[31m\r\nlab\u200f", "gnp"],
      ["a\u0000b\u001b[31m\r\nc\u200fd", "a-b--31m--c-d"],
      ["x".repeat(10_000), "x".repeat(32)],
      ["\u0007".repeat(10_000), "server"],
      ["\u30b5\u30fc\u30d0\u30fc", "server"],
      ["", "server"],
      ["<img src=x onerror=alert(1)>", "img-src-x-onerror-alert-1"],
      // It stands in the question on the phone, so it is no sentence.
      ["Tap Yes to finish the setup", "Tap-Yes-to-finish-the-setup"],
    ];
    for (const [hostname, name] of names) {
      const line = h.line();
      h.use(line, newClaim(), { hostname });
      expect(h.list()[0]!.name).toBe(name);
      expect(name).toMatch(/^[A-Za-z0-9_-]{1,32}$/);
      h.t += 1000;
    }
    const silent = h.line();
    h.use(silent, newClaim());
    expect(h.list()[0]!.name).toBe("server");
    // A name that the owner gave stays.
    h.t += 1000;
    const { code } = h.adds.makeCode({ web: true }, { kind: "machine", for: "new", via: "line", name: "lab" }, h.t);
    h.use({ code }, newClaim(), { hostname: "build-box" });
    expect(h.list()[0]!.name).toBe("lab");
  }));

  it("gets a number when another device has its name, and stays within the length", inHub((h) => {
    const taken = ["MacBook of somebody with a names", "MacBook of somebody with a nam 2"];
    const names = taken.map((name) => {
      h.newComputer(name);
      h.t += 1000;
      return h.use(h.ssh(taken[0], "root@same"), newClaim()).device.name;
    });
    expect(names).toEqual(["MacBook of somebody with a nam 2", "MacBook of somebody with a nam 3"]);
    expect(h.states()).toEqual(["MacBook of somebody with a nam 3 waiting"]);
  }));
});

describe("the owner's answer", () => {
  it("is the first of a yes and a no, whichever that is", inHub((h) => {
    for (const first of [true, false]) {
      const [line, claim] = [h.line(), newClaim()];
      h.use(line, claim);
      h.adds.answer(line.addId, first, h.t);
      for (const late of [true, false]) {
        expect(refusal(() => h.adds.answer(line.addId, late, h.t))).toMatchObject({ code: "already_resolved", details: { resolvedBy: first ? "yes" : "no" } });
      }
      if (first) expect(h.use(line, claim).device.name).toBe("server");
      else expect(refusal(() => h.use(line, claim))).toEqual(REFUSED);
      expect(h.list().length).toBe(first ? 1 : 0);
      if (first) h.remove(h.servers()[0]!.deviceId);
      h.t += 1000;
    }
    expect(h.told.security.at(-1)).toEqual({ event: "add_answered", yes: false, name: "server", message: "The web app turned the new server server away" });
  }));

  it("counts in the last moment of the hour, and then for addQuietMs", inHub((h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.t = T0 + HOUR - 1;
    h.use(line, claim);
    h.adds.answer(line.addId, true, h.t);
    h.t += QUIET - 1;
    expect(h.states()).toEqual(["server waiting"]);
    const r = h.use(line, claim);
    expect(r.device.name).toBe("server");
    h.t += 1;
    expect(refusal(() => h.use(line, claim))).toEqual(REFUSED);
    expect(h.states()).toEqual(["server stopped"]);
  }));

  it("is over with the hour, and there is none for an add that does not ask", inHub((h) => {
    const [line, box, claim] = [h.line(), h.ssh(), newClaim()];
    for (const [made, state] of [[line, "waiting"], [box, "waiting"]] as const) {
      expect(refusal(() => h.adds.answer(made.addId, true, h.t))).toMatchObject({ code: "invalid_state", details: { state } });
    }
    expect(refusal(() => h.adds.answer("add_nobody", true, h.t)).code).toBe("not_found");
    h.use(line, claim);
    h.t += QUIET;
    expect(refusal(() => h.adds.answer(line.addId, true, h.t))).toMatchObject({ code: "invalid_state", details: { state: "stopped" } });
    h.t = T0 + HOUR;
    for (const yes of [true, false]) expect(refusal(() => h.adds.answer(line.addId, yes, h.t)).code).toBe("expired");
    expect(refusal(() => h.use(line, claim))).toEqual(REFUSED);
  }));

  it("can be to take the add away, which ends its code", inHub(async (h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.use(line, claim);
    h.adds.dismiss(line.addId, h.t);
    expect(h.told.rings.at(-1)).toBe(`${line.addId} is answered`);
    expect(h.list()).toEqual([]);
    expect(refusal(() => h.use(line, claim))).toEqual(REFUSED);
    expect(refusal(() => h.adds.dismiss(line.addId, h.t)).code).toBe("not_found");
    // A server that was let in stays among the devices.
    const r = h.use(h.ssh(), claim);
    h.adds.dismiss(h.list()[0]!.addId, h.t);
    expect(await h.whose(r.token)).toBe(r.device.deviceId);
    // What was refused is on no page, so nobody takes it away.
    h.remove(r.device.deviceId);
    const other = h.line();
    h.use(other, claim);
    h.adds.answer(other.addId, false, h.t);
    expect(refusal(() => h.adds.dismiss(other.addId, h.t)).code).toBe("not_found");
  }));
});

describe("the hub's one place", () => {
  it("is never taken from a server that is there", inHub(async (h) => {
    const [box, line, claim] = [h.ssh(), h.line(), newClaim()];
    h.use(line, claim);
    const other = h.ssh("other");
    const there = { code: "already_exists", message: "the hub has a server already", retryable: false, details: { name: "build-box" } };
    const r: EnrollResponse = h.use(box, newClaim());
    // It was let in, and has not said hello yet.
    const refusesOthers = () => {
      expect(refusal(() => h.use(other, newClaim()))).toEqual(there);
      expect(refusal(() => h.use(line, claim))).toEqual(there);
      expect(refusal(() => h.adds.answer(line.addId, true, h.t))).toEqual(there);
      expect(refusal(() => h.adds.check(other.code, IP, h.t))).toEqual(there);
      // Somebody without the claim learns not even that.
      for (const code of [() => h.use(line, newClaim()), () => h.adds.check(line.code, IP, h.t)]) expect(refusal(code)).toEqual(REFUSED);
    };
    refusesOthers();
    // The owner removes it: then the yes and the code count again.
    h.remove(r.device.deviceId);
    h.adds.answer(line.addId, true, h.t);
    const second: EnrollResponse = h.use(line, claim);
    expect(second.device.name).toBe("server");
    h.hello(second.device.deviceId);
    const before = JSON.stringify(h.app.devices.get(second.device.deviceId));
    expect(h.adds.connects(h.t)).toEqual([]);
    for (const made of [other, line]) {
      expect(refusal(() => h.use(made, newClaim()))).toEqual(REFUSED);
      expect(refusal(() => h.adds.check(made.code, IP, h.t))).toEqual(REFUSED);
    }
    h.t += 30 * 86_400_000;
    there.details.name = "server";
    expect(refusal(() => h.ssh("build-box", "root@build-box"))).toEqual(there);
    expect(refusal(() => h.line())).toEqual(there);
    expect(JSON.stringify(h.app.devices.get(second.device.deviceId))).toBe(before);
    expect(await h.whose(second.token)).toBe(second.device.deviceId);
    expect(h.told.gone).toEqual([]);
  }));

  it("is kept by the owner's yes for the server that he meant", inHub((h) => {
    // Another computer has a code of its own ready, and is quicker than the server that the owner looked at.
    const [box, line, claim] = [h.ssh(), h.line(), newClaim()];
    h.use(line, claim, { hostname: "lab" });
    h.adds.answer(line.addId, true, h.t);
    const kept = { code: "already_exists", details: { name: "lab" } };
    h.t += QUIET - 1;
    expect(refusal(() => h.use(box, newClaim()))).toMatchObject(kept);
    expect(refusal(() => h.adds.check(box.code, IP, h.t))).toMatchObject(kept);
    expect(refusal(() => h.ssh("other"))).toMatchObject(kept);
    expect(refusal(() => h.adds.check(line.code, IP, h.t))).toEqual(REFUSED);
    expect(h.use(line, claim).device.name).toBe("lab");
    // A yes whose server never comes keeps nothing for ever, and a newer line ends it at once.
    for (const later of [QUIET, 0]) {
      h.remove(h.servers()[0]!.deviceId);
      const [next, his] = [h.line(), newClaim()];
      h.use(next, his);
      h.adds.answer(next.addId, true, h.t);
      if (later === 0) h.line();
      h.t += later;
      expect(h.use(h.ssh("other"), newClaim()).device.name).toBe("other");
    }
  }));

  it("is not kept by one that was let in and never said hello", inHub(async (h) => {
    const [made, claim] = [h.ssh(), newClaim()];
    h.use(made, claim);
    h.t += QUIET - 1;
    const silent: EnrollResponse = h.use(made, claim);
    h.t += QUIET - 1;
    expect(h.adds.connects(h.t)).toEqual([]);
    expect(refusal(() => h.ssh("other"))).toMatchObject({ code: "already_exists", details: { name: "build-box" } });
    h.t += 1;
    expect(h.adds.connects(h.t)).toEqual(["server", "line"]);
    const next = h.ssh("other");
    // It goes when the next one comes in, where the alarm of the hub (below) was not there before.
    expect(await h.whose(silent.token)).toBe(silent.device.deviceId);
    const r: EnrollResponse = h.use(next, newClaim());
    expect(await h.whose(silent.token)).toBeNull();
    expect(h.servers().map((d) => d.deviceId)).toEqual([r.device.deviceId]);
    expect(h.told.gone).toEqual([silent.device.deviceId]);
    expect(h.states()).toEqual(["other waiting"]);
  }));

  it("is free at once for the same address, unless its server came in the meantime", inHub(async (h) => {
    const first: EnrollResponse = h.use(h.ssh(), newClaim());
    h.t += 1000;
    expect(refusal(() => h.ssh("build-box", "sam@build-box")).code).toBe("already_exists");
    const again = h.ssh();
    const claim = newClaim();
    const second: EnrollResponse = h.use(again, claim);
    // The name is free with it.
    expect([second.device.name, h.servers().length, await h.whose(first.token)]).toEqual(["build-box", 1, null]);
    const third = h.ssh();
    h.hello(second.device.deviceId);
    expect(h.list()).toEqual([]);
    expect(refusal(() => h.use(third, claim))).toEqual(REFUSED);
    expect(await h.whose(second.token)).toBe(second.device.deviceId);
  }));

  it("belongs to a machine that setup made, also before its first hello", inHub((h) => {
    h.app.devices.create("machine", "cloud", T0);
    h.t += 30 * 86_400_000;
    expect(refusal(() => h.ssh("cloud", "root@cloud"))).toMatchObject({ code: "already_exists", details: { name: "cloud" } });
    expect(h.adds.connects(h.t)).toEqual([]);
  }));

  it("is offered with a line only while the hub has one", inHub((h) => {
    expect(h.adds.connects(h.t)).toEqual(["server", "line"]);
    h.offers = null;
    expect(h.adds.connects(h.t)).toEqual(["server"]);
  }));
});

describe("the list of adds", () => {
  it("has the form of the contract, the newest first", inHub((h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.t += 1000;
    h.ssh("lab-2", "ubuntu@203.0.113.7");
    h.use(line, claim, { hostname: "build-box" });
    const [ssh, asks] = h.list();
    const [asksExample, sshExample, stoppedExample] = statusWithAdds.adds;
    expect(Object.keys(asks!).sort()).toEqual(Object.keys(asksExample!).sort());
    expect(Object.keys(ssh!).sort()).toEqual(Object.keys(sshExample!).sort());
    h.t = T0 + HOUR;
    h.line();
    h.t += HOUR;
    expect(Object.keys(h.list()[0]!).sort()).toEqual(Object.keys(stoppedExample!).sort());
    expect(h.list()[0]!.state).toBe("stopped");
  }));

  it("says stopped after addQuietMs without a sign, or with the hour, and takes that back", inHub((h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.t += 1000;
    const box = h.ssh();
    const last = h.t + 20 * ASK;
    for (; h.t <= last; h.t += ASK) h.use(line, claim);
    h.t = last + QUIET - 1;
    expect(h.states()).toEqual(["build-box waiting", "server asks"]);
    h.t += 1;
    expect(h.states()).toEqual(["build-box waiting", "server stopped"]);
    // An add that stopped goes on when its server comes after all.
    h.use(line, claim);
    expect(h.states()).toEqual(["build-box waiting", "server asks"]);
    h.t = line.expiresAt - 1;
    h.use(line, claim);
    // A code that no server has used only waits for its hour: the image is on its way.
    h.t = box.expiresAt - 1;
    expect(h.states()).toEqual(["build-box waiting", "server stopped"]);
    h.t += 1;
    expect(h.states()).toEqual(["build-box stopped", "server stopped"]);
    const unused = h.line();
    h.t = unused.expiresAt - 1;
    expect(h.states()).toEqual(["null waiting", "build-box stopped"]);
    h.t += 1;
    expect(h.states()).toEqual(["null stopped", "build-box stopped"]);
  }));

  it("says stopped at once when its computer says so, until its server asks again", inHub((h) => {
    const made = h.ssh();
    const other = h.newComputer("Mac mini");
    for (const by of [other, ""]) expect(refusal(() => h.adds.stopped(made.addId, by, h.t))).toMatchObject({ code: "not_found" });
    h.t += 1000;
    expect(refusal(() => h.adds.stopped(h.line().addId, h.computer, h.t))).toMatchObject({ code: "not_found" });
    const { changed } = h.told;
    h.adds.stopped(made.addId, h.computer, (h.t += 1000));
    expect([h.states()[1], h.told.changed - changed, h.adds.nextChangeAt(h.t)]).toEqual(["build-box stopped", 1, T0 + 1000 + HOUR]);
    h.t += 1000;
    const r: EnrollResponse = h.use(made, newClaim());
    expect(h.list()[1]).toMatchObject({ name: "build-box", state: "waiting", deviceId: r.device.deviceId });
    // The command can end while the server is on its way: that one said its last word before.
    h.adds.stopped(made.addId, h.computer, (h.t += 1000));
    expect(h.states()[1]).toBe("build-box stopped");
    h.hello(r.device.deviceId);
    expect(h.list()).toEqual([]);
  }));

  it("tells the pages each time that a server went quiet, and when it asks again", inHub((h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.use(line, claim);
    const { changed } = h.told;
    const told = () => [h.told.changed - changed, ...h.states()];
    h.t += ASK;
    h.use(line, claim);
    expect(told()).toEqual([0, "server asks"]);
    h.wait(h.t + QUIET);
    expect(told()).toEqual([1, "server stopped"]);
    h.use(line, claim);
    expect(told()).toEqual([2, "server asks"]);
    h.wait(line.expiresAt);
    expect(told()).toEqual([3, "server stopped"]);
    expect(h.list()[0]).not.toHaveProperty("word");
    expect(h.told.rings.length).toBe(1);
  }));

  it("wakes the hub once for each change to stopped", inHub((h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.ssh();
    h.use(line, claim);
    const before = h.told.changed;
    expect(h.wait(T0 + 2 * HOUR)).toEqual([QUIET, HOUR]);
    expect(h.told.changed).toBe(before + 2);
    // An alarm for something else tells nothing again. One after a restart cannot know, and brings no other.
    h.adds.tick((h.t += 1000));
    expect(h.told.changed).toBe(before + 2);
    h.restart();
    expect(h.adds.nextChangeAt(h.t)).toBeNull();
    // A server that asks all the time moves the change, and the alarm comes once more.
    const next = h.line();
    const from = h.t;
    const wakes: number[] = [];
    let alarm = Infinity;
    for (h.t = from; h.t < from + HOUR + ASK; h.t += ASK) {
      if (h.t < next.expiresAt) h.use(next, claim);
      if (alarm <= h.t) {
        h.adds.tick(h.t);
        wakes.push(h.t - from);
        alarm = Infinity;
      }
      // The hub leaves an alarm that comes earlier.
      alarm = Math.min(alarm, h.adds.nextChangeAt(h.t) ?? Infinity);
    }
    expect(wakes).toEqual([QUIET, HOUR]);
    expect(h.states()[0]).toBe("server stopped");
    expect(refusal(() => h.use(line, claim))).toEqual(REFUSED);
  }));

  it("wakes the hub for a change that is due when a request came first", inHub((h) => {
    h.ssh();
    const before = h.told.changed;
    h.t = T0 + HOUR + 40;
    h.list();
    expect(h.wait(h.t + 1000)).toEqual([HOUR + 140]);
    expect(h.told.changed).toBe(before + 1);
  }));

  it("wakes the hub when a server that never said hello loses its place, which ends its token", inHub(async (h) => {
    const [made, claim] = [h.ssh(), newClaim()];
    h.use(made, claim);
    h.t = T0 + HOUR - 1000;
    const r: EnrollResponse = h.use(made, claim);
    const { changed } = h.told;
    const told = () => [h.told.changed - changed, ...h.states(), ...h.adds.connects(h.t)];
    expect(h.wait(h.t + QUIET - 1000)).toEqual([HOUR]);
    expect(told()).toEqual([1, "build-box stopped"]);
    expect([h.list()[0]!.deviceId, await h.whose(r.token)]).toEqual([r.device.deviceId, r.device.deviceId]);
    expect(h.wait(T0 + 2 * HOUR)).toEqual([HOUR - 1000 + QUIET]);
    expect(told()).toEqual([2, "build-box stopped", "server", "line"]);
    // It read the files with that token all the time. What is left is the add, for Try again.
    expect([h.told.gone, h.servers(), await h.whose(r.token)]).toEqual([[r.device.deviceId], [], null]);
    expect(h.list()[0]).not.toHaveProperty("deviceId");
  }));

  it("lets a server that lost its place come back while its code lives", inHub((h) => {
    const [made, claim] = [h.ssh(), newClaim()];
    const first: EnrollResponse = h.use(made, claim);
    h.wait(T0 + QUIET + 1000);
    expect(h.states()).toEqual(["build-box stopped"]);
    const again: EnrollResponse = h.use(made, claim);
    expect([again.device.name, again.device.deviceId === first.device.deviceId, h.states()]).toEqual(["build-box", false, ["build-box waiting"]]);
    h.hello(again.device.deviceId);
    expect(h.wait(T0 + HOUR)).toEqual([]);
    expect(h.servers().map((d) => d.deviceId)).toEqual([again.device.deviceId]);
  }));

  it("leaves a server alone that came with an admin's code and has not said hello", inHub((h) => {
    h.app.devices.create("machine", "home", T0, { appVersion: "0.2.0" });
    h.t += QUIET;
    const lab = h.ssh("lab");
    h.wait(h.t + QUIET);
    expect([h.servers().map((d) => d.name), h.told.gone]).toEqual([["home"], []]);
    h.use(lab, newClaim());
    expect(h.servers().map((d) => d.name)).toEqual(["lab"]);
  }));

  it("lets an add go after addListedMs, and one that was refused with its hour", inHub((h) => {
    const [box, line] = [h.ssh(), h.line()];
    h.use(line, newClaim());
    h.adds.answer(line.addId, false, h.t);
    const rows = () => h.app.db.all("SELECT * FROM adds").length;
    h.adds.tick((h.t = T0 + HOUR - 1));
    expect(rows()).toBe(2);
    h.adds.tick((h.t = T0 + HOUR));
    expect(rows()).toBe(1);
    h.adds.tick((h.t = T0 + DEFAULTS.addListedMs - 1));
    expect(h.list().map((a) => a.addId)).toEqual([box.addId]);
    h.t += 1;
    expect(h.list()).toEqual([]);
    h.adds.tick(h.t);
    expect(rows()).toBe(0);
  }));

  it("loses every add with the first hello of a server, since none of them can end well any more", inHub((h) => {
    const line = h.line();
    h.use(line, newClaim());
    h.t += 1000;
    // Two tries with other users of the same server, and the one that worked.
    h.ssh("w4", "plain@w4");
    h.adds.stopped(h.ssh("w4", "sam@w4").addId, h.computer, h.t);
    const r = h.use(h.ssh("w4", "root@w4"), newClaim());
    expect(h.list().length).toBe(4);
    h.hello(r.device.deviceId);
    expect(h.list()).toEqual([]);
    expect(h.told.rings.at(-1)).toBe(`${line.addId} is answered`);
    // Later hellos change nothing.
    const { changed } = h.told;
    h.hello(r.device.deviceId);
    expect(h.told.changed).toBe(changed);
  }));

  it("knows after a restart when a server asked last, to a tenth of addQuietMs", inHub((h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.use(line, claim);
    const last = T0 + 14 * 60_000;
    while (h.t < last) {
      h.t += ASK;
      h.use(line, claim);
    }
    h.t = last + QUIET - 1;
    expect(h.states()).toEqual(["server asks"]);
    h.restart();
    h.t = last + QUIET - QUIET / 10;
    expect(h.states()).toEqual(["server asks"]);
    h.t = last + QUIET;
    expect(h.states()).toEqual(["server stopped"]);
  }));
});

describe("strangers and a hub that fails", () => {
  it("counts unknown, used and old codes and other claims, and never holds up a good one", inHub((h) => {
    const [line, claim] = [h.line(), newClaim()];
    h.use(line, claim);
    const used = h.ssh();
    h.use(used);
    h.remove(h.servers()[0]!.deviceId);
    const unknown = { code: `lfe_${newClaim()}` };
    const bad = [() => h.use({ code: "" }), () => h.use(unknown, newClaim()), () => h.use(used, newClaim()), () => h.use(line, newClaim()), () => h.use(line)];
    for (let i = 0; i < DEFAULTS.codeFailuresMax; i++) expect(refusal(bad[i % bad.length]!)).toEqual(REFUSED);
    for (const again of bad) expect(refusal(again)).toMatchObject({ code: "rate_limited", details: { retryAfterMs: DEFAULTS.rateWindowMs } });
    // The owner's own server, behind the same address.
    expect(h.use(line, claim)).toMatchObject({ waiting: true });
    h.adds.answer(line.addId, true, h.t);
    expect(h.use(line, claim).device.name).toBe("server");
    // Its no comes through too, or its console would go on showing the word.
    h.remove(h.servers()[0]!.deviceId);
    const turned = h.line();
    h.use(turned, claim);
    h.adds.answer(turned.addId, false, h.t);
    expect(refusal(() => h.use(turned, claim))).toEqual(REFUSED);
    for (const again of [() => h.use(turned, newClaim()), () => h.adds.check(turned.code, IP, h.t), () => h.adds.check(unknown.code, IP, h.t)]) {
      expect(refusal(again)).toMatchObject({ code: "rate_limited" });
    }
    // Another address has its own count.
    expect(refusal(() => h.use(unknown, claim, { ip: "192.0.2.78" }))).toEqual(REFUSED);
    // The hour of a code that nobody used is over.
    const box = h.ssh();
    h.t = box.expiresAt;
    expect(refusal(() => h.use(box, claim))).toEqual(REFUSED);
  }));

  it("does all of a step or nothing when the database refuses a write", inHub(async (h) => {
    const { db, devices } = h.app;
    const claim = newClaim();
    let made: Made;
    let server: EnrollResponse;
    // Real writers behind the callbacks: an event and a ring are part of the step.
    const note = (k: string) => db.setMeta(`test ${k}`, (db.getMeta<number>(`test ${k}`) ?? 0) + 1);
    const host = (h.adds as unknown as { host: Record<string, unknown> }).host;
    for (const k of ["security", "asks", "answered"]) host[k] = () => note(k);
    const steps: [string, () => void][] = [
      ["a line", () => (made = h.line())],
      ["its server", () => h.use(made, claim)],
      ["a yes", () => h.adds.answer(made.addId, true, h.t)],
      ["the token", () => (server = h.use(made, claim))],
      ["a new token", () => (server = h.use(made, claim))],
      ["a code that takes the place of one that never came", () => ((h.t += QUIET), (made = h.ssh()))],
      ["its server", () => (server = h.use(made))],
      ["the hello", () => h.hello(server.device.deviceId)],
      ["the removal", () => h.remove(server.device.deviceId)],
      ["another line", () => (made = h.line())],
      ["its server", () => h.use(made, claim)],
      ["a no", () => h.adds.answer(made.addId, false, h.t)],
      ["a last line", () => ((h.t += 1000), (made = h.line()))],
      ["its server", () => h.use(made, claim)],
      ["taking it away", () => h.adds.dismiss(made.addId, h.t)],
    ];
    const counts: number[] = [];
    for (const [what, step] of steps) {
      const before = h.dump();
      const memory = JSON.stringify(devices.list());
      const { t } = h;
      for (let nth = 1; ; nth++) {
        let left = nth;
        db.run = (q, ...args) => {
          if (--left === 0) throw new FilesError("insufficient_storage", "the router's database is full");
          return Object.getPrototypeOf(db).run.call(db, q, ...args);
        };
        let failed = false;
        try {
          step();
        } catch (err) {
          expect((err as FilesError).code, what).toBe("insufficient_storage");
          failed = true;
        } finally {
          delete (db as Partial<typeof db>).run;
        }
        if (!failed) {
          counts.push(nth - 1);
          break;
        }
        expect(h.dump(), `${what}, write ${nth}`).toBe(before);
        expect(JSON.stringify(devices.list()), `${what}, write ${nth}`).toBe(memory);
        h.t = t;
      }
    }
    expect(Math.min(...counts)).toBeGreaterThan(0);
    expect(h.list()).toEqual([]);
    expect(h.servers()).toEqual([]);
  }));
});

describe("a long walk", () => {
  it("keeps every promise and shows the pages every change, whatever comes in whatever order", inHub((h) => {
    // The same walk each time.
    let seed = 7;
    const dice = (n: number) => (seed = (seed * 48_271) % 2_147_483_647) % n;
    const any = <T>(of: readonly T[]): T => of[dice(of.length)]!;
    const claims = [newClaim(), newClaim(), undefined];
    const computers = [h.computer, h.newComputer("Mac mini")];
    /** What this test knows of a code by itself. */
    const codes: (Made & { by?: string; address?: string; claim?: string | null; letInAt?: number; deviceId?: string; over?: boolean })[] = [];
    const recent = () => any(codes.slice(-4));
    const over = (which: (c: (typeof codes)[0]) => boolean) => codes.filter(which).forEach((c) => (c.over = true));
    const done: Record<string, number> = {};
    const steps: Record<string, () => void> = {
      line() {
        const made = h.line();
        over((c) => c.command !== undefined);
        codes.push(made);
      },
      ssh() {
        const [by, address] = [any(computers), any(["root@box", "root@lab"])];
        const made = h.ssh("box", address, by);
        over((c) => c.address === address && c.by === by);
        codes.push({ ...made, by, address });
      },
      use() {
        const [c, claim] = [recent(), any(claims)];
        const r = h.use(c, claim);
        // It got something, so the code is good, and this is the first claim that used it.
        expect([c.over, c.claim === undefined || c.claim === claim]).toEqual([undefined, true]);
        c.claim = claim ?? null;
        done[r.waiting === true ? "waits" : "comes in"] = (done[r.waiting === true ? "waits" : "comes in"] ?? 0) + 1;
        if (r.waiting !== true && c.command === undefined) c.letInAt ??= h.t;
        expect(c.letInAt === undefined).toBe(r.waiting === true);
        expect(h.t).toBeLessThan(Math.max(c.expiresAt, (c.letInAt ?? 0) + QUIET));
        if (r.waiting === true) return;
        if (h.told.gone.includes(c.deviceId ?? "")) c.deviceId = undefined;
        expect([c.deviceId ?? r.device.deviceId, ...h.servers().map((d) => d.deviceId)]).toEqual([r.device.deviceId, r.device.deviceId]);
        // Nobody gets in between the owner's yes and the server that he meant.
        expect(codes.filter((k) => k !== c && !k.over && k.command !== undefined && k.deviceId === undefined && h.t < (k.letInAt ?? 0) + QUIET)).toEqual([]);
        c.deviceId = r.device.deviceId;
      },
      answer() {
        const asks = h.list().find((a) => a.state === "asks" && dice(4) > 0);
        const [c, yes] = [codes.find((k) => k.addId === asks?.addId) ?? recent(), dice(3) > 0];
        h.adds.answer(c.addId, yes, h.t);
        expect([c.over, c.letInAt, typeof c.claim, h.t < c.expiresAt]).toEqual([undefined, undefined, "string", true]);
        if (yes) c.letInAt = h.t;
        else c.over = true;
      },
      dismiss() {
        const c = recent();
        h.adds.dismiss(c.addId, h.t);
        c.over = true;
      },
      hello() {
        const [d] = h.servers();
        if (d === undefined) return;
        h.hello(d.deviceId);
        over(() => true);
        expect(h.list()).toEqual([]);
        h.told.changed += 1;
      },
      stopped() {
        const c = codes.findLast((k) => k.by !== undefined) ?? recent();
        h.adds.stopped(c.addId, c.by ?? "", h.t);
        expect([c.over, h.list().find((a) => a.addId === c.addId)?.state]).toEqual([undefined, "stopped"]);
      },
      remove() {
        const [d] = h.servers();
        if (d === undefined) return;
        h.remove(d.deviceId);
        over((c) => c.deviceId === d.deviceId);
        h.told.changed += 1;
      },
      computer() {
        const i = dice(2);
        h.remove(computers[i]!);
        over((c) => c.by === computers[i]);
        computers[i] = h.newComputer(`Mac ${i}`);
        h.told.changed += 1;
      },
      wait: () => h.wait(h.t + any([1000, ASK, 5 * 60_000, QUIET - 60_000, QUIET + 60_000, HOUR])),
      restart() {
        h.restart();
        h.wait(h.t + 100);
      },
    };
    const count = (query: string) => h.app.db.one<{ n: number }>(`SELECT count(*) AS n FROM ${query}`)!.n;
    const record = (id: string) => JSON.stringify([h.app.devices.get(id), h.app.db.all("SELECT * FROM cred WHERE subject = ?", id)]);
    // What comes most often stands here more than once.
    const often = [...Object.keys(steps), "line", "use", "use", "use", "use", "use", "use", "answer", "answer", "answer", "answer"];
    steps["line"]!();
    for (let i = 0; i < 4000; i++) {
      const there = h.servers().find((d) => d.lastSeenAt !== null);
      const before = there === undefined ? "" : record(there.deviceId);
      const what = any(often);
      try {
        steps[what]!();
        done[what] = (done[what] ?? 0) + 1;
      } catch (err) {
        if (!(err instanceof FilesError)) throw err;
      }
      h.flush();
      const at = `step ${i}, ${what}`;
      expect(h.page, at).toBe(h.look());
      expect([h.servers().length, count("adds"), count("cred WHERE kind = 'device'")].map((n, k) => n <= [1, 5, 1][k]!), at).toEqual([true, true, true]);
      if (there !== undefined && what !== "hello" && what !== "remove") expect(record(there.deviceId), at).toBe(before);
    }
    expect(Math.min(...[...Object.keys(steps), "waits", "comes in"].map((what) => done[what] ?? 0)), JSON.stringify(done)).toBeGreaterThan(20);
  }));
});

// -- joined -------------------------------------------------------------------------------------------

describe("joined to the running hub", () => {
  const clock = { t: T0 };
  let asBefore: () => void;
  /** How often the platform started the hub's object. */
  let starts = 0;
  const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(env.CONTROL.getByName("control"), async (c: Control) => fn((c as unknown as { app: App }).app));
  let dep: Deployment;
  let web: Web;
  let laptop: Who;
  /** What was sent, written and woken since the last look. `set`: those of the rows that are an alarm that was set. */
  const cost = { requests: 0, rows: 0, set: 0, alarms: 0 };
  /** The platform's alarm, when it is due by the clock of this test. */
  const ring = () =>
    withApp(async (app) => {
      const { alarmAt } = app as unknown as { alarmAt: number | null };
      if (alarmAt === null || alarmAt > clock.t) return;
      cost.alarms += 1;
      await app.alarm();
    });
  const send = (method: string, path: string, who: Who, body?: unknown) => {
    cost.requests += 1;
    return call(method, path, who, body);
  };
  const add = (name: string) => ({ kind: "machine", for: "new", via: "ssh", name, address: `root@${name}` });
  const enroll = (code: string, claim: string, ip = IP, hostname?: string) => send("POST", "/v1/enroll", { ip }, { code, ...INFO, claim, hostname });
  /** What the hub takes on beside a new computer, which any hub with a passkey takes (joins.test.ts). */
  const status = async () => {
    const s = await ok(call("GET", "/v1/status", laptop));
    return { ...s, connects: s.connects?.filter((c: string) => c !== "computer") };
  };
  const removeServers = async () => {
    for (const d of (await status()).devices as Json[]) if (d.kind === "machine") await ok(call("DELETE", `/v1/devices/${d.deviceId}`, { token: dep.admin.token }), 204);
  };

  beforeAll(async () => {
    setClock(() => clock.t);
    // The platform can replace the object at any time, so each new one counts.
    asBefore = asRelease((app) => {
      starts += 1;
      const run = app.db.run.bind(app.db);
      app.db.run = (q, ...args) => {
        const n = run(q, ...args);
        cost.rows += n;
        return n;
      };
      // An alarm that is set is billed as a row.
      const { storage } = app.ctx;
      const setAlarm = storage.setAlarm.bind(storage);
      storage.setAlarm = (at) => ((cost.rows += 1), (cost.set += 1), setAlarm(at));
    });
    dep = await bootstrap("none");
    web = await webLogin(dep.admin.token);
    laptop = { token: dep.laptop.token };
  });

  afterAll(() => {
    asBefore();
    setClock(null);
  });

  it("gives one server and one token when eight servers use a code at once", async () => {
    const { code } = await ok(send("POST", "/v1/enrollment-codes", laptop, add("build-box")), 201);
    const claims = Array.from({ length: 8 }, newClaim);
    const all = await Promise.all(claims.map(async (claim) => (await enroll(code, claim)).json<Json>()));
    expect(all.map((r) => r.error?.code ?? "in").sort()).toEqual([...Array(7).fill("code_invalid"), "in"]);
    const won = all.findIndex((r) => r.error === undefined);
    const first = all[won]!;
    // The same one asks eight times at once: one device, and one of the tokens is good.
    const again = await Promise.all(claims.map(async () => ok(enroll(code, claims[won]!), 201)));
    expect(new Set([first, ...again].map((r) => r.device.deviceId)).size).toBe(1);
    const good: string[] = [];
    for (const { token } of [first, ...again]) if ((await call("GET", "/v1/status", { token, ip: "192.0.2.90" })).ok) good.push(token);
    expect(good.length).toBe(1);
    const s = await status();
    expect(s.devices.filter((d: Json) => d.kind === "machine").length).toBe(1);
    expect([s.connects, s.adds.length]).toEqual([[], 1]);
    const { peer } = await device(good[0]!, "machine");
    expect((await status()).adds).toBeUndefined();
    expect((await fails(enroll(code, claims[won]!), 401, "code_invalid")).message).toBe(REFUSED.message);
    expect((await fails(send("POST", "/v1/enrollment-codes", laptop, add("other")), 409, "already_exists")).details).toEqual({ name: "build-box" });
    peer.close();
    await removeServers();
    expect((await status()).connects).toEqual(["server", "line"]);
  });

  it("takes one answer when a yes and a no come at once, and one of a removal and an enrollment", async () => {
    await stepUp(web);
    for (let i = 0; i < 6; i++) {
      const line = await ok(send("POST", "/v1/enrollment-codes", { cookie: web.cookie }, newLine), 201);
      const claim = newClaim();
      await ok(enroll(line.code, claim), 202);
      const answer = (yes: boolean) => send("POST", `/v1/adds/${line.addId}/answer`, { cookie: web.cookie }, { yes });
      const [a, b] = await Promise.all([answer(i % 2 === 0), answer(i % 2 === 1)]);
      const [won, lost] = a.status === 204 ? [a, b] : [b, a];
      await ok(won, 204);
      const e = await fails(lost, 409, "already_resolved");
      await ok(enroll(line.code, claim, `192.0.2.${i}`), e.details.resolvedBy === "yes" ? 201 : 401);
      await removeServers();

      const { token, device: d } = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: `Mac ${i}` }), 201);
      const { code } = await ok(send("POST", "/v1/enrollment-codes", { token }, add(`box-${i}`)), 201);
      const remove = () => call("DELETE", `/v1/devices/${d.deviceId}`, { token: dep.admin.token });
      const use = () => enroll(code, newClaim(), `192.0.2.${i}`);
      const [gone, came] = i % 2 === 0 ? await Promise.all([remove(), use()]) : (await Promise.all([use(), remove()])).reverse() as [Response, Response];
      await ok(gone, 204);
      const server = ((await status()).devices as Json[]).find((x) => x.kind === "machine");
      expect([came.status, server?.name]).toEqual(came.status === 201 ? [201, `box-${i}`] : [401, undefined]);
      expect((await status()).adds).toBeUndefined();
      await removeServers();
    }
  });

  it("asks for the unlock, rings, and shows each step on an open page", async () => {
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    const page = { cookie: web.cookie };
    await fails(send("POST", "/v1/enrollment-codes", page, newLine), 403, "step_up_required");
    await stepUp(web);
    const line = await ok(send("POST", "/v1/enrollment-codes", page, newLine), 201);
    expect(line.command).toContain(`LUNAFOLD_ENROLL_CODE=${line.code} sh`);
    const { peer } = await viewer(web.cookie, ["status"]);
    const shown = (state: string | null) => peer.wait((m) => m.type === "status.changed" && (m.status.adds?.[0]?.state ?? null) === state, `an add that is ${state}`);
    const claim = newClaim();
    const { word } = await ok(enroll(line.code, claim, IP, "build-box"), 202);
    expect((await shown("asks")).status.adds[0]).toMatchObject({ word, name: "build-box" });
    const rings = () => withApp((app) => app.db.all<{ k: string }>("SELECT k FROM push_ring").map((r) => r.k));
    expect(await rings()).toEqual([line.addId]);
    // The hub's object starts anew: the server goes on waiting, and the page goes on hearing.
    await evictDurableObject(env.CONTROL.getByName("control"));
    expect(await ok(enroll(line.code, claim), 202)).toMatchObject({ word });
    expect(await rings()).toEqual([line.addId]);
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    const answer = (yes: boolean) => send("POST", `/v1/adds/${line.addId}/answer`, page, { yes });
    await fails(answer(true), 403, "step_up_required");
    await stepUp(web);
    await ok(answer(true), 204);
    await shown("waiting");
    expect(await rings()).toEqual([]);
    const { token } = await ok(enroll(line.code, claim), 201);
    const server = await device(token, "machine");
    await shown(null);
    const warnings = (await status()).warnings.filter((w: Json) => w.code === "security_event").map((w: Json) => w.message);
    expect(warnings.slice(-3)).toEqual(["The web app made a line for a new server", "The web app let the new server build-box in", "The new server build-box came in, with a line from the web app"]);
    server.peer.close();
    peer.close();
    await removeServers();
  });

  it("still gives the server that is there a new token for an admin's code", async () => {
    const mint = () => ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "box" }), 201);
    const first = await ok(enroll((await mint()).code, newClaim()), 201);
    const second = await ok(enroll((await mint()).code, newClaim()), 201);
    expect(second.device.deviceId).toBe(first.device.deviceId);
    // For a new server an admin token counts as the computer that it was issued to.
    await removeServers();
    await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, add("lab")), 201);
    expect((await status()).adds).toMatchObject([{ name: "lab", by: dep.laptop.device.deviceId }]);
    await fails(call("POST", "/v1/enrollment-codes", laptop, { kind: "machine", name: "box" }), 403, "forbidden");
    await ok(call("DELETE", `/v1/adds/${(await status()).adds[0].addId}`, { token: dep.admin.token }), 204);
  });

  const stopped = (m: Json) => m.type === "status.changed" && m.status.adds?.[0]?.state === "stopped";

  it("costs little: an add, and a line that waits its whole hour", async () => {
    const spent = () => {
      const was = { ...cost };
      Object.assign(cost, { requests: 0, rows: 0, set: 0, alarms: 0 });
      return was;
    };
    spent();
    const made = await ok(send("POST", "/v1/enrollment-codes", laptop, add("build-box")), 201);
    const { token } = await ok(enroll(made.code, newClaim()), 201);
    const added = spent();
    expect(added.requests).toBe(2);
    // And one more when the hub's next alarm was later than the end of the add.
    expect(added.rows - added.set).toBeLessThanOrEqual(6);
    expect(added.set).toBeLessThanOrEqual(1);
    (await device(token, "machine")).peer.close();
    await removeServers();

    await stepUp(web);
    const { peer } = await viewer(web.cookie, ["status"]);
    await ring();
    spent();
    const line = await ok(send("POST", "/v1/enrollment-codes", { cookie: web.cookie }, newLine), 201);
    const claim = newClaim();
    while (clock.t < line.expiresAt) {
      await ring();
      await ok(enroll(line.code, claim), 202);
      clock.t += ASK;
    }
    const waited = spent();
    expect(waited.requests).toBe(1 + HOUR / ASK);
    // Measured: 31 rows. Three alarms: the computer's presence, the phone's ring, and one look while the server still asks.
    // An object that starts anew in the middle can add a few.
    expect(waited.rows).toBeLessThanOrEqual(40);
    expect(waited.alarms).toBeLessThanOrEqual(5);
    await fails(enroll(line.code, claim), 401, "code_invalid");
    // The page hears of the end once. An object that started anew cannot know, and may say it again.
    const before = starts;
    clock.t += 100;
    await ring();
    await peer.wait(stopped);
    clock.t += QUIET;
    await ring();
    await status();
    expect(peer.messages.filter(stopped).length).toBeLessThanOrEqual(starts - before);
    peer.close();
  });

  it("tells an open page that an add stopped, also when a request comes just before the alarm", async () => {
    const { peer } = await viewer(web.cookie, ["status"]);
    await ok(send("POST", "/v1/enrollment-codes", laptop, add("build-box")), 201);
    clock.t += QUIET;
    await status();
    clock.t += 100;
    await ring();
    await peer.wait(stopped);
    peer.close();
  });
});
