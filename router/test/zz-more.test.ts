// A reviewer's questions to the hub: what a server that the owner added can read of a project that he made private, and what a server
// that was removed still hears.
import { beforeAll, describe, expect, it } from "vitest";
import type { MachineList, Signed } from "../../contracts/ts/src/index.ts";
import { bootstrap, call, device, fails, key, ok, ORIGIN, type Deployment, type Json, type Who } from "./helpers/client.ts";
import { Chain, newCode, newMachine, type M } from "./helpers/lists.ts";
import { fileOf } from "./helpers/signed-changes.ts";
import { newId } from "../src/lib/ids.ts";

const HOST = new URL(ORIGIN).host;
let dep: Deployment;
let chain: Chain;
let mac: M;
let old: M;
let late: M;
let who: Who;
let space = "";
let at = Date.now();

const take = async (s: Signed): Promise<void> => {
  await ok(call("PUT", `/v1/trust/${s.list}`, who, s), 204);
  chain.lists.push(s);
};
const ask = async (m: M, list = chain.last.list): Promise<Response> => {
  const text = JSON.stringify({ host: HOST, at: (at = Math.max(at + 1, Date.now())), nonce: "AAAAAAAAAAAAAAAAAAAAAA" });
  return call("POST", "/v1/trust/token", { ip: "192.0.2.77" }, await chain.sign("token", list, text, m));
};
const seen = (what: string, v: unknown) => console.log(`SEEN ${what}: ${JSON.stringify(v)}`);

beforeAll(async () => {
  dep = await bootstrap("none");
  who = { token: dep.laptop.token };
  space = dep.space.spaceId;
  const changes = [await fileOf(who, "acme-offer/price.txt", "the price is nine"), await fileOf(who, "work/a.txt", "a")];
  await ok(call("POST", `/v1/ns/${space}/commit`, who, { idempotencyKey: key(1), changes, options: { autoParents: true } }));
  const { asOfSeq } = await ok(call("GET", `/v1/ns/${space}/index`, who));
  await ok(call("PUT", `/v1/ns/${space}/keep/${newId("kep_")}`, who, { path: "acme-offer", seenSeq: asOfSeq }));
  chain = new Chain(dep.deploymentId, [{ id: space, name: "Files" }], await newCode());
  mac = await newMachine("computer", "MacBook Air", dep.laptop.device.deviceId);
  old = await newMachine("server", "old-box");
  await take(await chain.first(mac));
  await take(await chain.next(mac, "yes", (l: MachineList) => void l.machines.push(old.line)));
});

describe("a server that is added after the click", () => {
  it("reads nothing of the private project, and does not hear its name", async () => {
    late = await newMachine("server", "late-box");
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(late.line)));
    const token = (await ok(await ask(late), 201)).token as string;
    const as = { token };
    const index = await ok(call("GET", `/v1/ns/${space}/index`, as));
    const names = index.entries.map((e: Json) => e.path);
    const file = await call("GET", `/v1/ns/${space}/file?path=acme-offer/price.txt`, as);
    const text = await file.text();
    const projects = await ok(call("GET", "/v1/projects", as));
    const on = await device(token, "machine", { capabilities: ["keep_here", "jobs", "job_start"] });
    const status = await ok(call("GET", "/v1/status", as));
    seen("names in the index", names);
    seen("the private file", [file.status, text]);
    seen("GET /v1/projects", projects.kept);
    seen("welcome.kept", on.welcome.kept);
    seen("folder of status", status.folder);
    on.peer.close();
    expect.soft(names.filter((n: string) => n.startsWith("acme-offer"))).toEqual([]);
    expect.soft(text).not.toContain("the price is nine");
    expect.soft(JSON.stringify([projects, on.welcome])).not.toContain("acme-offer");
  });
});

describe("a server that was removed", () => {
  it("hears of its removal, and of nothing that came after it", async () => {
    const was = chain.last.list;
    await take(await chain.next(mac, "yes", (l) => void (l.machines = l.machines.filter((m) => m.id !== old.id))));
    const removal = chain.last.list;
    await take(await chain.next(mac, "yes", (l) => void (l.machines.find((m) => m.id === late.id)!.values = { only: [{ spaceId: space, root: "merger-with-acme" }] })));
    const newer = await newMachine("server", "secret-lab-box");
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(newer.line)));
    const e = await fails(await ask(old, was), 401, "unauthorized");
    const lists = e.details.lists as Signed[];
    seen("lists after the removal", { was, removal, given: lists.map((l) => l.list) });
    seen("what stands in the last one", JSON.parse(lists.at(-1)!.text).machines.map((m: Json) => [m.name, m.values]));
    expect.soft(lists.map((l) => l.list)).toEqual([removal]);
    expect.soft(JSON.stringify(lists)).not.toMatch(/merger-with-acme|secret-lab-box/);
  });
});

describe("a server that waits for the yes to the folder", () => {
  it("gets nothing of the folder, not even a name", async () => {
    const waits = await newMachine("server", "waits-box");
    const { files: _, ...line } = waits.line;
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(line)));
    const as = { token: (await ok(await ask(waits), 201)).token as string };
    seen("the index for a server without the yes", (await call("GET", `/v1/ns/${space}/index`, as)).status);
    const trust = await call("GET", "/v1/trust", as);
    const text = await trust.text();
    seen("GET /v1/trust without the yes", [trust.status, text.includes("merger-with-acme"), text.includes("secret-lab-box")]);
    expect.soft(text).not.toContain("merger-with-acme");
  });
});
