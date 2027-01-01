// The computer with everything on it is gone, and its owner has the recovery code (contracts/trust.md §16.1, state.md §18.8), with
// the real programs, setup's own join and a real hub. He takes the lost one out, as the question asks him, and says that he lost it: what
// it had sent is on the new computer, its files, its commits and its .env values. The same when another computer was off in that moment and
// comes back later.
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { git } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { LAPTOP_NAME, SPACE_NAME, startStack } from "../src/stack.ts";
import { asks, joinsWithAYes } from "../src/trust.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`the lost computer waits for: ${gate.missing.join("; ")}`, () => {});

const SYNC_MS = 120_000;
const LOST = [new RegExp(`^Take out ${LAPTOP_NAME}$`), /^It is lost or broken now$/, /^All of these are mine$/];

const put = (root: string, path: string, text: string): void => {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text);
};

const plain = { env, binaries: gate.binaries, sessions: "off", list: true, laptopFolder: "dev", laptopRoom: true } as const;

/** The work of the owner on it, at the hub: a repository with a commit, and an edit that is in no commit. Answers the commit. */
async function works(c: Laptop): Promise<string> {
  put(c.spacePath, "shop/README.md", "shop\n");
  put(c.spacePath, "shop/.gitignore", ".env*\n");
  put(c.spacePath, "notes/plan.md", "the plan\n");
  git(c.home, join(c.spacePath, "shop"), "init", "--quiet", "--template=", "--initial-branch=main");
  git(c.home, join(c.spacePath, "shop"), "add", "--all");
  git(c.home, join(c.spacePath, "shop"), "commit", "--quiet", "--message", "the work of the lost computer");
  put(c.spacePath, "shop/README.md", "shop, not committed yet\n");
  return git(c.home, join(c.spacePath, "shop"), "rev-parse", "HEAD").trim();
}
const stored = (c: Laptop): Promise<true> => {
  let since = 0;
  return waitFor("the hub has all of it", async (seen) => {
    const space = (await c.control.status()).spaces[0];
    seen.value = space;
    if (space?.state !== "idle" || space.pendingUploads > 0 || space.pendingDownloads > 0) since = 0;
    else since ||= Date.now();
    return since > 0 && Date.now() - since > 3000 ? true : undefined;
  }, { timeoutMs: SYNC_MS });
};
/** The value of the project on it, and then its last edit, which is not the one that counts as the same. */
const valuesOf = async (c: Laptop): Promise<void> => {
  for (const text of ["TOKEN=first\n", LAST_VALUE]) {
    if (text === LAST_VALUE) await sleep(DEFAULTS.valuesLookIntervalMs + 5_000);
    put(c.spacePath, "shop/.env", text);
    const sent = await c.cli("values", "send", join(c.spacePath, "shop"));
    expect(sent.code, sent.stderr).toBe(0);
  }
};
const LAST_VALUE = "TOKEN=of-the-lost-one\n";
const has = (c: Laptop, path: string, text: string): boolean => existsSync(join(c.spacePath, path)) && readFileSync(join(c.spacePath, path), "utf8") === text;
const itsWorkIsOn = async (c: Laptop, commit: string): Promise<void> => {
  await waitFor("the work of the lost computer", () => {
    const head = join(c.spacePath, "shop", ".git", "HEAD");
    if (!has(c, "notes/plan.md", "the plan\n") || !has(c, "shop/README.md", "shop, not committed yet\n") || !existsSync(head)) return undefined;
    try {
      return git(c.home, join(c.spacePath, "shop"), "rev-parse", "main").trim() === commit ? true : undefined;
    } catch {
      return undefined; // its objects still come
    }
  }, { timeoutMs: SYNC_MS });
  expect(git(c.home, join(c.spacePath, "shop"), "fsck", "--connectivity-only")).not.toMatch(/missing|broken|error/);
  expect(git(c.home, join(c.spacePath, "shop"), "status", "--porcelain")).toBe(" M README.md\n");
};
const comes = async (c: NewComputer, code: string): Promise<void> => {
  c.person = { code, presses: LOST };
  await c.join(SPACE_NAME).ok();
  expect(c.asked.replace(/\s+/g, " ")).toContain("Is it lost or broken now? Then what it wrote until now comes to this computer.");
};
const saysNothingOfIt = async (c: Laptop): Promise<void> => {
  await stored(c);
  const { stdout } = await c.cli("status");
  expect(stdout).toContain("in sync");
  expect(stdout).not.toMatch(/not on your list|no machine took/);
};

describe.skipIf(gate.binaries === null)("the only computer is lost", () => {
  const stack = useStack(() => startStack(plain));

  it("what it had sent is on the new one, and on the next one too", async () => {
    const s = stack();
    const lost = s.laptop!;
    const commit = await works(lost);
    await stored(lost);
    await valuesOf(lost);
    await lost.stop();

    const fresh = s.newComputer("New-Mac.local");
    await comes(fresh, s.recoveryCode);
    await itsWorkIsOn(fresh, commit);
    await waitFor("its last value", () => (has(fresh, "shop/.env", LAST_VALUE) ? true : undefined), { timeoutMs: SYNC_MS });
    await saysNothingOfIt(fresh);

    // It stands for all of that by itself now: the next one that joins needs no word about the lost one.
    const next = s.newComputer("Desk.local");
    await joinsWithAYes(next, fresh);
    await itsWorkIsOn(next, commit);
    await waitFor("its last value on the next one", () => (has(next, "shop/.env", LAST_VALUE) ? true : undefined), { timeoutMs: SYNC_MS });
    await saysNothingOfIt(next);
  }, 600_000);
});

describe.skipIf(gate.binaries === null)("a computer is lost while another one is off", () => {
  const stack = useStack(() => startStack(plain));

  it("what it had sent is on both in the end", async () => {
    const s = stack();
    const lost = s.laptop!;
    put(lost.spacePath, "shop/README.md", "shop\n");
    const desk = s.newComputer("Desk.local");
    await joinsWithAYes(desk, lost);
    await waitFor("the first file on both", () => (has(desk, "shop/README.md", "shop\n") ? true : undefined), { timeoutMs: SYNC_MS });
    await desk.stop();
    put(desk.spacePath, "shop/.env", "TOKEN=of-the-desk\n");
    const commit = await works(lost); // the desk never saw any of it
    await stored(lost);
    await valuesOf(lost);
    await lost.stop();

    const fresh = s.newComputer("New-Mac.local");
    await comes(fresh, s.recoveryCode);
    await itsWorkIsOn(fresh, commit);
    await waitFor("its last value", () => (has(fresh, "shop/.env", LAST_VALUE) ? true : undefined), { timeoutMs: SYNC_MS });
    desk.launch();
    await desk.waitConnected();
    await itsWorkIsOn(desk, commit);
    // Another value for the same name: with the code, which its status names, both are there, and the file of the desk is as it was.
    await waitFor("the desk names the other text", async () => ((await desk.cli("status")).stdout.includes("lunafold yes --code") ? true : undefined), { timeoutMs: SYNC_MS });
    const said = await asks(desk, ["yes", "--code"], { code: s.recoveryCode });
    expect(said.code, said.errors).toBe(0);
    await waitFor("its last value beside the file of the desk", (seen) => {
      const beside = readdirSync(join(desk.spacePath, "shop")).filter((n) => n.startsWith(".env.from-"));
      seen.value = beside;
      return beside.some((n) => has(desk, `shop/${n}`, LAST_VALUE)) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    expect(has(desk, "shop/.env", "TOKEN=of-the-desk\n")).toBe(true);
    put(desk.spacePath, "notes/plan.md", "the plan, changed on the desk\n");
    await waitFor("an edit of the desk", () => (has(fresh, "notes/plan.md", "the plan, changed on the desk\n") ? true : undefined), { timeoutMs: SYNC_MS });
    await saysNothingOfIt(fresh);
    await saysNothingOfIt(desk);
  }, 600_000);
});
