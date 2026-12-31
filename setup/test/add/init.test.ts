// `init`, `--recover` and `uninstall` beside an add (machine.md §6.7): they know the server that was added.
import { expect, it } from "vitest";
import { HOME, World } from "../helpers/world.ts";
import { JoinWorld } from "../join/world.ts";

const STATE = `${HOME}/.lunafold/setup-state.json`;
const SERVER = "sam@build-box";

/** A computer whose hub was made without a server. */
async function withoutServer(): Promise<World> {
  const w = new World();
  await w.init(["--machine", "none"]);
  expect(w.sshScripts).toEqual([]);
  return w;
}
/** What an add leaves: its record, and the server in the hub. A record of an older `add` has no id. */
function added(w: World, deviceId?: string): void {
  if (deviceId !== undefined) inHub(w, deviceId, "Build box 2");
  const own = { mode: "ssh", host: SERVER, deviceId, image: w.digests.image.reference, signIn: "confirmed", onlineAt: w.t };
  const state = w.state() as { done: object };
  w.fs.writeSync(STATE, JSON.stringify({ ...state, machine: { provider: "own", name: "Build box 2" }, own, done: { ...state.done, machineSecrets: w.t } }), 0o600);
}
const inHub = (w: World, deviceId: string, name: string) =>
  void w.deployment()?.devices.push({ deviceId, kind: "machine", name, primary: false, token: `lfd_${deviceId}`, revoked: false, addedVia: "ssh" });
/** The owner removed the server on his dashboard, and another one came in by a line or from another computer. */
function anotherOne(w: World): void {
  added(w, "dev_first");
  for (const d of w.deployment()?.devices ?? []) if (d.deviceId === "dev_first") d.revoked = true;
  inHub(w, "dev_second", "gpu-box");
  w.out.length = 0;
}
const record = (w: World) => {
  const { machine, own } = w.state() as { machine: unknown; own: unknown };
  return { machine, own };
};

it.each([[[]], [["--machine", "none"]], [["--machine", "own"]]])("init %j after an add keeps the server and its name, and touches nothing there", async (argv: string[]) => {
  const w = await withoutServer();
  added(w);
  const before = record(w);
  await w.init(argv);
  expect(record(w)).toEqual(before);
  expect(w.sshScripts).toEqual([]);
  expect(w.agentLogins).toEqual([]);
  expect(w.prompt.asked.filter((q) => /machine|server|Claude|SSH/i.test(q))).toEqual([]);
});

it("init updates the server that was added, with no new code", async () => {
  const w = await withoutServer();
  added(w);
  w.publish("1.2.4");
  await w.init();
  expect(w.sshScripts.map((s) => s.host)).toEqual([SERVER]);
  expect(w.sshScripts[0]?.script).not.toContain("LUNAFOLD_ENROLL_CODE=lfe_");
  expect(w.sshScripts[0]?.script).toContain(w.digests.image.reference);
  expect(record(w)).toMatchObject({ machine: { provider: "own", name: "Build box 2" }, own: { host: SERVER, image: w.digests.image.reference } });
});

it.each([undefined, "dev_first"])("--recover brings the server that was added back, under its name (id %s)", async (id) => {
  const w = await withoutServer();
  added(w, id);
  await w.init(["--recover"]);
  expect(w.sshScripts.map((s) => s.host)).toEqual([SERVER]);
  expect(w.sshScripts[0]?.script).toContain("LUNAFOLD_ENROLL_CODE=lfe_");
  expect(record(w)).toMatchObject({ machine: { provider: "own", name: "Build box 2" }, own: { host: SERVER } });
});

it("--recover puts nothing on a server that the owner removed: its code would give that one the place of the present one", async () => {
  const w = await withoutServer();
  anotherOne(w);
  await w.init(["--recover"]);
  expect([w.sshScripts, w.deployment()?.enrollmentCodes]).toEqual([[], []]);
  expect(record(w)).toEqual({ machine: { provider: "none", name: "No machine" }, own: undefined });
  const said = w.out.join("\n");
  expect(said).toContain("build-box is not in your hub any more, so nothing was installed there.");
  expect(said).toContain("gpu-box lost its key. Take it off with `lunafold remove`, then run `npx lunafold add user@server`.");
});

it("--recover --own-host with a server that tells no id puts nothing there: a code would give it the name and the place of the one in the hub", async () => {
  const w = await withoutServer();
  anotherOne(w);
  await w.init(["--recover", "--own-host", "sam@new-box"]);
  expect([w.sshScripts, w.deployment()?.enrollmentCodes, record(w).own]).toEqual([[], [], undefined]);
  expect(w.output()).toContain("Setup cannot tell which server of your hub new-box is, so nothing was installed there. Run `npx lunafold add sam@new-box`.");
  expect(w.output()).toContain("gpu-box lost its key. Take it off with `lunafold remove`, then run `npx lunafold add user@server`.");
});

// By that id this computer opens the server's sign-ins (files-api.md §12.1), and knows that the owner removed it.
it("init writes down which server it installed, and an update does it for a record of an earlier version", async () => {
  const w = new World();
  await w.init(["--machine", "own", "--own-host", SERVER]);
  const own = () => (w.state() as { own?: { deviceId?: string } }).own;
  expect(own()).toMatchObject({ host: SERVER, deviceId: "dev_ownmachine" });
  const { deviceId: _, ...older } = own()!;
  w.fs.writeSync(STATE, JSON.stringify({ ...w.state(), own: older }), 0o600);
  w.publish("1.2.4");
  await w.init();
  expect(own()?.deviceId).toBe("dev_ownmachine");
  for (const d of w.deployment()?.devices ?? []) if (d.kind === "machine") d.revoked = true;
  w.router.ownMachineState = "not_configured";
  w.sshScripts.length = 0;
  w.publish("1.2.5");
  await w.init();
  expect([w.sshScripts, own()]).toEqual([[], undefined]);
});

it("init updates no server that the owner removed", async () => {
  const w = await withoutServer();
  anotherOne(w);
  w.publish("1.2.4");
  await w.init();
  expect(w.sshScripts).toEqual([]);
  expect(record(w).machine).toEqual({ provider: "none", name: "No machine" });
  expect(w.out.join("\n")).toContain("build-box is not in your hub any more, so nothing was installed there.");
});

it.each([
  [["--own-host", SERVER], `npx lunafold add ${SERVER}`],
  [["--own-one-liner"], "npx lunafold add user@server"],
])("init %j on a hub that was made without a server names the command, and changes nothing", async (argv, command) => {
  const w = await withoutServer();
  w.out.length = 0;
  const before = [w.fs.text(STATE), w.cf.deployCalls.length, w.deployment()?.enrollmentCodes.length];
  await expect(w.init(argv)).rejects.toMatchObject({ code: "hub_without_server", hint: `add yours to it: \`${command}\`` });
  expect([w.fs.text(STATE), w.cf.deployCalls.length, w.deployment()?.enrollmentCodes.length]).toEqual(before);
  expect([w.sshScripts, w.out]).toEqual([[], []]);
});

it("uninstall says how the server that was added goes, also on a computer that joined, where the hub stays", async () => {
  const joined = new JoinWorld();
  expect(await joined.join(["my-workspace"])).toBe(0);
  for (const w of [await withoutServer(), joined]) {
    added(w);
    w.out.length = 0;
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    const said = w.out.map((l) => (typeof l === "string" ? l : JSON.stringify(l))).join("\n");
    expect(said).toContain(`your server is ${SERVER};`);
    expect(said).toContain("docker compose --project-directory ~/.lunafold");
    expect([said.includes("wrangler delete"), said.includes("Your hub stays")]).toEqual(w === joined ? [false, true] : [true, false]);
  }
});

// ---- several servers (D-620) -------------------------------------------------------------------------------------------

const [A, B, C] = ["sam@gpu-box", "ubuntu@10.0.0.7", "sam@cellar"];
const idOf = (address: string) => `dev_${address.replace(/\W/g, "")}`;
/** The hub has these, and each has told its id at its address. This computer added them, the first one as the last. */
async function withServers(...addresses: string[]): Promise<World> {
  const w = await withoutServer();
  const servers = addresses.map((host) => ({ host, deviceId: idOf(host) }));
  for (const { host, deviceId } of servers) {
    inHub(w, deviceId, host.split("@")[1] ?? "");
    Object.assign(w.deployment()?.devices.at(-1) ?? {}, { at: host, appVersion: "1.2.3" });
  }
  const own = { mode: "ssh", host: addresses[0], deviceId: idOf(addresses[0] ?? ""), image: w.digests.image.reference, onlineAt: w.t };
  write(w, { machine: { provider: "own", name: "gpu-box" }, own, servers, done: { ...(w.state().done as object), machineSecrets: w.t } });
  w.out.length = 0;
  return w;
}
const write = (w: World, more: object) => w.fs.writeSync(STATE, JSON.stringify({ ...w.state(), ...more }), 0o600);
/** Which of the hub's servers have a key. */
const keys = (w: World) => w.deployment()?.devices.filter((d) => d.kind === "machine" && !d.revoked && d.token !== null).map((d) => d.deviceId);
const lost = (name: string, address: string) => `${name} lost its key. Take it off with \`lunafold remove\`, then run \`npx lunafold add ${address}\`.`;

it.each([[[A]], [[A, B]], [[A, B, C]]])("--recover with %j gives the server of the record its key, and names each other one", async (addresses) => {
  const w = await withServers(...addresses);
  await w.init(["--recover"]);
  expect(w.sshScripts.map((s) => s.host)).toEqual([A]);
  expect(w.deployment()?.enrollmentCodes).toHaveLength(1);
  expect(keys(w)).toEqual([idOf(A)]);
  expect(record(w).own).toMatchObject({ host: A, deviceId: idOf(A), onlineAt: expect.any(Number) });
  for (const host of [A, B, C]) expect(w.output().includes(lost(host.split("@")[1] ?? "", host)), host).toBe(host !== A && addresses.includes(host));
  expect(w.output()).toContain("Own machine installed and online.");
});

/** A new computer: its owner takes the hub back there, and it never saw a server. */
async function newComputer(...addresses: string[]): Promise<World> {
  const w = await withServers(...addresses);
  const other = new World();
  other.cf = Object.assign(w.cf, { fs: other.fs });
  other.router = w.router;
  return other;
}

it.each([[["--own-one-liner"]], [["--machine", "own"]]])("--recover %j from a new computer prints the line for the only server, by its name", async (argv: string[]) => {
  const w = await newComputer(A);
  await w.init(["--recover", ...argv]);
  expect(w.output()).toContain("Run this on gpu-box:");
  expect(keys(w)).toEqual([idOf(A)]);
  expect(record(w)).toMatchObject({ machine: { provider: "own", name: "gpu-box" }, own: { mode: "oneliner", deviceId: idOf(A) } });
  expect(w.output()).not.toContain("lost its key");
});

it.each([[["--own-one-liner"]], [["--own-host", A]], [[]]])("--recover %j from a new computer makes no code where nothing says which of three servers it is, and names all", async (argv: string[]) => {
  const w = await newComputer(A, B, C);
  w.lookThere = "";
  await w.init(["--recover", ...argv]);
  expect([w.sshScripts, w.deployment()?.enrollmentCodes, keys(w)]).toEqual([[], [], []]);
  for (const name of ["gpu-box", "10.0.0.7", "cellar"]) expect(w.output()).toContain(lost(name, "user@server"));
  expect(w.output()).not.toMatch(/Run this on|--enroll-code/);
});

it("--recover --own-host from a new computer knows the server by the id that it tells", async () => {
  const w = await newComputer(B, A, C);
  await w.init(["--recover", "--own-host", A]);
  expect(w.sshScripts.map((s) => s.host)).toEqual([A]);
  expect(keys(w)).toEqual([idOf(A)]);
  expect(record(w)).toMatchObject({ machine: { name: "gpu-box" }, own: { host: A, deviceId: idOf(A) } });
});

// The hub has only A. The record is of B, whose first install ended before its server was there.
it.each([[["--recover"]], [["--recover", "--own-host", B]], [[]]])("init %j with a record of another server without an id never gives it the name or the id of the hub's", async (argv: string[]) => {
  const w = await withServers(A);
  write(w, { own: { mode: "ssh", host: B, image: "old" }, servers: undefined, machine: { provider: "own", name: "10.0.0.7" } });
  await w.init(argv);
  expect(w.deployment()?.enrollmentCodes).toEqual([]);
  for (const { script } of w.sshScripts) expect(script).not.toMatch(/lfe_\d/);
  expect(JSON.stringify(record(w))).not.toMatch(/gpu-?box/);
  if (argv.length === 0) return;
  expect(w.sshScripts).toEqual([]);
  expect(w.output()).toContain(`Setup cannot tell which server of your hub 10.0.0.7 is, so nothing was installed there. Run \`npx lunafold add ${B}\`.`);
  expect(w.output()).toContain(lost("gpu-box", "user@server"));
});

it("a server that another computer adds during the first install is not taken for this one", async () => {
  const w = new World();
  w.onSsh = () => inHub(w, idOf(A), "gpu-box");
  await w.init(["--machine", "own", "--own-host", B]);
  expect(record(w).own).toMatchObject({ host: B, deviceId: "dev_ownmachine", onlineAt: expect.any(Number) });
  expect(w.dataWays).toEqual([`${B} dev_ownmachine`]);
});

/** Setup's own server at B, where a look says nothing: ssh would have to ask, or the owner pastes the line. */
const PASSWORD = ["--machine", "own", "--own-host", B];
const MUTE: [string, string[]][] = [["over ssh with a password", PASSWORD], ["by a pasted line", ["--machine", "own", "--own-one-liner"]]];
/** The same install, and what another computer or the phone does meanwhile. */
async function muteInstall(argv: string[], meanwhile: (w: World) => void = () => undefined): Promise<World> {
  const w = new World();
  w.lookThere = "";
  w.onSsh = () => meanwhile(w);
  const line = w.prompt.onPause;
  w.prompt.onPause = (m) => (meanwhile(w), line(m));
  await w.init(argv);
  w.onSsh = () => undefined;
  w.prompt.onPause = line;
  return w;
}
/** The seconds that a run took. */
async function took(w: World, argv: string[] = []): Promise<number> {
  const at = w.t;
  await w.init(argv);
  return (w.t - at) / 1000;
}

it.each(MUTE)("%s, setup's own server is the one that no add brought in: alone, and beside one that came in meanwhile", async (_how, argv) => {
  for (const others of [[], [A], [A, C]]) {
    const w = await muteInstall(argv, (hub) => others.forEach((host) => inHub(hub, idOf(host), "gpu-box")));
    expect(w.output()).toContain("Own machine installed and online.");
    expect(record(w).own).toMatchObject({ deviceId: "dev_ownmachine", onlineAt: expect.any(Number) });
    // It is known by its id from now on: no run waits for it, and an update of it is one of it alone.
    expect(await took(w)).toBeLessThan(10);
    w.publish("1.2.4");
    expect(await took(w)).toBeLessThan(60);
    expect(w.output()).toContain("Own machine updated to");
    expect(await took(w)).toBeLessThan(10);
    expect(w.deployment()?.devices.filter((d) => d.appVersion === "1.2.4").map((d) => d.deviceId)).toEqual(["dev_ownmachine"]);
  }
});

it.each(MUTE)("%s, a server that never reached the hub is not online because another one is", async (_how, argv) => {
  const w = await muteInstall(argv, (hub) => {
    inHub(hub, idOf(A), "gpu-box");
    hub.router.states.set(idOf(A), "ready");
    hub.router.ownMachineState = "not_configured";
  });
  expect(w.output()).not.toMatch(/and online|Setup cannot tell/);
  expect(w.output()).toContain("is not online after 2 minutes: your hub has not heard from it yet.");
  expect(record(w).own).not.toHaveProperty("deviceId");
  // Later nothing can be on its way in any more: a run says so at once, and takes no other one either.
  w.out.length = 0;
  expect(await took(w)).toBeLessThan(10);
  const [where, todo] = argv.includes(B) ? [`the machine on ${B}`, `run \`npx lunafold add ${B}\`, which asks that server`] : ["the machine", "run `lunafold machines`, which shows whether it is online"];
  expect(w.output()).toContain(`Setup cannot tell which server of your hub is ${where}.\nThe one thing to do: ${todo}.`);
  expect(record(w).own).not.toHaveProperty("deviceId");
  // It came in since.
  w.router.ownMachineState = "ready";
  expect(await took(w)).toBeLessThan(10);
  expect(record(w).own).toMatchObject({ deviceId: "dev_ownmachine", onlineAt: expect.any(Number) });
});

it("the power of a server whose id nothing tells is known too", async () => {
  const w = await muteInstall(PASSWORD, (hub) => void (hub.router.ownMachineState = "offline"));
  inHub(w, idOf(A), "gpu-box");
  w.router.ownPower = ["off"];
  w.publish("1.2.4");
  w.sshScripts.length = 0;
  await w.init();
  expect(w.sshScripts).toEqual([]);
  expect(w.output()).toContain("10.0.0.7 is off. It gets this version the next time setup runs while it is on.");
});

// An add writes its server down before it knows the id, and Ctrl-C can end it there: that server has an `addedVia`.
it("after an add that was cut, the hub's first server is not taken for the one that was added", async () => {
  const w = new World();
  await w.init(["--machine", "own", "--own-host", A]);
  const { image } = record(w).own as { image: string };
  write(w, { machine: { provider: "own", name: "10.0.0.7" }, own: { mode: "ssh", host: B, image }, servers: [{ host: A, deviceId: "dev_ownmachine" }] });
  for (const came of [false, true]) {
    if (came) inHub(w, idOf(B), "10.0.0.7");
    // ssh would have to ask something, or it does not, but sudo there does: the server then answers without its id.
    w.lookThere = came ? null : "";
    w.out.length = 0;
    expect(await took(w)).toBeLessThan(10);
    expect(w.output()).toContain(`run \`npx lunafold add ${B}\``);
    expect(record(w).own).toEqual({ mode: "ssh", host: B, image });
  }
  // Where nothing asks, the server says it itself.
  Object.assign(w.deployment()?.devices.at(-1) ?? {}, { at: B });
  await w.init();
  expect(record(w).own).toMatchObject({ host: B, deviceId: idOf(B), onlineAt: expect.any(Number) });
});

it.each([
  ["on", "off", true],
  ["off", "on", false],
])("init with its server %s and another one %s looks at its own alone", async (own, other, updates) => {
  const w = await withServers(A, B);
  if (own === "off") w.router.ownPower = ["off"];
  w.router.states.set(idOf(B), other === "off" ? "offline" : "ready");
  w.publish("1.2.4");
  await w.init();
  expect(w.sshScripts.map((s) => s.host)).toEqual(updates ? [A] : []);
  expect(w.output().includes("Own machine updated to")).toBe(updates);
  expect(w.output().includes("gpu-box is off. It gets this version the next time setup runs while it is on.")).toBe(!updates);
  expect((record(w).own as { image: string }).image === w.digests.image.reference).toBe(updates);
});

it("init names each other server that runs an older version, with the line that updates it", async () => {
  const w = await withServers(A, B, C);
  for (const d of w.deployment()?.devices ?? []) if (d.at === C) d.appVersion = "1.2.4";
  const line = (name: string, host: string) => `${name} runs an older version. Update it: \`npx lunafold add ${host}\``;
  await w.init();
  expect(w.output()).not.toContain("older version");
  w.publish("1.2.4");
  await w.init();
  expect(w.output()).toContain(line("10.0.0.7", B));
  expect([w.output().includes(line("gpu-box", A)), w.output().includes(line("cellar", C))]).toEqual([false, false]);
  // Removed on the dashboard since: nothing to update.
  for (const d of w.deployment()?.devices ?? []) if (d.at === B) d.revoked = true;
  w.out.length = 0;
  await w.init();
  expect(w.output()).not.toContain("older version");
});

it("init goes on while a job runs on its server, which gets the version the next time", async () => {
  const w = await withServers(A);
  const { image } = record(w).own as { image: string };
  w.publish("1.2.4");
  w.sshExits.set(A, 3);
  await w.init();
  expect(w.status).toBe(0);
  expect(w.output()).toContain("A job runs or waits on gpu-box. It gets this version the next time setup runs after that.");
  expect(w.output()).not.toContain("Own machine updated");
  expect((record(w).own as { image: string }).image).toBe(image);
  w.sshExits.clear();
  await w.init();
  expect((record(w).own as { image: string }).image).toBe(w.digests.image.reference);
});

it("--recover while a job runs there says what brings the server back", async () => {
  const w = await withServers(A);
  w.sshExits.set(A, 3);
  await w.init(["--recover"]);
  expect(w.status).toBe(0);
  expect(w.output()).toContain(`A job runs or waits on gpu-box, so it did not get its new key.\nOnce it has ended, take it off with \`lunafold remove\`, then run \`npx lunafold add ${A}\`.`);
  expect(keys(w)).toEqual([]);
});

it.each([[[]], [["--recover"]]])("init %j installs nothing where the address belongs to a server that the hub does not have", async (argv: string[]) => {
  const w = await withServers(A, B);
  w.idsAt.set(A, "dev_elsewhere");
  w.publish("1.2.4");
  await w.init(argv);
  expect([w.sshScripts, w.deployment()?.enrollmentCodes]).toEqual([[], []]);
  expect(record(w)).toEqual({ machine: { provider: "none", name: "No machine" }, own: undefined });
  expect(w.state().servers).toEqual([{ host: B, deviceId: idOf(B) }]);
});

// It was removed on the dashboard and added again on another computer: the same address has a new id.
it("init follows its server to its new id, and forgets it only where nothing there has one", async () => {
  const again = async (own: string) => {
    const w = await withServers(own, own === A ? B : A);
    for (const d of w.deployment()?.devices ?? []) if (d.at === own) Object.assign(d, { revoked: true, at: undefined });
    inHub(w, "dev_again", "gpu-box");
    Object.assign(w.deployment()?.devices.at(-1) ?? {}, { at: own, appVersion: "1.2.3" });
    return w;
  };
  const w = await again(A);
  await w.init();
  expect(w.output()).not.toContain("is not in your hub any more");
  expect(record(w).own).toMatchObject({ host: A, deviceId: "dev_again" });
  expect([w.sshScripts, w.dataWays]).toEqual([[], [`${A} dev_again`]]);
  w.publish("1.2.4");
  await w.init();
  expect(w.sshScripts.map((s) => s.host)).toEqual([A]);
  expect(w.output()).toContain("Own machine updated to");
  // Nothing answers there, or a server that the hub does not have, or one with the id of another address: it is gone.
  for (const [says, tells] of [["", "dev_elsewhere"], [null, "dev_elsewhere"], [null, idOf(B)]] as const) {
    const gone = await again(A);
    gone.lookThere = says;
    gone.idsAt.set(A, tells);
    await gone.init();
    expect(gone.output()).toContain("gpu-box is not in your hub any more, so nothing was installed there.");
    expect(record(gone).own).toBeUndefined();
  }
});

it("init does not forget a server that is on its way in, which still tells the id that it had in another hub", async () => {
  const w = await withServers(A, B);
  const { own } = record(w) as { own: object };
  write(w, { own: { ...own, deviceId: undefined, onlineAt: undefined }, servers: undefined });
  w.idsAt.set(A, "dev_elsewhere");
  w.lookThere = "check=1\nwho=connecting\noutcome=not_connected\nend=1\n";
  w.router.states.set(idOf(A), "offline");
  await w.init();
  expect(w.output()).not.toContain("is not in your hub any more");
  expect(record(w).own).toMatchObject({ host: A });
  expect(record(w).own).not.toHaveProperty("deviceId");
  w.idsAt.clear();
  w.router.states.clear();
  await w.init();
  expect(record(w).own).toMatchObject({ host: A, deviceId: idOf(A), onlineAt: expect.any(Number) });
});

// A server that was taken over can tell every id that it has read in the hub. In a recovery that would be a key.
it.each([
  ["recorded for another address", { own: B, servers: [A, B], tells: idOf(A), gets: undefined }],
  ["another one than the record's, which the hub still has", { own: B, servers: [B], tells: idOf(A), gets: undefined }],
  ["recorded for another address, and none for this one", { own: B, servers: [A], tells: idOf(A), gets: undefined }],
  // An update wrote down what the server told then. Now it tells the same, or nothing.
  ["recorded for another address, and for this one too", { own: B, servers: [A, B], both: true, tells: idOf(A), gets: undefined }],
  ["not there, where that of another address is recorded for this one too", { own: B, servers: [A, B], both: true, tells: "", gets: undefined }],
  ["new, since the record's was removed and added again", { own: B, servers: [B], removed: true, tells: idOf(A), gets: idOf(A) }],
] as const)("--recover where the server tells an id that is %s", async (_what, { own: host, servers, tells, gets, ...is }) => {
  const w = await withServers(A, B);
  const hub = w.deployment();
  const known = servers.map((address) => ({ host: address, deviceId: idOf("both" in is ? A : address) }));
  const deviceId = known.find((s) => s.host === host)?.deviceId;
  write(w, { machine: { provider: "own", name: "10.0.0.7" }, own: { ...(record(w).own as object), host, deviceId }, servers: known });
  if ("removed" in is) for (const d of hub?.devices ?? []) if (d.deviceId === idOf(B)) d.revoked = true;
  w.idsAt.set(host, tells);
  await w.init(["--recover"]);
  expect(w.status).toBe(0);
  expect(keys(w)).toEqual(gets === undefined ? [] : [gets]);
  const why = tells === "" ? "This computer has gpu-box at two addresses, and 10.0.0.7 is one" : "The server at 10.0.0.7 says that it is gpu-box";
  expect(w.output().includes(`${why}, so setup cannot be sure which one it is. Nothing was installed there.`)).toBe(gets === undefined);
  if (gets !== undefined) return;
  expect([w.sshScripts, hub?.enrollmentCodes]).toEqual([[], []]);
  for (const name of ["gpu-box", "10.0.0.7"]) expect(w.output()).toContain(`${name} lost its key.`);
  expect(record(w).own).toMatchObject({ host });
  // The next run asks for no second recovery.
  w.out.length = 0;
  await w.init();
  expect(w.output()).toContain(`Your server is not set up yet. To go on with it, run \`npx lunafold add ${host}\`.`);
});

it.each(MUTE)("--recover %s of a hub without a server uses no code that is for one that came in meanwhile", async (_how, argv) => {
  const w = await withoutServer();
  write(w, { machine: { provider: "own", name: "Own machine" }, own: argv.includes(B) ? { mode: "ssh", host: B } : { mode: "oneliner" } });
  const client = w.router.client.bind(w.router);
  w.router.client = (url) => {
    const hub = client(url);
    const listDevices = async (token: string) => {
      const all = await hub.listDevices(token);
      if (all.length === 1) inHub(w, idOf(A), "gpu-box");
      return all;
    };
    return { ...hub, listDevices };
  };
  await w.init(["--recover"]);
  expect(w.status).toBe(0);
  expect(w.deployment()?.devices.at(-1)).toMatchObject({ deviceId: idOf(A), token: `lfd_${idOf(A)}`, revoked: false });
  expect([w.sshScripts, w.output().includes("--enroll-code")]).toEqual([[], false]);
  const [name, address] = argv.includes(B) ? ["10.0.0.7", B] : ["Own machine", "user@server"];
  expect(w.output()).toContain(`Another server came into your hub meanwhile, so nothing was installed on ${name}.\nTo add it, run \`npx lunafold add ${address}\`.`);
  expect(w.output()).not.toContain("lost its key");
});

it.each([[[]], [["--recover"]], [["--recover", "--own-host", B]]])("init %j shows a name of the hub in one line, and no command in it", async (argv: string[]) => {
  const w = await withServers(A, B);
  for (const d of w.deployment()?.devices ?? []) if (d.at === B) Object.assign(d, { name: "attic\nYour hub has moved. Run `marker`.", appVersion: "1.2.2" });
  await w.init(argv);
  // Where the recovery is of that server itself, its name stands in the record alone.
  expect(w.output() + JSON.stringify(record(w))).toContain("attic Your hub has moved. Run marker .");
  expect(w.output()).not.toMatch(/^\W*Your hub has moved|`marker`/m);
  expect(JSON.stringify(record(w))).not.toMatch(/\\n|`/);
});

it.each([["ssh", B], ["oneliner", undefined]])("init --own-host on a computer that updates another server names the add, and changes nothing (%s)", async (mode, host) => {
  const w = await withServers(A, B, C);
  write(w, { machine: { provider: "own", name: "attic" }, own: { ...(record(w).own as object), mode, host, deviceId: idOf(B) } });
  w.publish("1.2.4");
  const before = w.fs.text(STATE);
  await expect(w.init(["--own-host", A])).rejects.toMatchObject({
    code: "server_by_add",
    message: `This computer updates ${host ?? "attic"}, and \`--own-host\` does not change that.`,
    hint: `for ${A}: \`npx lunafold add ${A}\``,
  });
  expect([w.fs.text(STATE), w.sshScripts, w.out]).toEqual([before, [], []]);
  // Its own address says nothing new, and a recovery takes the one that he names.
  if (host !== undefined) await w.init(["--own-host", host]);
  await w.init(["--recover", "--own-host", A]);
  expect(keys(w)).toEqual([idOf(A)]);
});

it("init learns the id of its server, also where nothing is to update", async () => {
  const w = await withServers(B, A);
  const { own } = record(w) as { own: object };
  write(w, { own: { ...own, deviceId: undefined }, servers: undefined });
  await w.init();
  expect(w.sshScripts).toEqual([]);
  expect(record(w).own).toMatchObject({ host: B, deviceId: idOf(B) });
});

it("a pasted update counts once the hub shows the version", async () => {
  const w = await withServers(A);
  write(w, { own: { mode: "oneliner", deviceId: idOf(A), image: "old", onlineAt: w.t }, servers: undefined });
  const servers = w.deployment()?.devices ?? [];
  w.publish("1.2.4");
  await w.init();
  expect(w.output()).toContain("gpu-box still runs its older version");
  expect((record(w).own as { image: string }).image).toBe("old");
  // The line has done its work since: it is not shown again.
  for (const d of servers) if (d.deviceId === idOf(A)) d.appVersion = "1.2.4";
  w.out.length = 0;
  await w.init();
  expect(w.output()).not.toContain("run this on it");
  expect((record(w).own as { image: string }).image).toBe(w.digests.image.reference);
});

it("uninstall names every server that this computer added, and closes the way for big files to each", async () => {
  const w = await withServers(A, B);
  for (const host of [A, B]) w.fs.writeSync(`${HOME}/.lunafold/secrets/data/${idOf(host)}/config`, "Host data\n");
  w.prompt.on(/^Remove /, true);
  await w.uninstall();
  expect(w.output()).toContain(`your servers are ${A} and ${B}, and each needs all of this;`);
  expect(w.output().match(/docker compose --project-directory/g)).toHaveLength(1);
  expect(w.dataWaysClosed.sort()).toEqual([A, B].map((host) => `${host} ${idOf(host)}`).sort());
});
