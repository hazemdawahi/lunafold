// The owner's machines on one signed list (contracts/trust.md), from the first computer to a server that goes again, with the
// real programs, setup's own join and a real hub: a first computer with a recovery code, a second one that joins with a yes to
// one number, a third one with the code alone, a server with the whole folder after a yes, a command there with its output, a
// yes for one project's .env values, the server's removal, and the workspace taken back with the Cloudflare sign-in alone. The
// person types his answers into each program's own terminal.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { Laptop } from "../src/instances.ts";
import { listed, run, runs } from "../src/job.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { git } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { newBootstrapToken } from "../src/phone.ts";
import { LAPTOP_NAME, startStack, type AddedServer } from "../src/stack.ts";
import { asks, beginsTheList, hears, joinsAsTold, joinsWithTheCode, says, waitsAt } from "../src/trust.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`the signed list waits for: ${gate.missing.join("; ")}`, () => {});

const [SECOND, THIRD, FOURTH, SERVER] = ["Desk", "Old-Mac", "New-Mac", "gpu-box"];
const SECRET = "value-of-the-owner";
const SYNC_MS = 120_000;

const put = (root: string, path: string, text: string, mode = 0o644): void => {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text, { mode });
};
const textOf = (root: string, path: string): string | null => (existsSync(join(root, path)) ? readFileSync(join(root, path), "utf8") : null);
const comes = (root: string, path: string, text: string, what = path): Promise<true> =>
  waitFor(what, (seen) => {
    seen.value = textOf(root, path);
    return textOf(root, path)?.includes(text) ? true : undefined;
  }, { timeoutMs: SYNC_MS });

describe.skipIf(gate.binaries === null)("the owner's machines on one signed list", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", list: true, laptopFolder: "dev", laptopRoom: true }));
  let second: NewComputer;
  let third: NewComputer;
  let server: AddedServer;
  const first = (): Laptop => stack().laptop!;
  const there = (path = ""): string => join(server.runner.spaceRoot(stack().space.davName), path);
  const names = async (on: Laptop): Promise<string> => (await on.cli("machines")).stdout;

  /** A project with a value, on the first computer. */
  const project = (folder: string, value: string): void => {
    const root = first().spacePath;
    put(root, `${folder}/README.md`, `${folder}\n`);
    put(root, `${folder}/.gitignore`, ".env\n");
    git(first().home, join(root, folder), "init", "--quiet", "--template=");
    put(root, `${folder}/.env`, `TOKEN=${value}\n`, 0o600);
  };

  it("a second computer joins with one yes, and gets the files and the .env values", async () => {
    const s = stack();
    project("shop", SECRET);
    project("other", "of-the-other-project");
    second = s.newComputer(`${SECOND}.local`);
    await joinsAsTold(second, first());
    await comes(second.spacePath, "shop/README.md", "shop\n");
    await comes(second.spacePath, "shop/.env", SECRET, "the .env values on the second computer");
    put(second.spacePath, "shop/from-the-second.md", "hello\n");
    await comes(first().spacePath, "shop/from-the-second.md", "hello\n");
    expect(await names(first())).toContain(SECOND);
  });

  it("a third one joins with the recovery code while every other computer is off, and has the values from it", async () => {
    const s = stack();
    await second.stop();
    await first().stop();
    third = s.newComputer(`${THIRD}.local`);
    const asked = await joinsWithTheCode(third, s.recoveryCode);
    expect(asked, "it shows who comes along").toMatch(new RegExp(`These machines come along: ${LAPTOP_NAME}, since [^;]+; ${SECOND}, since [^;]+\\.`));
    expect(asked, "the code stands on no screen").not.toContain(s.recoveryCode);
    await comes(third.spacePath, "shop/README.md", "shop\n");
    await comes(third.spacePath, "shop/.env", SECRET, "the .env values that the code opens");
    await first().start();
    second.launch();
    await second.waitConnected();
    put(third.spacePath, "shop/from-the-third.md", "hello too\n");
    await comes(first().spacePath, "shop/from-the-third.md", "hello too\n");
  });

  it("a server comes in with a yes, gets the files, runs a command and gives its output", async () => {
    put(first().spacePath, "plain/README.md", "plain\n"); // a project without values, so nothing here waits for a yes to them
    server = await stack().addServer(SERVER);
    const said = await runs(first(), "plain", "echo says $((40 + 2)); echo made there > made.txt", SERVER);
    expect(said).toContain("says 42");
    await comes(there(), "plain/README.md", "plain\n");
    await comes(first().spacePath, "plain/made.txt", "made there\n");
    // From a computer that joined, too.
    await comes(second.spacePath, "plain/made.txt", "made there\n");
    expect(await runs(second, "plain", "echo again $((50 + 2)); cat made.txt", SERVER)).toMatch(/again 52\s+made there/);
  }, 600_000); // longer than its waits together, so that the one that is not met says so

  it("the server has no .env value until the owner allows one project, and then that one alone", async () => {
    // A command in a project with values waits for his yes, or goes without them.
    const waits = runs(first(), "shop", '. ./.env && test "$TOKEN" = "value-of-the-owner" && echo it has the value', SERVER);
    waits.catch(() => {}); // it is awaited below
    await listed(first(), /needs your yes for the \.env values/);
    const without = await second.cliIn(join(second.spacePath, "other"), "run", SERVER, "--without-env", "--", "echo ran without them");
    expect(without.code, without.stdout + without.stderr).toBe(0);
    await comes(there(), "other/README.md", "other\n");
    expect(textOf(there(), "shop/.env")).toBeNull();
    await says(first(), ["values", "allow", SERVER, "shop"], { presses: [/^Allow it$/] });
    expect(await waits).toContain("it has the value");
    await comes(there(), "shop/.env", SECRET, "the .env values on the server");
    expect(textOf(there(), "other/.env"), "the other project's values").toBeNull();
  }, 600_000);

  it("what waits for the owner stands in the status and at the icon, and he only does what they say", async () => {
    const values = new RegExp(`${SERVER} needs your yes to use the \\.env values of other\\.`);
    const quiet = (on: Laptop, kind: string): Promise<true> =>
      waitFor(`nothing of the kind ${kind} waits any more`, async (seen) => {
        seen.value = await waitsAt(on);
        return (seen.value as { kind: string }[]).some((w) => w.kind === kind) ? undefined : true;
      }, { timeoutMs: SYNC_MS });

    // A no: the same job asks no more, and goes on waiting there until he ends it.
    const no = run(first(), "other", ". ./.env && echo $TOKEN", SERVER); // it follows the job for as long as that waits
    no.catch(() => {}); // it is awaited below
    await hears(first(), values);
    const job = (await waitsAt(first())).find((w) => w.kind === "values")!.id;
    const said = await says(first(), ["yes"], { presses: [/^No$/] });
    expect(said.screen).toContain(`lunafold jobs stop ${job}`);
    await quiet(first(), "values");
    expect((await says(first(), ["yes"])).answer).toBe("Nothing waits for your yes.\n");
    await first().cliOk("jobs", "stop", job!);
    await no;

    // Another job is another question, and his yes starts it.
    const waits = runs(first(), "other", '. ./.env && test "$TOKEN" = "of-the-other-project" && echo it has the other value', SERVER);
    waits.catch(() => {}); // it is awaited below
    await hears(first(), values);
    await says(first(), ["yes"], { presses: [/^Allow it$/] });
    expect(await waits).toContain("it has the other value");
    await quiet(first(), "values");

    // What this computer did is news on another one, until he has seen it there.
    await hears(second, new RegExp(`${SERVER} was added on .+ Not you\\? Type: lunafold remove ${SERVER}`));
    expect((await says(second, ["yes"])).screen).toContain(`${SERVER} was added on`);
    await quiet(second, "news");
  }, 600_000);

  it("the server is removed: it gets nothing more, starts nothing more and has no value", async () => {
    await says(first(), ["remove", SERVER], { presses: [/^Remove /] });
    await waitFor("its .env values are gone", () => (textOf(there(), "shop/.env")?.includes(SECRET) ? undefined : true), { timeoutMs: SYNC_MS });
    put(first().spacePath, "shop/after.md", "not for the server\n");
    await comes(second.spacePath, "shop/after.md", "not for the server\n");
    const { code, said } = await run(first(), "shop", "true", SERVER);
    expect(code, said).not.toBe(0);
    await sleep(5_000);
    expect(textOf(there(), "shop/after.md")).toBeNull();
    expect(textOf(there(), "shop/README.md"), "the files that it has stay on it").toBe("shop\n");
    for (const l of [first(), second]) expect(await names(l)).not.toContain(SERVER);
  });

  it("a no changes nothing", async () => {
    const r = await asks(first(), ["remove", THIRD], { presses: [/^Keep it$/] });
    expect(r.code).not.toBe(0);
    expect(await names(first())).toContain(THIRD);
  });

  it("taken back with the Cloudflare sign-in alone, a new computer gets the files, and one of before joins again with its own", async () => {
    const s = stack();
    await third.stop();
    await first().stop();
    // The hub's half of `npx lunafold --recover` (auth.md §6), as setup asks for it: a new secret at Cloudflare, and its token once.
    const { token, sha256 } = newBootstrapToken();
    await s.router.putSecret("LUNAFOLD_BOOTSTRAP_SHA256", sha256);
    const laptop = { name: FOURTH, appVersion: "0.0.0", os: process.platform === "darwin" ? ("darwin" as const) : ("linux" as const), arch: process.arch === "arm64" ? ("arm64" as const) : ("amd64" as const) };
    const boot = await s.phone.bootstrap(token, { recover: true, passkeys: "delete", laptop });
    const fourth = new Laptop({ ...first().o, dir: join(s.runDir, "l9"), logFile: join(s.logsDir, "daemon-9.log"), deviceName: FOURTH, boot });
    s.moreLaptops.push(fourth);
    fourth.writeConfig();
    await fourth.storeToken(boot.laptop.token);
    expect(await beginsTheList(fourth, boot.admin.token)).not.toBe(s.recoveryCode);
    await fourth.start();
    await comes(fourth.spacePath, "shop/README.md", "shop\n");
    await comes(fourth.spacePath, "shop/after.md", "not for the server\n");
    const now = await names(fourth);
    expect(now).toContain(FOURTH);
    for (const name of [LAPTOP_NAME, SECOND, THIRD]) expect(now).not.toContain(name);

    // One of before gets nothing more and sends nothing more, and keeps what it has.
    put(second.spacePath, "shop/only-on-the-second.md", "written while it was out\n");
    put(fourth.spacePath, "shop/new.md", "of the new list\n");
    await sleep(5_000);
    expect([textOf(second.spacePath, "shop/new.md"), textOf(fourth.spacePath, "shop/only-on-the-second.md")]).toEqual([null, null]);
    await joinsAsTold(second, fourth);
    await comes(second.spacePath, "shop/new.md", "of the new list\n");
    await comes(fourth.spacePath, "shop/only-on-the-second.md", "written while it was out\n");
    expect(textOf(second.spacePath, "shop/.env"), "its own .env values stay").toContain(SECRET);
    for (const l of [second, fourth]) expect(textOf(l.spacePath, "shop/README.md")).toBe("shop\n");
  }, 600_000);
});
