// The values of a project's environment files on another computer of the owner (contracts/values.md §10, §11), on their whole
// way: setup's own join, the real hub, real daemons and the owner's passkey. Nobody runs a command for it.
//
//   V1  the old computer is on: the join's one Face ID brings the files of six projects, and the terminal counts them.
//   V2  every old computer is off: with the owner's key, that one Face ID brings them; without it, the terminal says what
//       waits, and it comes when one of them starts.
//   V3  files that are there already keep every byte.
//   V4  no value, and no name of one, in anything of the hub, a log, an event or a chat.
//   V5  at a new place they wait, until a command on another computer or the end of the wait.
//   V6  the computer that has them, the new one, or the hub is still the version before this.
//
// With LUNAFOLD_E2E_PAGE=1 V2 runs on the real page too, in Chromium with a virtual passkey.
import { createHash, X509Certificate } from "node:crypto";
import { copyFileSync, existsSync, linkSync, readFileSync, renameSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { chromium, devices } from "playwright-core";
import { describe, expect, it } from "vitest";
import { releaseBinaries, releaseSource } from "../src/binaries.ts";
import type { Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { put } from "../src/old-laptop.ts";
import { bringValues, bringWith, letInWithKey, type OpenKey, stepUpWithKey } from "../src/owner-key.ts";
import { harnessEnv } from "../src/paths.ts";
import type { Entry } from "../src/phone.ts";
import { sessionsOn } from "../src/position.ts";
import { agentText, eventsOf, step } from "../src/scenario.ts";
import { LAPTOP_NAME, startStack, type Stack, type StackOptions } from "../src/stack.ts";
import { runs } from "../src/job.ts";
import { hubConversations, TypedClaude } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { allRight, arrive, complete, computerView, countIn, environmentFiles, halfFiles, joinPlain, joinWith, leaks, makeValueProjects, missing, NAME_MARK, namesAtHub, textOf, VALUE_MARK, VALUE_PROJECTS, written } from "../src/values-world.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** The last version whose computers send names and copies to servers, and get nothing themselves. */
const BEFORE = "4be2d10c";
const HOSTNAME = "MacBook-Air.local";
const NEXT = "MacBook-Air";
const SYNC_MS = 120_000;
/** As at Cloudflare, the hub's address has no port. */
const HUB = { env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } } satisfies StackOptions;

if (gate.binaries === null) {
  it.skip(`the values on another computer wait for: ${gate.missing.join("; ")}`, () => {});
}

const firstOf = (s: Stack): Laptop => {
  if (s.laptop === null) throw new Error("the stack has no laptop");
  return s.laptop;
};
/** `lunafold back` on that computer, once. */
const back = (c: Laptop): Promise<string> => c.cliOk("back");
/** What `lunafold back` says holds `what`. */
const says = (c: Laptop, what: string | RegExp, timeoutMs = SYNC_MS): Promise<string> =>
  waitFor(`lunafold back on ${c.o.deviceName} says ${what}`, async (seen) => {
    const text = await back(c);
    seen.value = text;
    return (typeof what === "string" ? text.includes(what) : what.test(text)) ? text : undefined;
  }, { timeoutMs, intervalMs: 500 });
/** The first computer has six projects with values, and the hub their names and files. */
async function begin(s: Stack): Promise<{ old: Laptop; files: Record<string, string> }> {
  const old = firstOf(s);
  const files = environmentFiles();
  makeValueProjects(old, files);
  await namesAtHub(s, files);
  await waitFor("the hub has every project", async (seen) => {
    const [there, pending] = [await s.phone.tree(s.spaceNs), (await old.control.status()).spaces[0]?.pendingUploads];
    seen.value = { files: there.size, pending };
    return pending === 0 && ["api", "blog", "lab", "notes", "plain", "shop", "web"].every((p) => there.has(`${p}/README.md`)) ? true : undefined;
  }, { timeoutMs: SYNC_MS, intervalMs: 500 });
  await old.control.flush();
  return { old, files };
}
const itsOwn = (c: Laptop): string => (JSON.parse(readFileSync(join(c.home, ".lunafold", "config.json"), "utf8")) as { deviceId: string }).deviceId;

describe.skipIf(gate.binaries === null)("the values of six projects on another computer", () => {
  const stack = useStack(() => startStack(HUB));
  const screens: Record<string, string> = {};
  let files: Record<string, string> = {};
  let second: NewComputer;
  let session = "";

  it("V1: the old computer is on, and one Face ID brings them", async () => {
    const s = stack();
    const { old, files: made } = await begin(s);
    files = made;
    const before = written(old, files);
    expect(await back(old), "one computer alone sees nothing of this").not.toMatch(/values/i);

    second = s.newComputer(HOSTNAME);
    const { run, card } = await joinPlain(s, second);
    expect(card.values, "the card says that it gets the values too").toBe(true);
    const from = Date.now();
    const at: string[] = [];
    const when = async (what: string, there: () => boolean) => {
      await waitFor(what, () => (there() ? true : undefined), { timeoutMs: SYNC_MS });
      at.push(`${what} ${Date.now() - from} ms`);
    };
    void when("folder", () => second.spacePath !== "").then(() => Promise.all([when("shop", () => existsSync(join(second.spacePath, "shop"))), when("first value", () => missing(second, files).length < Object.keys(files).length)]));
    await step("the files are there, and each count on the way was true", "values.md §10.2, §10.5, §10.6", async () => {
      const wrong: string[] = [];
      let ended = false;
      const watch = (async () => {
        while (!ended) {
          // The disk is looked at after the text: what is there only grows, so a count above it was not true.
          const said = await second.cli("back").then((r) => countIn(r.stdout), () => null);
          const disk = second.spacePath === "" ? 0 : complete(second, files);
          if (said !== null && (said.here > disk || said.of > VALUE_PROJECTS)) wrong.push(`${said.here} of ${said.of} with ${disk} on the disk`);
          await sleep(100);
        }
      })();
      try {
        await waitFor("the join made the folder", () => (second.spacePath === "" ? undefined : true), { timeoutMs: SYNC_MS });
        await arrive(second, files);
        console.log(`[e2e]   the values came ${Date.now() - from} ms after the Face ID (${at.join(", ")})`);
        await says(second, `${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`);
      } finally {
        ended = true;
        await watch;
      }
      expect(wrong).toEqual([]);
      screens.join = await run.ok();
    });
    await allRight(second, files);
    expect(written(old, files), "the old computer's files were not touched").toEqual(before);
    expect(await computerView(s, second.deviceId)).toMatchObject({ projects: VALUE_PROJECTS, here: VALUE_PROJECTS, waits: [] });
    expect((await s.phone.values()).files.flatMap((f) => f.copies.filter((c) => c.to === second.deviceId && c.sealKey !== null)), "the hub keeps no copy that was taken").toEqual([]);
  }, 420_000);

  it("the agent there reads them, and the chat does not", async () => {
    const s = stack();
    if (!sessionsOn) {
      // Somebody types there, and the agent shows the file. And a command from another computer reads it there.
      const claude = await TypedClaude.open(second, "shop");
      session = claude.sid;
      try {
        expect(await claude.begins("what is in .env?")).toBeNull();
        const shown = textOf(join(second.spacePath, "shop/.env"))!;
        expect(shown, "it has the values in front of it").toContain(VALUE_MARK);
        await claude.ends(`${shown}\nthe end of the reply`);
        await claude.exit();
      } finally {
        claude.kill();
      }
      const chat = await waitFor("the hub has its reply", async () => {
        const said = (await hubConversations(s.phone, second, "claude")).find((c) => c.sid === session)?.raw;
        return said?.includes("the end of the reply") ? said : undefined;
      }, { timeoutMs: SYNC_MS });
      expect(chat).toContain("PORT=3000");
      expect(chat).not.toContain(VALUE_MARK);
      const output = await runs(firstOf(s), "shop", "cat .env && echo the end of the command", NEXT);
      expect(output).toContain("PORT=3000");
      expect(output).toContain("the end of the command");
      expect(output, "and no value is in what another computer reads of it").not.toContain(VALUE_MARK);
      return;
    }
    const { requestId } = await s.phone.createSession(s.space.spaceId, "fake:read .env\nfake:quote .env\nfake:echo the end of the reply", "shop", undefined, second.deviceId!);
    session = await waitFor("the session", async (seen) => {
      const r = await s.phone.sessionRequest(requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.sessionId ?? undefined;
    }, { timeoutMs: SYNC_MS });
    // The words of a reply come from the agent's file, a moment after its end.
    const events = await waitFor("its reply", async () => {
      const all = await s.phone.allEvents(session);
      return eventsOf(all, "turn.ended").length > 0 && agentText(all).includes("the end of the reply") ? all : undefined;
    }, { timeoutMs: SYNC_MS });
    expect(agentText(events)).toContain("PORT=3000");
    expect(JSON.stringify(events)).not.toContain(VALUE_MARK);
  }, 180_000);

  it("a second start writes nothing again, and a file that the owner deletes stays deleted", async () => {
    const s = stack();
    const gone = "blog/.env.local";
    rmSync(join(second.spacePath, gone));
    const rest = Object.fromEntries(Object.entries(files).filter(([p]) => p !== gone));
    const before = written(second, rest);
    await second.stop();
    await second.start();
    await firstOf(s).stop();
    await firstOf(s).start();
    await sleep(15_000);
    expect([written(second, rest), existsSync(join(second.spacePath, gone)), textOf(join(firstOf(s).spacePath, gone))]).toEqual([before, false, files[gone]]);
    writeFileSync(join(second.spacePath, gone), files[gone]!, { mode: 0o600 });
  }, 180_000);

  it("V3: it joins again where files are already, and each keeps every byte", async () => {
    const s = stack();
    const old = firstOf(s);
    const at = (p: string) => join(second.spacePath, p);
    await s.phone.removeDevice(second.deviceId!);
    await second.stop();

    // Whole and as it should be; one line changed and one missing; for others to read; a link; two names for one file; an open quote.
    const [one, two] = files["web/.env.production"]!.split("\r\n") as [string, string];
    const differs = files["shop/.env"]!.replace(/^LFCANARY_SHOP_1_TOKEN=.*$/m, "LFCANARY_SHOP_1_TOKEN=mine-and-not-the-other").replace(/^export .*\n/m, "");
    writeFileSync(at("shop/.env"), `${differs}ONLY_HERE=1`, { mode: 0o644 });
    writeFileSync(at("web/.env.production"), `${one}\r\n`);
    renameSync(at("lab/.env"), join(second.home, "lab-values"));
    symlinkSync(join(second.home, "lab-values"), at("lab/.env"));
    linkSync(at("notes/.env"), join(second.home, "notes-values"));
    writeFileSync(at("notes/.env"), "SOMETHING=else\n");
    writeFileSync(at("blog/.env"), 'OPEN="no end\n');
    rmSync(at("api/packages/server/.env"));
    const kept = Object.fromEntries(Object.keys(files).filter((p) => existsSync(at(p))).map((p) => [p, readFileSync(at(p), "utf8")]));
    const mode = statSync(at("shop/.env")).mode;
    const mine = written(old, files);

    const { run } = await joinPlain(s, second);
    await waitFor("the file that was missing", () => (textOf(at("api/packages/server/.env")) === files["api/packages/server/.env"] ? true : undefined), { timeoutMs: SYNC_MS });
    await waitFor("the names that were missing", (seen) => {
      seen.value = [textOf(at("shop/.env")), textOf(at("web/.env.production"))].map((t) => t?.replaceAll(/=.*/g, "=…"));
      return textOf(at("shop/.env"))?.includes("LFCANARY_SHOP_2_TOKEN") === true && textOf(at("web/.env.production"))?.includes(two) === true ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    await says(second, `${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`);
    screens.again = await run.ok();

    for (const [p, text] of Object.entries(kept)) expect(textOf(at(p))!.startsWith(text), `${p} begins with all that was there`).toBe(true);
    const shop = textOf(at("shop/.env"))!;
    expect(shop.slice(differs.length).split("\n").filter((l) => l !== "" && !l.startsWith("#"))).toEqual(["ONLY_HERE=1", files["shop/.env"]!.split("\n").find((l) => l.startsWith("export "))]);
    expect(statSync(at("shop/.env")).mode, "its own mode").toBe(mode);
    expect(textOf(at("lab/.env")), "a link").toBe(kept["lab/.env"]);
    expect(textOf(at("notes/.env")), "a file with two names").toBe("SOMETHING=else\n");
    expect(textOf(at("blog/.env")), "an open quote").toBe('OPEN="no end\n');
    expect(written(old, files), "and nothing goes back to the old computer").toEqual(mine);
    expect(halfFiles(second)).toEqual([]);

    const said = (screens.back = await back(second));
    expect(said, "the terminal names what differs").toContain("LFCANARY_SHOP_1_TOKEN");
    for (const p of ["notes/.env", "blog/.env"]) expect(said, "and which file it left").toContain(p);
    expect(said).not.toContain(VALUE_MARK);
  }, 420_000);

  it("V2: every computer that has them is off: the terminal says what waits, and one that starts brings them", async () => {
    const s = stack();
    const old = firstOf(s);
    await second.stop();
    await old.stop();
    const third = s.newComputer("My-PC.local");
    const { run } = await joinPlain(s, third);
    screens.third = await run.ok();
    expect(screens.third, "the join ends all the same").toMatch(/My-PC in Demo/);
    const said = await says(third, /\d+ waits? for [\w-]+ to be on/);
    expect(countIn(said)).toEqual({ here: 0, of: VALUE_PROJECTS });
    const view = (await computerView(s, third.deviceId))!;
    expect([view.here, view.projects, view.waits.reduce((n, w) => n + w.projects, 0)]).toEqual([0, VALUE_PROJECTS, VALUE_PROJECTS]);
    expect(new Set(view.waits.map((w) => w.why))).toEqual(new Set(["off"]));
    expect(missing(third, files)).toEqual(Object.keys(files));

    await old.start();
    await arrive(third, files);
    await allRight(third, files);
    // Files were edited on the other one since (V3): nothing hides that those are still to come.
    await says(third, new RegExp(`\\d waits? for ${NEXT} to be on`));
    await second.start();
    // A later edit replaces what came from the first one, and takes none of its names away. One whose quote is open waits.
    const there = (p: string) => textOf(join(second.spacePath, p))!;
    const kept = files["notes/.env"]!.split("\n").find((l) => l.startsWith(NAME_MARK));
    files = { ...files, "shop/.env": there("shop/.env"), "web/.env.production": there("web/.env.production"), "notes/.env": `${there("notes/.env")}# From ${LAPTOP_NAME} (Lunafold)\n${kept}\n` };
    await arrive(third, files);
    await allRight(third, files);
    await says(third, /blog\/\.env.*never ends/);
    writeFileSync(join(second.spacePath, "blog/.env"), files["blog/.env"]!);
    await says(third, `${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`);
    expect(missing(third, files)).toEqual([]);
  }, 540_000);

  it("the first computer gets those of a new project, after one yes for it", async () => {
    const s = stack();
    const old = firstOf(s);
    const third = s.moreLaptops.at(-1) as NewComputer;
    const more = { "fresh/.env": `${NAME_MARK}_FRESH_1_TOKEN=${VALUE_MARK}fresh1\n` };
    const shop = (): string => textOf(join(old.spacePath, "shop/.env"))!;
    const own = shop();
    makeValueProjects(third, more);
    await namesAtHub(s, more);
    await waitFor("the project on the first computer", () => (existsSync(join(old.spacePath, "fresh", "README.md")) ? true : undefined), { timeoutMs: SYNC_MS });
    // Not those whose files were edited elsewhere since (V3): the first computer had its own by then, and keeps them (§10.5).
    await says(old, "1 project has values on your other computers");
    await sleep(5_000);
    expect(existsSync(join(old.spacePath, "fresh", ".env")), "not before the yes").toBe(false);
    const yes = await s.phone.allowValues(null, itsOwn(old));
    expect(JSON.parse(yes.statement)).toMatchObject({ project: null, deviceId: itsOwn(old), keys: [{ deviceId: itsOwn(old) }] });
    await arrive(old, more);
    await allRight(old, more);
    // Two files got a name there since, and the terminal says so.
    const said = await says(old, `${VALUE_PROJECTS - 1} of ${VALUE_PROJECTS + 1} projects have their values`);
    expect(said).toMatch(/newer values? on (MacBook-Air|My-PC)/);
    const { waits } = (await computerView(s, itsOwn(old)))!;
    expect([new Set(waits.map((w) => w.why)), waits.reduce((n, w) => n + w.projects, 0)]).toEqual([new Set(["later"]), 2]);
    expect(shop(), "its own file stays as it was").toBe(own);
  }, 300_000);

  it("a computer that a company manages takes none, until the owner says so there", async () => {
    const s = stack();
    // The computer's own accounts and its company decide nothing in a test: this switch says it.
    const work = s.newComputer("Work-Mac.local", { env: { LUNAFOLD_TEST_VALUES_APART: "managed" } });
    const { run } = await joinPlain(s, work);
    await run.ok();
    const said = await says(work, "Managed by a company, so values stay away.");
    expect(said).toContain("lunafold values bring");
    await waitFor("its files", () => (existsSync(join(work.spacePath, "shop", "README.md")) ? true : undefined), { timeoutMs: SYNC_MS });
    await sleep(5_000);
    expect(missing(work, files)).toEqual(Object.keys(files));
    expect((await computerView(s, work.deviceId))?.apart).toBe("managed");
    // Until its first `hello` said so, another computer may have sealed for it: the hub hands out none of that (§10.4).
    expect((await s.phone.bearer<{ files: unknown[] }>(work.deviceToken(), "GET", "/v1/values/mine")).body.files, "not a byte leaves the hub").toEqual([]);

    await work.cliOk("values", "bring");
    await arrive(work, files);
    await allRight(work, files);
    await work.stop();
    await work.start();
    expect((await computerView(s, work.deviceId))?.apart, "for good").toBeUndefined();
  }, 420_000);

  it("V4: no value and no name of one stands where it may not", async () => {
    const s = stack();
    const viewer = await s.viewer();
    if (sessionsOn) await viewer.subscribeSession(session);
    const token = firstOf(s).deviceToken();
    const transcripts = await waitFor("the conversation at the hub", async () => {
      const { entries } = (await s.phone.bearer<{ entries: Entry[] }>(token, "GET", "/v1/ns/agt_claude/index?limit=1000")).body;
      const paths = entries.map((e) => e.path).filter((p) => p.includes(session) && p.endsWith(".jsonl"));
      return paths.length > 0 ? paths : undefined;
    }, { timeoutMs: SYNC_MS });
    const up = await Promise.all(transcripts.map(async (p) => (await fetch(`${s.phone.url}/v1/ns/agt_claude/file?path=${encodeURIComponent(p)}`, { headers: { authorization: `Bearer ${token}` } })).text()));
    expect(up.join(""), "the conversation is what this looks through").toContain("the end of the reply");
    // An agent that shows a file shows its names: in a chat only the values are left out.
    expect([up.join(""), sessionsOn ? JSON.stringify(await s.phone.allEvents(session)) : "", JSON.stringify(viewer.frames), JSON.stringify(await s.phone.values()), ...Object.values(screens)].filter((t) => t.includes(VALUE_MARK))).toEqual([]);
    // The terminal of the second join may name what differs.
    const { back: _, again: __, ...shown } = screens;
    const seen = { status: JSON.stringify(await s.phone.status()), devices: JSON.stringify(await s.phone.devices()), ...shown };
    // A computer that has a value itself puts it back into its own copy of a conversation (state.md §15.1).
    // The same computer holds what its own command wrote: that is masked when it is shown (jobs.md §2, §6).
    const output = join(second.home, ".lunafold", "jobs");
    const mine = (path: string) => path.includes("/.claude/projects/") || path === join(second.home, "lab-values") || (path.startsWith(output) && path.endsWith("/out.log"));
    expect(leaks(s, [firstOf(s), ...s.moreLaptops], seen, mine)).toEqual([]);
  }, 180_000);
});

/** The hub's switch for the owner's key, on (config.md §9); a short wait for the computers that are on. */
const WITH_KEY = { ...HUB, routerNumbers: { ownerKeysMax: 4 } } satisfies StackOptions;

describe.skipIf(gate.binaries === null)("the owner's key: every old computer is off", () => {
  const stack = useStack(() => startStack(WITH_KEY));
  let files: Record<string, string> = {};
  let passkeyId = "";
  let made: string | null = null;

  /** The hub has a copy of each file for the owner's key, no older than the last `edited`. */
  const sealed = (s: Stack, since = 0) =>
    waitFor("a copy of every file for the owner's key", async (seen) => {
      const known = (await s.phone.values()).files;
      const not = Object.keys(files).filter((p) => !known.some((f) => `${f.root}/${f.name}` === p && f.copies.some((c) => c.to === passkeyId && c.sealKey === made && (since === 0 || p !== "shop/.env" || c.at >= since))));
      seen.value = not;
      return not.length === 0 ? true : undefined;
    }, { timeoutMs: SYNC_MS });

  it("V2: the key is made at a Face ID that was given anyway, and follows each change", async () => {
    const s = stack();
    ({ files } = await begin(s));
    passkeyId = (await s.phone.me()).passkeyId;
    made = await stepUpWithKey(s.phone);
    expect(made, "the hub offered a key").not.toBeNull();
    expect((await s.phone.values()).ownerKeys).toMatchObject([{ passkeyId, sealKey: made }]);
    await sealed(s);
    expect(await stepUpWithKey(s.phone), "one key for a passkey, for good").toBeNull();

    const from = Date.now();
    files["shop/.env"] = files["shop/.env"]!.replace("PORT=3000", `PORT=3001\n${NAME_MARK}_SHOP_9_TOKEN=${VALUE_MARK}shop9`);
    writeFileSync(join(firstOf(s).spacePath, "shop/.env"), files["shop/.env"]);
    await sealed(s, from);
  }, 300_000);

  it("V2: the join's one Face ID opens it, and the new computer has the newest values", async () => {
    const s = stack();
    await firstOf(s).stop();
    const next = s.newComputer(HOSTNAME);
    const { run, yes } = await joinWith<OpenKey | null>(s, next, (ask, number) => letInWithKey(s.phone, ask.requestId, number));
    expect(yes, "the same Face ID opened the key").not.toBeNull();
    await waitFor("the computer is in", () => next.deviceId ?? undefined, { timeoutMs: SYNC_MS });
    expect(await bringWith(s.phone, s.boot.deploymentId, next.deviceId!, yes)).toBe(Object.keys(files).length);
    await arrive(next, files);
    await allRight(next, files);
    await says(next, `${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`);
    const screen = await run.ok();
    await next.stop();
    expect(leaks(s, [next], { screen })).toEqual([]);
  }, 420_000);

  it("V2: \"Bring them\" later does the same with one Face ID", async () => {
    const s = stack();
    const next = s.newComputer("My-PC.local");
    const { run } = await joinPlain(s, next);
    await run.ok();
    await waitFor("the page offers them", async (seen) => {
      const view = (seen.value = await computerView(s, next.deviceId)) as Awaited<ReturnType<typeof computerView>>;
      return view?.openable === VALUE_PROJECTS ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    expect(missing(next, files)).toEqual(Object.keys(files));
    expect(await bringValues(s.phone, s.boot.deploymentId, next.deviceId!)).toBe(Object.keys(files).length);
    await arrive(next, files);
    await allRight(next, files);
    expect(leaks(s, [firstOf(s), ...s.moreLaptops])).toEqual([]);
  }, 420_000);
});

const onPage = process.env.LUNAFOLD_E2E_PAGE === "1";
if (!onPage) it.skip("V2 on the real page waits for: LUNAFOLD_E2E_PAGE=1", () => {});

describe.skipIf(!onPage || gate.binaries === null)("V2 on the real page: a passkey of Chromium, with prf", () => {
  const stack = useStack(() => startStack(WITH_KEY));

  it("makes the key while a computer is added, and the next join's one Face ID opens it with every computer off", async () => {
    const s = stack();
    const { old, files } = await begin(s);
    // The browser goes to the hub's address as the owner's does, which has no port.
    const spki = new X509Certificate(readFileSync(s.certs.certPath)).publicKey.export({ type: "spki", format: "der" });
    const browser = await chromium.launch({
      headless: true,
      args: [`--ignore-certificate-errors-spki-list=${createHash("sha256").update(spki).digest("base64")}`, `--host-resolver-rules=MAP localhost:443 127.0.0.1:${new URL(s.router.url).port}`],
    });
    try {
      const context = await browser.newContext({ ...devices["Pixel 7"], locale: "en-GB" });
      const page = await context.newPage();
      page.setDefaultTimeout(60_000);
      const sent: string[] = [];
      page.on("request", (r) => sent.push(`${r.method()} ${r.url()} ${r.postData() ?? ""}`));
      const said: string[] = [];
      page.on("console", (m) => said.push(m.text()));
      const cdp = await context.newCDPSession(page);
      await cdp.send("WebAuthn.enable", { enableUI: false });
      await cdp.send("WebAuthn.addVirtualAuthenticator", {
        options: { protocol: "ctap2", ctap2Version: "ctap2_1", transport: "internal", hasResidentKey: true, hasUserVerification: true, hasPrf: true, isUserVerified: true, automaticPresenceSimulation: true },
      });
      // Chromium's passkey has `prf` only when it was made with it, which a phone's needs not: the hub's options do not ask.
      await page.addInitScript(() => {
        const create = navigator.credentials.create.bind(navigator.credentials);
        navigator.credentials.create = (o) => create({ ...o, publicKey: { ...o!.publicKey!, extensions: { ...o!.publicKey!.extensions, prf: {} } } });
      });
      let asserted = 0;
      cdp.on("WebAuthn.credentialAsserted", () => asserted++);

      await s.phone.stepUp();
      const { code } = (await s.phone.web<{ code: string }>("POST", "/v1/setup-codes", {})).body;
      await page.goto(`${s.router.origin}/setup#code=${code}`);
      await page.getByRole("button", { name: /^Use / }).click();
      await page.waitForURL(/\/#\/$/);

      // A computer that joins now knows this passkey; the first one has only met the one before it (values.md §11.5).
      const second = s.newComputer("Desk.local");
      const join = await joinPlain(s, second);
      await arrive(second, files);
      await join.run.ok();

      const line = await step("the page makes the line for a computer, and a key at the same Face ID", "values.md §11.2", async () => {
        await page.goto(`${s.router.origin}/#/machines`);
        await page.getByRole("link", { name: /^(Add a computer|Connect a machine)$/ }).first().click();
        await page.getByRole("button", { name: "Use this line" }).click();
        const text = await waitFor("the line on the page", async (seen) => {
          const all = (seen.value = await page.locator("body").innerText()) as string;
          return /npx lunafold join (localhost\/[A-Z0-9]{4}-[A-Z0-9]{4})/.exec(all)?.[1];
        }, { timeoutMs: 60_000 });
        return text;
      });
      const key = await waitFor("a copy of every file for the page's key", async (seen) => {
        const { ownerKeys, files: known } = await s.phone.values();
        const mine = ownerKeys?.[0];
        seen.value = mine?.passkeyId;
        return mine !== undefined && known.every((f) => f.names.length === 0 || f.copies.some((c) => c.to === mine.passkeyId && c.sealKey === mine.sealKey)) ? mine : undefined;
      }, { timeoutMs: SYNC_MS });
      expect(key.statement).toContain(key.passkeyId);

      await second.stop();
      await old.stop();
      const next = s.newComputer(HOSTNAME);
      const run = next.join(line);
      const number = await run.number();
      const card = page.getByRole("dialog", { name: `Add ${NEXT}?` });
      await card.waitFor();
      await page.waitForTimeout(1_500); // its buttons take no tap in their first moment
      expect(await card.innerText()).toContain("It also gets the values of your projects.");
      await page.getByRole("textbox", { name: `The number on ${NEXT}` }).fill(number);
      const before = asserted;
      await page.getByRole("button", { name: /^Let it in with / }).click();
      await arrive(next, files);
      expect(asserted - before, "one Face ID for all of it").toBe(1);
      await allRight(next, files);
      await run.ok();
      await page.goto(`${s.router.origin}/#/machines/${next.deviceId}`);
      await page.getByText(`${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`).waitFor();
      const shown = { sent: sent.join("\n"), said: said.join("\n"), page: await page.content() };
      expect(leaks(s, [old, second, next], shown)).toEqual([]);
    } finally {
      await browser.close();
    }
  }, 600_000);
});

const WAIT_MS = 90_000;

describe.skipIf(gate.binaries === null)("a place that is new to the owner's computers", () => {
  // The hub sees where a computer is by the name that it calls the hub by: only the platform can say it.
  const stack = useStack(() =>
    startStack({ ...HUB, routerNumbers: { valuesNewPlaceWaitMs: WAIT_MS }, places: { localhost: { asn: 64500, country: "DE" }, "127.0.0.1": { asn: 64501, country: "PT" } } }));
  let files: Record<string, string> = {};
  const elsewhere = (s: Stack, name: string) => s.newComputer(name, { routerUrl: s.router.url.replace("localhost", "127.0.0.1") });
  const held = async (s: Stack, c: NewComputer): Promise<number> => (await computerView(s, c.deviceId))?.heldUntil ?? 0;

  it("V5: at the place of the first computer nothing waits, also on the first day", async () => {
    const s = stack();
    ({ files } = await begin(s));
    const near = s.newComputer("Desk.local");
    const { run } = await joinPlain(s, near);
    await waitFor("the computer is in", () => near.deviceId ?? undefined, { timeoutMs: SYNC_MS });
    expect(await held(s, near)).toBe(0);
    await arrive(near, files);
    await run.ok();
    await near.stop();
  }, 420_000);

  it("V5: elsewhere the values wait, and a command on another computer ends that, not the page and not the new one", async () => {
    const s = stack();
    const old = firstOf(s);
    const next = elsewhere(s, HOSTNAME);
    const { run } = await joinPlain(s, next);
    await waitFor("the new computer has its projects", () => (next.spacePath !== "" && existsSync(join(next.spacePath, "shop", "README.md")) ? true : undefined), { timeoutMs: SYNC_MS });
    const until = await held(s, next);
    expect(until - Date.now(), "it waits").toBeGreaterThan(0);
    const text = await says(next, "This place is new to your computers.");
    expect(text).toMatch(/Values come at \d{1,2}:\d{2}/);
    expect(text).toContain(`lunafold values allow ${NEXT}`);
    expect(missing(next, files), "its files and settings came, its values did not").toEqual(Object.keys(files));
    const mine = (await s.phone.bearer<{ files: unknown[] }>(next.deviceToken(), "GET", "/v1/values/mine")).body.files;
    expect(mine, "the hub gives it nothing to open").toEqual([]);

    expect((await s.phone.web("POST", "/v1/values/hold/end", { deviceId: next.deviceId }, [401, 403])).status, "the page cannot").toBeGreaterThan(400);
    expect((await next.typed("values", "allow", NEXT)).stdout, "nor can the new one").toContain("run this on another of your computers");
    expect((await old.cli("values", "allow", NEXT)).stderr, "nor a session's agent, which has no terminal").toContain("in a terminal");
    expect(missing(next, files)).toEqual(Object.keys(files));
    const allowed = await old.typed("values", "allow", NEXT);
    expect(allowed.stdout).toContain(`The values of your projects come to ${NEXT} now.`);
    expect(allowed.code).toBe(0);
    await arrive(next, files);
    expect(Date.now(), "before the wait was over").toBeLessThan(until);
    expect(await held(s, next)).toBe(0);
    await allRight(next, files);
    await run.ok();
    await next.stop();
  }, 420_000);

  it("V5: without the command they come when the wait is over, also with every other computer off", async () => {
    const s = stack();
    // A computer of his that is there makes the place one of his own, so the one before has to go.
    await s.phone.removeDevice(itsOwn(s.moreLaptops.at(-1)!));
    const next = elsewhere(s, "My-PC.local");
    const { run } = await joinPlain(s, next);
    await waitFor("the other computer sealed them", async (seen) => {
      const { files: known } = await s.phone.values();
      const not = Object.keys(files).filter((p) => !known.some((f) => `${f.root}/${f.name}` === p && f.copies.some((c) => c.to === next.deviceId && c.sealKey !== null)));
      seen.value = not;
      return not.length === 0 ? true : undefined;
    }, { timeoutMs: WAIT_MS });
    await firstOf(s).stop();
    const until = await held(s, next);
    expect(until).toBeGreaterThan(Date.now());
    let early = 0;
    await waitFor("the values", () => {
      const there = missing(next, files).length < Object.keys(files).length;
      if (there && Date.now() < until - 1_000) early++;
      return missing(next, files).length === 0 ? true : undefined;
    }, { timeoutMs: WAIT_MS + SYNC_MS });
    expect(early, "a value that came before its time").toBe(0);
    await run.ok();
    expect(leaks(s, [firstOf(s), ...s.moreLaptops])).toEqual([]);
  }, 420_000);
});

const older = gate.binaries === null ? null : await releaseBinaries(env, BEFORE);
const olderTree = gate.binaries === null ? null : await releaseSource(env, BEFORE);
if (gate.binaries !== null && older === null) {
  it.skip(`V6 waits for the commit ${BEFORE} in this clone`, () => {});
}

/** That computer runs today's program from its next start on, as after an update. */
async function update(c: Laptop): Promise<void> {
  await c.stop();
  if (c.home !== "" && existsSync(join(c.home, ".lunafold", "bin", "lunafold"))) {
    const at = join(c.home, ".lunafold", "bin", "lunafold");
    copyFileSync(gate.binaries!.lunafold, `${at}.new`);
    renameSync(`${at}.new`, at);
  }
  c.o.binaries = gate.binaries!;
  await c.start();
}

describe.skipIf(older === null || olderTree === null)("V6: beside the version before this one", () => {
  describe("the computer that has the values is older", () => {
    const stack = useStack(() => startStack({ ...HUB, laptopBinaries: older }));

    it("the new one joins and says what they wait for, and they come with the update", async () => {
      const s = stack();
      const { old, files } = await begin(s);
      const next = s.newComputer(HOSTNAME, { binaries: gate.binaries! });
      const { run } = await joinPlain(s, next);
      await run.ok();
      const said = await says(next, new RegExp(`${VALUE_PROJECTS} wait for ${LAPTOP_NAME} to update`));
      expect(countIn(said)).toEqual({ here: 0, of: VALUE_PROJECTS });
      put(next.spacePath, "plain/from the new one.md", "hello\n");
      await waitFor("the older one works on", () => (existsSync(join(old.spacePath, "plain/from the new one.md")) ? true : undefined), { timeoutMs: SYNC_MS });
      expect(missing(next, files)).toEqual(Object.keys(files));

      await update(old);
      await arrive(next, files);
      await allRight(next, files);
      await says(next, `${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`);
    }, 420_000);
  });

  describe("the new computer's setup and program are older", () => {
    const stack = useStack(() => startStack(HUB));

    it("it joins as before, and after its update one yes brings them", async () => {
      const s = stack();
      const { files } = await begin(s);
      const next = s.newComputer(HOSTNAME, { binaries: older! }, olderTree!);
      const { run } = await joinPlain(s, next);
      await run.ok();
      await next.waitConnected();
      expect((await computerView(s, next.deviceId))?.yes).toBeUndefined();
      await update(next);
      await says(next, `${VALUE_PROJECTS} projects have values on your other computers`);
      expect(missing(next, files)).toEqual(Object.keys(files));
      await s.phone.allowValues(null, next.deviceId);
      await arrive(next, files);
      await allRight(next, files);
    }, 420_000);
  });

  describe("the hub is older", () => {
    const stack = useStack(() => startStack({ ...HUB, hubSource: olderTree }));

    it("a new computer still joins with everything else", async () => {
      const s = stack();
      const { old, files } = await begin(s);
      const next = s.newComputer(HOSTNAME);
      const { run } = await joinPlain(s, next);
      await run.ok();
      await waitFor("the files", () => (existsSync(join(next.spacePath, "web", "README.md")) ? true : undefined), { timeoutMs: SYNC_MS });
      await sleep(10_000);
      expect(missing(next, files)).toEqual(Object.keys(files));
      for (const c of [old, next]) expect((await c.control.status()).router.connected, c.o.deviceName).toBe(true);
      expect(countIn(await back(next)), "it counts nothing that it does not know").toBeNull();
    }, 420_000);
  });
});
