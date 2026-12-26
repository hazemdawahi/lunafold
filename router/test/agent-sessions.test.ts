// The switch for sessions of our own (config.md §3): the hub reads `LUNAFOLD_SESSIONS` once at its start, and only its status
// says so (files-api.md §14.1).
import { evictDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, expect, it } from "vitest";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, ok, stepUp, viewer, webLogin, type Json, type Web } from "./helpers/client.ts";

const vars = env as { LUNAFOLD_SESSIONS?: string | undefined };
const given = vars.LUNAFOLD_SESSIONS;
let web: Web;

beforeAll(async () => {
  const at = Date.now();
  setClock(() => at); // so that two answers differ in nothing but the switch
  web = await webLogin((await bootstrap("none")).admin.token);
  await stepUp(web);
});
afterAll(() => {
  vars.LUNAFOLD_SESSIONS = given;
  setClock(null);
});

const status = () => ok(call("GET", "/v1/status", { cookie: web.cookie }));
/** Another version of the Worker, with this value of the variable. */
async function deploy(word: string | undefined): Promise<void> {
  vars.LUNAFOLD_SESSIONS = word;
  await evictDurableObject(env.CONTROL.getByName("control"));
}
/** The settings are changed, with words of the switch among them; the status that the open page hears. */
async function heard(): Promise<Json> {
  const { peer } = await viewer(web.cookie, ["status"]);
  await peer.next("status.changed"); // the one that every page gets first
  const patch = { historyRetentionDays: 20, agentSessions: true, sessionsOn: true, LUNAFOLD_SESSIONS: "on" };
  const settings = await ok(call("PATCH", "/v1/settings", { cookie: web.cookie }, patch));
  expect(Object.keys(settings)).toContain("historyRetentionDays");
  for (const word of ["agentSessions", "sessionsOn", "LUNAFOLD_SESSIONS"]) expect(settings).not.toHaveProperty(word);
  const { status } = await peer.next("status.changed");
  peer.close();
  return status;
}

it("runs every other test of the hub with the switch on", () => {
  expect(given).toBe("on");
});

it("says agentSessions with exactly `on`, in the answer and to an open page, and nothing else differs", async () => {
  await deploy("on");
  const on = { pushed: await heard(), asked: await status() };
  for (const s of [on.pushed, on.asked]) expect(s.agentSessions).toBe(true);
  for (const word of [undefined, "", "off", "ON", " on", "true", "1"]) {
    await deploy(word);
    const off = { pushed: await heard(), asked: await status() };
    for (const s of [off.pushed, off.asked]) expect(s, `with ${word}`).not.toHaveProperty("agentSessions");
    expect({ ...off.pushed, agentSessions: true }, `with ${word}`).toEqual(on.pushed);
    expect({ ...off.asked, agentSessions: true }, `with ${word}`).toEqual(on.asked);
  }
});

it("reads the variable once: a running hub stays as it started", async () => {
  await deploy(undefined);
  await status();
  vars.LUNAFOLD_SESSIONS = "on";
  expect(await status()).not.toHaveProperty("agentSessions");
  await deploy("on");
  expect((await status()).agentSessions).toBe(true);
});
