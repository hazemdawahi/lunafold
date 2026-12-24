// Environment values (contracts/values.md), through the real hub, daemon, runner and command line. A computer learns the
// server's key over ssh and seals a project's `.env` for it; the server gets nothing until a passkey said yes, then the
// file is there; a change on the computer arrives and the server's own value stays; a folder that the server renames takes
// nothing of the computer along; taking the yes back empties the file but for the server's own value, and so does removing
// the server; a project that the computer renames leaves its values behind, and there they end. The hub's storage and
// every log hold the names of the values and none of them.
//
// ssh and docker are stand-ins (src/stubs.ts): the script that ssh gets runs here, and `docker exec` runs the real
// `lunafold` with the runner's data folder.
import { execFile, execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, renameSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { SERVER_BIN_ENV, SERVER_DATA_ENV, sshArgs } from "../src/stubs.ts";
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

/** A text as bytes can hold it: as it is, or in base64, where it reads in three ways, by the bytes in front of it. */
function forms(text: string): string[] {
  const in64 = (before: number) => Buffer.from("\0".repeat(before) + text).toString("base64").slice([0, 2, 3][before], Math.floor(((before + text.length) * 4) / 3));
  return [text, in64(0), in64(1), in64(2)];
}

/** Looks at files that the runner changes meanwhile: when one goes between two steps, as a temp file does, it looks again. */
function steady<T>(look: () => T): T {
  for (;;) {
    try {
      return look();
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
    }
  }
}

/** The files below `dir` that hold one of the texts. */
function holding(dir: string, texts: string[]): string[] {
  const looked = texts.flatMap(forms);
  if (!existsSync(dir)) throw new Error(`there is no ${dir} to look into`);
  return steady(() =>
    readdirSync(dir, { recursive: true, withFileTypes: true })
      .filter((e) => e.isFile())
      .map((e) => join(e.parentPath, e.name))
      .filter((p) => {
        const b = readFileSync(p);
        return looked.some((t) => b.includes(t));
      }),
  );
}

describe.skipIf(gate.binaries === null)("environment values: sealed for one server, there after one yes", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("goes from trust to the yes, and out again when the yes or the server goes", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const { spaceId } = s.space;
    const machineId = s.machine.device.deviceId;
    const bin = gate.binaries!.lunafold;
    const here = (...p: string[]) => join(laptop.spacePath, ...p);
    const there = (...p: string[]) => join(runner.spaceRoot(s.space.davName), ...p);
    const text = (p: string) => steady(() => (existsSync(p) ? readFileSync(p, "utf8") : null));
    /** `lunafold <args>` in a project on the computer. */
    const lunafold = async (cwd: string, ...args: string[]) => {
      const server = { [SERVER_BIN_ENV]: bin, [SERVER_DATA_ENV]: runner.data };
      const { stdout, stderr } = await run(bin, args, { cwd, env: { ...laptop.env(), ...server }, timeout: 60_000 });
      return stdout + stderr;
    };
    const files = async () =>
      (await phone.values()).files
        .map((f) => ({ place: `${f.root}/${f.name}`, names: f.names, versions: f.copies.map((c) => c.version) }))
        .sort((a, b) => a.place.localeCompare(b.place));

    await step("a server that runs, and two projects with a .env each", "machine start; A1 sync without environment files (state.md §10.3)", async () => {
      for (const project of ["shop", "blog"]) {
        execFileSync("git", ["init", "-q", "--template=", here(project)]);
        writeFileSync(here(project, "README.md"), `${project}\n`);
        writeFileSync(here(project, ".gitignore"), ".env\n");
      }
      writeFileSync(here("shop", ".env"), "# shop, on this computer\nAPI_KEY=e2e-canary-one\nDATABASE_PASSWORD=\n", { mode: 0o600 });
      writeFileSync(here("blog", ".env"), "MAIL_KEY=e2e-canary-blog\n", { mode: 0o600 });
      await phone.machineAction("start", {}, [200, 202]);
      await waitFor("both projects on the server", async () => (text(there("shop", "README.md")) === "shop\n" && text(there("blog", "README.md")) === "blog\n" ? true : undefined), { timeoutMs: 120_000 });
      expect([existsSync(there("shop", ".env")), existsSync(there("blog", ".env"))], "an environment file never syncs").toEqual([false, false]);
    });

    await step("nothing is sealed for a key that only the hub names", "values.md §3.3", async () => {
      expect(await lunafold(here("shop"), "values", "send")).toContain("values trust");
      // DATABASE_PASSWORD has no value here, and a secret alone on its line reads like that (values.md §4.1).
      expect(await files()).toEqual([{ place: "shop/.env", names: ["API_KEY"], versions: [] }]);
    });

    await step("the server names its key over ssh, and the file is sealed for it", "values trust, runner seal-key, values send (values.md §3.3, §4)", async () => {
      expect(await lunafold(here("shop"), "values", "trust", "--ssh", "owner@box")).toContain(s.machine.device.name);
      expect(s.stubs!.calls().filter((c) => c.tool === "ssh").map((c) => c.args)).toEqual([sshArgs("owner@box")]);
      await lunafold(here("shop"), "values", "send");
      await lunafold(here("blog"), "values", "send");
      expect(await files()).toEqual([
        { place: "blog/.env", names: ["MAIL_KEY"], versions: [1] },
        { place: "shop/.env", names: ["API_KEY"], versions: [1] },
      ]);
      await new Promise((r) => setTimeout(r, 3_000));
      expect(existsSync(there("shop", ".env")), "not before the yes").toBe(false);
    });

    const yes = await step("one yes with the passkey, and the file is there", "POST /v1/values/yes, values.changed, GET /v1/values/mine (values.md §5, §6)", async () => {
      const given = await phone.allowValues({ spaceId, root: "shop" }, machineId);
      expect(JSON.parse(given.statement)).toMatchObject({ project: { spaceId, root: "shop" }, deviceId: machineId, keys: [{ deviceId: machineId }] });
      await waitFor("the file on the server", async () => (text(there("shop", ".env")) === text(here("shop", ".env")) ? true : undefined), { timeoutMs: SYNC_MS });
      expect(statSync(there("shop", ".env")).mode & 0o777).toBe(0o600);
      expect(existsSync(there("blog", ".env")), "the yes is for one project").toBe(false);
      return given;
    });

    await step("a change on the computer arrives, and the server's own value stays", "values make, the merge name by name (values.md §6.2, §6.3)", async () => {
      // The test switches want a folder for secrets from every command but the runner; this one reads none.
      const agent = { ...runner.spec(0).env, LUNAFOLD_TEST_SECRETS_DIR: join(runner.o.dir, "k") };
      const made = await run(bin, ["values", "make", "DATABASE_PASSWORD"], { cwd: there("shop"), env: agent, timeout: 60_000 });
      const own = /^DATABASE_PASSWORD=(\S{20,})$/m.exec(text(there("shop", ".env"))!)?.[1];
      expect(own, "a password of the server's own").toBeDefined();
      expect(made.stdout + made.stderr, "which nobody prints").not.toContain(own);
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
    await step("the yes is taken back, and only the server's own value is left", "DELETE /v1/values/yes/{id}, ended (values.md §5.4, §6.4)", async () => {
      await phone.takeValuesBack(yes.yesId);
      await waitFor("the given values out of the file and out of the record", async () => ((await onlyItsOwn()) && holding(runner.data, CANARIES).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
    });

    await step("a project that the computer renames leaves its values behind, and there they end", "movedFrom, values.changed, ended (values.md §5.4, state.md §17.2)", async () => {
      const project = (root: string, says: string, value: string) => {
        execFileSync("git", ["init", "-q", "--template=", here(root)]);
        writeFileSync(here(root, "README.md"), `${says}\n`);
        writeFileSync(here(root, ".env"), `SITE_KEY=${value}\n`, { mode: 0o600 });
      };
      const arrives = (root: string, name: string, says: string) => waitFor(`${name} in ${root}`, async () => (text(there(root, name)) === `${says}\n` ? true : undefined), { timeoutMs: SYNC_MS });
      project("site", "the first site", "e2e-canary-site");
      await arrives("site", "README.md", "the first site"); // before the values, which else wait for the next look at the folder
      await lunafold(here("site"), "values", "send");
      await phone.allowValues({ spaceId, root: "site" }, machineId);
      await arrives("site", ".env", "SITE_KEY=e2e-canary-site");

      renameSync(here("site"), here("old-site"));
      project("site", "the next site", "e2e-canary-new");
      await arrives("old-site", "README.md", "the first site");
      await arrives("site", "README.md", "the next site");
      await waitFor("no value in the folder that has another project now", async () => (existsSync(there("site", ".env")) ? undefined : true), { timeoutMs: SYNC_MS });
      for (const root of ["site", "old-site"]) await lunafold(here(root), "values", "send");
      expect((await files()).filter((f) => f.place.includes("site/"))).toEqual([
        { place: "old-site/.env", names: ["SITE_KEY"], versions: [1] },
        { place: "site/.env", names: ["SITE_KEY"], versions: [2] },
      ]);
      await phone.allowValues({ spaceId, root: "old-site" }, machineId);
      await arrives("old-site", ".env", "SITE_KEY=e2e-canary-site");
      expect(existsSync(there("site", ".env")), "the yes was for the first site").toBe(false);
    });

    await step("a server that is removed empties its files by itself", "401 {reason: revoked} (values.md §6.4, D-546)", async () => {
      await phone.allowValues(null, machineId);
      await waitFor("the values are back", async () => (text(there("shop", ".env"))?.includes("e2e-canary-two") ? true : undefined), { timeoutMs: SYNC_MS });
      const keyFile = join(runner.data, "state", "values", "key");
      const key = text(keyFile);
      expect(key).not.toBeNull();
      await phone.stepUp();
      await phone.web("DELETE", `/v1/devices/${machineId}`);
      // The runner tries its next token then, and may make a new key for that.
      await waitFor("no given value and not that key left on the server", async () => ((await onlyItsOwn()) && holding(runner.data, CANARIES).length === 0 && text(keyFile) !== key ? true : undefined), { timeoutMs: SYNC_MS });
    });
  }, 600_000);
});
