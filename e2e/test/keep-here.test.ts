// "Keep on this computer only" and "Sync again" as people have them (keep-here.md): two computers and a server with the
// real hub, daemons and runner, and no sessions of our own. The first part looks for the words of a private project in all
// that the hub got and holds; the second one counts every file on every disk; the third one takes computers away and back.
// The agents are played (src/typed.ts), and the server and its provider are stand-ins (provider-tools.ts).
import { spawn } from "node:child_process";
import { randomBytes, randomUUID } from "node:crypto";
import { appendFileSync, chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";
import type { Laptop } from "../src/instances.ts";
import { git, Keeping, KINDS, makeProject, MARKS, put, SYNC_MS, synced, tree } from "../src/kept-world.ts";
import { find, sha256, wordsIn, type Hub } from "../src/markers.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import { CONFLICT_COPY, step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { codexHome, sessionFiles, TypedClaude, TypedCodex } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const HOUR = 3_600_000;
/** Longer than each thing that a daemon does in rounds: its files, its conversations and its report. */
const QUIET_MS = 15_000;
/** A word that stands nowhere else. */
const word = (name: string): string => `${name}${randomBytes(5).toString("hex")}`;
const marked = (dir: string): string[] => MARKS.filter((m) => existsSync(join(dir, m)));
const copies = (dir: string): string[] => Object.keys(tree(dir)).filter((p) => CONFLICT_COPY.test(p));

if (gate.binaries === null) it.skip(`keeping a project here waits for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("a project that was kept before the first upload", () => {
  const [PRIVATE, OPEN] = [word("private"), word("open")];
  const oldId = randomUUID();
  /** Claude's folder for what it keeps of a project. */
  const own = (l: Laptop, folder: string) => join(l.claudeConfigDir, "projects", realpathSync(join(l.spacePath, folder)).normalize("NFC").replace(/[^A-Za-z0-9]/g, "-"));

  const stack = useStack(() =>
    startStack({
      env,
      binaries: gate.binaries,
      sessions: "off",
      recorded: true,
      clock: true,
      routerVars: { LUNAFOLD_MACHINE_PROVIDER: "none" },
      // What setup does with the names that the person picks, before the background program starts for the first time.
      beforeLaptop: async (l) => {
        const codex = join(l.o.stubs.binDir, "codex");
        writeFileSync(codex, '#!/bin/sh\n[ "$*" = --version ] && echo "codex-cli 0.180.0" && exit 0\nexit 3\n');
        chmodSync(codex, 0o755);
        mkdirSync(codexHome(l), { recursive: true, mode: 0o700 });
        for (const w of [PRIVATE, OPEN]) {
          const folder = makeProject(l, w);
          // A conversation from before Lunafold was there.
          const old = await TypedClaude.open(l, folder, undefined, { hooks: false });
          await old.says(`${w}_older`);
          await old.exit();
        }
        expect(await l.cliOk("projects", "--keep-here", `${PRIVATE}_folder`)).toContain(`${PRIVATE}_folder`);
      },
    }),
  );
  const keeping = new Keeping(stack);
  const parts = () => {
    const s = stack();
    const hub: Hub = { state: join(s.router.options.dir, "state"), logs: [join(s.logsDir, "router.log"), join(s.router.options.dir, "wrangler-logs")], wire: s.wire! };
    return { s, l: s.laptop!, hub };
  };

  it("leaves nothing of itself at the hub: no word, no name, no file, no conversation, in no request and in no log", async () => {
    const { s, l, hub } = parts();
    const [secret, open] = [`${PRIVATE}_folder`, `${OPEN}_folder`];
    expect(marked(join(l.spacePath, secret))).toEqual([MARKS[0]]);
    await keeping.placed(l, secret, "here");

    await step("both projects get the same work", "typed.ts; agents.md §4.1", async () => {
      for (const [w, folder] of [[PRIVATE, secret], [OPEN, open]] as const) {
        const claude = await TypedClaude.open(l, folder);
        expect(await claude.says(`${w}_claude`)).toBeNull();
        await claude.exit();
        const codex = await TypedCodex.open(l, folder);
        await codex.says(`${w}_codex`);
        await codex.exit();
        // The second session that Lunafold makes of one: the same lines under an id of its own.
        const from = sessionFiles("claude", l).get(claude.sid)!;
        writeFileSync(join(dirname(from), `${oldId.slice(0, -1)}${w === PRIVATE ? "a" : "b"}.jsonl`), readFileSync(from, "utf8").replaceAll(claude.sid, `${oldId.slice(0, -1)}${w === PRIVATE ? "a" : "b"}`).replaceAll(`${w}_claude`, `${w}_second`), { mode: 0o600 });
        // Its plan, its task list and what the agent noted of the project.
        const last = JSON.parse(readFileSync(from, "utf8").trimEnd().split("\n").findLast((x) => x.includes('"uuid"'))!) as Record<string, unknown>;
        appendFileSync(from, `${JSON.stringify({ ...last, parentUuid: last.uuid, uuid: randomUUID(), slug: `${w}-slug` })}\n`);
        put(l.claudeConfigDir, `plans/${w}-slug.md`, `${w}_plan\n`);
        put(l.claudeConfigDir, `tasks/${claude.sid}/1.json`, `${JSON.stringify({ id: "1", subject: `${w}_task`, status: "pending" })}\n`);
        put(own(l, folder), "memory/MEMORY.md", `${w}_memory\n`);
        l.trustInClaude(join(l.spacePath, folder));
        // A program that listens there.
        const port = env.portBase + (w === PRIVATE ? 10 : 12);
        const web = spawn(process.execPath, ["-e", `require("node:http").createServer((q, r) => r.end("${w}_port")).listen(${port}, "127.0.0.1")`], { cwd: join(l.spacePath, folder), stdio: "ignore", env: {} });
        onTestFinished(() => void web.kill("SIGKILL"));
      }
    });
    await step("two sessions go on in the private project", "keep-here.md §2, rule 2", async () => {
      for (const [from, before] of [["", `${OPEN}_top`], [open, `${OPEN}_went`]] as const) {
        const t = await TypedClaude.open(l, from);
        expect(await t.says(before)).toBeNull();
        const file = sessionFiles("claude", l).get(t.sid)!;
        await t.exit();
        // The hub has it before it goes there: what is private begins with the next line.
        await waitFor(`the hub has ${before}`, () => (find({ ...hub, logs: [] }, [before]).some((f) => f.includes("the bytes of")) ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 2_000 });
        const last = JSON.parse(readFileSync(file, "utf8").trimEnd().split("\n").findLast((x) => x.includes('"uuid"'))!) as Record<string, unknown>;
        const line = (type: string, content: unknown) => `${JSON.stringify({ ...last, type, uuid: randomUUID(), parentUuid: last.uuid, cwd: realpathSync(join(l.spacePath, secret)), timestamp: new Date().toISOString(), message: { role: type, content } })}\n`;
        appendFileSync(file, line("user", `${PRIVATE}_inside`) + line("assistant", [{ type: "text", text: `${PRIVATE}_answer` }]));
      }
    });
    await step("and more is written in both", "state.md §8.1", async () => {
      for (const [w, folder] of [[PRIVATE, secret], [OPEN, open]] as const) {
        const dir = join(l.spacePath, folder);
        put(dir, "notes/late.md", `${w}_late\n`);
        git(l, dir, "checkout", "-q", "-b", `${w}_second_branch`);
        git(l, dir, "add", ".");
        git(l, dir, "commit", "-q", "-m", `${w}_later`);
      }
    });

    // The search finds each kind of thing of the project that syncs, so it would find the other one's.
    const kinds = [...KINDS, "older", "claude", "codex", "second", "plan", "task", "memory", "late", "later", "second_branch", "top", "went"];
    await step("the hub has all of the open project", "holds only if the search works", () =>
      waitFor("every word of the open project", (seen) => {
        const found = find(hub, kinds.map((k) => `${OPEN}_${k}`));
        const missing = kinds.filter((k) => !found.some((f) => f.endsWith(`${OPEN}_${k}`)));
        seen.value = missing;
        return missing.length === 0 ? true : undefined;
      }, { timeoutMs: 2 * SYNC_MS, intervalMs: 3_000 }));
    const places = find(hub, [OPEN]);
    for (const place of [/^the table /, /^the bytes of .*blobs/, /\/commit: /, /^messages on /]) expect(places.some((p) => place.test(p)), `${place} in ${places.slice(0, 20).join("\n")}`).toBe(true);
    const hash = sha256(Buffer.from(`${OPEN}_late\n`));
    expect(find(hub, [hash]).length, "a file is found by its hash too").toBeGreaterThan(0);
    await sleep(QUIET_MS);

    await step("a checkpoint is written into the bucket", "state.md §7.5", async () => {
      await s.router.later(25 * HOUR);
      await l.waitConnected();
      await waitFor("a checkpoint", () => (find({ ...hub, logs: [] }, [`checkpoints/${s.spaceNs}/`]).length > 0 ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 2_000 });
    });
    const files = Object.values(tree(join(l.spacePath, secret)));
    // An empty file, and one that git writes the same into every repository, is no word of this project.
    const both = new Set(Object.values(tree(join(l.spacePath, open))));
    expect(find(hub, [PRIVATE, ...files.filter((h) => !both.has(h))])).toEqual([]);
    expect(await keeping.closed(), "the hub was asked to close nothing").toEqual([]);
    const mac = (await s.phone.devices()).find((d) => d.kind === "laptop") as unknown as { keptHere?: number };
    expect(mac.keptHere, "it knows a number").toBe(1);
  }, 600_000);

  it("stays private under another name, and goes up like a new one after Sync again", async () => {
    const { l, hub } = parts();
    const [from, to] = [`${PRIVATE}_folder`, `${PRIVATE}_moved`];
    await l.stop();
    renameSync(join(l.spacePath, from), join(l.spacePath, to));
    await l.start();
    await keeping.placed(l, to, "here");
    put(join(l.spacePath, to), "after-the-move.md", `${PRIVATE}_after\n`);
    await sleep(QUIET_MS);
    expect(find(hub, [PRIVATE])).toEqual([]);
    await keeping.syncAgain(l, to);
    await waitFor("the hub has it now", async (seen) => {
      const [here, there] = [synced(join(l.spacePath, to)), await keeping.hubBytes(to).catch(() => ({}))];
      seen.value = Object.keys(here).filter((p) => (there as Record<string, string>)[p] !== here[p]);
      return (seen.value as string[]).length === 0 ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 1_000 });
    expect(marked(join(l.spacePath, to))).toEqual([]);
    expect(find(hub, [`${PRIVATE}_after`]).length).toBeGreaterThan(0);
  }, 400_000);
});

describe.skipIf(gate.binaries === null)("a project that two computers and a server have", () => {
  const t = ownServer(useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", recorded: true, clock: true, ownServer: { provider: "aws" } })));
  const keeping = new Keeping(() => t.parts().s);
  let second: Laptop;
  const roots = () => {
    const { laptop, root } = t.parts();
    return [laptop.spacePath, second.spacePath, root];
  };
  const dirs = (folder: string) => roots().map((r) => join(r, folder));
  const level = () => keeping.level(roots());
  /** A project of the first computer that all three have. */
  async function shared(name: string): Promise<string> {
    const { laptop } = t.parts();
    const folder = await keeping.makeShared(laptop, word(name), { "a.md": "a, first\n", "b.md": "b, first\n", "gone.md": "a file that somebody deletes\n" });
    await level();
    await keeping.same(dirs(folder), (f) => f["gone.md"] !== undefined && f[".git/HEAD"] !== undefined);
    return folder;
  }
  /** Everybody heard that it is closed. */
  const closedOn = async (folder: string, ...others: Laptop[]) => {
    for (const l of others) await keeping.placed(l, folder, "elsewhere");
    await waitFor("the server's mark", () => (marked(join(t.parts().root, folder)).length > 0 ? true : undefined), { timeoutMs: SYNC_MS });
  };

  beforeAll(async () => {
    second = await t.parts().s.addLaptop("e2e-desktop");
    await t.ready();
    await keeping.serverLevels(t.parts().laptop);
    await level();
  }, 300_000);

  it("kept: the folders on all three stay as they are, nobody sends any more, and the hub keeps what it had", async () => {
    const { s, laptop } = t.parts();
    const folder = await shared("click");
    const [before, hub, bytes] = [dirs(folder).map(tree), await keeping.hub(folder), await keeping.hubBytes(folder)];
    expect(bytes).toEqual(synced(dirs(folder)[0]!));
    const answer = await keeping.keep(laptop, folder);
    expect(answer).toMatchObject({ state: "kept", hubCopy: true, others: true });
    await closedOn(folder, second);
    expect((await keeping.closed()).map((k) => [k.path, k.deviceId])).toEqual([[folder, s.boot.laptop.device.deviceId]]);
    expect(dirs(folder).map(tree)).toEqual(before);
    expect(dirs(folder).map(marked)).toEqual([[MARKS[0]], [MARKS[0]], [MARKS[0]]]);

    const [from, late] = [s.wire!.sent.length, word("late")];
    dirs(folder).forEach((dir, i) => {
      put(dir, "a.md", `${late} on ${i}\n`);
      put(dir, `new-${i}.md`, `${late} new on ${i}\n`);
      rmSync(join(dir, "gone.md"));
    });
    const after = dirs(folder).map(tree);
    await level();
    await sleep(QUIET_MS);
    await level();
    expect(dirs(folder).map(tree), "each folder is as its own computer left it").toEqual(after);
    expect(await keeping.hub(folder)).toEqual(hub);
    expect(await keeping.hubBytes(folder)).toEqual(bytes);
    // Not one request names the folder, and the new words are nowhere. A server that has the whole folder sends no list of its own
    // projects either (keep-here.md §1, whole-folder.md §1).
    const names = (sent: NonNullable<typeof s.wire>["sent"]) => sent.filter((x) => wordsIn(x.bytes, [folder, late]).length > 0).map((x) => x.what);
    expect(names(s.wire!.sent.slice(from))).toEqual([]);
    expect(names(s.wire!.sent.slice(0, from)).length, "what was sent before names it, so it can be found").toBeGreaterThan(0);
    expect(find({ state: join(s.router.options.dir, "state"), logs: [join(s.logsDir, "router.log")], wire: s.wire! }, [late])).toEqual([]);
    expect(find({ state: join(s.router.options.dir, "state"), logs: [], wire: s.wire! }, [folder]).length, "the search finds what is there").toBeGreaterThan(0);
  }, 500_000);

  it("synced again after an hour, with edits on both computers: every file is there, and no copy of a file that one side changed", async () => {
    const { s, laptop } = t.parts();
    const folder = await shared("hour");
    await keeping.keep(laptop, folder);
    await closedOn(folder, second);
    const [a, b] = dirs(folder) as [string, string, string];
    put(a, "a.md", "a, from the first computer\n");
    put(a, "only-first.md", "made on the first\n");
    rmSync(join(a, "gone.md"));
    put(b, "b.md", "b, from the second computer\n");
    put(b, "only-second.md", "made on the second\n");
    await s.router.later(HOUR);
    for (const l of [laptop, second]) await l.waitConnected();
    await level();
    await keeping.syncAgain(laptop, folder);
    const all = await keeping.same(dirs(folder), (f) => f["only-second.md"] !== undefined && f["only-first.md"] !== undefined && f["gone.md"] === undefined);
    expect([all["a.md"], all["b.md"]]).toEqual(["a, from the first computer\n", "b, from the second computer\n"].map((x) => sha256(Buffer.from(x))));
    expect(dirs(folder).flatMap(copies)).toEqual([]);
    expect(dirs(folder).flatMap(marked)).toEqual([]);
    expect(await keeping.hubBytes(folder)).toEqual(all);
    for (const l of [laptop, second]) await keeping.placed(l, folder, "all");
  }, 500_000);

  it("refused to a page, kept on the computer, and changed on both sides meanwhile: both files stay", async () => {
    const { laptop } = t.parts();
    const folder = await shared("both");
    await keeping.refusedToPage(laptop, folder);
    expect(await keeping.keep(laptop, folder)).toEqual({ state: "kept", hubCopy: true, others: true });
    await closedOn(folder, second);
    const [a, b] = dirs(folder) as [string, string, string];
    put(a, "a.md", "the first's own\n");
    put(b, "a.md", "the second's own\n");
    await keeping.syncAgain(laptop, folder);
    const want = ["the first's own\n", "the second's own\n"].map((x) => sha256(Buffer.from(x))).sort();
    const all = await keeping.same(dirs(folder), (f) => want.every((h) => Object.values(f).includes(h)));
    expect(Object.entries(all).filter(([p]) => p === "a.md" || p.startsWith("a (conflict")).map(([, h]) => h).sort()).toEqual(want);
  }, 400_000);

  it("synced again on the other computer: it opens for all but the one that keeps it, and only what was deleted elsewhere goes from a disk", async () => {
    const { laptop } = t.parts();
    const folder = await shared("other");
    const [a, b, c] = dirs(folder) as [string, string, string];
    // Deleted right before the click, while the other computer is off.
    await second.stop();
    rmSync(join(a, "gone.md"));
    await waitFor("the hub heard of the delete", async () => ((await keeping.hub(folder))["gone.md"] === undefined ? true : undefined), { timeoutMs: SYNC_MS });
    await keeping.keep(laptop, folder);
    put(a, "a.md", "private from here on\n");
    await second.start();
    await closedOn(folder, second);
    expect(existsSync(join(b, "gone.md")), "it was off when the file was deleted").toBe(true);
    rmSync(join(b, "b.md")); // while it stood still
    put(b, "more.md", "more on the second\n");
    const kept = tree(a);
    await keeping.syncAgain(second, folder);
    await keeping.placed(second, folder, "all");
    const all = await keeping.same([b, c], (f) => f["gone.md"] === undefined && f["b.md"] !== undefined && f["more.md"] !== undefined);
    expect(all["a.md"]).toBe(sha256(Buffer.from("a, first\n")));
    await level();
    expect(tree(a), "the folder that is kept").toEqual(kept);
    expect(await keeping.placed(laptop, folder, "here")).toMatchObject({ place: "here" });
    // The two sides go on without each other.
    put(b, "more.md", "even more\n");
    await keeping.same([b, c], (f) => f["more.md"] === sha256(Buffer.from("even more\n")));
    await level();
    expect(tree(a)).toEqual(kept);
  }, 500_000);

  it("synced again after the other computer's copy was cleared away: it comes back there, and nobody loses anything", async () => {
    const { laptop } = t.parts();
    const folder = await shared("cleared");
    await keeping.keep(laptop, folder);
    await closedOn(folder, second);
    const [a, b] = dirs(folder) as [string, string, string];
    const before = synced(a);
    rmSync(b, { recursive: true });
    await level();
    await keeping.syncAgain(laptop, folder);
    expect(await keeping.same(dirs(folder))).toEqual(before);
    await sleep(QUIET_MS);
    expect(dirs(folder).map(synced)).toEqual([before, before, before]);
  }, 400_000);

  it("synced again while the other computer is off: what was renamed and deleted since does not come back from there", async () => {
    const { s, laptop } = t.parts();
    const folder = await shared("away");
    const [a] = dirs(folder) as [string, string, string];
    put(a, "photos/one.txt", "one\n");
    git(laptop, a, "branch", "feature");
    await level();
    await keeping.same(dirs(folder), (f) => f["photos/one.txt"] !== undefined && f[".git/refs/heads/feature"] !== undefined);
    await keeping.keep(laptop, folder);
    await closedOn(folder, second);
    await second.stop();
    renameSync(join(a, "a.md"), join(a, "renamed.md"));
    renameSync(join(a, "photos"), join(a, "pictures"));
    rmSync(join(a, "gone.md"));
    git(laptop, a, "branch", "-q", "-D", "feature");
    const want = synced(a);
    await keeping.syncAgain(laptop, folder);
    await waitFor("the hub has what the first computer has", async (seen) => {
      const hub = Object.keys(await keeping.hub(folder)).filter((p) => want[p] === undefined);
      seen.value = hub;
      return hub.length === 0 ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 1_000 });
    await s.router.later(48 * HOUR);
    await laptop.waitConnected();
    await second.start();
    await second.waitConnected();
    await keeping.placed(second, folder, "all");
    await level();
    expect(await keeping.same(dirs(folder))).toEqual(want);
    await sleep(QUIET_MS);
    expect(dirs(folder).map(synced)).toEqual([want, want, want]);
  }, 500_000);

  it("synced again on the other computer, which works on, and later where it was kept: what is missing there comes again, and nothing goes elsewhere", async () => {
    const { laptop } = t.parts();
    const folder = await shared("later");
    const [a, b, c] = dirs(folder) as [string, string, string];
    await keeping.keep(laptop, folder);
    await closedOn(folder, second);
    rmSync(join(a, "gone.md"));
    rmSync(join(a, "src"), { recursive: true });
    await keeping.syncAgain(second, folder);
    await keeping.placed(second, folder, "all");
    put(b, "work.md", "the second computer works on\n");
    const live = await keeping.same([b, c], (f) => f["work.md"] !== undefined);
    await keeping.syncAgain(laptop, folder);
    await keeping.placed(laptop, folder, "all");
    expect(await keeping.same(dirs(folder))).toEqual(live);
    await sleep(QUIET_MS);
    expect(dirs(folder).map(synced)).toEqual([live, live, live]);
  }, 400_000);

  it("a folder without git is kept too, and a repository that is made there later does not have the mark", async () => {
    const { laptop } = t.parts();
    const folder = word("diary");
    put(laptop.spacePath, `${folder}/today.md`, "today\n");
    await keeping.brought(laptop, folder);
    await level();
    await keeping.same(dirs(folder));
    const [a] = dirs(folder) as [string, string, string];
    await keeping.keep(laptop, folder);
    await closedOn(folder, second);
    expect(dirs(folder).map(marked)).toEqual([[MARKS[1]], [MARKS[1]], [MARKS[1]]]);
    git(laptop, a, "init", "-q");
    expect(git(laptop, a, "status", "--porcelain")).toBe("?? today.md\n");
    await keeping.placed(laptop, folder, "here");
    await keeping.syncAgain(laptop, folder);
    await keeping.same(dirs(folder), (f) => f[".git/HEAD"] !== undefined);
    await waitFor("the marks go", () => (dirs(folder).flatMap(marked).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
  }, 400_000);

  it("a computer that was off sends nothing of an edit and a session that went on there, and keeps both", async () => {
    const { s, laptop } = t.parts();
    const folder = await shared("off");
    const said = word("said");
    const claude = await TypedClaude.open(second, folder);
    expect(await claude.says(`${said}_before`)).toBeNull();
    await claude.exit();
    const hub = { state: join(s.router.options.dir, "state"), logs: [join(s.logsDir, "router.log")], wire: s.wire! };
    await waitFor("the hub has the session", () => (find(hub, [`${said}_before`]).some((f) => f.startsWith("the bytes of")) ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 2_000 });
    await second.stop();
    await keeping.keep(laptop, folder);
    const b = join(second.spacePath, folder);
    put(b, "a.md", `${said}_edit\n`);
    const again = await TypedClaude.open(second, folder, claude.sid, { hooks: false });
    await again.says(`${said}_after`);
    await again.exit();
    await second.start();
    await closedOn(folder, second);
    await level();
    await sleep(QUIET_MS);
    expect(find(hub, [`${said}_edit`, `${said}_after`])).toEqual([]);
    expect(readFileSync(join(b, "a.md"), "utf8")).toBe(`${said}_edit\n`);
    expect(readFileSync(sessionFiles("claude", second).get(claude.sid)!, "utf8")).toContain(`${said}_after`);
    expect(copies(b)).toEqual([]);
  }, 500_000);

  it("the same name on two computers, one of them kept: the other one syncs, and the two never meet", async () => {
    const { laptop } = t.parts();
    const folder = word("twin");
    put(laptop.spacePath, `${folder}/.git/HEAD`, "ref: refs/heads/main\n");
    // It is kept before anything of it went up.
    await laptop.control.pause();
    put(laptop.spacePath, `${folder}/mine.md`, "of the first computer\n");
    expect((await keeping.click(laptop, folder)).state, "nothing can be asked meanwhile").toBe("stopping");
    await laptop.control.resume();
    await keeping.placed(laptop, folder, "here");
    await level();
    expect(existsSync(join(second.spacePath, folder))).toBe(false);
    const [a, b, c] = dirs(folder) as [string, string, string];
    put(b, ".git/HEAD", "ref: refs/heads/other\n");
    put(b, "theirs.md", "of the second computer\n");
    await keeping.brought(second, folder);
    await keeping.same([b, c], (f) => f["theirs.md"] !== undefined);
    await level();
    expect(Object.keys(tree(a)).sort()).toEqual([".git/HEAD", "mine.md"]);
    expect(Object.keys(tree(b)).sort()).toEqual([".git/HEAD", "theirs.md"]);
    expect(readFileSync(join(a, ".git/HEAD"), "utf8")).toBe("ref: refs/heads/main\n");
    await keeping.placed(laptop, folder, "here");
    await keeping.placed(second, folder, "all");
  }, 400_000);

  it("a server that starts two days after Sync again goes on by itself", async () => {
    const { s, laptop, server } = t.parts();
    const folder = await shared("days");
    await keeping.keep(laptop, folder);
    await closedOn(folder, second);
    await server.turn(false);
    const [a, , c] = dirs(folder) as [string, string, string];
    put(a, "a.md", "written while it was off\n");
    await keeping.syncAgain(laptop, folder);
    await keeping.same(dirs(folder).slice(0, 2), (f) => f["a.md"] === sha256(Buffer.from("written while it was off\n")));
    expect(marked(c), "the server has not heard of it").toEqual([MARKS[0]]);
    await s.router.later(48 * HOUR);
    for (const l of [laptop, second]) await l.waitConnected();
    await server.turn(true);
    await keeping.same(dirs(folder), (f) => f["a.md"] === sha256(Buffer.from("written while it was off\n")));
    await waitFor("the server's mark goes", () => (marked(c).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
    expect(copies(c)).toEqual([]);
  }, 500_000);

  it("a server that is added while it is kept hears its name alone, and after Sync again it has the whole project, as one that was off", async () => {
    const { s, laptop, server } = t.parts();
    const inside = word("inside");
    const folder = await keeping.makeShared(laptop, word("later"), { "a.md": "a, first\n", "gone.md": "a file that somebody deletes\n", [`${inside}.md`]: `${inside}\n` });
    await level();
    await keeping.same(dirs(folder), (f) => f[`${inside}.md`] !== undefined && f[".git/HEAD"] !== undefined);
    await keeping.keep(laptop, folder);
    await closedOn(folder, second);
    await server.turn(false);
    const [a, , c] = dirs(folder) as [string, string, string];
    put(c, "server.md", "written on the server while the folder was kept\n");
    const added = await s.addServer("late-box");
    const root = added.runner.spaceRoot(s.space.davName);
    put(laptop.spacePath, `${inside.replace("inside", "beside")}.txt`, "another file\n");
    await waitFor("the new server has the other files", () => (existsSync(join(root, `${inside.replace("inside", "beside")}.txt`)) ? true : undefined), { timeoutMs: SYNC_MS });
    await sleep(QUIET_MS);
    expect(existsSync(join(root, folder)), "nothing of the folder is there").toBe(false);
    // Not in its state either: the hub never told it what is in there.
    const all = [root, added.runner.stateDir].flatMap((dir) => readdirSync(dir, { recursive: true, withFileTypes: true }).map((e) => ({ e, path: join(e.parentPath, e.name) })));
    expect(all.filter(({ e, path }) => path.includes(inside) || (e.isFile() && readFileSync(path).includes(inside))).map(({ path }) => path)).toEqual([]);

    put(a, "a.md", "written while it was kept\n");
    rmSync(join(a, "gone.md"));
    await keeping.syncAgain(laptop, folder);
    await server.turn(true);
    const files = await keeping.same([...dirs(folder), join(root, folder)], (f) => f["gone.md"] === undefined && f["server.md"] !== undefined && f["a.md"] === sha256(Buffer.from("written while it was kept\n")));
    expect(Object.keys(files)).toEqual(expect.arrayContaining([`${inside}.md`, ".git/HEAD"]));
    expect(await keeping.hubBytes(folder)).toEqual(files);
    expect([...dirs(folder), join(root, folder)].flatMap((dir) => [...copies(dir), ...marked(dir)])).toEqual([]);
  }, 600_000);

  it("no agent was started on any of the three", () => {
    const { s } = t.parts();
    expect(existsSync(s.agentStarts) ? readFileSync(s.agentStarts, "utf8") : "").toBe("");
  });
});

describe.skipIf(gate.binaries === null)("a computer that goes and comes back", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", laptopFolder: "dev", routerVars: { LUNAFOLD_MACHINE_PROVIDER: "none" } }));
  const keeping = new Keeping(stack);
  let c: NewComputer;
  const [KEPT, OPEN] = [word("keeps"), word("syncs")];
  const at = (folder: string) => join(c.spacePath, folder);
  const level = () => keeping.level([stack().laptop!.spacePath, c.spacePath]);

  async function joins(s: Stack): Promise<string> {
    const run = c.join();
    await run.letInBy(s.laptop!);
    const screen = await run.ok();
    await c.waitConnected();
    return screen;
  }
  /** The kept project is as it was, the hub has nothing new of it, and the other one syncs. */
  async function stillKept(before: Record<string, string>): Promise<void> {
    await keeping.placed(c, `${KEPT}_folder`, "here");
    put(at(`${OPEN}_folder`), "again.md", `${randomUUID()}\n`);
    await level();
    await keeping.same([at(`${OPEN}_folder`), join(stack().laptop!.spacePath, `${OPEN}_folder`)]);
    expect(tree(at(`${KEPT}_folder`))).toEqual(before);
    expect(await keeping.hub(`${KEPT}_folder`)).toEqual({});
    expect(existsSync(join(stack().laptop!.spacePath, `${KEPT}_folder`))).toBe(false);
  }

  it("removed, it joins again with its old folder: what was kept stays kept, and the rest syncs", async () => {
    const s = stack();
    c = s.newComputer("MacBook-Air.local");
    await joins(s);
    // The hub never hears of it: with the program running, the names in its .env could go before the click.
    await c.stop();
    for (const w of [KEPT, OPEN]) makeProject(c, w);
    await c.cliOk("projects", "--keep-here", `${KEPT}_folder`);
    await c.start();
    await keeping.placed(c, `${KEPT}_folder`, "here");
    const before = tree(at(`${KEPT}_folder`));
    await stillKept(before);
    await s.laptop!.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", "MacBook-Air");
    await s.phone.signInAfterRemoval();
    await joins(s);
    await stillKept(before);
  }, 500_000);

  it.each([["and set up again", []], ["with --purge and set up again", ["--purge"]]] as const)("taken away %s: what was kept stays kept", async (_name, more) => {
    const s = stack();
    const before = tree(at(`${KEPT}_folder`));
    const folder = c.spacePath;
    await c.leave(...more).ok();
    expect(existsSync(join(c.home, ".lunafold", "keep-here.json")), "the list").toBe(more.length === 0);
    expect(marked(join(folder, `${KEPT}_folder`))).toEqual([MARKS[0]]);
    if (more.length === 0) {
      // Its keys are here, and it is still on the list: it comes back by itself (trust.md §10.2).
      await c.join().ok();
      await c.waitConnected();
      expect(c.spacePath).toBe(folder);
    } else {
      await joins(s);
      // Nothing here knows the old folder any more, so a new one is linked. Its owner moves his project there.
      expect(c.spacePath).not.toBe(folder);
      await level();
      renameSync(join(folder, `${KEPT}_folder`), at(`${KEPT}_folder`));
    }
    await stillKept(before);
  }, 500_000);
});
