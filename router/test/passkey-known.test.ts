// Whether a passkey exists, in the status (files-api.md §14.1, auth.md §3 and §6): setup of any run asks it, and the page.
import { env } from "cloudflare:workers";
import { runInDurableObject } from "cloudflare:test";
import { beforeAll, describe, expect, it } from "vitest";
import type { Control } from "../src/control/control.ts";
import type { Env } from "../src/env.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { bootstrap, call, fails, ok, ORIGIN, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let second: Json;

const known = async (who: Who): Promise<Json> => (await ok(call("GET", "/v1/status", who))).passkeys;
const listed = async (): Promise<Json[]> => (await ok(call("GET", "/v1/passkeys", { cookie: web.cookie }))).passkeys;

beforeAll(async () => {
  dep = await bootstrap("fly");
});

describe("the newest passkey in the status", () => {
  it("is null while there is none, for a computer, a server and the admin token", async () => {
    for (const token of [dep.laptop.token, dep.machine.token, dep.admin.token]) expect(await known({ token })).toEqual({ newest: null });
  });

  it("is the first one with its name and time, and nothing else of it", async () => {
    web = await webLogin(dep.admin.token);
    const [first] = await listed();
    const said = { newest: { name: "Test key", createdAt: first!.createdAt } };
    for (const who of [{ token: dep.laptop.token }, { token: dep.machine.token }, { token: dep.admin.token }, { cookie: web.cookie }]) expect(await known(who)).toEqual(said);
    // The page's socket has the same status.
    const { peer } = await viewer(web.cookie, ["status"]);
    expect((await peer.next("status.changed")).status.passkeys).toEqual(said);
    peer.close();
  });

  it("does not say it to an app password", async () => {
    await stepUp(web);
    const { password } = await ok(call("POST", "/v1/app-passwords", { cookie: web.cookie }, { name: "Finder", spaces: null }), 201);
    const res = await call("GET", "/v1/status", { basic: `lunafold:${password}` });
    expect(res.status).toBe(401);
    expect(await res.text()).not.toContain("Test key");
  });

  it("is the one made last while there are two, by the name it has now", async () => {
    await sleep(5);
    await stepUp(web);
    const opts = await ok(call("POST", "/v1/auth/register/options", { cookie: web.cookie }, {}));
    const response = await new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID).register(opts.optionsJSON);
    second = (await ok(call("POST", "/v1/auth/register/verify", { cookie: web.cookie }, { ceremonyId: opts.ceremonyId, response, name: "Pixel" }), 201)).passkey;
    expect(await known({ token: dep.laptop.token })).toEqual({ newest: { name: "Pixel", createdAt: second.createdAt } });
    // Its use makes the older one no newer.
    await stepUp(web);
    await ok(call("PATCH", `/v1/passkeys/${second.passkeyId}`, { cookie: web.cookie }, { name: "Work phone" }));
    expect(await known({ token: dep.laptop.token })).toEqual({ newest: { name: "Work phone", createdAt: second.createdAt } });
  });

  it("is the other one once the newest was deleted", async () => {
    await ok(call("DELETE", `/v1/passkeys/${second.passkeyId}`, { cookie: web.cookie }), 204);
    expect((await known({ token: dep.laptop.token })).newest.name).toBe("Test key");
  });

  it("stays through a recovery, and is null once the recovery has deleted it", async () => {
    const [first] = await listed();
    const token = "lfb_" + "test-recovery-token-".padEnd(43, "0");
    const hash = await sha256Hex(token);
    await runInDurableObject(env.CONTROL.getByName("control"), (control: Control) => {
      const { app } = control as unknown as { app: { env: Env } };
      app.env = { ...app.env, LUNAFOLD_BOOTSTRAP_SHA256: hash };
    });
    const laptop = { name: "Test MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" };
    const rec = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop }), 201);
    await fails(call("GET", "/v1/status", { token: dep.laptop.token }), 401, "unauthorized");
    expect(await known({ token: rec.laptop.token })).toEqual({ newest: { name: "Test key", createdAt: first!.createdAt } });
    await ok(call("DELETE", `/v1/passkeys/${first!.passkeyId}?force=1`, { token: rec.admin.token }), 204);
    expect(await known({ token: rec.laptop.token })).toEqual({ newest: null });
  });
});
