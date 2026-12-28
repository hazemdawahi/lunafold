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
const inHub = (w: World, deviceId: string, name: string) => void w.deployment()?.devices.push({ deviceId, kind: "machine", name, primary: false, token: `lfd_${deviceId}`, revoked: false });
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
  expect(said).toContain("To use gpu-box again, remove it on your dashboard, then add it: `npx lunafold add user@server`.");
});

it("--recover --own-host is the owner's word, also for another server than the one he removed", async () => {
  const w = await withoutServer();
  anotherOne(w);
  await w.init(["--recover", "--own-host", "sam@new-box"]);
  expect(w.sshScripts.map((s) => s.host)).toEqual(["sam@new-box"]);
  expect((record(w).own as { deviceId?: string }).deviceId, "the one that is there now").toBe("dev_second");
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
