// One whole day of a PC, with the real hub, the owner's phone, setup's own join and uninstall, and the real programs. It
// joins beside a first computer; files go both ways, also names that Windows cannot hold and a repository that git cloned
// there; `lunafold claude` answers in a terminal and is interrupted; the PC goes to sleep in the middle of a reply that its
// owner typed, he goes on on the first computer, and it comes back; the power goes in the middle of an upload; doctor says
// what the owner should know; and after uninstall nothing is left, also when its programs are gone before.
//
// With sessions of our own (src/position.ts) the phone answers that terminal's question too, and the reply that sleeps is
// one that the phone asked for. GitHub's Windows machine runs it (.github/workflows/windows.yml). On a Mac or on Linux the
// PC is one more computer in a folder of the run: that proves the day, and nothing about Windows.
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { Elsewhere } from "../src/elsewhere.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv, WINDOWS } from "../src/paths.ts";
import type { Entry, SessionSummary } from "../src/phone.ts";
import { sessionsOn } from "../src/position.ts";
import { agentText, eventsOf, findTranscript, sha256, step } from "../src/scenario.ts";
import { LAPTOP_NAME, startStack } from "../src/stack.ts";
import { conversations, heard, TypedClaude } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { layOut, looksWrong, type Stored } from "./checkout.ts";
import { Pc } from "./pc.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** A saved file is on the other side within seconds; a busy machine gets more. What it took is printed. */
const SYNC_MS = 60_000;
const MOVE_MS = 120_000;
/** What Windows gives a program before it sleeps, less what is left for the network to say goodbye. */
const LID_MS = 1_500;
/** What was saved before the lid closed is on the other computer by then. */
const SAVED_MS = 20_000;
/** A file for the check on Linux (checkout.ts). */
const HUB_COPY = process.env.LUNAFOLD_PC_HUB_COPY;

if (gate.binaries === null) {
  it.skip(`the day of a PC waits for: ${gate.missing.join("; ")}`, () => {});
}

function put(root: string, path: string, data: string | Buffer): string {
  const at = join(root, path);
  mkdirSync(dirname(at), { recursive: true });
  writeFileSync(at, data);
  return at;
}

const arrives = async (at: string, data: string, timeoutMs = SYNC_MS): Promise<void> => {
  const from = Date.now();
  await waitFor(`${at} has "${data}"`, () => (existsSync(at) && readFileSync(at, "utf8") === data ? true : undefined), { timeoutMs, intervalMs: 50 });
  console.info(`[pc] ${at.split(/[\\/]/).pop()} took ${Date.now() - from} ms`);
};

describe.skipIf(gate.binaries === null)("one day of a PC", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev" }));
  let pc: Pc;

  const first = () => {
    const { laptop } = stack();
    if (laptop === null) throw new Error("the stack has no first computer");
    return laptop;
  };
  const hub = (): Promise<Map<string, Entry>> => stack().phone.tree(stack().spaceNs);
  const firstId = (): string => stack().boot.laptop.device.deviceId;

  /** The session rests at `deviceId`, after it said `says`. */
  const restsAt = (sid: string, deviceId: string, says: string): Promise<true> =>
    waitFor(`the session said "${says}" and rests at ${deviceId}`, async (seen) => {
      const ss: SessionSummary = await stack().phone.session(sid);
      seen.value = ss;
      return ss.state === "idle" && ss.lastHolderDeviceId === deviceId && agentText(await stack().phone.allEvents(sid)).includes(says) ? true : undefined;
    }, { timeoutMs: MOVE_MS, intervalMs: 300 });

  it("joins the workspace, and its files are there", async () => {
    const s = stack();
    put(first().spacePath, "from-before.md", "the first computer had this\n");
    await waitFor("the hub has the first file", async () => ((await hub()).has("from-before.md") ? true : undefined), { timeoutMs: SYNC_MS });
    pc = await Pc.add(s, "Work-PC");
    await pc.joins(s, "dev");
    await arrives(join(pc.spacePath, "from-before.md"), "the first computer had this\n");
  });

  it("files go both ways, and a name that Windows cannot hold stalls nothing", async () => {
    const [there, here] = [first().spacePath, pc.spacePath];
    await step("a file each way within seconds", "state.md §9", async () => {
      put(here, "notes/from-the-pc.md", "written on the PC\n");
      await arrives(join(there, "notes", "from-the-pc.md"), "written on the PC\n");
      put(there, "notes/from-the-first.md", "written on the first computer\n");
      await arrives(join(here, "notes", "from-the-first.md"), "written on the first computer\n");
    });
    await step("aux.c and a:b.txt come from the other side, and the next file still arrives", "state.md §8.1", async () => {
      const elsewhere = await Elsewhere.add(stack(), "e2e-elsewhere");
      for (const name of ["aux.c", "a:b.txt"]) await elsewhere.saves(`names/${name}`, "a name\n");
      await elsewhere.saves("names/after.md", "behind them\n");
      await arrives(join(here, "names", "after.md"), "behind them\n");
      put(here, "names/back.md", "and back\n");
      await arrives(join(there, "names", "back.md"), "and back\n");
      const held = await hub();
      expect(["names/aux.c", "names/a:b.txt"].filter((p) => !held.has(p)), "the hub keeps both").toEqual([]);
    });
    await step("what is ignored never goes up", "state.md §10.2, §10.3", async () => {
      put(here, ".lunafoldignore", "private/\n");
      await arrives(join(there, ".lunafoldignore"), "private/\n");
      put(here, "private/diary.md", "nobody else reads this\n");
      put(here, "shop-env/.env", "STRIPE_KEY=sk_live_of_the_pc\n");
      put(here, "shop-env/seen.md", "this one goes\n");
      await arrives(join(there, "shop-env", "seen.md"), "this one goes\n");
      await sleep(3_000);
      expect([...(await hub()).keys()].filter((p) => p.startsWith("private/") || p.endsWith(".env"))).toEqual([]);
      expect([existsSync(join(there, "private")), existsSync(join(there, "shop-env", ".env"))]).toEqual([false, false]);
    });
  });

  it("a repository that git cloned on it is clean on Linux", async () => {
    const s = stack();
    const origin = join(s.runDir, "shop.git");
    const as = ["-c", "user.name=e2e", "-c", "user.email=e2e@example.com"];
    const git = (args: string[], input?: string): string => execFileSync("git", args, { encoding: "utf8", input, env: pc.env(), windowsHide: true }).trim();
    git(["init", "--quiet", "--bare", "--initial-branch=main", origin]);
    // Made without any file on a disk, so that the bit and the link are in it on Windows too.
    for (const [mode, path, text] of [
      ["100644", "README.md", "# The shop\n\nTwo lines.\n"], ["100755", "build.sh", "#!/bin/sh\necho built\n"],
      ["120000", "docs/current", "../README.md"], ["100644", "src/page.ts", "export const page = 1;\n"],
    ] as const) {
      const id = git(["-C", origin, "hash-object", "-w", "--stdin"], text);
      git(["-C", origin, "update-index", "--add", "--cacheinfo", `${mode},${id},${path}`]);
    }
    const commit = git(["-C", origin, ...as, "commit-tree", git(["-C", origin, "write-tree"]), "-m", "The shop"]);
    git(["-C", origin, "update-ref", "refs/heads/main", commit]);

    const shop = join(pc.spacePath, "shop");
    git(["clone", "--quiet", origin, shop]);
    console.info(`[pc] core.autocrlf is ${git(["-C", shop, "config", "--get", "--default", "not set", "core.autocrlf"])} here`);
    const copy = await waitFor("the hub has all of the repository", async (seen) => {
      const at = [...(await hub()).values()].filter((e) => e.path.startsWith("shop/"));
      seen.value = at.map((e) => e.path);
      const has = (p: string): boolean => at.some((e) => e.path === `shop/${p}`);
      return ["README.md", "build.sh", "docs/current", "src/page.ts", ".git/HEAD", ".git/index", ".git/config"].every(has) && at.some((e) => /\.git\/(refs\/heads\/main|packed-refs)$/.test(e.path)) &&
        (await pc.control.status()).spaces[0]?.pendingUploads === 0 ? at : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    const stored: Stored[] = [];
    for (const e of copy) {
      const path = e.path.slice("shop/".length);
      if (typeof e.target === "string") stored.push({ path, exec: false, target: e.target });
      else stored.push({ path, exec: e.exec === true, base64: (await s.phone.download(s.spaceNs, e.path)).toString("base64") });
    }
    expect(git(["-C", shop, "status", "--porcelain"]), "and it is clean where it was cloned").toBe("");
    if (HUB_COPY !== undefined) put(dirname(HUB_COPY), "hub-copy.json", JSON.stringify(stored));
    if (WINDOWS) return; // the same check runs on Linux, with that file
    layOut(stored, join(s.runDir, "linux"));
    expect(looksWrong(join(s.runDir, "linux"))).toEqual([]);
  });

  it(`claude answers in a terminal, is interrupted, and ${sessionsOn ? "the phone" : "nobody else"} answers its question`, async () => {
    const { phone } = stack();
    const w = pc.terminal(join(pc.spacePath, "shop"), "claude");
    const sid = (await w.shows(/ready ([0-9a-f-]{36})/))[1]!;
    await step("it answers", "agents.md §4.2", async () => {
      w.type("say good morning\r");
      await w.shows(/claude says good morning/);
    });
    await step("Ctrl+C interrupts it, and claude goes on", "D-428", async () => {
      w.type("work\r");
      await w.shows(/working/);
      w.type("\u0003");
      await w.shows(/interrupted/);
    });
    if (!sessionsOn) await step("its question stays in the terminal", "agents.md §4.1", async () => {
      w.type("ask\r");
      await w.shows(/no answer: ""/);
    });
    else await step("its question is on the phone, and the phone's yes comes back", "agents.md §4.1, PermissionRequest", async () => {
      w.type("ask\r");
      const asked = await waitFor("the question is on the phone", async (seen) => {
        const ss = await phone.session(sid).catch((err: unknown) => String(err));
        seen.value = ss;
        return typeof ss === "string" ? undefined : (ss.permissions as { requestId: string; options: { optionId: string }[] }[])[0];
      }, { timeoutMs: 60_000 });
      expect(asked.options.map((o) => o.optionId)).toContain("allow-once");
      await phone.answerPermission(sid, asked.requestId, "allow-once");
      await w.shows(/allowed/);
    });
    w.type("bye\r");
    expect(await w.end, "the terminal ends as claude does").toBe(0);
  });

  it.runIf(!sessionsOn)("asleep in the middle of a typed reply, it is saved in 1.5 s, goes on on the first computer, and comes back", async () => {
    /** The conversation on that computer is these texts, all of them and no other. */
    const knows = (l: Laptop, sid: string, said: string[], timeoutMs = MOVE_MS): Promise<true> =>
      waitFor(`${l.o.deviceName} knows ${JSON.stringify(said)}`, (seen) => {
        const got = conversations("claude", l).find((c) => c.sid === sid)?.said;
        seen.value = got;
        return JSON.stringify(got) === JSON.stringify(said) ? true : undefined;
      }, { timeoutMs });
    let onPc = await TypedClaude.open(pc, "notes");
    const { sid } = onPc;
    const said = ["it started on the PC", heard("it started on the PC")];
    await step("a conversation of some moments ago is on both computers", "agents.md §4.1", async () => {
      expect(await onPc.says(said[0]!)).toBeNull();
      await knows(first(), sid, said);
    });
    await step("the lid closes in the middle of a reply, and all that was said is on the first computer", "contracts/power.md; D-429, D-867", async () => {
      for (let lids = 1; ; lids++) {
        const last = `write until the lid closes, ${lids}`;
        const note = `written before the lid closed, ${lids}\n`;
        const isThere = async (ms: number): Promise<void> => {
          await knows(first(), sid, said, ms);
          await arrives(join(first().spacePath, "notes", "before-sleep.md"), note, ms);
        };
        expect(await onPc.begins(last)).toBeNull();
        said.push(last);
        put(pc.spacePath, "notes/before-sleep.md", note);
        const pids = pc.running();
        const lid = Date.now();
        // Windows sleeps once it has this answer: when all is saved, or when the budget is over (D-429).
        await pc.control.power("will_sleep");
        const took = Date.now() - lid;
        onPc.kill();
        await pc.cut(pids);
        console.info(`[pc] ready to sleep after ${took} ms`);
        if (WINDOWS) expect(took, "it keeps to its budget").toBeLessThan(LID_MS + 2_000);
        const late = await isThere(SAVED_MS).then(() => null, (e: unknown) => String(e));
        if (late === null) break;
        // A hub that takes a second for each answer, as a busy test machine's can: the last words wait for the wake (D-867), and come then.
        console.info(`[pc] the lid was quicker than the hub: ${late}`);
        expect(lids, "one of three lids left the time to save").toBeLessThan(3);
        await pc.start();
        await isThere(MOVE_MS);
        onPc = await TypedClaude.open(pc, "notes", sid);
      }
    });
    await step("it goes on on the first computer", "agents.md §4.1; modes.md §5.5", async () => {
      const there = await TypedClaude.open(first(), "notes", sid);
      // It says once that a reply runs on the PC; whoever sends the message again goes on.
      const held = await there.says("it went on on the first computer");
      console.info(`[pc] the first computer said: ${held}`);
      if (held !== null) {
        expect(held).toContain("Work-PC");
        await sleep(1_500); // a program can repeat a message within a second, a person cannot
        expect(await there.says("it went on on the first computer")).toBeNull();
      }
      await there.exit();
      said.push("it went on on the first computer", heard("it went on on the first computer"));
      await knows(first(), sid, said);
    });
    await step("the PC wakes, and the conversation is home again", "state.md §13.4", async () => {
      await pc.start();
      await knows(pc, sid, said);
      const again = await TypedClaude.open(pc, "notes", sid);
      await waitFor("the first computer gave it back", async () => ((await first().control.status()).leases.some((x) => x.sessionId === sid) ? undefined : true), { timeoutMs: MOVE_MS });
      expect(await again.says("it is home again")).toBeNull();
      await again.exit();
      said.push("it is home again", heard("it is home again"));
      for (const l of [pc, first()]) await knows(l, sid, said);
      expect(conversations("claude", first()).filter((c) => c.said[0] === said[0]), `one conversation on ${LAPTOP_NAME}`).toHaveLength(1);
    });
  });

  it.runIf(sessionsOn)("asleep in the middle of a reply, it is saved in 1.5 s, goes on elsewhere with one call, and comes back", async () => {
    const { phone, space } = stack();
    const { requestId } = await phone.createSession(space.spaceId, "fake:echo it started on the PC", "", undefined, pc.deviceId!);
    const sid = await waitFor("the session is there", async (seen) => {
      const r = await phone.sessionRequest(requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.sessionId ?? undefined;
    }, { timeoutMs: SYNC_MS });
    await restsAt(sid, pc.deviceId!, "it started on the PC");

    await step("the lid closes in the middle of a reply", "contracts/power.md; D-431", async () => {
      await phone.prompt(sid, "fake:write notes/before-sleep.md written before the lid closed\nfake:sleep 120000\nfake:write notes/never.md this reply was cut");
      await waitFor("the reply runs", async () => ((await phone.session(sid)).state === "running" && existsSync(join(pc.spacePath, "notes", "before-sleep.md")) ? true : undefined), { timeoutMs: SYNC_MS });
      const pids = pc.running();
      const lid = Date.now();
      // Windows sleeps once it has this answer: when all is saved, or when the budget is over (D-429).
      await pc.control.power("will_sleep");
      const took = Date.now() - lid;
      await pc.cut(pids);
      console.info(`[pc] ready to sleep after ${took} ms`);
      if (WINDOWS) expect(took, "it keeps to its budget").toBeLessThan(LID_MS + 2_000);
    });
    await step("one call, and it goes on on the first computer with all that was said", "D-450, D-452 (modes.md §4.1)", async () => {
      // The PC gave it back. Without that it would be free only 15 s after the notice (modes.md §5.5).
      await waitFor("the session waits, saved and held by nobody", async (seen) => {
        const ss = await phone.session(sid);
        seen.value = ss;
        return ss.state === "paused" && ss.lease === null ? true : undefined;
      }, { timeoutMs: 10_000 });
      expect((await phone.runOn(sid, firstId())).status).toBe(202);
      await waitFor("the reply goes on there", async () => (eventsOf(await phone.allEvents(sid), "turn.started").some((e) => e.deviceId === firstId() && e.data.source === "continuation") ? true : undefined), { timeoutMs: MOVE_MS });
      await phone.prompt(sid, "fake:echo it went on on the first computer");
      await restsAt(sid, firstId(), "it went on on the first computer");
      expect(readFileSync(join(first().spacePath, "notes", "before-sleep.md"), "utf8")).toContain("written before the lid closed");
      const words = readFileSync(findTranscript(first().claudeConfigDir, sid)!, "utf8");
      expect(words).toContain("it started on the PC");
    });
    await step("the PC wakes, and the session comes back with its text", "D-450", async () => {
      await pc.start();
      expect((await phone.runOn(sid, pc.deviceId!)).status).toBe(202);
      await phone.prompt(sid, "fake:echo it is home again");
      await restsAt(sid, pc.deviceId!, "it is home again");
      const words = readFileSync(findTranscript(pc.claudeConfigDir, sid)!, "utf8");
      for (const said of ["it started on the PC", "it went on on the first computer", "it is home again"]) expect(words).toContain(said);
    });
  });

  it("the power goes in the middle of an upload, and nothing is lost", async () => {
    const files = new Map(Array.from({ length: 24 }, (_, i) => [`big/${i}.bin`, randomBytes(4 * 1024 * 1024)] as const));
    // Each is one piece for the hub, which keeps it from then on, though it has no name there yet.
    const pieces = [...files.values()].map(sha256);
    const token = pc.deviceToken();
    const there = async (): Promise<number> =>
      files.size - (await stack().phone.bearer<{ missing: string[] }>(token, "POST", "/v1/blobs/missing", { sha256s: pieces })).body.missing.length;
    const pids = pc.running();
    for (const [path, data] of files) put(pc.spacePath, path, data);
    await waitFor("the first of them is at the hub", async () => ((await there()) > 0 ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 20 });
    await pc.cut(pids);
    const before = await there();
    console.info(`[pc] ${before} of ${files.size} files were at the hub when the power went`);
    expect([before > 0, before < files.size], "it was cut in the middle").toEqual([true, true]);
    const from = Date.now();
    await pc.start();
    await waitFor("the first computer has every file, whole", (seen) => {
      const missing = [...files].filter(([path, data]) => {
        const at = join(first().spacePath, path);
        return !existsSync(at) || sha256(readFileSync(at)) !== sha256(data);
      });
      seen.value = missing.map(([path]) => path);
      return missing.length === 0 ? true : undefined;
    }, { timeoutMs: 240_000, intervalMs: 500 });
    console.info(`[pc] all of them were on the first computer ${Date.now() - from} ms after the start`);
    for (const [path, data] of files) expect(sha256(readFileSync(join(pc.spacePath, path))), path).toBe(sha256(data));
  });

  it("doctor names what the owner should know, one line and one fix each", async () => {
    const { stdout } = await pc.cli("doctor", "--json");
    const { checks } = JSON.parse(stdout) as { checks: { id: string; ok: boolean; severity: string; message: string; fix: string | null }[] };
    const bad = checks.filter((c) => !c.ok && c.id !== "node_version"); // no program of the harness finds a Node.js
    console.info(`[pc] doctor: ${bad.map((c) => `${c.id}: ${c.message}`).join(" | ") || "all is well"}`);
    expect(bad.filter((c) => c.severity === "error")).toEqual([]);
    for (const c of bad) expect([c.id, c.message.includes("\n"), (c.fix ?? "") !== ""]).toEqual([c.id, false, true]);
    if (!WINDOWS) return;
    expect(bad.map((c) => c.id)).toEqual(expect.arrayContaining(["names", "line_ends"]));
    expect(bad.find((c) => c.id === "names")?.message).toMatch(/aux\.c|a:b\.txt/);
    expect(bad.find((c) => c.id === "line_ends")?.message).toContain("build.sh");
  });

  it("uninstall leaves nothing but the folder", async () => {
    const path = pc.userPath;
    pc.used();
    await pc.uninstall("--purge");
    expect(existsSync(join(pc.home, ".lunafold"))).toBe(false);
    expect(pc.running()).toEqual([]);
    expect(readFileSync(join(pc.claudeConfigDir, "settings.json"), "utf8").toLowerCase()).not.toContain("lunafold");
    expect(readFileSync(join(pc.spacePath, "from-before.md"), "utf8"), "the folder stays").toBe("the first computer had this\n");
    if (WINDOWS) expect(path?.toLowerCase(), "setup had put its folder in front").toContain("\\.lunafold\\bin");
    pc.nothingStarts();
    expect(pc.keys()).toEqual([]);
  });

  it("set up again, it loses its programs to a virus scanner, and uninstall still takes away what starts them", async () => {
    // The folder from before has files, and stays as it is. The name from before stays on the list: an uninstall takes nothing off
    // it, and --purge left nothing that says who this PC was (trust.md §15.3, §18).
    await pc.joins(stack(), "dev-2", `${pc.o.deviceName} 2`);
    pc.used();
    await pc.cut();
    rmSync(dirname(pc.lunafold), { recursive: true, maxRetries: 20, retryDelay: 250 }); // Windows holds an ended program for a moment
    const said = (await pc.uninstall()).replace(/\s+/g, " "); // a real terminal breaks its lines
    expect(said).toContain("Lunafold's program is gone, so the hooks for Claude Code stay.");
    if (WINDOWS) expect(said).toContain("A key that you gave an agent stays in Windows Credential Manager.");
    pc.nothingStarts();
    expect(pc.keys()).toEqual(WINDOWS ? ["lunafold:agent-key-acp"] : []);
    expect(existsSync(pc.configPath), "the rest is there for a setup that comes later").toBe(true);
  });
});
