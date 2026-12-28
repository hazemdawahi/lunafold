// `npx lunafold join` with real programs (auth.md §4.7): setup's own join on computers that Lunafold has never seen, the
// real hub, the owner's phone with its passkey, and the program that setup installs. The first computer has a folder with
// a repository, uncommitted work, an .env file, Claude's setup and a conversation. A second one joins by the page's line
// and is cut off in its first download; both work, and a session goes there and back: one from the phone, or while Lunafold
// runs no sessions of its own the one that somebody typed on the first; the second is removed and joins again. A third one
// joins by the Cloudflare account while the first is off. The .env file comes to each of them sealed, by the yes of the
// join (values.md §10; more of that in new-computer-values.test.ts).
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import type { ValuesComputer } from "../../contracts/ts/src/values.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { harnessEnv } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import type { Device, Entry, SessionSummary } from "../src/phone.ts";
import { agentText, CONFLICT_COPY, findTranscript, normalizedTranscript, sha256, step } from "../src/scenario.ts";
import { LAPTOP_NAME, SPACE_NAME, startStack } from "../src/stack.ts";
import { sessionFiles } from "../src/typed.ts";
import { comesTo, knownAt, sessionAt, talks, withReplies } from "../src/talk.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;
const DOWNLOAD_MS = 120_000;
const FOLDER = "dev";
const HOSTNAME = "MacBook-Air.local";
const MEMORY = "agent-memory/scout/MEMORY.md";

if (gate.binaries === null) {
  it.skip(`joining waits for: ${gate.missing.join("; ")}`, () => {});
}

/** What stays on its computer, of the files that this test makes, and what a daemon has not finished (state.md §10.2, §10.3). */
const STAYS = /(^|\/)(\.lunafold-tmp-.*|\.env|\.env\.local|node_modules|[^/]+\.pem)(\/|$)|(^|\/)\.git\/hooks(\/|$)/;

/** Everything below `root`: path → what it is, with its bytes, whether it runs, and where a link leads. */
function tree(root: string): Map<string, string> {
  const out = new Map<string, string>();
  const walk = (dir: string, below: string): void => {
    for (const name of readdirSync(dir)) {
      const [full, path] = [join(dir, name), `${below}${name}`];
      try {
        const it = lstatSync(full);
        if (it.isSymbolicLink()) out.set(path, `link to ${readlinkSync(full)}`);
        else if (it.isDirectory()) {
          walk(full, `${path}/`);
          out.set(path, "folder");
        } else out.set(path, `${sha256(readFileSync(full))}${(it.mode & 0o100) === 0 ? "" : " runs"}`);
      } catch (err) {
        // A daemon at work renames and deletes, also between two calls here: what is gone is not in the tree.
        if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
      }
    }
  };
  if (existsSync(root)) walk(root, "");
  return out;
}

/** The environment file, which no file sync brings: a computer that is on seals it for the one that joined. */
const VALUES = "app/.env";

/** The same without what stays: what another computer must have. */
const synced = (root: string): Map<string, string> => new Map([...tree(root)].filter(([path]) => !STAYS.test(path)));

/** What is not the same on both sides, by path; empty when they are equal. */
function differences(a: Map<string, string>, b: Map<string, string>): string[] {
  return [...new Set([...a.keys(), ...b.keys()])].filter((path) => a.get(path) !== b.get(path)).sort();
}

/** Which file each path is, and when it was written: another one or a second write shows, also with the same bytes. */
function written(root: string): Record<string, string> {
  // A file that a daemon makes for a moment is nobody's, and can be gone by now.
  return Object.fromEntries([...tree(root).keys()].filter((path) => !path.includes(".lunafold-tmp-")).sort().map((path) => {
    const it = lstatSync(join(root, path));
    return [path, it.isDirectory() ? "folder" : `${it.ino} ${it.mtimeMs} ${it.mode}`];
  }));
}

function put(root: string, path: string, data: string | Buffer, mode = 0o644): void {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), data, { mode });
}

describe.skipIf(gate.binaries === null)("another computer joins", () => {
  // As at Cloudflare, the hub's address has no port.
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: FOLDER, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } }));

  const first = () => {
    const { laptop } = stack();
    if (laptop === null) throw new Error("the stack has no laptop");
    return laptop;
  };
  const git = async (root: string, ...args: string[]): Promise<string> =>
    (await promisify(execFile)("git", ["--no-optional-locks", "-c", "user.name=e2e", "-c", "user.email=e2e@example.com", "-c", "maintenance.auto=false", "-C", root, ...args], {
      env: { PATH: "/usr/bin:/bin", HOME: first().home, GIT_CONFIG_NOSYSTEM: "1" },
    })).stdout;

  /** The hub's files of the workspace, and how far its log is. */
  const hub = async (): Promise<{ head: number; entries: Entry[] }> => {
    const { phone, spaceNs } = stack();
    const entries: Entry[] = [];
    for (let cursor: string | null = null; ; ) {
      const q: string = cursor === null ? "" : `&cursor=${encodeURIComponent(cursor)}`;
      const page = (await phone.bearer<{ asOfSeq: number; entries: Entry[]; nextCursor: string | null }>(first().deviceToken(), "GET", `/v1/ns/${spaceNs}/index?limit=1000${q}`)).body;
      entries.push(...page.entries);
      cursor = page.nextCursor;
      if (cursor === null) return { head: page.asOfSeq, entries };
    }
  };
  const devices = async (): Promise<Device[]> => stack().phone.devices();
  const deviceOf = async (c: NewComputer): Promise<Device | undefined> => (await devices()).find((d) => d.deviceId === c.deviceId);

  /** Both folders are the same, but for what stays on its computer. */
  const same = (a: string, b: string, timeoutMs = SYNC_MS) =>
    waitFor(`${b} is as ${a}`, (seen) => {
      const differ = differences(synced(a), synced(b));
      seen.value = `${differ.length} differ: ${differ.slice(0, 12).join(", ")}`;
      return differ.length === 0 ? true : undefined;
    }, { timeoutMs, intervalMs: 500 });

  /** Runs a prompt where the session is now, and waits until its reply has ended there. */
  const idleAt = (sessionId: string, deviceId: string, says: string) =>
    waitFor(`the session has said "${says}" and is idle at ${deviceId}`, async (seen) => {
      const ss: SessionSummary = await stack().phone.session(sessionId);
      seen.value = ss;
      return ss.state === "idle" && ss.lastHolderDeviceId === deviceId && agentText(await stack().phone.allEvents(sessionId)).includes(says) ? ss : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 300 });

  const startSession = async (deviceId: string, prompt: string): Promise<string> => {
    const { phone, space } = stack();
    const { requestId } = await phone.createSession(space.spaceId, prompt, "", undefined, deviceId);
    return waitFor("the session is there", async (seen) => {
      const r = await phone.sessionRequest(requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.sessionId ?? undefined;
    }, { timeoutMs: SYNC_MS });
  };

  /** The card on the phone of the one computer that asks now. */
  const card = () =>
    waitFor("the card of the computer that asks", async (seen) => {
      const asks = (seen.value = await stack().phone.joins()) as Awaited<ReturnType<ReturnType<typeof stack>["phone"]["joins"]>>;
      return asks.find((j) => j.state === "asks");
    }, { timeoutMs: 30_000 });

  let second: NewComputer;
  /** The conversation that started on the first computer. */
  let conversation = "";
  /** What was typed in it, without sessions of our own. */
  const typed = ["hello from the first"];
  /** The first computer's folder before anybody joined. */
  let before: Record<string, string> = {};

  it("by the page's line: the same folder, and what stays on its computer stays", async () => {
    const s = stack();
    const { phone } = s;
    const laptop = first();
    const root = laptop.spacePath;
    const firstId = s.boot.laptop.device.deviceId;

    await step("the first computer has a workspace, and the hub has it too", "A1, A2", async () => {
      for (let i = 0; i < 300; i++) put(root, `app/src/part-${i % 12}/file-${i}.ts`, `export const n${i} = ${i};\n`.repeat(1 + (i % 40)));
      for (let i = 0; i < 12; i++) put(root, `app/data/${i}.bin`, randomBytes(4 * 1024 * 1024)); // under way for long enough to be cut
      put(root, "app/run.sh", "#!/bin/sh\necho hello\n", 0o755);
      symlinkSync("src/part-0", join(root, "app", "parts"));
      mkdirSync(join(root, "app", "empty"));
      put(root, "app/Größe und Maß.md", "Ein Name mit Umlauten.\n");
      put(root, "app/.gitignore", ".env\n*.pem\nnode_modules/\n");
      await git(join(root, "app"), "init", "--quiet", "--template=", "--initial-branch=main");
      await git(join(root, "app"), "add", ".");
      await git(join(root, "app"), "commit", "--quiet", "-m", "All of it");
      // Uncommitted work: one file staged, one changed, one new, one deleted.
      put(root, "app/src/part-1/file-1.ts", "export const staged = true;\n");
      await git(join(root, "app"), "add", "src/part-1/file-1.ts");
      put(root, "app/src/part-2/file-2.ts", "export const changed = true;\n");
      put(root, "app/src/new.ts", "export const fresh = true;\n");
      rmSync(join(root, "app/src/part-3/file-3.ts"));
      put(root, "app/.git/hooks/pre-commit", "#!/bin/sh\nexit 0\n", 0o755);
      put(root, "app/.env", "STRIPE_KEY=sk_live_of_the_first_computer\n");
      put(root, "app/server.pem", "a key of the first computer\n");
      put(root, "app/node_modules/left-pad/index.js", "module.exports = 1;\n");
      put(laptop.claudeConfigDir, "CLAUDE.md", "be brief\n");
      put(laptop.claudeConfigDir, "skills/pdf/SKILL.md", "# pdf\n");
      put(laptop.claudeConfigDir, MEMORY, "the owner likes short answers\n");
      if (sessionsOn) {
        conversation = await startSession(firstId, "fake:write notes/a.md from the first computer\nfake:echo hello from the first");
        await idleAt(conversation, firstId, "hello from the first");
      } else {
        put(root, "notes/a.md", "from the first computer\n");
        conversation = await talks("claude", laptop, "", typed);
      }
      await waitFor("the hub has every file", async (seen) => {
        const at = new Set((await hub()).entries.map((e) => e.path));
        const missing = [...synced(root).keys()].filter((p) => !at.has(p));
        seen.value = missing.slice(0, 10);
        return missing.length === 0 && (await laptop.control.status()).spaces[0]?.pendingUploads === 0 ? true : undefined;
      }, { timeoutMs: DOWNLOAD_MS, intervalMs: 500 });
      await laptop.control.flush();
    });
    before = written(root);
    const { head, entries } = await hub();
    expect(entries.filter((e) => STAYS.test(e.path)).map((e) => e.path), "the hub has nothing that stays on its computer").toEqual([]);

    second = s.newComputer(HOSTNAME);
    const place = join(second.home, FOLDER);
    const screen = await step("the second one joins with the line and the number", "D-720, D-722, D-725", async () => {
      const line = await phone.addComputer();
      expect(line.command).toBe(`npx lunafold join localhost/${line.code}`);
      const run = second.join(line.command.replace("npx lunafold join ", ""));
      const number = await run.number();
      const asks = await card();
      expect([asks.name, asks.via, asks.os]).toEqual(["MacBook-Air", "line", process.platform]);
      // Before the yes nothing of the workspace is on this computer, and nothing on the hub but the request.
      expect([existsSync(place), second.deviceId, (await devices()).length]).toEqual([false, null, 2]);
      expect(run.screen).not.toContain(SPACE_NAME);
      expect(JSON.stringify(await phone.status()), "the page does not know the number").not.toMatch(new RegExp(`"${number}"`));

      // The power goes as soon as the first file is there.
      const cut = waitFor("the first download has begun", () => (existsSync(place) && readdirSync(place).some((name) => !STAYS.test(name)) ? true : undefined), { timeoutMs: DOWNLOAD_MS, intervalMs: 5 }).then(() => second.daemon?.signal("SIGKILL"));
      await phone.letIn(asks.requestId, number);
      const all = await run.ok();
      await cut;
      // A join that was not over yet has started it once more, as it does for one that did not come up: that one goes too.
      second.daemon?.signal("SIGKILL");
      return all;
    });
    expect(screen).toContain(`This computer is MacBook-Air in ${SPACE_NAME}, made on ${LAPTOP_NAME}`);
    expect(screen).toContain("Your folder is ~/dev.");
    expect(screen, "it promises nothing that does not come").not.toMatch(/\.env|secret|setup|values|warning/i);
    expect(second.cloudflareCalls, "the line needs no Cloudflare sign-in").toEqual([]);
    expect(second.spacePath).toBe(place);

    await step("cut off in its first download, it goes on, and sends nothing before it is through", "state.md §9; D-725", async () => {
      await second.daemon?.wait();
      const missing = differences(synced(root), synced(place));
      expect(missing.length, "it was cut before the end").toBeGreaterThan(0);
      expect((await hub()).head, "nothing went up").toBe(head);
      put(place, "written-meanwhile.md", "while the first download was cut\n");
      await second.start();
      await waitFor("the hub has the file that was written meanwhile", async () => {
        const there = (await hub()).entries.some((e) => e.path === "written-meanwhile.md");
        if (there) expect(differences(synced(root), synced(place)).filter((p) => p !== "written-meanwhile.md"), "it went up after the whole download").toEqual([]);
        return there ? true : undefined;
      }, { timeoutMs: DOWNLOAD_MS, intervalMs: 50 });
      await same(place, root);
    });

    await step("the second computer has the same folder, byte for byte, the environment values, and nothing else of what stays", "state.md §10.2, §10.3; values.md §10", async () => {
      await waitFor("the environment values", () => (tree(place).get(VALUES) === tree(root).get(VALUES) ? true : undefined), { timeoutMs: SYNC_MS });
      expect([...tree(place).keys()].filter((p) => STAYS.test(p))).toEqual([VALUES]);
      await waitFor("the page counts them", async (seen) => {
        const mine = (seen.value = (await phone.values()).computers?.find((c) => c.deviceId === second.deviceId)) as ValuesComputer | undefined;
        return mine?.projects === 1 && mine.here === 1 && mine.waits.length === 0 ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      expect(await git(join(place, "app"), "status", "--porcelain")).toBe(await git(join(root, "app"), "status", "--porcelain"));
      expect((await git(join(place, "app"), "status", "--porcelain")).split("\n").sort().filter((l) => l !== "")).toEqual([" D src/part-3/file-3.ts", " M src/part-2/file-2.ts", "?? src/new.ts", "M  src/part-1/file-1.ts"]);
      expect(await git(join(place, "app"), "log", "--format=%H %s")).toBe(await git(join(root, "app"), "log", "--format=%H %s"));
    });

    await step("the first computer's files were never touched", "D-725", async () => {
      const now = written(root);
      delete now["written-meanwhile.md"];
      expect(now).toEqual(before);
    });

    await step("the conversation is there, the first computer's setup is kept, and no session moved", "state.md §13; D-390; D-450", async () => {
      const there = await waitFor("the conversation is on the second computer", () => findTranscript(second.claudeConfigDir, conversation) ?? undefined, { timeoutMs: SYNC_MS });
      const here = findTranscript(laptop.claudeConfigDir, conversation) as string;
      expect(normalizedTranscript(there, [[place, "<folder>"], [second.home, "<home>"]])).toEqual(normalizedTranscript(here, [[root, "<folder>"], [laptop.home, "<home>"]]));
      const setup = (await phone.bearer<{ entries: Entry[] }>(laptop.deviceToken(), "GET", "/v1/ns/agt_claude/index?limit=1000&prefix=config")).body.entries;
      expect(setup.map((e) => e.path)).toEqual(expect.arrayContaining(["config/CLAUDE.md", "config/skills/pdf/SKILL.md"]));
      const ss = await sessionAt(phone, laptop, conversation);
      expect([ss.state, ss.where, ss.lastHolderDeviceId]).toEqual(["idle", "laptop", firstId]);
    });

    const list = await devices();
    expect(list.map((d) => [d.name, d.kind, d.primary]).sort(), "one more computer in the list").toEqual([["MacBook-Air", "laptop", false], [LAPTOP_NAME, "laptop", true], ["e2e-machine", "machine", false]].sort());
    await waitFor("the card is gone", async () => ((await phone.joins()).length === 0 ? true : undefined), { timeoutMs: 30_000 });
  }, 420_000);

  it("both computers work, and a session goes there and back", async () => {
    const { phone, boot } = stack();
    const laptop = first();
    const [root, place] = [laptop.spacePath, second.spacePath];
    const [firstId, secondId] = [boot.laptop.device.deviceId, second.deviceId as string];

    await step("edits go both ways", "A1", async () => {
      put(root, "app/src/new.ts", "export const fresh = 'from the first';\n");
      put(place, "app/src/part-4/file-4.ts", "export const n4 = 'from the second';\n");
      rmSync(join(place, "app/src/part-5/file-5.ts"));
      await waitFor("each has the other's edit", () => {
        const [a, b] = [synced(root), synced(place)];
        const edited = a.get("app/src/part-4/file-4.ts") === sha256("export const n4 = 'from the second';\n") && b.get("app/src/new.ts") === sha256("export const fresh = 'from the first';\n");
        return edited && !a.has("app/src/part-5/file-5.ts") && differences(a, b).length === 0 ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      expect([...synced(root).keys()].filter((p) => CONFLICT_COPY.test(p))).toEqual([]);
    });

    if (!sessionsOn)
      await step("the conversation of the first one goes on at the second, and comes back", "a typed session (state.md §13.4, §13.9)", async () => {
        const turn = async (from: typeof laptop, to: typeof laptop, file: string, says: string) => {
          await comesTo(phone, "claude", conversation, from, to);
          put(to.spacePath, `notes/${file}`, `${says}\n`);
          await talks("claude", to, "", [says], conversation);
          typed.push(says);
        };
        await turn(laptop, second, "s1.md", "one, on the second");
        await turn(second, laptop, "s2.md", "two, on the first");
        await turn(laptop, second, "s3.md", "three, on the second again");
        await comesTo(phone, "claude", conversation, second, laptop);
        for (const l of [laptop, second]) expect(knownAt("claude", l, conversation), `every word, once, on ${l.o.deviceName}`).toEqual(withReplies(...typed));
        expect([laptop, second].map((l) => sessionFiles("claude", l).size), "and it stayed one session").toEqual([1, 1]);
        await same(root, place);
        expect(["s1.md", "s2.md", "s3.md"].map((f) => existsSync(join(root, "notes", f)))).toEqual([true, true, true]);
        const ss = await sessionAt(phone, laptop, conversation);
        expect([ss.state, ss.where, ss.lastHolderDeviceId]).toEqual(["idle", "laptop", secondId]);
      });
    else await step("a session of the second one shows on the phone, moves to the first and back", "run-on (modes.md §4.1); D-450", async () => {
      const id = await startSession(secondId, "fake:write notes/s1.md on the second\nfake:echo one, on the second");
      await idleAt(id, secondId, "one, on the second");
      const turn = async (deviceId: string, file: string, says: string) => {
        expect((await phone.runOn(id, deviceId)).status).toBe(202);
        await phone.prompt(id, `fake:write notes/${file} ${says}\nfake:echo ${says}`);
        await idleAt(id, deviceId, says);
      };
      await turn(firstId, "s2.md", "two, on the first");
      await turn(secondId, "s3.md", "three, on the second again");
      await same(root, place);
      expect(["s1.md", "s2.md", "s3.md"].map((f) => existsSync(join(root, "notes", f)))).toEqual([true, true, true]);
      const ran = (await phone.allEvents(id)).filter((e) => e.type === "turn.started").map((e) => e.deviceId);
      expect(ran, "each prompt ran on one computer").toEqual([secondId, firstId, secondId]);
    });
  }, 300_000);

  it("removed on the phone, nothing more reaches it; it joins again as a new device", async () => {
    const { phone } = stack();
    const [root, place] = [first().spacePath, second.spacePath];
    const old = second.deviceId as string;

    await step("the phone removes it", "DELETE /v1/devices/{id}", async () => {
      await phone.removeDevice(old);
      put(root, "after-the-removal.md", "not for the second computer\n");
      put(place, "written-while-out.md", "on the second computer, while it was out\n");
      await waitFor("the hub has the first one's file", async () => ((await hub()).entries.some((e) => e.path === "after-the-removal.md") ? true : undefined), { timeoutMs: SYNC_MS });
      await sleep(5_000);
      expect(existsSync(join(place, "after-the-removal.md"))).toBe(false);
      expect((await hub()).entries.some((e) => e.path === "written-while-out.md"), "and nothing comes from it").toBe(false);
      expect(synced(place).has("app/run.sh"), "its files stay where they are").toBe(true);
      // Somebody makes room there: it is no workspace any more.
      rmSync(join(place, "app/src/part-6"), { recursive: true });
      expect(existsSync(join(second.claudeConfigDir, MEMORY))).toBe(true);
      rmSync(join(second.claudeConfigDir, MEMORY));
    });

    await step("it joins again, in the same folder, and what went there meanwhile is deleted nowhere", "D-723, D-725", async () => {
      const line = await phone.addComputer();
      const run = second.join(`localhost/${line.code}`);
      const number = await run.number();
      await phone.letIn((await card()).requestId, number);
      const screen = await run.ok();
      expect(screen).toContain(`This computer was signed out of ${SPACE_NAME}. It joins again.`);
      expect(second.spacePath).toBe(place);
      expect(second.deviceId).not.toBe(old);
      await second.waitConnected();
      await same(root, place);
      expect(existsSync(join(root, "written-while-out.md"))).toBe(true);
      expect(existsSync(join(place, "after-the-removal.md"))).toBe(true);
      expect([root, place].map((folder) => existsSync(join(folder, "app/src/part-6/file-6.ts")))).toEqual([true, true]);
      await waitFor("the agent's memory is back", () => (existsSync(join(second.claudeConfigDir, MEMORY)) ? true : undefined), { timeoutMs: SYNC_MS });
      expect(existsSync(join(first().claudeConfigDir, MEMORY))).toBe(true);
      expect((await deviceOf(second))?.name).toBe("MacBook-Air");
      expect([...synced(root).keys()].filter((p) => CONFLICT_COPY.test(p))).toEqual([]);
    });
  }, 300_000);

  it("by the Cloudflare account, with the first computer off: another name, and a folder beside the one that is there", async () => {
    const s = stack();
    const { phone } = s;
    await first().stop();
    const root = first().spacePath;
    const third = s.newComputer(HOSTNAME);
    put(third.home, "dev/mine.txt", "was here before\n");
    const mine = written(join(third.home, "dev"));
    const list = await devices();

    const run = third.join(SPACE_NAME.toLowerCase());
    await step("a wrong number lets nobody in", "D-722, D-723", async () => {
      const number = await run.number();
      const asks = await card();
      expect([asks.name, asks.via]).toEqual(["MacBook-Air", "account"]);
      await phone.letIn(asks.requestId, String((Number(number) + 1) % 1000).padStart(3, "0"));
      const next = await run.number(2);
      expect(run.screen).toContain("That was not the number on this computer. Nothing was let in.");
      expect([third.deviceId, (await devices()).length, existsSync(join(third.home, "dev-2"))]).toEqual([null, list.length, false]);
      const again = await card();
      expect([again.requestId, again.wrongNumbers]).toEqual([asks.requestId, 1]);
      await phone.letIn(again.requestId, next);
    });
    const screen = await step("the right one does", "D-721, D-724, D-725", () => run.ok());
    expect(screen).toContain(`Found ${SPACE_NAME}, made on ${LAPTOP_NAME}`);
    expect(screen).toContain(`This computer is MacBook-Air 2 in ${SPACE_NAME}`);
    expect(screen).toContain("~/dev has files already, and they stay as they are. Your workspace goes to ~/dev-2.");
    expect(third.cloudflareCalls.filter((c) => /login|putSecrets|logout|deploy/.test(c))).toEqual(["wrangler.login", "wrangler.putSecrets", "wrangler.logout"]);

    await step("it has all of it, without the first computer", "A1, A2", async () => {
      expect(third.spacePath).toBe(join(third.home, "dev-2"));
      await third.waitConnected();
      await same(second.spacePath, third.spacePath, DOWNLOAD_MS);
      expect(differences(synced(root), synced(third.spacePath)), "as the first one left it").toEqual([]);
      await waitFor("the environment values, from the second computer", () => (tree(third.spacePath).get(VALUES) === tree(root).get(VALUES) ? true : undefined), { timeoutMs: SYNC_MS });
      expect([...tree(third.spacePath).keys()].filter((p) => STAYS.test(p))).toEqual([VALUES]);
      expect(written(join(third.home, "dev")), "what was there stays as it was").toEqual(mine);
      await waitFor("the conversation is there too", () => findTranscript(third.claudeConfigDir, conversation) ?? undefined, { timeoutMs: SYNC_MS });
      if (!sessionsOn) {
        await comesTo(phone, "claude", conversation, second, third);
        expect(knownAt("claude", third, conversation), "with every word, also of the computer that was off when it joined").toEqual(withReplies(...typed));
      }
      expect((await deviceOf(third))?.name).toBe("MacBook-Air 2");
    });

    await step("the second and the third work together, and the first catches up when it is back", "A1", async () => {
      put(third.spacePath, "from-the-third.md", "hello\n");
      await same(third.spacePath, second.spacePath);
      await first().start();
      await same(third.spacePath, root);
    });
  }, 420_000);
});
