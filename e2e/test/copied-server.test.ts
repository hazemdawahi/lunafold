// Two servers from one disk (contracts/trust.md §17), as when somebody clones a machine at his cloud, with the real hub, daemon, command
// line and runners. The one that comes second hears that it is a copy, stops and waits, also while the other one is off. `add` gives it
// keys and a name of its own. Whichever of the two came first keeps its id, its keys and its files, and no text of either one is lost.
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { Runner } from "../src/instances.ts";
import { runs } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import { AddedServer, startStack } from "../src/stack.ts";
import { addsServer, says } from "../src/trust.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`the copied server waits for: ${gate.missing.join("; ")}`, () => {});

const SERVER = "gpu-box";
const SECRET = "value-of-the-owner";
const LONG_MS = 120_000;

describe.skipIf(gate.binaries === null)("two servers from one disk", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", list: true, laptopFolder: "dev", laptopRoom: true }));
  let first: AddedServer;

  const rootOf = (r: Runner): string => r.spaceRoot(stack().space.davName);
  const text = (root: string, path: string): string | null => (existsSync(join(root, path)) ? readFileSync(join(root, path), "utf8") : null);
  const write = (root: string, path: string, words: string): void => {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), words);
  };
  const has = (what: string, root: string, path: string, want: string): Promise<true> =>
    waitFor(what, (seen) => {
      seen.value = text(root, path)?.replaceAll(SECRET, "<value>");
      return text(root, path) === want ? true : undefined;
    }, { timeoutMs: LONG_MS });
  const keyOf = (s: AddedServer): string => readFileSync(join(s.runner.stateDir, "trust", "key"), "utf8");
  const whoOf = (s: AddedServer): string | undefined => {
    const said = text(s.runner.stateDir, "who");
    return said === null ? undefined : (JSON.parse(said) as { state: string }).state;
  };

  /** Another computer that starts from the disk of `of`, which is off. */
  const copyOf = (of: AddedServer, name: string): AddedServer => {
    const s = stack();
    const o = { ...of.runner.o, dir: join(s.runDir, name), logFile: join(s.logsDir, `runner-${name}.log`), env: { ...of.runner.o.env, LUNAFOLD_TEST_BOOT_ID: `the-system-of-${name}` } };
    const copy = new AddedServer(name, new Runner(o));
    cpSync(of.runner.data, copy.runner.data, { recursive: true, verbatimSymlinks: true, filter: (p) => !statSync(p, { throwIfNoEntry: false })?.isSocket() });
    // Two real servers have their folders at the same path, each on its own disk. Here the copy must not reach the first one's.
    const kept = join(copy.runner.stateDir, "values");
    for (const f of readdirSync(kept, { recursive: true, encoding: "utf8" }).filter((f) => f.endsWith(".json"))) {
      writeFileSync(join(kept, f), readFileSync(join(kept, f), "utf8").replaceAll(of.runner.data, copy.runner.data));
    }
    s.moreServers.push(copy);
    return copy;
  };
  /** Starts it and waits until the hub greeted it, now and not in its life before. */
  const comes = async (s: AddedServer): Promise<void> => {
    rmSync(join(s.runner.stateDir, "who"), { force: true });
    await s.start();
    await s.says("connected");
  };
  /** The second one of two hears it from the hub, says what to do, and ends. Docker starts it again, and then it waits. */
  const isTold = async (s: AddedServer): Promise<void> => {
    await s.start();
    await s.process!.wait();
    await s.start();
    await waitFor("it waits for its owner", (seen) => ((seen.value = whoOf(s)) === "waits" ? true : undefined), { timeoutMs: LONG_MS });
    expect(readFileSync(s.runner.o.logFile, "utf8")).toContain("Add this one anew on a computer with npx lunafold add");
  };
  const names = async (): Promise<string> => (await stack().laptop!.cli("machines")).stdout;

  it("the copy comes second: it waits, also while the first one is off, and comes in as a server of its own", async () => {
    const s = stack();
    const laptop = s.laptop!;
    write(laptop.spacePath, "plain/README.md", "plain\n");
    write(laptop.spacePath, "shop/.env", `TOKEN=${SECRET}\n`);
    write(laptop.spacePath, "shop/README.md", "shop\n");
    first = await s.addServer(SERVER);
    await has("the first server has the folder", rootOf(first.runner), "shop/README.md", "shop\n");
    expect((await laptop.cliIn(join(laptop.spacePath, "shop"), "values", "send")).code).toBe(0);
    await says(laptop, ["values", "allow", SERVER, "shop"], { presses: [/^Allow it$/] });
    await has("and the value", rootOf(first.runner), "shop/.env", `TOKEN=${SECRET}\n`);
    write(rootOf(first.runner), "shop/.env", `TOKEN=${SECRET}\nOWN=1\n`);

    await first.stop();
    const key = keyOf(first);
    const copy = copyOf(first, "copy");
    await comes(first);
    write(rootOf(copy.runner), "plain/of-the-copy.md", "only the copy has this\n");
    await isTold(copy);

    await first.stop();
    write(rootOf(first.runner), "plain/of-the-first.md", "only the first one has this\n");
    write(laptop.spacePath, "plain/later.md", "later\n");
    await sleep(8_000); // longer than its next try would take
    expect([whoOf(copy), keyOf(copy) === key, text(rootOf(copy.runner), "plain/later.md"), text(laptop.spacePath, "plain/of-the-copy.md")], "it takes nobody's place").toEqual(["waits", true, null, null]);

    const id = await addsServer(laptop, copy.runner, SERVER);
    expect(id, "it is a server of its own").not.toBe(first.deviceId);
    await copy.says("connected");
    expect([copy.deviceId, keyOf(copy) === key]).toEqual([id, false]);
    await has("what only the copy had", laptop.spacePath, "plain/of-the-copy.md", "only the copy has this\n");
    await has("the copy has what is new", rootOf(copy.runner), "plain/later.md", "later\n");
    await has("the value was given to the first one, and leaves the copy", rootOf(copy.runner), "shop/.env", "OWN=1\n");
    expect(await runs(laptop, "plain", "echo ran on the copy", `${SERVER} 2`)).toContain("ran on the copy");

    const was = first.deviceId;
    await comes(first);
    expect([first.deviceId, keyOf(first)], "the first one keeps its place and its key").toEqual([was, key]);
    await has("what only the first one had", laptop.spacePath, "plain/of-the-first.md", "only the first one has this\n");
    await has("the first one has the file of the copy", rootOf(first.runner), "plain/of-the-copy.md", "only the copy has this\n");
    await has("the copy has the file of the first one", rootOf(copy.runner), "plain/of-the-first.md", "only the first one has this\n");
    expect(text(rootOf(first.runner), "shop/.env"), "the first one keeps its value").toBe(`TOKEN=${SECRET}\nOWN=1\n`);
    expect(await names()).toMatch(new RegExp(`${SERVER}[^]*${SERVER} 2`));
  }, 6 * LONG_MS);

  it("the copy is on first: the hub takes it for the first one, and the other one comes in as a server of its own", async () => {
    const s = stack();
    const laptop = s.laptop!;
    await first.stop();
    const was = first.deviceId;
    const copy = copyOf(first, "copy-2");
    await comes(copy);
    expect(copy.deviceId, "nobody can tell the two disks apart").toBe(was);
    write(rootOf(first.runner), "plain/second-of-the-first.md", "written while the copy was on\n");
    await isTold(first);
    expect(text(laptop.spacePath, "plain/second-of-the-first.md")).toBeNull();

    const id = await addsServer(laptop, first.runner, SERVER);
    expect(id).not.toBe(was);
    await first.says("connected");
    expect(first.deviceId).toBe(id);
    await has("what only that one had", laptop.spacePath, "plain/second-of-the-first.md", "written while the copy was on\n");
    await has("the one that came first goes on", rootOf(copy.runner), "plain/second-of-the-first.md", "written while the copy was on\n");
    expect(text(rootOf(copy.runner), "shop/.env")).toBe(`TOKEN=${SECRET}\nOWN=1\n`);
    await has("its value stays with the place on the list", rootOf(first.runner), "shop/.env", "OWN=1\n");
    expect(await names()).toContain(`${SERVER} 3`);
  }, 6 * LONG_MS);
});
