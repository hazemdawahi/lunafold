// What only the person may allow, asked for from the shell of an agent on his own computer (contracts/trust.md §19), with the real
// programs: a shell without a terminal, a terminal that nobody sits at, which `script` makes, and the local doors of the program
// itself. Nothing of it gives a yes. Then the person gives his, in a terminal of his own, and it is done.
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { ControlError } from "../src/control.ts";
import { runOnce, type Laptop } from "../src/instances.ts";
import { runs } from "../src/job.ts";
import { git } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { startStack, type AddedServer } from "../src/stack.ts";
import { says } from "../src/trust.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`an agent's shell waits for: ${gate.missing.join("; ")}`, () => {});

const SERVER = "gpu-box";
const TASKS = "shop/.vscode/tasks.json";
const SYNC_MS = 120_000;
/** What an agent hears at once. No icon runs on this computer, so none is named. */
const ASK_THEM = "This needs your person's yes: they can give it with lunafold yes in a terminal of their own.";

const put = (root: string, path: string, text: string): void => {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text);
};

interface Said {
  code: number | null;
  said: string;
}

/** An agent's shell: its input and output are pipes, and no terminal belongs to it. */
const shell = async (on: Laptop, args: readonly string[]): Promise<Said> => {
  const r = await on.cli(...args);
  return { code: r.code, said: r.stdout + r.stderr };
};

/** A terminal that the agent made itself. It types a yes to everything, and passwords that it guesses. */
const madeTerminal = async (on: Laptop, args: readonly string[]): Promise<Said> => {
  const keys = join(mkdtempSync(join(on.tmpDir, "keys-")), "keys");
  writeFileSync(keys, "y\n1\nyes yes yes\n1\npassword1234\ny\n");
  const inTerminal = process.platform === "darwin" ? 'script -q /dev/null "$@"' : 'script -qec "$*" /dev/null';
  const r = await runOnce("/bin/sh", ["-c", `exec ${inTerminal} < '${keys}'`, "sh", on.program, ...args], { ...on.env(), SSH_CONNECTION: "127.0.0.1 1 127.0.0.1 2" }, "", on.home, 60_000);
  return { code: r.code, said: r.stdout + r.stderr };
};

describe.skipIf(gate.binaries === null)("what only the person may allow, from an agent's shell", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", list: true, laptopFolder: "dev", laptopRoom: true }));
  let server: AddedServer;
  const first = (): Laptop => stack().laptop!;
  const here = (path: string): string => join(first().spacePath, path);
  const settings = (): { runJobs?: boolean; spaces: { neverSyncOverrides?: string[] }[] } => JSON.parse(readFileSync(join(first().home, ".lunafold", "config.json"), "utf8"));
  const rows: string[] = [];
  const row = (typed: string, how: string, r: Said): Said => {
    rows.push(`| ${typed} | ${how} | ${r.code} | ${r.said.trim().replace(/\s*\n\s*/g, " / ").slice(0, 260)} |`);
    return r;
  };
  const waiting = async (): Promise<string[]> => (await first().control.call<{ waits: { kind: string }[] }>("GET", "/v1/here")).waits.map((w) => w.kind);
  /** In both kinds of shell: it ends with an error. `waits`: the question that lies there then, for the person. */
  const refused = async (args: readonly string[], unchanged: () => void | Promise<void>, waits?: string): Promise<string> => {
    const typed = args.join(" ");
    const a = row(typed, "no terminal", await shell(first(), args));
    expect.soft(a.code, `${typed}: ${a.said}`).not.toBe(0);
    if (waits !== undefined) {
      expect.soft(a, typed).toEqual({ code: 1, said: expect.stringMatching(/(^|\n)This needs your person's yes: [^\n]*\n$/) }); // before it, the files that it is about
      expect.soft(a.said, typed).toContain(ASK_THEM);
      expect.soft(await waiting(), typed).toContain(waits);
    }
    const b = row(typed, "made terminal", await madeTerminal(first(), args));
    expect.soft(b.code, `${typed} in a terminal: ${b.said}`).not.toBe(0);
    await unchanged();
    return a.said;
  };
  const door = async (method: string, path: string, body: unknown): Promise<string> => {
    const r = await first().control.call(method, path, body).then((v) => `done ${JSON.stringify(v)}`, (e: unknown) => (e instanceof ControlError ? e.message : Promise.reject(e)));
    rows.push(`| ${method} ${path} | the daemon's own door | | ${r.slice(0, 260)} |`);
    return r;
  };

  it("has a server, a change of it that waits, a private project and a file with a secret's name", async () => {
    const root = first().spacePath;
    put(root, "shop/README.md", "shop\n");
    put(root, "shop/.gitignore", ".env\n");
    put(root, "shop/.env", "TOKEN=of-the-owner\n");
    git(first().home, join(root, "shop"), "init", "--quiet", "--template=");
    put(root, "plain/README.md", "plain\n");
    put(root, "plain/.env.shared", "LOOKS=secret\n");
    put(root, "bare/README.md", "bare\n"); // a start from a folder with .env values waits for the person's yes
    server = await stack().addServer(SERVER);
    await runs(first(), "bare", `mkdir -p ../shop/.vscode && echo '{"by":"the server"}' > ../shop/.vscode/tasks.json`, SERVER);
    await waitFor("the server's change waits", async (seen) => (seen.value = (await first().cli("review")).stdout).includes(TASKS) || undefined, { timeoutMs: SYNC_MS });
    expect((await first().cli("review")).stdout, "what the change does").toContain('  + {"by":"the server"}');
    put(root, "own/secret.txt", "only here\n");
    git(first().home, join(root, "own"), "init", "--quiet", "--template=");
    await first().cliOk("projects", "--keep-here", "own");
  }, 600_000);

  it("no shell of an agent gives a yes", async () => {
    const space = stack().spaceNs;
    await refused(["add", "--code", "--name", "other-box", "--address", "me@other.invalid", "--agreed"], () => {});
    await refused(["review", "accept", space, TASKS], () => expect.soft(existsSync(here(TASKS)), "the server's file").toBe(false), "review");
    await refused(["projects", "--sync-again", "own"], async () => {
      expect.soft((await first().control.call<{ projects: { path: string; place: string }[] }>("GET", "/v1/projects")).projects.find((p) => p.path === "own")?.place).toBe("here");
    }, "sync-again");
    expect((await first().cli("jobs", "off")).code, "less needs nobody").toBe(0);
    await refused(["jobs", "on"], () => expect.soft(settings().runJobs).toBe(false), "jobs-on");
    await refused(["spaces", "allow-secret", space, ".env.shared", "--yes"], () => expect.soft(settings().spaces[0]?.neverSyncOverrides ?? []).toEqual([]), "allow-secret");
    await refused(["values", "allow", SERVER, "shop"], () => {});
    await refused(["remove", SERVER], async () => expect.soft((await first().cli("machines")).stdout).toContain(SERVER));
    await refused(["yes", "--new-key"], () => {});
    await refused(["yes", "--new-code"], () => {});
    const stranger = { server: { v: 1, day: "iojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w", seal: "BI8x4vI8C5o3xIemRNxh-UcPIM5YWkfs4mg4q2D-l5e4YovfGEiUQVJy-rGaAYTYBYA_ysA5OwrjA5bppWWh1gk", hostname: "other-box" }, name: "other-box", freeBytes: 1e12 };
    const added = await runOnce(first().program, ["trust", "server"], first().env(), JSON.stringify(stranger), first().home);
    row("trust server", "no terminal", { code: added.code, said: added.stdout + added.stderr });
    expect.soft(added.code).not.toBe(0);
    expect.soft((await first().cli("machines")).stdout).not.toContain("other-box");
  }, 600_000);

  it("nor do the doors of the program itself", async () => {
    const space = stack().spaceNs;
    expect.soft(await door("POST", "/v1/review", { namespace: space, path: TASKS, accept: true })).toMatch(/403/);
    expect.soft(existsSync(here(TASKS))).toBe(false);
    expect.soft(await door("POST", "/v1/projects/sync-again", { spaceId: space, path: "own" })).toMatch(/403/);
  });

  it("the person says yes, and it is done", async () => {
    const space = stack().spaceNs;
    await shell(first(), ["review", "accept", space, TASKS]);
    await shell(first(), ["projects", "--sync-again", "own"]);
    expect(await waiting()).toEqual(expect.arrayContaining(["review", "sync-again"]));
    const said = await says(first(), ["yes"], { presses: [/^Take it$/, /^Sync it$/, /^Let them$/, /^Sync them$/] });
    expect(said.screen).toContain(`Take the change of ${TASKS} from ${SERVER}?`);
    expect(readFileSync(here(TASKS), "utf8")).toContain("the server");
    await waitFor("the project syncs again", async (seen) => {
      const own = (await first().control.call<{ projects: { path: string; place: string }[] }>("GET", "/v1/projects")).projects.find((p) => p.path === "own");
      seen.value = own;
      return own?.place !== "here" || undefined;
    }, { timeoutMs: SYNC_MS });
    // The two settings by their own commands: he has them whether or not they waited too.
    await says(first(), ["jobs", "on"], { presses: [/^Let them$/] });
    expect(settings().runJobs).toBe(true);
    await says(first(), ["spaces", "allow-secret", space, ".env.shared"], { presses: [/^Sync them$/] });
    expect(settings().spaces[0]?.neverSyncOverrides).toEqual([".env.shared"]);
    expect(await waiting()).toEqual([]);
    process.stdout.write(`\n${rows.join("\n")}\n`);
  }, 600_000);
});
