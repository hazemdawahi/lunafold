// Environment values (contracts/values.md), through the real hub, daemon, runner and command line. The server stands in the
// signed list and may have no value; it gets nothing until the owner said yes on his computer, then the file is there; a
// change on the computer arrives and the server's own value stays; a folder that the server renames takes nothing of the
// computer along; taking the yes back empties the file but for the server's own value, and so does removing the server; a
// project that the computer renames leaves its values behind, and there they end. The hub's storage and every log hold the
// names of the values and none of them.
import { execFile, execFileSync } from "node:child_process";
import { existsSync, readFileSync, renameSync, statSync, utimesSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { holding, steady } from "../src/holding.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { brings, serverIsUp } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const run = promisify(execFile);
const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;

if (gate.binaries === null) {
  it.skip(`environment values wait for: ${gate.missing.join("; ")}`, () => {});
}

/** What must never stand anywhere but in the `.env` files and, on the server, in root's record of them. */
const CANARIES = ["e2e-canary-one", "e2e-canary-two", "e2e-canary-three", "e2e-canary-blog", "e2e-canary-site", "e2e-canary-new"];

describe.skipIf(gate.binaries === null)("environment values: sealed for one server, there after one yes", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("comes with the yes, and goes out again when the yes or the server goes", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const machineId = s.machine.device.deviceId;
    const server = s.machine.device.name;
    const bin = gate.binaries!.lunafold;
    const here = (...p: string[]) => join(laptop.spacePath, ...p);
    const there = (...p: string[]) => join(runner.spaceRoot(s.space.davName), ...p);
    const text = (p: string) => steady(() => (existsSync(p) ? readFileSync(p, "utf8") : null));
    /** `lunafold <args>` in a project on the computer. */
    const lunafold = async (cwd: string, ...args: string[]) => {
      const { stdout, stderr } = await run(bin, args, { cwd, env: laptop.env(), timeout: 60_000 });
      return stdout + stderr;
    };
    /** The yes on the computer: that server may use the values of a project, or of all of them. */
    const allows = (...project: string[]) => laptop.yesTo(/Everything that runs on \S+ can read them\./, "values", "allow", server, ...project);
    /** What the hub knows of each file, and how many copies it has for the server. */
    const files = async () =>
      (await phone.values()).files
        .map((f) => ({ place: `${f.root}/${f.name}`, names: f.names, forIt: f.copies.filter((c) => c.to === machineId).length }))
        .sort((a, b) => a.place.localeCompare(b.place));

    await step("a server that runs, and two projects with a .env each", "a first command there brings each project (server-projects.md §3); A1 sync without environment files (state.md §10.3)", async () => {
      for (const project of ["shop", "blog"]) {
        execFileSync("git", ["init", "-q", "--template=", here(project)]);
        writeFileSync(here(project, "README.md"), `${project}\n`);
        writeFileSync(here(project, ".gitignore"), ".env\n");
      }
      await serverIsUp(s);
      for (const project of ["shop", "blog"]) await brings(laptop, project); // while no .env asks for a yes
      writeFileSync(here("shop", ".env"), "# shop, on this computer\nAPI_KEY=e2e-canary-one\nDATABASE_PASSWORD=\n", { mode: 0o600 });
      writeFileSync(here("blog", ".env"), "MAIL_KEY=e2e-canary-blog\n", { mode: 0o600 });
      for (const project of ["shop", "blog"]) writeFileSync(here(project, "after.txt"), "after the .env\n");
      await waitFor("both projects on the server", async () => (["shop", "blog"].every((project) => text(there(project, "README.md")) === `${project}\n` && existsSync(there(project, "after.txt"))) ? true : undefined), { timeoutMs: 120_000 });
      expect([existsSync(there("shop", ".env")), existsSync(there("blog", ".env"))], "an environment file never syncs").toEqual([false, false]);
    });

    await step("nothing is sealed for a server that may not have it", "values.md §12.1, §12.5", async () => {
      expect(await lunafold(here("shop"), "values", "send")).toContain(`${server} may not have them. To let it: lunafold values allow ${server}`);
      await lunafold(here("blog"), "values", "send");
      // DATABASE_PASSWORD has no value here, and a secret alone on its line reads like that (values.md §4.1).
      expect(await files()).toEqual([
        { place: "blog/.env", names: ["MAIL_KEY"], forIt: 0 },
        { place: "shop/.env", names: ["API_KEY"], forIt: 0 },
      ]);
      await new Promise((r) => setTimeout(r, 3_000));
      expect(existsSync(there("shop", ".env")), "not before the yes").toBe(false);
    });

    await step("one yes on the computer, and the file is there", "lunafold values allow: a new list, sealed for the key in it (values.md §12.2, §12.5)", async () => {
      expect(await allows("shop")).toMatch(new RegExp(`Let ${server} use the \\.env values of shop\\?`));
      await waitFor("the file on the server", async () => (text(there("shop", ".env")) === text(here("shop", ".env")) ? true : undefined), { timeoutMs: SYNC_MS });
      expect(statSync(there("shop", ".env")).mode & 0o777).toBe(0o600);
      expect(existsSync(there("blog", ".env")), "the yes is for one project").toBe(false);
      expect((await files()).map((f) => [f.place, f.forIt])).toEqual([["blog/.env", 0], ["shop/.env", 1]]);
    });

    await step("a change on the computer arrives, and the server's own value stays", "values make, the merge name by name (values.md §6.2, §6.3)", async () => {
      // The test switches want a folder for secrets from every command but the runner; this one reads none.
      const agent = { ...runner.spec(0).env, LUNAFOLD_TEST_SECRETS_DIR: join(runner.o.dir, "k") };
      const made = await run(bin, ["values", "make", "DATABASE_PASSWORD"], { cwd: there("shop"), env: agent, timeout: 60_000 });
      const own = /^DATABASE_PASSWORD=(\S{20,})$/m.exec(text(there("shop", ".env"))!)?.[1];
      expect(own, "a password of the server's own").toBeDefined();
      expect(made.stdout + made.stderr, "which nobody prints").not.toContain(own);
      // The server leaves a file alone for valuesPassIntervalMs after something there changed it: here that was a while ago.
      const before = new Date(Date.now() - 2 * DEFAULTS.valuesPassIntervalMs);
      utimesSync(there("shop", ".env"), before, before);
      writeFileSync(here("shop", ".env"), "# shop, on this computer\nAPI_KEY=e2e-canary-two\nDATABASE_PASSWORD=e2e-canary-three\nNEW=1\n");
      await lunafold(here("shop"), "values", "send");
      const now = await waitFor("the change on the server", async () => (text(there("shop", ".env"))?.includes("e2e-canary-two") ? text(there("shop", ".env"))! : undefined), { timeoutMs: SYNC_MS });
      expect(now).toContain(`DATABASE_PASSWORD=${own}\n`);
      expect(now).toContain("NEW=1\n");
      for (const gone of ["e2e-canary-one", "e2e-canary-three"]) expect(now).not.toContain(gone);
    });

    await step("a folder that the server renames takes nothing of the computer along", "A1 applies a move from elsewhere as a delete and a create (state.md §6, D-541)", async () => {
      renameSync(there("blog"), there("shop", "blog"));
      await waitFor("the move on the computer", async () => (text(here("shop", "blog", "README.md")) === "blog\n" && !existsSync(here("blog", "README.md")) ? true : undefined), { timeoutMs: SYNC_MS });
      expect([text(here("blog", ".env")), existsSync(here("shop", "blog", ".env"))], "the computer's .env stays in its place").toEqual(["MAIL_KEY=e2e-canary-blog\n", false]);
      await lunafold(here("shop"), "values", "send");
      expect((await files()).map((f) => f.place)).toEqual(["blog/.env", "shop/.env"]);
      expect(existsSync(there("shop", "blog", ".env"))).toBe(false);
    });

    await step("nobody but the two .env files and the server's record holds a value", "names and sealed bytes at the hub (values.md §1), logs without values", async () => {
      const hub = join(s.runDir, "router");
      expect(holding(join(hub, "state"), ["DATABASE_PASSWORD"]), "the hub's storage is where this looks").not.toEqual([]);
      for (const dir of [join(hub, "state"), join(hub, "wrangler-logs"), s.logsDir]) expect(holding(dir, CANARIES)).toEqual([]);
      expect(holding(join(laptop.home, ".lunafold"), CANARIES)).toEqual([]);
      const record = join(runner.data, "state", "values");
      expect(holding(record, CANARIES)).not.toEqual([]);
      expect(holding(runner.data, CANARIES).filter((p) => !p.startsWith(record))).toEqual([there("shop", ".env")]);
    });

    const onlyItsOwn = async () => {
      const t = text(there("shop", ".env"));
      return t !== null && t.includes("DATABASE_PASSWORD=") && !t.includes("API_KEY") && !t.includes("NEW") ? true : undefined;
    };
    await step("the yes is taken back, and only the server's own value is left", "lunafold values take-back: a list without them (values.md §12.5, §6.4)", async () => {
      await laptop.yesTo(/Take the \.env values of shop away/, "values", "take-back", server, "shop");
      await waitFor("the given values out of the file and out of the record", async () => ((await onlyItsOwn()) && holding(runner.data, CANARIES).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
    });

    await step("a project that the computer renames leaves its values behind, and there they end", "a right is for a place (values.md §12.5, state.md §17.2)", async () => {
      const project = (root: string, says: string) => {
        execFileSync("git", ["init", "-q", "--template=", here(root)]);
        writeFileSync(here(root, "README.md"), `${says}\n`);
      };
      const value = (root: string, of: string) => writeFileSync(here(root, ".env"), `SITE_KEY=${of}\n`, { mode: 0o600 });
      const arrives = (root: string, name: string, says: string) => waitFor(`${name} in ${root}`, async () => (text(there(root, name)) === `${says}\n` ? true : undefined), { timeoutMs: SYNC_MS });
      project("site", "the first site");
      await brings(laptop, "site");
      await arrives("site", "README.md", "the first site"); // before the values, which else wait for the next look at the folder
      value("site", "e2e-canary-site");
      await lunafold(here("site"), "values", "send");
      await allows("site");
      await arrives("site", ".env", "SITE_KEY=e2e-canary-site");

      renameSync(here("site"), here("old-site"));
      project("site", "the next site");
      value("site", "e2e-canary-new");
      await arrives("site", "README.md", "the next site"); // for the server a fresh clone of what it has (server-projects.md §3)
      await waitFor("no value of the first site in the folder that has another project now", async () => (text(there("site", ".env"))?.includes("e2e-canary-site") ? undefined : true), { timeoutMs: SYNC_MS });
      for (const root of ["site", "old-site"]) await lunafold(here(root), "values", "send");
      expect((await files()).filter((f) => f.place.includes("site/"))).toEqual([
        { place: "old-site/.env", names: ["SITE_KEY"], forIt: 0 },
        { place: "site/.env", names: ["SITE_KEY"], forIt: 1 },
      ]);
      await allows("old-site");
      await brings(laptop, "old-site"); // its new place: the next command there brings it
      await arrives("old-site", "README.md", "the first site");
      await arrives("old-site", ".env", "SITE_KEY=e2e-canary-site");
      await arrives("site", ".env", "SITE_KEY=e2e-canary-new"); // the yes was for the place
    });

    await step("a server that is removed empties its files by itself", "a list that does not name it (values.md §12.5, trust.md §18)", async () => {
      await allows();
      await waitFor("the values are back", async () => (text(there("shop", ".env"))?.includes("e2e-canary-two") ? true : undefined), { timeoutMs: SYNC_MS });
      const keyFile = join(runner.data, "state", "values", "key");
      const key = text(keyFile);
      expect(key).not.toBeNull();
      await laptop.yesTo(/The \.env values that you gave it are taken out there when it is on\./, "remove", server);
      await waitFor("no given value and not that key left on the server", async () => ((await onlyItsOwn()) && holding(runner.data, CANARIES).length === 0 && text(keyFile) !== key ? true : undefined), { timeoutMs: SYNC_MS });
    });
  }, 600_000);
});
