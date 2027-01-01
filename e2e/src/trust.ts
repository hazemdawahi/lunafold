// The person at a computer of a run whose machines stand on a signed list (contracts/trust.md): he saves his recovery code,
// says yes with his password and compares a number. He types into the program's own terminal, which `script` of the system has, on a
// Mac terminal.py, and a computer without a screen of its own asks there. Nothing here knows a key: the real program makes and signs
// everything.
import { execFileSync, spawn } from "node:child_process";
import { closeSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync, writeSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { runOnce, type Laptop, type Runner } from "./instances.ts";
import type { NewComputer } from "./new-computer.ts";
import { SPACE_NAME } from "./names.ts";
import { waitFor } from "./wait.ts";

/** The password of the owner's yes on each of his computers. */
export const PASSWORD = "four words are good";

/** One program that asks the person. `answer` is what it printed on stdout, `screen` all that stood on the terminal. */
export interface Asked {
  code: number | null;
  answer: string;
  errors: string;
  screen: string;
}

export interface Person {
  /** What he presses, by the words of the button: the first of them that a question has. A question without one ends the test. */
  presses?: readonly RegExp[];
  /** A question that he leaves alone: the program goes on by itself once another computer answered. */
  leaves?: RegExp;
  /** His recovery code, where the program asks for it. */
  code?: string;
  /** Each question as it stands there, before he answers: to compare a number, or to wait. */
  sees?: (question: string) => void | Promise<void>;
  /** What the program gets on stdin. */
  input?: string;
}

const PROMPT = /(?:Type a number: |: press Enter |This question is over\. Press Enter\. |\(not shown\): )$/;
/** Where one question ends and the next one begins: one that he left alone can stand before it in the same piece. */
const ASKED = /(?<=Type a number: |: press Enter |This question is over\. Press Enter\. |\(not shown\): )/;

const quoted = (word: string): string => `'${word.replaceAll("'", "'\\''")}'`;

/** `lunafold <args>` on that computer, with the person before it. */
export async function asks(on: Laptop, args: readonly string[], who: Person = {}): Promise<Asked> {
  const dir = mkdtempSync(join(on.tmpDir, "asks-"));
  const [keys, input, answer, errors, command] = ["keys", "in", "out", "err", "run.sh"].map((n) => join(dir, n)) as [string, string, string, string, string];
  const mac = process.platform === "darwin";
  const base = join(dir, "terminal"); // terminal.py: what stands on the screen goes into <base>.screen, and <base>.typed is typed
  if (mac) for (const end of ["screen", "typed"]) writeFileSync(`${base}.${end}`, "", { mode: 0o600 });
  else execFileSync("mkfifo", [keys]);
  writeFileSync(input, who.input ?? "", { mode: 0o600 });
  writeFileSync(command, `exec ${[on.program, ...args].map(quoted).join(" ")} < ${quoted(input)} > ${quoted(answer)} 2> ${quoted(errors)}\n`);
  // `script` refuses a socket as its stdin, and node gives a program one: so his keys go through a pipe with a name. Open both
  // ways, so nobody waits for the other end. On a Mac such a pipe is a socket too.
  const typed = mac ? openSync(`${base}.typed`, "a") : openSync(keys, "r+");
  const [program, ...rest] = mac
    ? ["/usr/bin/python3", fileURLToPath(new URL("terminal.py", import.meta.url)), base, "/bin/sh", command]
    : ["/bin/sh", "-c", 'exec script -qec "/bin/sh $0" /dev/null < "$1"', command, keys];
  const child = spawn(program!, rest, {
    env: { ...on.env(), SSH_CONNECTION: "127.0.0.1 1 127.0.0.1 2" }, // else it opens a browser
    cwd: on.home,
    stdio: ["ignore", "pipe", "pipe"],
    detached: true,
  });
  let screen = "";
  let read = 0;
  let failure: unknown = null;
  const end = new Promise<number | null>((resolve, reject) => child.on("error", reject).on("close", resolve));
  const stop = (why: unknown): void => {
    failure ??= why;
    try {
      process.kill(-child.pid!, "SIGKILL");
    } catch {
      // it has ended
    }
  };
  const reply = async (question: string): Promise<void> => {
    await who.sees?.(question);
    if (who.leaves?.test(question)) return;
    if (/press Enter\.? $/i.test(question)) return void writeSync(typed, "\n");
    if (question.endsWith("(not shown): ")) {
      const code = /recovery code \(not shown\): $/.test(question);
      if (code && who.code === undefined) throw new Error(`nobody gave this person a recovery code:\n${question}`);
      return void writeSync(typed, `${code ? who.code! : PASSWORD}\n`);
    }
    const buttons = [...question.matchAll(/^ +(\d+) {2}(.+?)\r?$/gm)].map((m) => ({ n: m[1]!, words: m[2]! }));
    const pressed = (who.presses ?? []).flatMap((p) => buttons.filter((b) => p.test(b.words)))[0];
    if (pressed === undefined) throw new Error(`nobody said what to press here:\n${question}`);
    writeSync(typed, `${pressed.n}\n`);
  };
  const heard = (data: Buffer): void => {
    screen += data.toString("utf8");
    const said = screen.slice(read);
    if (!PROMPT.test(said)) return;
    read = screen.length;
    reply(said.split(ASKED).at(-1)!).catch(stop);
  };
  child.stdout.on("data", heard);
  child.stderr.on("data", heard);
  let shown = 0;
  const look = (): void => {
    const more = readFileSync(`${base}.screen`).subarray(shown);
    shown += more.length;
    if (more.length > 0) heard(more);
  };
  const looks = mac ? setInterval(look, 50) : undefined;
  const timer = setTimeout(() => stop(new Error(`lunafold ${args.join(" ")} did not end:\n${screen}`)), 240_000);
  try {
    const code = await end;
    if (mac) look();
    if (failure !== null) throw failure;
    return { code, answer: readFileSync(answer, "utf8"), errors: readFileSync(errors, "utf8"), screen };
  } finally {
    clearTimeout(timer);
    clearInterval(looks);
    closeSync(typed);
    rmSync(dir, { recursive: true, force: true });
  }
}

/** The same for one that has to go well. */
export async function says(on: Laptop, args: readonly string[], who?: Person): Promise<Asked> {
  const r = await asks(on, args, who);
  if (r.code !== 0) throw new Error(`lunafold ${args.join(" ")} ended with ${r.code}: ${r.answer}${r.errors}\n${r.screen}`);
  return r;
}

/**
 * This computer begins the list of machines, as setup has it do (trust.md §14); with the admin token of a recovery it begins the
 * list anew (§16.4). Answers the recovery code that it showed.
 */
export async function beginsTheList(on: Laptop, adminToken?: string): Promise<string> {
  let code = "";
  await says(on, ["trust", adminToken === undefined ? "first" : "new"], {
    input: JSON.stringify({ adminToken }),
    sees: (question) => {
      code = /^ +([0-9A-Z]{4}(?:-[0-9A-Z]{4})+)\r?$/m.exec(question)?.[1] ?? code;
    },
  });
  if (code === "") throw new Error("it showed no recovery code");
  return code;
}

/** The number of a join, as a computer shows it. */
export const NUMBER = /\b\d{3} \d{3}\b/;

/**
 * The computer `on` asks about whoever wants to join, and the person says yes to the number that `theirs` shows. A join is open on
 * one computer only (trust.md §15.3): when it is not this one, he goes on to `others`.
 */
export async function letsIn(on: Laptop, theirs: () => Promise<string>, ...others: Laptop[]): Promise<void> {
  const all = [on, ...others];
  let turn = 0;
  let same = false;
  await waitFor("somebody asks to come in", async () => {
    const r = await says(all[turn++ % all.length]!, ["yes"], {
      presses: [/^Yes, let it in$/],
      sees: async (question) => {
        const number = NUMBER.exec(question)?.[0];
        if (number === undefined && /^ +\d+ {2}Yes, let it in\r?$/m.test(question)) throw new Error(`the yes was asked for without a number:\n${question}`);
        if (number === undefined) return;
        const other = await theirs();
        if (number !== other) throw new Error(`this computer shows ${number}, and the new one ${other}`);
        same = true;
      },
    });
    return same ? r : undefined; // else nobody asked yet, or it only told what is new
  }, { timeoutMs: 240_000 });
}

/** What waits for the person at a computer, as the daemon's status has it. */
export interface Waiting {
  kind: string;
  id?: string;
  text: string;
}

export const waitsAt = async (on: Laptop): Promise<Waiting[]> => (JSON.parse(await on.cliOk("status", "--json")) as { yes?: Waiting[] }).yes ?? [];

/**
 * The person hears that `what` waits for him, from this computer alone: `lunafold status` says it in a line with the command that
 * answers it, and Lunafold's icon has a line. Then he does what they say.
 */
export async function hears(on: Laptop, what: RegExp): Promise<void> {
  const waits = await waitFor(`the status says ${what}`, async (seen) => {
    const all = await waitsAt(on);
    seen.value = all;
    return all.some((w) => what.test(w.text)) ? all : undefined;
  }, { timeoutMs: 120_000 });
  const line = (await on.cliOk("status")).split("\n").find((l) => what.test(l)) ?? "";
  if (!line.endsWith("type: lunafold yes") && !line.endsWith("Type: lunafold yes")) throw new Error(`the status does not say how to answer it: "${line}"`);
  const icon = await runOnce(on.o.binaries.fakeAgent, ["icon"], on.env(), JSON.stringify({ yes: waits }), on.home);
  const says = waits.length === 1 ? waits[0]!.text : /^\d+ things? (waits? for your yes|changed on your machines)$/;
  if (icon.code !== 0 || !(typeof says === "string" ? icon.stdout.trim() === says : says.test(icon.stdout.trim()))) throw new Error(`the icon says "${icon.stdout}${icon.stderr}" of ${JSON.stringify(waits)}`);
}

/** A new computer comes in with a yes on `by`, or on one of `others`: both show one number, and the person compares them. */
export const joinsWithAYes = (c: NewComputer, by: Laptop, ...others: Laptop[]): Promise<void> => joins(c, (theirs) => letsIn(by, theirs, ...others));

/** The same, and the person on `by` types nothing before his own computer says that somebody wants to join. */
export const joinsAsTold = (c: NewComputer, by: Laptop): Promise<void> =>
  joins(c, async (theirs) => {
    await hears(by, /wants to join\./);
    await letsIn(by, theirs);
  });

async function joins(c: NewComputer, lets: (theirs: () => Promise<string>) => Promise<void>): Promise<void> {
  let shown = "";
  c.person = {
    // Or the first computer has only just started, and the hub does not have it yet.
    leaves: /^(On .+: .*lunafold yes\r?$|Your hub says that no computer of yours is on)/m,
    presses: [/^The same$/],
    sees: (question) => void (shown = NUMBER.exec(question)?.[0] ?? shown),
  };
  const run = c.join(SPACE_NAME);
  const joined = run.ok().catch((err: unknown) => {
    throw new Error(`${String(err)}\nthe last question there: ${c.asked}`);
  });
  await Promise.all([joined, lets(() => waitFor("the number on the new computer", () => (shown === "" ? undefined : shown), { timeoutMs: 120_000 }))]);
}

/** A new computer comes in with the recovery code alone (trust.md §16.1), and every machine of before comes along. */
export async function joinsWithTheCode(c: NewComputer, code: string): Promise<string> {
  c.person = { code, presses: [/^All of these are mine$/] };
  await c.join(SPACE_NAME).ok();
  return c.asked;
}

/** A server comes onto the list, as `npx lunafold add` does it over SSH (trust.md §17). Its runner is up and waits. Answers its id. */
export async function addsServer(by: Laptop, server: Runner, name: string): Promise<string> {
  const keys = await server.exec(["runner", "keys"], "");
  if (keys.code !== 0) throw new Error(`runner keys: ${keys.stdout}${keys.stderr}`);
  const { answer } = await says(by, ["trust", "server"], { input: JSON.stringify({ server: JSON.parse(keys.stdout), name, freeBytes: 1e12 }), presses: [/^Add /] });
  const { deviceId, send } = JSON.parse(answer) as { deviceId: string; send: unknown };
  const taken = await server.exec(["runner", "trust"], JSON.stringify(send));
  if (taken.code !== 0) throw new Error(`runner trust: ${taken.stdout}${taken.stderr}`);
  return deviceId;
}
