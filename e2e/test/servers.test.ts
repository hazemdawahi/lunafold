// Several servers of one owner (auth.md §3 and §3.1, files-api.md §14.1, D-614 to D-622), with the real hub, two real
// computers and real runners, and without sessions of our own, as people get it. Each server is its own: two come in at the
// same moment, one dies and comes back, one is removed, and what happens to it happens to no other one. The first server is
// a stand-in with a provider (provider-tools.ts), the others come in by the signed list (Stack.addServer).
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import type { DeploymentStatus } from "../../contracts/ts/src/index.ts";
import { requestJson } from "../src/http.ts";
import { runOnce, type Laptop, type Runner } from "../src/instances.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { brings } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack, type AddedServer } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const FIXTURES = fileURLToPath(new URL("fixtures/", import.meta.url));
const LONG_MS = 90_000;
const FOLDER = "shop";
const B = "build-box";
const C = "gpu-box";
/** Big files stand still for this long before a job may start, and not for two minutes (dataSettleMs). */
const QUIET = { LUNAFOLD_TEST_DATA_QUIET_MS: "3000", SHELL: "/bin/bash" };

if (gate.binaries === null) it.skip(`several servers wait for: ${gate.missing.join("; ")}`, () => {});

interface Row {
  deviceId: string;
  name: string;
  kind: string;
  state: string;
}

/** The token that a server has now, from its own disk. */
const tokenOf = (server: AddedServer): string => readFileSync(join(server.runner.data, "state", "device-token"), "utf8").trim();

describe.skipIf(gate.binaries === null)("several servers of one owner", () => {
  const t = ownServer(
    useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", ownServer: { provider: "aws" }, laptopRoom: true, laptopEnv: QUIET, runnerEnv: QUIET })),
  );
  let desktop: Laptop;
  let b: AddedServer;
  let c: AddedServer;

  /** The servers of `lunafold machines --json` on a computer, by name, without the free disk: that moves between two looks. */
  const machines = async (on: Laptop): Promise<Record<string, Row>> => {
    const { machines: rows } = JSON.parse(await on.cliOk("machines", "--json")) as { machines: (Row & { diskFreeBytes?: number })[] };
    return Object.fromEntries(rows.filter((r) => r.kind === "machine").map(({ diskFreeBytes: _free, ...r }) => [r.name, r]));
  };
  const states = (what: string, want: Record<string, string>) =>
    waitFor(what, async (seen) => {
      const now = Object.fromEntries(Object.entries(await machines(t.parts().laptop)).map(([name, r]) => [name, r.state]));
      seen.value = now;
      return Object.keys(now).length === Object.keys(want).length && Object.entries(want).every(([name, state]) => now[name] === state) ? true : undefined;
    }, { timeoutMs: LONG_MS });
  const rootOf = (r: Runner): string => r.spaceRoot(t.parts().s.space.davName);
  const write = (root: string, name: string, text: string): void => {
    mkdirSync(join(root, FOLDER), { recursive: true });
    writeFileSync(join(root, FOLDER, name), text);
  };
  const has = (what: string, root: string, name: string, want: string) =>
    waitFor(what, (seen) => {
      const at = join(root, FOLDER, name);
      seen.value = existsSync(at) ? readFileSync(at, "utf8") : null;
      return seen.value === want ? true : undefined;
    }, { timeoutMs: LONG_MS });
  const status = async (): Promise<DeploymentStatus> => (await t.parts().phone.status()) as unknown as DeploymentStatus;

  it("two more come in at the same moment, from two computers, each with its own name and state", async () => {
    const { s, laptop, machineId } = t.parts();
    await t.ready();
    desktop = await s.addLaptop("e2e-desktop", { env: QUIET });
    [b, c] = await step("two adds at once", "auth.md §3.1: each add ends by itself", () => Promise.all([s.addServer(B), s.addServer(C, desktop)]));
    const online = { [MACHINE_NAME]: "online", [B]: "online", [C]: "online" };
    await states("all three are online", online);
    const rows = await machines(laptop);
    expect(rows[MACHINE_NAME]!.deviceId).toBe(machineId);
    // Which code a server came in with, and under which id, is what it says itself.
    expect([rows[B]!.deviceId, rows[C]!.deviceId]).toEqual([b.deviceId, c.deviceId]);
    expect(new Set([machineId, b.deviceId, c.deviceId]).size).toBe(3);
    expect(await machines(desktop), "the other computer shows the same").toEqual(rows);

    const now = await status();
    expect(now.machines!.map((m) => m.deviceId).sort()).toEqual([machineId, b.deviceId, c.deviceId].sort());
    expect(now.adds ?? [], "no add is left").toEqual([]);
    const own = await requestJson<DeploymentStatus>(`${s.router.url}/v1/status`, { headers: { authorization: `Bearer ${tokenOf(b)}` } });
    expect([own.body.machines, own.body.adds], "a server hears nothing of the others").toEqual([undefined, undefined]);
  }, 4 * LONG_MS);

  it("each has the computer's file, and the computer has a server's", async () => {
    const { s, laptop } = t.parts();
    write(laptop.spacePath, "one.txt", "from the laptop\n");
    await Promise.all([MACHINE_NAME, B, C].map((name) => brings(laptop, FOLDER, name))); // a first command there brings the folder
    await Promise.all([s.runner!, b.runner, c.runner].map((r, i) => has(`server ${i + 1} has the file`, rootOf(r), "one.txt", "from the laptop\n")));
    write(rootOf(b.runner), "two.txt", "from the build box\n");
    await has("the laptop has the server's file", laptop.spacePath, "two.txt", "from the build box\n");
    await has("and so has the third server", rootOf(c.runner), "two.txt", "from the build box\n");
  }, 4 * LONG_MS);

  it("one that dies is offline alone, and comes back as the same server", async () => {
    const { laptop } = t.parts();
    const id = b.deviceId;
    await b.kill();
    await states("only one is offline", { [MACHINE_NAME]: "online", [B]: "offline", [C]: "online" });
    write(laptop.spacePath, "away.txt", "while it was away\n");
    await has("the others go on", rootOf(c.runner), "away.txt", "while it was away\n");
    await sleep(3_000); // longer than the file takes to the others
    expect(existsSync(join(rootOf(b.runner), FOLDER, "away.txt"))).toBe(false);
    await b.start();
    await states("it is back", { [MACHINE_NAME]: "online", [B]: "online", [C]: "online" });
    expect((await machines(laptop))[B]!.deviceId).toBe(id);
    await has("it has what it missed", rootOf(b.runner), "away.txt", "while it was away\n");
  }, 5 * LONG_MS);

  it("a job goes to the server that he named, and to no other", async () => {
    const { s, laptop } = t.parts();
    const folder = join(laptop.spacePath, "backend");
    mkdirSync(folder);
    cpSync(join(FIXTURES, "tests.sh"), join(folder, "tests.sh"));
    writeFileSync(join(folder, "note.txt"), "committed\n");
    writeFileSync(join(folder, ".gitignore"), "results/\n");
    const git = (...args: string[]) => execFileSync("git", args, { cwd: folder, env: { PATH: process.env.PATH ?? "", HOME: laptop.home, GIT_CONFIG_NOSYSTEM: "1" } });
    git("init", "-q", "-b", "main");
    git("add", ".");
    git("-c", "user.name=E2E", "-c", "user.email=e2e@example.invalid", "commit", "-q", "-m", "one");

    const run = await runOnce(laptop.o.binaries.lunafold, ["run", B, "--", "sh", "tests.sh", "on-b", "2"], laptop.env(), "", folder);
    expect([run.code, run.stdout + run.stderr]).toEqual([0, expect.stringContaining(` on ${B}`)]);
    const log = (home: string, name: string): string => (existsSync(join(home, name)) ? readFileSync(join(home, name), "utf8") : "");
    await waitFor("the job ended there", (seen) => {
      seen.value = log(b.runner.home, "ends.log");
      return /^on-b \d+ 0$/m.test(seen.value as string) ? true : undefined;
    }, { timeoutMs: LONG_MS });
    expect(log(b.runner.home, "starts.log").match(/^on-b /gm), "it began once").toHaveLength(1);
    for (const home of [s.runner!.home, c.runner.home, laptop.home, desktop.home]) expect(log(home, "starts.log"), home).toBe("");
  }, 4 * LONG_MS);

  it("one that is removed is out at once, the others work on, and its name is free", async () => {
    const { s, laptop } = t.parts();
    const gone = b;
    const token = tokenOf(gone);
    await laptop.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", B);
    await states("two are left", { [MACHINE_NAME]: "online", [C]: "online" });
    await expect(requestJson(`${s.router.url}/v1/status`, { headers: { authorization: `Bearer ${token}` } })).rejects.toMatchObject({ status: 401 });
    // The hub closes its connection, and takes neither its token nor its old code: the runner asks nothing more.
    await gone.says("refused", LONG_MS);

    write(laptop.spacePath, "after.txt", "after the removal\n");
    await Promise.all([s.runner!, c.runner].map((r) => has("a server that stays has the next file", rootOf(r), "after.txt", "after the removal\n")));
    expect(existsSync(join(rootOf(gone.runner), FOLDER, "after.txt")), "and the removed one has not").toBe(false);

    b = await s.addServer(B);
    expect(b.deviceId).not.toBe(gone.deviceId);
    await states("a new one has its name", { [MACHINE_NAME]: "online", [B]: "online", [C]: "online" });
    expect((await machines(laptop))[B]!.deviceId).toBe(b.deviceId);
  }, 5 * LONG_MS);
});
