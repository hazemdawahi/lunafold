// A computer that joins (auth.md §4.7), as setup and the owner's page do it: real requests, with what the computer itself
// has to check before it shows its claim.
import { expect } from "vitest";
import { DEFAULTS, joinNumberText, parseJoin, type CreateJoinRequest } from "../../../contracts/ts/src/index.ts";
import { fromBase64url, base64url, randomBytes, sha256Hex } from "../../src/lib/crypto.ts";
import { call, ok, stepUp, type Json, type Web, type Who } from "./client.ts";
import { expectFits } from "./schema.ts";
import { inApp } from "./push.ts";

export const JOINS = "/v1/join-requests";
export const fits = (v: Json, def: string): void => expectFits(v, def, "files-api.json");

/** The owner's page makes a line; returns its code. */
export async function openDoor(web: Web): Promise<string> {
  await stepUp(web);
  const door = await ok(call("POST", "/v1/join-doors", { cookie: web.cookie }, {}), 201);
  fits(door, "JoinDoorResponse");
  return door.code;
}

/** Setup's proof that it holds the Cloudflare account: its hash is the Worker's secret from now on. */
export async function proveAccount(at: number, secret = true): Promise<string> {
  const proof = `lfj_${String(at).padStart(13, "0")}_${base64url(randomBytes(32))}`;
  if (secret) await setSecret(await sha256Hex(proof));
  return proof;
}
export const setSecret = (hash: string | undefined): Promise<void> => inApp((app) => void Object.assign(app.env, { LUNAFOLD_JOIN_SHA256: hash }));

/** Another number each time: one that somebody typed already opens nothing, and by chance that is one in a thousand. */
let last = Math.floor(Math.random() * 1000);
const nextNumber = (): string => String((last = (last + 7) % 1000)).padStart(DEFAULTS.joinNumberDigits, "0");

export class NewComputer {
  claim = "";
  number = "";
  id = "";
  host = "";

  constructor(
    readonly name = "MacBook-Air",
    readonly who: Who = { ip: "192.0.2.50" },
    readonly more: Partial<CreateJoinRequest> = {},
  ) {}

  /** A new claim and a new number; returns their hashes. */
  async pick(number = nextNumber()): Promise<{ claimSha256: string; numberSha256: string }> {
    this.claim = base64url(randomBytes(32));
    this.number = number;
    return this.hashes();
  }

  async hashes(): Promise<{ claimSha256: string; numberSha256: string }> {
    return { claimSha256: await sha256Hex(this.claim), numberSha256: await sha256Hex(joinNumberText(this.claim, this.number)) };
  }

  body(hashes: { claimSha256: string; numberSha256: string }, by: { door: string } | { accountProof: string }): CreateJoinRequest {
    return { name: this.name, os: "darwin", arch: "arm64", appVersion: "0.2.0", ...hashes, ...this.more, ...by };
  }

  /** The request alone, whatever the answer. */
  async tries(by: { door: string } | { accountProof: string }, number?: string): Promise<Response> {
    return call("POST", JOINS, this.who, this.body(await this.pick(number), by));
  }

  async asks(by: { door: string } | { accountProof: string }, number?: string): Promise<this> {
    const opened = await ok(this.tries(by, number), 201);
    fits(opened, "JoinOpenResponse");
    this.id = opened.requestId;
    this.host = opened.host;
    return this;
  }

  async stands(): Promise<Json> {
    const answer = await ok(call("GET", `${JOINS}/${this.id}`, this.who));
    fits(answer, "JoinWaitResponse");
    return answer;
  }

  /** Another number in the same request, or `to`. The one before stays when the hub does not take it. */
  async again(to?: string): Promise<Response> {
    const { claim, number } = this;
    const res = await call("POST", `${JOINS}/${this.id}/again`, this.who, { claim, ...(await this.pick(to)) });
    if (!res.ok) Object.assign(this, { claim, number });
    return res;
  }

  /** Shows its claim, and the hash of the key that it had before, if it had one. */
  async come(claim = this.claim, oldToken?: string): Promise<Response> {
    return call("POST", `${JOINS}/${this.id}/device`, this.who, { claim, ...(oldToken === undefined ? {} : { oldTokenSha256: await sha256Hex(oldToken) }) });
  }

  /** What it checks before it comes: everything that the passkey signed is its own. True when its number is, too. */
  async checks(): Promise<boolean> {
    const { state, yes, passkeys } = await this.stands();
    expect(state).toBe("approved");
    const s = parseJoin(yes.statement)!;
    const text = (part: string) => new TextDecoder().decode(fromBase64url(part));
    const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(yes.statement)));
    const client = JSON.parse(text(yes.clientDataJSON));
    expect(client).toMatchObject({ type: "webauthn.get", challenge: base64url(digest) });
    expect(new URL(client.origin).hostname).toBe(this.host);
    expect(passkeys.map((p: Json) => p.passkeyId)).toContain(s.passkeyId);
    const { claimSha256, numberSha256 } = await this.hashes();
    expect(s).toMatchObject({ host: this.host, requestId: this.id, claimSha256, name: this.name });
    const { sealKey } = this.more;
    expect([s.sealKey, s.numberSha256]).toEqual([sealKey, sealKey && numberSha256]);
    return s.number === this.number;
  }

  async comesIn(): Promise<Json> {
    expect(await this.checks()).toBe(true);
    const got = await ok(this.come(), 201);
    fits(got, "JoinDeviceResponse");
    return got;
  }
}

/** The owner types `number` on his page: the options, which his passkey signs next. */
export const typed = (web: Web, id: string, number: string): Promise<Response> => call("POST", `${JOINS}/${id}/yes/options`, { cookie: web.cookie }, { number });

/** The answer of his passkey to `options`. */
export async function signed(web: Web, id: string, options: Json): Promise<Response> {
  return call("POST", `${JOINS}/${id}/yes`, { cookie: web.cookie }, { ceremonyId: options.ceremonyId, response: await web.auth.assert(options.optionsJSON) });
}

export async function sayYes(web: Web, id: string, number: string): Promise<Json> {
  const join = await ok(signed(web, id, await ok(typed(web, id, number))));
  fits(join, "JoinRequest");
  return join;
}

/** The whole way of one more computer: its device and its token. */
export async function joinComputer(web: Web, name?: string): Promise<{ device: Json; token: string }> {
  const computer = await new NewComputer(name).asks({ door: await openDoor(web) });
  await sayYes(web, computer.id, computer.number);
  return computer.comesIn();
}
