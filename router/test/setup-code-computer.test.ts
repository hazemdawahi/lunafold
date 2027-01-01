// A computer asks for a setup code with its own token, and a browser makes its passkey for the page with it (auth.md §13.1).
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import type { Signed } from "../../contracts/ts/src/index.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { bootstrap, call, cookieOf, fails, ok, ORIGIN, stepUp, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { Chain, newCode, newId, newMachine, type M } from "./helpers/lists.ts";

let dep: Deployment;
let chain: Chain;
let mac: M;
let air: M;
let gpu: M;
const who: Record<string, Who> = {};
let at = Date.now();

const take = async (s: Signed): Promise<void> => {
  await ok(call("PUT", `/v1/trust/${s.list}`, who["mac"]!, s), 204);
  chain.lists.push(s);
};
const token = async (m: M): Promise<Who> => {
  const text = JSON.stringify({ host: new URL(ORIGIN).host, at: (at = Math.max(at + 1, Date.now())), nonce: "AAAAAAAAAAAAAAAAAAAAAA" });
  return { token: (await ok(call("POST", "/v1/trust/token", {}, await chain.sign("token", chain.last.list, text, m)), 201)).token };
};
const ask = async (w: Who): Promise<Json> => ok(call("POST", "/v1/setup-codes", w, {}), 201);
const options = (setupCode: string) => call("POST", "/v1/auth/register/options", {}, { setupCode });

/** A browser with the link of a code. */
async function signIn(setupCode: string): Promise<Web> {
  const { ceremonyId, optionsJSON } = await ok(options(setupCode));
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
  const res = await call("POST", "/v1/auth/register/verify", {}, { ceremonyId, response: await auth.register(optionsJSON), name: "Browser" });
  const cookie = cookieOf(res);
  await ok(res, 201);
  return { cookie: cookie!, auth };
}
const newest = async (): Promise<Json | null> => (await ok(call("GET", "/v1/status", who["mac"]!))).passkeys.newest;

beforeAll(async () => {
  dep = await bootstrap("none");
  who["mac"] = { token: dep.laptop.token };
  chain = new Chain(dep.deploymentId, [{ id: dep.space.spaceId, name: "Files" }], await newCode());
  mac = await newMachine("computer", "MacBook Air", dep.laptop.device.deviceId);
  air = await newMachine("computer", "Air", newId());
  gpu = await newMachine("server", "gpu-box");
});

describe("a setup code for a computer", () => {
  it("is not there without a list of machines", async () => {
    expect((await fails(call("POST", "/v1/setup-codes", who["mac"]!, {}), 403, "forbidden")).details).toMatchObject({ required: ["web", "admin"] });
  });

  it("is there for each computer of the list, and for no server and no stranger", async () => {
    await take(await chain.first(mac));
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(air.line, gpu.line)));
    who["air"] = await token(air);
    who["gpu"] = await token(gpu);
    for (const w of ["mac", "air"]) expect((await ask(who[w]!)).code).toMatch(/^lfs_[A-Za-z0-9_-]{43}$/);
    await fails(call("POST", "/v1/setup-codes", who["gpu"]!, {}), 403, "forbidden");
    await fails(call("POST", "/v1/setup-codes", {}, {}), 401, "unauthorized");
    await fails(call("POST", "/v1/setup-codes", { token: `lfd_${"A".repeat(43)}` }, {}), 401, "unauthorized");
  });

  it("is one for each computer: the newest works, once, and stands in the way of no other computer's", async () => {
    const hers = (await ask(who["air"]!)).code;
    const codes: string[] = [];
    for (let i = 0; i < 6; i++) codes.push((await ask(who["mac"]!)).code);
    expect(await newest()).toBeNull();
    for (const old of codes.slice(0, 5)) await fails(options(old), 401, "code_invalid");
    const first = await signIn(codes[5]!);
    await ok(call("GET", "/v1/status", { cookie: first.cookie }));
    expect(await newest()).toMatchObject({ name: "Browser" });
    // The page has a passkey now, and the browser of another computer gets in with its code all the same.
    await signIn(hers);
    for (const used of [codes[5]!, hers]) await fails(options(used), 401, "code_invalid");
  });

  it("pushes no other news out, however many are asked for", async () => {
    const events = async (): Promise<string[]> => (await ok(call("GET", "/v1/status", who["mac"]!))).warnings.map((w: Json) => w.details?.event);
    const before = (await events()).filter((e) => e !== "setup_code_created");
    expect(before).toContain("passkey_registered");
    for (let i = 0; i < 60; i++) await ask(who["mac"]!);
    const after = await events();
    expect(after.filter((e) => e !== "setup_code_created")).toEqual(before);
    expect(after.filter((e) => e === "setup_code_created")).toHaveLength(2); // one for each computer that asked
  });

  it("ends when its computer is removed, with the passkeys that it made, and every sign-in; the passkeys of the others stay", async () => {
    const hisBrowser = await signIn((await ask(who["mac"]!)).code);
    const herBrowser = await signIn((await ask(who["air"]!)).code);
    // A passkey that her browser makes further is hers too: with its own session, and with a code of the page for a phone.
    await stepUp(herBrowser);
    const { ceremonyId, optionsJSON } = await ok(call("POST", "/v1/auth/register/options", { cookie: herBrowser.cookie }, {}));
    const more = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
    await ok(call("POST", "/v1/auth/register/verify", { cookie: herBrowser.cookie }, { ceremonyId, response: await more.register(optionsJSON), name: "Key" }), 201);
    const herPhone = await signIn((await ask({ cookie: herBrowser.cookie })).code);
    await stepUp(herPhone);
    const [mine, hers, herPages] = [(await ask(who["mac"]!)).code, (await ask(who["air"]!)).code, (await ask({ cookie: herPhone.cookie })).code];

    await take(await chain.next(mac, "yes", (l) => void (l.machines = l.machines.filter((m) => m.id !== air.id))));

    for (const code of [hers, herPages]) await fails(options(code), 401, "code_invalid");
    await fails(call("POST", "/v1/setup-codes", who["air"]!, {}), 401, "unauthorized");
    for (const path of ["/v1/status", "/v1/devices", "/v1/jobs", `/v1/ns/${dep.space.spaceId}/entries`])
      for (const gone of [herBrowser, herPhone]) expect([path, (await call("GET", path, { cookie: gone.cookie })).status]).toEqual([path, 401]);
    const signsInWith = async (auth: SoftAuthenticator): Promise<number> => {
      const asked = await ok(call("POST", "/v1/auth/login/options", {}, {}));
      return (await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: asked.ceremonyId, response: await auth.assert(asked.optionsJSON) })).status;
    };
    expect([await signsInWith(herBrowser.auth), await signsInWith(more), await signsInWith(herPhone.auth)]).toEqual([401, 401, 401]);
    // His browser asks for the finger once more: nobody knows which browser was on the computer that is gone (D-1715).
    await fails(call("GET", "/v1/status", { cookie: hisBrowser.cookie }), 401, "unauthorized");
    expect(await signsInWith(hisBrowser.auth)).toBe(200);
    await ok(options(mine));
  });
});
