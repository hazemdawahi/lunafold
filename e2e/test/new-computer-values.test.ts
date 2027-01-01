// The values of a project's environment files on another computer of the owner (contracts/values.md §10, §12), on their whole
// way: setup's own join, the real hub, real daemons and the owner's yes. Nobody runs a command for it.
//
//   V1  the old computer is on: the yes of the join brings the files of six projects, and the terminal counts them.
//   V2  every old computer is off: the recovery code brings the newest ones. With one on, the terminal says what waits for
//       the other, and it comes when that starts.
//   V3  files that are there already keep every byte.
//   V4  no value, and no name of one, in anything of the hub, a log, an event or a chat.
//   V5  a place that is new to the owner's computers holds nothing back.
import { existsSync, linkSync, readFileSync, renameSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { harnessEnv } from "../src/paths.ts";
import type { Entry } from "../src/phone.ts";
import { sessionsOn } from "../src/position.ts";
import { agentText, eventsOf, step } from "../src/scenario.ts";
import { LAPTOP_NAME, startStack, type Stack, type StackOptions } from "../src/stack.ts";
import { runs } from "../src/job.ts";
import { hubConversations, TypedClaude } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { allRight, arrive, complete, computerView, countIn, environmentFiles, forTheCode, halfFiles, joinPlain, leaks, makeValueProjects, missing, NAME_MARK, namesAtHub, textOf, VALUE_MARK, VALUE_PROJECTS, valuesInList, written } from "../src/values-world.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const HOSTNAME = "MacBook-Air.local";
const NEXT = "MacBook-Air";
const SYNC_MS = 120_000;
const HUB = { env, binaries: gate.binaries, laptopFolder: "dev" } satisfies StackOptions;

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

  it("V1: the old computer is on, and its yes brings them", async () => {
    const s = stack();
    const { old, files: made } = await begin(s);
    files = made;
    const before = written(old, files);
    expect(await back(old), "one computer alone sees nothing of this").not.toMatch(/values/i);

    second = s.newComputer(HOSTNAME);
    const { run } = await joinPlain(s, second);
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
        console.log(`[e2e]   the values came ${Date.now() - from} ms after the yes (${at.join(", ")})`);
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
    await old.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", NEXT);
    await s.phone.signInAfterRemoval();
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
    // The first computer stands in the list too, so it gets the names that it lacks (values.md §12.1), and keeps every byte.
    for (const p of Object.keys(files)) {
      const text = textOf(join(old.spacePath, p))!;
      expect(text.startsWith(files[p]!), `${p} on the first computer begins with all that was there`).toBe(true);
      expect(["ONLY_HERE=1", "SOMETHING=else"], `and has only new names behind it, in ${p}`).toEqual(expect.arrayContaining(text.slice(files[p]!.length).split("\n").filter((l) => l !== "" && !l.startsWith("# From "))));
    }
    expect(halfFiles(second)).toEqual([]);

    const said = (screens.back = await back(second));
    expect(said, "the terminal names what differs").toContain("LFCANARY_SHOP_1_TOKEN");
    for (const p of ["notes/.env", "blog/.env"]) expect(said, "and which file it left").toContain(p);
    expect(said).not.toContain(VALUE_MARK);
  }, 420_000);

  it("V2: one that has newer ones is off: the terminal says what waits, and it comes when that one starts", async () => {
    const s = stack();
    const old = firstOf(s);
    await second.stop();
    const third = s.newComputer("My-PC.local");
    const { run } = await joinPlain(s, third);
    screens.third = await run.ok();
    expect(screens.third).toMatch(/My-PC in Demo/);
    files = Object.fromEntries(Object.keys(files).map((p) => [p, textOf(join(old.spacePath, p))!]));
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
    // With sessions the screen asks the hub again only that often once the work is here (state.md §13.8).
    await says(third, `${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`, SYNC_MS + DEFAULTS.deviceStatusIdleIntervalMs);
    expect(missing(third, files)).toEqual([]);
  }, 540_000);

  it("the first computer gets those of a new project too", async () => {
    const s = stack();
    const old = firstOf(s);
    const third = s.moreLaptops.at(-1) as NewComputer;
    const more = { "fresh/.env": `${NAME_MARK}_FRESH_1_TOKEN=${VALUE_MARK}fresh1\n` };
    const shop = (): string => textOf(join(old.spacePath, "shop/.env"))!;
    const own = shop();
    makeValueProjects(third, more);
    await namesAtHub(s, more);
    await waitFor("the project on the first computer", () => (existsSync(join(old.spacePath, "fresh", "README.md")) ? true : undefined), { timeoutMs: SYNC_MS });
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
    expect(await valuesInList(s, work.deviceId)).toEqual({ only: [] });
    // Until its first `hello` said so, another computer may have sealed for it: the hub hands out none of that (§10.4).
    expect((await s.phone.bearer<{ files: unknown[] }>(work.deviceToken(), "GET", "/v1/values/mine")).body.files, "not a byte leaves the hub").toEqual([]);

    await work.yesTo(/Others can read what is on this computer\. Bring your \.env values all the same\?/, "values", "bring");
    await arrive(work, files);
    await allRight(work, files);
    await work.stop();
    await work.start();
    expect(await valuesInList(s, work.deviceId), "for good").toEqual({ all: true });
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

describe.skipIf(gate.binaries === null)("the recovery code: every old computer is off", () => {
  const stack = useStack(() => startStack(HUB));
  let files: Record<string, string> = {};

  it("V2: the hub has a copy of each file for the code, and it follows each change", async () => {
    const s = stack();
    ({ files } = await begin(s));
    await forTheCode(s, Object.keys(files));

    const from = Date.now();
    files["shop/.env"] = files["shop/.env"]!.replace("PORT=3000", `PORT=3001\n${NAME_MARK}_SHOP_9_TOKEN=${VALUE_MARK}shop9`);
    writeFileSync(join(firstOf(s).spacePath, "shop/.env"), files["shop/.env"]);
    await forTheCode(s, Object.keys(files), from, ["shop/.env"]);
  }, 300_000);

  it.each([HOSTNAME, "My-PC.local"])("V2: the code lets %s in and opens them, the newest ones, and each time again", async (hostname) => {
    const s = stack();
    await firstOf(s).stop();
    const next = s.newComputer(hostname);
    const { run } = await joinPlain(s, next);
    await arrive(next, files);
    await allRight(next, files);
    await says(next, `${VALUE_PROJECTS} of ${VALUE_PROJECTS} projects have their values`);
    const screen = await run.ok();
    expect(screen).toContain(`Your code opened the .env values of ${VALUE_PROJECTS} projects.`);
    expect(screen).toContain("No other computer was on, so nobody can say whether your cloud account shows the newest state.");
    await next.stop();
    expect(leaks(s, [next], { screen, typed: run.terminal.screen })).toEqual([]);
  }, 420_000);
});

describe.skipIf(gate.binaries === null)("a place that is new to the owner's computers", () => {
  // The hub sees where a computer is by the name that it calls the hub by: only the platform can say it.
  const stack = useStack(() => startStack({ ...HUB, places: { localhost: { asn: 64500, country: "DE" }, "127.0.0.1": { asn: 64501, country: "PT" } } }));

  it("V5: the yes brings the values at once, wherever it is", async () => {
    const s = stack();
    const { files } = await begin(s);
    const next = s.newComputer(HOSTNAME, { routerUrl: s.router.url.replace("localhost", "127.0.0.1") });
    const { run } = await joinPlain(s, next);
    await arrive(next, files);
    await allRight(next, files);
    expect((await computerView(s, next.deviceId))?.heldUntil).toBeUndefined();
    expect(await back(next)).not.toMatch(/This place is new|lunafold values allow/);
    await run.ok();
    expect(leaks(s, [firstOf(s), next])).toEqual([]);
  }, 420_000);
});
