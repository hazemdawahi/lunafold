import { readFileSync } from "node:fs";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import * as nodeHub from "../demo/hub.ts";
import { PICTURE } from "../e2e/mock/picture.ts";
import { hashContent } from "../e2e/mock/util.ts";
import { setFetch } from "../src/api/http.ts";
import { agentsApi } from "../src/api/agents.ts";
import { addsApi, authApi, filesApi, projectsApi, pushApi, sessionsApi, statusApi } from "../src/api/routes.ts";
import { valuesApi } from "../src/api/values.ts";
import { joinsApi } from "../src/api/joins.ts";
import { load, stop } from "./helpers/demo.ts";

// The hub in the demo's page (demo/hub.ts): the browser tests' hub with stand-ins for what it takes from Node.

type Hub = typeof nodeHub;
let page: Hub;
const real = vi.fn();

beforeAll(async () => {
  page = await load<Hub>("/demo/hub.ts");
}, 60_000);
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  vi.stubGlobal("fetch", real);
});
afterEach(() => {
  expect(real).not.toHaveBeenCalled();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});
afterAll(stop);

/** An answer, with the moment it takes. */
async function ask(hub: Hub, input: string, init: RequestInit = {}): Promise<Response> {
  const got = hub.answer(input, init);
  await vi.advanceTimersByTimeAsync(200);
  return got;
}

/** Ids, times and secrets are new in every hub. A hash is not. */
const same = (text: string) =>
  text
    .replace(/\b([a-z]{3})_[0-9a-z]{26}\b/g, "$1_ID")
    .replace(/\b[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\b/g, "UUID")
    .replace(/\b\d{13}\b/g, "TIME")
    .replace(/lfp(-\w{4}){7}/g, "PASSWORD")
    .replace(/\b[A-Z2-9]{4}-[A-Z2-9]{4}\b/g, "CODE")
    .replace(/"hint":"\w{4}"/g, '"hint"')
    .replace(/(?<![\w-])(?![0-9a-f]{64})(lfs_)?[\w-]{43}(?![\w-])/g, "SECRET");

/** Every function of src/api/routes.ts that sends a request, against one hub: what each got, by its name. */
async function everyRoute(hub: Hub): Promise<Record<string, string>> {
  // Each answer takes the same time in both hubs, and so does what goes on behind them.
  vi.spyOn(Math, "random").mockReturnValue(0.5);
  const got: Record<string, string> = {};
  let name = "";
  setFetch(async (input, init) => {
    const res = await ask(hub, input, init);
    got[name] = `${got[name] ?? ""}${init.method} ${same(input)} ${res.status} ${res.headers.get("Content-Type")} ${same(Buffer.from(await res.clone().arrayBuffer()).toString("latin1"))}\n`;
    return res;
  });
  const call = async <T>(as: string, fn: () => Promise<T>): Promise<T> => {
    name = as;
    // A refusal is an answer too, and it is in `got`.
    return fn().catch(() => undefined as T);
  };
  hub.openHub();
  const { state } = hub;
  const { spaceId } = state.spaces[0]!;
  const [mac, , box] = state.devices.map((d) => d.deviceId) as [string, string, string];
  const { page: id } = PICTURE;
  const text = "export {};\n";
  const content = hashContent(Buffer.from(text));
  const sha = content.chunks[0]!.sha256;
  const signed = (type: string, options: { optionsJSON: { challenge: string } }) => ({ id: state.passkeys[0]!.credentialId, response: { clientDataJSON: Buffer.from(JSON.stringify({ type, challenge: options.optionsJSON.challenge, origin: "http://my-workspace.example" })).toString("base64url") } });

  await call("auth.me", authApi.me);
  await call("auth.webSessions", authApi.webSessions);
  const register = await call("auth.registerOptions", () => authApi.registerOptions());
  await call("auth.registerVerify", () => authApi.registerVerify({ ceremonyId: register.ceremonyId, response: { ...signed("webauthn.create", register as never), id: "bmV3" } as never, name: "Phone" }));
  const login = await call("auth.loginOptions", () => authApi.loginOptions({ stepUp: true, ownerYes: true }));
  await call("auth.loginVerify", () => authApi.loginVerify(login.ceremonyId, signed("webauthn.get", login as never) as never));
  await call("auth.endOwnerYes", authApi.endOwnerYes);
  const { passkeys } = await call("auth.passkeys", authApi.passkeys);
  await call("auth.renamePasskey", () => authApi.renamePasskey(passkeys[1]!.passkeyId, "Tablet"));
  await call("auth.deletePasskey", () => authApi.deletePasskey(passkeys[1]!.passkeyId, false));
  await call("auth.createSetupCode", authApi.createSetupCode);
  const made = await call("auth.createAppPassword", () => authApi.createAppPassword({ name: "Files" } as never));
  await call("auth.appPasswords", authApi.appPasswords);
  await call("auth.deleteAppPassword", () => authApi.deleteAppPassword(made.appPassword.appPasswordId));
  const [request] = state.adminRequests.keys() as unknown as [string];
  await call("auth.adminTokenRequest", () => authApi.adminTokenRequest(request));
  await call("auth.approveAdminToken", () => authApi.approveAdminToken(request, "WRONG"));
  await call("auth.denyAdminToken", () => authApi.denyAdminToken(request));

  await call("joins.openDoor", joinsApi.openDoor);
  await call("joins.yesOptions", () => joinsApi.yesOptions("none", "123"));
  await call("joins.yes", () => joinsApi.yes("none", "none", {} as never));
  await call("joins.deny", () => joinsApi.deny("none"));

  await call("adds.line", addsApi.line);
  await call("adds.answer", () => addsApi.answer("none", true));
  await call("adds.remove", () => addsApi.remove("none"));

  const project = { spaceId, root: "demo" };
  Object.assign(state.devices.find((d) => d.deviceId === box)!, { sealKey: "k".repeat(43) });
  await call("agents.add", () => agentsApi.add("goose"));
  await call("agents.signIn", () => agentsApi.signIn(mac, "goose", "browser"));
  await call("agents.cancelSignIn", () => agentsApi.cancelSignIn(mac, "goose"));
  await call("agents.remove", () => agentsApi.remove("goose"));

  await call("values.view", valuesApi.view);
  await call("values.yesOptions", () => valuesApi.yesOptions({ project, deviceId: box }));
  await call("values.giveYes", () => valuesApi.giveYes("none", {} as never));
  await call("values.ownerCopies", () => valuesApi.ownerCopies(mac, "none"));
  await call("values.sendCopies", () => valuesApi.sendCopies({ deviceId: mac, passkeyId: "none", sealKey: "none", copies: [] }));
  await call("values.takeBack", () => valuesApi.takeBack("none"));
  await call("values.again", () => valuesApi.again({ deviceId: box, ...project }));

  await call("status.status", statusApi.status);
  await call("status.setMode", () => statusApi.setMode("cloud"));
  await call("status.settings", statusApi.settings);
  await call("status.patchSettings", () => statusApi.patchSettings({ sessionRecentDays: 9 }));
  await call("status.machine", statusApi.machine);
  await call("status.stopMachine", () => statusApi.stopMachine(false));
  await call("status.startMachine", statusApi.startMachine);
  await call("status.devices", statusApi.devices);
  await call("status.renameDevice", () => statusApi.renameDevice(mac, "My Mac"));
  await call("status.guards", () => statusApi.guards("all"));
  await call("status.confirmGuard", () => statusApi.confirmGuard("none"));
  await call("status.rejectGuard", () => statusApi.rejectGuard("none"));
  await call("status.spaces", statusApi.spaces);

  const address = { endpoint: "https://fcm.googleapis.com/fcm/send/x", keys: { p256dh: "B".repeat(87), auth: "A".repeat(22) }, name: "Phone" };
  await call("push.status", pushApi.status);
  const pushed = await call("push.add", () => pushApi.add(address as never));
  await call("push.update", () => pushApi.update({ finished: false } as never));
  await call("push.test", () => pushApi.test(pushed?.pushId ?? "none"));
  await call("push.remove", () => pushApi.remove(pushed?.pushId ?? "none"));

  await call("projects.rename", () => projectsApi.rename(state.projects[1]!.projectId, "Demo page"));

  await call("files.entries", () => filesApi.entries(spaceId, "demo"));
  await call("files.blobsMissing", () => filesApi.blobsMissing([sha]));
  await call("files.putBlob", () => filesApi.putBlob(sha, new Blob([text])));
  const change = { op: "put", path: "demo/new.ts", base: { absent: true }, kind: "file", size: text.length, ...content, exec: false, mtimeMs: 1 };
  await call("files.commit", () => filesApi.commit(spaceId, { idempotencyKey: `0${"1".repeat(25)}`, changes: [change] } as never));
  await call("files.entry", () => filesApi.entry(spaceId, "demo/new.ts"));
  await call("files.readFile", () => filesApi.readFile(spaceId, "demo/src/search.ts"));
  const { versions } = await call("files.history", () => filesApi.history(spaceId, "demo/src/search.ts"));
  await call("files.restore", () => filesApi.restore(spaceId, { idempotencyKey: `0${"2".repeat(25)}`, path: "demo/src/search.ts", seq: versions[0]!.seq } as never));
  await call("files.deleted", () => filesApi.deleted(spaceId, ""));
  await call("files.conflicts", () => filesApi.conflicts(spaceId));
  const lock = await call("files.createLock", () => filesApi.createLock(spaceId, { path: "demo/new.ts", depth: 0, timeoutS: 60, reason: "open_in_app" } as never));
  await call("files.locks", () => filesApi.locks(spaceId));
  await call("files.refreshLock", () => filesApi.refreshLock(spaceId, lock?.lockId ?? "none"));
  await call("files.releaseLock", () => filesApi.releaseLock(spaceId, lock?.lockId ?? "none"));
  await call("files.purge", () => filesApi.purge(spaceId, ["demo/gone.ts"], `0${"3".repeat(25)}`));

  await call("sessions.list", () => sessionsApi.list());
  await call("sessions.get", () => sessionsApi.get(id));
  await call("sessions.events", () => sessionsApi.events(id, { limit: 50 }));
  await call("sessions.patch", () => sessionsApi.patch(id, { pinned: true }));
  await call("sessions.answerPermission", () => sessionsApi.answerPermission(id, state.sessions.get(id)!.permissions[0]!.requestId, "reject"));
  await call("sessions.answerElicitation", () => sessionsApi.answerElicitation(id, "none", { action: "cancel" } as never));
  const { prompt } = await call("sessions.prompt", () => sessionsApi.prompt(PICTURE.train, "four", [{ type: "text", text: "And then?" }]));
  await call("sessions.deleteQueued", () => sessionsApi.deleteQueued(PICTURE.train, prompt.promptId));
  await call("sessions.setAgentMode", () => sessionsApi.setAgentMode(PICTURE.train, "plan"));
  await call("sessions.cancel", () => sessionsApi.cancel(PICTURE.data));
  await call("sessions.runOn", () => sessionsApi.runOn(id, box, "now"));
  for (const d of state.devices) d.agents = [...d.agents, { agent: "goose", ok: true, state: "ready" } as never];
  await call("sessions.changeAgent", () => sessionsApi.changeAgent(PICTURE.train, { idempotencyKey: "six", agent: "goose", when: "turn_end" }));
  await call("sessions.cancelAgent", () => sessionsApi.cancelAgent(PICTURE.train));
  await call("sessions.retry", () => sessionsApi.retry(id));
  await call("sessions.resume", () => sessionsApi.resume(id));
  const asked = await call("sessions.create", () => sessionsApi.create({ idempotencyKey: "five", agent: "codex", spaceId, cwd: "demo", deviceId: box, modelId: "gpt-6.2-sol", prompt: [{ type: "text", text: "Hello" }] } as never));
  await call("sessions.request", () => sessionsApi.request(asked.requestId));
  await call("sessions.trustRequest", () => sessionsApi.trustRequest(asked.requestId, 1));
  await call("sessions.trustSession", () => sessionsApi.trustSession(id, 1));
  await call("sessions.cancelRequest", () => sessionsApi.cancelRequest(asked.requestId));
  await call("sessions.purge", () => sessionsApi.purge(id));

  const zip = await ask(hub, filesApi.zipUrl(spaceId, "demo", "demo"));
  got.zip = `${zip.status} ${Buffer.from(await zip.arrayBuffer()).toString("hex")}`;
  // Last: the hub takes no change below it any more.
  await call("projects.keep", () => projectsApi.keep(state.projects[1]!.projectId, mac));
  await call("status.deleteDevice", () => statusApi.deleteDevice(mac));
  await call("auth.deleteWebSession", () => authApi.deleteWebSession("none"));
  await call("auth.logout", authApi.logout);
  return got;
}

describe("the hub in the page", () => {
  it("answers every route the app calls as the tests' hub does with Node's own parts", async () => {
    const nodes = await everyRoute(nodeHub);
    const ours = await everyRoute(page);
    expect(ours).toEqual(nodes);
    const apis = { auth: authApi, agents: agentsApi, joins: joinsApi, adds: addsApi, values: valuesApi, status: statusApi, push: pushApi, sessions: sessionsApi, projects: projectsApi, files: filesApi };
    // Addresses only, which the page asks for itself.
    const urls = ["files.fileUrl", "files.zipUrl", "files.blobUrl"];
    const all = Object.entries(apis).flatMap(([api, calls]) => Object.keys(calls).map((fn) => `${api}.${fn}`));
    expect(all.filter((fn) => !urls.includes(fn) && !(fn in ours))).toEqual([]);
    // Most of them have to work, or the two would only agree on their refusals.
    const refused = ["auth.approveAdminToken 401", "joins.yesOptions 404", "joins.yes 404", "joins.deny 404", "adds.line 409", "adds.answer 404", "adds.remove 404", "values.giveYes 400", "values.ownerCopies 404", "values.sendCopies 409", "values.takeBack 404", "status.stopMachine 409", "status.startMachine 409", "status.confirmGuard 404", "status.rejectGuard 404", "sessions.answerElicitation 409", "sessions.retry 409", "sessions.trustRequest 409", "sessions.trustSession 409", "sessions.cancelRequest 409", "auth.deleteWebSession 404"];
    expect(Object.entries(ours).flatMap(([fn, text]) => (/^\w+ \S+ [^2]/.test(text) ? [`${fn} ${text.split(" ")[2]}`] : []))).toEqual(refused);
    expect(ours.zip).toMatch(/^200 504b0304/);
    // Its own address is that of a hub with a certificate.
    expect(ours["auth.createSetupCode"]).toContain('"url":"https://my-workspace.example/setup#code=');
    expect(Object.values(ours).join()).not.toContain("http://my-workspace.example/");
    // What a browser writes or keeps open has the name that the hub gives every browser.
    expect(ours["files.entry"]).toContain('"deviceName":"Web"');
    expect(ours["files.locks"]).toContain('"name":"Web"');
  });

  it("runs on the stand-ins, not on Node", async () => {
    const own = await load<typeof import("../demo/node.ts")>("/demo/node.ts");
    expect(page.viewers).toHaveProperty("wss", expect.any(own.WebSocketServer));
    expect(page.state.blobs.values().next().value).toBeInstanceOf(own.Buffer);
  });

  it("says 404 to what it does not know, and asks nobody else", async () => {
    page.openHub();
    for (const path of ["/v1/nothing", "/dav/my-workspace/", "/sw.js", "https://example.com/v1/status/more"]) {
      const res = await ask(page, path);
      expect([path, res.status, ((await res.json()) as { error: { code: string } }).error.code]).toEqual([path, 404, "not_found"]);
    }
  });

  it("answers after 60 to 200 ms, and not at all when the app no longer wants it", async () => {
    page.openHub();
    const done = vi.fn();
    void page.answer("/v1/status", {}).then(done);
    await vi.advanceTimersByTimeAsync(59);
    expect(done).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(141);
    await vi.waitFor(() => expect(done).toHaveBeenCalled());
    const stop = new AbortController();
    const late = expect(page.answer("/v1/status", { signal: stop.signal })).rejects.toThrow(/abort/i);
    stop.abort();
    await vi.advanceTimersByTimeAsync(200);
    await late;
  });

  it("has the groups of routes of server.ts, in its order", () => {
    const groups = (file: string) => [...readFileSync(`${import.meta.dirname}/../${file}`, "utf8").matchAll(/^\s+(\w+Routes\(.*\))/gm)].map((m) => m[1]);
    expect(groups("demo/hub.ts")).toEqual(groups("e2e/mock/server.ts"));
    expect(groups("demo/hub.ts").length).toBeGreaterThan(5);
  });
});
