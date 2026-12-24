// `init`, `--recover` and `uninstall` beside an add (machine.md §6.7): they know the server that was added.
import { expect, it } from "vitest";
import { HOME, World } from "../helpers/world.ts";

const STATE = `${HOME}/.lunafold/setup-state.json`;
const SERVER = "sam@build-box";

/** A computer whose hub was made without a server. */
async function withoutServer(): Promise<World> {
  const w = new World();
  await w.init(["--machine", "none"]);
  expect(w.sshScripts).toEqual([]);
  return w;
}
/** What an add leaves: its record, and the server in the hub. */
function added(w: World): void {
  const own = { mode: "ssh", host: SERVER, image: w.digests.image.reference, signIn: "confirmed", onlineAt: w.t };
  const state = w.state() as { done: object };
  w.fs.writeSync(STATE, JSON.stringify({ ...state, machine: { provider: "own", name: "Build box 2" }, own, done: { ...state.done, machineSecrets: w.t } }), 0o600);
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

it("--recover brings the server that was added back, under its name", async () => {
  const w = await withoutServer();
  added(w);
  await w.init(["--recover"]);
  expect(w.sshScripts.map((s) => s.host)).toEqual([SERVER]);
  expect(w.sshScripts[0]?.script).toContain("LUNAFOLD_ENROLL_CODE=lfe_");
  expect(record(w)).toMatchObject({ machine: { provider: "own", name: "Build box 2" }, own: { host: SERVER } });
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
