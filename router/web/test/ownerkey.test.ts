import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { D, joinNumberText, joinText, ownerYesStatement, type AuthenticationResponseJSON } from "../src/contract.ts";
import { ownerKeyStatement, parseValuesYes, SEAL_KEY, valuesYesText, type OwnerCopy, type OwnerKeyAsk, type ValuesComputer, type ValuesView } from "../../../contracts/ts/src/values.ts";
import { setFetch } from "../src/api/http.ts";
import { sha256Hex } from "../src/lib/format.ts";
import { hashOf, newOwnerKey, nonceOf, prfFor, prfOf, unwrapKey, wrapKey } from "../src/lib/ownerkey.ts";
import { newSealKey, open, seal } from "../src/lib/seal.ts";
import * as passkeys from "../src/auth/passkeys.ts";
import { app } from "../src/state/app.ts";
import { bring, bringAfterJoin, canOpen, keyNamedBy } from "../src/state/bringValues.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { status } from "./helpers/hub.ts";

// The owner's key (contracts/values.md §11): what is wrapped and opened, what the page tells the hub, and that nothing of
// what the passkey gave is ever in it. The browsers' own passkeys are in e2e/computer-values.spec.ts.

const passkey = vi.hoisted(() => ({ asked: [] as Array<{ challenge: string; extensions?: { prf: { eval: { first: Uint8Array } } } }>, prf: null as null | (() => Uint8Array<ArrayBuffer>), gave: [] as Uint8Array[] }));
vi.mock("@simplewebauthn/browser", async (real) => ({
  ...(await real<object>()),
  startAuthentication: async ({ optionsJSON }: { optionsJSON: (typeof passkey.asked)[number] }) => {
    passkey.asked.push(optionsJSON);
    const first = optionsJSON.extensions && passkey.prf?.();
    if (first) passkey.gave.push(first);
    return { id: "cred", response: {}, clientExtensionResults: first ? { prf: { results: { first: first.buffer } } } : {} };
  },
}));

const bytesOf = (n: number) => new Uint8Array(32).fill(n);
const zero = (b: Uint8Array) => b.every((x) => x === 0);
const MIX = Buffer.from(bytesOf(7)).toString("base64url");

describe("wrapping (values.md §11.2)", () => {
  it("opens with the same bytes, seals and opens a value, and leaves nothing of what it took", async () => {
    const { sealKey, secret } = await newOwnerKey();
    expect(sealKey).toMatch(SEAL_KEY);
    const [prf, again] = [bytesOf(1), bytesOf(1)];
    const wrapped = await wrapKey(secret, prf);
    expect([zero(secret), zero(prf)]).toEqual([true, true]);
    const keys = (await unwrapKey(sealKey, wrapped, again))!;
    expect(zero(again)).toBe(true);
    // It can be used, never read.
    await expect(crypto.subtle.exportKey("pkcs8", keys.privateKey)).rejects.toThrow();
    const context = { kind: "env", deploymentId: "dep", to: "psk", spaceId: "spc", root: "a", name: ".env", version: 3 } as const;
    expect(new TextDecoder().decode(await open(keys, context, await seal(sealKey, context, new TextEncoder().encode("A=1"))))).toBe("A=1");
  });

  it("is the format of the contract: 12 bytes, then AES-256-GCM under HKDF-SHA256 without a salt", async () => {
    const { sealKey, secret } = await newOwnerKey();
    const plain = Buffer.from(secret);
    const wrapped = Buffer.from(await wrapKey(secret, bytesOf(1)), "base64url");
    const { createDecipheriv, hkdfSync } = await import("node:crypto");
    const key = Buffer.from(hkdfSync("sha256", bytesOf(1), "", "lunafold/owner-key/v1", 32));
    const d = createDecipheriv("aes-256-gcm", key, wrapped.subarray(0, 12));
    d.setAuthTag(wrapped.subarray(-16));
    expect(Buffer.concat([d.update(wrapped.subarray(12, -16)), d.final()]).equals(plain)).toBe(true);
    expect(sealKey).toMatch(SEAL_KEY);
  });

  it("gives nothing for another output or a changed text, and overwrites what it took", async () => {
    const { sealKey, secret } = await newOwnerKey();
    const wrapped = await wrapKey(secret, bytesOf(1));
    const other = bytesOf(2);
    expect(await unwrapKey(sealKey, wrapped, other)).toBeNull();
    expect(zero(other)).toBe(true);
    expect(await unwrapKey(sealKey, `A${wrapped.slice(1)}`.replace(wrapped, "AAAA"), bytesOf(1))).toBeNull();
    expect(await unwrapKey(sealKey, "", bytesOf(1))).toBeNull();
  });

  it("asks prf with the mix, and reads what it gave without a copy", () => {
    expect(prfFor(MIX)).toEqual({ prf: { eval: { first: bytesOf(7) } } });
    const gave = bytesOf(9);
    prfOf({ prf: { results: { first: gave.buffer } } })!.fill(0);
    expect(zero(gave)).toBe(true);
    for (const none of [{}, { prf: {} }, { prf: { enabled: true } }, null]) expect(prfOf(none)).toBeNull();
  });
});

// -- the prompts ----------------------------------------------------------------------------------------------

const DEPLOYMENT = status().deploymentId;
const PSK = "psk_01";
let sent: Array<{ method: string; path: string; query: string; body: Record<string, unknown> }>;
/** What the hub does about the key: null while it is switched off. */
let about: ((offered: string | undefined, body: Record<string, unknown>) => OwnerKeyAsk | undefined) | null;
let answers: Record<string, () => Response>;
let nonces: "right" | "wrong";

const at = 1;
const CLAIM = "claim_1";
/** The statement of a join: of the request that `dev_1` came of, with the number that its screen shows. */
const joinOf = async (says: { deploymentId: string; passkeyId: string; at: number; nonce: string }, number = "482") =>
  joinText({ ...says, host: "hub.example", requestId: "jrq_1", claimSha256: await sha256Hex(CLAIM), numberSha256: await sha256Hex(joinNumberText(CLAIM, "482")), sealKey: NEW_KEY, name: "Air", number });
async function options(path: string, body: Record<string, unknown>): Promise<Response> {
  const ownerKey = about?.(body.ownerKey as string | undefined, body);
  const nonce = ownerKey?.do === "keep" && nonces === "right" ? await nonceOf(body.ownerKey as string, ownerKey.mix) : "bm9uY2U";
  const says = { deploymentId: DEPLOYMENT, passkeyId: PSK, at, nonce };
  const statement = path.startsWith("/v1/join")
    ? await joinOf(says)
    : path.startsWith("/v1/values")
      ? valuesYesText({ lunafold: "values-yes", v: 1, ...says, project: null, deviceId: "dev_1", keys: [{ deviceId: "dev_1", sealKey: NEW_KEY }] })
      : body.ownerYes
        ? ownerYesStatement({ ...says, modes: { claude: ["auto"] } })
        : ownerKey?.do === "keep"
          ? ownerKeyStatement(says)
          : undefined;
  return json(200, { ceremonyId: `cer_${sent.length}`, optionsJSON: { challenge: statement ? await hashOf(statement) : "x" }, statement, ownerKey });
}
let NEW_KEY = "";

beforeEach(async () => {
  NEW_KEY ||= (await newSealKey()).sealKey;
  sent = [];
  about = (offered) => (offered ? { do: "keep", mix: MIX } : { do: "offer" });
  nonces = "right";
  Object.assign(passkey, { asked: [], gave: [], prf: () => bytesOf(1) });
  answers = {
    "/v1/auth/login/verify": () => json(200, { webSession: { stepUpAt: 5 } }),
    "/v1/join-requests/jrq_1/yes": () => json(200, { requestId: "jrq_1", state: "approved" }),
    "/v1/values/yes": () => json(201, {}),
  };
  setFetch(hub);
  app.set({ auth: "signed_in", status: status() });
});
const hub: Parameters<typeof setFetch>[0] = async (input, init) => {
  const url = new URL(input, "https://hub.example");
  const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
  sent.push({ method: init?.method ?? "GET", path: url.pathname, query: url.search, body });
  if (answers[url.pathname]) return answers[url.pathname]!();
  return url.pathname.endsWith("/options") ? options(url.pathname, body) : apiError(404, "not_found");
};
afterEach(() => {
  app.set({ auth: "unknown", status: null });
});

const verify = () => sent.filter((s) => !s.path.endsWith("/options"))[0]!.body as { response: AuthenticationResponseJSON; ownerKey?: { wrapped: string } };
/** No request has what the passkey gave: neither as bytes nor in a text. */
function nothingLeft(): void {
  const all = JSON.stringify(sent);
  for (const b of [bytesOf(1), bytesOf(2)]) for (const form of ["base64", "base64url", "hex"] as const) expect(all).not.toContain(Buffer.from(b).toString(form));
  // As a word of JSON: the three letters stand in a sealed text by chance.
  expect(all).not.toContain('"prf"');
  for (const b of passkey.gave) expect(zero(b)).toBe(true);
}

describe("a prompt that makes a key (values.md §11.2)", () => {
  it.each([
    ["a step-up", () => passkeys.createSignIn(true).run()],
    ["the yes to modes", () => passkeys.createOwnerYes().run()],
    ["a yes to values", () => passkeys.createValuesYes(null, "dev_1").run()],
    ["a join", () => passkeys.createJoinYes("jrq_1").run("482")],
  ])("%s: two questions to the hub, one to the passkey", async (_what, run) => {
    await run();
    const [first, second, ...rest] = sent;
    expect(rest).toHaveLength(1);
    expect(first!.body).not.toHaveProperty("ownerKey");
    expect(second!.body).toEqual({ ...first!.body, ownerKey: expect.stringMatching(SEAL_KEY) as string });
    expect(passkey.asked).toHaveLength(1);
    expect(verify().response).toEqual({ id: "cred", response: {}, clientExtensionResults: {} });
    const keys = await unwrapKey(second!.body.ownerKey as string, verify().ownerKey!.wrapped, bytesOf(1));
    expect(keys).not.toBeNull();
    nothingLeft();
  });

  it("signing in asks for nothing of it", async () => {
    about = null;
    await passkeys.createSignIn(false).run();
    expect(sent.map((s) => s.body)).toEqual([{}, { ceremonyId: "cer_1", response: { id: "cred", response: {}, clientExtensionResults: {} } }]);
  });

  it("a second question that fails leaves the first one good", async () => {
    let n = 0;
    about = () => {
      if (++n === 2) throw new Error("away");
      return { do: "offer" };
    };
    expect(await passkeys.createSignIn(true).run()).toEqual({ stepUpAt: 5 });
    expect(passkey.asked[0]!.extensions).toBeUndefined();
    expect(verify()).not.toHaveProperty("ownerKey");
  });

  it("a statement that names another key is never put before the passkey", async () => {
    nonces = "wrong";
    await expect(passkeys.createSignIn(true).run()).rejects.toThrow("Your hub asked for something else.");
    expect(passkey.asked).toEqual([]);
  });

  it("switched off, or a hub from before: one question as ever", async () => {
    about = null;
    await passkeys.createJoinYes("jrq_1").run("482");
    expect(sent.map((s) => s.body)).toEqual([{ number: "482" }, expect.not.objectContaining({ ownerKey: expect.anything() as unknown })]);
    expect(passkey.asked[0]!.extensions).toBeUndefined();
  });
});

// -- opening --------------------------------------------------------------------------------------------------

const FILES = Array.from({ length: 11 }, (_, i) => ({ spaceId: "spc_1", root: `p${i}`, name: ".env", text: `NAME_${i}=sample-value-${i}\n` }));

/** A hub with an owner's key, the computer that lacks files, and the owner's copies of them. */
async function withCopies(over: Partial<ValuesComputer> = {}) {
  const target = await newSealKey();
  NEW_KEY = target.sealKey;
  const { sealKey, secret } = await newOwnerKey();
  const wrapped = await wrapKey(secret, bytesOf(1));
  const says = { deploymentId: DEPLOYMENT, passkeyId: PSK, at, nonce: "bm9uY2U" };
  const statement = await joinOf(says);
  const part = { yesId: "yes_1", clientDataJSON: "", authenticatorData: "", signature: "" };
  const computer: ValuesComputer = { deviceId: "dev_1", sealKey: target.sealKey, yes: { ...part, statement, claim: CLAIM }, projects: 11, here: 0, waits: [{ why: "off", by: "dev_2", projects: 11 }], openable: 11, ...over };
  const view = { files: [], yeses: [], computers: [computer], ownerKeys: [{ ...part, passkeyId: PSK, sealKey, mix: MIX, statement: "" }] } as ValuesView;
  let copies: OwnerCopy[] = await Promise.all(
    FILES.map(async ({ text, ...f }, i) => ({ ...f, version: i + 1, next: 4, replaces: 3, sealed: await seal(sealKey, { kind: "env", deploymentId: DEPLOYMENT, to: PSK, ...f, version: i + 1 }, new TextEncoder().encode(text)) })),
  );
  const hub = {
    target,
    view,
    computer,
    ask: { do: "open", mix: MIX, sealKey, wrapped } as OwnerKeyAsk,
    keys: (await unwrapKey(sealKey, wrapped, bytesOf(1)))!,
    sealKey,
    listed: target.sealKey,
    take: (c: { root: string }) => void (copies = copies.filter((f) => f.root !== c.root)),
    spoil: (root: string) => void (copies = copies.map((f) => (f.root === root ? { ...f, version: 99 } : f))),
  };
  answers["/v1/values"] = () => json(200, hub.view);
  answers["/v1/values/owner/copies"] = () => {
    const { method, body } = sent.at(-1)!;
    if (method === "GET") return json(200, { sealKey: hub.listed, files: copies.slice(0, 8) });
    const got = body.copies as Array<{ root: string; version: number }>;
    got.forEach(hub.take);
    return json(200, { copies: got.map((c) => ({ to: "dev_1", status: "stored", version: c.version })) });
  };
  return hub;
}
const posted = () => sent.filter((s) => s.method === "POST" && s.path === "/v1/values/owner/copies");

describe("bringing the owner's copies (values.md §11.4)", () => {
  it("seals each for the computer alone, in as many requests as it takes", async () => {
    const hub = await withCopies();
    expect(await bring("dev_1", { sealKey: hub.sealKey, keys: hub.keys })).toEqual({ brought: 11, closed: 0 });
    expect(posted().map((p) => (p.body.copies as unknown[]).length)).toEqual([8, 3]);
    expect(posted()[0]!.body).toMatchObject({ deviceId: "dev_1", passkeyId: PSK, sealKey: hub.target.sealKey });
    for (const c of posted().flatMap((p) => p.body.copies as Array<{ spaceId: string; root: string; name: string; from: number; version: number; replaces: number; sealed: string }>)) {
      const i = FILES.findIndex((f) => f.root === c.root);
      expect([c.from, c.version, c.replaces]).toEqual([i + 1, 4, 3]);
      const text = await open(hub.target.keys, { kind: "env", deploymentId: DEPLOYMENT, to: "dev_1", spaceId: c.spaceId, root: c.root, name: c.name, version: 4 }, c.sealed);
      expect(new TextDecoder().decode(text)).toBe(FILES[i]!.text);
    }
    expect(JSON.stringify(sent)).not.toContain("sample-value");
  });

  it("goes on after a copy that does not open, and ends", async () => {
    const hub = await withCopies();
    hub.spoil("p0");
    expect(await bring("dev_1", { sealKey: hub.sealKey, keys: hub.keys })).toEqual({ brought: 10, closed: 1 });
  });

  it("seals nothing for a key that the yes does not name", async () => {
    const hub = await withCopies();
    hub.listed = hub.sealKey;
    await expect(bring("dev_1", { sealKey: hub.sealKey, keys: hub.keys })).rejects.toThrow("new key");
    hub.view.computers = [{ ...hub.computer, yes: undefined }];
    await expect(bring("dev_1", { sealKey: hub.sealKey, keys: hub.keys })).rejects.toThrow("could not be brought");
    expect(posted()).toEqual([]);
  });

  it("reads the key only from a yes for every project on this computer", async () => {
    const { computer } = await withCopies();
    const says = { lunafold: "values-yes", v: 1, deploymentId: DEPLOYMENT, passkeyId: PSK, project: null, deviceId: "dev_1", keys: [{ deviceId: "dev_1", sealKey: NEW_KEY }], at, nonce: "bg" } as const;
    const named = (over: object) => {
      const statement = valuesYesText({ ...says, keys: [...says.keys], ...over });
      expect(parseValuesYes(statement)).not.toBeNull();
      return keyNamedBy({ ...computer, yes: { ...computer.yes!, statement } });
    };
    expect(await named({})).toBe(NEW_KEY);
    expect(await named({ project: { spaceId: "spc_1", root: "a" } })).toBeNull();
    expect(await named({ deviceId: null })).toBeNull();
    expect(await named({ deviceId: "dev_2" })).toBeNull();
    expect(await named({ keys: [] })).toBeNull();
  });

  it("reads it from a join only for the computer whose number the owner typed", async () => {
    const { computer } = await withCopies();
    expect(await keyNamedBy(computer)).toBe(computer.sealKey);
    expect(await keyNamedBy({ ...computer, deviceId: "dev_2" })).toBeNull();
    expect(await keyNamedBy({ ...computer, yes: { ...computer.yes!, claim: undefined } })).toBeNull();
    expect(await keyNamedBy({ ...computer, yes: { ...computer.yes!, claim: "claim_2" } })).toBeNull();
    const statement = await joinOf({ deploymentId: DEPLOYMENT, passkeyId: PSK, at, nonce: "bg" }, "739");
    expect(await keyNamedBy({ ...computer, yes: { ...computer.yes!, statement } })).toBeNull();
  });

  it("lets a computer that is on go first, and waits where values wait", async () => {
    const { computer: c } = await withCopies();
    const coming = { ...c, waits: [{ why: "coming" as const, by: "dev_2", projects: 11 }] };
    expect([canOpen(c, false), canOpen(coming, false), canOpen(coming, true)]).toEqual([true, false, true]);
    expect(canOpen({ ...c, openable: undefined }, true)).toBe(false);
    expect(canOpen({ ...c, apart: "managed" }, true)).toBe(false);
    expect(canOpen({ ...c, heldUntil: Date.now() + 60_000 }, true)).toBe(false);
  });
});

describe("after a join", () => {
  const joining = (state?: string) => app.set({ status: status({ joins: state ? [{ requestId: "jrq_1", state } as never] : [] }) });

  it("the touch that let the computer in brings its values once it is in", async () => {
    const hub = await withCopies();
    joining("asks");
    const going = bringAfterJoin("jrq_1", { sealKey: hub.sealKey, keys: hub.keys });
    joining("approved");
    await new Promise((r) => setTimeout(r, 20));
    expect(sent).toEqual([]);
    joining("joined");
    await going;
    expect(posted()).toHaveLength(2);
  });

  it("waits for the computer's first hello, before which the hub lists nothing of it", async () => {
    const hub = await withCopies();
    hub.view.computers = [];
    joining("joined");
    const going = bringAfterJoin("jrq_1", { sealKey: hub.sealKey, keys: hub.keys });
    await new Promise((r) => setTimeout(r, D.webStartReadEveryMs / 2));
    expect(posted()).toEqual([]);
    hub.view.computers = [hub.computer];
    await going;
    expect(posted()).toHaveLength(2);
  });

  it("the hub that asked for it all opens it with the join's own prompt", async () => {
    const hub = await withCopies();
    about = () => hub.ask;
    joining("approved");
    await passkeys.createJoinYes("jrq_1").run("482");
    joining();
    await vi.waitFor(() => expect(posted()).toHaveLength(2), 5000);
    expect(passkey.asked).toHaveLength(1);
    nothingLeft();
  });

  it.each([
    ["a wrong number", () => joining("asks")],
    ["a sign-out", () => app.set({ auth: "signed_out", status: null })],
  ])("%s ends it", async (_what, then) => {
    const hub = await withCopies();
    joining("approved");
    const going = bringAfterJoin("jrq_1", { sealKey: hub.sealKey, keys: hub.keys });
    then();
    await going;
    expect(sent).toEqual([]);
  });

  it("brings nothing to a computer that came in otherwise, that waits, or that somebody else manages", async () => {
    for (const over of [{ yes: undefined }, { heldUntil: Date.now() + 60_000 }, { apart: "shared" as const }, { openable: undefined }]) {
      const hub = await withCopies(over);
      joining("joined");
      await bringAfterJoin("jrq_1", { sealKey: hub.sealKey, keys: hub.keys });
      expect(posted()).toEqual([]);
    }
  });

  it("a passkey that gives something else here opens nothing, and the computer is let in all the same", async () => {
    const hub = await withCopies();
    about = () => hub.ask;
    passkey.prf = () => bytesOf(2);
    expect(await passkeys.createJoinYes("jrq_1").run("482")).toMatchObject({ state: "approved" });
    joining();
    await new Promise((r) => setTimeout(r, 50));
    expect(posted()).toEqual([]);
    expect(await passkeys.createKeyOpening().run()).toEqual({ stepUpAt: 5, opened: null });
    nothingLeft();
  });
});
