// The start key in the router (power.md §8): who may add, see and remove one, how it is kept, its calls to AWS and
// Azure byte for byte, its checks over time, and starting and stopping a server with it. The providers are the strict
// stand-ins of helpers/cloud.ts, first in the place of fetch, at the end behind the platform's own.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import azureWithoutEnd from "../../contracts/examples/power/invalid-StartKeyRequest.azure-without-end.json";
import hetzner from "../../contracts/examples/power/invalid-StartKeyRequest.hetzner.json";
import regionIsAHost from "../../contracts/examples/power/invalid-StartKeyRequest.region-is-a-host.json";
import temporaryCredentials from "../../contracts/examples/power/invalid-StartKeyRequest.temporary-credentials.json";
import awsKey from "../../contracts/examples/power/StartKeyRequest.aws.json";
import azureKey from "../../contracts/examples/power/StartKeyRequest.azure.json";
import schema from "../../contracts/schema/power.json";
import { DEFAULTS, type PowerAction, type PowerPlan, type PowerResult } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setCloudFetch } from "../src/control/startkey/cloud.ts";
import { seal, unseal } from "../src/control/startkey/seal.ts";
import { KEY_PATTERNS } from "../src/control/startkey/startkeys.ts";
import type { Env } from "../src/env.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, fails, ok, stepUp, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { FakeCloud, NO_SERVER, RIGHTS, role, sigV4, type Answer } from "./helpers/cloud.ts";

const MIN = 60_000;
const DAY = DEFAULTS.startKeyCheckMs;
const RETRY = DEFAULTS.startKeyRetryMs;
const SETTLE = DEFAULTS.startKeySettleMs;
const VM = "/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/Build_Farm(eu)/providers/Microsoft.Compute/virtualMachines/build-box";
/** Far ahead, so that no alarm of the fake clock is due in real time, and fixed, so that a signature is a constant. */
const clock = { t: Date.UTC(2099, 11, 31, 12) };
let dep: Deployment;
let web: Web;
let machineId: string;
let cloud: FakeCloud;
let original: Env;

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), (i: Control) => fn((i as unknown as { app: App }).app)) as Promise<T>;
const setSecret = (secret: string | undefined) => withApp((app) => void ((app as unknown as { env: Env }).env = { ...original, LUNAFOLD_START_KEY_SECRET: secret } as Env));

const path = (id = machineId) => `/v1/devices/${id}/start-key`;
const laptop = (): Who => ({ token: dep.laptop.token });
const admin = async (): Promise<Who> => ({ token: (await withApp((app) => app.auth.issueAdminToken(dep.laptop.device.deviceId, clock.t))).token });
const put = async (key: object): Promise<Response> => call("PUT", path(), await admin(), key);
const view = (): Promise<Json> => ok(call("GET", path(), laptop()));
const warnings = async (code: string): Promise<Json[]> => ((await ok(call("GET", "/v1/status", laptop()))).warnings as Json[]).filter((w) => w.code === code);
const events = async (): Promise<string[]> => (await warnings("security_event")).filter((w) => w.details.deviceId === machineId).map((w) => w.details.event);
const record = (id = machineId): Promise<Json> => withApp((app) => app.db.getMeta<Json>(`start_key:${id}`));
/** An order for the server the key was made for, as its machine reports it, unless `plan` says otherwise. */
const run = (action: PowerAction, plan: Partial<PowerPlan> = {}, eraseOK?: boolean): Promise<PowerResult> =>
  withApp((app) => {
    const { provider, id, region, account } = app.db.getMeta<Json>(`start_key:${plan.machineId ?? machineId}`)?.target ?? awsKey;
    return app.startKeys.run({ machineId, provider, id, region, account, localDisks: "no", ...plan }, action, clock.t, eraseOK);
  });
/** Every value of every table, as one text. */
const database = (): Promise<string> =>
  withApp((app) =>
    app.db
      .all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_cf\\_%' ESCAPE '\\'")
      .map(({ name }) => JSON.stringify(app.db.all(`SELECT * FROM "${name}"`)))
      .join("\n"),
  );

const soon = <T>(check: () => T | Promise<T>): Promise<T> => vi.waitFor(check, { interval: 2, timeout: 20_000 });
/** No check is running. */
const idle = () => soon(async () => expect(await withApp((app) => (app.startKeys as unknown as { notBefore: number }).notBefore)).toBeLessThan(Infinity));
/** Time passes and the alarm rings. It does not wait for the checks it starts; this does, unless calls are held. */
async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(stub());
  if (cloud.gate === null) await idle();
}
/** Holds every call that arrives while `cloud.gate` is set until the returned function runs. */
function hold(): () => void {
  let open = () => undefined as void;
  cloud.gate = new Promise<void>((r) => (open = r));
  return () => {
    cloud.gate = null;
    open();
  };
}
const arrived = (n: number) => soon(() => expect(cloud.calls).toHaveLength(n));

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  machineId = dep.machine.device.deviceId;
  original = await withApp((app) => app.env);
});
beforeEach(() => {
  cloud = Object.assign(new FakeCloud(() => clock.t), { machineId, tags: { lunafold: machineId, team: "build" } });
  setCloudFetch(cloud.fetch);
});
afterEach(async () => {
  vi.restoreAllMocks();
  await withApp((app) => app.startKeys.remove(machineId, clock.t));
});
afterAll(async () => {
  setCloudFetch(null);
  setClock(null);
  await withApp((app) => void ((app as unknown as { env: Env }).env = original));
});

const DRY = "&DryRun=true";
/** A request to EC2 at the first moment of the test clock. The signatures come from another program, in Python. */
const ec2 = (signature: string, action: string, dry = "", id = awsKey.id) =>
  [
    "POST https://ec2.us-east-1.amazonaws.com/",
    `authorization: AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20991231/us-east-1/ec2/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=${signature}`,
    "content-type: application/x-www-form-urlencoded; charset=utf-8",
    "x-amz-date: 20991231T120000Z",
    "",
    `Action=${action}&Version=2016-11-15&InstanceId.1=${id}${dry}`,
  ].join("\n");
const TOKEN = "eyJ0eXAiOiJKV1QifQ.fake-0.c2ln_-";
const LOGIN = [
  "POST https://login.microsoftonline.com/66666666-7777-4888-9999-000000000000/oauth2/v2.0/token",
  "content-type: application/x-www-form-urlencoded",
  "",
  "client_id=aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee&scope=https%3A%2F%2Fmanagement.azure.com%2F.default&client_secret=example-client-secret-of-an-app&grant_type=client_credentials",
].join("\n");
const arm = (method: string, rest: string, scope = VM) => `${method} https://management.azure.com${scope}${rest}\nauthorization: Bearer ${TOKEN}\n\n`;
const READ_VM = [arm("GET", "/instanceView?api-version=2026-04-01"), arm("GET", "/providers/Microsoft.Resources/tags/default?api-version=2021-04-01")];
const READ_RIGHTS = [VM, VM.replace(/\/providers\/.*/, "")].map((scope) => arm("GET", "/providers/Microsoft.Authorization/permissions?api-version=2022-04-01", scope));

describe("the calls, byte for byte (power.md §8.3)", () => {
  // First in this file: the clock still stands at the time the signatures were made for.
  it("AWS: a check is six signed dry runs, a start and a stop are one call each", async () => {
    expect(await ok(put(awsKey))).toEqual({ state: "ready", provider: "aws", id: awsKey.id, addedAt: clock.t, checkedAt: clock.t });
    expect([...cloud.calls].sort()).toEqual(
      [
        ec2("a2f3026c7f6c9b8dc443f8f655a368cec795cb5cdcf0b0fc825a86e71d86f46d", "StartInstances", DRY),
        ec2("5e64407c078a76ad5e4552a7ad022a8e63b4ff9adc797a6add4f06fc4ed948a4", "StopInstances", DRY),
        ec2("2c10ef59e64aa902831ccc9372c2a7b9d50aa35e9f4d330d179b50bb83dc67ce", "TerminateInstances", DRY),
        ec2("eb22f84de7b11bf017d7813bc2e8e4a19caddaca3a2f463b29a2541e7d1fd489", "DescribeInstances", DRY),
        ec2("41d89f039aed84756f7d766586803fc91faecead633927ac80891761722b76bc", "StartInstances", DRY, NO_SERVER),
        ec2("05e8a486d85a240587bf1bb3de90c9f7ee4b77e5d392367b0fd9d8bf2343c538", "TerminateInstances", DRY, NO_SERVER),
      ].sort(),
    );
    cloud.calls = [];
    await run("start");
    await run("stop");
    expect(cloud.calls).toEqual([
      ec2("420de5a51ea28d6fb2ae9350f6be1448349f63adc47432dc98dcfb96ac52e4a6", "StartInstances"),
      ec2("fce446d1303bdbbfee048aef2c81e9d9ca12afe166e434b087ef536365a19006", "StopInstances"),
    ]);
  });

  it("the stand-in signs as AWS does: its published example gives the published signature", () => {
    const headers = { "content-type": "application/x-www-form-urlencoded", host: "example.amazonaws.com", "x-amz-date": "20150830T123600Z" };
    expect(sigV4("AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "service", headers, "Param1=value1")).toBe(
      "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=ff11897932ad3f4e8b18135d722051e5ac45fc38421b1da7b9d196a0fe09473a",
    );
  });

  it("Azure: a check is a sign-in, the VM and the key's rights there and in its group; a start and a stop read the VM first", async () => {
    expect(await ok(put(azureKey))).toEqual({ state: "ready", provider: "azure", id: VM, addedAt: clock.t, checkedAt: clock.t, endsAt: azureKey.endsAt });
    expect(cloud.calls[0]).toBe(LOGIN);
    expect(cloud.calls.slice(1).sort()).toEqual([...READ_RIGHTS, ...READ_VM].sort());
    for (const [state, action, last] of [
      ["deallocated", "start", "/start?api-version=2026-04-01"],
      ["running", "stop", "/deallocate?api-version=2026-04-01"],
    ] as const) {
      cloud.azure.state = state;
      cloud.calls = [];
      await run(action);
      const token = /Bearer (\S+)/.exec(cloud.calls[1]!)![1]!;
      expect(token).not.toBe(TOKEN);
      expect([cloud.calls[0], ...cloud.calls.slice(1, 3).sort(), ...cloud.calls.slice(3)]).toEqual([LOGIN, ...READ_VM, arm("POST", last)].map((c) => c.replace(TOKEN, token)));
    }
  });

  it("Azure: every character a secret may have arrives as it is, and a name outside ASCII is encoded", async () => {
    cloud.azure.key.secret = Array.from({ length: 94 }, (_, i) => String.fromCharCode(33 + i)).join("");
    cloud.azure.key.id = VM.replace("Build_Farm(eu)", "Größe-東京");
    expect((await ok(put(cloud.azure.key))).state).toBe("ready");
    expect(cloud.calls[1]).toContain("/resourceGroups/Gr%C3%B6%C3%9Fe-%E6%9D%B1%E4%BA%AC/providers/");
  });
});

describe("the routes (power.md §8.5, auth.md §12)", () => {
  it("lets only an admin token add a key, the owner and a laptop see its state, the owner remove it", async () => {
    await stepUp(web);
    const ap = await ok(call("POST", "/v1/app-passwords", { cookie: web.cookie }, { name: "Files", spaces: null }), 201);
    const callers: [string, Who, put: number, get: number, del: number][] = [
      ["nobody", {}, 401, 401, 401],
      ["machine", { token: dep.machine.token }, 403, 403, 403],
      ["app password", { basic: `lunafold:${ap.password}` }, 401, 401, 401],
      ["laptop", laptop(), 403, 200, 403],
      ["page, with a fresh step-up", { cookie: web.cookie }, 403, 200, 204],
      ["admin", await admin(), 200, 200, 204],
    ];
    for (const [name, who, ...want] of callers) {
      const got = [await call("PUT", path(), who, awsKey), await call("GET", path(), who), await call("DELETE", path(), who)].map((r) => r.status);
      expect([name, ...got]).toEqual([name, ...want]);
    }
  });

  it("takes a passkey to remove one on the page, and to add one: a laptop gets its admin token only from a fresh step-up", async () => {
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    await ok(put(awsKey));
    await fails(call("DELETE", path(), { cookie: web.cookie }), 403, "step_up_required");
    expect((await view()).state).toBe("ready");
    const asked = await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "lunafold add" }), 201);
    const approve = () => call("POST", `/v1/admin-token-requests/${asked.requestId}/approve`, { cookie: web.cookie }, { userCode: asked.userCode });
    await fails(approve(), 403, "step_up_required");
    await stepUp(web);
    await ok(approve());
    const { token } = await ok(call("GET", `/v1/admin-token-requests/${asked.requestId}`, laptop()));
    expect((await ok(call("PUT", path(), { token }, awsKey))).state).toBe("ready");
    expect(await events()).toContain("start_key_added");
  });

  it("answers 404 for a device that is no machine, `none` without a key, and 204 to a second removal", async () => {
    for (const id of [dep.laptop.device.deviceId, "dev_01m3f0e8y8fyaaajtar921sh8d"]) {
      for (const [method, body] of [["PUT", awsKey], ["GET"], ["DELETE"]] as const) await fails(call(method, path(id), await admin(), body), 404, "not_found");
    }
    expect(cloud.calls).toEqual([]);
    expect(await view()).toEqual({ state: "none" });
    await ok(put(awsKey));
    await ok(call("DELETE", path(), await admin()), 204);
    const removed = (await events()).filter((e) => e === "start_key_removed").length;
    clock.t += 1;
    await ok(call("DELETE", path(), await admin()), 204);
    expect((await events()).filter((e) => e === "start_key_removed")).toHaveLength(removed);
    expect(await view()).toEqual({ state: "none" });
  });

  it("refuses every field that breaks its pattern before any call, and never repeats a value", async () => {
    const aws = (change: object) => ({ ...awsKey, ...change });
    const azure = (change: object) => ({ ...azureKey, ...change });
    const cases: [string, object][] = [
      ["endsAt", azureWithoutEnd],
      ["provider", hetzner],
      ["region", regionIsAHost],
      ["keyId", temporaryCredentials],
      ["provider", {}],
      ["id", aws({ id: "i-0123456789abcdef0&InstanceId.2=i-0fedcba9876543210" })],
      ["region", aws({ region: "x.example/" })],
      ["region", aws({ region: "us-gov-west-1" })],
      ["region", aws({ region: "us-east-1\n" })],
      ["account", aws({ account: "1111" })],
      ["secret", aws({ secret: `${awsKey.secret}x` })],
      ["id", azure({ id: `${VM}/start` })],
      ["id", azure({ id: VM.replace("Build_Farm(eu)", "..") })],
      ["id", azure({ id: `${VM}?x=` })],
      ["tenant", azure({ tenant: "common" })],
      ["keyId", azure({ keyId: "app" })],
      ["secret", azure({ secret: "a secret with spaces" })],
      ["endsAt", azure({ endsAt: "tomorrow" })],
    ];
    for (const [field, body] of cases) {
      const e = await fails(put(body), 422, "invalid_request");
      expect([body, e.details.field]).toEqual([body, field]);
      const secret = (body as Json).secret;
      if (secret !== undefined) expect(JSON.stringify(e)).not.toContain(secret);
    }
    expect(cloud.calls).toEqual([]);
    expect(await view()).toEqual({ state: "none" });
  });

  it("uses the patterns of the contract", () => {
    const { AwsInstanceId, AwsStartKeyRegion, AwsAccount, AzureVmId, Guid, StartKeyRequest } = schema.$defs;
    const [aws, azure] = StartKeyRequest.oneOf as Json[];
    const want = {
      AwsInstanceId: AwsInstanceId.pattern,
      AwsStartKeyRegion: AwsStartKeyRegion.pattern,
      AwsAccount: AwsAccount.pattern,
      AzureVmId: AzureVmId.pattern,
      Guid: Guid.pattern,
      awsKeyId: aws.properties.keyId.pattern,
      awsSecret: aws.properties.secret.pattern,
      azureSecret: azure.properties.secret.pattern,
    };
    expect(Object.fromEntries(Object.entries(KEY_PATTERNS).map(([name, p]) => [name, p.source.replaceAll("\\/", "/")]))).toEqual(want);
  });
});

describe("how a key is kept (power.md §8.2)", () => {
  it("takes none while the Worker has no usable secret: 409, nothing stored, no request leaves", async () => {
    try {
      for (const secret of [undefined, "", "too-short"]) {
        await setSecret(secret);
        await fails(put(awsKey), 409, "start_key_unavailable");
      }
      expect(cloud.calls).toEqual([]);
      expect(await record()).toBeNull();
      expect(await view()).toEqual({ state: "none" });
      await ok(call("DELETE", path(), await admin()), 204);
    } finally {
      await setSecret(original.LUNAFOLD_START_KEY_SECRET);
    }
  });

  it("shows the secret nowhere: not in an answer, a log line, a warning or the database, also when a provider repeats it", async () => {
    const shown: string[] = [];
    for (const method of ["debug", "log", "info", "warn", "error"] as const) vi.spyOn(console, method).mockImplementation((...args: unknown[]) => void shown.push(args.map(String).join(" ")));
    const show = async (res: Response | Promise<Response>) => void shown.push(await (await res).text());
    let kept = "";
    const echo = (k: { keyId: string; secret: string }) => `${k.keyId} with ${k.secret} may not`;
    for (const [key, body] of [
      [awsKey, `<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>${echo(awsKey)}</Message></Error></Errors></Response>`],
      [azureKey, JSON.stringify({ error: "invalid_client", error_description: `AADSTS7000215: ${echo(azureKey)}` })],
    ] as const) {
      await show(put(key));
      expect((await record()).state).toBe("ready");
      cloud.outage = { status: 403, body };
      await advance(DAY);
      await advance(RETRY);
      const message = expect.stringMatching(/\[redacted\] with \[redacted\] may not$/);
      expect(await view()).toMatchObject({ state: "failed", error: { message } });
      const result = await run("start");
      expect(result).toMatchObject({ message });
      cloud.outage = null;
      kept += await database();
      shown.push(JSON.stringify(result));
      for (const p of [path(), "/v1/status", "/v1/devices"]) await show(call("GET", p, laptop()));
      await show(call("DELETE", path(), await admin()));
    }
    expect(shown.join("\n")).toContain("start_key_failed");
    expect(kept).toContain(awsKey.keyId);
    for (const { keyId, secret } of [awsKey, azureKey]) {
      expect(shown.join("\n") + kept).not.toContain(secret);
      // What anyone sees does not even name the key.
      expect(shown.join("\n")).not.toContain(keyId);
    }
    expect(shown.join("\n") + kept).not.toContain(TOKEN.split(".")[0]);
  });

  it("seals with AES-256-GCM under a key derived from the Worker secret, a new nonce each time", async () => {
    await ok(put(awsKey));
    const first = await record();
    await ok(put(awsKey));
    const { sealed, target } = await record();
    expect(target).toEqual({ provider: "aws", id: awsKey.id, region: "us-east-1", account: "111122223333", keyId: awsKey.keyId });
    expect(sealed.split(".")[1]).not.toBe(first.sealed.split(".")[1]);
    // The same steps by hand, as the contract writes them.
    const bytes = (s: string) => Uint8Array.from(atob(s.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));
    const [version, iv, data] = sealed.split(".") as [string, string, string];
    expect([version, bytes(iv).byteLength, bytes(data).byteLength]).toEqual(["v1", 12, awsKey.secret.length + 16]);
    const hkdf = { name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: new TextEncoder().encode("lunafold start key v1") };
    const raw = await crypto.subtle.importKey("raw", bytes(original.LUNAFOLD_START_KEY_SECRET!), "HKDF", false, ["deriveBits"]);
    const key = await crypto.subtle.importKey("raw", await crypto.subtle.deriveBits(hkdf, raw, 256), "AES-GCM", false, ["decrypt"]);
    const bound = `{"account":"111122223333","deviceId":"${machineId}","id":"i-0123456789abcdef0","keyId":"AKIAIOSFODNN7EXAMPLE","provider":"aws","region":"us-east-1"}`;
    const plain = await crypto.subtle.decrypt({ name: "AES-GCM", iv: bytes(iv), additionalData: new TextEncoder().encode(bound) }, key, bytes(data));
    expect(new TextDecoder().decode(plain)).toBe(awsKey.secret);
  });

  it("opens sealed bytes for nothing but the machine, the server and the key they were sealed for", async () => {
    const secret = original.LUNAFOLD_START_KEY_SECRET!;
    for (const { secret: hidden, ...target } of [awsKey, azureKey]) {
      const bound: Record<string, unknown> = { ...target, deviceId: machineId };
      const sealed = await seal(secret, hidden, bound);
      expect(await unseal(secret, sealed, bound)).toBe(hidden);
      for (const field of Object.keys(bound)) expect([field, await unseal(secret, sealed, { ...bound, [field]: "another" })]).toEqual([field, null]);
      expect(await unseal("A".repeat(43), sealed, bound)).toBeNull();
      const cut = sealed.slice(0, -2);
      for (const broken of ["", "v1", "v2" + sealed.slice(2), cut, sealed.replace(/.$/, (c) => (c === "A" ? "Q" : "A")), "v1.!.!"]) expect(await unseal(secret, broken, bound)).toBeNull();
    }
  });

  it("asks no provider with bytes that were moved to another machine or server, or after the Worker secret changed", async () => {
    await ok(put(awsKey));
    const stored = await record();
    const lost = { class: "not_signed_in", state: "unknown", message: "The router can no longer open this key. Add it again." };
    cloud.calls = [];
    const other = "dev_01m3f0e8y8fyaaajtar921sh8d";
    await withApp((app) => app.db.setMeta(`start_key:${other}`, stored));
    expect(await run("start", { machineId: other })).toMatchObject(lost);
    await withApp((app) => app.db.deleteMeta(`start_key:${other}`));
    await withApp((app) => app.db.setMeta(`start_key:${machineId}`, { ...stored, target: { ...stored.target, id: "i-0fedcba9876543210" } }));
    expect(await run("start")).toMatchObject(lost);
    await withApp((app) => app.db.setMeta(`start_key:${machineId}`, stored));
    try {
      await setSecret("another-secret-".padEnd(43, "0"));
      expect(await run("stop")).toMatchObject(lost);
      await advance(DAY);
      await advance(RETRY);
      expect(await view()).toMatchObject({ state: "failed", error: { class: "not_signed_in" } });
    } finally {
      await setSecret(original.LUNAFOLD_START_KEY_SECRET);
    }
    expect(cloud.calls).toEqual([]);
    // The secret is back: so is the key.
    await advance(DAY);
    expect((await view()).state).toBe("ready");
  });

  it("keeps no trace of a key that was replaced or removed while a call was on its way", async () => {
    await ok(put(awsKey));
    const old = (await record()).sealed as string;
    // Replaced: the old key is dead at AWS by the time its check is answered.
    cloud.calls = [];
    let release = hold();
    await advance(DAY);
    await arrived(6);
    cloud.gate = null;
    cloud.aws.key.secret = "anotherSecretAccessKeyOfFortyCharacters/";
    expect((await ok(put(cloud.aws.key))).state).toBe("ready");
    const fresh = await record();
    release();
    await idle();
    expect(await record()).toEqual(fresh);
    expect(await database()).not.toContain(old);
    // Removed, during a check and during a start: the start still gets its answer.
    cloud.calls = [];
    release = hold();
    await advance(DAY);
    const started = run("start");
    await arrived(7);
    await ok(call("DELETE", path(), await admin()), 204);
    release();
    expect((await started).class).toBe("ok");
    await idle();
    expect(await record()).toBeNull();
    expect(await database()).not.toContain(fresh.sealed);
    expect(await warnings("start_key_failed")).toEqual([]);
    expect((await run("start")).class).toBe("no_way");
  });
});

describe("what a key may do (power.md §8.4)", () => {
  const tooMany = (right: string) => ({ class: "too_many_rights", message: `This key may do more than start and stop its server: ${right}.` });

  const two = ["StartInstances", "StopInstances"];

  it("AWS: refuses a key that may terminate or list servers, or start another one, and stores nothing", async () => {
    const end = [...two, "TerminateInstances"];
    const cases: [change: Partial<FakeCloud["aws"]>, right: string][] = [
      [{ may: end }, "ec2:TerminateInstances"],
      // AWS lets the caller terminate the server; only the server stands against it, today.
      [{ may: end, terminationProtection: true }, "ec2:TerminateInstances"],
      [{ may: end, cannotEnd: ["IncorrectInstanceState", "The instance is not in a state from which it can be terminated."] }, "ec2:TerminateInstances"],
      [{ may: end, cannotEnd: ["UnsupportedOperation", "The instance may not be terminated now."] }, "ec2:TerminateInstances"],
      [{ may: [...two, "DescribeInstances"] }, "ec2:DescribeInstances"],
      [{ everywhere: two }, "ec2:StartInstances on other servers"],
    ];
    for (const [change, right] of cases) {
      cloud.aws = { ...new FakeCloud(null).aws, ...change };
      expect((await fails(put(awsKey), 422, "start_key_refused")).details).toEqual(tooMany(right));
      expect(await record()).toBeNull();
    }
    // AWS may also answer a dry run before it looks for the server.
    cloud.aws = new FakeCloud(null).aws;
    cloud.outage = { status: 412, body: "<Response><Errors><Error><Code>DryRunOperation</Code><Message>.</Message></Error></Errors></Response>" };
    cloud.outageOf = `Action=StartInstances&Version=2016-11-15&InstanceId.1=${NO_SERVER}`;
    expect((await fails(put(awsKey), 422, "start_key_refused")).details).toEqual(tooMany("ec2:StartInstances on other servers"));
    // All six calls went out each time, as dry runs.
    expect(cloud.calls).toHaveLength(42);
    expect(cloud.calls.every((c) => c.endsWith(DRY))).toBe(true);
  });

  it("AWS: takes the right key whichever AWS looks at first, the right or the id", async () => {
    for (const idFirst of [false, true]) {
      cloud.aws.idFirst = idFirst;
      expect((await ok(put(awsKey))).state).toBe("ready");
    }
  });

  it("Azure: refuses a right beyond the five wherever the list has it, and any right in the whole resource group", async () => {
    const own = role(Object.values(RIGHTS));
    const login = role([], { dataActions: ["Microsoft.Compute/virtualMachines/login/action"] });
    const cases: [roles: unknown[][], groupRoles: unknown[] | null, right: string][] = [
      [[[role([...Object.values(RIGHTS), "Microsoft.Compute/virtualMachines/read"])]], null, "Microsoft.Compute/virtualMachines/read"],
      [[[own, role(["*"], { notActions: ["Microsoft.Authorization/*/Write"] })]], null, "*"],
      [[[own, login]], null, "Microsoft.Compute/virtualMachines/login/action"],
      [[[own], [], [role(["Microsoft.Compute/virtualMachines/*"])]], null, "Microsoft.Compute/virtualMachines/*"],
      [[[own]], [own], `${RIGHTS.view} in the whole resource group`],
      [[[own]], [login], "Microsoft.Compute/virtualMachines/login/action in the whole resource group"],
    ];
    for (const [roles, groupRoles, right] of cases) {
      Object.assign(cloud.azure, { roles, groupRoles });
      expect((await fails(put(azureKey), 422, "start_key_refused")).details).toEqual(tooMany(right));
    }
    expect(await record()).toBeNull();
    // It may ask there and has no right there.
    cloud.azure.groupRoles = [];
    expect((await ok(put(azureKey))).state).toBe("ready");
  });

  it("keeps no key whose server is gone: at once for a new one, after a second look for one it has", async () => {
    const gone = [
      [awsKey, () => Object.assign(cloud.aws, { gone: true, idFirst: true }), `The instance ID '${awsKey.id}' does not exist`],
      [azureKey, () => Object.assign(cloud, { outage: { status: 404, body: '{"error":{"code":"ResourceNotFound","message":"No such VM."}}' }, outageOf: "/instanceView?" }), "No such VM."],
    ] as const;
    for (const [key, change, message] of gone) {
      const error = { class: "not_found", message };
      await ok(put(key));
      change();
      await advance(DAY);
      expect(await view()).toMatchObject({ state: "ready", error });
      expect(await record()).toHaveProperty("sealed");
      await advance(RETRY);
      expect(await view()).toMatchObject({ state: "failed", error });
      expect(await record()).not.toHaveProperty("sealed");
      await ok(call("DELETE", path(), await admin()), 204);
      expect((await fails(put(key), 422, "start_key_refused")).details).toEqual(error);
      expect(await record()).toBeNull();
    }
  });

  it("weighs the calls of a check: a right too many before a failure, and a failure before a call without an answer", async () => {
    const own = { lunafold: machineId };
    const cases: [object, tags: Record<string, string>, may: string[], roles: unknown[][], silent: string, cls: string][] = [
      [awsKey, {}, ["TerminateInstances"], [], "Action=StopInstances", "too_many_rights"],
      [awsKey, {}, two, [], "Action=StopInstances", "not_allowed"],
      [awsKey, own, two, [], "Action=StopInstances", "unreachable"],
      [awsKey, own, two, [], "Action=TerminateInstances", "unreachable"],
      [awsKey, own, two, [], NO_SERVER, "unreachable"],
      [azureKey, {}, [], [[role(["*"])]], "/instanceView?", "too_many_rights"],
      [azureKey, {}, [], [[role(Object.values(RIGHTS))]], "/permissions?", "not_tagged"],
      [azureKey, own, [], [[role(Object.values(RIGHTS))]], "/permissions?", "unreachable"],
      [azureKey, own, [], [[role(Object.values(RIGHTS))]], "/tags/default?", "unreachable"],
      [azureKey, own, [], [[role(Object.values(RIGHTS))]], "/resourceGroups/Build_Farm(eu)/providers/Microsoft.Authorization/", "unreachable"],
    ];
    cloud.outage = "none";
    for (const [key, tags, may, roles, silent, cls] of cases) {
      Object.assign(cloud, { tags, outageOf: silent });
      cloud.aws.may = may;
      cloud.azure.roles = roles;
      const res = await put(key);
      const { error, state } = (await res.json()) as Json;
      expect([silent, res.status, state, error.details?.class ?? error.class]).toEqual([silent, cls === "too_many_rights" ? 422 : 200, cls === "too_many_rights" ? undefined : "checking", cls]);
    }
  });

  it("forgets the secret at once when a later check finds more, and says so until there is a new key", async () => {
    for (const [key, widen] of [
      [awsKey, () => cloud.aws.may.push("TerminateInstances")],
      [azureKey, () => (cloud.azure.roles = [[role(["*"])]])],
    ] as const) {
      await ok(put(key));
      const { sealed } = await record();
      widen();
      await advance(DAY);
      const right = key === awsKey ? "ec2:TerminateInstances" : "*";
      const failed = await view();
      expect(failed).toMatchObject({ state: "failed", checkedAt: clock.t, error: tooMany(right) });
      expect(await record()).not.toHaveProperty("sealed");
      expect(await database()).not.toContain(sealed);
      // Nothing is left to ask with, and the owner still hears of it after more than a week.
      cloud.calls = [];
      for (let i = 0; i < 8; i++) await advance(DAY);
      expect(await view()).toEqual(failed);
      expect(await warnings("start_key_failed")).toMatchObject([{ details: { deviceId: machineId, class: "too_many_rights" } }]);
      expect(await run("start")).toMatchObject({ ...tooMany(right), state: "unknown" });
      expect(cloud.calls).toEqual([]);
      await ok(call("DELETE", path(), await admin()), 204);
      expect(await warnings("start_key_failed")).toEqual([]);
    }
  });

  it("is not ready without the tag, without one of its rights, or when the list of rights cannot be read to its end", async () => {
    type Flaw = [name: string, change: () => unknown, cls: string, message: string | RegExp];
    const { view, start, deallocate, tags, rights } = RIGHTS;
    const roles = (...list: unknown[]) => () => (cloud.azure.roles = [list]);
    const noRight = (right: string) => `This key has no right to ${right}.`;
    const aws: Flaw[] = [
      ["no tag", () => (cloud.tags = {}), "not_allowed", /^You are not authorized .* to perform: ec2:StartInstances on resource: (?!.*x7Kq)/],
      ["start only", () => (cloud.aws.may = ["StartInstances"]), "not_allowed", /to perform: ec2:StopInstances/],
      ["another secret", () => (cloud.aws.key.secret = "x".repeat(40)), "not_signed_in", "AWS was not able to validate the provided access credentials"],
      ["no dry run", () => Object.assign(cloud, { outage: { status: 200, body: "" }, outageOf: "Action=StartInstances" }), "failed", "AWS did not take a dry run as one."],
    ];
    const azure: Flaw[] = [
      ["no tag", () => (cloud.tags = {}), "not_tagged", `The server does not carry the tag lunafold with the value ${machineId}.`],
      ["another machine's tag", () => (cloud.tags = { lunafold: "dev_01m3f0e8y8fyaaajtar921sh8d" }), "not_tagged", /^The server does not carry the tag/],
      ["no stop", roles(role([view, start, tags, rights])), "not_allowed", noRight(deallocate)],
      ["no state", roles(role([start, deallocate, tags, rights])), "not_allowed", noRight(view)],
      ["no tags", roles(role([view, start, deallocate, rights])), "not_allowed", noRight(tags)],
      ["a role that takes the start away", roles(role([view, tags, rights]), role([start, deallocate], { notActions: [start] })), "not_allowed", noRight(start)],
      ["more than roles in the list", roles(role(Object.values(RIGHTS)), "more"), "failed", "Azure's list of rights could not be read."],
      ["a list that goes on elsewhere", () => (cloud.azure.nextLink = "https://management.azure.com.example/x"), "failed", "Azure's list of rights goes on at another address."],
      ["no token", () => (cloud.outage = { status: 200, body: '{"access_token":"two words"}' }), "failed", "Azure gave no token."],
      ["another secret", () => (cloud.azure.key.secret = "x".repeat(40)), "not_signed_in", /^AADSTS7000215: .* for a secret added to app '\[redacted\]'\.$/],
    ];
    for (const [key, flaws] of [[awsKey, aws], [azureKey, azure]] as const) {
      for (const [name, change, cls, message] of flaws) {
        cloud = Object.assign(new FakeCloud(() => clock.t), { machineId, tags: { lunafold: machineId } });
        setCloudFetch(cloud.fetch);
        change();
        const error = { class: cls, message: typeof message === "string" ? message : expect.stringMatching(message) };
        expect([name, await ok(put(key))]).toEqual([name, expect.objectContaining({ state: "checking", error })]);
      }
    }
  });

  it("Azure: reads all pages of the list, takes any case, and a list without an end ends", async () => {
    cloud.tags = { LunaFold: machineId };
    cloud.azure.roles = [[role([RIGHTS.view.toUpperCase(), RIGHTS.tags, RIGHTS.rights])], [], [role([RIGHTS.start, RIGHTS.deallocate])]];
    expect((await ok(put(azureKey))).state).toBe("ready");
    expect(cloud.calls).toHaveLength(7);
    cloud.azure.roles = [[role(Object.values(RIGHTS))]];
    cloud.azure.nextLink = `https://management.azure.com${VM}/providers/Microsoft.Authorization/permissions?api-version=2022-04-01`;
    const timeout = AbortSignal.timeout.bind(AbortSignal);
    vi.spyOn(AbortSignal, "timeout").mockImplementation(() => timeout(200));
    expect(await ok(put(azureKey))).toMatchObject({ state: "checking", error: { class: "unreachable", message: "Azure did not answer." } });
  });
});

describe("the checks over time (power.md §8.4)", () => {
  const stranger = { ...awsKey, keyId: "AKIAI44QH8DHBEXAMPLE" };
  const refused = { class: "not_signed_in", message: "AWS was not able to validate the provided access credentials" };
  const nextCheck = () => withApp((app) => app.startKeys.nextDeadline());

  it("a new key is tried every 15 s until it works, then once a day", async () => {
    const at = clock.t;
    cloud.aws.key.keyId = "AKIAI44QH8DHBEXAMPLE";
    expect(await ok(put(awsKey))).toEqual({ state: "checking", provider: "aws", id: awsKey.id, addedAt: at, checkedAt: at, error: refused });
    // The alarm is set for the next try, and again once that one has ended.
    const alarm = () => withApp((app) => app.ctx.storage.getAlarm());
    expect(await alarm()).toBe(at + RETRY);
    await advance(RETRY - 1);
    expect(cloud.calls).toHaveLength(6);
    await advance(1);
    await soon(async () => expect(await alarm()).toBe(clock.t + RETRY));
    expect(cloud.calls).toHaveLength(12);
    expect(await view()).toMatchObject({ state: "checking", addedAt: at, checkedAt: at + RETRY });
    cloud.aws.key.keyId = awsKey.keyId;
    await advance(RETRY);
    expect(await view()).toEqual({ state: "ready", provider: "aws", id: awsKey.id, addedAt: at, checkedAt: clock.t });
    expect(await nextCheck()).toBe(clock.t + DAY);
    await advance(DAY - 1);
    expect(cloud.calls).toHaveLength(18);
    await advance(1);
    expect(cloud.calls).toHaveLength(24);
    expect((await view()).checkedAt).toBe(clock.t);
  });

  it("a new key that never works fails after its time and a second try, warns, and comes back when it works", async () => {
    const at = clock.t;
    await ok(put(stranger));
    await advance(RETRY);
    await advance(SETTLE - RETRY - 1);
    expect((await view()).state).toBe("checking");
    // The first failure after its time does not count alone.
    await advance(RETRY);
    expect(await view()).toMatchObject({ state: "checking", checkedAt: clock.t, error: refused });
    expect(await warnings("start_key_failed")).toEqual([]);
    await advance(RETRY);
    expect(await view()).toMatchObject({ state: "failed", checkedAt: clock.t, error: refused });
    expect(await warnings("start_key_failed")).toEqual([
      {
        code: "start_key_failed",
        // Without the provider's words: the server itself reads warnings too.
        message: "The key that starts cloud with every computer off does not work.",
        details: { deviceId: machineId, class: "not_signed_in" },
        deviceId: null,
      },
    ]);
    // It is still tried every day, and the warning stays for as long as it fails.
    cloud.calls = [];
    for (let i = 0; i < 8; i++) await advance(DAY);
    expect(cloud.calls).toHaveLength(48);
    expect(await warnings("start_key_failed")).toHaveLength(1);
    cloud.aws.key.keyId = stranger.keyId;
    await advance(DAY);
    expect(await view()).toEqual({ state: "ready", provider: "aws", id: awsKey.id, addedAt: at, checkedAt: clock.t });
    expect(await warnings("start_key_failed")).toEqual([]);
  });

  it("a ready key fails only when the check 15 s later fails too", async () => {
    await ok(put(azureKey));
    cloud.azure.secretEnded = true;
    await advance(DAY);
    const error = { class: "not_signed_in", message: "AADSTS7000222: The provided client secret keys for app '[redacted]' are expired. Visit the Azure portal to create new keys for your app." };
    expect(await view()).toMatchObject({ state: "ready", error });
    expect(await nextCheck()).toBe(clock.t + RETRY);
    cloud.azure.secretEnded = false;
    await advance(RETRY);
    expect(await view()).toMatchObject({ state: "ready", checkedAt: clock.t });
    expect(await view()).not.toHaveProperty("error");
    cloud.azure.secretEnded = true;
    await advance(DAY);
    await advance(RETRY);
    expect(await view()).toMatchObject({ state: "failed", error });
    expect(await warnings("start_key_failed")).toHaveLength(1);
  });

  it("a ready key that the provider refuses for an order is checked at once, and not again before its second try", async () => {
    await ok(put(azureKey));
    cloud.azure.secretEnded = true;
    await advance(DAY / 24);
    expect(await run("start")).toMatchObject({ class: "not_signed_in" });
    expect(await nextCheck()).toBe(clock.t);
    await advance(0);
    expect(await view()).toMatchObject({ state: "ready", checkedAt: clock.t, error: { class: "not_signed_in" } });
    const second = clock.t + RETRY;
    expect(await run("start")).toMatchObject({ class: "not_signed_in" });
    expect(await nextCheck()).toBe(second);
    await advance(RETRY);
    expect((await view()).state).toBe("failed");
    // A key that worked a moment ago is tried again soon, and has its time like every new one.
    cloud.azure.secretEnded = false;
    await ok(put(azureKey));
    cloud.azure.secretEnded = true;
    expect(await run("start")).toMatchObject({ class: "not_signed_in" });
    await advance(RETRY);
    expect(await view()).toMatchObject({ state: "ready", error: { class: "not_signed_in" } });
    expect(await nextCheck()).toBe(clock.t + RETRY);
    // What says nothing about the key changes nothing.
    cloud.azure.secretEnded = false;
    await ok(put(azureKey));
    cloud.outage = "none";
    expect(await run("start")).toMatchObject({ class: "unreachable" });
    expect(await nextCheck()).toBe(clock.t + DAY);
  });

  it("a provider that does not answer, or is broken, changes nothing", async () => {
    const page = "<html><title>502 Bad Gateway</title></html>";
    const aws = (code: string) => `<Response><Errors><Error><Code>${code}</Code><Message>Later.</Message></Error></Errors></Response>`;
    const outages: (Answer | "none")[] = [
      "none",
      { status: 502, body: page },
      { status: 429, body: "" },
      { status: 503, body: aws("RequestLimitExceeded") },
      { status: 500, body: aws("InternalError") },
      { status: 200, body: "x".repeat(DEFAULTS.powerOutputMaxBytes + 1) },
    ];
    await ok(put(awsKey));
    const ready = await view();
    for (const outage of outages) {
      cloud.outage = outage;
      await advance(DAY);
      expect([outage, await view()]).toEqual([outage, ready]);
      expect(await nextCheck()).toBe(clock.t + DAY);
    }
    // Between the two failures that make a key fail, it leaves the second one open.
    cloud.outage = null;
    cloud.tags = {};
    await advance(DAY);
    cloud.outage = "none";
    await advance(RETRY);
    expect(await view()).toMatchObject({ state: "ready", error: { class: "not_allowed" } });
    cloud.outage = null;
    await advance(RETRY);
    expect((await view()).state).toBe("failed");
    // A failed key stays failed, and one that was never answered stays undecided.
    cloud.outage = "none";
    await advance(DAY);
    expect(await view()).toMatchObject({ state: "failed", error: { class: "not_allowed" } });
    expect(await ok(put(awsKey))).toMatchObject({ state: "checking", error: { class: "unreachable", message: "AWS did not answer." } });
    await advance(SETTLE + RETRY);
    await advance(RETRY);
    expect((await view()).state).toBe("checking");
    expect(await nextCheck()).toBe(clock.t + RETRY);
  });

  it("holds up nothing else while a provider hangs, and asks it once", async () => {
    await ok(put(awsKey));
    cloud.calls = [];
    const release = hold();
    // The alarm ends though no call is answered; the next alarms start no second check.
    await advance(DAY);
    await arrived(6);
    await advance(MIN);
    await advance(MIN);
    expect(cloud.calls).toHaveLength(6);
    release();
    await idle();
    expect(await nextCheck()).toBe(clock.t + DAY);
    expect((await view()).state).toBe("ready");
  });

  it("waits 15 s when the database refuses the result, and does not ask again at once", async () => {
    await ok(put(awsKey));
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    cloud.calls = [];
    const refuse = (on: boolean) =>
      withApp((app) => {
        const db = app.db as unknown as { setMeta?: (key: string, value: unknown) => void };
        const real = Object.getPrototypeOf(db).setMeta as (key: string, value: unknown) => void;
        if (!on) delete db.setMeta;
        else
          db.setMeta = (key, value) => {
            if (key.startsWith("start_key:")) throw new Error("database or disk is full");
            real.call(db, key, value);
          };
      });
    await refuse(true);
    try {
      await advance(DAY);
      expect(await nextCheck()).toBe(clock.t + RETRY);
      for (let i = 0; i < 5; i++) await advance(100);
      expect(cloud.calls).toHaveLength(6);
    } finally {
      await refuse(false);
    }
    await advance(RETRY);
    expect(cloud.calls).toHaveLength(12);
    expect(await nextCheck()).toBe(clock.t + DAY);
  });
});

describe("start, stop and state (power.md §8.3)", () => {
  /** `refuses`: the provider's answer to what is `sent`, with `message` as its words. */
  type Case = [is: string, action: PowerAction, cls: string, state: string, sent: string[], message?: string, refuses?: [status: number, code: string]];
  const id = awsKey.id;

  it.each<Case>([
    ["stopped", "start", "ok", "starting", ["StartInstances"]],
    ["running", "start", "already", "running", ["StartInstances"]],
    ["pending", "start", "already", "starting", ["StartInstances"]],
    ["stopping", "start", "busy", "unknown", ["StartInstances"], `The instance '${id}' is not in a state from which it can be started.`],
    ["running", "stop", "ok", "stopping", ["StopInstances"]],
    ["stopping", "stop", "already", "stopping", ["StopInstances"]],
    ["stopped", "stop", "already", "stopped", ["StopInstances"]],
    ["stopped", "start", "no_capacity", "unknown", ["StartInstances"], "Insufficient capacity.", [500, "InsufficientInstanceCapacity"]],
    ["stopped", "start", "no_capacity", "unknown", ["StartInstances"], "You have requested more vCPU capacity than your current limit.", [400, "VcpuLimitExceeded"]],
    ["running", "stop", "protected", "unknown", ["StopInstances"], `The instance '${id}' may not be stopped. Modify its 'disableApiStop' instance attribute and try again.`, [400, "OperationNotPermitted"]],
    ["running", "stop", "failed", "unknown", ["StopInstances"], "é".repeat(300), [400, "SomethingNew"]],
    ["running", "read", "no_way", "unknown", [], "A start key at AWS cannot read the server's state."],
  ])("AWS, a server that is %s: %s gives %s", async (is, action, cls, state, sent, message = "", refuses) => {
    await ok(put(awsKey));
    // A longer message is cut.
    Object.assign(cloud.aws, { state: is, refuses: refuses === undefined ? null : [...refuses, message + (message.length === 300 ? "éé" : "")] });
    cloud.calls = [];
    expect(await run(action)).toEqual({ machineId, action, class: cls, state, message, at: clock.t });
    expect(cloud.calls.map((c) => /Action=(\w+)&Version=2016-11-15&InstanceId\.1=i-0123456789abcdef0$/.exec(c)?.[1])).toEqual(sent);
  });

  it.each<Case>([
    ["deallocated", "start", "ok", "starting", ["start"]],
    ["stopped", "start", "ok", "starting", ["start"]],
    ["running", "start", "already", "running", []],
    ["starting", "start", "already", "starting", []],
    ["deallocating", "start", "busy", "stopping", [], "The server is still stopping."],
    ["stopping", "start", "busy", "stopping_billed", [], "The server is still stopping."],
    ["running", "stop", "ok", "stopping", ["deallocate"]],
    // Merely stopped, or getting there, still costs computing time.
    ["stopped", "stop", "ok", "stopping", ["deallocate"]],
    ["stopping", "stop", "ok", "stopping", ["deallocate"]],
    ["deallocating", "stop", "already", "stopping", []],
    // Sent all the same: what Azure reads can be older than a start that it just took.
    ["deallocated", "stop", "already", "stopped", ["deallocate"]],
    ["deallocated", "start", "no_capacity", "stopped", ["start"], "Allocation failed. We do not have sufficient capacity for the requested VM size in this region.", [409, "AllocationFailed"]],
    ["deallocated", "start", "no_capacity", "stopped", ["start"], "Operation could not be completed as it results in exceeding approved Total Regional Cores quota.", [409, "OperationNotAllowed"]],
    ["running", "stop", "busy", "running", ["deallocate"], "The request failed due to conflict with a concurrent request.", [409, "Conflict"]],
    ["running", "stop", "protected", "running", ["deallocate"], "The scope cannot perform write operation because following scope(s) are locked.", [409, "ScopeLocked"]],
    ["running", "read", "ok", "running", []],
    ["stopped", "read", "ok", "stopped_billed", []],
    ["stopping", "read", "ok", "stopping_billed", []],
    ["unknown", "read", "ok", "unknown", []],
  ])("Azure, a server that is %s: %s gives %s", async (is, action, cls, state, sent, message = "", refuses) => {
    await ok(put(azureKey));
    Object.assign(cloud.azure, { state: is, refuses: refuses === undefined ? null : [...refuses, message] });
    cloud.calls = [];
    expect(await run(action)).toEqual({ machineId, action, class: cls, state, message, at: clock.t });
    expect(cloud.calls.flatMap((c) => /^POST https:\/\/management\.azure\.com\/.*\/virtualMachines\/build-box\/(\w+)\?/.exec(c)?.[1] ?? [])).toEqual(sent);
  });

  it("touches no server without this machine's tag", async () => {
    for (const [key, cls] of [[azureKey, "not_tagged"], [awsKey, "not_allowed"]] as const) {
      cloud.tags = { lunafold: machineId };
      await ok(put(key));
      cloud.aws.state = cloud.azure.state = "running";
      for (const tags of [{}, { lunafold: "dev_01m3f0e8y8fyaaajtar921sh8d" }, { lunafold: machineId.toUpperCase() }]) {
        cloud.tags = tags as Record<string, string>;
        cloud.calls = [];
        for (const action of ["start", "stop"] as const) expect((await run(action)).class).toBe(cls);
        expect(cloud.calls.filter((c) => c.startsWith("POST https://management.azure.com/"))).toEqual([]);
        expect([cloud.aws.state, cloud.azure.state]).toEqual(["running", "running"]);
      }
    }
  });

  it("carries out no order for another server than the key's", async () => {
    for (const [key, others] of [
      [awsKey, [{ id: "i-0fedcba9876543210" }, { region: "us-west-2" }, { account: "999988887777" }]],
      [azureKey, [{ id: VM.replace("build-box", "other-box") }]],
    ] as const) {
      await ok(put(key));
      cloud.calls = [];
      for (const other of [...others, { provider: "gcp" }] as Partial<PowerPlan>[]) {
        for (const action of ["start", "stop", "read"] as const) {
          expect(await run(action, other)).toEqual({ machineId, action, class: "not_adopted", state: "unknown", message: "The start key belongs to another server.", at: clock.t });
        }
      }
      expect(cloud.calls).toEqual([]);
    }
  });

  it("erases local disks only with the owner's yes", async () => {
    for (const key of [awsKey, azureKey]) {
      await ok(put(key));
      cloud.aws.state = cloud.azure.state = "running";
      cloud.calls = [];
      for (const localDisks of ["yes", "unknown"] as const) expect(await run("stop", { localDisks })).toMatchObject({ class: "would_erase", state: "unknown" });
      expect(cloud.calls).toEqual([]);
      expect(await run("stop", { localDisks: "yes" }, true)).toMatchObject({ class: "ok", state: "stopping" });
      // A start erases nothing.
      cloud.aws.state = "stopped";
      cloud.azure.state = "deallocated";
      expect(await run("start", { localDisks: "yes" })).toMatchObject({ class: "ok", state: "starting" });
    }
  });

  it("Azure: says in its own words what the key may not do, and names neither the key nor its token", async () => {
    await ok(put(azureKey));
    cloud.azure.roles = [[role([RIGHTS.view, RIGHTS.tags])]];
    const words = /^The client '\[redacted\]' with object id .* to perform action 'Microsoft\.Compute\/virtualMachines\/start\/action' over scope /;
    expect(await run("start")).toMatchObject({ class: "not_allowed", state: "stopped", message: expect.stringMatching(words) });
    const token = TOKEN.replace("fake-0", "fake-2");
    Object.assign(cloud, { outageOf: "management.azure.com/", outage: { status: 401, body: JSON.stringify({ error: { code: "InvalidAuthenticationToken", message: `The token ${token} is invalid.` } }) } });
    expect(await run("start")).toMatchObject({ class: "not_signed_in", state: "unknown", message: "The token [redacted] is invalid." });
    expect(cloud.calls.at(-1)).toContain(token);
  });

  it("says that a provider did not answer, and that there is no key", async () => {
    expect(await run("start")).toMatchObject({ class: "no_way", state: "unknown", message: "This server has no start key." });
    expect(cloud.calls).toEqual([]);
    for (const [key, name] of [[awsKey, "AWS"], [azureKey, "Azure"]] as const) {
      await ok(put(key));
      cloud.outage = "none";
      expect(await run("start")).toMatchObject({ class: "unreachable", state: "unknown", message: `${name} did not answer.` });
      cloud.outage = { status: 502, body: "<html></html>" };
      expect(await run("start")).toMatchObject({ class: "unreachable", message: `${name} answered with HTTP status 502.` });
      cloud.outage = { status: 404, body: "" };
      expect(await run("start")).toMatchObject({ class: "failed", message: `${name} answered with HTTP status 404.` });
      cloud.outage = null;
    }
    // Azure said that the server is off, and gave no answer to the start: it may be starting.
    Object.assign(cloud, { outage: "none", outageOf: "/start?" });
    expect(await run("start")).toMatchObject({ class: "unreachable", state: "unknown", message: "Azure did not answer." });
  });

  it("starts a server once, however often it is asked", async () => {
    await ok(put(awsKey));
    cloud.calls = [];
    const release = hold();
    const starts = [run("start"), run("start"), run("start")];
    await arrived(1);
    // The other order does not overtake the one on its way.
    expect(await run("stop")).toMatchObject({ class: "busy", state: "unknown", message: "The last order for this server is still on its way." });
    release();
    const [first, ...others] = await Promise.all(starts);
    expect(first).toMatchObject({ class: "ok", state: "starting" });
    expect(others).toEqual([first, first]);
    clock.t += RETRY - 1;
    expect(await run("start")).toEqual(first);
    expect(cloud.calls).toHaveLength(1);
    clock.t += 1;
    expect(await run("start")).toMatchObject({ class: "already", state: "starting" });
    expect(cloud.calls).toHaveLength(2);
    // A stop is another order and goes out at once; so does the start after it.
    cloud.aws.state = "running";
    expect((await run("stop")).class).toBe("ok");
    expect((await run("start")).class).toBe("busy");
    // One that failed is sent again as soon as it is asked for.
    cloud.aws.state = "stopped";
    expect((await run("start")).class).toBe("ok");
    expect(cloud.calls).toHaveLength(5);
  });
});

describe("through the platform's own fetch", () => {
  beforeEach(async () => {
    setCloudFetch(null);
    expect((await fetch(`https://machine.test/${machineId}`)).status).toBe(204);
  });

  it("puts the same bytes on the wire", async () => {
    expect((await ok(put(awsKey))).state).toBe("ready");
    expect(await run("start")).toMatchObject({ class: "ok", state: "starting" });
    await ok(call("DELETE", path(), await admin()), 204);
    expect((await ok(put(azureKey))).state).toBe("ready");
    expect(await run("start")).toMatchObject({ class: "ok", state: "starting" });
    expect(await run("read")).toMatchObject({ class: "ok", state: "starting" });
  });

  it("follows no redirect, and ends a call at its limit, before the answer and within it", async () => {
    expect(await ok(put({ ...awsKey, region: "eu-central-1" }))).toMatchObject({ state: "checking", error: { class: "failed", message: "AWS answered with HTTP status 307." } });
    const timeout = AbortSignal.timeout.bind(AbortSignal);
    const spy = vi.spyOn(AbortSignal, "timeout").mockImplementation(() => timeout(300));
    for (const region of ["eu-west-1", "eu-west-2"]) {
      expect(await ok(put({ ...awsKey, region }))).toMatchObject({ state: "checking", error: { class: "unreachable", message: "AWS did not answer." } });
    }
    expect(new Set(spy.mock.calls.flat())).toEqual(new Set([DEFAULTS.startKeyCallTimeoutMs]));
  });
});

describe("what the owner does while a key is added", () => {
  /** An add that waits for AWS until `meanwhile` ran, and its answer. */
  async function add(who: Who, meanwhile: () => Promise<unknown>): Promise<Response> {
    const release = hold();
    const adding = call("PUT", path(), who, awsKey);
    await arrived(6);
    cloud.gate = null;
    await meanwhile();
    release();
    return adding;
  }

  it("a removal or a newer key counts, and the older add is told", async () => {
    const changed = async (res: Response) => expect((await fails(res, 409, "invalid_state")).details).toEqual({ state: "start_key_changed" });
    await changed(await add(await admin(), async () => ok(call("DELETE", path(), await admin()), 204)));
    expect(await record()).toBeNull();
    cloud.calls = [];
    let newer: Json;
    await changed(
      await add(await admin(), async () => {
        await ok(put(azureKey));
        newer = await record();
      }),
    );
    expect(await record()).toEqual(newer);
    expect(newer.target.provider).toBe("azure");
  });

  it("a laptop that was removed adds none", async () => {
    const other = (await ok(call("POST", "/v1/devices", await admin(), { kind: "laptop", name: "Lost MacBook" }), 201)).device.deviceId;
    const { token } = await withApp((app) => app.auth.issueAdminToken(other, clock.t));
    const res = await add({ token }, async () => ok(call("DELETE", `/v1/devices/${other}`, await admin()), 204));
    expect((await fails(res, 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    expect(await record()).toBeNull();
  });
});

describe("the machine goes, or everything else does", () => {
  it("forgets the key of a machine that is enrolled again: it may be another server now", async () => {
    await ok(put(awsKey));
    const { code } = await ok(call("POST", "/v1/enrollment-codes", await admin(), { kind: "machine", name: "cloud" }), 201);
    const again = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.0", os: "linux", arch: "amd64" }), 201);
    expect(again.device.deviceId).toBe(machineId);
    expect(await view()).toEqual({ state: "none" });
    expect(await record()).toBeNull();
  });

  it("deletes a key with its device, and stores none for a device that went during the check", async () => {
    await ok(put(awsKey));
    const release = hold();
    const adding = put(awsKey);
    await arrived(12);
    await ok(call("DELETE", `/v1/devices/${machineId}`, await admin()), 204);
    expect(await events()).toEqual(expect.arrayContaining(["start_key_removed", "device_revoked"]));
    release();
    await fails(adding, 404, "not_found");
    expect(await record()).toBeNull();
    expect(await database()).not.toContain("sealed");
    await fails(call("GET", path(), laptop()), 404, "not_found");
  });

  it("forgets every key at a recovery, also one that is being added: whoever had the router may have them", async () => {
    machineId = (await ok(call("POST", "/v1/devices", await admin(), { kind: "machine", name: "build-box" }), 201)).device.deviceId;
    cloud = Object.assign(new FakeCloud(() => clock.t), { machineId, tags: { lunafold: machineId } });
    setCloudFetch(cloud.fetch);
    let n = 0;
    const recover = async () => {
      const token = "lfb_" + `start-key-recovery-${++n}-`.padEnd(43, "0");
      const hash = await sha256Hex(token);
      await withApp((app) => void ((app as unknown as { env: Env }).env = { ...original, LUNAFOLD_BOOTSTRAP_SHA256: hash } as Env));
      const back = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "Test MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }), 201);
      dep.laptop.token = back.laptop.token;
    };
    await ok(put(awsKey));
    await recover();
    expect(await view()).toEqual({ state: "none" });
    expect(await database()).not.toContain("sealed");
    expect(await events()).toContain("start_key_removed");
    expect((await run("start")).class).toBe("no_way");
    cloud.calls = [];
    const release = hold();
    const adding = put(awsKey);
    await arrived(6);
    await recover();
    release();
    await fails(adding, 401, "unauthorized");
    expect(await record()).toBeNull();
  });
});
