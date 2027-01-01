// Run 1 of docs/integration/real-machines.md: Lunafold's hub on a real Cloudflare account on the free plan.
//
//   node e2e/real/hub.ts --account "<name>" --yes   the whole run, about an hour and a half
//   node e2e/real/hub.ts past-limit --yes           after it: uses the free day up and watches the next one begin
//   node e2e/real/hub.ts remove                     asks once, then removes everything that the run made
//
// With --local all of it runs on this computer, with no account. A run that was stopped goes on where it was.
import { randomBytes, randomInt } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";
import { requestJson } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import { newBootstrapToken, Phone, type BootstrapResult } from "../src/phone.ts";
import type { ManagedProcess } from "../src/proc.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { Cloudflare, CLOUDFLARE, type Account, type Place } from "./lib/cloudflare.ts";
import { agreed, ask, duration, install, main, NAME, number, say, stayAwake, Stopped, writeResult, type Verdict } from "./lib/common.ts";
import { startHere, writeConfig } from "./lib/here.ts";
import { checkPrograms, countOf, daily, fill, pastLimit, work, type Counted, type Part, type TestHub } from "./lib/load.ts";

const TITLE = "The hub on Cloudflare's free plan";
const AGAIN = "Run the same command again: it goes on where it was. Is the free day used up? Then do it after midnight UTC.";
const HOUR_MS = 3_600_000;

type Made = "Worker" | "bucket" | "workers.dev name";

/** What this run knows of itself, in its folder. It holds the test hub's own keys, so nobody else may read it. */
interface State {
  account: Account | null;
  /** The name of everything that the run makes. */
  name: string;
  origin: string;
  /** Whether contents go to R2. */
  bucket: boolean;
  /** What this run made in the account and did not remove yet. Each is noted before it is made. */
  made: Made[];
  keys: { test: string; bootstrap: { token: string; sha256: string } };
  hub?: { boot: BootstrapResult; serverToken: string; cookie: string };
  /** The UTC day on which the run began. */
  day: string;
  parts: Record<string, Part>;
  /** What the hub counted since it began, at the end of the last part, and in the hour of the sessions. */
  counted?: Counted;
  hour?: { ms: number; used: Counted };
}

export interface Options {
  what: string;
  account: string | undefined;
  yes: boolean;
  local: boolean;
  files: number;
  hours: number;
  sessions: number;
  freePlan: boolean;
  /** Tests put stand-ins here. */
  place: Place;
  ask: (question: string) => Promise<boolean>;
}

export async function hubRun(o: Options): Promise<Verdict> {
  const env = harnessEnv();
  const dir = join(env.stateDir, o.local ? "hub-local" : "hub");
  const file = join(dir, "state.json");
  const saved = existsSync(file) ? (JSON.parse(readFileSync(file, "utf8")) as State) : null;
  const save = (s: State): void => {
    mkdirSync(dir, { recursive: true, mode: 0o700 });
    writeFileSync(file, JSON.stringify(s), { mode: 0o600 });
  };
  const cloudflare = new Cloudflare(join(dir, "cloudflare"), o.place);
  const local = o.local ? " --local" : "";
  const write = (s: State, name: string, title: string, broken: string[] | Error, lines: string[]): void => {
    const secret = [s.account?.id, s.account?.name, s.name, new URL(s.origin).hostname, s.keys.test, s.keys.bootstrap.token, s.hub?.cookie].filter((x) => x !== undefined);
    say(`\nThe numbers: ${writeResult(env.stateDir, `${name}${o.local ? "-local" : ""}`, `${title}${o.local ? " (a trial on one computer, without Cloudflare)" : ""}`, broken, lines, secret)}`);
  };

  if (o.what === "remove") return remove(o, saved, save, dir, cloudflare);

  let here: ManagedProcess | null = null;
  /** Opens the hub of this run. On this computer it is started for each command. */
  const open = async (s: State, vars: Record<string, string> = {}): Promise<TestHub> => {
    let caFile = "";
    if (o.local) ({ process: here, caFile } = startHere(dir, { ...s, vars }, env.portBase, secretsOf(s)));
    const answers = async (): Promise<true | undefined> => (await fetch(`${s.origin}/v1/health`, { headers: NAME, signal: AbortSignal.timeout(10_000) }).catch(() => null))?.status === 200 || undefined;
    await waitFor("the test hub", answers, { timeoutMs: 600_000, intervalMs: 2_000 }).catch(() => {
      throw new Stopped(`the test hub did not answer within 10 minutes.\n${AGAIN}`);
    });
    const phone = new Phone(s.origin, s.origin);
    if (s.hub !== undefined) Object.assign(phone, { cookie: s.hub.cookie });
    else {
      s.hub = await setUp(phone, s).catch((err: Error) => {
        throw new Stopped(`the test hub could not be set up: ${err.message}\nRemove it, and start again: node e2e/real/hub.ts remove${local}`);
      });
    }
    save(s);
    return { dir, origin: s.origin, caFile, key: s.keys.test, boot: s.hub.boot, serverToken: s.hub.serverToken, phone };
  };

  try {
    if (o.what === "past-limit") {
      if (saved?.hub === undefined) throw new Stopped("there is no test hub yet. Do the whole run first");
      const now = new Date();
      const until = o.local ? Date.now() + 240_000 : Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() + 1);
      if (!agreed(limitPlan(o, until), o.yes)) return null;
      stayAwake();
      const hub = await open(saved, o.local ? { LUNAFOLD_TEST_DAY: JSON.stringify({ requests: 400, until }) } : {});
      const { broken, lines } = await pastLimit(hub, { until, everyMs: o.local ? 1_000 : 60_000 });
      write(saved, "hub-past-limit", `${TITLE}, past a day's limit`, broken, lines);
      return broken;
    }

    if (o.what !== "run") throw new Stopped(`there is no "${o.what}". Use past-limit, remove, or nothing for the whole run`);
    if (!o.local && o.account === undefined) throw new Stopped('name the test account, as Cloudflare shows it: --account "lunafold test"');
    if (saved?.account != null && saved.account.name !== o.account) throw new Stopped(`a test hub is still in the account "${saved.account.name}". Go on there, or remove it first`);
    if (!agreed(plan(o), o.yes)) return null;
    stayAwake();
    install("router");
    if (o.sessions > 0) {
      say("Building the lunafold program.");
      await checkPrograms(dir);
    }

    const s = saved ?? (await begin(o, env.portBase, cloudflare));
    save(s);
    if (s.account !== null && s.hub === undefined) await put(s, dir, cloudflare, o.place, () => save(s));
    const hub = await open(s);

    const parts: [string, string, () => Promise<Part>][] = [
      ["fill", `Putting ${number(o.files)} entries into the hub.`, () => fill(hub, o.files)],
      ["copy", "The hub makes its daily copy.", () => daily(hub, "copy")],
      ["cleanup", "The hub makes its daily cleanup.", () => daily(hub, "cleanup")],
    ];
    if (o.sessions > 0) {
      parts.push([
        "work",
        `${o.sessions} pretended sessions work for ${duration(o.hours * HOUR_MS)}. Only this test hub and its test computers run such sessions (LUNAFOLD_SESSIONS=on).`,
        async () => {
          const { lines, broken, ms, used } = await work(hub, { minutes: o.hours * 60, sessions: o.sessions });
          s.hour = { ms, used };
          return { lines, broken };
        },
      ]);
    }
    let stopped: Error | null = null;
    for (const [name, text, run] of parts) {
      if (s.parts[name] !== undefined) continue;
      say(text);
      try {
        const part = await run();
        for (const b of part.broken) say(`  broken: ${b}`);
        s.counted = await countOf(hub);
        s.hub!.cookie = hub.phone.sessionCookie ?? s.hub!.cookie;
        s.parts[name] = part;
        save(s);
      } catch (err) {
        stopped = err as Error;
        say(`  stopped: ${stopped.message}`);
        break;
      }
    }

    // What was measured is written down also when the run stopped in the middle.
    const broken = Object.values(s.parts).flatMap((p) => p.broken);
    write(s, "hub", TITLE, stopped ?? broken, report(s, s.account === null ? null : await cloudflareCount(cloudflare, s.account.id, s.day, o.place.countMs)));
    if (stopped !== null) throw new Stopped(`${stopped.message}\n${AGAIN}`);
    say(`The test hub is still there. Next: node e2e/real/hub.ts past-limit${local} --yes, or: node e2e/real/hub.ts remove${local}`);
    return broken;
  } finally {
    await (here as ManagedProcess | null)?.stop({ graceMs: 10_000, group: true });
  }
}

const secretsOf = (s: State): Record<string, string> => ({ LUNAFOLD_BOOTSTRAP_SHA256: s.keys.bootstrap.sha256, LUNAFOLD_TEST_KEY: s.keys.test });

function plan(o: Options): string {
  const steps = [
    ...(o.local
      ? ["It starts a test hub on this computer."]
      : [
          "You sign in to Cloudflare in your browser. This sign-in is kept apart from your other ones.",
          "It checks that the account has this name, is on the free plan and is empty. If not, it stops and changes nothing.",
          "It makes one Worker there, one bucket if R2 is on, and a workers.dev name if the account has none.",
        ]),
    `It puts ${number(o.files)} entries into the hub, and lets it make one daily copy and one daily cleanup.`,
    `${o.sessions} pretended sessions work for ${duration(o.hours * HOUR_MS)}. No real agent runs, and nothing costs money.`,
    "It writes the numbers into one file, without your account, addresses or keys.",
  ];
  return `
This measures Lunafold's hub ${o.local ? "on this computer, with no Cloudflare account" : `on the free plan, in the Cloudflare account "${o.account}"`}.

${steps.map((step, i) => `  ${i + 1}. ${step}`).join("\n")}

It takes about ${duration((o.hours + (o.local ? 0.05 : 0.5)) * HOUR_MS)}. Keep this computer open and plugged in.`;
}

const limitPlan = (o: Options, until: number): string => `
This uses up what is left of ${o.local ? "a pretended free day" : "the test account's free day"}, and watches until the next one begins.

  1. It sends requests until ${o.local ? "the hub" : "Cloudflare"} refuses them. Nothing is charged: the free plan only refuses.
  2. It writes one file on a test laptop. That file has to wait.
  3. When the new day begins, the file has to arrive by itself.

It takes ${o.local ? "about 5 minutes" :`until midnight UTC, ${new Date(until).toLocaleTimeString("en-US", { timeStyle: "short" })} here, and a few minutes more`}. Keep this computer open and plugged in.`;

/** Finds the account, looks at it, and picks the name. Nothing is made here. */
async function begin(o: Options, port: number, cloudflare: Cloudflare): Promise<State> {
  const letters = "abcdefghijkmnpqrstuvwxyz23456789";
  const name = `lunafold-test-${Array.from({ length: 6 }, () => letters[randomInt(letters.length)]).join("")}`;
  const fresh = { name, made: [], keys: { test: randomBytes(32).toString("base64url"), bootstrap: newBootstrapToken() }, day: new Date().toISOString().slice(0, 10), parts: {} };
  if (o.local) return { ...fresh, account: null, origin: `https://localhost:${port}`, bucket: false };

  const accounts = await cloudflare.signIn();
  try {
    const [account, second] = accounts.filter((a) => a.name === o.account);
    if (account === undefined || second !== undefined) throw new Stopped(`this sign-in has ${account === undefined ? "no" : "more than one"} account named "${o.account}". It has: ${accounts.map((a) => `"${a.name}"`).join(", ") || "none"}`);
    const pays = await cloudflare.paysFor(account.id);
    if (pays !== null && pays.length > 0) throw new Stopped(`the account "${account.name}" is not on the free plan. It pays for: ${pays.join(", ")}`);
    if (pays === null && !o.freePlan) throw new Stopped("Cloudflare did not say which plan the account has. Look for the plan in its dashboard, under Workers & Pages. If it is Free, run the same command with --free-plan");
    const { things, r2 } = await cloudflare.holds(account.id);
    if (things.length > 0) throw new Stopped(`the account "${account.name}" is not empty. It has: ${things.slice(0, 10).join(", ")}`);
    say(`The account "${account.name}" is on the free plan and empty. ${r2 ? "R2 is on: the hub keeps files there." : "R2 is off: the hub keeps files in its own storage."}`);
    return { ...fresh, account, origin: "", bucket: r2 };
  } catch (err) {
    await cloudflare.signOut();
    throw new Stopped(`${(err as Error).message}\nNothing was changed, and this sign-in was ended.`);
  }
}

/** The id of the account that this run began in. A sign-in that does not see it ends here, so that the next try asks again. */
async function accountOf(s: State, cloudflare: Cloudflare): Promise<string> {
  const { id, name } = s.account!;
  if ((await cloudflare.signIn()).some((a) => a.id === id)) return id;
  await cloudflare.signOut();
  throw new Stopped(`this sign-in does not see the account "${name}", so it was ended. Sign in to that account in your browser, and run the same command again`);
}

/** Makes the bucket, the workers.dev name when there is none, and the Worker. */
async function put(s: State, dir: string, cloudflare: Cloudflare, place: Place, save: () => void): Promise<void> {
  const id = await accountOf(s, cloudflare);
  const make = async (what: Made, fn: () => Promise<void>): Promise<void> => {
    if (s.made.includes(what)) return fn().catch(() => undefined); // the run was cut off here: what is there already stays
    s.made.push(what);
    save();
    await fn();
  };
  if (s.bucket) await make("bucket", () => cloudflare.makeBucket(id, s.name));
  let subdomain = await cloudflare.workersDevName(id);
  if (subdomain === null) {
    await make("workers.dev name", () => cloudflare.makeWorkersDevName(id, s.name));
    subdomain = s.name;
  }
  s.origin = `https://${s.name}.${subdomain}.workers.dev`;
  if (!s.made.includes("Worker")) s.made.push("Worker");
  save();
  say("Putting the test hub there.");
  await cloudflare.deploy(id, writeConfig(join(dir, "worker"), { ...s, accountId: id }), secretsOf(s));
  // Some networks let nobody ask a name server itself, so after three minutes the run goes on anyway.
  await waitFor("the new address", async () => ((await place.knows(new URL(s.origin).hostname)) ? true : undefined), { timeoutMs: 180_000, intervalMs: 5_000 }).catch(() => undefined);
}

/** The owner's first steps on a new hub: a laptop, a server, a phone with a passkey. The phone is pretended. */
async function setUp(phone: Phone, s: State): Promise<NonNullable<State["hub"]>> {
  const device = { appVersion: "0.0.0", os: process.platform === "darwin" ? "darwin" : "linux", arch: process.arch === "arm64" ? "arm64" : "amd64" } as const;
  const boot = await phone.bootstrap(s.keys.bootstrap.token, { laptop: { name: "test-laptop", ...device }, space: { name: "Test", caseInsensitive: process.platform === "darwin" }, machine: { provider: "own", name: "test-server" } });
  const code = (boot.machine as { enrollmentCode?: string } | null)?.enrollmentCode;
  const server = await requestJson<{ device: { deviceId: string }; token: string }>(`${s.origin}/v1/enroll`, { body: { code, ...device }, headers: NAME });
  // The owner's yes to the whole folder on it (contracts/whole-folder.md §1): without it the server holds nothing.
  await phone.bearer(boot.admin.token, "POST", `/v1/devices/${server.body.device.deviceId}/whole-folder`);
  await phone.registerPasskey((await phone.mintSetupCode(boot.admin.token)).code, "test-phone");
  return { boot, serverToken: server.body.token, cookie: phone.sessionCookie! };
}

// ---- The numbers ----

/** What the free plan allows in one UTC day: https://developers.cloudflare.com/durable-objects/platform/pricing/ */
const FREE = { requests: 100_000, rowsWritten: 100_000, rowsRead: 5_000_000, awake: 13_000, memory: 128 };

/** The numbers that Cloudflare counts itself, and where: a dataset of its analytics and a field in it. */
const OBJECTS = "durableObjectsPeriodicGroups";
const THEIRS = {
  requests: ["durableObjectsInvocationsAdaptiveGroups", "sum.requests"],
  rowsWritten: [OBJECTS, "sum.rowsWritten"],
  rowsRead: [OBJECTS, "sum.rowsRead"],
  awake: [OBJECTS, "sum.duration"],
  memory: [OBJECTS, "quantiles.memoryUsageBytesP999"],
  overMemory: [OBJECTS, "sum.exceededMemoryErrors"],
  overCpu: [OBJECTS, "sum.exceededCpuErrors"],
  workerRequests: ["workersInvocationsAdaptive", "sum.requests"],
  workerErrors: ["workersInvocationsAdaptive", "sum.errors"],
} as const;
type Theirs = Record<keyof typeof THEIRS, number | null>;

/** Cloudflare's own count. It comes some minutes late, so this waits until it stands still. */
async function cloudflareCount(cloudflare: Cloudflare, id: string, day: string, waitMs: number): Promise<Theirs> {
  say("Waiting for Cloudflare's own count. It comes some minutes late.");
  const look = async (): Promise<Theirs> => {
    const out = {} as Theirs;
    for (const [key, [dataset, field]] of Object.entries(THEIRS)) out[key as keyof Theirs] = await cloudflare.counted(id, day, dataset, field);
    return out;
  };
  let last = await look();
  for (let i = 0; i < 10; i++) {
    await sleep(waitMs);
    const next = await look();
    if (i >= 3 && next.requests === last.requests && next.rowsWritten === last.rowsWritten) return next;
    last = next;
  }
  return last;
}

function report(s: State, theirs: Theirs | null): string[] {
  const ours = s.counted;
  const lines = [`- Files are kept in ${s.bucket ? "R2" : "the hub's own storage"}`, "", "| Part | Time | |", "|---|---|---|", ...Object.values(s.parts).flatMap((p) => p.lines), ""];
  if (ours !== undefined) {
    const requests = ours.calls + ours.alarms;
    const row = (what: string, mine: number | null, key: keyof Theirs | null, free: number | null, unit = 1): string => {
      const their = key === null || theirs === null ? "-" : theirs[key] === null ? "look it up" : number(theirs[key] / unit);
      return `| ${what} | ${mine === null ? "-" : number(mine)} | ${their} | ${free === null ? "-" : number(free)} |`;
    };
    lines.push(
      `Counted from ${s.day} (UTC) on, for the whole run:`,
      "",
      "| | By the hub | By Cloudflare | Free for one day |",
      "|---|---|---|---|",
      row("Requests to the hub, each message as one", requests + ours.messages, "requests", FREE.requests),
      row("Requests to the hub, 20 messages as one", requests + ours.messages / 20, null, FREE.requests),
      row("Rows written", ours.rowsWritten + ours.ownRows, "rowsWritten", FREE.rowsWritten),
      row("Rows read", ours.rowsRead, "rowsRead", FREE.rowsRead),
      row("Time awake, in GB-s", null, "awake", FREE.awake),
      row("Memory in MB, 99.9% of the time below", null, "memory", FREE.memory, 1e6),
      row("Stopped for too much memory", null, "overMemory", null),
      row("Stopped for too much computing", null, "overCpu", null),
      row("Requests to the Worker", null, "workerRequests", FREE.requests),
      row("Failed requests to the Worker", null, "workerErrors", null),
      "",
    );
    if (theirs !== null && Object.values(theirs).includes(null)) lines.push('"look it up": Cloudflare did not give this number to the script. In its dashboard, open Workers & Pages, then the Worker or Durable Objects, then Metrics.', "");
  }
  if (s.hour !== undefined) {
    const { ms, used } = s.hour;
    const calls = used.calls + used.alarms;
    const hours = (free: number, n: number): string => `${Math.min(24, (free / Math.max(n, 1)) * (ms / HOUR_MS)).toFixed(1)} hours`;
    lines.push(
      "How long one free day is enough, for sessions at this pace:",
      "",
      `- by rows written: ${hours(FREE.rowsWritten, used.rowsWritten)}`,
      `- by requests, if Cloudflare counts 20 messages as one: ${hours(FREE.requests, calls + used.messages / 20)}`,
      `- by requests, if it counts each message: ${hours(FREE.requests, calls + used.messages)}. The run "past-limit" shows which of the two is true.`,
      "",
    );
  }
  for (const [text, n] of Object.entries(ours?.errors ?? {})) lines.push(`- ${n} times inside the hub: ${text}`);
  return lines;
}

// ---- Removing ----

async function remove(o: Options, s: State | null, save: (s: State) => void, dir: string, cloudflare: Cloudflare): Promise<null> {
  if (s === null) {
    say("This computer knows of no test hub, so there is nothing to remove.");
    return null;
  }
  const what: Record<Made, string> = { Worker: `the Worker ${s.name} with everything it stores`, bucket: `the bucket ${s.name} with everything in it`, "workers.dev name": `the workers.dev name ${s.name}` };
  const things = [...s.made.map((made) => what[made]), ...(s.account === null ? [] : ["this test's sign-in to Cloudflare"]), `the test's folder on this computer, ${dir}`];
  say(`This removes${s.account === null ? "" : ` from the account "${s.account.name}"`}:\n${things.map((t) => `  - ${t}`).join("\n")}\nThe files with the numbers stay.\n`);
  if (!(await o.ask("Remove it?"))) {
    say("Nothing was removed.");
    return null;
  }
  if (s.account !== null) {
    const id = await accountOf(s, cloudflare);
    // Each step is noted, so that a removal that was cut off can go on.
    const step = async (made: Made, fn: () => Promise<void>): Promise<void> => {
      if (!s.made.includes(made)) return;
      await fn();
      s.made = s.made.filter((m) => m !== made);
      save(s);
    };
    await step("Worker", async () => {
      if (s.made.includes("bucket")) await emptyBucket(s);
      await cloudflare.removeWorker(id, s.name);
    });
    await step("bucket", () => cloudflare.removeBucket(id, s.name));
    await step("workers.dev name", () => cloudflare.removeWorkersDevName(id, s.name));
    const left = (await cloudflare.holds(id)).things.filter((thing) => thing.endsWith(s.name));
    if (left.length > 0) throw new Stopped(`Cloudflare still shows ${left.join(" and ")}. Run this again in a few minutes`);
    await cloudflare.signOut();
  }
  rmSync(dir, { recursive: true, force: true });
  say("Everything is removed.");
  return null;
}

/** Cloudflare removes only an empty bucket, and the hub can empty its own, a thousand files at a time. */
async function emptyBucket(s: State): Promise<void> {
  // A hub that was never set up kept nothing.
  if (s.hub === undefined) return;
  for (let more = true; more; ) {
    const res = await fetch(`${s.origin}/v1/test-hub/empty-bucket`, { method: "POST", headers: { ...NAME, authorization: `Bearer ${s.keys.test}` }, signal: AbortSignal.timeout(60_000) }).catch(() => null);
    if (res?.status !== 200) throw new Stopped("the test hub does not answer, so its bucket cannot be emptied. Is the free day used up? Then run this again after midnight UTC");
    ({ more } = (await res.json()) as { more: boolean });
  }
}

if (import.meta.filename === process.argv[1]) {
  await main(async () => {
    const { values, positionals } = parseArgs({
      allowPositionals: true,
      options: {
        account: { type: "string" },
        yes: { type: "boolean", default: false },
        local: { type: "boolean", default: false },
        files: { type: "string", default: "100000" },
        hours: { type: "string", default: "1" },
        sessions: { type: "string", default: "4" },
        "free-plan": { type: "boolean", default: false },
      },
    });
    const [files, hours, sessions] = [values.files, values.hours, values.sessions].map(Number) as [number, number, number];
    if (!(files >= 0 && hours >= 0 && sessions >= 0)) throw new Stopped("--files, --hours and --sessions need a number");
    return hubRun({ what: positionals[0] ?? "run", account: values.account, yes: values.yes, local: values.local, files, hours, sessions, freePlan: values["free-plan"], place: CLOUDFLARE, ask });
  });
}
